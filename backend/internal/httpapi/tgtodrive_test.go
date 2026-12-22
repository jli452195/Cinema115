package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestTgtoDriveAdminAPI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := portalTestAuth(t, db, "admin", "admin-password", "test-secret")
	adminToken, _, err := auth.LoginAdmin(ctx, "admin", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	portalTestUser(t, auth, "reader", "reader-password")
	userToken, _, err := auth.Login(ctx, "reader", "reader-password")
	if err != nil {
		t.Fatal(err)
	}
	store, err := service.NewSessionStore(filepath.Join(dir, "config.enc"), "secret")
	if err != nil {
		t.Fatal(err)
	}
	s, err := service.NewTgtoDriveService(store)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret-token" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":"test-secret-token"}`)
			return
		}
		switch r.URL.Path {
		case "/api/re0/status":
			fmt.Fprint(w, `{"success":true,"authorized":true,"status_available":true,"user":{"id":123}}`)
		case "/api/media/resources/search":
			fmt.Fprint(w, `{"success":true,"data":{"items":[{"provider":"115","slug":"a","points_known":true,"unlock_points":4},{"provider":"115","slug":"b"}]}}`)
		case "/api/media/resources/copy-link":
			fmt.Fprint(w, `{"success":true,"data":{"share_url":"https://115cdn.com/s/abc?password=private-code"}}`)
		default:
			t.Error("意外请求")
		}
	}))
	defer upstream.Close()
	logs := &service.GenerationLogs{}
	router := gin.New()
	RegisterTgtoDrive(router.Group("/api/admin", PortalAuthenticated(auth), PortalAdminOnly()), s, logs)
	call := func(token, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/admin/tgtodrive/"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		text := resp.Body.String()
		if resp.Code != want || resp.Header().Get("Cache-Control") != "no-store" || strings.Contains(text, "test-secret-token") {
			t.Fatalf("接口 %s 返回状态、缓存策略或脱敏错误，收到 %d，预期 %d", path, resp.Code, want)
		}
		return text
	}
	call("", "GET", "config", "", 401)
	call(userToken, "POST", "unlock", "{}", 403)
	call(adminToken, "POST", "config", "{", 400)
	call(adminToken, "POST", "config", `{"token":"`+strings.Repeat("x", 33<<10)+`"}`, 400)
	call(adminToken, "POST", "verify", "", 400)
	config := fmt.Sprintf(`{"baseUrl":%q,"authMode":"token","token":"test-secret-token"}`, upstream.URL)
	call(adminToken, "POST", "config", strings.ReplaceAll(config, "test-secret-token", "invalid"), 409)
	call(adminToken, "POST", "config", config, 200)
	for _, body := range []string{call(adminToken, "GET", "config", "", 200), call(adminToken, "POST", "verify", "", 200)} {
		if !strings.Contains(body, `"hasToken":true`) || strings.Contains(body, `"points":0`) || strings.Contains(body, `"token":`) {
			t.Fatal("配置视图错误")
		}
	}
	const query = `{"kind":"movie","tmdbId":157336}`
	call(adminToken, "POST", "search", `{"kind":"book","tmdbId":1}`, 400)
	if !strings.Contains(call(adminToken, "POST", "search-test", query, 200), `"count":2`) {
		t.Fatal("搜索测试缺少条数")
	}
	var view service.TgtoDriveSearchView
	if err := json.Unmarshal([]byte(call(adminToken, "POST", "search", query, 200)), &view); err != nil || view.ID == "" || len(view.Items) != 2 || view.Links == nil {
		t.Fatal("搜索返回格式错误", err)
	}
	in := fmt.Sprintf(`{"searchId":%q,"slug":"a","requestId":"req","expectedPoints":4,"confirmPaid":true}`, view.ID)
	call(adminToken, "POST", "unlock", strings.Replace(in, ":4", ":-1", 1), 400)
	if !strings.Contains(call(adminToken, "POST", "unlock", strings.Replace(in, ":true", ":false", 1), 409), "解锁所需积分未确认或已变化，请确认后再试") {
		t.Fatal("未拦截未确认扣分")
	}
	if !strings.Contains(call(adminToken, "POST", "unlock", strings.Replace(in, `"a"`, `"b"`, 1), 409), "解锁所需积分未知，请确认后再试") {
		t.Fatal("未拦截报价不匹配的未知积分请求")
	}
	unknownIn := fmt.Sprintf(`{"searchId":%q,"slug":"b","requestId":"req-b","confirmPaid":true}`, view.ID)
	if !strings.Contains(call(adminToken, "POST", "unlock", unknownIn, 200), "private-code") {
		t.Fatal("确认后应允许解锁积分未知资源")
	}
	if !strings.Contains(call(adminToken, "POST", "unlock", in, 200), "private-code") || !strings.Contains(call(adminToken, "POST", "unlock", in, 200), `"cached":true`) {
		t.Fatal("未返回可复用的分享链接")
	}
	if !strings.Contains(call(adminToken, "DELETE", "config", "", 200), `"configured":false`) {
		t.Fatal("删除配置失败")
	}
	entries := logs.Snapshot("ALL", "搜索")
	if len(entries) == 0 {
		t.Fatal("缺少操作日志")
	}
	for _, entry := range entries {
		if entry.Source != "TgtoDrive" || strings.Contains(entry.Message, "private-code") || strings.Contains(entry.Message, "test-secret-token") || strings.Contains(entry.Message, adminToken) {
			t.Fatal("操作日志来源或脱敏错误")
		}
	}
}
