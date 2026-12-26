package p115

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCleanRecycleBin(t *testing.T) {
	const cookie = "UID=123_A; SEID=private-cookie"
	const pw = "private-password +&="
	for _, tc := range []struct {
		name, password, body string
		status               int
		want                 error
	}{
		{"默认安全码", "", `{"state":true}`, 200, nil},
		{"有安全码", pw, `{"state":1}`, 200, nil},
		{"字符串成功", pw, `{"state":"1"}`, 200, nil},
		{"缺少安全码", "", `{"state":false,"error":"请输入安全密码"}`, 200, ErrRecyclePasswordRequired},
		{"密码错误", pw, `{"state":"0","msg":"密码错误 private-password"}`, 200, ErrRecyclePasswordRequired},
		{"密钥", pw, `{"state":0,"message":"安全密钥错误"}`, 200, ErrRecyclePasswordRequired},
		{"失效", pw, `{"state":0,"errno":99}`, 200, ErrShareLoginRequired},
		{"登录码", "", `{"state":"0","errno":"990001"}`, 200, ErrShareLoginRequired},
		{"登录提示", "", `{"state":false,"error_msg":"请先登录"}`, 200, ErrShareLoginRequired},
		{"未认证", pw, "", 401, ErrShareLoginRequired},
		{"重定向", pw, "", 302, ErrShareLoginRequired},
		{"页面", pw, "<html>private-cookie</html>", 200, ErrShareLoginRequired},
		{"失败", pw, `{"state":false,"error":"private-cookie"}`, 200, ErrRecycleCleanFailed},
		{"非 JSON", pw, "private-password", 200, ErrRecycleCleanFailed},
		{"上游异常", pw, "private-cookie", 503, nil},
		{"限流", pw, "private-password", 429, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/rb/clean" {
					t.Error("跟随了跳转")
					return
				}
				if r.Method != "POST" || r.Header.Get("Cookie") != cookie || r.UserAgent() != PlaybackUserAgent || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
					t.Error("请求头或方法不符")
				}
				body, err := io.ReadAll(r.Body)
				want := "password=000000"
				if tc.password != "" {
					want = "password=" + url.QueryEscape(tc.password)
				}
				if err != nil || string(body) != want {
					t.Error("表单不符")
				}
				w.Header().Set("Location", "/login")
				w.Header().Set("Retry-After", "15")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			client := NewAccountClient()
			client.RecycleCleanURL = srv.URL + "/rb/clean"
			budget := &RequestBudget{}
			ctx, trace := WithBudgetTrace(WithRequestBudget(context.Background(), budget))
			before := time.Now()
			err := client.CleanRecycleBin(ctx, cookie, tc.password)
			if err != nil && strings.Contains(err.Error(), "private-") {
				t.Fatal("错误信息泄露敏感数据")
			}
			if tc.status >= 429 {
				var e *HTTPError
				if !errors.As(err, &e) || e.Status != tc.status || e.RetryAfter != 15*time.Second {
					t.Fatalf("HTTP 错误分类有误: %v", err)
				}
				if tc.status == 429 && (budget.CoolingUntil() < before.Add(15*time.Second).UnixMilli() || !errors.Is(client.CleanRecycleBin(ctx, "UID=456_B", ""), ErrShareThrottled)) {
					t.Error("未遵循跨账号冷却")
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			stages, _ := trace.Snapshot()
			if stages["recycle_clean"] != 1 {
				t.Fatal("写请求未按阶段计入预算或被重复发送")
			}
		})
	}
}

func TestCleanRecycleBinRejectCookie(t *testing.T) {
	client := NewAccountClient()
	client.RecycleCleanURL = "://"
	for _, s := range []string{"", "UID=0", "SEID=abc", "UID=1_A\r\nSEID=a", "UID=xyz", "UID=123_A; UID=456_B"} {
		if err := client.CleanRecycleBin(context.Background(), s, ""); !errors.Is(err, ErrShareLoginRequired) {
			t.Error("应在发送请求前拒绝无效凭据")
		}
	}
}

func TestCleanRecycleBinChecksAfterBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("预算等待期间已撤销授权，不能发送请求")
	}))
	defer srv.Close()
	client := NewAccountClient()
	client.RecycleCleanURL = srv.URL
	authorized := true
	budget := &RequestBudget{wait: func(context.Context, time.Time) error {
		authorized = false
		return nil
	}}
	canceled := errors.New("已撤销授权")
	err := client.CleanRecycleBinWithCheck(WithRequestBudget(context.Background(), budget), "UID=123_A", "", func() error {
		if !authorized {
			return canceled
		}
		return nil
	})
	if !errors.Is(err, canceled) {
		t.Fatalf("未在预算放行后复核: %v", err)
	}
}
