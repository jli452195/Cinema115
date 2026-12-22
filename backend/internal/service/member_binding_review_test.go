package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

func TestMemberBindingCapabilities(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	target := embyProfileID("server", alt)
	view := func(id string) MemberPlaybackAdminView {
		t.Helper()
		list, err := s.AdminMemberDirectory(ctx)
		bindingMust(t, err)
		for _, v := range list {
			if v.UserID == id {
				return v
			}
		}
		t.Fatal("缺少用户")
		return MemberPlaybackAdminView{}
	}
	if v := view(id); !v.HasPersonalDrive || v.BindableAsSecondary {
		t.Fatal("个人来源状态错误")
	}
	if v := view(target); v.HasPersonalDrive || !v.BindableAsSecondary {
		t.Fatal("普通候选不可用")
	}
	f.users[alt].Policy["IsDisabled"] = true
	if view(target).BindableAsSecondary {
		t.Fatal("已停用账号可选")
	}
	f.users[alt].Policy["IsDisabled"] = false
	r := s.record(target)
	r.PendingAccountID = "private-pending"
	bindingMust(t, s.save(ctx, r))
	if v := view(target); v.BindableAsSecondary || !v.HasPersonalDrive || v.PendingAccountID != "" {
		t.Fatal("待绑定网盘未提示或泄露配置")
	}
	r.PendingAccountID = ""
	bindingMust(t, s.save(ctx, r))
	bindingMust(t, s.SetSource(ctx, id, "primary", ""))
	_, err := s.BindEmbyAccount(ctx, id, alt, true, true)
	if !errors.Is(err, errAdminBindingLogin) {
		t.Fatal(err)
	}
	_, err = s.BindEmbyAccount(ctx, id, alt, false, true)
	bindingMust(t, err)
	if view(id).BindableAsSecondary || view(target).BindableAsSecondary {
		t.Fatal("已有关联的账号仍可被选中")
	}
	on, off := true, false
	_, err = s.ChangeEmbyBinding(ctx, id, "server", alt, &on)
	if !errors.Is(err, errAdminBindingLogin) {
		t.Fatal(err)
	}
	_, err = s.ChangePersonalEmbyBinding(ctx, id, "server", alt, &on)
	bindingMust(t, err)
	owner := s.record(id)
	owner.Suspended = true
	bindingMust(t, s.save(ctx, owner))
	if v := s.View(id); v.CanBindEmby || !v.CanManageBindings {
		t.Fatal("已暂停的主成员不能管理已有绑定")
	}
	_, err = s.ChangePersonalEmbyBinding(ctx, id, "server", alt, &off)
	bindingMust(t, err)
	if s.binding(target).LoginAllowed {
		t.Fatal("关闭失败")
	}
	_, err = s.ChangePersonalEmbyBinding(ctx, id, "server", alt, nil)
	bindingMust(t, err)
	if s.binding(target).MemberID != "" {
		t.Fatal("解绑失败")
	}
}

type bindingLookupFailure struct {
	*memberTestRemote
	target  string
	failure error
}

func (f *bindingLookupFailure) ManagedUser(ctx context.Context, id string) (emby.ManagedUser, error) {
	if id == f.target {
		return emby.ManagedUser{}, f.failure
	}
	return f.memberTestRemote.ManagedUser(ctx, id)
}

func TestMemberBindingTemporaryAuthFailure(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	_, err := s.BindEmbyWithPassword(ctx, id, "second", "password123", true)
	bindingMust(t, err)
	auth := NewPortalAuth(s.db, "", "", "secret")
	auth.Members = s
	token, _, err := auth.Login(ctx, "second", "password123")
	bindingMust(t, err)
	remote := &bindingLookupFailure{memberTestRemote: f, target: alt}
	s.NewEmby = func(string, string) memberEmbyClient { return remote }
	for _, tc := range []struct{ upstream, want error }{
		{context.DeadlineExceeded, ErrAuthUnavailable},
		{&emby.HTTPError{StatusCode: 503}, ErrAuthUnavailable},
		{&emby.HTTPError{StatusCode: 404}, ErrLogin},
	} {
		remote.failure = tc.upstream
		if _, err := auth.Authenticate(ctx, token); !errors.Is(err, tc.want) {
			t.Fatal(tc.upstream, err)
		}
	}
}

// 真实登录摘要、授权、设备接替、两份租约和绑定变更走同一条链路。
func TestMemberBindingActorLeaseRetirement(t *testing.T) {
	for _, action := range []string{"unbind", "delete"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			s, f, id, alt := bindingFixture(t)
			memberTestPrimary(t, s)
			memberTestPool(t, s)
			bindingMust(t, s.SetSource(ctx, id, "assigned", ""))
			r := s.record(id)
			remote := deletionClient(s, f)
			identities, err := NewEmbyPlaybackIdentities(nil)
			bindingMust(t, err)
			bindingMust(t, identities.RememberDevice(r.EmbyURL, "main", r.EmbyID, "tv", "client"))
			bindingMust(t, identities.RememberDevice(r.EmbyURL, "alt", alt, "tv", "client"))
			bindingMust(t, identities.RememberDevice(r.EmbyURL, "different", alt, "phone", "client"))
			if playbackDeviceForMember(r.ServerID, id, identities.Device(r.EmbyURL, "main")) == playbackDeviceForMember(r.ServerID, embyProfileID("server", alt), identities.Device(r.EmbyURL, "alt")) {
				t.Fatal("不同主成员设备摘要未隔离")
			}
			if playbackDeviceForMember("server", id, "legacy-digest") != "legacy-digest" {
				t.Fatal("旧设备摘要变化")
			}
			bindingMust(t, s.UserPlayback.ConfigureDevicePolicy(ctx, model.PlaybackDevicePolicy{Mode: DevicePolicyHeartbeat}))
			issue := func(token string) error {
				req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Session: token, Device: identities.Device(r.EmbyURL, token), Client: token, PlaySession: "session", Item: "movie"}))
				defer holder.Close()
				a, err := s.BeginMediaAuthorization(req, r.EmbyURL, identities.UserID(r.EmbyURL, token), false, nil)
				if err != nil {
					return err
				}
				defer a.Close()
				return a.Commit(req)
			}
			bindingMust(t, issue("main"))
			bindingMust(t, issue("alt"))
			assertOnlyOwner := func() {
				t.Helper()
				users, err := s.db.UserPlayback(ctx)
				bindingMust(t, err)
				pool, err := s.db.PlaybackPool(ctx)
				bindingMust(t, err)
				if len(users.Leases) != 1 || len(pool.Leases) != 1 || len(s.UserPlayback.doc.Leases) != 1 || len(s.Pool.doc.Leases) != 1 || pool.Assignments[id].UID != "700" {
					t.Fatal("未精确退休副号租约", len(users.Leases), len(pool.Leases))
				}
				for _, l := range users.Leases {
					if l.ActorEmbyID != r.EmbyID || l.UserID != id || l.BindingVersion != 0 {
						t.Fatal("主成员租约被误删")
					}
				}
				for _, l := range pool.Leases {
					if l.ActorEmbyID != r.EmbyID || l.UserID != id || l.BindingVersion != 0 {
						t.Fatal("主成员池租约被误删")
					}
				}
			}
			b, err := s.BindEmbyAccount(ctx, id, alt, false, false)
			bindingMust(t, err)
			assertOnlyOwner()
			bindingMust(t, issue("alt"))
			if err := issue("different"); !errors.Is(err, ErrPlaybackDeviceConflict) {
				t.Fatal("异设备未被阻止", err)
			}
			if len(s.Pool.doc.Leases) != 2 || len(s.UserPlayback.doc.Leases) != 2 {
				t.Fatal("同一设备切换账号丢失会话")
			}
			slots := map[string]bool{}
			var oldUser model.UserPlaybackLease
			var oldPool model.PlaybackPoolLease
			for _, l := range s.Pool.doc.Leases {
				slots[l.SlotKey] = true
				if l.ActorEmbyID == alt {
					oldPool = l
				}
			}
			for _, l := range s.UserPlayback.doc.Leases {
				if l.ActorEmbyID == alt {
					oldUser = l
				}
			}
			if len(slots) != 1 || slots[""] || oldUser.BindingVersion != b.CreatedAt || oldPool.BindingVersion != b.CreatedAt {
				t.Fatal("同一播放器重复占位或代次错误")
			}
			oldEvent := s.CapturePlaybackPing(r.EmbyURL, alt, "alt")
			if !oldEvent.Matched() {
				t.Fatal("关联心跳未命中")
			}
			if action == "delete" {
				_, err = s.DeleteMember(ctx, deletionInput(t, s, embyProfileID("server", alt)), "admin")
				bindingMust(t, err)
				if len(remote.deleted) != 1 || remote.deleted[0] != alt {
					t.Fatal("删除对象错误")
				}
			} else {
				_, err = s.ChangeEmbyBinding(ctx, id, "server", alt, nil)
				bindingMust(t, err)
			}
			bindingMust(t, s.ApplyPlaybackEvent(ctx, oldEvent, false))
			assertOnlyOwner()
			if s.CapturePlaybackEvent(r.EmbyURL, alt, "alt", "alt", "movie", false).Matched() {
				t.Fatal("解绑后仍命中")
			}
			if action == "unbind" {
				_, err = s.BindEmbyAccount(ctx, id, alt, false, false)
				bindingMust(t, err)
				// 模拟从历史文档恢复的旧租约，即使上游观测键相同也不得续租。
				s.UserPlayback.doc.Leases[oldUser.Key] = oldUser
				s.Pool.doc.Leases[oldPool.Key] = oldPool
				if s.CapturePlaybackPing(r.EmbyURL, alt, "alt").Matched() || s.CapturePlaybackEvent(r.EmbyURL, alt, "alt", "alt", "movie", false).Matched() {
					t.Fatal("改绑后误命中旧代次")
				}
				now := time.Now().Add(90 * time.Second)
				s.Pool.now = func() time.Time { return now }
				s.UserPlayback.now = func() time.Time { return now }
				session := emby.PlaybackSession{UserID: alt, PlaySessionID: "session", LastPlaybackCheckIn: now}
				session.NowPlayingItem.ID = "movie"
				s.NewEmby = func(string, string) memberEmbyClient {
					return &phaseOneRemote{memberEmbyClient: f, sessions: []emby.PlaybackSession{session}}
				}
				s.reconcilePoolSessions(ctx)
				if s.Pool.doc.Leases[oldPool.Key].ExpiresAt != oldPool.ExpiresAt || s.UserPlayback.doc.Leases[oldUser.Key].LastPlaybackAt != oldUser.LastPlaybackAt {
					t.Fatal("旧观测键续租")
				}
			}
		})
	}
}
