package httpapi

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func TestGenerateAndRouteShareSTRM(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cookie := "selected-cookie"
	api := NewShareAPI(func() string { return cookie })
	api.Logs = &service.GenerationLogs{}
	api.BaseURL = func() string { return "http://nas:8115" }
	r := gin.New()
	api.Register(r, r.Group("/api/admin"))
	for _, password := range []string{"pass", "fwgl"} {
		body := `{"url":"https://115.com/s/abc","password":"` + password + `","sha1":"0123456789abcdef0123456789abcdef01234567","fileId":"123","name":"sample.mkv"}`
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/p115/share/strm", strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Content, PlayURL string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		segment := password
		if segment == "" {
			segment = "-"
		}
		want := "/api/share115/abc/0123456789ABCDEF0123456789ABCDEF01234567/" + segment + "/123"
		if result.PlayURL != want || result.Content != "http://nas:8115"+want+"\n" {
			t.Fatal(result)
		}
		claim, err := api.parseSTRMURL(strings.TrimSpace(result.Content))
		if err != nil || claim.Password != password || claim.SHA1 != "0123456789ABCDEF0123456789ABCDEF01234567" {
			t.Fatal(claim, err)
		}
		cookie = ""
		for _, method := range []string{"GET", "HEAD"} {
			for _, tc := range []struct {
				path   string
				status int
			}{
				{want, 503}, {want + "?extra=1", 400}, {want + "?", 400},
				{"/api/share115/abc/bad/pass/123", 400},
				{"/api/?share_code=abc&id=123&receive_code=pass", 503},
				{"/api/stream/share/obsolete.payload", 404},
			} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(method, tc.path, nil))
				if w.Code != tc.status {
					t.Fatalf("%s %s: %d", method, tc.path, w.Code)
				}
				if tc.status == http.StatusServiceUnavailable {
					entries := api.Logs.Snapshot("ALL")
					if len(entries) == 0 || entries[0].Source != "分享播放" || entries[0].Level != "ERROR" || !strings.Contains(entries[0].Message, "HTTP 503") {
						t.Fatal("share account failure did not produce playback diagnostics")
					}
				}
			}
		}
		cookie = "selected-cookie"
	}
	for _, hash := range []string{"", "bad", strings.Repeat("G", 40)} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/p115/share/strm", strings.NewReader(`{"url":"https://115.com/s/abc?password=pass","sha1":"`+hash+`","fileId":"123","name":"sample.mkv"}`)))
		if w.Code != 400 {
			t.Fatal("invalid SHA1 accepted", w.Code)
		}
	}
	cookie = ""
	for _, endpoint := range []string{"strm", "files"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/p115/share/"+endpoint, strings.NewReader(`{"url":"https://115.com/s/abc","fileId":"123","name":"sample.mkv"}`)))
		if w.Code != 400 {
			t.Fatal("missing account accepted", w.Code)
		}
	}
}

func TestEmptySharePasswordRejectedBeforeUpstream(t *testing.T) {
	a := NewShareAPI(func() string { return "configured" })
	a.Client.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("empty password reached upstream")
		return nil, io.EOF
	})}
	r := gin.New()
	a.Register(r, r.Group("/api/admin"))
	for _, password := range []string{"", " ", "-"} {
		body, err := json.Marshal(map[string]string{"url": "https://115.com/s/abc", "password": password, "sha1": strings.Repeat("A", 40), "fileId": "123", "name": "movie.mp4"})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/p115/share/strm", strings.NewReader(string(body))))
		if w.Code != 400 {
			t.Fatal("accepted empty/invalid password", w.Code)
		}
	}
	for _, path := range []string{
		"/api/?share_code=abc&id=123&receive_code=", "/api/?share_code=abc&id=123",
		"/api/?share_code=abc&id=123&receive_code=pass&receive_code=pass",
		"/api/share115/abc/" + strings.Repeat("A", 40) + "/-/123",
	} {
		for _, method := range []string{"GET", "HEAD"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != 400 {
				t.Fatal(path, method, w.Code)
			}
		}
	}
}

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMediaRangeAndHEAD(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, method := range []string{"GET", "HEAD"} {
		api := NewShareAPI(func() string { return "" })
		api.MediaHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != method || r.Header.Get("Range") != "bytes=4-7" || r.Header.Get("If-Range") != "test-etag" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Error("请求方法或 Range 不正确，或泄露 Cookie")
			}
			return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {"bytes 4-7/10"}, "Content-Length": {"4"}, "Accept-Ranges": {"bytes"}}, Body: io.NopCloser(strings.NewReader("4567"))}, nil
		})}
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(method, "/", nil)
		c.Request.Header.Set("Range", "bytes=4-7")
		c.Request.Header.Set("If-Range", "test-etag")
		c.Request.Header.Set("Cookie", "browser-private")
		c.Request.Header.Set("Authorization", "Bearer browser-private")
		if err := streamMedia(c, api.MediaHTTP, "https://cdn.115cdn.com/movie", "movie.mkv", nil); err != nil {
			t.Fatal(err)
		}
		c.Writer.WriteHeaderNow()
		if recorder.Code != 206 || recorder.Header().Get("Content-Range") != "bytes 4-7/10" {
			t.Fatal("丢失 Range 响应")
		}
		if method == "GET" && recorder.Body.String() != "4567" {
			t.Fatal("分段内容不匹配")
		}
		if method == "HEAD" && recorder.Body.Len() != 0 {
			t.Fatal("HEAD 返回了响应体")
		}
	}
}

func TestSharePlaybackFilenameUses115Receipt(t *testing.T) {
	for _, tc := range []struct {
		path, upstreamName, wantName string
	}{
		{"/api/share115/abc/" + strings.Repeat("A", 40) + "/pass/123", "奥德赛.mkv", "奥德赛.mkv"},
		{"/api/?share_code=abc&id=123&receive_code=pass", "奥德赛.mkv", "奥德赛.mkv"},
		{"/api/?share_code=abc&id=123&receive_code=pass", "", "123"},
		{"/api/?share_code=abc&id=123&receive_code=pass", "../video.mkv", "123"},
	} {
		a := NewShareAPI(func() string { return "selected-cookie" })
		takeLinkCalls := 0
		a.Client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			takeLinkCalls++
			if r.URL.Query().Get("file_id") != "123" || r.Header.Get("Cookie") != "selected-cookie" {
				t.Error("取链使用的文件或账号不正确")
			}
			body, err := json.Marshal(map[string]any{"state": true, "data": map[string]string{
				"fn": tc.upstreamName, "url": "https://cdn.115cdn.com/video",
			}})
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
		a.MediaHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/video" || r.Header.Get("Cookie") != "" {
				t.Error("媒体请求地址不正确或携带了账号 Cookie")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("video"))}, nil
		})}
		r := gin.New()
		a.Register(r, r.Group("/api/admin"))
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
		disposition, params, err := mime.ParseMediaType(recorder.Header().Get("Content-Disposition"))
		if recorder.Code != http.StatusOK || err != nil || disposition != "inline" || params["filename"] != tc.wantName || takeLinkCalls != 1 {
			t.Fatalf("HTTP %d, disposition %q, filename %q, takeLinkCalls %d", recorder.Code, disposition, params["filename"], takeLinkCalls)
		}
	}
}

func TestMediaRetriesTLSResetOnce(t *testing.T) {
	var reset error = syscall.ECONNRESET
	if runtime.GOOS == "windows" {
		reset = syscall.Errno(10054)
	}
	for _, tc := range []struct {
		name            string
		duringHandshake bool
		failAttempts    int
		wantAttempts    int
		wantReason      string
	}{
		{"一次握手重置后恢复", true, 1, 2, ""},
		{"持续握手重置", true, 2, 2, "媒体 TLS 握手时连接被重置"},
		{"握手后的连接重置", false, 1, 1, "媒体连接被重置"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Range") != "bytes=4-7" || r.URL.Query().Get("signature") != "original" {
					t.Error("重试改变了 Range 或原始签名")
				}
				if calls <= tc.failAttempts {
					if tc.duringHandshake {
						httptrace.ContextClientTrace(r.Context()).TLSHandshakeDone(tls.ConnectionState{}, reset)
					}
					return nil, reset
				}
				return &http.Response{StatusCode: http.StatusPartialContent, Body: io.NopCloser(strings.NewReader("4567"))}, nil
			})}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			c.Request.Header.Set("Range", "bytes=4-7")
			err := streamMedia(c, client, "https://cdn.115cdn.com/video?signature=original", "video.mkv", nil)
			if calls != tc.wantAttempts {
				t.Fatalf("请求次数 %d，预期 %d", calls, tc.wantAttempts)
			}
			if tc.wantReason == "" {
				if err != nil || recorder.Code != http.StatusPartialContent || recorder.Body.String() != "4567" {
					t.Fatalf("重试后响应不正确：HTTP %d, %v", recorder.Code, err)
				}
			} else if c.Writer.Written() || mediaStreamFailureReason(err) != tc.wantReason {
				t.Fatalf("错误诊断或响应状态不正确：%q", mediaStreamFailureReason(err))
			}
		})
	}
}
