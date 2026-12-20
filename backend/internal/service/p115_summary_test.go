package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func TestP115OfflineQuotaPersistenceAndIsolation(t *testing.T) {
	accounts, cfg := cloudWorkflowAccounts(t)
	a, _ := accounts.Primary(cfg.AccountID)
	quota := p115.CloudOfflineQuota{Known: true, Surplus: 15, Total: 20}
	if err := accounts.SaveOfflineQuota(a, quota, 123); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := accounts.ConsumeOfflineQuota(a, 2); err != nil {
				t.Error(err)
			}
		}()
	}
	if err := accounts.SaveSummary(a, model.P115Summary{VIP: "vip", SpaceKnown: true}); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	got, _ := accounts.Get(a.ID)
	want := model.P115Summary{VIP: "vip", SpaceKnown: true, OfflineQuotaKnown: true, OfflineQuotaSurplus: 5, OfflineQuotaTotal: 20, OfflineQuotaCheckedAt: 123}
	if got.Revision != a.Revision || got.Summary != want {
		t.Fatal("资料刷新覆盖并发扣减或推进版本", got.Summary)
	}
	if err := accounts.MarkOfflineQuotaExhausted(a, 321); err != nil {
		t.Fatal(err)
	}
	got, _ = accounts.Get(a.ID)
	want.OfflineQuotaSurplus, want.OfflineQuotaCheckedAt = 0, 321
	if got.Summary != want {
		t.Fatal("耗尽时未保留总量与账号资料", got.Summary)
	}
	empty := ""
	if err := accounts.Update(a.ID, a.Revision, a.Name, &empty); err != nil {
		t.Fatal(err)
	}
	got, _ = accounts.Get(a.ID)
	if got.Summary != (model.P115Summary{}) || accounts.SaveOfflineQuota(got, quota, 322) == nil {
		t.Fatal("清空凭据后仍可使用旧额度")
	}
	if err := accounts.Update(a.ID, got.Revision, a.Name, &a.Cookie); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(accounts.MarkOfflineQuotaExhausted(a, 323), ErrAccountChanged) {
		t.Fatal("重新登录后接受了清空前的回执")
	}
	got, _ = accounts.Get(a.ID)
	if err := accounts.SaveOfflineQuota(got, quota, 324); err != nil {
		t.Fatal(err)
	}
	replacement := "UID=456_A"
	if err := accounts.Update(got.ID, got.Revision, got.Name, &replacement); err != nil {
		t.Fatal(err)
	}
	next, _ := accounts.Primary("")
	if next.Summary.OfflineQuotaKnown || accounts.ConsumeOfflineQuota(got, 1) == nil {
		t.Fatal("更换主账号后沿用了旧余额或接受了旧回执")
	}
}

func TestP115OfflineQuotaSharedUID(t *testing.T) {
	a := P115Account{ID: "a", Name: "小号甲", UID: "42", Cookie: "UID=42_A", Ownership: "admin", Revision: 2, RelayEpoch: 1}
	b := P115Account{ID: "b", Name: "小号乙", UID: "42", Cookie: "UID=42_B", Ownership: "admin", Revision: 3, Summary: model.P115Summary{VIP: "vip"}}
	member := P115Account{ID: "member_user", Name: "个人", UID: "42", Cookie: "UID=42_C", Ownership: "member", OwnerUserID: strings.Repeat("a", 64), Revision: 4}
	loggedOut := P115Account{ID: "c", Name: "已退出", UID: "42", Ownership: "admin", Revision: 5}
	disk := &failingAccountStore{}
	s := &P115Accounts{store: disk, value: accountDocument{Version: 1, Accounts: []P115Account{a, b, member, loggedOut}}}
	if err := s.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 5, Total: 10}, 123); err != nil {
		t.Fatal(err)
	}
	if err := s.ConsumeOfflineQuota(b, 1); err != nil {
		t.Fatal(err)
	}
	check := func(s *P115Accounts, surplus, checked int64) {
		t.Helper()
		for _, want := range []P115Account{a, b, member, loggedOut} {
			if want.ID == a.ID || want.ID == b.ID {
				want.Summary.OfflineQuotaKnown = true
				want.Summary.OfflineQuotaTotal = 10
				want.Summary.OfflineQuotaSurplus = surplus
				want.Summary.OfflineQuotaCheckedAt = checked
			}
			if got, err := s.Get(want.ID); err != nil || got != want {
				t.Fatal("同 UID 记账未同步或改动了无关字段", want.ID, got.Summary, err)
			}
		}
	}
	reopened, err := newP115Accounts(disk, "")
	if err != nil {
		t.Fatal(err)
	}
	check(reopened, 4, 123)
	stale := a
	stale.RelayEpoch++
	if !errors.Is(reopened.MarkOfflineQuotaExhausted(stale, 200), ErrAccountChanged) {
		t.Fatal("旧身份回执影响了同 UID 其他配置")
	}
	check(reopened, 4, 123)
	if err := reopened.MarkOfflineQuotaExhausted(a, 321); err != nil {
		t.Fatal(err)
	}
	check(reopened, 0, 321)
}

func TestP115OfflineQuotaLateLogin(t *testing.T) {
	a := P115Account{ID: "a", Name: "甲", UID: "42", Cookie: "UID=42_A", Revision: 1}
	b := P115Account{ID: "b", Name: "乙", Revision: 1}
	disk := &failingAccountStore{}
	s := &P115Accounts{store: disk, value: accountDocument{Version: 1, Accounts: []P115Account{a, b}}}
	if err := s.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 5, Total: 10}, 123); err != nil {
		t.Fatal(err)
	}
	cookie := "UID=42_B"
	if err := s.Update(b.ID, b.Revision, b.Name, &cookie); err != nil {
		t.Fatal(err)
	}
	b, err := s.Get(b.ID)
	if err != nil || b.Summary.OfflineQuotaKnown {
		t.Fatal("后登录配置应尚未取得额度", err)
	}
	// 模拟旧数据中同时存在较早的管理员余额和较新的个人余额。
	old := P115Account{ID: "old", Name: "旧配置", UID: "42", Cookie: "UID=42_C", Revision: 1, Summary: model.P115Summary{OfflineQuotaKnown: true, OfflineQuotaSurplus: 8, OfflineQuotaCheckedAt: 100}}
	member := P115Account{ID: "member_user", Name: "个人", UID: "42", Cookie: "UID=42_D", Revision: 1, Ownership: "member", OwnerUserID: strings.Repeat("a", 64), Summary: model.P115Summary{OfflineQuotaKnown: true, OfflineQuotaSurplus: 9, OfflineQuotaCheckedAt: 200}}
	s.value.Accounts = append(s.value.Accounts, old, member)
	if err := s.ConsumeOfflineQuota(b, 1); err != nil {
		t.Fatal(err)
	}
	reopened, err := newP115Accounts(disk, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []P115Account{a, b, old, member} {
		if want.ID != member.ID {
			want.Summary = model.P115Summary{OfflineQuotaKnown: true, OfflineQuotaSurplus: 4, OfflineQuotaTotal: 10, OfflineQuotaCheckedAt: 123}
		}
		if got, err := reopened.Get(want.ID); err != nil || got != want {
			t.Fatal("后登录扣减未采用同 UID 管理员最新余额或改动了无关字段", want.ID, got.Summary, err)
		}
	}
}

func TestP115OfflineQuotaRejectsMember(t *testing.T) {
	for _, a := range []P115Account{
		{ID: "one", UID: "1", Cookie: "UID=1_A", Ownership: "member"},
		{ID: "two", UID: "2", Cookie: "UID=2_A", OwnerUserID: "owner"},
	} {
		s := &P115Accounts{value: accountDocument{Accounts: []P115Account{a}}}
		if !errors.Is(s.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true}, 1), ErrAccountInput) ||
			!errors.Is(s.ConsumeOfflineQuota(a, 1), ErrAccountInput) ||
			!errors.Is(s.MarkOfflineQuotaExhausted(a, 2), ErrAccountInput) {
			t.Fatal("允许操作个人网盘的离线额度")
		}
	}
}

func TestAccountSummaryPersistenceAndCredentialIsolation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "account.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := OpenP115AccountsSQLite(ctx, db, dir, "secret")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.AddPrimary("main")
	if err != nil {
		t.Fatal(err)
	}
	cookie := "UID=123_A; SEID=test"
	if err = s.Update(id, 1, "main", &cookie); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Get(id)
	summary := model.P115Summary{VIP: "vip", SpaceKnown: true, RemainingBytes: 12345, CheckedAt: "2026-10-01T00:00:00Z"}
	if err = s.SaveSummary(a, summary); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenP115AccountsSQLite(ctx, db, dir, "secret")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := reopened.Get(id)
	if got.Summary != summary || got.Revision != a.Revision || reopened.ManagedList()[0].Summary != summary {
		t.Fatal("metadata persistence changed revision or lost values")
	}
	cookie = "UID=123_B; SEID=changed"
	if err = s.Update(id, a.Revision, "main", &cookie); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(id)
	if got.Summary != (model.P115Summary{}) {
		t.Fatal("new credential retained stale metadata")
	}
	if err = s.SaveSummary(a, summary); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("stale metadata accepted")
	}
	if err = s.SaveSummary(got, summary); err != nil {
		t.Fatal(err)
	}
	cookie = ""
	if err = s.Update(id, got.Revision, "main", &cookie); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(id)
	if got.Summary != (model.P115Summary{}) {
		t.Fatal("clear retained metadata")
	}
}
