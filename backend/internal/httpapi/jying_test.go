package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/jying"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/service"
)

type jyingMetadata struct {
	TMDBReader
	kind string
	id   int
}

func (m *jyingMetadata) Details(_ context.Context, kind string, id int) (*tmdb.Detail, error) {
	m.kind, m.id = kind, id
	return &tmdb.Detail{Item: tmdb.Item{Title: "电影", OriginalTitle: "Movie"}, IMDBID: "tt123"}, nil
}

type jyingHTTPStub struct {
	JyingSearcher
	err error
}

func (s *jyingHTTPStub) Configure(_ context.Context, cfg service.JyingConfigInput) (service.JyingConfigView, error) {
	return service.JyingConfigView{Route: cfg.Route, BaseURL: cfg.BaseURL(), Configured: cfg.Valid(), APIKeyMasked: "********XgT8"}, s.err
}

func (s *jyingHTTPStub) Stats(context.Context) (service.JyingCheckinStats, error) {
	return service.JyingCheckinStats{JyingCheckinStatus: service.JyingCheckinStatus{MyTotalDays: 24, Today: "2026-12-31", NextResetAt: "2027-01-01T00:00:00+08:00", TodayCheckinCount: 56, TotalCheckinUsers: 128}, RewardPoints: 5}, s.err
}

func (s *jyingHTTPStub) Checkin(context.Context) (service.JyingCheckinResult, error) {
	return service.JyingCheckinResult{JyingCheckinStatus: service.JyingCheckinStatus{CheckedToday: true}, AlreadyChecked: true, Message: "今日已签到"}, s.err
}

func (s *jyingHTTPStub) Search(ctx context.Context, input service.JyingSearchInput) (service.JyingSearchResult, error) {
	if input.TMDBID != "123" || input.MovieID != 42 || !input.Refresh {
		return service.JyingSearchResult{}, jying.ErrInput
	}
	detail, err := input.Details(ctx, input.Kind, 123)
	if err != nil {
		return service.JyingSearchResult{}, err
	}
	return service.JyingSearchResult{MatchedBy: "title", Query: detail.Title, Movie: &service.JyingMovie{JyingCandidate: service.JyingCandidate{ID: input.MovieID, OriginalTitle: detail.OriginalTitle}, IMDBID: detail.IMDBID}}, s.err
}

func jyingRequest(t *testing.T, r http.Handler, method, path, body string, status int, fields ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/admin/jying/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	if res.Code != status || res.Header().Get("Cache-Control") != "no-store" || !json.Valid(res.Body.Bytes()) || strings.Contains(res.Body.String(), "test-key-XgT8") {
		t.Fatalf("状态码、缓存头、JSON 或密钥隔离异常 %s %s %d", method, path, res.Code)
	}
	for _, field := range fields {
		if !strings.Contains(res.Body.String(), field) {
			t.Fatalf("%s %s 缺少 %s", method, path, field)
		}
	}
	return res
}

func TestJyingHTTPRoutes(t *testing.T) {
	router := gin.New()
	reader := &jyingMetadata{}
	RegisterJying(router.Group("/api/admin"), &jyingHTTPStub{}, reader)
	jyingRequest(t, router, "POST", "config", `{"route":"global","apiKey":"test-key-XgT8"}`, 200, `"configured":true`, `"apiKeyMasked":"********XgT8"`, `"baseUrl":"https://www.jying.top"`)
	jyingRequest(t, router, "GET", "checkin", "", 200, `"checkedToday":false`, `"myTotalDays":24`, `"rewardPoints":5`, `"todayCheckinCount":56`, `"totalCheckinUsers":128`, `"nextResetAt":"2027-01-01T00:00:00+08:00"`)
	jyingRequest(t, router, "POST", "checkin", "", 200, `"checkedToday":true`, `"alreadyChecked":true`, `"pointsAwarded":0`, `"message":"今日已签到"`)
	jyingRequest(t, router, "POST", "search", `{"kind":"movie","tmdbId":"123","movieId":42,"refresh":true}`, 200, `"id":42`, `"query":"电影"`, `"originalTitle":"Movie"`, `"imdbId":"tt123"`, `"episodeCount":null`, `"seasonCount":null`)
	if reader.kind != "movie" || reader.id != 123 {
		t.Fatal("未读取指定 TMDB 详情")
	}
}

func TestJyingHTTPInputAndUnconfigured(t *testing.T) {
	store, err := service.NewSessionStore(filepath.Join(t.TempDir(), "jying-config.enc"), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	s, err := service.NewJyingService(store)
	if err != nil {
		t.Fatal(err)
	}
	reader := &jyingMetadata{}
	router := gin.New()
	RegisterJying(router.Group("/api/admin"), s, reader)
	for _, method := range []string{"GET", "DELETE"} {
		jyingRequest(t, router, method, "config", "", 200, `"route":"cn"`, `"configured":false`, `"baseUrl":"https://jying.top"`, `"apiKeyMasked":""`, `"cooldownUntil":""`)
	}
	for _, body := range []string{`{"route":"cn"}`, `{"route":"global","apiKey":"key\n"}`, `{"route":"https://evil.test","apiKey":"test-key-XgT8"}`, `{"baseUrl":"http://localhost","route":"cn","apiKey":"abc"}`, `{} {}`} {
		jyingRequest(t, router, "POST", "config", body, 400, `"code":"INVALID_INPUT"`)
	}
	for _, body := range []string{`{"kind":"movie","tmdbId":"123","q":"keyword"}`, `{"kind":"tv","tmdbId":"12","title":"keyword"}`, `{"kind":"movie","tmdbId":"0"}`, `{"kind":"series","tmdbId":"1"}`, `{"kind":"movie","tmdbId":"123","movieId":-1}`, `{} {}`} {
		jyingRequest(t, router, "POST", "search", body, 400, `"code":"INVALID_INPUT"`)
	}
	jyingRequest(t, router, "POST", "search", `{"kind":"tv","tmdbId":"123"}`, 409, `"code":"NOT_CONFIGURED"`)
	if reader.id != 0 {
		t.Fatal("无效请求访问 TMDB")
	}
	for _, method := range []string{"GET", "POST"} {
		jyingRequest(t, router, method, "checkin", "", 409, `"code":"NOT_CONFIGURED"`)
	}
}

func TestJyingHTTPErrorContract(t *testing.T) {
	router := gin.New()
	stub := &jyingHTTPStub{}
	RegisterJying(router.Group("/api/admin"), stub, &jyingMetadata{})
	for _, tc := range []struct {
		err  error
		hint string
	}{
		{&jying.TimeoutError{}, "切换到海外主路线"},
		{service.ErrJyingWaitTimeout, "排队超时"},
		{service.ErrJyingMetadataTimeout, "TMDB 详情超时"},
	} {
		stub.err = tc.err
		jyingRequest(t, router, "POST", "config", `{"route":"cn","apiKey":"test-key-XgT8"}`, 504, `"code":"TIMEOUT"`, tc.hint)
	}
	for _, tc := range []struct {
		err    error
		code   string
		status int
	}{
		{jying.ErrUnauthorized, "UNAUTHORIZED", 409}, {jying.ErrDisabled, "KEY_DISABLED", 409}, {context.DeadlineExceeded, "TIMEOUT", 504},
		{errors.New("test-key-XgT8"), "UPSTREAM_ERROR", 502},
		{&jying.LimitError{Until: time.Now().Add(25 * time.Second)}, "RATE_LIMITED", 429},
		{&jying.LimitError{Until: time.Now().Add(25 * time.Second), Cooldown: true}, "COOLDOWN", 429},
	} {
		stub.err = tc.err
		res := jyingRequest(t, router, "GET", "checkin", "", tc.status, `"error":"`, `"code":"`+tc.code+`"`, `"retryAfterSeconds":`, `"cooldownUntil":`)
		if tc.status == 429 {
			if res.Header().Get("Retry-After") != "25" || !strings.Contains(res.Body.String(), `"retryAfterSeconds":25`) || strings.Contains(res.Body.String(), `"cooldownUntil":""`) {
				t.Fatal("重试信息缺失")
			}
		} else if res.Header().Get("Retry-After") != "" || !strings.Contains(res.Body.String(), `"retryAfterSeconds":0`) || !strings.Contains(res.Body.String(), `"cooldownUntil":""`) {
			t.Fatal("非限流响应字段异常")
		}
	}
}
