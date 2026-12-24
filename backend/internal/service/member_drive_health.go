package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

// Health is an advisory snapshot, never playback authorization. It is shared by
// configuration ID, not UID, and rebuilt after restart. No credentials leave memory.
type DriveHealthView struct {
	State     string `json:"state"`
	Message   string `json:"message"`
	CheckedAt string `json:"checkedAt,omitempty"`
}

type driveHealthEntry struct {
	fingerprint [32]byte
	view        DriveHealthView
	membership  DriveMembershipView
}

type DriveMembershipView struct {
	VIP          string `json:"vip,omitempty"`
	VIPCheckedAt string `json:"vipCheckedAt,omitempty"`
}

type driveMembershipQuerier interface {
	QueryMembership(context.Context, string) (model.P115Summary, bool, error)
}

type driveLoginWithMembership interface {
	CheckCookieWithMembership(context.Context, string) (model.P115Summary, bool, error)
}

func driveHealthFingerprint(a P115Account) [32]byte {
	// Name, summary and revision can change without changing playback credentials.
	data, _ := json.Marshal([]any{a.ID, a.UID, a.Cookie, a.PlaybackParentCID, a.Primary, a.Ownership, a.OwnerUserID})
	return sha256.Sum256(data)
}

func (s *MemberPlaybackService) healthAccount(r model.MemberPlayback) (P115Account, error) {
	if s.accounts == nil {
		return P115Account{}, memberError("网盘配置未初始化")
	}
	if r.Suspended {
		return P115Account{}, memberError("个人网盘已解绑")
	}
	return s.playbackAccount(r)
}

func (s *MemberPlaybackService) DriveHealth(r model.MemberPlayback) DriveHealthView {
	if r.Source == "assigned" && !r.Suspended {
		for _, a := range s.AccountOptions() {
			if a.Configured && a.PlaybackParentCID != "" && a.Pool.Mode == "enabled" && a.Pool.State != "invalid_credentials" && a.Pool.State != "invalid_directory" && a.Pool.RetryAt <= time.Now().UnixMilli() && (s.Pool == nil || a.Pool.Sessions < s.Pool.Settings().MaxSessions) {
				return DriveHealthView{State: "ready", Message: "共享池自动调度，播放时实时核验"}
			}
		}
		return DriveHealthView{State: "unavailable", Message: "共享池暂无可用小号"}
	}
	a, err := s.healthAccount(r)
	if err != nil {
		return DriveHealthView{State: "unavailable", Message: err.Error()}
	}
	return s.driveHealthSnapshot(a).view
}

func (s *MemberPlaybackService) driveHealthSnapshot(a P115Account) driveHealthEntry {
	s.driveHealthMu.Lock()
	entry, ok := s.driveHealth[a.ID]
	s.driveHealthMu.Unlock()
	if ok && entry.fingerprint == driveHealthFingerprint(a) {
		return entry
	}
	s.requestHealthCheck()
	return driveHealthEntry{view: DriveHealthView{State: "pending", Message: "等待检查"}}
}

// Manual refresh invalidates only health snapshots; it cannot write Emby policy.
func (s *MemberPlaybackService) RequestDriveRefresh() {
	s.driveHealthMu.Lock()
	clear(s.driveHealth)
	s.driveHealthEpoch++
	s.driveHealthMu.Unlock()
	s.requestHealthCheck()
}

func (s *MemberPlaybackService) requestHealthCheck() {
	select {
	case s.healthWake <- struct{}{}:
	default:
	}
}

func (s *MemberPlaybackService) runDriveHealth(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		s.refreshMissingDriveHealth(ctx)
		s.refreshPoolHealth(ctx)
		s.reconcilePoolSessions(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.healthWake:
		case <-ticker.C:
		}
	}
}

type MemberDriveStatus struct {
	UserID      string          `json:"userId"`
	DriveStatus DriveHealthView `json:"driveStatus"`
}

func (s *MemberPlaybackService) DriveStatuses() []MemberDriveStatus {
	records := s.Records()
	out := make([]MemberDriveStatus, 0, len(records))
	for _, r := range records {
		out = append(out, MemberDriveStatus{UserID: r.UserID, DriveStatus: s.DriveHealth(r)})
	}
	return out
}

func (s *MemberPlaybackService) refreshMissingDriveHealth(ctx context.Context) {
	if s.accounts == nil || s.checker == nil {
		return
	}
	seen := make(map[string]bool)
	check := func(a P115Account) {
		if a.ID == "" || seen[a.ID] || ctx.Err() != nil {
			return
		}
		seen[a.ID] = true
		_ = s.refreshDriveHealth(ctx, a, false)
	}
	for _, r := range s.Records() {
		if ctx.Err() != nil {
			return
		}
		a, err := s.healthAccount(r)
		if err == nil {
			check(a)
		}
		if a := s.personalAccount(r); a.Cookie != "" {
			check(a)
		}
	}
	// Retain only existing configurations, bounding the runtime cache across replacements.
	accounts := s.accounts.List()
	live := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		live[a.ID] = true
	}
	s.driveHealthMu.Lock()
	for id := range s.driveHealth {
		if !live[id] {
			delete(s.driveHealth, id)
		}
	}
	s.driveHealthMu.Unlock()
}

func (s *MemberPlaybackService) refreshDriveHealth(ctx context.Context, a P115Account, force bool) error {
	if s.accounts == nil || s.checker == nil {
		return memberError("网盘检查未初始化")
	}
	// One bounded probe at a time across both the worker and explicit single-user checks.
	select {
	case s.driveHealthGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.driveHealthGate }()
	fingerprint := driveHealthFingerprint(a)
	current, err := s.accounts.Get(a.ID)
	if err != nil || driveHealthFingerprint(current) != fingerprint {
		return nil
	}
	s.driveHealthMu.Lock()
	entry, ok := s.driveHealth[a.ID]
	epoch := s.driveHealthEpoch
	s.driveHealthMu.Unlock()
	if !force && ok && entry.fingerprint == fingerprint {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	v := DriveHealthView{State: "ready", Message: "最近检查通过"}
	personal := a.Ownership == "member" && a.OwnerUserID != ""
	var membership DriveMembershipView
	var valid bool
	combined, canCombine := s.checker.(driveLoginWithMembership)
	if personal && canCombine {
		// 会员资料来自本次登录响应，目录检查仍与登录共用原有的八秒预算。
		var summary model.P115Summary
		summary, valid, err = combined.CheckCookieWithMembership(probe, a.Cookie)
		if valid && err == nil {
			membership = DriveMembershipView{VIP: summary.VIP, VIPCheckedAt: summary.CheckedAt}
		}
	} else {
		valid, err = s.checker.CheckCookie(probe, a.Cookie)
	}
	verified := err == nil && valid
	if verified && !a.Primary {
		err = s.drive.ValidateCacheParent(probe, a.PlaybackParentCID, a.Cookie)
	}
	switch {
	case errors.Is(err, p115.ErrShareLoginRequired) || err == nil && !valid:
		v.State, v.Message = "invalid_login", "登录已失效，请重新登录"
		membership = DriveMembershipView{}
		verified = false
	case errors.Is(err, p115.ErrPlaybackDirectory):
		v.State, v.Message = "invalid_directory", "目录暂不可用，请检查目录及账号"
	case err != nil:
		v.State, v.Message = "error", "暂时无法检查网盘登录或目录，请稍后刷新"
	}
	cancel()
	v.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	// 兼容独立提供会员资料的检查器，附加查询失败不能覆盖登录结果。
	if reader, canQuery := s.checker.(driveMembershipQuerier); personal && !canCombine && canQuery && verified {
		infoCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		summary, verified, queryErr := reader.QueryMembership(infoCtx, a.Cookie)
		cancel()
		membership.VIPCheckedAt = time.Now().UTC().Format(time.RFC3339)
		if queryErr == nil && verified {
			membership.VIP = summary.VIP
			membership.VIPCheckedAt = summary.CheckedAt
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	current, err = s.accounts.Get(a.ID)
	if err != nil || driveHealthFingerprint(current) != fingerprint {
		return nil
	}
	s.driveHealthMu.Lock()
	if s.driveHealthEpoch == epoch {
		s.driveHealth[a.ID] = driveHealthEntry{fingerprint: fingerprint, view: v, membership: membership}
	}
	s.driveHealthMu.Unlock()
	return nil
}

func (s *MemberPlaybackService) CheckPersonalDrive(ctx context.Context, id string) error {
	a := s.personalAccount(s.record(id))
	if a.Cookie == "" {
		return nil
	}
	check, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return s.refreshDriveHealth(check, a, true)
}
