package service

import (
	"context"
	"sync"
	"time"

	"strm115/backend/internal/client/emby"
)

func (s *MemberPlaybackService) reconcilePoolSessions(ctx context.Context) {
	if s.Pool == nil || s.emby == nil {
		return
	}
	p := s.Pool
	p.mu.Lock()
	now := p.now()
	if now.Sub(p.lastReconcile) < time.Minute {
		p.mu.Unlock()
		return
	}
	p.lastReconcile = now
	active := make(map[string]bool)
	for k, l := range p.doc.Leases {
		if k == l.Key && l.Issued && !l.Stopped && l.ObservationKey != "" && l.ExpiresAt > now.UnixMilli() {
			active[l.ServerID] = true
		}
	}
	p.mu.Unlock()
	if s.UserPlayback != nil {
		if err := s.UserPlayback.Reconcile(ctx, nil); err != nil {
			return
		}
		for _, l := range s.UserPlayback.List() {
			active[actorServer(l)] = true
		}
	}
	// 仅向有活跃会话的实际服务器取观测，副服超时不能阻塞其他服的续租。
	var wg sync.WaitGroup
	for server := range active {
		var endpoint playbackEndpoint
		if x := s.emby.secondaries.Load().byServer(server); x != nil {
			if !x.ProxyEnabled || x.apiKey == "" {
				continue
			}
			endpoint = playbackEndpoint{x.config(), x}
		} else {
			primary := s.emby.snapshot()
			if server != "" && server != primary.ServerID || primary.ServerID == "" || primary.APIKey == "" {
				continue
			}
			endpoint = playbackEndpoint{EmbyConfig: primary}
		}
		wg.Add(1)
		go func() { defer wg.Done(); s.reconcilePlaybackEndpoint(ctx, endpoint, now) }()
	}
	wg.Wait()
}

func (s *MemberPlaybackService) reconcilePlaybackEndpoint(ctx context.Context, cfg playbackEndpoint, now time.Time) {
	p := s.Pool
	client, ok := s.NewEmby(cfg.URL, cfg.APIKey).(interface {
		PlaybackSessions(context.Context) ([]emby.PlaybackSession, error)
	})
	if !ok {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	sessions, err := client.PlaybackSessions(readCtx)
	cancel()
	if err != nil {
		return
	}
	if !s.endpointCurrent(cfg) {
		return
	}
	actors := make(map[string]playbackActor, len(sessions))
	keys := make(map[string]bool, len(sessions))
	playback := make(map[string]int64, len(sessions))
	states := make(map[string]string, len(sessions))
	for _, session := range sessions {
		play := session.PlaySessionID
		if play == "" {
			play = session.PlayState.PlaySessionID
		}
		if session.PlaySessionID != "" && session.PlayState.PlaySessionID != "" && session.PlaySessionID != session.PlayState.PlaySessionID {
			continue
		}
		if play == "" || len(play) > 256 || session.UserID == "" || session.NowPlayingItem.ID == "" || !freshPlaybackEvidence(session.LastPlaybackCheckIn.UnixMilli(), now) {
			continue
		}
		key := DirectLinkKey("pool-observation", cfg.ServerID, session.UserID, play, session.NowPlayingItem.ID)
		// 旧主体与新主体可能具有完全相同的上游观测键，必须同时核对实际账号和绑定代次。
		_, actor := s.currentPlaybackActor(cfg.ServerID, session.UserID)
		if actor.member == "" {
			continue
		}
		actors[key] = actor
		keys[key] = true
		playback[key] = session.LastPlaybackCheckIn.UnixMilli()
		if session.PlayState.IsPaused != nil {
			states[key] = "playing"
			if *session.PlayState.IsPaused {
				states[key] = "paused"
			}
		}
	}
	if err := p.reconcileActors(ctx, playback, actors); err != nil {
		return
	}
	if s.UserPlayback != nil {
		if err := s.UserPlayback.reconcilePlaybackStates(ctx, keys, playback, states, actors); err != nil {
			return
		}
		// List deliberately redacts ObservationKey for the administrator API.
		// Capture internal event identities under the lock, then confirm outside
		// it so the normal user -> pool transaction lock order is preserved.
		u := s.UserPlayback
		u.mu.Lock()
		events := make([]PlaybackEvent, 0, len(playback))
		for _, l := range u.doc.Leases {
			if at := playback[l.ObservationKey]; actors[l.ObservationKey].matches(actorServer(l), l.ActorEmbyID, l.UserID, l.BindingVersion) && freshPlaybackEvidence(at, now) && at >= l.IssuedAt {
				events = append(events, PlaybackEvent{key: l.EventKey, userGeneration: l.Generation})
			}
		}
		u.mu.Unlock()
		for _, e := range events {
			if err := s.confirmPlaybackHandoff(ctx, e); err != nil {
				return
			}
		}
	}
}

// Only exact-match evidence renews a current lease. Missing fields or sessions,
// offline Emby, and stopped/residual/expired leases retain conservative TTL.
func (p *DynamicPool) reconcileObserved(ctx context.Context, playback map[string]int64) error {
	return p.reconcileActors(ctx, playback, nil)
}
func (p *DynamicPool) reconcileActors(ctx context.Context, playback map[string]int64, actors map[string]playbackActor) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.clone()
	now := p.now()
	changed := false
	for k, l := range d.Leases {
		if actors != nil && !actors[l.ObservationKey].matches(l.ServerID, l.ActorEmbyID, l.UserID, l.BindingVersion) {
			continue
		}
		evidence := playback[l.ObservationKey]
		if k != l.Key || !l.Issued || l.Stopped || l.ExpiresAt <= now.UnixMilli() || l.ObservationKey == "" || evidence < l.IssuedAt || !freshPlaybackEvidence(evidence, now) {
			continue
		}
		until := time.UnixMilli(evidence).Add(time.Duration(d.Settings.LeaseMinutes) * time.Minute).UnixMilli()
		if until-l.ExpiresAt < int64(time.Minute/time.Millisecond) {
			continue
		}
		l.ExpiresAt = until
		d.Leases[k] = l
		changed = true
	}
	if !changed {
		return nil
	}
	return p.save(ctx, d)
}
