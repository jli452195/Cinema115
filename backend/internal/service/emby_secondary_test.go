package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

const secondaryTestKey = "test-side-unique-credential"

func secondaryTestServer(t *testing.T, id string) *httptest.Server {
	t.Helper()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != secondaryTestKey {
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/emby/System/Info":
			fmt.Fprintf(w, `{"Id":%q,"ServerName":"test"}`, id)
		case "/emby/Users":
			_ = json.NewEncoder(w).Encode([]emby.User{{ID: strings.Repeat("a", 32), Name: "first"}, {ID: strings.Repeat("c", 32), Name: "second"}})
		case "/emby/Library/VirtualFolders":
			fmt.Fprint(w, `[{"ItemId":"library"}]`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(h.Close)
	return h
}
func secondaryTestInput(t *testing.T, url string) SecondaryEmbyInput {
	enabled, name, port := true, "副服", proxyFreePort(t)
	return SecondaryEmbyInput{Name: &name, URL: &url, APIKey: secondaryTestKey, ProxyPort: &port, ProxyEnabled: &enabled}
}
func secondaryFixture(t *testing.T) (*SecondaryEmbyService, *memberTestRemote, *memberTestRemote, string, *secondaryInstance) {
	t.Helper()
	ctx := context.Background()
	m, main, id := memberFixture(t)
	p := foreignServerProxy(t, m)
	var err error
	m.emby.secrets, err = NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "test")
	bindingMust(t, err)
	m.emby.db = m.db
	s, err := NewSecondaryEmbyService(ctx, m, p, 3002)
	bindingMust(t, err)
	t.Cleanup(s.Close)
	h := secondaryTestServer(t, "side")
	key, err := s.Save(ctx, "", secondaryTestInput(t, h.URL))
	bindingMust(t, err)
	uid := m.record(id).EmbyID
	side := &memberTestRemote{users: map[string]emby.ManagedUser{uid: {ID: uid, Name: "other", Policy: map[string]any{"EnableMediaPlayback": true, "EnableContentDownloading": true, "EnablePlaybackRemuxing": true}}}}
	m.NewEmby = func(url, key string) memberEmbyClient {
		if url == m.emby.config.URL {
			return main
		}
		if key != secondaryTestKey {
			t.Fatal("副服密钥错误")
		}
		return side
	}
	return s, main, side, id, s.get(key)
}

func TestSecondaryEmbyIgnoresLegacyDebug(t *testing.T) {
	s, _, _, _, side := secondaryFixture(t)
	legacy := *side
	legacy.Debug = true
	if legacy.proxyConfig().Debug {
		t.Fatal("副服旧调试配置不应成为请求默认值")
	}
	on := true
	_, err := s.Save(context.Background(), side.ID, SecondaryEmbyInput{Debug: &on})
	bindingMust(t, err)
	if s.get(side.ID).Debug || side.proxy.Status().Config.Debug {
		t.Fatal("旧客户端提交的副服调试开关不应生效")
	}
}

func TestSecondaryEmbyRequiresFreshKeyWhenMoving(t *testing.T) {
	ctx := context.Background()
	s, _, _, _, side := secondaryFixture(t)
	var requests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-Emby-Token") != "replacement-key" {
			t.Error("换址请求未使用本次提供的新密钥")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"Id":"side"}`)
	}))
	defer target.Close()
	const want = "更换副 Emby 地址时请重新填写 API Key"
	if _, err := s.Test(ctx, side.ID, target.URL, " "); err == nil || err.Error() != want {
		t.Fatal("换址测试未拒绝空密钥", err)
	}
	if _, err := s.Save(ctx, side.ID, SecondaryEmbyInput{URL: &target.URL}); err == nil || err.Error() != want {
		t.Fatal("换址保存未拒绝空密钥", err)
	}
	if requests.Load() != 0 || s.get(side.ID) != side {
		t.Fatal("未提供密钥时不应访问新地址或修改副服配置")
	}
	same := side.URL + "/emby/"
	_, err := s.Test(ctx, side.ID, same, "")
	bindingMust(t, err)
	_, err = s.Save(ctx, side.ID, SecondaryEmbyInput{URL: &same})
	bindingMust(t, err)
	_, err = s.Save(ctx, side.ID, SecondaryEmbyInput{URL: &target.URL, APIKey: "replacement-key"})
	bindingMust(t, err)
	if requests.Load() != 1 || s.get(side.ID).URL != target.URL {
		t.Fatal("显式提供密钥后未正常迁址")
	}
}

func TestSecondaryConfiguration(t *testing.T) {
	ctx := context.Background()
	s, _, _, id, x := secondaryFixture(t)
	m := s.members
	raw, err := json.Marshal(s.List())
	bindingMust(t, err)
	if bytes.Contains(raw, []byte(secondaryTestKey)) || !s.List()[0].Listening || x.DirectLinkCacheMinutes != 9 || x.DefaultSource != "primary" {
		t.Fatal("配置泄露或默认值错误")
	}
	rows, err := m.db.SecondaryServers(ctx)
	bindingMust(t, err)
	raw, err = json.Marshal(rows)
	bindingMust(t, err)
	if len(rows) != 1 || bytes.Contains(raw, []byte(secondaryTestKey)) || bytes.Contains(rows[0].Secret, []byte(secondaryTestKey)) {
		t.Fatal("未加密")
	}
	if _, err = s.Save(ctx, "", secondaryTestInput(t, x.URL)); err == nil {
		t.Fatal("副服重复")
	}
	if _, err = s.Save(ctx, "", secondaryTestInput(t, secondaryTestServer(t, "server").URL)); err == nil {
		t.Fatal("与主服重复")
	}
	if err = m.emby.Save(ctx, EmbyConfig{URL: x.URL, APIKey: secondaryTestKey, LibraryIDs: []string{"library"}}); err == nil || !strings.Contains(err.Error(), "副 Emby") {
		t.Fatal("主服可覆盖副服", err)
	}
	if err = m.ApplyProxy(ctx, s.main, EmbyProxyConfig{Port: x.ProxyPort}, nil); err == nil {
		t.Fatal("主反代允许占用副服端口")
	}
	other := secondaryTestServer(t, "another")
	in := secondaryTestInput(t, other.URL)
	if _, err = s.Save(ctx, x.ID, in); err == nil {
		t.Fatal("改址接受新服务编号")
	}
	for _, port := range []int{3002, 8097, x.ProxyPort, other.Listener.Addr().(*net.TCPAddr).Port, 1023, 65536} {
		in.ProxyPort = &port
		if _, err = s.Save(ctx, "", in); err == nil {
			t.Fatal("端口冲突", port)
		}
	}
	occupied, err := net.Listen("tcp", ":0")
	bindingMust(t, err)
	defer occupied.Close()
	busy := occupied.Addr().(*net.TCPAddr).Port
	if _, err = s.Save(ctx, x.ID, SecondaryEmbyInput{ProxyPort: &busy}); err == nil || s.get(x.ID) != x || !s.List()[0].Listening {
		t.Fatal("监听失败丢失原配置")
	}
	_, err = m.BindEmbyAccount(ctx, id, m.record(id).EmbyID, false, true, "side")
	bindingMust(t, err)
	moved := secondaryTestServer(t, "side")
	zero := 0
	_, err = s.Save(ctx, x.ID, SecondaryEmbyInput{URL: &moved.URL, APIKey: secondaryTestKey, DirectLinkCacheMinutes: &zero})
	bindingMust(t, err)
	if s.get(x.ID).DirectLinkCacheMinutes != 0 || m.bindingList()[0].EmbyURL != moved.URL {
		t.Fatal("改址失败")
	}
	bindingMust(t, m.db.SaveEmbyProfile(ctx, model.PortalUser{ID: "historical", ServerID: "old", EmbyID: "gone"}))
	result, err := m.ArchiveForeignServers(ctx, "server")
	bindingMust(t, err)
	saved, err := m.db.MemberEmbyBindings(ctx)
	bindingMust(t, err)
	if result.Archived.Members != 1 || result.ForeignServer.HasForeign || len(saved) != 1 || saved[0].EmbyURL != moved.URL || s.List()[0].BindingCount != 1 {
		t.Fatal("主服归档破坏副服关联")
	}
	s.Close()
	restored, err := NewSecondaryEmbyService(ctx, m, s.main, 3002)
	bindingMust(t, err)
	defer restored.Close()
	if !restored.List()[0].Listening || restored.get(x.ID).apiKey != secondaryTestKey {
		t.Fatal("重启未恢复")
	}
}

func TestSecondaryMemberAuthorization(t *testing.T) {
	for _, source := range []string{"primary", "assigned", "personal"} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			s, main, side, id, x := secondaryFixture(t)
			m := s.members
			uid := m.record(id).EmbyID
			account := m.accounts.PrimaryID()
			if source == "assigned" {
				account = memberTestPool(t, m)
			}
			if source == "personal" {
				memberScan(t, m, id)
				account = m.record(id).AccountID
				if _, err := m.BindEmbyAccount(ctx, id, uid, false, false, x.ServerID); err == nil {
					t.Fatal("未确认共享")
				}
			}
			bindingMust(t, m.SetSource(ctx, id, source, ""))
			b, err := m.BindEmbyAccount(ctx, id, uid, false, true, x.ServerID)
			bindingMust(t, err)
			if !b.IsSecondary || b.ServerName != x.Name || b.LoginAllowed || len(m.AdminMembers()) != 1 {
				t.Fatal("副服绑定展示错误")
			}
			raw, err := json.Marshal(m.View(id))
			bindingMust(t, err)
			if bytes.Contains(raw, []byte(x.URL)) || !bytes.Contains(raw, []byte("secondaryServers")) {
				t.Fatal("个人中心暴露副服连接或缺选项")
			}
			on := true
			if _, err = m.ChangePersonalEmbyBinding(ctx, id, x.ServerID, uid, &on); err == nil {
				t.Fatal("允许跨服登录")
			}
			route := x.proxyConfig().PlaybackServer()
			bindingMust(t, m.AuthorizeLogin(ctx, route, uid, "other"))
			mainWrites := main.policyWrites
			main.users[uid].Policy["IsDisabled"] = true
			if _, err = m.AuthorizeMedia(ctx, route, uid, true); err == nil {
				t.Fatal("未执行副服下载开关")
			}
			_, err = s.Save(ctx, x.ID, SecondaryEmbyInput{AllowDownload: &on})
			bindingMust(t, err)
			if m.IsPoolUser(route, uid) != (source == "assigned") {
				t.Fatal("池归属错误")
			}
			for _, download := range []bool{false, true} {
				req := WithPoolRequest(ctx, PoolRequest{Session: "same", Item: "film", Download: download})
				a, err := m.BeginMediaAuthorization(req, route, uid, download, nil)
				bindingMust(t, err)
				if a.account.ID != account || a.record.UserID != id {
					t.Fatal("网盘错误")
				}
				if source == "personal" {
					cache := &PlaybackCache{Members: m, accounts: m.accounts}
					sel, err := cache.SnapshotForServer(route).Select(route, uid)
					bindingMust(t, err)
					if !a.MatchesSelection(P115Account{}, sel) {
						t.Fatal("副服个人网盘缓存错位")
					}
				}
				permission := "EnableMediaPlayback"
				if download {
					permission = "EnableContentDownloading"
				}
				side.users[uid].Policy[permission] = false
				a.checkedAt = time.Now().Add(-time.Minute)
				if a.Revalidate(req) == nil {
					t.Fatal("未重新验证副服权限")
				}
				if _, err = m.BeginMediaAuthorization(req, route, uid, download, nil); err == nil {
					t.Fatal("未拒绝无权限请求")
				}
				side.users[uid].Policy[permission] = true
				bindingMust(t, a.Close())
			}
			if main.policyWrites != mainWrites || side.users[uid].Policy["EnablePlaybackRemuxing"] != false {
				t.Fatal("禁转码目标错误")
			}
			main.users[uid].Policy["IsDisabled"] = false
			_, err = m.SetMemberProxyPlayback(ctx, id, false, 0)
			bindingMust(t, err)
			if m.AuthorizeNegotiation(ctx, route, uid) == nil {
				t.Fatal("主成员暂停后仍可播放")
			}
		})
	}
}

func TestSecondaryPoolEventsAndDelete(t *testing.T) {
	ctx := context.Background()
	s, _, _, id, x := secondaryFixture(t)
	m := s.members
	memberTestPool(t, m)
	bindingMust(t, m.SetSource(ctx, id, "assigned", ""))
	r := m.record(id)
	_, err := m.BindEmbyAccount(ctx, id, r.EmbyID, false, true, x.ServerID)
	bindingMust(t, err)
	m.ProxyStatus = func() EmbyProxyStatus {
		return EmbyProxyStatus{Listening: true, Config: EmbyProxyConfig{Enabled: true}}
	}
	side := x.proxyConfig().PlaybackServer()
	issue := func(route string) {
		req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Session: "same", Client: "client", Device: "player", PlaySession: "play", Item: "film"}))
		defer holder.Close()
		a, err := m.BeginMediaAuthorization(req, route, r.EmbyID, false, nil)
		bindingMust(t, err)
		defer a.Close()
		bindingMust(t, a.Commit(req))
	}
	issue(r.EmbyURL)
	issue(side)
	views := m.UserPlaybackSessions()
	var found bool
	for _, v := range views {
		if v.ActorServerID == x.ServerID && v.ActorServerName == x.Name && v.UserID == id {
			found = true
		}
	}
	if !found {
		t.Fatal("管理会话缺少实际副服或主成员信息")
	}
	main := m.CapturePlaybackPing(r.EmbyURL, r.EmbyID, "same")
	ping := m.CapturePlaybackPing(side, r.EmbyID, "same")
	stop := m.CapturePlaybackEvent(side, r.EmbyID, "same", "client", "film", false)
	if !main.Matched() || !ping.Matched() || stop.key != ping.key || ping.key == main.key || len(stop.poolGenerations) != 1 || len(m.UserPlayback.List()) != 2 || len(m.Pool.doc.Assignments) != 1 || m.Pool.doc.Assignments[id].UID != "700" {
		t.Fatal("同编号跨服会话混淆")
	}
	// 仅副服上报暂停，主服同编号同会话不能被副服观测续租。
	paused := true
	session := emby.PlaybackSession{UserID: r.EmbyID, PlaySessionID: "play", LastPlaybackCheckIn: time.Now()}
	session.PlayState.IsPaused = &paused
	session.NowPlayingItem.ID = "film"
	newClient := m.NewEmby
	m.NewEmby = func(url, key string) memberEmbyClient {
		remote := &phaseOneRemote{memberEmbyClient: newClient(url, key)}
		if url == x.URL {
			remote.sessions = []emby.PlaybackSession{session}
		}
		return remote
	}
	m.reconcilePoolSessions(ctx)
	for _, l := range m.UserPlayback.List() {
		if (l.ActorServerID == x.ServerID) != (l.PlaybackState == "paused") {
			t.Fatal("后台观测串服")
		}
	}
	bindingMust(t, m.ApplyPlaybackEvent(ctx, ping, false))
	bindingMust(t, m.ApplyPlaybackEvent(ctx, stop, true))
	if len(m.UserPlayback.List()) != 1 || !m.CapturePlaybackPing(r.EmbyURL, r.EmbyID, "same").Matched() {
		t.Fatal("误停主服会话")
	}
	issue(side)
	bindingMust(t, s.Delete(ctx, x.ID))
	if len(m.bindingList()) != 0 || len(m.Pool.doc.Leases) != 1 || len(m.UserPlayback.List()) != 1 || len(m.Pool.doc.Assignments) != 1 || m.CapturePlaybackPing(side, r.EmbyID, "same").Matched() {
		t.Fatal("删除未精确退休")
	}
	bindings, err := m.db.MemberEmbyBindings(ctx)
	bindingMust(t, err)
	if len(bindings) != 0 {
		t.Fatal("删除未落盘")
	}
}

func TestSecondaryUnbound(t *testing.T) {
	ctx := context.Background()
	s, _, _, id, x := secondaryFixture(t)
	m := s.members
	uid, route := m.record(id).EmbyID, x.proxyConfig().PlaybackServer()
	bindingMust(t, m.AuthorizeLogin(ctx, route, uid, "other"))
	for _, source := range []string{"primary", "deny", "assigned"} {
		_, err := s.Save(ctx, x.ID, SecondaryEmbyInput{DefaultSource: &source})
		bindingMust(t, err)
		req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Session: "test", Item: "movie"}))
		a, err := m.BeginMediaAuthorization(req, route, uid, false, nil)
		if source != "primary" && err == nil {
			t.Fatal("仅关联或空池回退主网盘")
		}
		if source == "assigned" {
			memberTestPool(t, m)
			a, err = m.BeginMediaAuthorization(req, route, uid, false, nil)
			bindingMust(t, err)
			if a.account.Primary || !m.IsPoolUser(route, uid) {
				t.Fatal("未选中动态池")
			}
			bindingMust(t, a.Commit(req))
			if !m.CapturePlaybackPing(route, uid, "test").Matched() {
				t.Fatal("未命中独立播放主体")
			}
		}
		if source != "deny" {
			bindingMust(t, err)
			if a.record.UserID != embyProfileID(x.ServerID, uid) || a.record.Source != source {
				t.Fatal("临时主体错误")
			}
			bindingMust(t, a.Close())
		}
		holder.Close()
	}
	records, err := m.db.MemberPlaybackRecords(ctx)
	bindingMust(t, err)
	if len(records) != 1 || len(m.Records()) != 1 {
		t.Fatal("污染主服成员")
	}
	if _, err = m.db.PortalUser(ctx, embyProfileID(x.ServerID, uid)); err == nil {
		t.Fatal("建立了网站档案")
	}
	bindingMust(t, s.Delete(ctx, x.ID))
	if len(m.Pool.doc.Assignments) != 0 || len(m.UserPlayback.List()) != 0 {
		t.Fatal("遗留独立池分配或租约")
	}
}

func TestSecondaryRefreshQueues(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, _, _, _, x := secondaryFixture(t)
	primary := s.members.emby
	results := make(chan string, 10)
	serve := func(id string) string {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != secondaryTestKey {
				w.WriteHeader(401)
				return
			}
			switch r.URL.Path {
			case "/emby/System/Info":
				fmt.Fprintf(w, `{"Id":%q}`, id)
			case "/emby/Library/VirtualFolders":
				if id == "offline" {
					w.WriteHeader(503)
					return
				}
				fmt.Fprintf(w, `[{"ItemId":"lib","Locations":["/%s"]}]`, id)
			case "/emby/Items/lib/Refresh":
				results <- id
				w.WriteHeader(204)
			default:
				w.WriteHeader(404)
			}
		}))
		t.Cleanup(h.Close)
		return h.URL
	}
	primary.config = EmbyConfig{URL: serve("main"), APIKey: secondaryTestKey, ServerID: "main", RefreshAfterOrganize: true, RefreshPathMappings: "/out => /main"}
	primary.refreshWake = make(chan struct{}, 1)
	for _, id := range []string{"side", "offline", "disabled"} {
		url := serve(id)
		enabled, mapping := id != "disabled", "/out => /"+id
		in := secondaryTestInput(t, url)
		in.RefreshAfterOrganize = &enabled
		in.RefreshPathMappings = &mapping
		key := ""
		if id == "side" {
			key = x.ID
		}
		_, err := s.Save(ctx, key, in)
		bindingMust(t, err)
	}
	paths := []string{"/out/movie.mkv", "/out/movie.mkv"}
	primary.queueMediaRefresh(paths, embyScope(primary.config))
	for _, v := range s.instances() {
		if v.refresh.refreshCount != 0 {
			t.Fatal("补集外溢")
		}
	}
	primary.QueueMediaRefresh(paths)
	for _, v := range s.instances() {
		v.refresh.refreshMu.Lock()
		count := v.refresh.refreshCount
		v.refresh.refreshMu.Unlock()
		if v.RefreshAfterOrganize && count != 1 || !v.RefreshAfterOrganize && count != 0 {
			t.Fatal("刷新未去重或开关错误")
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); primary.runMediaRefresh(ctx, time.Millisecond) }()
	defer func() { cancel(); <-done }()
	seen := map[string]bool{}
	timeout := time.After(10 * time.Second)
	for len(seen) < 2 {
		select {
		case id := <-results:
			if id != "main" && id != "side" {
				t.Fatal(id)
			}
			seen[id] = true
		case <-timeout:
			t.Fatal("未刷新", seen)
		}
	}
}

func TestSecondaryForeignServerArchiveAndRebind(t *testing.T) {
	ctx := context.Background()
	s, main, side, oldID, x := secondaryFixture(t)
	m := s.members
	memberTestPool(t, m)
	first, second := m.record(oldID).EmbyID, strings.Repeat("c", 32)
	side.users[second] = emby.ManagedUser{ID: second, Name: "second", Policy: playbackRestrictions(map[string]any{"EnableMediaPlayback": true})}
	bindAndPlay := func(owner, uid string) {
		t.Helper()
		_, err := m.BindEmbyAccount(ctx, owner, uid, false, true, x.ServerID)
		bindingMust(t, err)
		req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Session: "same", PlaySession: "play", Item: "film"}))
		defer holder.Close()
		grant, err := m.BeginMediaAuthorization(req, x.route, uid, false, nil)
		bindingMust(t, err)
		defer grant.Close()
		bindingMust(t, grant.Commit(req))
	}
	bindingMust(t, m.SetSource(ctx, oldID, "assigned", ""))
	bindAndPlay(oldID, first)
	// 主服重建，两个主服中的同编号用户仍是独立身份。
	m.emby.config.ServerID, m.emby.config.URL = "B", "http://main-b"
	profile, err := m.ObserveUser(ctx, m.emby.snapshot(), main.users[first])
	bindingMust(t, err)
	current := m.record(profile.ID)
	current.Source = "assigned"
	bindingMust(t, m.save(ctx, current))
	bindAndPlay(current.UserID, second)
	before, err := m.ForeignServerSummary(ctx)
	bindingMust(t, err)
	if before.TotalMembers != 1 || before.TotalBindings != 1 || len(before.Servers) != 2 {
		t.Fatal("预览未包含失效副服关联", before)
	}
	if len(m.Pool.doc.Leases) != 2 || len(m.UserPlayback.List()) != 2 {
		t.Fatal("双服租约未建立")
	}
	result, err := m.ArchiveForeignServers(ctx, "B")
	bindingMust(t, err)
	if result.Archived.Bindings != 1 || result.ForeignServer.HasForeign || s.List()[0].BindingCount != 1 {
		t.Fatal("归档统计错误", result)
	}
	saved, err := m.db.MemberEmbyBindings(ctx)
	bindingMust(t, err)
	if len(saved) != 1 || saved[0].MemberID != current.UserID || saved[0].EmbyUserID != second || m.binding(embyProfileID(x.ServerID, first)).MemberID != "" {
		t.Fatal("有效关联丢失或旧主服关联残留")
	}
	users, err := m.db.UserPlayback(ctx)
	bindingMust(t, err)
	pool, err := m.db.PlaybackPool(ctx)
	bindingMust(t, err)
	if len(users.Leases) != 1 || len(pool.Leases) != 1 || len(pool.Assignments) != 1 || pool.Assignments[current.UserID].UID != "700" || len(m.Pool.doc.Leases) != 1 || len(m.UserPlayback.List()) != 1 {
		t.Fatal("未精确退休旧主成员租约")
	}
	if m.CapturePlaybackPing(x.route, first, "same").Matched() || !m.CapturePlaybackPing(x.route, second, "same").Matched() {
		t.Fatal("归档后心跳匹配错误")
	}
	_, list, err := s.Users(ctx, x.ID)
	bindingMust(t, err)
	if len(list) != 2 || !list[0].BindableAsSecondary || list[0].BoundToMemberID != "" || list[1].BoundToMemberID != current.UserID || list[1].BoundToMemberName != current.EmbyName || list[1].BindableAsSecondary {
		t.Fatal("副服候选状态错误", list)
	}
	_, err = m.BindEmbyAccount(ctx, current.UserID, first, false, true, x.ServerID)
	bindingMust(t, err)
}

func TestSecondaryRequiresArchiveBeforeCreate(t *testing.T) {
	ctx := context.Background()
	s, _, _, id, _ := secondaryFixture(t)
	m := s.members
	r := m.record(id)
	r.ChildLimit = 1
	bindingMust(t, m.save(ctx, r))
	bindingMust(t, m.db.SaveEmbyProfile(ctx, model.PortalUser{ID: "interrupted", ServerID: "profile-only", EmbyID: "a"}))
	_, err := m.db.ReserveChild(ctx, model.ChildCreation{ID: "pending", OwnerID: id, ServerID: "creation-only", Started: true})
	bindingMust(t, err)
	for _, server := range []string{"profile-only", "creation-only"} {
		in := secondaryTestInput(t, secondaryTestServer(t, server).URL)
		if _, err := s.Save(ctx, "", in); !errors.Is(err, storage.ErrSecondaryUnarchived) {
			t.Fatalf("未拒绝残留数据 %s: %v", server, err)
		}
		if s.byServer(server) != nil {
			t.Fatal("失败后发布了配置")
		}
	}
	rows, err := m.db.SecondaryServers(ctx)
	bindingMust(t, err)
	if len(rows) != 1 {
		t.Fatal("失败后副服落盘")
	}
}

func TestSecondaryReservedPortsAndMappings(t *testing.T) {
	ctx := context.Background()
	s, _, _, _, x := secondaryFixture(t)
	off := false
	blank := "  "
	_, err := s.Save(ctx, x.ID, SecondaryEmbyInput{ProxyEnabled: &off, RefreshAfterOrganize: &off, RefreshPathMappings: &blank})
	bindingMust(t, err)
	if s.List()[0].Listening {
		t.Fatal("未停用副服")
	}
	bad := "/out => relative"
	_, err = s.Save(ctx, x.ID, SecondaryEmbyInput{RefreshAfterOrganize: &off, RefreshPathMappings: &bad})
	if err == nil || !strings.Contains(err.Error(), "刷新路径映射") {
		t.Fatal("停用刷新时接受无效映射", err)
	}
	for _, enabled := range []bool{false, true} {
		if err := s.members.ApplyProxy(ctx, s.main, EmbyProxyConfig{Enabled: enabled, URL: s.members.emby.config.URL, Port: x.ProxyPort}, nil); err == nil {
			t.Fatal("主服抢占已停用副服端口")
		}
	}
	in := secondaryTestInput(t, secondaryTestServer(t, "another").URL)
	in.ProxyEnabled = &off
	for _, port := range []int{s.main.Status().Config.Port, x.ProxyPort} {
		in.ProxyPort = &port
		if _, err = s.Save(ctx, "", in); err == nil {
			t.Fatal("允许抢占停用的端口", port)
		}
	}
	on := true
	_, err = s.Save(ctx, x.ID, SecondaryEmbyInput{ProxyEnabled: &on, ProxyPort: &x.ProxyPort})
	bindingMust(t, err)
	if !s.List()[0].Listening {
		t.Fatal("自身端口无法重新启用")
	}
}

func TestEmbyProxyNumericUpstreamPort(t *testing.T) {
	for raw, want := range map[string]int{"http://host": 80, "https://host": 443, "http://host:08097": 8097, "https://[::1]:0443": 443} {
		u, err := url.Parse(raw)
		bindingMust(t, err)
		got, err := embyUpstreamPort(u)
		if err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []string{"http://host:08097", "https://host:0008097", "http://host:65536", "http://host:0"} {
		if _, err := normalizeEmbyProxy(EmbyProxyConfig{Port: 8097, URL: raw}); err == nil {
			t.Fatal("接受冲突或无效上游端口", raw)
		}
	}
}
