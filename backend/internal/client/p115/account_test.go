package p115

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccountCheckCookie(t *testing.T) {
	const cookie = "UID=123_A; CID=test; SEID=test"
	if NewAccountClient().InfoURL != "https://my.115.com/?ct=ajax&ac=nav" {
		t.Fatal("登录核验接口不正确")
	}
	for _, tc := range []struct {
		name, body string
		code       int
		valid      bool
		wantErr    error
	}{
		{"布尔有效", `{"state":true,"data":{"user_id":123}}`, 200, true, nil},
		{"数值有效", `{"state":1,"data":{"user_id":"123"}}`, 200, true, nil},
		{"字符串有效", `{"state":"1","data":{"user_id":123,"vip":0}}`, 200, true, nil},
		{"布尔失效", `{"state":false}`, 200, false, nil},
		{"数值失效", `{"state":0,"data":[]}`, 200, false, nil},
		{"字符串失效", `{"state":"0","data":{"user_id":123}}`, 200, false, nil},
		{"身份不符", `{"state":true,"data":{"user_id":456}}`, 200, false, ErrAccountUIDMismatch},
		{"文本身份不符", `{"state":true,"data":{"user_id":"456"}}`, 200, false, ErrAccountUIDMismatch},
		{"身份缺失", `{"state":true,"data":{}}`, 200, false, ErrAccountResponse},
		{"身份空值", `{"state":true,"data":{"user_id":null}}`, 200, false, ErrAccountResponse},
		{"身份空串", `{"state":true,"data":{"user_id":""}}`, 200, false, ErrAccountResponse},
		{"身份数组", `{"state":true,"data":{"user_id":[123]}}`, 200, false, ErrAccountResponse},
		{"身份非数字", `{"state":true,"data":{"user_id":"abc"}}`, 200, false, ErrAccountResponse},
		{"身份为零", `{"state":true,"data":{"user_id":"0"}}`, 200, false, ErrAccountResponse},
		{"身份为负", `{"state":true,"data":{"user_id":"-1"}}`, 200, false, ErrAccountResponse},
		{"身份小数", `{"state":true,"data":{"user_id":123.0}}`, 200, false, ErrAccountResponse},
		{"资料缺失", `{"state":true}`, 200, false, ErrAccountResponse},
		{"字段缺失", `{}`, 200, false, ErrAccountResponse},
		{"字段空值", `{"state":null}`, 200, false, ErrAccountResponse},
		{"字段异常", `{"state":"true","data":{"user_id":123}}`, 200, false, ErrAccountResponse},
		{"未知数值", `{"state":2,"data":{"user_id":123}}`, 200, false, ErrAccountResponse},
		{"非法类型", `{"state":{},"data":{"user_id":123}}`, 200, false, ErrAccountResponse},
		{"非法响应", `<html>`, 200, false, ErrAccountResponse},
		{"损坏响应", `{"state":true,"data":{"user_id":123}}invalid`, 200, false, ErrAccountResponse},
		{"服务错误", `unavailable`, 503, false, nil},
		{"跳转登录", ``, 302, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.RequestURI != "/?ct=ajax&ac=nav" || r.Header.Get("Cookie") != cookie || r.Header.Get("User-Agent") != PlaybackUserAgent {
					t.Error("登录核验请求不符合预期")
				}
				w.Header().Set("Retry-After", "12")
				if tc.code == 302 {
					w.Header().Set("Location", "/redirect")
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := NewAccountClient()
			client.InfoURL = server.URL + "/?ct=ajax&ac=nav"
			valid, err := client.CheckCookie(context.Background(), cookie)
			if valid != tc.valid || tc.code == 200 && !errors.Is(err, tc.wantErr) {
				t.Fatalf("valid=%v err=%v", valid, err)
			}
			if tc.code != 200 {
				var upstream *HTTPError
				if !errors.As(err, &upstream) || upstream.Status != tc.code || upstream.Method != "GET" || upstream.Endpoint != strings.TrimPrefix(server.URL, "http://")+"/" || upstream.RetryAfter != 12*time.Second {
					t.Fatalf("上游错误信息不完整：%v", err)
				}
			}
		})
	}
}

func TestAccountCheckCookieUnconfiguredClient(t *testing.T) {
	for _, client := range []*AccountClient{nil, {}, {InfoURL: "https://example.invalid"}, {HTTP: http.DefaultClient, InfoURL: " "}} {
		if valid, err := client.CheckCookie(context.Background(), "UID=123_A"); valid || !errors.Is(err, errAccountClient) {
			t.Fatalf("客户端未初始化时应拒绝核验：%v", err)
		}
	}
}

func TestAccountRejectsEmptyAndMultilineCookie(t *testing.T) {
	// 使用未配置的客户端，确保无效输入不会发起任何网络请求。
	client := &AccountClient{}
	for _, value := range []string{"", "  ", "UID=123_A\r\nX-Test: value", "UID=123_A\nCID=test", "UID=123_A\r", "SEID=test", "UID=test", "UID=0_A", "UID=-1"} {
		valid, err := client.CheckCookie(context.Background(), value)
		if valid || err != nil {
			t.Fatalf("空值和多行输入应判为无效：%v", err)
		}
	}
}

func TestAccountRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := NewAccountClient()
	valid, err := client.CheckCookie(ctx, "UID=123_A")
	if valid || !errors.Is(err, context.Canceled) {
		t.Fatalf("未保留请求取消错误：%v", err)
	}
}

func TestAccountCheckCookieIgnoresSummaryCache(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/space" {
			_, _ = w.Write([]byte(`{"state":false}`))
			return
		}
		switch calls.Add(1) {
		case 1, 2:
			_, _ = w.Write([]byte(`{"state":true,"data":{"user_id":"123"}}`))
		default:
			_, _ = w.Write([]byte(`{"state":false}`))
		}
	}))
	defer server.Close()
	c := NewAccountClient()
	c.InfoURL, c.SpaceURL = server.URL, server.URL+"/space"
	const cookie = "UID=123_A"
	ctx := context.Background()
	if _, valid, err := c.QuerySummary(ctx, "primary", cookie); !valid || err != nil {
		t.Fatal("未生成展示摘要", err)
	}
	for _, want := range []bool{true, false} {
		if valid, err := c.CheckCookie(ctx, cookie); valid != want || err != nil {
			t.Fatal("播放核验复用了旧结果", valid, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("实时核验次数异常", calls.Load())
	}
}

func TestAccountCheckCookieBudgetAndCooling(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	c := NewAccountClient()
	c.InfoURL = server.URL
	budget := &RequestBudget{}
	ctx, trace := WithBudgetTrace(WithRequestBudget(context.Background(), budget))
	start := time.Now()
	valid, err := c.CheckCookie(ctx, "UID=123_A")
	var upstream *HTTPError
	if valid || !errors.As(err, &upstream) || upstream.Status != 429 || upstream.RetryAfter != 30*time.Second || budget.CoolingUntil() < start.Add(30*time.Second).UnixMilli() {
		t.Fatal("429 未保留限流信息", valid, err)
	}
	valid, err = c.CheckCookie(ctx, "UID=456_A")
	stages, _ := trace.Snapshot()
	if valid || !errors.Is(err, ErrShareThrottled) || calls.Load() != 1 || stages["credential_check"] != 1 || len(stages) != 1 {
		t.Fatal("未按凭据检查阶段共用全局冷却", valid, err, stages)
	}
}
