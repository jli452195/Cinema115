package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestPlaybackAuthorizationFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{context.Canceled, 502}, {context.DeadlineExceeded, 504},
		{service.ErrPlaybackIdentityUnavailable, 502}, {service.ErrLogin, 403}, {service.ErrMemberPlayback, 403},
		{p115.ErrShareLoginRequired, 403}, {p115.ErrPlaybackDirectory, 403},
		{&service.PlaybackDriveCheckError{Err: p115.ErrAccountUIDMismatch}, 502},
		{&service.PlaybackDriveCheckError{Err: p115.ErrAccountResponse}, 502},
		{&service.PlaybackDriveCheckError{Err: &p115.HTTPError{Status: 429}}, 503},
		{&service.PlaybackDriveCheckError{Err: context.DeadlineExceeded}, 504},
		{&service.PoolRecoveryError{Reason: "115 网络请求失败", RetryAfter: 10}, 503},
	} {
		_, status := playbackAuthorizationFailure(context.Background(), fmt.Errorf("wrapped: %w", tc.err))
		if status != tc.status {
			t.Fatal(tc.err, status)
		}
	}
	for _, tc := range []struct {
		err     error
		message string
	}{
		{p115.ErrShareLoginRequired, "115 网盘登录已失效，请重新登录"},
		{p115.ErrPlaybackDirectory, "115 网盘播放目录不可用，请检查目录配置"},
	} {
		message, status := playbackAuthorizationFailure(context.Background(), &service.PlaybackDriveCheckError{Err: tc.err})
		if status != 403 || message != tc.message {
			t.Fatal(status, message)
		}
	}
}

type deferredAuthDrive struct {
	poolProtocolDrive
	cancel context.CancelFunc
}

func (d *deferredAuthDrive) ValidateMediaPlaybackDirectory(context.Context, string, string, string) error {
	d.checks++
	if d.cancel != nil {
		d.cancel()
	}
	return d.checkErr
}

func deferredAuthProxy(t *testing.T, source string) (*embyProxyHandler, *deferredAuthDrive) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const uid = proxyPlaybackTestUser
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Users/" + uid:
			fmt.Fprintf(w, `{"Id":%q,"Policy":{"EnableMediaPlayback":true,"EnableContentDownloading":true,"EnableVideoPlaybackTranscoding":false,"EnableAudioPlaybackTranscoding":false,"EnablePlaybackRemuxing":false,"EnableSyncTranscoding":false,"EnableMediaConversion":false}}`, uid)
		case "/emby/Users/" + uid + "/Items/movie":
			fmt.Fprint(w, `{"Id":"movie","PlayAccess":"Full","CanDownload":true,"MediaSources":[{"Id":"src","Path":"http://nas/api/share115/abc/0123456789ABCDEF0123456789ABCDEF01234567/pass/123","SupportsDirectPlay":true}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(upstream.Close)
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "members.db"))
	must(err)
	t.Cleanup(func() { db.Close() })
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, dir, "test")
	must(err)
	primary, err := accounts.AddPrimary("主账号")
	must(err)
	mainCookie := "UID=123_A; SEID=private"
	must(accounts.Update(primary, 1, "主账号", &mainCookie))
	owner := fmt.Sprintf("%x", sha256.Sum256([]byte("server\x00"+uid)))
	must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: owner, ServerID: "server", EmbyID: uid, Username: "viewer"}))
	record := model.MemberPlayback{UserID: owner, ServerID: "server", EmbyURL: upstream.URL, EmbyID: uid, Source: source, Stage: "ready", Provisioned: true}
	must(db.SaveMemberPlayback(ctx, record))
	must(db.SaveMemberPlaybackSettings(ctx, model.MemberPlaybackSettings{Enabled: true, AllowDownload: true, ServerID: "server", EmbyURL: upstream.URL}))
	if source == "personal" {
		record, err = accounts.BindMember(ctx, record, "viewer", "UID=456_B; SEID=friend-private", 0)
		must(err)
		_, err = accounts.SetMemberDirectory(ctx, record, record.PendingAccountID, 1, "123")
		must(err)
	} else {
		for _, id := range []string{"456", "789"} {
			account, err := accounts.Add(id)
			must(err)
			cookie := "UID=" + id + "_B; SEID=friend-private"
			must(accounts.Update(account, 1, id, &cookie))
			must(accounts.UpdatePlaybackDirectory(account, 2, "123"))
		}
	}
	store, err := service.NewSessionStore(filepath.Join(dir, "emby.enc"), "secret")
	must(err)
	raw, err := json.Marshal(service.EmbyConfig{URL: upstream.URL, ServerID: "server", APIKey: "admin"})
	must(err)
	must(store.Save(string(raw)))
	es, err := service.NewEmbyService(store, db)
	must(err)
	drive := &deferredAuthDrive{}
	drive.t = t
	members, err := service.NewMemberPlayback(ctx, db, accounts, es, drive, drive, nil)
	must(err)
	members.ProxyStatus = func() service.EmbyProxyStatus {
		return service.EmbyProxyStatus{Listening: true, Config: service.EmbyProxyConfig{Enabled: true, URL: upstream.URL}}
	}
	if source == "assigned" {
		settings := members.Pool.Settings()
		settings.MaxAttempts = 2
		must(members.Pool.Configure(ctx, settings))
	}
	logs := service.NewEmbyProxyLogs(&service.GenerationLogs{})
	cache, err := service.NewSQLitePlaybackCache(ctx, db, nil, accounts, drive, logs)
	must(err)
	cache.Members, members.Cache = members, cache
	h := NewEmbyCachedProxyHandler(service.EmbyProxyConfig{URL: upstream.URL, AccountID: primary, DirectLinkCacheMinutes: 9}, accounts, NewShareAPI(func() string { return "" }), cache, logs).(*embyProxyHandler)
	t.Cleanup(h.Close)
	must(h.identities.Remember(upstream.URL, "token", uid))
	h.download = func(context.Context, *p115.ShareInfo, string, string, string) (string, error) {
		t.Fatal("延后核验失败时回退到了主网盘")
		return "", nil
	}
	return h, drive
}

func TestPoolDownloadRetrySurvivesPlaybackPause(t *testing.T) {
	h, drive := deferredAuthProxy(t, "assigned")
	drive.failNext = true
	drive.cancel = func() {
		drive.cancel = nil
		owner := fmt.Sprintf("%x", sha256.Sum256([]byte("server\x00"+proxyPlaybackTestUser)))
		if _, err := h.cache.Members.SetMemberProxyPlayback(context.Background(), owner, false, 0); err != nil {
			t.Error(err)
		}
	}
	w := proxyPlaybackCall(h, "/Items/movie/Download?MediaSourceId=src&api_key=token", "player")
	if w.Code != 302 || drive.checks != 2 || len(drive.attempts) != 2 || drive.attempts[0] == drive.attempts[1] || drive.sourceReads != 0 {
		t.Fatal("暂停播放误拦下载重试", w.Code, w.Body.String(), drive.checks, drive.attempts)
	}
}

func TestPoolRejectsSourceChangeDuringFirstEmbyQuery(t *testing.T) {
	h, drive := deferredAuthProxy(t, "assigned")
	transport := h.http.Transport
	defer func() { h.http.Transport = transport }()
	checks := -1
	h.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if checks < 0 {
			owner := fmt.Sprintf("%x", sha256.Sum256([]byte("server\x00"+proxyPlaybackTestUser)))
			if err := h.cache.Members.SetSource(r.Context(), owner, "primary", ""); err != nil {
				t.Fatal(err)
			}
			checks = drive.checks
		}
		return transport.RoundTrip(r)
	})
	w := proxyPlaybackCall(h, "/cinema115/play?ItemId=movie&MediaSourceId=src&api_key=token", "player")
	if w.Code != 403 || checks != drive.checks || len(drive.attempts) != 0 || drive.sourceReads != 0 || w.Header().Get("Location") != "" {
		t.Fatal("首轮查询期间切换来源仍尝试网盘访问", w.Code, checks, drive.checks, drive.attempts)
	}
}

func TestPoolRetryRejectsSourceChanges(t *testing.T) {
	for _, change := range []string{"primary", "credentials"} {
		t.Run(change, func(t *testing.T) {
			h, drive := deferredAuthProxy(t, "assigned")
			drive.targetErr, drive.checkErr = p115.ErrShareNotReadable, p115.ErrShareLoginRequired
			checks := 0
			drive.cancel = func() {
				drive.cancel = nil
				if change == "primary" {
					owner := fmt.Sprintf("%x", sha256.Sum256([]byte("server\x00"+proxyPlaybackTestUser)))
					if err := h.cache.Members.SetSource(context.Background(), owner, "primary", ""); err != nil {
						t.Error(err)
					}
				} else {
					a, _ := h.accounts.Get(h.accounts.PrimaryID())
					cookie := "UID=123_A; SEID=changed"
					if err := h.accounts.Update(a.ID, a.Revision, a.Name, &cookie); err != nil {
						t.Error(err)
					}
				}
				checks = drive.checks
			}
			w := proxyPlaybackCall(h, "/cinema115/play?ItemId=movie&MediaSourceId=src&PlaySessionId=session&api_key=token", "player")
			if w.Code != 403 || w.Header().Get("Location") != "" || checks == 0 || drive.checks != checks || len(drive.attempts) != 1 || drive.sourceReads != 0 {
				t.Fatal("来源变化后仍尝试网盘访问", w.Code, w.Body.String(), checks, drive.checks, drive.attempts)
			}
		})
	}
}

func TestDeferredDriveAuthorizationFailure(t *testing.T) {
	const path = "/cinema115/play?ItemId=movie&MediaSourceId=src&PlaySessionId=session&api_key=token"
	h, drive := deferredAuthProxy(t, "personal")
	if w := proxyPlaybackCall(h, path, "cached"); w.Code != 302 || drive.checks != 0 {
		t.Fatal("未通过分享直取建立缓存", w.Code, w.Body.String())
	}
	drive.targetErr = p115.ErrShareNotReadable
	for _, mode := range []string{"cached", "fallback"} {
		for _, tc := range []struct {
			err    error
			status int
		}{
			{p115.ErrShareLoginRequired, 403}, {p115.ErrPlaybackDirectory, 403},
			{&p115.HTTPError{Status: 429}, 503}, {context.DeadlineExceeded, 504},
			{p115.ErrAccountResponse, 502}, {&p115.HTTPError{Status: 503}, 502}, {context.Canceled, 499},
		} {
			t.Run(fmt.Sprintf("%s/%d/%T", mode, tc.status, tc.err), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				drive.checkErr, drive.cancel = tc.err, nil
				if tc.err == context.Canceled {
					drive.cancel = cancel
				}
				checks, reads := drive.checks, len(drive.attempts)
				req := httptest.NewRequest("GET", path, nil).WithContext(ctx)
				req.Header.Set("User-Agent", mode)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				if mode == "fallback" {
					reads++
				}
				if w.Code != tc.status || w.Header().Get("Location") != "" || drive.checks != checks+1 || len(drive.attempts) != reads || drive.uploads != 0 || drive.sourceReads != 0 {
					t.Fatal("延后核验失败时状态码或访问次数不符", w.Code, w.Body.String(), drive.checks, len(drive.attempts))
				}
			})
		}
	}
	t.Run("共享池优先尝试其他账号直至耗尽", func(t *testing.T) {
		h, drive := deferredAuthProxy(t, "assigned")
		drive.targetErr, drive.checkErr = p115.ErrShareNotReadable, p115.ErrShareLoginRequired
		w := proxyPlaybackCall(h, path, "fallback")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "登录已失效") || w.Header().Get("Location") != "" || drive.checks != 2 || len(drive.attempts) != 2 || drive.attempts[0] == drive.attempts[1] || drive.uploads != 0 || drive.sourceReads != 0 {
			t.Fatal("共享池未按预算切换或错误回退", w.Code, w.Body.String(), drive.checks, drive.attempts)
		}
	})
}

func TestPoolAdmissionResponseOmitsAdminDiagnostics(t *testing.T) {
	for _, reason := range []service.PoolAdmissionReason{service.PoolCapacityFull, service.PoolRecoveryBusy, service.PoolDraining, service.PoolMixedBlocked, service.PoolWaiterLimit, service.PoolRequestLimit, service.PoolLeaseLimit} {
		err := &service.PoolAdmissionError{Reason: reason, Diagnostic: "UID=private; 占用=3/3; secret-cookie"}
		message, status := playbackAuthorizationFailure(context.Background(), fmt.Errorf("wrapped: %w", err))
		if status != 503 || message != err.Error() || strings.Contains(message, "private") || strings.Contains(message, "secret-cookie") {
			t.Fatal(status, message)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, status := playbackAuthorizationFailure(ctx, err); status != 499 {
			t.Fatal("busy masked cancellation", status)
		}
	}
}

// 覆盖 Emby 与主网盘核验，取消请求不能误报为绑定失效，恢复后仍需实时检查。
func TestPlaybackMembershipLookupFailureAndRecovery(t *testing.T) {
	for _, stage := range []int32{1, 2, 3, 4} {
		modes := []string{"cancel", "unavailable", "disabled"}
		if stage == 4 {
			modes = []string{"invalid", "unavailable", "mismatch", "html"}
		}
		for _, mode := range modes {
			t.Run(fmt.Sprintf("check-%d/%s", stage, mode), func(t *testing.T) {
				const userID = "ff7da35afaaa40cd80e0c6c9a6bce2a6"
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var calls atomic.Int32
				var userReads, cookieReads atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/nav" {
						if cookieReads.Add(1) == 1 && stage == 4 {
							switch mode {
							case "invalid":
								fmt.Fprint(w, `{"state":false,"message":"private upstream details"}`)
							case "unavailable":
								http.Error(w, "private upstream details", 503)
							case "mismatch":
								fmt.Fprint(w, `{"state":true,"data":{"user_id":456}}`)
							case "html":
								fmt.Fprint(w, "<html>private upstream details</html>")
							}
							return
						}
						fmt.Fprint(w, `{"state":true,"data":{"user_id":123}}`)
						return
					}
					if r.URL.Path == "/emby/Users/"+userID {
						userReads.Add(1)
					}
					target := []string{"/emby/Users/" + userID, "/emby/Users/" + userID + "/Items/movie", "/emby/Items/movie/PlaybackInfo", "/nav"}[stage-1]
					if r.URL.Path == target && calls.Add(1) == 1 {
						switch mode {
						case "cancel":
							cancel()
							<-r.Context().Done()
							return
						case "unavailable":
							http.Error(w, "private upstream details", 503)
							return
						case "disabled":
							http.Error(w, "denied", 403)
							return
						}
					}
					switch r.URL.Path {
					case "/emby/Users/" + userID:

						fmt.Fprintf(w, `{"Id":%q,"Policy":{"EnableMediaPlayback":true,"IsDisabled":false,"EnableVideoPlaybackTranscoding":false,"EnableAudioPlaybackTranscoding":false,"EnablePlaybackRemuxing":false,"EnableSyncTranscoding":false,"EnableMediaConversion":false}}`, userID)
					case "/emby/Users/" + userID + "/Items/movie":
						fmt.Fprint(w, `{"Id":"movie","PlayAccess":"Full"}`)
					case "/emby/Items/movie/PlaybackInfo":
						fmt.Fprint(w, `{"MediaSources":[{"Id":"src","Path":"http://old.invalid/api/redirect115/abc123","SupportsDirectPlay":true}]}`)
					default:
						w.WriteHeader(204)
					}
				}))
				defer upstream.Close()
				accounts, primary := proxyTestAccounts(t)
				db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "members.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				background := context.Background()
				if err := db.SaveEmbyProfile(background, model.PortalUser{ID: "owner", ServerID: "server", EmbyID: userID, Username: "viewer"}); err != nil {
					t.Fatal(err)
				}
				if err := db.SaveMemberPlayback(background, model.MemberPlayback{UserID: "owner", ServerID: "server", EmbyURL: upstream.URL, EmbyID: userID, Source: "primary", Stage: "ready", Provisioned: true}); err != nil {
					t.Fatal(err)
				}
				if err := db.SaveMemberPlaybackSettings(background, model.MemberPlaybackSettings{Enabled: true, ServerID: "server", EmbyURL: upstream.URL}); err != nil {
					t.Fatal(err)
				}
				secret, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "secret")
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(service.EmbyConfig{URL: upstream.URL, ServerID: "server", APIKey: "admin-secret"})
				if err != nil {
					t.Fatal(err)
				}
				if err := secret.Save(string(raw)); err != nil {
					t.Fatal(err)
				}
				embyService, err := service.NewEmbyService(secret, db)
				if err != nil {
					t.Fatal(err)
				}
				client := p115.NewAccountClient()
				client.InfoURL = upstream.URL + "/nav?token=private-query"
				members, err := service.NewMemberPlayback(background, db, accounts, embyService, nil, client, nil)
				if err != nil {
					t.Fatal(err)
				}
				members.ProxyStatus = func() service.EmbyProxyStatus {
					return service.EmbyProxyStatus{Listening: true, Config: service.EmbyProxyConfig{Enabled: true, URL: upstream.URL}}
				}
				cacheStore, err := service.NewSessionStore(filepath.Join(t.TempDir(), "cache.enc"), "secret")
				if err != nil {
					t.Fatal(err)
				}
				logs := service.NewEmbyProxyLogs(&service.GenerationLogs{})
				cache, err := service.NewPlaybackCache(background, cacheStore, accounts, nil, logs)
				if err != nil {
					t.Fatal(err)
				}
				cache.Members = members
				members.Cache = cache
				h := NewEmbyCachedProxyHandler(service.EmbyProxyConfig{URL: upstream.URL, AccountID: primary, Debug: true}, accounts, NewShareAPI(func() string { return "" }), cache, logs).(*embyProxyHandler)
				defer h.Close()
				if err := h.identities.Remember(upstream.URL, "viewer-token", userID); err != nil {
					t.Fatal(err)
				}
				links := 0
				h.pickDownload = func(context.Context, string, string, string) (string, error) {
					links++
					return "https://cdn.115.com/test", nil
				}
				request := func(ctx context.Context) *httptest.ResponseRecorder {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest("GET", "/cinema115/play?ItemId=movie&MediaSourceId=src&api_key=viewer-token", nil).WithContext(ctx))
					return w
				}
				browse := httptest.NewRecorder()
				h.ServeHTTP(browse, httptest.NewRequest("GET", "/System/Info?api_key=viewer-token", nil))
				if browse.Code != 204 || userReads.Load() != 0 || cookieReads.Load() != 0 {
					t.Fatal("browsing triggered playback probes")
				}
				w := request(ctx)
				want := 403
				if mode == "cancel" {
					want = 499
				}
				if mode == "unavailable" || mode == "mismatch" || mode == "html" {
					want = 502
				}
				if w.Code != want || links != 0 || w.Header().Get("Location") != "" {
					t.Fatal("incorrect failure or premature cloud access", w.Code, links, w.Body.String())
				}
				if stage == 4 {
					category := map[string]string{"invalid": "invalid_credentials", "unavailable": "upstream_5xx", "mismatch": "uid_mismatch", "html": "invalid_response"}[mode]
					rows, _ := json.Marshal(logs.Snapshot())
					if !strings.Contains(string(rows), "分类="+category) || mode == "unavailable" && !strings.Contains(string(rows), "上游HTTP=503") {
						t.Fatal("未记录网盘核验失败分类或状态", mode)
					}
					if strings.Contains(w.Body.String(), "登录已失效") != (mode == "invalid") {
						t.Fatal("未区分登录失效和检查异常", mode)
					}
					for _, secret := range []string{"private-query", "SEID=private", "private upstream details", "viewer-token", upstream.URL + "/nav"} {
						if strings.Contains(string(rows), secret) || strings.Contains(w.Body.String(), secret) {
							t.Fatal("登录诊断泄露敏感信息", mode)
						}
					}
				}
				for _, entry := range logs.Snapshot() {
					encoded, _ := json.Marshal(entry)
					if strings.Contains(string(encoded), "admin-secret") || strings.Contains(string(encoded), "private upstream details") {
						t.Fatal("upstream secrets leaked")
					}
					if mode == "cancel" && (entry.Level == "ERROR" || entry.Level == "WARNING" || strings.Contains(string(encoded), "HTTP 403")) {
						t.Fatal("cancellation misreported", entry.Level)
					}
				}
				beforeUser, beforeCookie := userReads.Load(), cookieReads.Load()
				if next := request(background); next.Code != 302 || links != 1 {
					t.Fatal("healthy follow-up failed", next.Code, next.Body.String())
				}
				if userReads.Load()-beforeUser != 1 || cookieReads.Load()-beforeCookie != 1 {
					t.Fatal("duplicate request checks", userReads.Load()-beforeUser, cookieReads.Load()-beforeCookie)
				}
				// A source credential change during the cloud call must prevent the 302.
				h.pickDownload = func(context.Context, string, string, string) (string, error) {
					a, err := accounts.Get(primary)
					if err != nil {
						return "", err
					}
					empty := ""
					if err := accounts.Update(primary, a.Revision, a.Name, &empty); err != nil {
						return "", err
					}
					return "https://cdn.115.com/test", nil
				}
				if changed := request(background); changed.Code != 403 || changed.Header().Get("Location") != "" {
					t.Fatal("configuration change leaked a link", changed.Code)
				}
			})
		}
	}
}

type playbackIdentityChecker struct{}

func (playbackIdentityChecker) CheckCookie(context.Context, string) (bool, error) { return true, nil }
