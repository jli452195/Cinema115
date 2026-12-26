package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/storage"
)

type recycleFunc func(context.Context, string, string) error

func (f recycleFunc) CleanRecycleBinWithCheck(ctx context.Context, cookie, password string, beforeSend func() error) error {
	if err := beforeSend(); err != nil {
		return err
	}
	return f(ctx, cookie, password)
}

func recycleTestAccount(t *testing.T, s *P115Accounts, uid string, primary bool) P115Account {
	t.Helper()
	id, err := s.add("管理员", primary)
	if err != nil {
		t.Fatal(err)
	}
	cookie := "UID=" + uid + "_A; SEID=private-cookie"
	if err = s.Update(id, 1, "管理员", &cookie); err != nil {
		t.Fatal(err)
	}
	view, err := s.UpdateRecycleClean(id, RecycleCleanSettings{Revision: 2, RecycleRevision: new(uint64), Enabled: true, Cron: "*/10 * * * *", Password: "private-code"})
	if err != nil || !view.PasswordSet || view.NextRunAt == "" {
		t.Fatalf("保存失败: %v", err)
	}
	a, err := s.Get(id)
	if err != nil || a.Revision != 2 || a.RecycleClean.Revision != 1 || view.Revision != 1 || view.Timezone == "" {
		t.Fatal("回收站版本未独立更新或未显示服务器时区")
	}
	return a
}

func TestRecycleRequiresCurrentRevision(t *testing.T) {
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "123", true)
	in := RecycleCleanSettings{Revision: a.Revision, ClearPassword: true}
	if _, err := accounts.UpdateRecycleClean(a.ID, in); !errors.Is(err, ErrAccountInput) {
		t.Fatal("缺少回收站版本必须拒绝")
	}
	in.RecycleRevision = new(uint64)
	if _, err := accounts.UpdateRecycleClean(a.ID, in); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("过期的回收站版本必须拒绝")
	}
	current, err := accounts.Get(a.ID)
	if err != nil || current.RecycleClean != a.RecycleClean || current.Revision != a.Revision {
		t.Fatal("版本校验失败后账号和回收站配置必须保持原样")
	}
}

func TestRecycleSQLiteAndCredentialChanges(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	load := func() *P115Accounts {
		s, err := OpenP115AccountsSQLite(ctx, db, dir, "sqlite-secret")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := load()
	primary := recycleTestAccount(t, s, "123", true)
	extra := recycleTestAccount(t, s, "456", false)
	if _, err = s.RecordRecycleCleanResult(primary, p115.ErrShareLoginRequired); err != nil {
		t.Fatal(err)
	}
	state, err := db.LoadP115Accounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range state.Accounts {
		if strings.Contains(row.Summary, "private-") || strings.Contains(string(row.Cookie), "private-") || strings.Contains(row.Summary, "*/10") {
			t.Fatal("账号配置明文落库")
		}
	}
	s = load()
	a, err := s.Get(primary.ID)
	if err != nil || !a.RecycleClean.Paused || a.RecycleClean.LastStatus != "invalid_login" || a.RecycleClean.PausedReason != "invalid_login" || a.RecycleClean.Password != "private-code" || a.Revision != primary.Revision || a.RecycleClean.Revision != 1 {
		t.Fatal("重启后状态或版本错误")
	}
	renewed := "UID=123_B; SEID=renewed"
	if err = s.Update(a.ID, a.Revision, a.Name, &renewed); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordRecycleCleanResult(a, p115.ErrShareLoginRequired); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("旧凭据结果不应覆盖重新登录")
	}
	a, _ = s.Get(a.ID)
	r := a.RecycleClean
	if r.Paused || r.LastStatus != "" || r.LastMessage != "" || !r.Enabled || r.Password != "private-code" || r.Cron != primary.RecycleClean.Cron {
		t.Fatal("同 UID 续期后应自动恢复")
	}
	replacement := "UID=999_A"
	if err = s.Update(a.ID, a.Revision, a.Name, &replacement); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(a.ID); !errors.Is(err, ErrAccountMissing) {
		t.Fatal("主账号换号应轮换编号")
	}
	if err = s.update(extra.ID, extra.Revision, extra.Name, &replacement, "0"); err != nil {
		t.Fatal(err)
	}
	for _, v := range load().ManagedList() {
		if v.RecycleClean == nil || *v.RecycleClean != (P115RecycleClean{}).view() {
			t.Error("换号时未重置回收站")
		}
	}
	clear := recycleTestAccount(t, s, "789", false)
	empty := ""
	if err = s.Update(clear.ID, clear.Revision, clear.Name, &empty); err != nil {
		t.Fatal(err)
	}
	if a, err := load().Get(clear.ID); err != nil || a.RecycleClean != (P115RecycleClean{}) {
		t.Error("清凭据未重置回收站")
	}
}

func TestRecycleSchedule(t *testing.T) {
	ctx := context.Background()
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "1", true)
	b := recycleTestAccount(t, accounts, "2", false)
	disabled := recycleTestAccount(t, accounts, "3", false)
	member := recycleTestAccount(t, accounts, "4", false)
	accounts.value.Accounts[3].Ownership = "member"
	if _, err := accounts.UpdateRecycleClean(member.ID, RecycleCleanSettings{Revision: member.Revision, RecycleRevision: &member.RecycleClean.Revision}); !errors.Is(err, ErrRecyclePersonal) || accounts.List()[3].RecycleClean != nil {
		t.Fatal("未隔离个人配置")
	}
	pool, _ := poolTest(t)
	members := &MemberPlaybackService{Pool: pool, accounts: accounts}
	calls := []string{}
	var first time.Time
	cleaner := recycleFunc(func(_ context.Context, cookie, password string) error {
		if password != "private-code" {
			t.Error("未使用已保存的安全码")
		}
		calls = append(calls, p115.CookieUserID(cookie))
		if cookie == a.Cookie {
			first = time.Now()
			return p115.ErrRecyclePasswordRequired
		}
		if cookie != b.Cookie || time.Since(first) < 200*time.Millisecond {
			t.Error("错峰或隔离失败")
		}
		return nil
	})
	s := NewP115RecycleService(accounts, cleaner, members, nil)
	if _, err = s.RunNow(ctx, member.ID, member.Revision); !errors.Is(err, ErrRecyclePersonal) {
		t.Fatal("个人网盘不允许手动执行")
	}
	if err = pool.SetMode(ctx, disabled.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("池模式变化没有唤醒调度")
	}
	opts, err := members.PoolAccountOptions(ctx)
	if err != nil || len(opts) != 2 || opts[0].RecycleClean.NextRunAt == "" || opts[1].RecycleClean.NextRunAt != "" || accounts.ManagedList()[2].RecycleClean.NextRunAt != "" {
		t.Fatal("小号池视图未反映调度状态")
	}
	raw, _ := json.Marshal(opts)
	if strings.Contains(string(raw), "private-") || strings.Count(string(raw), `"recycleClean"`) != 2 {
		t.Error("小号池字段错误")
	}
	now := time.Date(2026, 1, 1, 0, 0, 10, 0, time.Local)
	plans, next := s.schedule(ctx, nil, now)
	if len(calls) != 0 || len(plans) != 2 || !next.Equal(now.Add(590*time.Second)) {
		t.Fatal("启动时不应补跑")
	}
	plans, _ = s.schedule(ctx, plans, next)
	plans, _ = s.schedule(ctx, plans, next.Add(time.Second))
	if strings.Join(calls, ",") != "1,2" {
		t.Fatal("未按分钟去重")
	}
	a, _ = accounts.Get(a.ID)
	if !a.RecycleClean.Paused || a.RecycleClean.LastStatus != "password_required" || a.Revision != 2 || a.RecycleClean.Revision != 1 {
		t.Fatal("安全码错误应暂停，且不推进版本")
	}
	s.schedule(ctx, plans, next.Add(10*time.Minute))
	if strings.Join(calls, ",") != "1,2,2" {
		t.Fatal("暂停后不应重复尝试")
	}
	renewed := "UID=1_B"
	if err = accounts.Update(a.ID, a.Revision, a.Name, &renewed); err != nil {
		t.Fatal(err)
	}
	a, _ = accounts.Get(a.ID)
	if !a.RecycleClean.Paused {
		t.Fatal("续登不得恢复安全码错误")
	}
	view, err := accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Enabled: true, Cron: a.RecycleClean.Cron, ClearPassword: true})
	if err != nil || view.Paused || view.PasswordSet || view.NextRunAt == "" {
		t.Fatal("更正后应恢复")
	}
}

func TestRecyclePersistFailureStopsPasswordRetries(t *testing.T) {
	disk := &failingAccountStore{}
	accounts, err := newP115Accounts(disk, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "123", true)
	calls := 0
	s := NewP115RecycleService(accounts, recycleFunc(func(context.Context, string, string) error {
		calls++
		return p115.ErrRecyclePasswordRequired
	}), &MemberPlaybackService{}, nil)
	disk.err = errors.New("存储不可写")
	ctx := context.Background()
	if _, err = s.RunNow(ctx, a.ID, a.Revision); !errors.Is(err, disk.err) {
		t.Fatal("应报告写入失败")
	}
	if _, err = accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Enabled: true, Cron: "45 4 * * *"}); !errors.Is(err, disk.err) {
		t.Fatal("已暂停时修改配置也必须报告写入失败")
	}
	if _, err = accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, ClearPassword: true}); !errors.Is(err, disk.err) {
		t.Fatal("配置写入不应成功")
	}
	v := accounts.ManagedList()[0]
	if !v.RecycleClean.Paused || !v.RecycleClean.PasswordSet || v.Revision != a.Revision || v.RecycleClean.NextRunAt != "" || v.RecycleClean.Revision != a.RecycleClean.Revision || v.RecycleClean.Cron != a.RecycleClean.Cron {
		t.Fatal("应在内存暂停并保留旧配置")
	}
	if plans, _ := s.schedule(ctx, nil, time.Now()); len(plans) != 0 || calls != 1 {
		t.Fatal("写入失败后仍继续调度")
	}
}

func TestRecycleManualUIDExclusionAndStaleResult(t *testing.T) {
	accounts, err := newP115Accounts(&failingAccountStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := recycleTestAccount(t, accounts, "123", true)
	b := recycleTestAccount(t, accounts, "123", false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	cleaner := recycleFunc(func(ctx context.Context, cookie, password string) error {
		if cookie != a.Cookie || password != a.RecycleClean.Password {
			t.Error("凭据快照错误")
		}
		close(entered)
		select {
		case <-release:
			return p115.ErrRecyclePasswordRequired
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	s := NewP115RecycleService(accounts, cleaner, &MemberPlaybackService{}, nil)
	done := make(chan error, 1)
	go func() { _, err := s.RunNow(ctx, a.ID, a.Revision); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := s.RunNow(ctx, b.ID, b.Revision); !errors.Is(err, ErrRecycleBusy) {
		t.Fatal("未拦截同 UID 重入")
	}
	if _, err := accounts.UpdateRecycleClean(a.ID, RecycleCleanSettings{Revision: a.Revision, RecycleRevision: &a.RecycleClean.Revision, Password: "changed", Enabled: true, Cron: a.RecycleClean.Cron}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; !errors.Is(err, ErrAccountChanged) {
		t.Fatal("未拦截迟到回执")
	}
	current, _ := accounts.Get(a.ID)
	if current.RecycleClean.Paused || current.RecycleClean.Password != "changed" {
		t.Fatal("旧安全码错误污染新配置")
	}
}
