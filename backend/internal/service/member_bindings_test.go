package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

func bindingFixture(t *testing.T) (*MemberPlaybackService, *memberTestRemote, string, string) {
	t.Helper()
	s, f, id := memberFixture(t)
	alt := strings.Repeat("c", 32)
	f.users[alt] = emby.ManagedUser{ID: alt, Name: "second", Policy: map[string]any{"IsDisabled": false, "IsAdministrator": false, "EnableMediaPlayback": true, "EnableContentDownloading": true, "EnablePlaybackRemuxing": true, "EnabledFolders": []string{"other"}}}
	return s, f, id, alt
}
func bindingMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMemberBindingPortalRevocation(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	auth := NewPortalAuth(s.db, "admin", "admin", "secret")
	auth.Members = s
	owner, _, err := auth.Login(ctx, "reader", "password123")
	bindingMust(t, err)
	if _, err := s.BindEmbyWithPassword(ctx, id, "second", "wrong", false); err == nil {
		t.Fatal("接受错误密码")
	}
	f.users[alt].Policy["IsAdministrator"] = true
	if _, err := s.BindEmbyWithPassword(ctx, id, "second", "password123", false); err == nil {
		t.Fatal("接受自助关联管理员")
	}
	f.users[alt].Policy["IsAdministrator"] = false
	b, err := s.BindEmbyWithPassword(ctx, id, "second", "password123", false)
	bindingMust(t, err)
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "password123") || b.LoginAllowed {
		t.Fatal("关联泄露凭据或默认允许登录")
	}
	if _, _, err := auth.Login(ctx, "second", "password123"); !errors.Is(err, ErrLogin) {
		t.Fatal(err)
	}
	if s.record(embyProfileID("server", alt)).UserID != "" {
		t.Fatal("关联登录建立了独立成员")
	}
	on, off := true, false
	for _, change := range []*bool{&off, nil} {
		_, err = s.ChangePersonalEmbyBinding(ctx, id, "server", alt, &on)
		bindingMust(t, err)
		token, u, err := auth.Login(ctx, "second", "password123")
		bindingMust(t, err)
		if u.ID != id || u.BoundEmbyID != alt {
			t.Fatal(u)
		}
		now := time.Now()
		old, err := auth.signSession(u, now.Add(-6*24*time.Hour-time.Hour), now.Add(-6*24*time.Hour-time.Hour))
		bindingMust(t, err)
		_, renew, err := auth.Session(ctx, old)
		bindingMust(t, err)
		if renew == "" {
			t.Fatal("未续期")
		}
		for _, field := range []string{"IsDisabled", "IsAdministrator"} {
			f.users[alt].Policy[field] = true
			if _, err := auth.Authenticate(ctx, token); !errors.Is(err, ErrLogin) {
				t.Fatal(field, err)
			}
			f.users[alt].Policy[field] = false
		}
		_, err = s.ChangeEmbyBinding(ctx, id, "server", alt, change)
		bindingMust(t, err)
		for _, value := range []string{token, renew} {
			if _, err := auth.Authenticate(ctx, value); !errors.Is(err, ErrLogin) {
				t.Fatal("旧会话未失效", err)
			}
		}
		_, err = auth.Authenticate(ctx, owner)
		bindingMust(t, err)
	}
}

func TestMemberBindingPlayback(t *testing.T) {
	for _, source := range []string{"primary", "personal", "assigned"} {
		t.Run(source, func(t *testing.T) {
			s, f, id, alt := bindingFixture(t)
			ctx := context.Background()
			account := memberTestPrimary(t, s)
			switch source {
			case "assigned":
				account = memberTestPool(t, s)
			case "personal":
				memberScan(t, s, id)
				account = s.record(id).AccountID
				if _, err := s.BindEmbyAccount(ctx, id, alt, false, false); err == nil {
					t.Fatal("未确认个人网盘共享")
				}
			}
			bindingMust(t, s.SetSource(ctx, id, source, ""))
			bindingMust(t, s.SetPlaybackSettings(ctx, true, nil))
			r := s.record(id)
			_, err := s.BindEmbyAccount(ctx, id, alt, false, true)
			bindingMust(t, err)
			bindingMust(t, s.AuthorizeLogin(ctx, r.EmbyURL, alt, "second"))
			f.users[r.EmbyID].Policy["EnablePlaybackRemuxing"] = true
			if s.IsPoolUser(r.EmbyURL, alt) != (source == "assigned") {
				t.Fatal("池主体错误")
			}
			for _, download := range []bool{false, true} {
				req := WithPoolRequest(ctx, PoolRequest{Session: "client", Download: download, Item: "film"})
				a, err := s.BeginMediaAuthorization(req, r.EmbyURL, alt, download, nil)
				bindingMust(t, err)
				if a.record.UserID != id || a.account.ID != account || a.actualID != alt {
					t.Fatal("来源或身份错误")
				}
				if source == "assigned" && a.PoolSelection(PlaybackCacheSnapshot{}).binding.UserID != alt {
					t.Fatal("池缓存身份错误")
				}
				if source == "personal" {
					cache := &PlaybackCache{Members: s, accounts: s.accounts}
					selection, err := cache.Snapshot().Select(r.EmbyURL, alt)
					bindingMust(t, err)
					if selection == nil || selection.binding.UserID != alt || !a.MatchesSelection(P115Account{}, selection) || !s.SelectionMatches(alt, selection) {
						t.Fatal("个人缓存身份错误")
					}
				}
				key := "EnableMediaPlayback"
				if download {
					key = "EnableContentDownloading"
				}
				f.users[alt].Policy[key] = false
				a.checkedAt = time.Now().Add(-time.Minute)
				if a.Revalidate(ctx) == nil {
					t.Fatal("慢请求套用了主账号权限")
				}
				bindingMust(t, a.Close())
				if _, err := s.BeginMediaAuthorization(req, r.EmbyURL, alt, download, nil); err == nil {
					t.Fatal("未拒绝无权限关联账号")
				}
				f.users[alt].Policy[key] = true
			}
			if f.users[alt].Policy["EnablePlaybackRemuxing"] != false || f.users[r.EmbyID].Policy["EnablePlaybackRemuxing"] != true {
				t.Fatal("原文件限制对象错误")
			}
			f.users[alt].Policy["IsDisabled"] = true
			if s.AuthorizeNegotiation(ctx, r.EmbyURL, alt) == nil {
				t.Fatal("未拒绝停用账号")
			}
			f.users[alt].Policy["IsDisabled"] = false
			if s.record(embyProfileID("server", alt)).UserID != "" {
				t.Fatal("播放建立了独立档案")
			}
			_, err = s.SetMemberProxyPlayback(ctx, id, false, 0)
			bindingMust(t, err)
			if s.AuthorizeNegotiation(ctx, r.EmbyURL, alt) == nil {
				t.Fatal("未遵守主成员反代开关")
			}
		})
	}
}

func TestMemberBindingPoolEvents(t *testing.T) {
	s, _, id, alt := bindingFixture(t)
	ctx := context.Background()
	memberTestPrimary(t, s)
	memberTestPool(t, s)
	bindingMust(t, s.SetSource(ctx, id, "assigned", ""))
	r := s.record(id)
	_, err := s.BindEmbyAccount(ctx, id, alt, false, false)
	bindingMust(t, err)
	issue := func(user, device string) error {
		req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Device: device, Client: "client", Session: "same", PlaySession: "play", Item: "movie"}))
		defer holder.Close()
		a, err := s.BeginMediaAuthorization(req, r.EmbyURL, user, false, nil)
		if err != nil {
			return err
		}
		defer a.Close()
		if a.userLease.Record.UserID != id || a.poolLease.Record.UserID != id || a.userLease.Record.ObservationKey != DirectLinkKey("pool-observation", "server", user, "play", "movie") || a.poolLease.Record.ObservationKey != a.userLease.Record.ObservationKey {
			t.Fatal("租约或观测键未匹配")
		}
		return a.Commit(req)
	}
	bindingMust(t, issue(r.EmbyID, "first"))
	bindingMust(t, issue(alt, "second"))
	if len(s.Pool.doc.Assignments) != 1 || s.Pool.doc.Assignments[id].UID != "700" || len(s.UserPlayback.doc.Leases) != 2 {
		t.Fatal("同一成员重复分配或会话被合并")
	}
	ping := s.CapturePlaybackPing(r.EmbyURL, alt, "same")
	progress := s.CapturePlaybackEvent(r.EmbyURL, alt, "same", "client", "movie", false)
	fallback := s.CapturePlaybackEvent(r.EmbyURL, alt, "", "client", "movie", true)
	other := s.CapturePlaybackPing(r.EmbyURL, r.EmbyID, "same")
	if !ping.Matched() || !other.Matched() || ping.key == other.key || progress.key != ping.key || fallback.key != ping.key || len(progress.poolGenerations) != 1 {
		t.Fatal("事件串号")
	}
	bindingMust(t, s.ApplyPlaybackEvent(ctx, ping, false))
	bindingMust(t, s.ApplyPlaybackEvent(ctx, progress, false))
	for _, l := range s.UserPlayback.doc.Leases {
		if l.EventKey == ping.key && l.LastPlaybackAt == 0 {
			t.Fatal("心跳未刷新")
		}
	}
	bindingMust(t, s.ApplyPlaybackEvent(ctx, progress, true))
	if len(s.UserPlayback.doc.Leases) != 1 || s.CapturePlaybackPing(r.EmbyURL, alt, "same").Matched() || !s.CapturePlaybackPing(r.EmbyURL, r.EmbyID, "same").Matched() {
		t.Fatal("停止影响了其他账号")
	}
	for _, l := range s.Pool.doc.Leases {
		if l.Stopped != (l.SessionKey == progress.key) {
			t.Fatal("池租约释放错误")
		}
	}
	bindingMust(t, s.UserPlayback.ConfigureDevicePolicy(ctx, model.PlaybackDevicePolicy{Mode: DevicePolicyHeartbeat}))
	if err := issue(alt, "second"); !errors.Is(err, ErrPlaybackDeviceConflict) {
		t.Fatal("换号绕过单设备策略", err)
	}
}

func TestMemberBindingConflicts(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	main := s.record(id)
	candidate, err := s.ObserveUser(ctx, s.emby.snapshot(), f.users[alt])
	bindingMust(t, err)
	base := s.record(candidate.ID)
	reject := func(owner, target string) {
		t.Helper()
		if _, err := s.BindEmbyAccount(ctx, owner, target, false, true); err == nil {
			t.Fatal("未拒绝冲突", owner, target)
		}
	}
	reject(id, main.EmbyID)
	for _, change := range []func(*model.MemberPlayback){
		func(r *model.MemberPlayback) { r.PlaybackOnly = true; r.ChildRevoked = true },
		func(r *model.MemberPlayback) { r.Suspended = true },
		func(r *model.MemberPlayback) { r.ProxyPlaybackDisabled = true },
		func(r *model.MemberPlayback) { r.Source = "personal" },
		func(r *model.MemberPlayback) { r.AccountID = "personal" },
		func(r *model.MemberPlayback) { r.PendingAccountID = "pending" },
	} {
		r := base
		change(&r)
		bindingMust(t, s.save(ctx, r))
		reject(id, alt)
	}
	bindingMust(t, s.save(ctx, base))
	third := strings.Repeat("d", 32)
	f.users[third] = emby.ManagedUser{ID: third, Name: "third", Policy: map[string]any{"IsAdministrator": false}}
	_, err = s.BindEmbyAccount(ctx, id, alt, false, true)
	bindingMust(t, err)
	reject(embyProfileID("server", third), alt)
	reject(candidate.ID, third)
	reject(embyProfileID("server", third), main.EmbyID)
	if s.EditMember(ctx, candidate.ID, MemberEditInput{}) == nil {
		t.Fatal("允许独立编辑")
	}
	if _, err := s.SetMemberProxyPlayback(ctx, candidate.ID, false, 0); err == nil {
		t.Fatal("允许独立暂停")
	}
	if _, err := s.ChangeEmbyBinding(ctx, candidate.ID, "server", alt, nil); err == nil {
		t.Fatal("越权解绑")
	}
	for _, blocked := range []string{id, candidate.ID} {
		s.deleting[blocked] = true
		if s.AuthorizeNegotiation(ctx, main.EmbyURL, alt) == nil {
			t.Fatal("删除围栏失效")
		}
		delete(s.deleting, blocked)
	}
}

func TestMemberBindingAdminAndChildRestrictions(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	admin := strings.Repeat("e", 32)
	adminID := embyProfileID("server", admin)
	f.users[admin] = emby.ManagedUser{ID: admin, Name: "manager", Policy: map[string]any{"IsAdministrator": true}}
	f.users[alt].Policy["IsAdministrator"] = true
	if _, err := s.BindEmbyAccount(ctx, adminID, alt, true, false); err == nil {
		t.Fatal("管理员开启了登录")
	}
	_, err := s.BindEmbyAccount(ctx, adminID, alt, false, false)
	bindingMust(t, err)
	on := true
	if _, err := s.ChangeEmbyBinding(ctx, adminID, "server", alt, &on); err == nil {
		t.Fatal("管理员关联开启了登录")
	}
	_, err = s.ChangeEmbyBinding(ctx, adminID, "server", alt, nil)
	bindingMust(t, err)
	f.users[alt].Policy["IsAdministrator"] = false
	bindingMust(t, s.SetChildLimit(ctx, id, 1))
	_, err = s.db.ReserveChild(ctx, model.ChildCreation{ID: "pending", OwnerID: id, ServerID: "server", EmbyID: alt, Started: true})
	bindingMust(t, err)
	if _, err = s.BindEmbyAccount(ctx, adminID, alt, false, false); err == nil {
		t.Fatal("创建中的子账号被关联")
	}
	if _, err = s.BindEmbyAccount(ctx, embyProfileID("server", alt), s.record(id).EmbyID, false, true); err == nil {
		t.Fatal("创建中的子账号成为主成员")
	}
	bindingMust(t, s.SetSource(ctx, id, "primary", ""))
	if _, err = s.BindEmbyAccount(ctx, adminID, s.record(id).EmbyID, false, false); err == nil {
		t.Fatal("有创建中子账号的成员被关联")
	}
}

func TestMemberBindingMoveReloadAndArchive(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	_, err := s.BindEmbyAccount(ctx, id, alt, false, true)
	bindingMust(t, err)
	user := f.users[alt]
	user.Name = "new-name"
	f.users[alt] = user
	_, err = s.AdminMemberDirectory(ctx)
	bindingMust(t, err)
	s.emby.config.URL = "http://moved"
	bindingMust(t, s.syncEmbyAddress(ctx, "server", "http://moved"))
	key := embyProfileID("server", alt)
	b := s.binding(key)
	if b.EmbyName != user.Name || b.EmbyURL != "http://moved" {
		t.Fatal(b)
	}
	reload, err := NewMemberPlayback(ctx, s.db, s.accounts, s.emby, f, f, f)
	bindingMust(t, err)
	if reload.binding(key) != b || reload.playbackRecord("server", alt).UserID != id {
		t.Fatal("重启后未恢复绑定")
	}
	s.emby.Logs = &GenerationLogs{}
	s.emby.config.ServerID = "replacement"
	result, err := reload.ArchiveForeignServers(ctx, "replacement")
	bindingMust(t, err)
	if result.Archived.Bindings != 1 || len(reload.bindingList()) != 0 || result.ForeignServer.HasForeign {
		t.Fatal(result)
	}
}

func TestMemberBindingInFlightRevocation(t *testing.T) {
	s, _, id, alt := bindingFixture(t)
	ctx := context.Background()
	memberTestPrimary(t, s)
	bindingMust(t, s.SetSource(ctx, id, "primary", ""))
	_, err := s.BindEmbyAccount(ctx, id, alt, false, false)
	bindingMust(t, err)
	a, err := s.BeginMediaAuthorization(ctx, "http://emby", alt, false, nil)
	bindingMust(t, err)
	defer a.Close()
	if s.memberUses[id] != 1 || s.memberUses[embyProfileID("server", alt)] != 1 {
		t.Fatal("缺失删除围栏")
	}
	_, err = s.ChangeEmbyBinding(ctx, id, "server", alt, nil)
	bindingMust(t, err)
	if !errors.Is(a.CheckCurrent(ctx), ErrAccountChanged) {
		t.Fatal("解绑后旧授权仍可用")
	}
}

func TestMemberBindingDeletion(t *testing.T) {
	for _, deleteOwner := range []bool{true, false} {
		s, f, id, alt := bindingFixture(t)
		ctx := context.Background()
		remote := deletionClient(s, f)
		_, err := s.BindEmbyAccount(ctx, id, alt, false, true)
		bindingMust(t, err)
		target, want := id, s.record(id).EmbyID
		if !deleteOwner {
			target, want = embyProfileID("server", alt), alt
		}
		_, err = s.DeleteMember(ctx, deletionInput(t, s, target), "admin")
		bindingMust(t, err)
		list, err := s.db.MemberEmbyBindings(ctx)
		bindingMust(t, err)
		if len(list) != 0 || len(s.bindingList()) != 0 || len(remote.deleted) != 1 || remote.deleted[0] != want {
			t.Fatal("关联账号被级联删除或未解绑", remote.deleted)
		}
	}
}
