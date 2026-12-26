package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/tguser"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/service"
)

type userTestStore struct{ value string }

func (s *userTestStore) Value() string           { return s.value }
func (s *userTestStore) Save(value string) error { s.value = value; return nil }

type telegramSearchReader struct{ tmdbReaderFake }

func (f *telegramSearchReader) Details(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	detail, err := f.tmdbReaderFake.Details(ctx, kind, id)
	if err == nil {
		detail.Title = "测试影片"
	}
	return detail, err
}
func TestTelegramUserAdminAndConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	account, err := tguser.New(&userTestStore{}, &userTestStore{})
	if err != nil {
		t.Fatal(err)
	}
	admin := r.Group("/api/admin", func(c *gin.Context) {
		if c.GetHeader("Authorization") != "test-admin" {
			c.AbortWithStatus(401)
		}
	})
	RegisterTelegramUser(admin, account, &telegramSearchReader{})
	hash := strings.Repeat("a", 32)
	for _, tc := range []struct {
		method, path, body, auth string
		status                   int
	}{
		{"GET", "config", "", "", 401}, {"POST", "search", `{"kind":"movie","tmdbId":"42"}`, "", 401},
		{"GET", "channels", "", "", 401},
		{"POST", "channels/list", `{}`, "", 401},
		{"POST", "channels/search", `{"kind":"movie","tmdbId":"42"}`, "", 401},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"saved","kind":"tv","tmdbId":"206715"}`, "", 401},
		{"POST", "channels", `{"selectionToken":"old","channelIds":["123"]}`, "", 401},
		{"POST", "config", `{"apiId":0,"apiHash":"bad"}`, "test-admin", 400},
		{"POST", "config", `{"apiId":123,"apiHash":"` + hash + `"}`, "test-admin", 200},
		{"POST", "config", `{"apiId":123,"apiHash":"` + hash + `","bot":"example_bot"}`, "test-admin", 200},
		{"GET", "config", "", "test-admin", 200},
		{"GET", "channels", "", "test-admin", 200},
		{"POST", "channels/list", `bad`, "test-admin", 400},
		{"POST", "channels/resolve", `{"url":"http://127.0.0.1/private"}`, "test-admin", 400},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"forged"}`, "test-admin", 400},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"forged","kind":"person","tmdbId":"206715"}`, "test-admin", 400},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"forged","kind":"tv","tmdbId":"bad"}`, "test-admin", 400},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"forged","kind":"tv","tmdbId":"0"}`, "test-admin", 400},
		{"POST", "channels/resolve", `{"resourceId":"1:8","sourceId":"forged","kind":"tv","tmdbId":"206715"}`, "test-admin", 409},
		{"POST", "channels/list", `{}`, "test-admin", 409},
		{"POST", "channels/search", `{"kind":"person","tmdbId":"42"}`, "test-admin", 400},
		{"POST", "channels/search", `{"kind":"movie","tmdbId":"bad"}`, "test-admin", 400},
		{"POST", "channels/search", `{"kind":"movie","tmdbId":"42","cursor":"old","refresh":true}`, "test-admin", 400},
		{"POST", "channels/search", `{"kind":"movie","tmdbId":"42"}`, "test-admin", 409},
		{"POST", "channels", `{"selectionToken":"old","channelIds":["123"]}`, "test-admin", 409},
		{"POST", "send-code", `{"phone":"bad"}`, "test-admin", 400},
		{"POST", "select", `{"id":"x"}`, "test-admin", 400},
		{"POST", "search", `{"kind":"person","tmdbId":"1"}`, "test-admin", 400},
	} {
		req := httptest.NewRequest(tc.method, "/api/admin/telegram-user/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", tc.auth)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d", tc.method, tc.path, w.Code)
		}
		if strings.Contains(w.Body.String(), hash) {
			t.Fatal("配置响应泄漏 API Hash")
		}
		if tc.auth != "" && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("用户配置可被缓存")
		}
	}
}

func TestTelegramUserQRAndResendRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	account, err := tguser.New(&userTestStore{}, &userTestStore{})
	if err != nil {
		t.Fatal(err)
	}
	RegisterTelegramUser(r.Group("/api/admin"), account, &telegramSearchReader{})
	cases := []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"POST", "/api/admin/telegram-user/resend-code", `{}`, 409, "登录流程已过期"},
		{"POST", "/api/admin/telegram-user/qr-start", `{}`, 409, "API ID"},
		{"GET", "/api/admin/telegram-user/qr-status?qrId=missing", "", 200, `"status":"cancelled"`},
		{"POST", "/api/admin/telegram-user/qr-cancel", `{"qrId":"missing"}`, 200, `"ok":true`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestTelegramUserSearchStreamReturnsEventErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	account, err := tguser.New(&userTestStore{}, &userTestStore{})
	if err != nil {
		t.Fatal(err)
	}
	RegisterTelegramUser(r.Group("/api/admin"), account, &tmdbReaderFake{})
	req := httptest.NewRequest("POST", "/api/admin/telegram-user/search-stream", strings.NewReader(`{"kind":"movie","tmdbId":"42"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("流式响应状态错误：%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if body := w.Body.String(); !strings.Contains(body, "event:error") || !strings.Contains(body, `"error"`) {
		t.Fatalf("流式错误事件缺失：%q", body)
	}
}

type channelVersionReader struct {
	tmdbReaderFake
	items []tmdb.Item
}

func (f *channelVersionReader) Browse(_ context.Context, options tmdb.Options) (*tmdb.Page, error) {
	if options.Kind != "tv" || options.Query != "哆啦A梦" || options.Page != 1 || options.Year != "" {
		return nil, tmdb.ErrInput
	}
	return &tmdb.Page{Items: f.items}, nil
}
func TestChannelTitleAmbiguous(t *testing.T) {
	target := tguser.ChannelSearchTarget{Title: "哆啦A梦", Kind: "tv", TMDBID: "65733", Year: 2005}
	reader := &channelVersionReader{items: []tmdb.Item{{ID: 65733, Title: "哆啦A梦", Kind: "tv"}, {ID: 1, Title: "哆啦A梦", Kind: "movie"}, {ID: 2, Title: "哆啦A梦外传", Kind: "tv"}}}
	if ok, err := channelTitleAmbiguous(context.Background(), reader, target); err != nil || ok {
		t.Fatalf("本作、电影、外传不是同名版本：%v %v", ok, err)
	}
	reader.items = append(reader.items, tmdb.Item{ID: 57911, Title: "哆啦A梦", Kind: "tv"})
	if ok, err := channelTitleAmbiguous(context.Background(), reader, target); err != nil || !ok {
		t.Fatalf("未检出同名剧集：%v %v", ok, err)
	}
}

func TestChannelSearchIncrementalResponse(t *testing.T) {
	r := tguser.ChannelSearchResult{Items: []tguser.ChannelResource{{ID: "1:10"}, {ID: "1:9"}}, PreviousItems: 1, Cursor: "next"}
	for _, cached := range []bool{false, true} {
		r.Cached = cached
		page := channelSearchPage(r, true)
		if page.BaseCount != 1 || len(page.Items) != 1 || page.Items[0].ID != "1:9" || page.Cursor != "next" || page.Cached != cached {
			t.Fatalf("增量响应不正确：%+v", page)
		}
		all := channelSearchPage(r, false)
		if all.BaseCount != 0 || len(all.Items) != 2 || all.Items[0].ID != "1:10" {
			t.Fatal("不应裁剪完整缓存")
		}
	}
	r.PreviousItems = 2
	if page := channelSearchPage(r, true); page.Items == nil || len(page.Items) != 0 || page.BaseCount != 2 {
		t.Fatal("空增量应保留前页")
	}
}

func TestTelegramBotActionValidationAndLogs(t *testing.T) {
	r := gin.New()
	logs := &service.GenerationLogs{}
	account, err := tguser.New(&userTestStore{value: `{"bot":"example_bot"}`}, &userTestStore{})
	if err != nil {
		t.Fatal(err)
	}
	defer account.Close()
	RegisterTelegramUser(r.Group("/api/admin"), account, &telegramSearchReader{}, logs)
	id := strings.Repeat("c", 32)
	invalid := strings.Repeat("x", 32)
	for _, tc := range []struct {
		path, id, kind string
		status         int
	}{
		{"resolve", "123", "ed2k_export", 400},
		{"resolve", invalid, "ed2k_item", 400},
		{"resolve", id, "resource", 400},
		{"resolve", id, "page", 400},
		{"resolve", id, "ed2k_export", 409},
		{"resolve", id, "ed2k_item", 409},
		{"select", invalid, "", 400},
		{"select", id, "ed2k_item", 400},
		{"select", id, "ed2k_export", 400},
		{"select", id, "", 409},
	} {
		body := `{"id":"` + tc.id + `","kind":"` + tc.kind + `","cookie":"private-cookie","token":"private-token","session":"private-session"}`
		req := httptest.NewRequest("POST", "/api/admin/telegram-user/"+tc.path, strings.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), id) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body)
		}
		if tc.status == 409 && !strings.Contains(w.Body.String(), "过期") {
			t.Fatalf("失效错误不明确: %s", w.Body)
		}
	}
	seen := false
	for _, log := range logs.Snapshot("ALL", "搜索") {
		if strings.Contains(log.Message, "private-") || strings.Contains(log.Message, id) || strings.Contains(log.Message, invalid) {
			t.Fatal("日志泄露参数")
		}
		seen = seen || strings.Contains(log.Message, "获取 Bot ED2K 资源")
	}
	if !seen {
		t.Fatal("缺少获取 ED2K 操作日志")
	}
}
