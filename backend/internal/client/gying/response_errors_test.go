package gying

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseErrorsDistinguishUnavailableFromSession(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		detail     bool
		want       error
	}{
		{"版权下架", `{"code":403,"msg":"应版权方要求，已删除相关资源"}`, 200, true, ErrResourceUnavailable},
		{"HTTP403下架", `{"code":403,"msg":"资源已下架"}`, 403, true, ErrResourceUnavailable},
		{"字符串错误码", `{"code":"403","message":"资源不存在"}`, 200, true, ErrResourceUnavailable},
		{"明确未登录", `{"code":403,"msg":"未登录，访问受限"}`, 200, true, ErrForbidden},
		{"登录壳", `<script>_BT.PC.HTML('login')</script>`, 200, true, ErrForbidden},
		{"HTTP401", ``, 401, true, ErrForbidden},
		{"未知403", `{"code":403,"msg":"权限不足"}`, 200, true, ErrAccessDenied},
		{"裸403", ``, 403, false, ErrAccessDenied},
		{"限制页", `<html>Access denied</html>`, 403, true, ErrAccessDenied},
		{"限流", ``, 429, true, ErrAccessDenied},
		{"正常标题包含下架字样", `{"code":200,"panlist":{"name":["应版权方要求 未登录，访问受限"]}}`, 200, true, nil},
		{"正常搜索带登录控件", `<script>_obj.search={};_BT.PC.HTML('login')</script>`, 200, false, nil},
		{"验证信封", `{"code":419,"msg":"验证"}`, 200, false, ErrChallenge},
		{"验证消息为对象", `{"code":419,"msg":{"text":"资源已下架"}}`, 200, true, ErrChallenge},
		{"字符串验证码和数组消息", `{"code":"419","message":[]}`, 200, true, ErrChallenge},
		{"登录失效消息为数组", `{"code":401,"msg":[],"message":{}}`, 200, true, ErrForbidden},
		{"异常消息不影响下架判定", `{"code":403,"msg":{},"message":"资源已下架"}`, 200, true, ErrResourceUnavailable},
		{"异常消息不影响登录判定", `{"code":403,"msg":"请先登录","message":[]}`, 200, true, ErrForbidden},
		{"不扫描对象和数组中的文字", `{"code":403,"msg":{"text":"请先登录"},"message":["资源已下架"]}`, 200, true, ErrAccessDenied},
		{"服务异常消息为对象", `{"code":500,"message":{}}`, 200, true, ErrAccessDenied},
		{"成功信封允许异常消息", `{"code":200,"msg":{},"message":[]}`, 200, true, nil},
		{"服务器错误不是下架", `{"code":500,"msg":"temporary"}`, 200, true, ErrAccessDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := responseError([]byte(tc.body), tc.status, tc.detail); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDetailTabErrors(t *testing.T) {
	const bt = `{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`
	const pan = `{"panlist":{"url":["https://115.com/s/test"]}}`
	const gone = `{"code":403,"msg":"资源已下架"}`
	const login = `{"code":403,"msg":"请先登录"}`
	const challenge = `{"code":419}`
	for _, tc := range []struct {
		name, bt, pan string
		wantErr       error
		wantLink      string
		partial       bool
	}{
		{"旧接口返回零", "0", "0", ErrDetailFormat, "", false},
		{"单侧返回零且另一侧为空", "{}", "0", ErrDetailFormat, "", false},
		{"非空数组", "[1]", "null", ErrDetailFormat, "", false},
		{"登录失效立即停止", login, "", ErrForbidden, "", false},
		{"网盘登录失效", bt, login, ErrForbidden, "", false},
		{"验证失败立即停止", challenge, "", ErrChallenge, "", false},
		{"网盘验证失败", bt, challenge, ErrChallenge, "", false},
		{"对象消息不掩盖验证失败", bt, `{"code":419,"msg":{}}`, ErrChallenge, "", false},
		{"数组消息不掩盖登录失效", `{"code":401,"message":[]}`, "", ErrForbidden, "", false},
		{"网盘错误码不能按完整结果缓存", bt, `{"code":503,"message":[]}`, nil, "torrent", true},
		{"磁力错误码不能按完整结果缓存", `{"code":403,"msg":{}}`, pan, nil, "pan", true},
		{"双侧下架", gone, gone, ErrResourceUnavailable, "", false},
		{"下架且另一侧无有效链接", gone, `{"panlist":{"url":["invalid"]}}`, ErrResourceUnavailable, "", false},
		{"下架且另一侧异常", gone, "0", ErrDetailFormat, "", false},
		{"异常且另一侧下架", "0", gone, ErrDetailFormat, "", false},
		{"磁力下架保留网盘", gone, pan, nil, "pan", false},
		{"网盘下架保留磁力", bt, gone, nil, "torrent", false},
		{"磁力格式错误保留网盘", "0", pan, nil, "pan", true},
		{"磁力访问受限保留网盘", `{"code":403,"msg":"权限不足"}`, pan, nil, "pan", true},
		{"网盘请求失败保留磁力", bt, "temporary", nil, "torrent", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("tab") == "pan" {
					if tc.pan == "" {
						t.Error("首个分类已返回不可继续的错误，不应请求网盘")
					}
					if tc.pan == "temporary" {
						w.WriteHeader(http.StatusBadGateway)
					}
				}
				writeDetailTabs(t, w, r, tc.bt, tc.pan)
			}))
			defer server.Close()
			client, err := New(server.URL, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			detail, err := client.fetchDetail(context.Background(), "mv", "one")
			if !errors.Is(err, tc.wantErr) || detail.partial != tc.partial ||
				errors.Is(err, ErrResourceUnavailable) != (tc.wantErr == ErrResourceUnavailable) {
				t.Fatal(detail, err)
			}
			links := detailLinks(detail)
			if tc.wantLink == "" && len(links) != 0 || tc.wantLink != "" && (len(links) != 1 || links[0].Category != tc.wantLink) {
				t.Fatal(links)
			}
		})
	}
}

func TestDetailCancelDuringPanDiscardsBT(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tab") == "pan" {
			cancel()
			return
		}
		fmt.Fprint(w, `{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`)
	}))
	defer server.Close()
	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.fetchDetail(ctx, "mv", "one"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDetailHTTPClientTimeoutStopsBothTabs(t *testing.T) {
	for _, tab := range []string{"bt", "pan"} {
		t.Run(tab, func(t *testing.T) {
			var btCalls, panCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := r.URL.Query().Get("tab")
				if got == "bt" {
					btCalls.Add(1)
				} else {
					panCalls.Add(1)
				}
				if got == tab {
					// 磁力请求在等待响应头时超时，网盘请求在读取响应体时超时。
					if tab == "pan" {
						fmt.Fprint(w, `{"code":`)
						if err := http.NewResponseController(w).Flush(); err != nil {
							t.Error(err)
						}
					}
					<-r.Context().Done()
					return
				}
				writeDetailTabs(t, w, r, `{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`, `{"panlist":{"url":["https://115.com/s/test"]}}`)
			}))
			defer server.Close()
			httpClient := server.Client()
			httpClient.Timeout = 500 * time.Millisecond
			client, err := New(server.URL, httpClient)
			if err != nil {
				t.Fatal(err)
			}
			detail, err := client.fetchDetail(context.Background(), "mv", "one")
			if !errors.Is(err, context.DeadlineExceeded) || len(detailLinks(detail)) != 0 {
				t.Fatal(detail, err)
			}
			if btCalls.Load() != 1 || (tab == "bt" && panCalls.Load() != 0) || (tab == "pan" && panCalls.Load() != 1) {
				t.Fatal("超时后不应继续请求", btCalls.Load(), panCalls.Load())
			}
		})
	}
}

type detailRoundTripFunc func(*http.Request) (*http.Response, error)

func (f detailRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestSearchDetailTimeoutCancelsOtherRequests(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan error, 1)
	transport := detailRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.RequestURI() {
		case "/res/downurl/mv/slow?tab=bt":
			close(started)
			<-r.Context().Done()
			stopped <- r.Context().Err()
			return nil, r.Context().Err()
		case "/res/downurl/mv/timeout?tab=bt":
			select {
			case <-started:
				return nil, fmt.Errorf("单次请求超时: %w", context.DeadlineExceeded)
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		if r.URL.Path != "/search" {
			t.Errorf("意外请求 %s", r.URL.RequestURI())
			return nil, ErrAccessDenied
		}
		w := httptest.NewRecorder()
		fmt.Fprint(w, `<script>_obj.search={"l":{"title":["等待","超时"],"d":["mv","mv"],"i":["slow","timeout"]}};</script>`)
		return w.Result(), nil
	})
	client, err := New("https://example.test", &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Search(ctx, "测试"); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatal("应在搜索总超时前返回单次请求超时", err, ctx.Err())
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	default:
		t.Fatal("未取消并等待其他请求退出")
	}
}

type detailSignalBody struct {
	io.ReadCloser
	done chan struct{}
}

func (b *detailSignalBody) Close() error {
	err := b.ReadCloser.Close()
	close(b.done)
	return err
}

func TestSearchChallengeStopsEvenWithUsableDetails(t *testing.T) {
	ready := make(chan struct{})
	transport := detailRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/search":
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["正常","验证"],"d":["mv","mv"],"i":["one","two"]}};</script>`)
		case "/res/downurl/mv/one":
			writeDetailTabs(t, w, r, `{}`, `{"panlist":{"url":["https://115.com/s/test"]}}`)
			if r.URL.Query().Get("tab") == "pan" {
				// 客户端读完并关闭正常条目的最后一个响应后，才返回另一个条目的验证错误。
				resp := w.Result()
				resp.Body = &detailSignalBody{ReadCloser: resp.Body, done: ready}
				return resp, nil
			}
		case "/res/downurl/mv/two":
			select {
			case <-ready:
				fmt.Fprint(w, `{"code":419,"msg":{}}`)
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		default:
			http.NotFound(w, r)
		}
		return w.Result(), nil
	})
	client, err := New("https://example.test", &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Search(ctx, "测试"); !errors.Is(err, ErrChallenge) {
		t.Fatal(err)
	}
}

func TestUnavailableDetailsKeepOtherResultsAndFallback(t *testing.T) {
	for _, mode := range []string{"mixed", "all", "failed"} {
		t.Run(mode, func(t *testing.T) {
			queries := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search":
					queries++
					if r.URL.Query().Get("q") == "tt0103369" {
						fmt.Fprint(w, `<script>_obj.search={"l":{"title":[],"d":[],"i":[]}};</script>`)
						return
					}
					fmt.Fprint(w, `<script>_obj.search={"l":{"title":["下架","正常"],"d":["mv","ac"],"i":["gone","ok"]}};</script>`)
				case "/res/downurl/mv/gone":
					fmt.Fprint(w, `{"code":403,"msg":"应版权方要求，已删除相关资源"}`)
				case "/res/downurl/ac/ok":
					if mode == "all" {
						fmt.Fprint(w, `{"code":403,"msg":"资源已下架"}`)
					} else if mode == "failed" {
						fmt.Fprint(w, `{"code":403,"msg":"权限不足"}`)
					} else {
						writeDetailTabs(t, w, r, `{"downlist":[]}`, `{"code":200,"panlist":{"url":["https://115.com/s/ok"]}}`)
					}
				default:
					t.Error("不应访问其他接口", r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			client, err := New(server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.SearchByTitle(context.Background(), "美少女戦士セーラームーン", "tt0103369")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "mixed" && (len(result.Items) != 1 || queries != 1 || result.UnavailableDetails != 1 || result.Partial) {
				t.Fatal(result, queries)
			}
			if mode == "all" && (len(result.Items) != 0 || queries != 2 || result.UnavailableDetails != 2 || result.Attempts[0].Unavailable != 2 || result.Partial) {
				t.Fatal(result, queries)
			}
			if mode == "failed" && (!result.Partial || result.FailedDetails != 1 || result.UnavailableDetails != 1 || queries != 2) {
				t.Fatal(result, queries)
			}
		})
	}
}

func TestUnknown403RemainsFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<script>_obj.search={"l":{"title":["权限不足"],"d":["ac"],"i":["one"]}};</script>`)
			return
		}
		fmt.Fprint(w, `{"code":403,"msg":"权限不足"}`)
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Search(context.Background(), "测试")
	if !errors.Is(err, ErrAccessDenied) || errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
}

func TestLoginNonJSONUsesTypedSafeError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/login" {
			fmt.Fprint(w, `<html>private-response cookie=secret</html>`)
			return
		}
		fmt.Fprint(w, `<html>home</html>`)
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = client.Login(context.Background(), "user", "password")
	if !errors.Is(err, ErrLoginFormat) || errors.Is(err, ErrLogin) || strings.Contains(err.Error(), "private-response") {
		t.Fatal(err)
	}
}
