package httpapi

import (
	"crypto/tls"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"

	"strm115/backend/internal/service"
)

const legacyShareLinkCachePath = "/api/?share_code=abc&id=123&receive_code=pass"
const currentShareLinkCachePath = "/api/share115/abc/0123456789ABCDEF0123456789ABCDEF01234567/pass/123"

type shareLinkCacheFixture struct {
	api     *ShareAPI
	router  *gin.Engine
	cookies []string
}

func newShareLinkCacheFixture(t *testing.T, cookie func() string, media roundTripFunc) *shareLinkCacheFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &shareLinkCacheFixture{api: NewShareAPI(cookie), router: gin.New()}
	f.api.Client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/os_windows/2.0/share/downurl" ||
			query.Get("share_code") != "abc" || query.Get("receive_code") != "pass" || query.Get("file_id") != "123" {
			t.Errorf("取链请求不匹配")
		}
		f.cookies = append(f.cookies, r.Header.Get("Cookie"))
		body := `{"state":true,"data":{"url":"https://cdn.115cdn.com/movie?signature=` +
			strconv.Itoa(len(f.cookies)) + `","fn":"movie.mkv"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	f.api.MediaHTTP = &http.Client{Transport: media}
	f.api.Register(f.router, f.router.Group("/api/admin"))
	return f
}

func (f *shareLinkCacheFixture) request(method, path string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Range", "bytes=0-3")
	f.router.ServeHTTP(recorder, req)
	return recorder
}

func shareLinkCachePartialContent() *http.Response {
	return &http.Response{
		StatusCode: http.StatusPartialContent,
		Header:     http.Header{"Content-Range": {"bytes 0-3/100"}, "Content-Length": {"4"}},
		Body:       io.NopCloser(strings.NewReader("test")),
	}
}

func TestStandaloneShareLinkCacheReusesHEADAndRange(t *testing.T) {
	var methods []string
	f := newShareLinkCacheFixture(t, func() string { return "UID=123_A; SEID=share" }, func(r *http.Request) (*http.Response, error) {
		methods = append(methods, r.Method)
		if r.URL.Query().Get("signature") != "1" || r.Header.Get("Range") != "bytes=0-3" || r.Header.Get("Cookie") != "" {
			t.Error("缓存直链、Range 或媒体请求凭据不正确")
		}
		return shareLinkCachePartialContent(), nil
	})
	for _, req := range []struct {
		method, path, body string
	}{
		{http.MethodHead, legacyShareLinkCachePath, ""},
		{http.MethodGet, currentShareLinkCachePath, "test"},
		{http.MethodGet, legacyShareLinkCachePath, "test"},
	} {
		got := f.request(req.method, req.path)
		disposition, filename, err := mime.ParseMediaType(got.Header().Get("Content-Disposition"))
		if got.Code != http.StatusPartialContent || got.Header().Get("Content-Range") != "bytes 0-3/100" ||
			got.Body.String() != req.body || err != nil || disposition != "inline" || filename["filename"] != "movie.mkv" {
			t.Fatalf("%s %s：响应状态、范围、正文或文件名不正确：HTTP %d，%v", req.method, req.path, got.Code, err)
		}
	}
	if len(f.cookies) != 1 || strings.Join(methods, ",") != "HEAD,GET,GET" {
		t.Fatalf("取链次数 %d，媒体请求 %v", len(f.cookies), methods)
	}
}

func TestStandaloneShareLinkCacheSeparatesAccountVersionsAndCredentials(t *testing.T) {
	account := service.P115Account{ID: "primary", UID: "123", Primary: true, Revision: 1, Cookie: "UID=123_A; SEID=initial"}
	var accountErr error
	var signatures []string
	f := newShareLinkCacheFixture(t, func() string { return account.Cookie }, func(r *http.Request) (*http.Response, error) {
		signatures = append(signatures, r.URL.Query().Get("signature"))
		return shareLinkCachePartialContent(), nil
	})
	f.api.PlaybackAccount = func() (service.P115Account, error) { return account, accountErr }
	for _, version := range []struct {
		revision uint64
		cookie   string
	}{
		{1, "UID=123_A; SEID=initial"},
		{2, "UID=123_A; SEID=initial"},
		{2, "UID=123_A; SEID=initial"},
		{2, "UID=123_A; SEID=replaced"},
	} {
		account.Revision, account.Cookie = version.revision, version.cookie
		if got := f.request(http.MethodGet, currentShareLinkCachePath); got.Code != http.StatusPartialContent {
			t.Fatalf("播放失败：HTTP %d", got.Code)
		}
	}
	accountErr = errors.New("原主账号不可用")
	if got := f.request(http.MethodGet, currentShareLinkCachePath); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("账号不可用仍复用直链：HTTP %d", got.Code)
	}
	if strings.Join(signatures, ",") != "1,2,2,3" {
		t.Fatalf("账号版本或凭据变化未隔离缓存：%v", signatures)
	}
	if len(f.cookies) != 3 || f.cookies[0] != f.cookies[1] || f.cookies[2] != account.Cookie {
		t.Fatalf("取链账号不正确，调用 %d 次", len(f.cookies))
	}
}

func TestStandaloneShareLinkCacheRefreshesDeniedLinkOnce(t *testing.T) {
	var signatures []string
	f := newShareLinkCacheFixture(t, func() string { return "UID=123_A; SEID=share" }, func(r *http.Request) (*http.Response, error) {
		signatures = append(signatures, r.URL.Query().Get("signature"))
		if r.Header.Get("Range") != "bytes=0-3" {
			t.Error("重新取链丢失原始 Range")
		}
		if len(signatures) == 2 {
			return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
		}
		return shareLinkCachePartialContent(), nil
	})
	if got := f.request(http.MethodHead, currentShareLinkCachePath); got.Code != http.StatusPartialContent {
		t.Fatalf("预热失败：HTTP %d", got.Code)
	}
	for i := 0; i < 2; i++ {
		got := f.request(http.MethodGet, legacyShareLinkCachePath)
		if got.Code != http.StatusPartialContent || got.Body.String() != "test" {
			t.Fatalf("重新取链后的媒体响应错误：HTTP %d", got.Code)
		}
	}
	if len(f.cookies) != 2 || strings.Join(signatures, ",") != "1,1,2,2" {
		t.Fatalf("取链次数 %d，媒体签名顺序 %v", len(f.cookies), signatures)
	}
}

func TestStandaloneShareLinkCacheKeepsLinkOnTLSReset(t *testing.T) {
	var signatures []string
	f := newShareLinkCacheFixture(t, func() string { return "UID=123_A; SEID=share" }, func(r *http.Request) (*http.Response, error) {
		signatures = append(signatures, r.URL.Query().Get("signature"))
		if len(signatures) == 2 || len(signatures) == 3 {
			reset := syscall.ECONNRESET
			httptrace.ContextClientTrace(r.Context()).TLSHandshakeDone(tls.ConnectionState{}, reset)
			return nil, reset
		}
		return shareLinkCachePartialContent(), nil
	})
	if got := f.request(http.MethodHead, currentShareLinkCachePath); got.Code != http.StatusPartialContent {
		t.Fatalf("预热失败：HTTP %d", got.Code)
	}
	if got := f.request(http.MethodGet, currentShareLinkCachePath); got.Code != http.StatusBadGateway {
		t.Fatalf("持续握手重置应该返回网关错误：HTTP %d", got.Code)
	}
	if got := f.request(http.MethodGet, currentShareLinkCachePath); got.Code != http.StatusPartialContent {
		t.Fatalf("后续播放未恢复：HTTP %d", got.Code)
	}
	if len(f.cookies) != 1 || strings.Join(signatures, ",") != "1,1,1,1" {
		t.Fatalf("TLS 重置错误刷新直链：取链 %d 次，媒体签名顺序 %v", len(f.cookies), signatures)
	}
}
