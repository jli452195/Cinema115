package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
)

type recycleHTTPFake struct {
	calls            int
	runErr           error
	cookie, password string
	onRun            func()
}

func (f *recycleHTTPFake) CleanRecycleBinWithCheck(_ context.Context, cookie, password string, beforeSend func() error) error {
	if err := beforeSend(); err != nil {
		return err
	}
	f.calls++
	f.cookie, f.password = cookie, password
	if f.onRun != nil {
		f.onRun()
	}
	return f.runErr
}

func TestRecycleCleanAPI(t *testing.T) {
	_, accounts, _ := setupAccountsAPI(t, nil, nil)
	r := gin.New()
	fake := &recycleHTTPFake{}
	logs := &service.GenerationLogs{}
	recycle := service.NewP115RecycleService(accounts, fake, &service.MemberPlaybackService{}, logs)
	RegisterP115Accounts(r.Group("/api/admin"), accounts, nil, nil, nil, P115AccountServices{Recycle: recycle})
	const path = "/accounts/default/recycle-clean"
	const config = `{"revision":2,"recycleRevision":0,"enabled":true,"cron":"0 1 * * *","password":"private-code"}`
	const run = `{"revision":2}`
	check := func(text string) {
		t.Helper()
		for _, secret := range []string{"private-code", "first-private", "SEID=", `"password"`, "raw-upstream"} {
			if strings.Contains(text, secret) {
				t.Fatal("响应或日志泄露敏感信息")
			}
		}
	}
	request := func(method, url, body string, code int) service.P115RecycleCleanView {
		t.Helper()
		w := accountRequest(t, r, method, url, body, code)
		check(w.Body.String())
		var result struct {
			Code     string                       `json:"code"`
			View     service.P115RecycleCleanView `json:"recycleClean"`
			Accounts []service.P115AccountView    `json:"accounts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code == 409 && result.Code == "recycle_clean_busy" {
			t.Fatal("版本冲突不能标记为正在清空")
		}
		if method == "PUT" && code == 200 && (len(result.Accounts) != 2 || result.Accounts[0].RecycleClean == nil || *result.Accounts[0].RecycleClean != result.View) {
			t.Fatal("管理列表缺少回收站状态")
		}
		return result.View
	}
	for _, invalid := range []string{
		`{"revision":2,"recycleRevision":0,"enabled":true,"cron":"0,5 * * * *"}`,
		`{"revision":2,"recycleRevision":0,"enabled":true,"cron":""}`,
		`{"revision":2,"recycleRevision":0,"enabled":true,"cron":"0 0 31 2 *"}`,
		`{"revision":2,"recycleRevision":0,"enabled":false,"cron":"","password":"private-code","clearPassword":true}`,
		`{"revision":2,"recycleRevision":0,"enabled":false,"cron":"","typo":1}`,
		`{"revision":2,"recycleRevision":0}`, config + "{}", strings.Repeat(" ", 16384) + config,
	} {
		request("PUT", path, invalid, 400)
	}
	request("POST", path+"/run", `{"revision":2,"password":"private-code"}`, 400)
	request("POST", path+"/run", `{"revision":2}{}`, 400)
	request("POST", "/accounts/missing/recycle-clean/run", run, 404)
	request("PUT", "/accounts/missing/recycle-clean", config, 404)
	v := request("PUT", path, config, 200)
	if !v.PasswordSet || !v.Enabled || v.NextRunAt == "" || v.Revision != 1 || v.Timezone == "" {
		t.Fatal("未正确保存配置")
	}
	saved, err := accounts.Get("default")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"revision":2,"enabled":false,"cron":"","clearPassword":true}`, 400},
		{`{"revision":2,"recycleRevision":null,"enabled":false,"cron":"","clearPassword":true}`, 400},
		{`{"revision":2,"recycleRevision":0,"enabled":false,"cron":"","clearPassword":true}`, 409},
	} {
		request("PUT", path, tc.body, tc.status)
		current, err := accounts.Get("default")
		if err != nil || current.RecycleClean != saved.RecycleClean || current.Revision != saved.Revision {
			t.Fatal("缺失、空值或过期的回收站版本覆盖了现有配置")
		}
	}
	request("PUT", path, `{"revision":1,"recycleRevision":1,"enabled":false,"cron":""}`, 409)
	request("POST", path+"/run", `{"revision":1}`, 409)
	if fake.calls != 0 {
		t.Fatal("无效请求不能触发清空")
	}
	fake.onRun = func() {
		fake.onRun = nil
		w := accountRequest(t, r, "POST", path+"/run", run, 409)
		var failure struct{ Error, Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &failure); err != nil || failure.Code != "recycle_clean_busy" || failure.Error != "该账号正在清空回收站，请稍候重试" {
			t.Fatal("并发重入未返回独立错误码")
		}
	}
	for i, tc := range []struct {
		err    error
		code   int
		status string
		paused bool
	}{
		{p115.ErrRecyclePasswordRequired, 422, "password_required", true},
		{p115.ErrShareLoginRequired, 422, "invalid_login", true},
		{&p115.HTTPError{Status: 429}, 429, "error", true},
		{p115.ErrShareThrottled, 429, "error", true},
		{p115.ErrRateQueueFull, 503, "error", true},
		{&p115.HTTPError{Status: 503}, 502, "error", true},
		{errors.New("raw-upstream SEID=first-private private-code"), 502, "error", true},
		{nil, 200, "ok", false},
	} {
		fake.runErr = tc.err
		view := request("POST", path+"/run", run, tc.code)
		if view.LastStatus != tc.status || view.Paused != tc.paused || view.LastRunAt == "" || view.LastMessage == "" || (view.NextRunAt == "") != tc.paused {
			t.Errorf("执行状态错误: %d", i)
		}
		a, err := accounts.Get("default")
		if err != nil || a.Revision != 2 || a.RecycleClean.Revision != 1 || a.RecycleClean.LastStatus != tc.status || fake.password != "private-code" || fake.cookie != a.Cookie || fake.calls != i+1 {
			t.Fatalf("执行凭据或结果写回异常: %d", i)
		}
	}
	entries := logs.Snapshot("ALL", "ALL")
	if len(entries) != fake.calls {
		t.Fatalf("日志条数异常: %d", len(entries))
	}
	check(fmt.Sprint(entries))
	if !request("PUT", path, `{"revision":2,"recycleRevision":1,"enabled":false,"cron":""}`, 200).PasswordSet {
		t.Fatal("不传安全码应保留")
	}
	if request("PUT", path, `{"revision":2,"recycleRevision":2,"enabled":false,"cron":"","clearPassword":true}`, 200).PasswordSet {
		t.Fatal("未清除安全码")
	}
	empty := ""
	if err := accounts.Update("default", 2, "默认账号", &empty); err != nil {
		t.Fatal(err)
	}
	request("POST", path+"/run", `{"revision":3}`, 400)
	request("PUT", path, `{"revision":3,"recycleRevision":0,"enabled":false,"cron":""}`, 400)
}
