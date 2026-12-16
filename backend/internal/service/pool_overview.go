package service

import (
	"context"
	"time"

	"strm115/backend/internal/model"
)

type PoolOverview struct {
	Enabled                                                  bool
	Policy                                                   model.PlaybackDevicePolicy
	Total, Healthy, Cooling, Unavailable, Occupied, Capacity int
	Accounts                                                 []PoolOverviewAccount
}

type PoolOverviewAccount struct {
	Name, State string
	Remaining   time.Duration
}

// 仅在服务端检查管理员小号，先过滤归属，再取健康信息。相同 UID 的逻辑名额只计算一次。
func (s *MemberPlaybackService) PoolOverview(ctx context.Context, botID string) (PoolOverview, error) {
	var out PoolOverview
	if s.Pool == nil || s.accounts == nil || botID == "" {
		return out, ErrPoolUnavailable
	}
	if s.Pool.Settings().NotificationBotID != botID {
		return out, ErrPoolUnavailable
	}
	out.Enabled = s.Settings().Enabled
	if s.UserPlayback != nil {
		out.Policy = s.UserPlayback.DevicePolicy()
	}
	s.accounts.mu.RLock()
	accounts := make([]P115AccountView, 0, len(s.accounts.value.Accounts))
	for i := range s.accounts.value.Accounts {
		a := &s.accounts.value.Accounts[i]
		if a.Primary || a.OwnerUserID != "" || a.Ownership == "member" || IsMemberAccount(a.ID) {
			continue
		}
		accounts = append(accounts, P115AccountView{ID: a.ID, Name: a.Name, UID: a.UID, Revision: a.Revision, Configured: a.Cookie != "", PlaybackParentCID: a.PlaybackParentCID})
	}
	s.accounts.mu.RUnlock()
	out.Total = len(accounts)
	out.Accounts = make([]PoolOverviewAccount, 0, min(10, len(accounts)))
	seen := make(map[string]bool, len(accounts))
	s.Pool.mu.Lock()
	defer s.Pool.mu.Unlock()
	cfg := s.Pool.doc.Settings
	if cfg.NotificationBotID != botID {
		return PoolOverview{}, ErrPoolUnavailable
	}
	now := s.Pool.now().UnixMilli()
	for _, a := range accounts {
		if err := ctx.Err(); err != nil {
			return PoolOverview{}, err
		}
		status := s.Pool.accountStatusLocked(a, now)
		item := PoolOverviewAccount{Name: a.Name}
		switch {
		case status.Mode != "enabled" || !a.Configured || a.UID == "" || a.PlaybackParentCID == "":
			item.State = "不可用"
			out.Unavailable++
		case status.RetryAt > now:
			item.State = "冷却"
			item.Remaining = time.Duration(status.RetryAt-now) * time.Millisecond
			out.Cooling++
		case status.State == "ready":
			item.State = "健康"
			out.Healthy++
		default:
			item.State = "不可用或待检查"
			out.Unavailable++
		}
		if !seen[a.UID] && a.UID != "" {
			seen[a.UID] = true
			out.Occupied += status.Sessions
			out.Capacity += cfg.MaxSessions
		}
		if len(out.Accounts) < 10 {
			out.Accounts = append(out.Accounts, item)
		}
	}
	return out, nil
}
