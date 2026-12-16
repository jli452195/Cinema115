package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

type quotaProbe struct{ calls int }

func (q *quotaProbe) OfflineQuota(context.Context, string) (p115.CloudOfflineQuota, error) {
	q.calls++
	return p115.CloudOfflineQuota{Known: true, Surplus: 7, Total: 10}, nil
}

func TestMemberPlaybackED2KRelay(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	primary, err := accounts.AddPrimary("主")
	if err != nil {
		t.Fatal(err)
	}
	id, err := accounts.Add("共享")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{primary: "UID=11_A; SEID=hidden", id: "UID=22_A; SEID=hidden"} {
		if err := accounts.Update(k, 1, "网盘", &v); err != nil {
			t.Fatal(err)
		}
	}
	if err := accounts.UpdatePlaybackDirectory(id, 2, "55"); err != nil {
		t.Fatal(err)
	}
	drive := &poolProtocolDrive{}
	m, err := service.NewMemberPlayback(ctx, db, accounts, nil, drive, drive, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := &quotaProbe{}
	m.RelayQuotaClient = q
	summary := &summaryChecker{}
	m.PoolSummaryClient = summary
	r := gin.New()
	admin := r.Group("/api/admin", func(c *gin.Context) { c.Set("portal_role", "admin") }, PortalAdminOnly())
	RegisterMemberPlayback(r.Group("/api/me"), admin, m)
	call := func(path, body string, status int) string {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/admin/member-playback/pool"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		raw := w.Body.String()
		if status != w.Code || strings.Contains(raw, "hidden") || strings.Contains(raw, "SEID") || strings.Contains(raw, "ed2kRelayUid") {
			t.Fatal("请求状态或脱敏异常", path, w.Code, raw)
		}
		return raw
	}
	path := "/" + id + "/ed2k-relay"
	call("/"+primary+"/ed2k-relay", `{"enabled":true}`, 400)
	call(path, `{}`, 400)
	call(path, `{"enabled":true,"revision":1}`, 409)
	if !strings.Contains(call(path, `{"enabled":true,"revision":3}`, 200), `"ed2kRelayEnabled":true`) {
		t.Fatal("开启未生效")
	}
	for i := 0; i < 3; i++ {
		raw := call("", "", 200)
		if !strings.Contains(raw, `"ed2kRelayEligible":true`) || !strings.Contains(raw, `"known":false`) || q.calls != 0 || summary.calls != 0 {
			t.Fatal("被动轮询调用上游或缺少状态")
		}
	}
	cfg := m.Pool.Settings()
	old, _ := json.Marshal(cfg)
	cfg.ED2KRelayMode = "pool_only"
	v, _ := json.Marshal(cfg)
	call("", string(v), 200)
	call("", string(old), 200)
	call("", strings.Replace(string(v), "pool_only", "unknown", 1), 400)
	pool, err := service.NewDynamicPool(ctx, db)
	if err != nil || pool.Settings().ED2KRelayMode != "pool_only" {
		t.Fatal("旧前端覆盖中转策略", err)
	}
	m.Pool = pool
	if !strings.Contains(call("", "", 200), `"ed2kRelayEnabled":true`) {
		t.Fatal("未持久化授权")
	}
	check := "/" + id + "/check"
	for _, raw := range []string{call(check, `{}`, 200), call("", "", 200)} {
		var result struct {
			Accounts []service.PoolAccountView `json:"accounts"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil || len(result.Accounts) != 1 {
			t.Fatal("检测响应缺少小号", err)
		}
		v := result.Accounts[0]
		if v.ID != id || v.Revision != 3 || v.Pool.State != "ready" || !v.Summary.SpaceKnown || v.Summary.VIP != "normal" ||
			!v.ED2KRelayQuota.Known || v.ED2KRelayQuota.Surplus != 7 || v.ED2KRelayQuota.Total != 10 {
			t.Fatal("健康检查未返回原版本、资料和配额")
		}
	}
	if got := call(check, `{}`, 429); got != `{"error":"检测过于频繁或正在检测中，请 15 秒后重试"}` {
		t.Fatal("重复检测提示不符")
	}
	if q.calls != 1 || summary.calls != 1 {
		t.Fatal("列表或重复检测再次访问了上游")
	}
	m.PoolRequests.CoolUntil(time.Now().Add(time.Minute))
	if err := m.PersistPoolCooling(); err != nil {
		t.Fatal(err)
	}
	if got := call(check, `{}`, 429); got != `{"error":"账号或共享池正在限流冷却，请稍后再检"}` {
		t.Fatal("冷却提示不符")
	}
	for _, cookie := range []string{"", "UID=22_B; SEID=hidden"} {
		a, err := accounts.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := accounts.Update(id, a.Revision, "网盘", &cookie); err != nil {
			t.Fatal(err)
		}
	}
	accounts, err = service.OpenP115AccountsSQLite(ctx, db, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := service.NewMemberPlayback(ctx, db, accounts, nil, drive, drive, nil)
	if err != nil || reloaded.AccountOptions()[0].ED2KRelayEnabled {
		t.Fatal("重新登录同一 UID 后恢复了旧授权", err)
	}
	if !strings.Contains(call(path, `{"enabled":true}`, 200), `"ed2kRelayEnabled":true`) {
		t.Fatal("重新授权失败")
	}
	if !strings.Contains(call(path, `{"enabled":false}`, 200), `"ed2kRelayEnabled":false`) {
		t.Fatal("停用未生效")
	}
}

func TestMemberPlaybackPoolCheckErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	drive := &poolProtocolDrive{}
	m, err := service.NewMemberPlayback(ctx, db, accounts, nil, drive, drive, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	RegisterMemberPlayback(r.Group("/me"), r.Group("/admin"), m)
	for _, tc := range []struct {
		uid  string
		err  error
		code int
		want string
	}{
		{"21", p115.ErrRateQueueFull, 429, "115 请求队列繁忙，请稍后重试"},
		{"22", errors.New("上游内部错误"), 500, "共享池操作失败，请稍后重试"},
	} {
		id, err := accounts.Add("共享" + tc.uid)
		if err != nil {
			t.Fatal(err)
		}
		credential := "UID=" + tc.uid + "_A"
		if err := accounts.Update(id, 1, "共享"+tc.uid, &credential); err != nil {
			t.Fatal(err)
		}
		if err := accounts.UpdatePlaybackDirectory(id, 2, "55"); err != nil {
			t.Fatal(err)
		}
		drive.checkErr = tc.err
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/admin/member-playback/pool/"+id+"/check", nil))
		if w.Code != tc.code || w.Body.String() != `{"error":"`+tc.want+`"}` {
			t.Fatalf("共享池错误映射或脱敏异常，期望 %d，实际 %d", tc.code, w.Code)
		}
	}
}

func TestMemberPlaybackPoolRetryCleanup(t *testing.T) {
	ctx := context.Background()
	r, accounts, main := setupAccountsAPI(t, nil, nil)
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := &poolProtocolDrive{}
	m, err := service.NewMemberPlayback(ctx, db, accounts, nil, fake, fake, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.NewED2KRelayService(ctx, db, m, &service.PlaybackCache{}, p115.NewShareClient(), p115.NewCloudClient(), &service.CloudDownloadCoordinator{})
	if err != nil {
		t.Fatal(err)
	}
	role := "admin"
	admin := r.Group("/api/admin", func(c *gin.Context) { c.Set("portal_role", role) }, PortalAdminOnly())
	RegisterMemberPlayback(r.Group("/api/me"), admin, m)
	a, _ := accounts.Get("default")
	j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: "job", RequestKey: "job", ResourceKey: "r", PrimaryUID: "222", PrimaryAccountID: main, PrimaryTargetCID: "55", PrimaryCredentialScope: "scope", Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	j.Stage, j.Status, j.CleanupState = "relay_wait", "attention", "attention"
	j.Cleanup = []model.ED2KRelayAttempt{{ExecutorKind: "pool", ExecutorAccountID: a.ID, ExecutorUID: a.UID, ExecutorRevision: a.Revision, ExecutorCredentialScope: service.DirectLinkKey("ed2k-strm", a.ID, a.UID, "2", a.Cookie), AttemptSeq: 1, TempDirName: "Cinema115-ed2k-relay-job-1", TempDirCID: "12", FreshDirectory: true}}
	if _, err = db.SaveED2KRelayJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	const pool = "/api/admin/member-playback/pool"
	call := func(id, body string, code int) string {
		path, method := pool, "GET"
		if id != "" {
			path += "/" + id + "/ed2k-relay/retry-cleanup"
			method = "POST"
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		raw := w.Body.String()
		if w.Code != code || strings.Contains(raw, "private") || strings.Contains(raw, "executorCredential") || strings.Contains(raw, "UID=") {
			t.Fatalf("清理权限或脱敏异常 %d/%d", w.Code, code)
		}
		return raw
	}
	role = "user"
	call(a.ID, "{}", 403)
	role = "admin"
	call(main, "{}", 400)
	call(a.ID, `{"revision":"invalid"}`, 400)
	call(a.ID, `{"revision":1}`, 409)
	if !strings.Contains(call("", "", 200), `"ed2kRelayCleanupAttention":1`) {
		t.Fatal("未返回清理异常")
	}
	raw := call(a.ID, `{"revision":2}`, 200)
	if !strings.Contains(raw, `"retried":1`) || !strings.Contains(raw, `"skipped":0`) || strings.Contains(raw, "ed2kRelayCleanupAttention") {
		t.Fatal("未刷新清理状态")
	}
	if !strings.Contains(call(a.ID, "", 200), `"retried":0`) {
		t.Fatal("重复调度")
	}
	got, err := db.GetED2KRelayJob(ctx, j.ID)
	if err != nil || got.Status != j.Status || got.Stage != j.Stage || got.CleanupState != "pending" {
		t.Fatal("清理重试误触业务", err)
	}
}
