package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"strm115/backend/internal/client/tgtodrive"
)

type tgtoDriveFixture struct {
	url, path                      string
	logins, searches, copies, user atomic.Int32
	expire, unlocked               atomic.Bool
	s                              *TgtoDriveService
}

func newTgtoDriveFixture(t *testing.T, copyLink http.HandlerFunc) *tgtoDriveFixture {
	t.Helper()
	f := &tgtoDriveFixture{path: filepath.Join(t.TempDir(), "test.enc")}
	f.user.Store(17)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/login" {
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || in["username"] != "admin" || in["password"] != "test-password" {
				t.Error("密码登录参数错误")
			}
			f.expire.Store(false)
			http.SetCookie(w, &http.Cookie{Name: "session", Value: fmt.Sprintf("secret-session-%d", f.logins.Add(1))})
			fmt.Fprint(w, `{"success":true}`)
			return
		}
		if r.Header.Get("Authorization") == "Bearer test-token" {
			if r.Header.Get("Cookie") != "" {
				t.Error("令牌模式不应发送会话")
			}
		} else if r.Header.Get("Cookie") != fmt.Sprintf("session=secret-session-%d", f.logins.Load()) {
			t.Error("会话错误")
			w.WriteHeader(401)
			return
		}
		if f.expire.Load() {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/re0/status":
			fmt.Fprintf(w, `{"success":true,"authorized":true,"status_available":true,"user":{"id":%d,"nickname":"用户","username":"re0","points":2932,"checked_in_today":true}}`, f.user.Load())
		case "/api/media/resources/search":
			f.searches.Add(1)
			fmt.Fprintf(w, `{"success":true,"data":{"items":[
				{"provider":"115","slug":"paid","points_known":true,"unlock_points":4,"is_unlocked":%t},
				{"provider":"115","slug":"unknown"},
				{"provider":"115","slug":"owned","is_unlocked":true},
				{"provider":"115","slug":"free","points_known":true,"unlock_points":0}
			]}}`, f.unlocked.Load())
		case "/api/media/resources/copy-link":
			f.copies.Add(1)
			if copyLink != nil {
				copyLink(w, r)
				return
			}
			fmt.Fprint(w, `{"success":true,"data":{"share_url":"https://115.com/s/abc?password=test-code"}}`)
		default:
			t.Error("意外请求")
		}
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	f.reload(t)
	if _, err := f.s.Configure(context.Background(), TgtoDriveConfigInput{BaseURL: f.url, Username: "admin", Password: "test-password", AutoLogin: true}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *tgtoDriveFixture) reload(t *testing.T) {
	t.Helper()
	store, err := NewSessionStore(f.path, "local-test-key")
	if err != nil {
		t.Fatal(err)
	}
	f.s, err = NewTgtoDriveService(store)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *tgtoDriveFixture) search(t *testing.T, refresh bool) TgtoDriveSearchView {
	t.Helper()
	view, err := f.s.Search(context.Background(), tgtodrive.SearchInput{Kind: "tv", TMDBID: 123, Refresh: refresh})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func (f *tgtoDriveFixture) checkSecrets(t *testing.T) {
	t.Helper()
	view, _ := json.Marshal(f.s.View())
	file, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"test-password", "secret-session", "test-token"} {
		if strings.Contains(string(view), secret) || strings.Contains(string(file), secret) {
			t.Fatal("出现未脱敏的凭据")
		}
	}
}

func TestTgtoDriveConfigurationAndRenewal(t *testing.T) {
	ctx := context.Background()
	f := newTgtoDriveFixture(t, nil)
	f.checkSecrets(t)
	f.expire.Store(true)
	v, err := f.s.Verify(ctx)
	if err != nil || !v.Session.OK || !v.RE0.OK || v.RE0.Points == nil || *v.RE0.Points != 2932 || !v.RE0.CheckedInToday || f.logins.Load() != 2 {
		t.Fatal("状态检查未成功续期", err)
	}
	f.reload(t)
	f.expire.Store(true)
	f.search(t, false)
	f.reload(t)
	f.search(t, false)
	if f.logins.Load() != 3 {
		t.Fatal("搜索续期未持久化")
	}
	for _, in := range []TgtoDriveConfigInput{
		{BaseURL: f.url, Username: "new"},
		{BaseURL: "https://other.invalid", Username: "admin"},
		{BaseURL: f.url, Username: "admin", AuthMode: "token"},
	} {
		if _, err := f.s.Configure(ctx, in); !errors.Is(err, tgtodrive.ErrInput) {
			t.Fatal("配置变化时错误复用了凭据", err)
		}
	}
	if _, err := f.s.Configure(ctx, TgtoDriveConfigInput{BaseURL: f.url + "/", Username: "admin"}); err != nil {
		t.Fatal("未复用同配置密码", err)
	}
	f.expire.Store(true)
	if _, err := f.s.Verify(ctx); !errors.Is(err, tgtodrive.ErrUnauthorized) || f.logins.Load() != 4 {
		t.Fatal("关闭自动登录后仍然续期", err)
	}
	f.expire.Store(false)
	in := TgtoDriveConfigInput{BaseURL: f.url, AuthMode: "token", Token: "test-token", AutoLogin: true}
	if v, err = f.s.Configure(ctx, in); err != nil || !v.HasToken || v.AutoLogin || v.AuthMode != "token" {
		t.Fatal("令牌模式配置失败", err)
	}
	f.checkSecrets(t)
	f.reload(t)
	in.Token = ""
	if _, err = f.s.Configure(ctx, in); err != nil {
		t.Fatal("未复用同配置令牌", err)
	}
	// 模拟保留了自动登录标志的旧令牌配置。
	f.s.doc.View.AutoLogin = true
	f.expire.Store(true)
	if _, err = f.s.Verify(ctx); !errors.Is(err, tgtodrive.ErrUnauthorized) || f.logins.Load() != 4 {
		t.Fatal("令牌模式错误续期", err)
	}
	if _, err = f.s.Search(ctx, tgtodrive.SearchInput{Kind: "movie", TMDBID: 1}); !errors.Is(err, tgtodrive.ErrUnauthorized) || f.logins.Load() != 4 {
		t.Fatal("令牌模式搜索不应触发密码登录", err)
	}
}

func TestTgtoDriveOptionalStatus(t *testing.T) {
	f := newTgtoDriveFixture(t, nil)
	for _, tc := range []struct {
		response string
		ok       bool
	}{
		{`{"success":true,"authorized":true}`, true},
		{`{"success":true,"authorized":true,"status_available":false}`, false},
		{`{"success":true,"authorized":false}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, tc.response)
		}))
		view, err := f.s.Configure(context.Background(), TgtoDriveConfigInput{BaseURL: server.URL, AuthMode: "token", Token: "test-token"})
		server.Close()
		if err != nil || view.RE0.OK != tc.ok {
			t.Fatal("RE0 可用性判断错误", err)
		}
	}
}

func TestTgtoDriveSearchAndUnlock(t *testing.T) {
	ctx := context.Background()
	f := newTgtoDriveFixture(t, nil)
	view := f.search(t, false)
	if view.ID == "" || view.RE0Points == nil || *view.RE0Points != 2932 || time.Until(view.ExpiresAt) < 14*time.Minute || view.Links == nil || f.search(t, false).ID != view.ID || f.searches.Load() != 1 {
		t.Fatal("搜索快照缓存错误")
	}
	fresh := f.search(t, true)
	if fresh.ID == view.ID || f.searches.Load() != 2 {
		t.Fatal("强制刷新未替换报价")
	}
	price, changed := 4, 3
	for _, in := range []TgtoDriveUnlockInput{
		{SearchID: view.ID, Slug: "free"},
		{SearchID: fresh.ID, Slug: "other"},
		{SearchID: fresh.ID, Slug: "unknown"},
		{SearchID: fresh.ID, Slug: "unknown", ConfirmPaid: true, ExpectedPoints: &price},
		{SearchID: fresh.ID, Slug: "paid", ExpectedPoints: &price},
		{SearchID: fresh.ID, Slug: "paid", ConfirmPaid: true},
		{SearchID: fresh.ID, Slug: "paid", ConfirmPaid: true, ExpectedPoints: &changed},
	} {
		in.RequestID = "attempt"
		var conflict TgtoDriveConflict
		if _, err := f.s.Unlock(ctx, in); !errors.As(err, &conflict) {
			t.Fatal("不应放行解锁", err)
		}
	}
	if f.copies.Load() != 0 {
		t.Fatal("报价校验失败后发起了解锁")
	}
	in := TgtoDriveUnlockInput{SearchID: fresh.ID, Slug: "paid", RequestID: "attempt", ExpectedPoints: &price, ConfirmPaid: true}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			input := in
			input.RequestID = fmt.Sprint(i)
			res, err := f.s.Unlock(ctx, input)
			if err != nil || res.ShareURL != "https://115cdn.com/s/abc?password=test-code" || res.UnlockedAt.IsZero() {
				t.Error("并发解锁失败", err)
			}
		}(i)
	}
	wg.Wait()
	if res, err := f.s.Unlock(ctx, in); err != nil || !res.Cached || f.copies.Load() != 1 {
		t.Fatal("重复解锁", err)
	}
	for _, slug := range []string{"owned", "free"} {
		if _, err := f.s.Unlock(ctx, TgtoDriveUnlockInput{SearchID: fresh.ID, Slug: slug, RequestID: slug}); err != nil {
			t.Error("已解锁或免费资源不应要求确认", err)
		}
	}
	if res, err := f.s.Unlock(ctx, TgtoDriveUnlockInput{SearchID: fresh.ID, Slug: "unknown", RequestID: "unknown", ConfirmPaid: true}); err != nil || res.ShareURL != "https://115cdn.com/s/abc?password=test-code" {
		t.Fatal("确认后应允许解锁积分未知资源", err)
	}
	if res, err := f.s.Unlock(ctx, TgtoDriveUnlockInput{SearchID: fresh.ID, Slug: "unknown", RequestID: "unknown-2", ConfirmPaid: true}); err != nil || !res.Cached {
		t.Fatal("已解锁的未知积分资源应复用缓存", err)
	}
	if links := f.search(t, false).Links; len(links) != 4 || links["paid"].ShareURL == "" || links["unknown"].ShareURL == "" {
		t.Fatal("未附加已解锁链接")
	}
	f.user.Add(1)
	if _, err := f.s.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Unlock(ctx, in); !errors.Is(err, staleTgtoDriveSearch) {
		t.Fatal("切换 RE0 账号后沿用了原缓存")
	}
	in.SearchID = f.search(t, false).ID
	if _, err := f.s.Unlock(ctx, in); err != nil || f.copies.Load() != 5 {
		t.Fatal("新账号应独立解锁", err)
	}
	in.SearchID = fresh.ID
	if res, err := f.s.Unlock(ctx, in); !errors.Is(err, staleTgtoDriveSearch) || res.ShareURL != "" {
		t.Fatal("旧搜索取到了新账号缓存的链接", err)
	}
	if v, err := f.s.Clear(); err != nil || v.Configured || len(f.s.links) != 0 || len(f.s.searches) != 0 {
		t.Fatal("清除配置失败", err)
	}
	if _, err := os.Stat(f.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("会话文件未清除")
	}
}

func TestTgtoDriveCacheScopeAndExpiry(t *testing.T) {
	ctx := context.Background()
	f := newTgtoDriveFixture(t, nil)
	view := f.search(t, false)
	in := TgtoDriveUnlockInput{SearchID: view.ID, Slug: "free", RequestID: "test"}
	f.s.searches[view.ID].view.ExpiresAt = time.Now().Add(-time.Second)
	if _, err := f.s.Unlock(ctx, in); !errors.Is(err, staleTgtoDriveSearch) || f.copies.Load() != 0 {
		t.Fatal("过期搜索仍能解锁")
	}
	in.SearchID = f.search(t, false).ID
	for i := 0; i < 500; i++ {
		f.s.links[fmt.Sprint(i)] = TgtoDriveLink{UnlockedAt: time.Unix(int64(i), 0)}
	}
	if _, err := f.s.Unlock(ctx, in); err != nil || len(f.s.links) != 500 {
		t.Fatal("链接缓存未按上限淘汰", err)
	}
	if _, ok := f.s.links["0"]; ok {
		t.Fatal("最早的链接未被淘汰")
	}
	if links := f.search(t, false).Links; len(links) != 1 || links["free"].ShareURL == "" {
		t.Fatal("搜索返回了无关链接")
	}
	foreign := in
	foreign.Slug = "1"
	if res, err := f.s.Unlock(ctx, foreign); !errors.Is(err, staleTgtoDriveSearch) || res.ShareURL != "" || res.Cached {
		t.Fatal("返回了搜索结果之外的缓存链接", err)
	}
	f.s.searches[in.SearchID].view.ExpiresAt = time.Now().Add(-time.Second)
	if res, err := f.s.Unlock(ctx, in); !errors.Is(err, staleTgtoDriveSearch) || res.ShareURL != "" || res.Cached {
		t.Fatal("过期搜索仍可取缓存链接", err)
	}
	if _, err := f.s.Configure(ctx, TgtoDriveConfigInput{BaseURL: f.url, AuthMode: "token", Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Unlock(ctx, in); !errors.Is(err, staleTgtoDriveSearch) || len(f.s.links) != 0 {
		t.Fatal("切换凭据后旧缓存仍有效")
	}
}

func TestTgtoDrivePaidTimeoutBlocksNewRequestID(t *testing.T) {
	var first atomic.Bool
	f := newTgtoDriveFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if !first.Swap(true) {
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"share_url":"https://115cdn.com/s/abc"}}`)
	})
	price := 4
	in := TgtoDriveUnlockInput{SearchID: f.search(t, false).ID, Slug: "paid", RequestID: "first", ExpectedPoints: &price, ConfirmPaid: true}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := f.s.Unlock(ctx, in); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("未模拟付费解锁超时", err)
	}
	in.RequestID = "second"
	if _, err := f.s.Unlock(context.Background(), in); err != TgtoDriveConflict("该资源已发起过解锁，请刷新搜索确认解锁状态") || f.copies.Load() != 1 {
		t.Fatal("同一搜索更换请求编号后重复扣分", err)
	}
	f.unlocked.Store(true)
	in.SearchID = f.search(t, true).ID
	in.ExpectedPoints, in.ConfirmPaid = nil, false
	if res, err := f.s.Unlock(context.Background(), in); err != nil || res.ShareURL == "" || f.copies.Load() != 2 {
		t.Fatal("刷新后已解锁资源应可直接取链", err)
	}
}

func TestTgtoDriveUnlockNeverReplays(t *testing.T) {
	for _, code := range []int{401, 500, 200, 0} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f := newTgtoDriveFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if code == 0 {
					io.Copy(io.Discard, r.Body)
					<-r.Context().Done()
					return
				}
				w.WriteHeader(code)
				fmt.Fprint(w, `{"success":true,"data":{"share_url":"https://example.com/s/x"}}`)
			})
			in := TgtoDriveUnlockInput{SearchID: f.search(t, false).ID, Slug: "free", RequestID: "same"}
			ctx := context.Background()
			if code == 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			}
			if _, err := f.s.Unlock(ctx, in); err == nil || (code == 0 && !errors.Is(err, context.DeadlineExceeded)) {
				t.Fatal("未拒绝异常解锁结果", err)
			}
			if _, err := f.s.Unlock(context.Background(), in); err == nil || f.copies.Load() != 1 || f.logins.Load() != 1 || len(f.s.links) != 0 {
				t.Fatal("重复扣分风险或错误缓存了链接", err)
			}
		})
	}
}
