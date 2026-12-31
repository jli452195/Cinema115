package service

import (
	"context"
	"errors"
	"time"

	"strm115/backend/internal/model"
)

// Captured before the upstream request. Only these generations may be changed
// by its response, even if a stop/replay races with that response.
type PlaybackEvent struct {
	key             string
	userGeneration  uint64
	poolGenerations map[string]uint64
	observedAt      int64
	playbackState   string
}

func (e PlaybackEvent) Matched() bool { return e.userGeneration != 0 || len(e.poolGenerations) > 0 }

// Only an explicit player report supplies a display state. Issuance and pings
// alone cannot distinguish playback from pause or preload.
func (e PlaybackEvent) WithPlaybackPause(paused *bool) PlaybackEvent {
	if paused != nil {
		e.playbackState = "playing"
		if *paused {
			e.playbackState = "paused"
		}
	}
	return e
}

func observePlaybackState(l *model.UserPlaybackLease, state string, at int64, now time.Time) bool {
	firstIssued := l.FirstIssuedAt
	if firstIssued == 0 {
		firstIssued = l.IssuedAt
	}
	if (state == "playing" || state == "paused") && freshPlaybackEvidence(at, now) && at >= firstIssued &&
		(at > l.PlaybackStateAt || at == l.PlaybackStateAt && state == "paused" && l.PlaybackState != "paused") {
		l.PlaybackState, l.PlaybackStateAt = state, at
		return true
	}
	return false
}

// Ping has no ItemId. Only an unambiguous authenticated session is eligible;
// never pick one item when a player reuses a session for several children.
func (s *MemberPlaybackService) CapturePlaybackPing(server, id, session string) PlaybackEvent {
	c := s.endpoint(server)
	if c.ServerID == "" {
		return PlaybackEvent{}
	}
	r, actor := s.currentPlaybackActor(c.ServerID, id)
	if r.UserID == "" || s.UserPlayback == nil || session == "" {
		return PlaybackEvent{}
	}
	session, _ = playbackSessionKeys(r, c.ServerID, id, session, "")
	u := s.UserPlayback
	u.mu.Lock()
	defer u.mu.Unlock()
	e := PlaybackEvent{poolGenerations: make(map[string]uint64)}
	for _, l := range u.doc.Leases {
		if !actor.matches(actorServer(l), l.ActorEmbyID, l.UserID, l.BindingVersion) || l.AuthSession != session || l.ExpiresAt <= u.now().UnixMilli() {
			continue
		}
		if e.userGeneration != 0 {
			return PlaybackEvent{}
		}
		e.key, e.userGeneration = l.EventKey, l.Generation
	}
	if e.userGeneration != 0 && s.Pool != nil {
		p := s.Pool
		p.mu.Lock()
		defer p.mu.Unlock()
		for key, l := range p.doc.Leases {
			if actor.matches(l.ServerID, l.ActorEmbyID, l.UserID, l.BindingVersion) && l.SessionKey == e.key && l.UserGeneration == e.userGeneration && l.ExpiresAt > p.now().UnixMilli() {
				e.poolGenerations[key] = l.Generation
			}
		}
	}
	return e
}

func (s *MemberPlaybackService) CapturePlaybackEvent(server, id, session, client, item string, missingSession bool) PlaybackEvent {
	c := s.endpoint(server)
	if c.ServerID == "" {
		return PlaybackEvent{}
	}
	r, actor := s.currentPlaybackActor(c.ServerID, id)
	if r.UserID == "" {
		return PlaybackEvent{}
	}
	session, client = playbackSessionKeys(r, c.ServerID, id, session, client)
	e := PlaybackEvent{key: DirectLinkKey(r.ServerID, r.UserID, session, item), poolGenerations: make(map[string]uint64)}
	fallback := ""
	if missingSession && client != "" {
		fallback = DirectLinkKey("playback-event", r.ServerID, r.UserID, client, item)
	}
	if missingSession && fallback == "" {
		return PlaybackEvent{}
	}
	if s.UserPlayback != nil {
		p := s.UserPlayback
		p.mu.Lock()
		defer p.mu.Unlock()
		e.observedAt = p.now().UnixMilli()
		for _, l := range p.doc.Leases {
			if l.ExpiresAt <= p.now().UnixMilli() || !actor.matches(actorServer(l), l.ActorEmbyID, l.UserID, l.BindingVersion) {
				continue
			}
			if !missingSession && l.EventKey == e.key || fallback != "" && l.EventFallback == fallback {
				// With multiple sessions, token + item is only a fallback when unique.
				// An ambiguous event must never stop an arbitrarily selected session.
				if e.userGeneration != 0 {
					return PlaybackEvent{}
				}
				e.key = l.EventKey
				e.userGeneration = l.Generation
			}
		}
	}
	if s.Pool != nil {
		p := s.Pool
		p.mu.Lock()
		// Without PlaySessionId, only a uniquely matched user session
		// is eligible. Never guess which historical pool session was stopped.
		if !missingSession || e.userGeneration != 0 {
			for key, l := range p.doc.Leases {
				if actor.matches(l.ServerID, l.ActorEmbyID, l.UserID, l.BindingVersion) && e.matchesLease(l) && l.ExpiresAt > p.now().UnixMilli() {
					e.poolGenerations[key] = l.Generation
				}
			}
		}
		p.mu.Unlock()
	}
	return e
}

func (e PlaybackEvent) matchesLease(l model.PlaybackPoolLease) bool {
	// 无用户租约的明确会话仍可清理孤立占位，旧版租约没有用户代次。
	return l.SessionKey == e.key && (e.userGeneration == 0 || l.UserGeneration == 0 || l.UserGeneration == e.userGeneration)
}

func (s *MemberPlaybackService) ApplyPlaybackEvent(ctx context.Context, e PlaybackEvent, stopped bool) error {
	if s.UserPlayback != nil && s.Pool != nil && s.db != nil {
		if err := s.applyPlaybackEventAtomic(ctx, e, stopped, ""); err != nil {
			return err
		}
		if !stopped {
			return s.confirmPlaybackHandoff(ctx, e)
		}
		return nil
	}
	var userErr, poolErr error
	if s.UserPlayback != nil && e.userGeneration != 0 {
		_, userErr = s.UserPlayback.eventState(ctx, e.key, stopped, e.userGeneration, e.playbackState, e.observedAt)
	}
	// Pool release is independent of the user slot, which may already be gone.
	if s.Pool != nil {
		poolErr = s.Pool.applyCapturedEvent(ctx, e, stopped)
	}
	if err := errors.Join(userErr, poolErr); err != nil {
		return err
	}
	if !stopped {
		return s.confirmPlaybackHandoff(ctx, e)
	}
	return nil
}

func (s *MemberPlaybackService) applyPlaybackEventAtomic(ctx context.Context, e PlaybackEvent, stopped bool, releaseKey string) error {
	u, p := s.UserPlayback, s.Pool
	u.mu.Lock()
	defer u.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	ud, pd := u.clone(), p.clone()
	now := u.now()
	if releaseKey != "" {
		u.prune(&ud)
		l, ok := ud.Leases[releaseKey]
		if !ok {
			return nil
		}
		if l.Generation != e.userGeneration {
			return ErrAccountChanged
		}
		e.key, e.poolGenerations = l.EventKey, make(map[string]uint64)
		ud.Stopped[e.key] = now.Add(24 * time.Hour).UnixMilli()
		for key, lease := range pd.Leases {
			if lease.UserID == l.UserID && e.matchesLease(lease) {
				e.poolGenerations[key] = lease.Generation
			}
		}
	}
	var userChange *model.UserPlaybackDocument
	for key, l := range ud.Leases {
		if l.EventKey != e.key || l.Generation != e.userGeneration || l.ExpiresAt <= now.UnixMilli() {
			continue
		}
		if stopped {
			delete(ud.Leases, key)
			userChange = &ud
		} else {
			l.CandidateUntil = 0
			l.LastPlaybackAt = now.UnixMilli()
			observePlaybackState(&l, e.playbackState, e.observedAt, now)
			if l.Issued && (now.UnixMilli()-l.UpdatedAt >= 60000 || l.ExpiresAt < now.Add(userPlaybackIdleTTL-time.Minute).UnixMilli()) {
				l.UpdatedAt = now.UnixMilli()
				l.ExpiresAt = now.Add(userPlaybackIdleTTL).UnixMilli()
			}
			if l != ud.Leases[key] {
				ud.Leases[key] = l
				userChange = &ud
			}
		}
	}
	var poolChange *model.PlaybackPoolDocument
	if applyPoolEvent(&pd, e, stopped, p.now()) {
		poolChange = &pd
	}
	if err := s.db.SavePlaybackStateChanges(ctx, userChange, poolChange); err != nil {
		return err
	}
	if userChange != nil {
		u.doc = ud
	}
	if poolChange != nil {
		p.doc = pd
	}
	return nil
}

func (s *MemberPlaybackService) ReleaseUserPlayback(ctx context.Context, key string, generation uint64) error {
	if s.Pool == nil {
		return s.UserPlayback.Release(ctx, key, generation)
	}
	return s.applyPlaybackEventAtomic(ctx, PlaybackEvent{userGeneration: generation}, true, key)
}

func (p *DynamicPool) applyCapturedEvent(ctx context.Context, e PlaybackEvent, stopped bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.clone()
	if !applyPoolEvent(&d, e, stopped, p.now()) {
		return nil
	}
	return p.save(ctx, d)
}

func applyPoolEvent(d *model.PlaybackPoolDocument, e PlaybackEvent, stopped bool, now time.Time) bool {
	changed := false
	for key, generation := range e.poolGenerations {
		l, ok := d.Leases[key]
		// 切换提交会把预占迁回原键，按捕获的池代次定位，仍须复核会话和用户代次。
		if stopped && !ok {
			for k, lease := range d.Leases {
				if lease.Generation == generation {
					key, l, ok = k, lease, true
					break
				}
			}
		}
		if !ok || l.Generation != generation || l.ExpiresAt <= now.UnixMilli() || stopped && !e.matchesLease(l) {
			continue
		}
		if stopped {
			if !l.Issued {
				delete(d.Leases, key)
				changed = true
				continue
			}
			if l.Stopped {
				continue
			}
			l.Stopped = true
			l.ExpiresAt = min(l.ExpiresAt, now.Add(2*time.Minute).UnixMilli())
		} else {
			if !l.Issued || l.Stopped || key != l.Key {
				continue
			}
			until := now.Add(time.Duration(d.Settings.LeaseMinutes) * time.Minute).UnixMilli()
			if until-l.ExpiresAt < 60000 {
				continue
			}
			l.ExpiresAt = until
		}
		d.Leases[key] = l
		changed = true
	}
	return changed
}
