package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"strm115/backend/internal/client/gying"
)

func loggedGyingFixture(t *testing.T, handler http.HandlerFunc) *GyingService {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := gying.New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSessionStore(filepath.Join(t.TempDir(), "gying.enc"), "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	return &GyingService{Logs: &GenerationLogs{}, client: client, store: store, doc: gyingDocument{Version: 1, BaseURL: server.URL, Username: "private-user", Password: "private-password"}}
}

func gyingMessages(entries []GenerationLog) string {
	var messages strings.Builder
	for _, entry := range entries {
		messages.WriteString(entry.Message)
		messages.WriteByte('\n')
	}
	return messages.String()
}

func writeGyingDetailTabs(t *testing.T, w http.ResponseWriter, r *http.Request, bt, pan string) {
	t.Helper()
	switch r.URL.Query().Get("tab") {
	case "bt":
		fmt.Fprint(w, bt)
	case "pan":
		fmt.Fprint(w, pan)
	default:
		t.Errorf("详情请求缺少有效分类: %s", r.URL.RequestURI())
		fmt.Fprint(w, "0")
	}
}

func TestGyingLogsSearchReloginCacheAndRefresh(t *testing.T) {
	var loggedIn atomic.Bool
	var searches, logins atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searches.Add(1)
			if !loggedIn.Load() {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":403,"msg":"请先登录"}`)
				return
			}
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["Movie"],"d":["mv"],"i":["one"]}};</script>`)
		case "/user/login":
			logins.Add(1)
			loggedIn.Store(true)
			fmt.Fprint(w, `{"code":200}`)
		case "/res/downurl/mv/one":
			writeGyingDetailTabs(t, w, r, `{"code":200,"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`, `{"code":200,"panlist":{"url":["https://115.com/s/test"]}}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	})
	input := GyingSearchInput{CacheKey: "movie:42", OriginalTitle: "Movie", IMDBID: "tt12345"}
	ctx, finish := StartGyingOperation(context.Background(), svc.Logs, "搜索：电影 · TMDB 42")
	result, err := svc.Search(ctx, input)
	finish(err)
	if err != nil || result.Cached || searches.Load() != 2 || logins.Load() != 1 {
		t.Fatalf("first search: %v %+v", err, result)
	}
	entries := svc.Logs.Snapshot("ALL", "搜索")
	for _, entry := range entries {
		if entry.TaskID != entries[0].TaskID || entry.Source != "观影" {
			t.Fatal("operation IDs or sources split during re-login")
		}
	}
	text := gyingMessages(entries)
	for _, expected := range []string{"会话失效", "自动重新登录成功", "磁力 1 条、网盘 1 条", "TMDB 42", "搜索结果已缓存"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing %s: %s", expected, text)
		}
	}
	result, err = svc.Search(context.Background(), input)
	if err != nil || !result.Cached || searches.Load() != 2 {
		t.Fatalf("cache made upstream request: %v", err)
	}
	if !strings.Contains(gyingMessages(svc.Logs.Snapshot("ALL", "搜索")), "未访问观影站") {
		t.Fatal("missing cached origin")
	}
	input.Refresh = true
	if _, err := svc.Search(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 3 || logins.Load() != 1 {
		t.Fatal("forced refresh did not bypass cache or caused extra login")
	}
	if len(svc.Logs.Snapshot("ERROR", "搜索")) != 0 {
		t.Fatal("successful flow logged errors")
	}
}

func TestGyingUnavailableDoesNotReloginAndCachesResults(t *testing.T) {
	var searches, logins atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searches.Add(1)
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["已下架","正常资源"],"d":["mv","ac"],"i":["gone","ok"]}};</script>`)
		case "/res/downurl/mv/gone":
			fmt.Fprint(w, `{"code":403,"msg":"应版权方要求，已删除相关资源 private-password"}`)
		case "/res/downurl/ac/ok":
			writeGyingDetailTabs(t, w, r, `{"code":403,"msg":"资源已下架"}`, `{"code":200,"panlist":{"url":["https://115.com/s/test"]}}`)
		case "/user/login":
			logins.Add(1)
			fmt.Fprint(w, `<html>login</html>`)
		default:
			w.WriteHeader(500)
		}
	})
	input := GyingSearchInput{CacheKey: "tv:3570", OriginalTitle: "美少女戦士セーラームーン", IMDBID: "tt0103369"}
	for i := 0; i < 2; i++ {
		result, err := svc.Search(context.Background(), input)
		if err != nil || len(result.Items) != 1 || result.UnavailableDetails != 1 || result.Partial || result.Cached != (i == 1) {
			t.Fatal(result, err)
		}
	}
	if searches.Load() != 1 || logins.Load() != 0 {
		t.Fatal("下架不应重新登录或阻止有效结果缓存")
	}
	logs := gyingMessages(svc.Logs.Snapshot("ALL", "搜索"))
	if !strings.Contains(logs, "跳过本轮第 1 个条目") || strings.Contains(logs, "private-password") || strings.Contains(logs, "会话失效") || len(svc.Logs.Snapshot("ERROR", "搜索")) > 0 {
		t.Fatal(logs)
	}
}

func TestGyingUnknown403DoesNotReloginOrCache(t *testing.T) {
	var logins atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/login" {
			logins.Add(1)
		}
		w.WriteHeader(403)
		fmt.Fprint(w, `<html>Access denied</html>`)
	})
	_, err := svc.Search(context.Background(), GyingSearchInput{CacheKey: "tv:3570", OriginalTitle: "测试"})
	if !errors.Is(err, gying.ErrAccessDenied) || logins.Load() != 0 || len(svc.searchCache) != 0 {
		t.Fatal(err, logins.Load())
	}
}

func TestGyingLogsEmptyFallbackAndPartial(t *testing.T) {
	var queries atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			queries.Add(1)
			fmt.Fprint(w, `<script>_obj.search={"l":{}};</script>`)
			return
		}
		t.Error("unexpected request")
	})
	result, err := svc.Search(context.Background(), GyingSearchInput{OriginalTitle: "Movie", IMDBID: "tt12345"})
	if err != nil || len(result.Items) != 0 || queries.Load() != 2 {
		t.Fatalf("empty fallback: %v", err)
	}
	logs := gyingMessages(svc.Logs.Snapshot("ALL", "搜索"))
	if !strings.Contains(logs, "IMDb 兜底查询") || !strings.Contains(logs, "未发现可用资源") || len(svc.Logs.Snapshot("ERROR", "搜索")) != 0 {
		t.Fatalf("empty result logging: %s", logs)
	}
	partial := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["one","two"],"d":["mv","mv"],"i":["one","two"]}};</script>`)
		case "/res/downurl/mv/one":
			writeGyingDetailTabs(t, w, r, `{"downlist":[]}`, `{"panlist":{"url":["https://115.com/s/test"]}}`)
		default:
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, "private-password")
		}
	})
	result, err = partial.Search(context.Background(), GyingSearchInput{OriginalTitle: "Movie"})
	if err != nil || !result.Partial || result.CacheExpiresAt != nil {
		t.Fatalf("partial: %v", err)
	}
	if !strings.Contains(gyingMessages(partial.Logs.Snapshot("WARNING", "搜索")), "1 个资源详情读取失败") {
		t.Fatal("missing partial warning")
	}
}

func TestGyingSingleTabFailureKeepsLinksWithoutCaching(t *testing.T) {
	var searches atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searches.Add(1)
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["Movie"],"d":["mv"],"i":["one"]}};</script>`)
		case "/res/downurl/mv/one":
			if r.URL.Query().Get("tab") == "bt" && searches.Load() == 1 {
				http.Error(w, "private-password", http.StatusBadGateway)
				return
			}
			writeGyingDetailTabs(t, w, r, `{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`, `{"panlist":{"url":["https://115.com/s/test"]}}`)
		default:
			t.Error("意外请求", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	input := GyingSearchInput{CacheKey: "movie:42", OriginalTitle: "Movie", IMDBID: "tt12345"}
	first, err := svc.Search(context.Background(), input)
	if err != nil || !first.Partial || first.FailedDetails != 1 || first.CacheExpiresAt != nil || len(first.Items) != 1 || len(first.Items[0].Links) != 1 || first.Items[0].Links[0].Category != "pan" {
		t.Fatal(first, err)
	}
	second, err := svc.Search(context.Background(), input)
	if err != nil || second.Cached || second.Partial || second.CacheExpiresAt == nil || len(second.Items) != 1 || len(second.Items[0].Links) != 2 || searches.Load() != 2 {
		t.Fatal(second, err)
	}
	if strings.Contains(gyingMessages(svc.Logs.Snapshot("ALL", "搜索")), "private-password") {
		t.Fatal("日志泄露了上游响应")
	}
}

func TestGyingLogsErrorRedactionAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		err           error
		level, reason string
	}{
		{fmt.Errorf("password=leaked cookie=leaked: %w", gying.ErrLogin), "ERROR", "拒绝登录"},
		{fmt.Errorf("token=leaked: %w", gying.ErrChallenge), "ERROR", "安全验证"},
		{context.Canceled, "WARNING", "已取消"},
		{context.DeadlineExceeded, "ERROR", "超时"},
		{errors.New("HTTP 503 https://example.org?token=leaked"), "ERROR", "HTTP 503"},
		{errors.New("upstream Cookie: leaked"), "ERROR", "已隐藏"},
	} {
		logs := &GenerationLogs{}
		ctx, finish := StartGyingOperation(context.Background(), logs, "搜索")
		_, nested := StartGyingOperation(ctx, logs, "重复操作")
		nested(tc.err)
		finish(tc.err)
		entries := logs.Snapshot("ALL", "搜索")
		if len(entries) != 2 || entries[0].Level != tc.level || !strings.Contains(entries[0].Message, tc.reason) || strings.Contains(gyingMessages(entries), "leaked") {
			t.Fatalf("unsafe/duplicate log: %+v", entries)
		}
	}
	doc := gyingDocument{Username: "private-user", Password: "private-password", Cookies: []gying.SessionCookie{{Name: "sid", Value: "private-cookie"}}}
	query := gyingLogQuery("Movie private-user private-password private-cookie https://example.org?token=leaked\r\nCookie: hidden", doc)
	for _, forbidden := range []string{"private-user", "private-password", "private-cookie", "leaked", "\n", "\r", "hidden"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("unsafe query: %s", query)
		}
	}
}

func TestGyingLogsConfiguration(t *testing.T) {
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected network request") })
	if _, err := svc.Configure(context.Background(), GyingConfigInput{}); err == nil {
		t.Fatal("accepted invalid config")
	}
	if _, err := svc.UpdateResourceOrder([]string{"magnet", "115"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Clear(); err != nil {
		t.Fatal(err)
	}
	logs := gyingMessages(svc.Logs.Snapshot("ALL", "搜索"))
	for _, expected := range []string{"登录并保存配置", "调整资源分类顺序完成", "清除观影登录信息完成"} {
		if !strings.Contains(logs, expected) {
			t.Fatal(logs)
		}
	}
}

func TestGyingLogsSeedCompatibilityAndCache(t *testing.T) {
	var requests atomic.Int32
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["鸭子的天空"],"d":["ac"],"i":["test"]}};</script>`)
			return
		}
		writeGyingDetailTabs(t, w, r, `{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"],"e":["private-cookie"]}}}`, `{"panlist":{"url":["https://115.com/s/test"]}}`)
	})
	input := GyingSearchInput{CacheKey: "tv:92892", OriginalTitle: "あひるの空", IMDBID: "tt10937602"}
	result, err := svc.Search(context.Background(), input)
	if err != nil || len(result.Items) != 1 || result.Partial || result.CacheExpiresAt == nil {
		t.Fatal(result, err)
	}
	count := requests.Load()
	result, err = svc.Search(context.Background(), input)
	if err != nil || !result.Cached || requests.Load() != count {
		t.Fatal("兼容结果未复用缓存", result, err)
	}
	logs := gyingMessages(svc.Logs.Snapshot("ALL", "搜索"))
	if !strings.Contains(logs, "downlist.list.e 有 1 项") || strings.Contains(logs, "private-cookie") || len(svc.Logs.Snapshot("ERROR", "搜索")) != 0 {
		t.Fatal(logs)
	}
}

func TestGyingLogsDetailFieldWithoutRawValues(t *testing.T) {
	svc := loggedGyingFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["test"],"d":["ac"],"i":["test"]}};</script>`)
			return
		}
		writeGyingDetailTabs(t, w, r, `{"downlist":{"list":{"m":[{}],"e":["private-cookie"]}}}`, `{"panlist":[]}`)
	})
	_, err := svc.Search(context.Background(), GyingSearchInput{OriginalTitle: "test", IMDBID: "tt10937602"})
	if !errors.Is(err, gying.ErrDetailFormat) {
		t.Fatal(err)
	}
	logs := gyingMessages(svc.Logs.Snapshot("ERROR", "搜索"))
	if !strings.Contains(logs, "list.m") || strings.Contains(logs, "private-cookie") {
		t.Fatal(logs, err)
	}
}
