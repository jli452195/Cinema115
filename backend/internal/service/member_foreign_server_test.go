package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func foreignServerProxy(t *testing.T, s *MemberPlaybackService) *EmbyProxy {
	t.Helper()
	primary, err := s.accounts.AddPrimary("main")
	if err != nil {
		t.Fatal(err)
	}
	cookie := "UID=999_A; SEID=main"
	if err := s.accounts.Update(primary, 1, "main", &cookie); err != nil {
		t.Fatal(err)
	}
	proxy, err := NewEmbyProxy(context.Background(), s.db, nil, s.accounts, func(EmbyProxyConfig) http.Handler { return http.NotFoundHandler() })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	s.BindProxy(proxy)
	return proxy
}

func TestMemberSameServerMove(t *testing.T) {
	ctx := context.Background()
	for _, op := range []string{"proxy", "playback", "registration"} {
		t.Run(op, func(t *testing.T) {
			s, remote, id := memberFixture(t)
			memberScan(t, s, id)
			s.emby.config.URL = "http://192.168.1.1:8096"
			if err := s.SetPlaybackSettings(ctx, false, nil); err != nil {
				t.Fatal(err)
			}
			r := s.record(id)
			if r.EmbyURL != s.emby.config.URL {
				t.Fatal("未迁移原地址")
			}
			cache, err := NewSQLitePlaybackCache(ctx, s.db, nil, s.accounts, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			s.Cache = cache
			doc := cache.Status()
			doc.Config.EmbyURL = r.EmbyURL
			doc.Config.Bindings = []PlaybackBinding{{UserID: "legacy", AccountID: "old-binding"}}
			if err := cache.saveLocked(doc); err != nil {
				t.Fatal(err)
			}
			baseline, err := s.db.MemberPlaybackRecords(ctx)
			if err != nil || len(baseline) != 1 {
				t.Fatal(err)
			}
			s.emby.config.URL = "http://192.168.1.1:8101"
			remote.failLibraries = op != "registration"
			switch op {
			case "proxy":
				err = s.ApplyProxy(ctx, foreignServerProxy(t, s), EmbyProxyConfig{Enabled: true, URL: s.emby.config.URL, Port: proxyFreePort(t)}, nil)
			case "playback":
				err = s.SetPlaybackSettings(ctx, true, nil)
			case "registration":
				err = s.SetRegistrationLibraries(ctx, []string{"library"})
			}
			if err != nil {
				t.Fatal(err)
			}
			r.EmbyURL = s.emby.config.URL
			reloaded, err := NewSQLitePlaybackCache(ctx, s.db, nil, s.accounts, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if cache.Status().Config.EmbyURL != r.EmbyURL || reloaded.Status().Config.EmbyURL != r.EmbyURL || len(reloaded.Status().Config.Bindings) != 1 {
				t.Fatal("静态绑定未同步")
			}
			baseline[0].EmbyURL = r.EmbyURL
			rows, err := s.db.MemberPlaybackRecords(ctx)
			if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows, baseline) || !reflect.DeepEqual(s.record(id), r) {
				t.Fatal("成员未同步或个人配置改变", err, rows)
			}
			settings := s.Settings()
			if settings.EmbyURL != r.EmbyURL || !reflect.DeepEqual(settings.LibraryIDs, []string{"library"}) {
				t.Fatal(settings)
			}
			if err := s.SetRegistrationLibraries(ctx, []string{"invalid"}); err == nil {
				t.Fatal("允许保存无效模板")
			}
		})
	}
}

func TestApplyProxyRecoversAfterAddressPortConflict(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		listening, enable, explicitURL bool
	}{
		{"改用新端口", true, true, false},
		{"原端口停用", true, false, false},
		{"停用时改用新端口", false, true, true},
		{"保留停用状态", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			s, _, id, alt := bindingFixture(t)
			_, err := s.BindEmbyAccount(ctx, id, alt, false, true)
			bindingMust(t, err)
			s.emby.secrets, err = NewSessionStore(t.TempDir()+"/emby.enc", "test")
			bindingMust(t, err)
			s.emby.db = s.db
			proxy := foreignServerProxy(t, s)
			// 在同一数字端口模拟主服信息查询，覆盖原监听启用和停用两种状态。
			info := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/emby/System/Info" {
					t.Error("仅换址时不应请求其他接口")
					w.WriteHeader(404)
					return
				}
				fmt.Fprint(w, `{"Id":"server"}`)
			})
			old := s.Settings()
			config := EmbyProxyConfig{Enabled: tc.listening, URL: old.EmbyURL, Port: proxyFreePort(t)}
			if tc.listening {
				proxy.factory = func(EmbyProxyConfig) http.Handler { return info }
			} else {
				upstream := httptest.NewServer(info)
				defer upstream.Close()
				config.Port = upstream.Listener.Addr().(*net.TCPAddr).Port
			}
			bindingMust(t, s.ApplyProxy(ctx, proxy, config, nil))
			target := fmt.Sprintf("http://127.0.0.1:%d", config.Port)
			err = s.emby.SaveConnection(ctx, EmbyConfig{URL: target, APIKey: "new-test-key"})
			if !errors.Is(err, ErrEmbyMemberAddressSync) || !strings.Contains(err.Error(), "反代端口") || s.emby.Config().URL != target {
				t.Fatal("冲突时应保留已保存连接并提示修改端口", err)
			}
			check := func(address string, port int, enabled bool) {
				t.Helper()
				got := proxy.Status()
				raw, err := s.db.EmbyProxyConfig(ctx)
				bindingMust(t, err)
				var stored EmbyProxyConfig
				bindingMust(t, json.Unmarshal([]byte(raw), &stored))
				if got.Listening != enabled || stored != got.Config || stored.Enabled != enabled || stored.Port != port || stored.URL != address {
					t.Fatal("监听或持久化反代配置不一致")
				}
				settings, err := s.db.MemberPlaybackSettings(ctx)
				bindingMust(t, err)
				if settings.EmbyURL != address || s.Settings().EmbyURL != address || !reflect.DeepEqual(settings.LibraryIDs, old.LibraryIDs) {
					t.Fatal("成员设置未同步或原注册模板已改变")
				}
				rows, err := s.db.MemberPlaybackRecords(ctx)
				bindingMust(t, err)
				if len(rows) != 1 || rows[0].EmbyURL != address || s.record(id).EmbyURL != address {
					t.Fatal("成员档案地址未同步")
				}
				bindings, err := s.db.MemberEmbyBindings(ctx)
				bindingMust(t, err)
				if len(bindings) != 1 || bindings[0].EmbyURL != address || s.binding(embyProfileID("server", alt)).EmbyURL != address {
					t.Fatal("关联账号地址未同步")
				}
			}
			check(old.EmbyURL, config.Port, tc.listening)
			fix := EmbyProxyConfig{Enabled: tc.enable, Port: config.Port}
			if tc.enable {
				fix.Port = proxyFreePort(t)
			}
			if tc.explicitURL {
				fix.URL = target
			}
			fail := &proxyTestStore{Store: s.db, saveErr: errors.New("模拟保存失败")}
			proxy.store = fail
			if err := s.ApplyProxy(ctx, proxy, fix, nil); !errors.Is(err, fail.saveErr) {
				t.Fatal("未命中修正配置的事务", err)
			}
			check(old.EmbyURL, config.Port, tc.listening)
			fail.saveErr = nil
			bindingMust(t, s.ApplyProxy(ctx, proxy, fix, nil))
			check(target, fix.Port, tc.enable)
			s.mu.RLock()
			pending := s.needsEmbyAddressLocked("server", target)
			s.mu.RUnlock()
			if pending {
				t.Fatal("修正后的配置仍有待迁移地址")
			}
			if !tc.enable {
				fix.Enabled = true
				if err := s.ApplyProxy(ctx, proxy, fix, nil); !errors.Is(err, errEmbyProxyLoop) {
					t.Fatal("未换端口时不应允许重新启用", err)
				}
			}
		})
	}
}

func TestApplyProxyIgnoresOldRegistrationTemplate(t *testing.T) {
	ctx := context.Background()
	for _, op := range []string{"proxy", "playback"} {
		t.Run(op, func(t *testing.T) {
			s, _, _ := memberFixture(t)
			old := s.Settings()
			old.ServerID = "retired"
			old.LibraryIDs = []string{"missing"}
			if err := s.db.SaveMemberPlaybackSettings(ctx, old); err != nil {
				t.Fatal(err)
			}
			s.publishSettings(old)
			s.NewEmby = func(string, string) memberEmbyClient { t.Fatal("播放设置不应调用媒体库接口"); return nil }
			if op == "proxy" {
				proxy := foreignServerProxy(t, s)
				if err := s.ApplyProxy(ctx, proxy, EmbyProxyConfig{Enabled: true, URL: s.emby.config.URL, Port: proxyFreePort(t)}, nil); err != nil || !proxy.Status().Listening {
					t.Fatal(err)
				}
			} else if err := s.SetPlaybackSettings(ctx, true, nil); err != nil {
				t.Fatal(err)
			}
			settings, err := s.db.MemberPlaybackSettings(ctx)
			if err != nil || settings.ServerID != "server" || len(settings.LibraryIDs) != 0 || len(s.Settings().LibraryIDs) != 0 {
				t.Fatal(settings, err)
			}
		})
	}
}

func TestMemberForeignServerArchiveOffline(t *testing.T) {
	ctx := context.Background()
	s, remote, id := memberFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	memberScan(t, s, id)
	old := s.record(id)
	old.ProxyPlaybackDisabled = true
	must(s.save(ctx, old))
	proxy := foreignServerProxy(t, s)
	secondary, err := s.accounts.Add("pool")
	must(err)
	cookie := "UID=888_A; SEID=shared"
	must(s.accounts.Update(secondary, 1, "pool", &cookie))
	managed := s.accounts.ManagedList()
	child := model.MemberPlayback{PlaybackOnly: true, ServerID: old.ServerID, EmbyURL: old.EmbyURL, EmbyID: strings.Repeat("c", 32), OwnerUserID: id, ChildRevoked: true, Provisioned: true}
	child.UserID = embyProfileID(child.ServerID, child.EmbyID)
	must(s.db.SaveEmbyProfile(ctx, model.PortalUser{ID: child.UserID, ServerID: child.ServerID, EmbyID: child.EmbyID}))
	must(s.save(ctx, child))
	oldConfig := s.emby.config
	s.emby.config.ServerID = "new"
	s.emby.config.URL = "http://replacement"
	s.emby.Logs = &GenerationLogs{}
	current, err := s.ObserveUser(ctx, s.emby.config, remote.users[old.EmbyID])
	must(err)
	oldJob := model.MemberDeletion{ID: "old-job", Targets: []model.MemberDeletionTarget{{Key: child.UserID, UserID: child.UserID, ServerID: old.ServerID, EmbyID: child.EmbyID}}}
	must(s.db.SaveMemberDeletion(ctx, oldJob))
	s.installDeletion(oldJob)
	must(s.db.CreatePortalInvites(ctx, []model.PortalInvite{{ID: "i", CodeHash: "h", ExpiresAt: time.Now().Unix() + 3600}}))
	must(s.db.SaveRegistration(ctx, "h", storage.EmbyRegistration{ServerID: old.ServerID, EmbyURL: old.EmbyURL}))
	cache, err := NewSQLitePlaybackCache(ctx, s.db, nil, s.accounts, nil, nil)
	must(err)
	s.Cache = cache
	doc := cache.Status()
	doc.Config.EmbyURL = old.EmbyURL
	doc.Config.Bindings = []PlaybackBinding{{UserID: old.EmbyID, AccountID: secondary}}
	doc.Entries = []PlaybackCacheEntry{{Key: "personal", AccountID: old.AccountID}, {Key: "shared", AccountID: secondary}}
	doc.Directories = []PlaybackCacheDirectory{{AccountID: old.AccountID}, {AccountID: secondary}}
	must(cache.saveLocked(doc))
	s.Pool.doc.Assignments = map[string]model.PlaybackPoolAssignment{id: {AccountID: secondary}, current.ID: {AccountID: secondary}}
	for _, r := range []model.MemberPlayback{old, s.record(current.ID)} {
		s.UserPlayback.doc.Leases[r.UserID] = model.UserPlaybackLease{UserID: r.UserID, ServerID: r.ServerID}
		s.Pool.doc.Leases[r.UserID] = model.PlaybackPoolLease{UserID: r.UserID, AccountID: secondary}
	}
	must(s.db.SavePlaybackState(ctx, s.UserPlayback.doc, s.Pool.doc))
	s.NewEmby = func(string, string) memberEmbyClient { t.Fatal("离线流程不得请求 Emby"); return nil }
	config := EmbyProxyConfig{Enabled: true, URL: s.emby.config.URL, Port: proxyFreePort(t)}
	if err := s.ApplyProxy(ctx, proxy, config, nil); !errors.Is(err, ErrMemberPlayback) {
		t.Fatal("未阻止跨服成员", err)
	}
	summary, err := s.ForeignServerSummary(ctx)
	must(err)
	if !summary.HasForeign || summary.TotalMembers != 2 || summary.TotalChildren != 1 || summary.TotalPersonalDrives != 1 || summary.TotalInvites != 1 || summary.TotalIncomplete != 1 || len(summary.Servers) != 1 {
		t.Fatal(summary)
	}
	if _, err := s.ArchiveForeignServers(ctx, "server"); !errors.Is(err, ErrMemberPlayback) {
		t.Fatal(err)
	}
	release, err := s.useMember(id)
	must(err)
	if _, err := s.ArchiveForeignServers(ctx, "new"); !errors.Is(err, ErrMemberPlayback) {
		t.Fatal("未保护在途请求", err)
	}
	release()
	cleared := 0
	s.ClearDirectLinks = func() { cleared++ }
	result, err := s.ArchiveForeignServers(ctx, "new")
	must(err)
	if result.ForeignServer.HasForeign || result.Archived.Members != 2 || len(result.Settings.LibraryIDs) != 0 || result.Settings.ServerID != "new" || cleared != 1 || len(s.emby.Logs.Snapshot("INFO", "Emby")) == 0 {
		t.Fatal(result)
	}
	if len(s.Records()) != 1 || s.record(current.ID).UserID == "" || !reflect.DeepEqual(s.accounts.ManagedList(), managed) {
		t.Fatal("误删当前用户或管理账号")
	}
	if _, err := s.accounts.Get(old.AccountID); err == nil {
		t.Fatal("旧凭据仍可用")
	}
	if _, err := s.db.PortalUser(ctx, id); !errors.Is(err, storage.ErrEmbyUserNotFound) {
		t.Fatal(err)
	}
	if _, err := s.ObserveUser(ctx, oldConfig, remote.users[old.EmbyID]); err == nil {
		t.Fatal("旧请求复活成员")
	}
	batch, err := s.db.LoadPlayback(ctx)
	must(err)
	if cache.Status().Config.EmbyURL != config.URL || len(cache.Status().Config.Bindings) != 0 || batch.Settings == nil || strings.Contains(*batch.Settings, old.EmbyID) {
		t.Fatal("旧服务静态绑定被带到新服")
	}
	if len(batch.Copies) != 1 || batch.Copies[0].AccountID != secondary || len(cache.Status().Entries) != 1 || len(cache.Status().Directories) != 1 {
		t.Fatal("个人副本未清理或误删共享副本")
	}
	reopened, err := OpenP115AccountsSQLite(ctx, s.db, t.TempDir(), "test-secret")
	must(err)
	if len(reopened.List()) != 2 || !reflect.DeepEqual(reopened.ManagedList(), managed) {
		t.Fatal("账号重载有误")
	}
	reloaded, err := NewMemberPlayback(ctx, s.db, reopened, s.emby, nil, nil, nil)
	must(err)
	if !reloaded.deletionBlocked(child.UserID) || len(reloaded.UserPlayback.doc.Leases) != 1 || len(reloaded.Pool.doc.Leases) != 1 || len(reloaded.Pool.doc.Assignments) != 1 || reloaded.Pool.doc.Assignments[current.ID].AccountID != secondary {
		t.Fatal("子账号保护或租约异常")
	}
	_, err = s.accounts.Add("new-secondary")
	must(err)
	must(s.ApplyProxy(ctx, proxy, config, nil))
	s.NewEmby = func(string, string) memberEmbyClient { return remote }
	must(s.SetRegistrationLibraries(ctx, []string{"library2"}))
	again, err := s.ArchiveForeignServers(ctx, "new")
	must(err)
	if again.Archived.Members != 0 || len(again.Settings.LibraryIDs) != 1 {
		t.Fatal("重复归档重置新模板")
	}
	s.emby.config = oldConfig
	if _, err := s.ObserveUser(ctx, oldConfig, remote.users[old.EmbyID]); err != nil {
		t.Fatal(err)
	}
	if restored := s.record(id); restored.AccountID != "" || restored.Source != "personal" || !restored.ProxyPlaybackDisabled {
		t.Fatal("接回旧服后错误恢复凭据或放开权限")
	}
}

func TestMemberForeignServerCleanupKeepsCurrentTemplate(t *testing.T) {
	ctx := context.Background()
	s, _, id := memberFixture(t)
	before := s.Settings()
	foreign := model.PortalUser{ID: "old", ServerID: "retired", EmbyID: s.record(id).EmbyID}
	if err := s.db.SaveEmbyProfile(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	r := model.MemberPlayback{UserID: foreign.ID, ServerID: foreign.ServerID, EmbyID: foreign.EmbyID, EmbyURL: "http://retired"}
	if err := s.save(ctx, r); err != nil {
		t.Fatal(err)
	}
	result, err := s.ArchiveForeignServers(ctx, before.ServerID)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.db.MemberPlaybackSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.LibraryIDs) == 0 || result.Archived.Members != 1 || result.ForeignServer.HasForeign || !reflect.DeepEqual(result.Settings.LibraryIDs, before.LibraryIDs) || !reflect.DeepEqual(stored.LibraryIDs, before.LibraryIDs) {
		t.Fatal("清理旧服时误清当前模板", result, stored)
	}
}

func TestEmbySaveMovesMemberAddressAndProxy(t *testing.T) {
	testEmbyMoveMemberAddressAndProxy(t, false)
}

func TestEmbySaveConnectionMovesMemberAddressAndProxy(t *testing.T) {
	testEmbyMoveMemberAddressAndProxy(t, true)
}

func testEmbyMoveMemberAddressAndProxy(t *testing.T, connectionOnly bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newEmbyFixture(t)
	next := newEmbyFixture(t)
	accounts, err := OpenP115AccountsSQLite(ctx, f.db, t.TempDir(), "secret")
	if err != nil {
		t.Fatal(err)
	}
	before := f.service.snapshot()
	settings := model.MemberPlaybackSettings{ServerID: before.ServerID, EmbyURL: before.URL, LibraryIDs: []string{"retired-library"}, AllowDownload: true}
	if err := f.db.SaveMemberPlaybackSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	r := model.MemberPlayback{UserID: "existing", ServerID: before.ServerID, EmbyURL: before.URL, EmbyID: "existing", Source: "personal", ProxyPlaybackDisabled: true}
	if err := f.db.SaveEmbyProfile(ctx, model.PortalUser{ID: r.UserID, ServerID: r.ServerID, EmbyID: r.EmbyID}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SaveMemberPlayback(ctx, r); err != nil {
		t.Fatal(err)
	}
	members, err := NewMemberPlayback(ctx, f.db, accounts, f.service, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	members.NewEmby = func(string, string) memberEmbyClient { t.Fatal("迁址不应重查注册模板"); return nil }
	proxy := foreignServerProxy(t, members)
	config := EmbyProxyConfig{Enabled: true, URL: before.URL, Port: proxyFreePort(t)}
	if err := members.ApplyProxy(ctx, proxy, config, nil); err != nil {
		t.Fatal(err)
	}
	input := EmbyConfig{URL: next.server.URL, APIKey: "test-api-key", LibraryIDs: []string{"movies"}}
	if connectionOnly {
		if err := f.service.SaveConnection(ctx, input); err != nil {
			t.Fatal(err)
		}
		status, err := f.service.Status(ctx)
		if err != nil || status.Status != "queued" || !reflect.DeepEqual(f.service.Config().LibraryIDs, before.LibraryIDs) {
			t.Fatal("同服改址未保留同步范围并重新入队", status, err)
		}
	} else if err := f.service.Save(ctx, input); err != nil {
		t.Fatal(err)
	}
	r.EmbyURL = input.URL
	settings.EmbyURL = input.URL
	stored, err := f.db.MemberPlaybackSettings(ctx)
	if err != nil || !reflect.DeepEqual(settings, stored) {
		t.Fatal("未同步成员设置或更改了模板", stored, err)
	}
	rows, err := f.db.MemberPlaybackRecords(ctx)
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0], r) || !reflect.DeepEqual(members.record(r.UserID), r) {
		t.Fatal("成员未迁址", rows, err)
	}
	if status := proxy.Status(); !status.Listening || status.Config.URL != input.URL || status.Config.Port != config.Port || members.Settings().EmbyURL != input.URL {
		t.Fatal("未更新运行中的代理", status)
	}
	raw, err := f.db.EmbyProxyConfig(ctx)
	var saved EmbyProxyConfig
	if err != nil || json.Unmarshal([]byte(raw), &saved) != nil || saved.URL != input.URL {
		t.Fatal("代理地址未持久化", err)
	}
	if err := members.syncEmbyAddress(ctx, before.ServerID, before.URL); err == nil || members.Settings().EmbyURL != input.URL {
		t.Fatal("过期迁址请求回写旧地址")
	}
}

func TestEmbySaveMovesDiscoveredMemberBeforeFirstSettings(t *testing.T) {
	ctx := context.Background()
	f := newEmbyFixture(t)
	next := newEmbyFixture(t)
	before := f.service.snapshot()
	r := model.MemberPlayback{UserID: "early", ServerID: before.ServerID, EmbyID: "early", EmbyURL: before.URL}
	if err := f.db.SaveEmbyProfile(ctx, model.PortalUser{ID: r.UserID, ServerID: r.ServerID, EmbyID: r.EmbyID}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SaveMemberPlayback(ctx, r); err != nil {
		t.Fatal(err)
	}
	members, err := NewMemberPlayback(ctx, f.db, nil, f.service, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Save(ctx, EmbyConfig{URL: next.server.URL, APIKey: "test-api-key", LibraryIDs: []string{"movies"}}); err != nil {
		t.Fatal(err)
	}
	if members.record(r.UserID).EmbyURL != next.server.URL || members.Settings().ServerID != before.ServerID {
		t.Fatal("首次设置保存前发现的成员没有迁址")
	}
}

func TestEmbySaveSkipsForeignMemberAddress(t *testing.T) {
	ctx := context.Background()
	f := newEmbyFixture(t)
	s, _, id := memberFixture(t)
	original := s.record(id)
	secrets, err := NewSessionStore(t.TempDir()+"/emby.enc", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	s.emby.secrets, s.emby.db = secrets, s.db
	if err := s.emby.Save(ctx, EmbyConfig{URL: f.server.URL, APIKey: "test-api-key", LibraryIDs: []string{"movies"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.record(id), original) || s.Settings().ServerID != original.ServerID {
		t.Fatal("不同服务的成员被自动迁移")
	}
}
