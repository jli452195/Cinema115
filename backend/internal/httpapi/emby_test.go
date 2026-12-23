package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestEmbyHTTPWebhookCharsetAndAdminBoundary(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "private-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/emby/System/Info":
			w.Write([]byte(`{"Id":"server","ServerName":"测试 Emby"}`))
		case "/emby/Library/VirtualFolders":
			w.Write([]byte(`[{"ItemId":"lib","Name":"电影"}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "secret")
	if err != nil {
		t.Fatal(err)
	}
	s, err := service.NewEmbyService(secrets, db)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	admin := r.Group("/api/admin")
	admin.Use(func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer test-admin" {
			c.AbortWithStatus(401)
			return
		}
		c.Next()
	})
	RegisterEmby(r, admin, s)
	call := func(method, path, body string, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		if authorized {
			req.Header.Set("Authorization", "Bearer test-admin")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := call("GET", "/api/admin/emby/config", "", false); w.Code != 401 {
		t.Fatal("管理员接口未鉴权", w.Code)
	}
	connection := "/api/admin/emby/connection"
	body := `{"url":"` + upstream.URL + `","apiKey":"private-key","libraryIds":["lib"]}`
	if w := call("POST", connection, body, false); w.Code != 401 {
		t.Fatal("连接保存接口未鉴权", w.Code)
	}
	for _, invalid := range []string{`{invalid`, `{"url":"` + upstream.URL + `"}`, `{"url":"` + upstream.URL + `","apiKey":"bad-key"}`} {
		if w := call("POST", connection, invalid, true); w.Code != 400 || !strings.Contains(w.Body.String(), `"error"`) || strings.Contains(w.Body.String(), "bad-key") {
			t.Fatal("连接参数或密钥错误未安全拒绝", w.Code)
		}
	}
	if w := call("POST", connection, body, true); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-key") ||
		!strings.Contains(w.Body.String(), `"configured":true`) || !strings.Contains(w.Body.String(), `"libraryIds":[]`) || !strings.Contains(w.Body.String(), `"serverId":"server"`) {
		t.Fatal("仅保存连接时配置响应错误", w.Code)
	}
	if w := call("POST", "/api/admin/emby/config", `{"url":"`+upstream.URL+`","apiKey":"","libraryIds":["lib"]}`, true); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"libraryIds":["lib"]`) || strings.Contains(w.Body.String(), "private-key") {
		t.Fatal("未能复用连接密钥保存同步范围", w.Code)
	}
	if w := call("GET", "/api/admin/emby/missing", "", false); w.Code != 401 {
		t.Fatal("缺集接口未鉴权", w.Code)
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/api/admin/emby/missing/preview?key=tmdb:285479", "", 409},
		{"GET", "/api/admin/emby/missing/preview", "", 400},
		{"GET", "/api/admin/emby/missing/exclusions", "", 200},
		{"GET", "/api/admin/emby/missing/exclusions?offset=invalid", "", 400},
		{"GET", "/api/admin/emby/missing/exclusions?offset=-1", "", 400},
		{"POST", "/api/admin/emby/missing/exclusions", `{}`, 400},
		{"POST", "/api/admin/emby/missing/exclusions", `{invalid`, 400},
		{"POST", "/api/admin/emby/missing/restore", `{}`, 400},
		{"POST", "/api/admin/emby/refresh-config", `{"refreshAfterOrganize":true,"refreshPathMappings":"/source => /media"}`, 200},
		{"POST", "/api/admin/emby/refresh-config", `{"refreshAfterOrganize":true,"refreshPathMappings":"/source => relative"}`, 400},
		{"POST", "/api/admin/emby/refresh-config", `{invalid`, 400},
		{"POST", "/api/admin/emby/deep-delete-config", `{"enabled":true}`, 200},
		{"POST", "/api/admin/emby/deep-delete-config", `{}`, 400},
		{"POST", "/api/admin/emby/deep-delete-config", `{"enabled":"true"}`, 400},
		{"POST", "/api/admin/emby/deep-delete-config", `{invalid`, 400},
		{"POST", "/api/admin/emby/sync-settings", `{"enabled":true,"intervalDays":7,"time":"03:00"}`, 200},
		{"POST", "/api/admin/emby/sync-settings", `{"enabled":false,"intervalDays":14,"time":"04:00"}`, 200},
		{"POST", "/api/admin/emby/sync-settings", `{"enabled":true,"intervalDays":0,"time":"03:00"}`, 400},
		{"POST", "/api/admin/emby/sync-settings", `{"enabled":true,"intervalDays":31,"time":"03:00"}`, 400},
		{"POST", "/api/admin/emby/sync-settings", `{"enabled":true,"intervalDays":7,"time":"25:00"}`, 400},
		{"POST", "/api/admin/emby/sync-settings", `{"intervalDays":7,"time":"03:00"}`, 400},
		{"POST", "/api/admin/emby/sync-settings", `{invalid`, 400},
	} {
		if w := call(tc.method, tc.path, tc.body, false); w.Code != 401 {
			t.Fatal("Emby 接口未鉴权", tc.path, w.Code)
		}
		if w := call(tc.method, tc.path, tc.body, true); w.Code != tc.code || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-key") {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	if w := call("GET", "/api/admin/emby/missing", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":false`) || strings.Contains(w.Body.String(), "private-key") {
		t.Fatal("缺集接口状态或凭据边界错误", w.Code, w.Body.String())
	}
	for _, query := range []string{"offset=-1", "offset=abc", "offset=1000001", "q=" + url.QueryEscape(strings.Repeat("剧", 101))} {
		if w := call("GET", "/api/admin/emby/missing?"+query, "", true); w.Code != 400 {
			t.Fatal("缺集接口查询参数未校验", query, w.Code)
		}
	}
	w := call("GET", "/api/admin/emby/config", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-key") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("配置泄露或允许缓存")
	}
	var config service.EmbyConfigView
	if err := json.Unmarshal(w.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/admin/emby/webhook-config", `{"baseUrl":"http://192.168.0.24:3002"}`, false); w.Code != 401 {
		t.Fatal("地址保存接口未鉴权")
	}
	if w := call("POST", "/api/admin/emby/webhook-config", `{"baseUrl":"http://192.168.0.24:3002"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"webhookBaseUrl":"http://192.168.0.24:3002"`) || strings.Contains(w.Body.String(), "private-key") {
		t.Fatal("地址未保存或泄露 API Key")
	}
	if w := call("POST", config.WebhookPath, `{"Event":"system.webhooktest","Server":{"Id":"server"}}`, false); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	parsed, _ := url.Parse(config.WebhookPath)
	if w := call("POST", parsed.Path, `{}`, false); w.Code != 401 {
		t.Fatal("外部接口未检查专用密钥")
	}
	if w := call("POST", config.WebhookPath, `{"Event":"library.new","Server":{"Id":"server"},"Item":{"Id":9007199254740993}}`, false); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", config.WebhookPath, strings.Repeat("x", 256*1024+1), false); w.Code != 413 {
		t.Fatal("请求体大小限制无效", w.Code)
	}
	if w := call("POST", "/api/admin/emby/library-check", `{"items":[{"kind":"tv","tmdbId":"1e3"}]}`, true); w.Code != 400 {
		t.Fatal("TMDB ID 校验无效")
	}
	for _, path := range []string{"/api/admin/emby/versions/tv/100", "/api/admin/emby/versions/tv/100?season=-1&episode=2", "/api/admin/emby/versions/tv/100?season=1&episode=x", "/api/admin/emby/versions/movie/100?offset=-1"} {
		if w := call("GET", path, "", true); w.Code != 400 {
			t.Fatal("媒体版本参数校验无效", path, w.Code)
		}
	}
}

func TestEmbyConnectionSavedAfterMemberAddressSyncFailure(t *testing.T) {
	makeServer := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != "private-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Path != "/emby/System/Info" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "same-server", "ServerName": name})
		}))
	}
	oldServer, nextServer := makeServer("旧地址"), makeServer("新地址")
	defer oldServer.Close()
	defer nextServer.Close()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "secret")
	if err != nil {
		t.Fatal(err)
	}
	s, err := service.NewEmbyService(secrets, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConnection(context.Background(), service.EmbyConfig{URL: oldServer.URL, APIKey: "private-key"}); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	s.SetMemberAddressSync(func(_ context.Context, serverID, address string) error {
		attempts++
		if serverID != "same-server" || address != nextServer.URL {
			t.Fatalf("迁址目标不符 %q %q", serverID, address)
		}
		if attempts == 1 {
			return errors.New("模拟成员迁址失败")
		}
		return nil
	})
	r := gin.New()
	admin := r.Group("/api/admin")
	admin.Use(func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer test-admin" {
			c.AbortWithStatus(401)
			return
		}
		c.Next()
	})
	RegisterEmby(r, admin, s)
	call := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/emby/connection", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-admin")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	first := call(`{"url":"` + nextServer.URL + `","apiKey":"private-key"}`)
	if first.Code != http.StatusBadRequest {
		t.Fatalf("首次迁址失败应返回 400，得到 %d %s", first.Code, first.Body.String())
	}
	var failure struct {
		Error           string                 `json:"error"`
		ConnectionSaved bool                   `json:"connectionSaved"`
		Config          map[string]interface{} `json:"config"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if !failure.ConnectionSaved || failure.Config["url"] != nextServer.URL ||
		strings.Contains(first.Body.String(), "private-key") || strings.Contains(first.Body.String(), `"apiKey"`) ||
		!strings.Contains(failure.Error, "Emby 配置已保存，但成员地址未同步") {
		t.Fatal("首次失败响应未标注已保存配置或泄露凭据", first.Body.String())
	}
	second := call(`{"url":"` + nextServer.URL + `","apiKey":""}`)
	if second.Code != http.StatusOK || attempts != 2 || strings.Contains(second.Body.String(), "private-key") ||
		!strings.Contains(second.Body.String(), `"url":"`+nextServer.URL+`"`) {
		t.Fatal("空密钥重试未复用已保存凭据并完成迁址", second.Code, second.Body.String(), attempts)
	}
}
