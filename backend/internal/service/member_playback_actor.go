package service

import "strm115/backend/internal/model"

// 播放归属按创建时的绑定固定。登录许可变化不改变此代次。
// 未升级的租约没有实际账号字段，仅允许独立账号按原主体与会话匹配。
type playbackActor struct {
	server, emby, member string
	version              int64
}

func (a playbackActor) matches(server, actor, user string, version int64) bool {
	return a.member != "" && a.member == user && (server == "" || server == a.server) && version == a.version && (actor == a.emby || actor == "" && version == 0)
}

func (s *MemberPlaybackService) currentPlaybackActor(server, id string) (model.MemberPlayback, playbackActor) {
	if s.emby == nil {
		return model.MemberPlayback{}, playbackActor{}
	}
	key := embyProfileID(server, id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	r := s.playbackRecordLocked(server, id, key)
	b := s.bindings[key]
	x := s.secondaryDirectory().byServer(server)
	if x != nil {
		if !x.ProxyEnabled || x.apiKey == "" {
			return model.MemberPlayback{}, playbackActor{}
		}
		if b.MemberID == "" {
			if x.DefaultSource == "deny" {
				return model.MemberPlayback{}, playbackActor{}
			}
			r = x.transient(id)
		} else {
			p := s.emby.snapshot()
			if r.ServerID != p.ServerID || r.EmbyURL != p.URL || b.EmbyURL != x.URL || r.PlaybackOnly {
				return model.MemberPlayback{}, playbackActor{}
			}
		}
	}
	if s.deleting[key] || s.deleting[r.UserID] || x == nil && r.ServerID != server || b.MemberID != "" && b.MemberID != r.UserID || b.MemberID == "" && r.EmbyID != id {
		return model.MemberPlayback{}, playbackActor{}
	}
	return r, playbackActor{server, id, r.UserID, b.CreatedAt}
}

// 绑定改变时仅删除实际发起账号的租约；删除主成员时一并退休以它为主体的租约。
// 旧版无发起账号的记录只按独立主体清理，不能猜测它属于哪个副号。
func retirePlaybackActor(users *model.UserPlaybackDocument, pool *model.PlaybackPoolDocument, server, actor, profile string) {
	matches := func(s, a, user string) bool {
		return profile != "" && user == profile || actor != "" && s == server && a == actor
	}
	for k, l := range users.Leases {
		if matches(actorServer(l), l.ActorEmbyID, l.UserID) {
			delete(users.Leases, k)
			delete(users.Stopped, l.EventKey)
		}
	}
	for k, l := range pool.Leases {
		if matches(l.ServerID, l.ActorEmbyID, l.UserID) {
			delete(pool.Leases, k)
		}
	}
	if profile != "" {
		delete(pool.Assignments, profile)
	}
}
