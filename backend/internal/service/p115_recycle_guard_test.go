package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func TestRecycleRevisionPreservesRelay(t *testing.T) {
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	primary := recycleTestAccount(t, accounts, "123", true)
	extra := recycleTestAccount(t, accounts, "456", false)
	pool, _ := poolTest(t)
	members := &MemberPlaybackService{accounts: accounts, Pool: pool}
	if err := members.SetED2KRelay(context.Background(), extra.ID, true, &extra.Revision); err != nil {
		t.Fatal(err)
	}
	relay := &ED2KRelayService{members: members}
	job := model.ED2KRelayJob{PrimaryAccountID: primary.ID, PrimaryUID: primary.UID, PrimaryCredentialScope: ed2kCredentialScope(primary)}
	attempt := model.ED2KRelayAttempt{ExecutorAccountID: extra.ID, ExecutorUID: extra.UID, ExecutorRevision: extra.Revision, ExecutorCredentialScope: ed2kCredentialScope(extra)}
	dir := model.ED2KRelayDir{AccountID: extra.ID, UID: extra.UID, Revision: extra.Revision, CredentialScope: ed2kCredentialScope(extra), DirName: relayShortDirPrefix + "12345678"}
	for _, a := range []P115Account{primary, extra} {
		in := RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Cron: "5 3 * * *", Enabled: true, Password: "new-code"}
		view, err := accounts.UpdateRecycleClean(a.ID, in)
		if err != nil || view.Revision != 2 {
			t.Fatalf("回收站版本未递增: %v", err)
		}
		if _, err = accounts.UpdateRecycleClean(a.ID, in); !errors.Is(err, ErrAccountChanged) {
			t.Fatal("重复提交旧回收站版本未被拦截")
		}
		current, err := accounts.Get(a.ID)
		if err != nil || current.Revision != a.Revision || ed2kCredentialScope(current) != ed2kCredentialScope(a) {
			t.Fatal("保存回收站配置改变了在途凭据")
		}
	}
	if _, ok := relay.primary(&job); !ok {
		t.Fatal("在途主账号失效")
	}
	if _, ok := relay.executor(attempt); !ok {
		t.Fatal("在途中转账号失效")
	}
	if _, ok := relay.sharedDirExecutor(dir); !ok {
		t.Fatal("原临时目录无法清理")
	}
	if !members.AccountOptions()[0].ED2KRelayEnabled {
		t.Fatal("中转授权失效")
	}
}

func TestRecycleScheduleSameUIDSlot(t *testing.T) {
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "123", true)
	b := recycleTestAccount(t, accounts, "00123", false)
	calls := 0
	s := NewP115RecycleService(accounts, recycleFunc(func(_ context.Context, cookie, password string) error {
		calls++
		if cookie != a.Cookie || password != a.RecycleClean.Password {
			t.Error("调度切换了凭据")
		}
		return nil
	}), nil, nil)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	plans, at := s.schedule(ctx, nil, now)
	plans, next := s.schedule(ctx, plans, at)
	if calls != 1 || len(plans) != 2 || next.Sub(at) != 10*time.Minute {
		t.Fatal("同 UID 同分钟未合并或计划未推进")
	}
	other, _ := accounts.Get(b.ID)
	if other.RecycleClean.LastRunAt != "" {
		t.Error("未执行的账号不能写入其他配置的回执")
	}
	plans, _ = s.schedule(ctx, plans, at.Add(time.Second))
	s.schedule(ctx, plans, next)
	if calls != 2 {
		t.Fatal("下一分钟槽未独立调度")
	}
}

func TestRecyclePauseReasons(t *testing.T) {
	for _, reason := range []string{"password_required", "invalid_login"} {
		t.Run(reason, func(t *testing.T) {
			accounts, err := newP115Accounts(&failingAccountStore{}, "")
			if err != nil {
				t.Fatal(err)
			}
			a := recycleTestAccount(t, accounts, "123", true)
			runErr := p115.ErrRecyclePasswordRequired
			if reason == "invalid_login" {
				runErr = p115.ErrShareLoginRequired
			}
			s := NewP115RecycleService(accounts, recycleFunc(func(context.Context, string, string) error { return runErr }), nil, nil)
			run := func() {
				t.Helper()
				view, err := s.RunNow(context.Background(), a.ID, a.Revision)
				current, _ := accounts.Get(a.ID)
				if err == nil || !view.Paused || view.NextRunAt != "" || current.RecycleClean.PausedReason != reason {
					t.Fatal("未保留独立暂停原因")
				}
			}
			run()
			revision := a.RecycleClean.Revision
			for _, enabled := range []bool{false, true} {
				view, err := accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &revision, Enabled: enabled, Cron: "35 3 * * *", Password: a.RecycleClean.Password})
				if err != nil || !view.Paused || view.NextRunAt != "" {
					t.Fatal("修改计划或重复填写原安全码不应解除暂停")
				}
				revision = view.Revision
			}
			for _, runErr = range []error{&p115.HTTPError{Status: 429}, &p115.HTTPError{Status: 503}, context.DeadlineExceeded} {
				run()
			}
			in := RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &revision, Enabled: true, Cron: "35 3 * * *", Password: "changed"}
			view, err := accounts.UpdateRecycleClean(a.ID, in)
			if err != nil || view.Paused != (reason == "invalid_login") {
				t.Fatal("变更安全码应只解除密码暂停")
			}
			if reason == "invalid_login" {
				renewed := "UID=123_B"
				if err := accounts.Update(a.ID, a.Revision, a.Name, &renewed); err != nil {
					t.Fatal(err)
				}
				current, _ := accounts.Get(a.ID)
				if current.RecycleClean.Paused || current.RecycleClean.PausedReason != "" {
					t.Fatal("临时错误后同 UID 续登仍应解除登录暂停")
				}
			}
		})
	}
}

func TestRecycleOverlappingPauseReasons(t *testing.T) {
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "123", true)
	for _, failure := range []error{p115.ErrRecyclePasswordRequired, p115.ErrShareLoginRequired, p115.ErrShareThrottled} {
		if _, err := accounts.RecordRecycleCleanResult(a, failure); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Enabled: true, Cron: a.RecycleClean.Cron, ClearPassword: true}); err != nil || !v.Paused {
		t.Fatal("清除安全码不应同时解除登录暂停")
	}
	current, _ := accounts.Get(a.ID)
	if current.RecycleClean.PausedReason != "invalid_login" {
		t.Fatal("未保留登录暂停原因")
	}
	renewed := "UID=123_B"
	if err := accounts.Update(a.ID, a.Revision, a.Name, &renewed); err != nil {
		t.Fatal(err)
	}
	if accounts.ManagedList()[0].RecycleClean.NextRunAt == "" {
		t.Fatal("两项问题均已修正，应恢复自动调度")
	}
}

// 在预算放行与发送复核之间注入操作，稳定重现排队期间的账号变更。
type recycleBudgetChange struct {
	client *p115.AccountClient
	change func()
}

func (c recycleBudgetChange) CleanRecycleBinWithCheck(ctx context.Context, cookie, password string, beforeSend func() error) error {
	return c.client.CleanRecycleBinWithCheck(ctx, cookie, password, func() error {
		c.change()
		return beforeSend()
	})
}

func TestRecycleRecheckBeforeSend(t *testing.T) {
	for _, action := range []string{"禁用小号", "关闭定时", "修改安全码", "清凭据", "删除账号", "暂停定时"} {
		t.Run(action, func(t *testing.T) {
			accounts, err := newP115Accounts(&failingAccountStore{}, "")
			if err != nil {
				t.Fatal(err)
			}
			a := recycleTestAccount(t, accounts, "123", false)
			pool, _ := poolTest(t)
			members := &MemberPlaybackService{Pool: pool, accounts: accounts}
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("取消后仍然发出清空请求") }))
			defer srv.Close()
			client := p115.NewAccountClient()
			client.RecycleCleanURL = srv.URL
			ctx, trace := p115.WithBudgetTrace(context.Background())
			var expected P115RecycleClean
			change := func() {
				stages, _ := trace.Snapshot()
				if stages["recycle_clean"] != 1 {
					t.Fatal("尚未获得预算")
				}
				switch action {
				case "禁用小号":
					err = pool.SetMode(ctx, a.ID, "disabled")
				case "关闭定时":
					_, err = accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Enabled: false})
				case "修改安全码":
					_, err = accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Enabled: true, Cron: a.RecycleClean.Cron, Password: "new-code"})
				case "清凭据":
					err = accounts.Update(a.ID, a.Revision, a.Name, new(string))
				case "删除账号":
					err = accounts.Delete(a.ID, a.Revision)
				case "暂停定时":
					_, err = accounts.RecordRecycleCleanResult(a, p115.ErrShareLoginRequired)
				}
				if err != nil {
					t.Fatal(err)
				}
				current, _ := accounts.Get(a.ID)
				expected = current.RecycleClean
			}
			s := NewP115RecycleService(accounts, recycleBudgetChange{client, change}, members, nil)
			plan := recyclePlan{id: a.ID, uid: a.UID, revision: a.Revision, recycleRevision: a.RecycleClean.Revision}
			_, err = s.execute(ctx, plan, action != "修改安全码" && action != "删除账号")
			if !errors.Is(err, ErrRecycleCanceled) && !errors.Is(err, ErrAccountMissing) {
				t.Fatalf("未返回明确取消错误: %v", err)
			}
			current, _ := accounts.Get(a.ID)
			if current.RecycleClean != expected {
				t.Fatal("发送前取消不应写入结果")
			}
		})
	}
}

func TestRecyclePersistsGlobalCooling(t *testing.T) {
	for _, mode := range []string{"手动", "定时"} {
		t.Run(mode, func(t *testing.T) {
			accounts, err := newP115Accounts(&failingAccountStore{}, "")
			if err != nil {
				t.Fatal(err)
			}
			a := recycleTestAccount(t, accounts, "123", false)
			pool, store := poolTest(t)
			members := &MemberPlaybackService{Pool: pool, accounts: accounts}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(429)
			}))
			defer srv.Close()
			client := p115.NewAccountClient()
			client.RecycleCleanURL = srv.URL
			s := NewP115RecycleService(accounts, client, members, nil)
			ctx := context.Background()
			before := time.Now()
			if mode == "手动" {
				if _, err := s.RunNow(ctx, a.ID, a.Revision); !errors.Is(err, p115.ErrShareThrottled) {
					t.Fatal(err)
				}
			} else {
				plans, at := s.schedule(ctx, nil, before)
				s.schedule(ctx, plans, at)
			}
			until := members.PoolRequests.CoolingUntil()
			if until < before.Add(time.Minute).UnixMilli() || store.doc.GlobalUntil != until || pool.doc.GlobalUntil != until {
				t.Error("429 未同步至共享预算和持久化池状态")
			}
			current, _ := accounts.Get(a.ID)
			if current.RecycleClean.Paused || current.RecycleClean.LastStatus != "error" {
				t.Fatal("无预先暂停时，限流不应暂停后续周期")
			}
		})
	}
}
