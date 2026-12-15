package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/bot"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestTelegramHubBotAvatarAPI(t *testing.T) {
	const token = "123:private-avatar"
	const png = "\x89PNG\r\n\x1a\ncontent"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/bot" + token + "/getUserProfilePhotos":
			fmt.Fprint(w, `{"ok":true,"result":{"total_count":1,"photos":[[{"file_id":"small","width":160}]]}}`)
		case "/bot" + token + "/getFile":
			fmt.Fprint(w, `{"ok":true,"result":{"file_path":"photos/a.png"}}`)
		case "/file/bot" + token + "/photos/a.png":
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, png)
		case "/bot123:empty/getUserProfilePhotos":
			fmt.Fprint(w, `{"ok":true,"result":{"total_count":0,"photos":[]}}`)
		default:
			http.Error(w, r.URL.Path, http.StatusBadGateway)
		}
	}))
	defer upstream.Close()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "avatar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := portalTestAuth(t, db, "admin", "admin-password", "test-secret")
	admin, _, err := auth.LoginAdmin(ctx, "admin", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := auth.Login(ctx, "reader", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := bot.NewHub(dir, "test-secret", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hub.AvatarClient = func() (string, *http.Client) { return upstream.URL, upstream.Client() }
	id, err := hub.Add("测试头像")
	if err != nil {
		t.Fatal(err)
	}
	configure := func(value string) {
		t.Helper()
		p, err := hub.Profiles().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		p.Token, p.Identity.ID = value, "123"
		if err := hub.Profiles().Update(p, p.Revision); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	RegisterTelegramHub(router.Group("/api/admin", PortalAuthenticated(auth), PortalAdminOnly()), hub)
	get := func(ctx context.Context, botID, bearer string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/admin/telegram/bots/"+botID+"/avatar", nil).WithContext(ctx)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("头像响应异常，期望 %d，实际 %d", status, out.Code)
		}
		if strings.Contains(out.Body.String(), "123:") || strings.Contains(out.Body.String(), upstream.URL) {
			t.Fatal("头像响应泄露上游地址或凭据")
		}
		return out
	}
	get(ctx, id, admin, 404)
	get(ctx, "missing", admin, 404)
	get(ctx, "%20", admin, 400)
	get(ctx, strings.Repeat("x", 81), admin, 400)
	configure(token)
	get(ctx, id, "", 401)
	get(ctx, id, reader, 403)
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	get(expired, id, admin, 504)
	if calls.Load() != 0 {
		t.Fatal("未通过鉴权、缺少配置或请求已超时时不应触达上游")
	}
	for i := 0; i < 2; i++ {
		out := get(ctx, id, admin, 200)
		if out.Header().Get("X-Content-Type-Options") != "nosniff" || out.Header().Get("Content-Type") != "image/png" || out.Body.String() != png {
			t.Fatal("头像字节或响应头不正确")
		}
	}
	configure("123:empty")
	get(ctx, id, admin, 404)
	get(ctx, id, admin, 404)
	if calls.Load() != 4 {
		t.Fatal("头像或无头像结果未缓存", calls.Load())
	}
	configure("123:unavailable")
	get(ctx, id, admin, 502)
	configure("invalid")
	get(ctx, id, admin, 400)
}

func telegramHubRequest(t *testing.T, router http.Handler, method, path, body string, want int) []byte {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s 返回 %d，期望 %d：%s", method, path, response.Code, want, response.Body.String())
	}
	return response.Body.Bytes()
}

func TestTelegramHubProfileAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hub, err := bot.NewHub(t.TempDir(), "test-secret", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterTelegramHub(router.Group("/api/admin"), hub)

	raw := telegramHubRequest(t, router, http.MethodPost, "/api/admin/telegram/bots", `{"name":"通知 Bot"}`, http.StatusOK)
	var created struct {
		ID   string               `json:"id"`
		Bots []bot.BotProfileView `json:"bots"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || len(created.Bots) != 1 || created.Bots[0].Name != "通知 Bot" || strings.Contains(string(raw), `"token"`) {
		t.Fatalf("新增响应错误或泄露 Token：%s", raw)
	}

	profile, err := hub.Profiles().Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Token = "123:private-token"
	if err := hub.Profiles().Update(profile, profile.Revision); err != nil {
		t.Fatal(err)
	}
	profile, _ = hub.Profiles().Get(created.ID)
	path := "/api/admin/telegram/bots/" + created.ID + "/token"
	telegramHubRequest(t, router, http.MethodDelete, path, `{"revision":1}`, http.StatusConflict)
	telegramHubRequest(t, router, http.MethodDelete, path, `{"revision":2}`, http.StatusNoContent)
	cleared, _ := hub.Profiles().Get(created.ID)
	if cleared.Token != "" || cleared.Enabled {
		t.Fatal("清空 Token 后配置仍可运行")
	}

	path = "/api/admin/telegram/bots/" + created.ID
	telegramHubRequest(t, router, http.MethodDelete, path, `{"revision":3}`, http.StatusOK)
	raw = telegramHubRequest(t, router, http.MethodGet, "/api/admin/telegram/bots", "", http.StatusOK)
	if strings.Contains(string(raw), created.ID) {
		t.Fatal("删除后列表仍返回原配置")
	}
}

func TestTelegramModuleOwnershipAndSharedBotDeleteReleases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	settings, err := service.NewAutomationStore(filepath.Join(dir, "automation.json"), dir, "http://nas:8115")
	if err != nil {
		t.Fatal(err)
	}
	value := settings.Value()
	value.Generation.OutputDir = "strm"
	if err := settings.Save(value); err != nil {
		t.Fatal(err)
	}
	settings.ValidateBot = func(string, bool) error { return nil }
	hub, err := bot.NewHub(dir, "test-secret", nil, settings)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterTelegramHub(router.Group("/api/admin"), hub)

	firstRaw := telegramHubRequest(t, router, http.MethodPost, "/api/admin/telegram/bots", `{"name":"第一 Bot"}`, http.StatusOK)
	secondRaw := telegramHubRequest(t, router, http.MethodPost, "/api/admin/telegram/bots", `{"name":"第二 Bot"}`, http.StatusOK)
	var first, second struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(firstRaw, &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(secondRaw, &second); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		profile, err := hub.Profiles().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		profile.Token, profile.NotificationChatID, profile.Enabled = "123456:token", "42", true
		if err := hub.Profiles().Update(profile, profile.Revision); err != nil {
			t.Fatal(err)
		}
	}
	modulePath := "/api/admin/telegram/modules/share_notifications"
	telegramHubRequest(t, router, http.MethodPut, modulePath, `{"botId":"`+first.ID+`","expectedBotId":""}`, http.StatusOK)
	telegramHubRequest(t, router, http.MethodPut, modulePath, `{"botId":"`+second.ID+`","expectedBotId":""}`, http.StatusConflict)
	telegramHubRequest(t, router, http.MethodPut, modulePath, `{"botId":"`+second.ID+`","expectedBotId":"`+first.ID+`"}`, http.StatusOK)

	modulesRaw := telegramHubRequest(t, router, http.MethodGet, "/api/admin/telegram/modules", "", http.StatusOK)
	var modules struct {
		Modules []bot.TelegramModuleView `json:"modules"`
	}
	if err := json.Unmarshal(modulesRaw, &modules); err != nil {
		t.Fatal(err)
	}
	var share bot.TelegramModuleView
	for _, module := range modules.Modules {
		if module.ID == "share_notifications" {
			share = module
		}
	}
	if share.AssignedBotID != second.ID || settings.Value().BotID != second.ID || !settings.Value().TelegramEnabled {
		t.Fatalf("module assignment should bind and activate the feature: %+v", share)
	}

	transferStore, err := service.NewSessionStore(filepath.Join(dir, "share-transfer.enc"), "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	transfers, err := service.NewShareTransferSettings(transferStore)
	if err != nil {
		t.Fatal(err)
	}
	transfers.PrimaryID = func() string { return "primary" }
	transfers.ValidateAccount = func(string) error { return nil }
	target, err := transfers.SaveTarget(service.ShareTransferTarget{Name: "接收目录", TargetCID: "88", TargetPath: "/接收"})
	if err != nil {
		t.Fatal(err)
	}
	hub.ShareTransferSettings = transfers
	transferPath := "/api/admin/telegram/modules/share_transfer:" + target.ID
	telegramHubRequest(t, router, http.MethodPut, transferPath, `{"botId":"`+first.ID+`","expectedBotId":""}`, http.StatusOK)
	for _, assignment := range []struct{ path, body string }{
		{modulePath, `{"botId":"` + first.ID + `","expectedBotId":"` + second.ID + `"}`},
		{modulePath, `{"botId":"` + second.ID + `","expectedBotId":"` + first.ID + `"}`},
		{transferPath, `{"botId":"` + second.ID + `","expectedBotId":"` + first.ID + `"}`},
	} {
		telegramHubRequest(t, router, http.MethodPut, assignment.path, assignment.body, http.StatusOK)
	}
	if current, _ := transfers.Target(target.ID); current.AssignedBotID != second.ID || settings.Value().BotID != second.ID {
		t.Fatal("share STRM and share transfer should both be assigned to the same Bot")
	}

	profile, err := hub.Profiles().Get(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	deletePath := "/api/admin/telegram/bots/" + second.ID
	telegramHubRequest(t, router, http.MethodDelete, deletePath, `{"revision":`+fmt.Sprint(profile.Revision)+`}`, http.StatusConflict)
	telegramHubRequest(t, router, http.MethodDelete, deletePath, `{"revision":`+fmt.Sprint(profile.Revision)+`,"releaseModules":true}`, http.StatusOK)

	modulesRaw = telegramHubRequest(t, router, http.MethodGet, "/api/admin/telegram/modules", "", http.StatusOK)
	if err := json.Unmarshal(modulesRaw, &modules); err != nil {
		t.Fatal(err)
	}
	for _, module := range modules.Modules {
		if module.ID == "share_notifications" && module.AssignedBotID != "" {
			t.Fatalf("deleting Bot left dangling module assignment: %+v", module)
		}
	}
	if settings.Value().TelegramEnabled {
		t.Fatal("deleting the assigned Bot did not disable share handling")
	}
	if current, _ := transfers.Target(target.ID); current.AssignedBotID != "" {
		t.Fatal("deleting the assigned Bot left a transfer target binding")
	}
}
