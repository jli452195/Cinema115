package service

import (
	"context"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

const relayQuotaTTL = 30 * time.Minute

type ED2KRelayQuota struct {
	accountID    string
	epoch        uint64
	Known        bool  `json:"known"`
	Surplus      int64 `json:"surplus"`
	Total        int64 `json:"total"`
	CheckedAt    int64 `json:"checkedAt"`
	CoolingUntil int64 `json:"coolingUntil"`
}

func relayAdmin(a P115Account) bool {
	return !a.Primary && a.ID != "" && !IsMemberAccount(a.ID) && a.OwnerUserID == "" && (a.Ownership == "" || a.Ownership == "admin")
}
func relayEligible(a, primary P115Account, mode string) string {
	switch {
	case !relayAdmin(a):
		return "仅管理员共享小号可参与中转"
	case primary.UID == "" || !primary.Primary || p115.CookieUserID(primary.Cookie) != primary.UID:
		return "请先登录主账号"
	case a.UID == "" || p115.CookieUserID(a.Cookie) != a.UID:
		return "请先登录小号"
	case a.UID == primary.UID:
		return "与主账号为同一 UID"
	case mode != "" && mode != "enabled":
		return "小号已停用或正在排空"
	}
	return ""
}

// 与池健康检查保持相同的锁顺序，保存授权时账号和主账号均不可被替换。
func (s *MemberPlaybackService) SetED2KRelay(ctx context.Context, id string, enabled bool, revision *uint64) error {
	p := s.Pool
	p.mu.Lock()
	defer p.mu.Unlock()
	s.accounts.mu.RLock()
	defer s.accounts.mu.RUnlock()
	var a, primary P115Account
	for _, v := range s.accounts.value.Accounts {
		if v.Primary {
			primary = v
		}
		if v.ID == id {
			a = v
		}
	}
	if !relayAdmin(a) {
		return memberError("仅管理员共享小号可配置中转")
	}
	if revision != nil && *revision != a.Revision {
		return ErrAccountChanged
	}
	d := p.clone()
	if enabled {
		if hint := relayEligible(a, primary, d.Modes[id]); hint != "" {
			return memberError(hint)
		}
		if h := d.Health[id]; h.Revision == a.Revision && h.State == "invalid_credentials" {
			return memberError("小号登录已失效")
		}
		if d.Accounts == nil {
			d.Accounts = make(map[string]model.PlaybackPoolAccount)
		}
		d.Accounts[id] = model.PlaybackPoolAccount{ED2KRelayEnabled: true, ED2KRelayUID: a.UID, ED2KRelayEpoch: a.RelayEpoch}
	} else {
		delete(d.Accounts, id)
	}
	return p.save(ctx, d)
}
func (s *MemberPlaybackService) relayView(v *PoolAccountView, a, primary P115Account) {
	p := s.Pool
	p.mu.Lock()
	defer p.mu.Unlock()
	v.ED2KRelayHint = relayEligible(a, primary, p.doc.Modes[a.ID])
	v.ED2KRelayEligible = v.ED2KRelayHint == ""
	binding := p.doc.Accounts[a.ID]
	// 仅正常分配中的小号可保留授权，临时登录失效时也允许主动关闭。
	v.ED2KRelayEnabled = relayAdmin(a) && a.UID != "" && a.Cookie != "" && (p.doc.Modes[a.ID] == "" || p.doc.Modes[a.ID] == "enabled") && binding.ED2KRelayEnabled && binding.ED2KRelayUID == a.UID && binding.ED2KRelayEpoch == a.RelayEpoch
	if h := p.doc.Health[a.ID]; h.Revision == a.Revision && h.State == "invalid_credentials" {
		v.ED2KRelayEligible = false
		v.ED2KRelayHint = "小号登录已失效"
	}
	q := p.relayQuota[a.UID]
	now := p.now().UnixMilli()
	if q.CheckedAt+relayQuotaTTL.Milliseconds() <= now || a.Cookie == "" || q.accountID == a.ID && q.epoch != a.RelayEpoch {
		q = ED2KRelayQuota{CoolingUntil: q.CoolingUntil}
	}
	q.CoolingUntil = max(q.CoolingUntil, p.doc.GlobalUntil, s.PoolRequests.CoolingUntil(), v.Pool.RetryAt)
	if q.CoolingUntil <= now {
		q.CoolingUntil = 0
	}
	v.ED2KRelayQuota = q
}

func (p *DynamicPool) RelayActiveLeases(uid string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return poolUIDOccupancy(p.doc, uid, p.now().UnixMilli()).total
}

func (s *MemberPlaybackService) RelayBackground(ctx context.Context) context.Context {
	return p115.WithBackgroundBudget(p115.WithRequestBudget(ctx, &s.PoolRequests))
}

func (p *DynamicPool) recordRelayQuota(a P115Account, value p115.CloudOfflineQuota, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.relayQuota == nil {
		p.relayQuota = make(map[string]ED2KRelayQuota)
	}
	now := p.now().UnixMilli()
	for key, q := range p.relayQuota {
		if q.CheckedAt+relayQuotaTTL.Milliseconds() <= now && q.CoolingUntil <= now {
			delete(p.relayQuota, key)
		}
	}
	q := p.relayQuota[a.UID]
	if !value.Known && until.IsZero() {
		// 主动刷新未确认时不继续展示旧余额，独立的冷却信息仍保留。
		q = ED2KRelayQuota{CoolingUntil: q.CoolingUntil}
	}
	if value.Known {
		q.accountID, q.epoch = a.ID, a.RelayEpoch
		q.Known = true
		q.Surplus = value.Surplus
		q.Total = value.Total
		q.CheckedAt = now
	}
	q.CoolingUntil = max(q.CoolingUntil, until.UnixMilli())
	p.relayQuota[a.UID] = q
}

// 确认受理才预扣一次，不延长上游查询结果的有效期。
func (p *DynamicPool) consumeRelayQuota(uid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.relayQuota[uid]
	if q.Known && q.Surplus > 0 && q.CheckedAt+relayQuotaTTL.Milliseconds() > p.now().UnixMilli() {
		q.Surplus--
		p.relayQuota[uid] = q
	}
}

func (s *MemberPlaybackService) refreshRelayQuota(ctx context.Context, a P115Account) (p115.CloudOfflineQuota, error) {
	ctx, cancel := context.WithTimeout(s.RelayBackground(ctx), 4*time.Second)
	defer cancel()
	q, err := s.RelayQuotaClient.OfflineQuota(ctx, a.Cookie)
	if err != nil {
		q = p115.CloudOfflineQuota{}
	}
	s.Pool.recordRelayQuota(a, q, time.Time{})
	_ = s.PersistPoolCooling()
	return q, err
}
