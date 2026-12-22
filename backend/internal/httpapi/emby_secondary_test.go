package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

// 真正走副服端口登录、取链和下载。主服只参与管理端关联，不接收播放器的任何请求。
func TestSecondaryProxyPlaybackDownload(t *testing.T) {
	for _, source := range []string{"primary", "personal", "assigned"} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			const uid = "1234567890abcdef1234567890abcdef"
			const key = "secondary-test-unique-key"
			const path = "http://nas/api/share115/abc/0123456789ABCDEF0123456789ABCDEF01234567/pass/123"
			owner := fmt.Sprintf("%x", sha256.Sum256([]byte("main\x00"+uid)))
			var mainHits, policyWrites atomic.Int32
			var disabled, denyDownload, denyItem atomic.Bool
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mainHits.Add(1)
				fmt.Fprintf(w, `{"Id":%q,"Name":"owner","Policy":{}}`, uid)
			}))
			defer main.Close()
			side := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/emby/System/Info":
					fmt.Fprint(w, `{"Id":"side"}`)
				case "/emby/Users/AuthenticateByName":
					fmt.Fprintf(w, `{"AccessToken":"viewer","ServerId":"side","User":{"Id":%q,"Name":"secondary"}}`, uid)
				case "/emby/Users/" + uid:
					fmt.Fprintf(w, `{"Id":%q,"Name":"secondary","Policy":{"EnableMediaPlayback":true,"EnableContentDownloading":%t,"IsDisabled":%t,"EnableVideoPlaybackTranscoding":false,"EnableAudioPlaybackTranscoding":false,"EnablePlaybackRemuxing":%t,"EnableSyncTranscoding":false,"EnableMediaConversion":false}}`, uid, !denyDownload.Load(), disabled.Load(), policyWrites.Load() == 0)
				case "/emby/Users/" + uid + "/Policy":
					var p map[string]any
					if r.Header.Get("X-Emby-Token") != key || json.NewDecoder(r.Body).Decode(&p) != nil || p["EnablePlaybackRemuxing"] != false {
						t.Error("副服策略或凭据错误")
						w.WriteHeader(403)
						return
					}
					policyWrites.Add(1)
					w.WriteHeader(204)
				case "/emby/Users/" + uid + "/Items/movie":
					fmt.Fprintf(w, `{"Id":"movie","CanDownload":%t,"PlayAccess":"Full","MediaSources":[{"Id":"src","Path":%q,"SupportsDirectPlay":true}]}`, !denyItem.Load(), path)
				default:
					w.WriteHeader(404)
				}
			}))
			defer side.Close()
			dir := t.TempDir()
			file := filepath.Join(dir, "side.db")
			db, err := storage.Open(ctx, file)
			must(err)
			defer db.Close()
			accounts, err := service.OpenP115AccountsSQLite(ctx, db, dir, "test")
			must(err)
			id, err := accounts.AddPrimary("primary")
			must(err)
			cookie := "UID=123_A; SEID=dummy"
			must(accounts.Update(id, 1, "primary", &cookie))
			must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: owner, ServerID: "main", EmbyID: uid, Username: "owner"}))
			r := model.MemberPlayback{UserID: owner, ServerID: "main", EmbyURL: main.URL, EmbyID: uid, Source: source, Stage: "ready", Provisioned: true}
			must(db.SaveMemberPlayback(ctx, r))
			target := "UID=456_A; SEID=dummy"
			switch source {
			case "personal":
				r, err = accounts.BindMember(ctx, r, "reader", target, 0)
				must(err)
				_, err = accounts.SetMemberDirectory(ctx, r, r.PendingAccountID, 1, "123")
				must(err)
			case "assigned":
				pool, err := accounts.Add("pool")
				must(err)
				must(accounts.Update(pool, 1, "pool", &target))
				must(accounts.UpdatePlaybackDirectory(pool, 2, "123"))
			}
			store, err := service.NewSessionStore(filepath.Join(dir, "main.enc"), "secret")
			must(err)
			raw, err := json.Marshal(service.EmbyConfig{URL: main.URL, ServerID: "main", APIKey: "main-key"})
			must(err)
			must(store.Save(string(raw)))
			es, err := service.NewEmbyService(store, db)
			must(err)
			drive := &poolProtocolDrive{}
			m, err := service.NewMemberPlayback(ctx, db, accounts, es, drive, drive, nil)
			must(err)
			logs := service.NewEmbyProxyLogs(&service.GenerationLogs{})
			cache, err := service.NewSQLitePlaybackCache(ctx, db, nil, accounts, drive, logs)
			must(err)
			cache.Members = m
			m.Cache = cache
			identities, err := service.NewEmbyPlaybackIdentities(nil)
			must(err)
			proxy, err := service.NewEmbyProxy(ctx, db, nil, accounts, func(c service.EmbyProxyConfig) http.Handler {
				h := NewEmbyCachedProxyHandler(c, accounts, NewShareAPI(func() string { return "" }), cache, logs, identities).(*embyProxyHandler)
				h.download = func(_ context.Context, _ *p115.ShareInfo, _, cookie, _ string) (string, error) {
					if source != "primary" || p115.CookieUserID(cookie) != "123" {
						t.Error("错误回退到主网盘")
					}
					return "https://cdn.115.com/primary", nil
				}
				return h
			})
			must(err)
			defer proxy.Close()
			m.BindProxy(proxy)
			serviceList, err := service.NewSecondaryEmbyService(ctx, m, proxy, 3002)
			must(err)
			defer serviceList.Close()
			l, err := net.Listen("tcp", ":0")
			must(err)
			port := l.Addr().(*net.TCPAddr).Port
			must(l.Close())
			name, on := "side", true
			sid, err := serviceList.Save(ctx, "", service.SecondaryEmbyInput{Name: &name, URL: &side.URL, APIKey: key, ProxyPort: &port, ProxyEnabled: &on})
			must(err)
			_, err = m.BindEmbyAccount(ctx, owner, uid, false, true, "side")
			must(err)
			mainHits.Store(0)
			client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			defer client.CloseIdleConnections()
			call := func(method, path string, want int) {
				t.Helper()
				req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d", port)+path, nil)
				must(err)
				res, err := client.Do(req)
				must(err)
				defer res.Body.Close()
				data, _ := io.ReadAll(res.Body)
				if res.StatusCode != want {
					t.Fatalf("状态 %d 期望 %d %s", res.StatusCode, want, data)
				}
				if want == 302 {
					expected := "https://cdn.115.com/pool"
					if source == "primary" {
						expected = "https://cdn.115.com/primary"
					}
					if res.Header.Get("Location") != expected {
						t.Fatal("取链来源错误")
					}
				}
			}
			const play = "/cinema115/play?ItemId=movie&MediaSourceId=src&api_key=viewer"
			const download = "/Items/movie/Download?MediaSourceId=src&api_key=viewer"
			call("POST", "/emby/Users/AuthenticateByName", 200)
			call("GET", play, 302)
			call("GET", download, 403)
			_, err = serviceList.Save(ctx, sid, service.SecondaryEmbyInput{AllowDownload: &on})
			must(err)
			call("GET", play, 302)
			call("GET", download, 302)
			denyDownload.Store(true)
			call("GET", download, 403)
			denyDownload.Store(false)
			denyItem.Store(true)
			call("GET", download, 403)
			disabled.Store(true)
			call("GET", play, 403)
			if mainHits.Load() != 0 || policyWrites.Load() != 1 {
				t.Fatal("实时授权或策略写入串服")
			}
			for _, suffix := range []string{"", "-wal"} {
				raw, err := os.ReadFile(file + suffix)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte(key)) {
					t.Fatal("副服密钥以明文落盘")
				}
			}
			if strings.Contains(fmt.Sprint(logs.Snapshot()), key) {
				t.Fatal("密钥进入日志")
			}
		})
	}
}
