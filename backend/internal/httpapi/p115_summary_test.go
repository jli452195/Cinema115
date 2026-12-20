package httpapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type statusQuotaReader func(context.Context, string) (p115.CloudOfflineQuota, error)

func (read statusQuotaReader) OfflineQuota(ctx context.Context, cookie string) (p115.CloudOfflineQuota, error) {
	return read(ctx, cookie)
}

func TestP115PrimaryStatusCalibratesOfflineQuota(t *testing.T) {
	_, accounts, id := setupAccountsAPI(t, nil, nil)
	a, _ := accounts.Get(id)
	r := gin.New()
	calls := 0
	reader := statusQuotaReader(func(ctx context.Context, cookie string) (p115.CloudOfflineQuota, error) {
		calls++
		if end, ok := ctx.Deadline(); !ok || time.Until(end) > 4*time.Second || cookie != a.Cookie {
			t.Fatal("手动校准未固定凭据或未独立限时")
		}
		if calls == 2 {
			if err := accounts.ConsumeOfflineQuota(a, 2); err != nil {
				t.Fatal(err)
			}
			return p115.CloudOfflineQuota{}, context.DeadlineExceeded
		}
		return p115.CloudOfflineQuota{Known: true, Surplus: 7, Total: 10}, nil
	})
	RegisterP115Accounts(r.Group("/api/admin"), accounts, &summaryChecker{}, nil, nil, reader)
	accountRequest(t, r, "GET", "/accounts/default/status", "", 200)
	accountRequest(t, r, "GET", "/accounts", "", 200)
	if calls != 0 {
		t.Fatal("列表或小号登录检测触发主账号配额查询")
	}
	var checked int64
	for i, want := range []int64{7, 5} {
		out := accountRequest(t, r, "GET", "/accounts/"+id+"/status", "", 200)
		var result struct {
			Connected bool
			Summary   model.P115Summary
		}
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		got, _ := accounts.Get(id)
		q := got.Summary
		if calls != i+1 || !result.Connected || result.Summary != q || q.LoginState != "ready" || !q.OfflineQuotaKnown || q.OfflineQuotaSurplus != want || q.OfflineQuotaTotal != 10 || q.OfflineQuotaCheckedAt <= 0 || i == 1 && q.OfflineQuotaCheckedAt != checked || got.Revision != a.Revision {
			t.Fatal("主账号校准或失败后的余额保留异常", calls, q)
		}
		checked = q.OfflineQuotaCheckedAt
	}
}

type summaryChecker struct {
	calls, checks int
	before        func()
}

func (s *summaryChecker) CheckCookie(context.Context, string) (bool, error) {
	s.checks++
	return true, nil
}
func (s *summaryChecker) QuerySummary(context.Context, string, string) (model.P115Summary, bool, error) {
	s.calls++
	if s.before != nil {
		s.before()
	}
	return model.P115Summary{VIP: "normal", SpaceKnown: true, RemainingBytes: 0, CheckedAt: "2026-10-01T00:00:00Z"}, true, nil
}

func TestAccountSummaryStatusAndLoginReuseVerification(t *testing.T) {
	_, accounts, _ := setupAccountsAPI(t, nil, nil)
	checker := &summaryChecker{}
	r := gin.New()
	RegisterP115Accounts(r.Group("/api/admin"), accounts, checker, nil, nil)
	accountRequest(t, r, "GET", "/accounts/default/status", "", 200)
	a, _ := accounts.Get("default")
	if checker.checks != 0 || checker.calls != 1 || a.Summary.VIP != "normal" || !a.Summary.SpaceKnown || a.Revision != 2 {
		t.Fatal("status duplicated verification or lost metadata")
	}
	accountRequest(t, r, "GET", "/accounts", "", 200)
	if checker.calls != 1 {
		t.Fatal("list caused upstream request")
	}
	accountRequest(t, r, "PUT", "/accounts/default", `{"revision":2,"cookie":"UID=111_B; SEID=new"}`, 200)
	a, _ = accounts.Get("default")
	if checker.checks != 0 || checker.calls != 2 || a.Summary.VIP != "normal" || a.Revision != 3 {
		t.Fatal("login failed to atomically save queried summary")
	}
	checker.before = func() {
		cookie := "UID=111_C; SEID=next"
		if err := accounts.Update(a.ID, a.Revision, a.Name, &cookie); err != nil {
			t.Fatal(err)
		}
	}
	accountRequest(t, r, "GET", "/accounts/default/status", "", 409)
	a, _ = accounts.Get("default")
	if a.Summary.CheckedAt != "" {
		t.Fatal("stale summary saved across credential change")
	}
}

func TestPrimaryStatusSeparatesSavedProfileAndHealth(t *testing.T) {
	valid := true
	var failure error
	r, accounts, id := setupAccountsAPI(t, cookieCheckFunc(func(context.Context, string) (bool, error) { return valid, failure }), nil)
	a, _ := accounts.Get(id)
	profile := model.P115Summary{VIP: "vip", CheckedAt: "2026-10-01T00:00:00Z", SpaceKnown: true, TotalBytes: 200, RemainingBytes: 120}
	if err := accounts.SaveSummary(a, profile); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state string
		code  int
	}{{"ready", 200}, {"invalid", 200}, {"unavailable", 502}} {
		valid = tc.state == "ready"
		if tc.state == "unavailable" {
			failure = context.DeadlineExceeded
		}
		accountRequest(t, r, "GET", "/accounts/"+id+"/status", "", tc.code)
		got, _ := accounts.Get(id)
		if got.Summary.LoginState != tc.state || got.Summary.LoginCheckedAt == "" || got.Revision != a.Revision {
			t.Fatalf("unexpected status: %+v", got.Summary)
		}
		got.Summary.LoginState, got.Summary.LoginCheckedAt = "", ""
		if got.Summary != profile {
			t.Fatal("check overwrote saved profile")
		}
	}
}
