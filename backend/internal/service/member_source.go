package service

import (
	"context"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *MemberPlaybackService) playbackAccount(r model.MemberPlayback) (P115Account, error) {
	if s.deletionBlocked(r.UserID) {
		return P115Account{}, memberError("用户正在删除或已删除")
	}
	if r.PlaybackOnly {
		if r.Source != "personal_shared" || r.ChildRevoked || r.ChildPaused || r.ChildDisabled || !r.Provisioned {
			return P115Account{}, memberError("播放子账号已暂停或撤销")
		}
		owner := s.record(r.OwnerUserID)
		if owner.ServerID != r.ServerID || owner.EmbyURL != r.EmbyURL {
			return P115Account{}, memberError("共享服务不一致")
		}
		return s.sharedPersonalAccount(owner)
	}
	var a P115Account
	var err error
	switch r.Source {
	case "primary":
		a, err = s.accounts.Primary("")
		if err != nil || a.UID == "" || accountUID(a.Cookie) != a.UID {
			return a, memberError("主网盘未配置或凭据不可用，请管理员检查")
		}
		return a, nil
	case "assigned":
		return a, ErrPoolUnavailable
	case "personal":
		a, err = s.accounts.Get(r.AccountID)
		if a.Primary || a.OwnerUserID != r.UserID || a.Ownership != "member" || r.DirectoryID == "" || a.PlaybackParentCID != r.DirectoryID {
			return a, memberError("个人网盘不可用")
		}
	default:
		return a, memberError("播放尚未授权")
	}
	if err != nil || a.Cookie == "" || a.UID == "" || accountUID(a.Cookie) != a.UID || a.PlaybackParentCID == "" {
		return a, memberError("播放账号不可用，保留绑定且不回退主账号")
	}
	return a, nil
}

func (s *MemberPlaybackService) SelectionMatches(embyID string, selected *PlaybackCacheSelection) bool {
	for _, r := range s.playbackRecords() {
		if r.EmbyID != embyID || embyID == "" {
			continue
		}
		if r.Source == "primary" {
			return selected == nil
		}
		target := r.AccountID
		if r.PlaybackOnly {
			a, err := s.playbackAccount(r)
			if err != nil {
				return false
			}
			target = a.ID
		}
		if r.Source == "assigned" {
			// Dynamic selections require a request-scoped MediaAuthorization.
			return false
		}
		return selected != nil && target != "" && selected.binding.AccountID == target
	}
	return true
}

func (s *MemberPlaybackService) CurrentView(ctx context.Context, id string) (MemberPlaybackView, error) {
	if _, err := s.ensure(ctx, id); err != nil {
		return MemberPlaybackView{}, err
	}
	return s.View(id), nil
}

// 仅管理端展示需要清理统计。选号、播放和后台探针仍只读内存。
func (s *MemberPlaybackService) PoolAccountOptions(ctx context.Context) ([]PoolAccountView, error) {
	views := s.AccountOptions()
	if s.relay == nil || len(views) == 0 {
		return views, nil
	}
	counts, err := s.relay.store.RelayCleanupCounts(ctx)
	if err != nil {
		return nil, err
	}
	for i, v := range views {
		views[i].ED2KRelayCleanupAttention = counts[storage.RelayCleanupOwner{AccountID: v.ID, UID: v.UID}]
	}
	return views, nil
}

func (s *MemberPlaybackService) AccountOptions() []PoolAccountView {
	accounts := s.accounts.List()
	primary, _ := s.accounts.Primary("")
	out := make([]PoolAccountView, 0, len(accounts))
	for _, a := range accounts {
		if !a.Primary && a.OwnerUserID == "" && a.Ownership != "member" && !IsMemberAccount(a.ID) {
			account, _ := s.accounts.Get(a.ID)
			status := PoolAccountStatus{}
			if s.Pool != nil {
				status = s.Pool.AccountStatus(account)
			}
			view := PoolAccountView{P115AccountView: a, Pool: status}
			if a.Configured && status.Mode != "disabled" {
				view.RecycleClean.setNextRun()
			}
			if s.Pool != nil && account.Revision == a.Revision {
				s.relayView(&view, account, primary)
			}
			out = append(out, view)
		}
	}
	return out
}

func (s *MemberPlaybackService) SetSource(ctx context.Context, id, source, accountID string) error {
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if s.binding(id).MemberID != "" {
		return errBoundMember
	}
	if source != "personal" && source != "assigned" && source != "primary" {
		return memberError("播放方式无效")
	}
	r := s.record(id)
	if r.PlaybackOnly {
		return memberError("播放子账号不能更换来源或转为普通用户")
	}
	remote, err := s.playbackUser(ctx, r)
	if err != nil {
		return err
	}
	r.Administrator = remote.Policy["IsAdministrator"] == true
	if r.Administrator && source == "personal" {
		return memberError("管理员请使用主网盘或管理员小号池")
	}
	if accountID != "" {
		return memberError("共享池自动调度，不接受指定小号")
	}
	r.Source = source
	r.AllowPersonalSwitch = !r.Administrator
	r.Suspended = false
	delete(s.sessions, id)
	if s.ClearDirectLinks != nil {
		s.ClearDirectLinks()
	}
	if err := s.save(ctx, r); err != nil {
		return err
	}
	return s.reconcile(ctx, r)
}

func (s *MemberPlaybackService) UsePersonalDrive(ctx context.Context, id string) error {
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if _, err := s.portalUser(ctx, id); err != nil {
		return err
	}
	r := s.record(id)
	if !r.AllowPersonalSwitch {
		return memberError("尚未授权切换到个人网盘")
	}
	prepared, err := s.prepareDirectory(ctx, r)
	if err != nil {
		return err
	}
	prepared.Source = "personal"
	prepared.Suspended = false
	if _, err := s.playbackAccount(prepared); err != nil {
		return err
	}
	if err := s.save(ctx, prepared); err != nil {
		return err
	}
	delete(s.sessions, id)
	if s.ClearDirectLinks != nil {
		s.ClearDirectLinks()
	}
	return s.reconcile(ctx, prepared)
}

type PoolAccountView struct {
	relayGrant                uint64
	ED2KRelayCleanupAttention int               `json:"ed2kRelayCleanupAttention,omitempty"`
	ED2KRelayEnabled          bool              `json:"ed2kRelayEnabled"`
	ED2KRelayEligible         bool              `json:"ed2kRelayEligible"`
	ED2KRelayHint             string            `json:"ed2kRelayHint"`
	ED2KRelayQuota            ED2KRelayQuota    `json:"ed2kRelayQuota"`
	Pool                      PoolAccountStatus `json:"pool"`
	P115AccountView
}
