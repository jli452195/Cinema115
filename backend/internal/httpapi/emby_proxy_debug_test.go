package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestEmbyProxyGlobalDebugRoute(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	freePort := func() int {
		t.Helper()
		l, err := net.Listen("tcp", ":0")
		must(err)
		port := l.Addr().(*net.TCPAddr).Port
		must(l.Close())
		return port
	}
	finishStream := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/emby/System/Info" {
			fmt.Fprint(w, `{"Id":"secondary"}`)
			return
		}
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "first\n")
			_ = http.NewResponseController(w).Flush()
			select {
			case <-finishStream:
				fmt.Fprint(w, "last\n")
			case <-r.Context().Done():
			}
			return
		}
		t.Error("转码请求不应到达上游")
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "debug.db"))
	must(err)
	defer db.Close()
	accounts, _ := proxyTestAccounts(t)
	store, err := service.NewSessionStore(filepath.Join(dir, "main.enc"), "test")
	must(err)
	must(store.Save(`{"url":"http://main.example","serverId":"main","apiKey":"test-main-key"}`))
	es, err := service.NewEmbyService(store, db)
	must(err)
	members, err := service.NewMemberPlayback(ctx, db, accounts, es, nil, nil, nil)
	must(err)
	logs := service.NewEmbyProxyLogs(&service.GenerationLogs{})
	builds := 0
	proxy, err := service.NewEmbyProxy(ctx, db, nil, accounts, func(c service.EmbyProxyConfig) http.Handler {
		builds++
		return NewEmbyProxyHandler(c, accounts, NewShareAPI(func() string { return "" }), logs)
	}, logs)
	must(err)
	defer proxy.Close()
	members.BindProxy(proxy)
	router := gin.New()
	RegisterEmbyProxy(router.Group("/api/admin"), proxy, members)
	post := func(path, body string, want int) service.MemberProxySettings {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/emby/proxy"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "test-main-key") {
			t.Fatal("反代配置响应异常", path, w.Code)
		}
		var settings service.MemberProxySettings
		if want == 200 {
			must(json.Unmarshal(w.Body.Bytes(), &settings))
		} else if !strings.Contains(w.Body.String(), "调试日志开关格式无效") {
			t.Fatal("调试参数错误提示异常")
		}
		return settings
	}
	for _, invalid := range []string{
		`{}`, `{"debug":null}`, `{"debug":"false"}`, `{invalid`, `[{"debug":true}]`,
		`{"debug":true,"port":9090}`, `{"debug":true}junk`, `{"debug":true}{"debug":false}`, `{"debug":true}null`,
	} {
		post("/debug", invalid, 400)
		if logs.DebugEnabled() {
			t.Fatal("无效的调试请求改变了开关")
		}
	}
	port := freePort()
	config := fmt.Sprintf(`{"enabled":true,"port":%d,"allowDownload":true`, port)
	if result := post("", config+`,"debug":true}`, 200); !result.Config.Debug || !result.Listening || !logs.DebugEnabled() {
		t.Fatal("旧接口显式启用调试未生效")
	}
	secondaries, err := service.NewSecondaryEmbyService(ctx, members, proxy, 3002)
	must(err)
	defer secondaries.Close()
	sidePort, name, enabled := freePort(), "副服", true
	_, err = secondaries.Save(ctx, "", service.SecondaryEmbyInput{Name: &name, URL: &upstream.URL, APIKey: "test-side-key", ProxyEnabled: &enabled, ProxyPort: &sidePort})
	must(err)
	if !logs.DebugEnabled() || !secondaries.List()[0].Listening {
		t.Fatal("副服启动不应覆盖已开启的全局开关")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	checkRequest := func(port int, debug bool) {
		t.Helper()
		before := len(logs.Snapshot())
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/Videos/movie/master.m3u8?api_key=hidden-key", port), nil)
		must(err)
		req.Header.Set("Cookie", "hidden-cookie")
		req.Header.Set("Authorization", "Bearer hidden-token")
		resp, err := client.Do(req)
		must(err)
		_, err = io.Copy(io.Discard, resp.Body)
		must(resp.Body.Close())
		must(err)
		entries := logs.Snapshot()
		if resp.StatusCode != 403 || len(entries) != before+1 || (entries[0].Details != nil) != debug {
			t.Fatalf("端口 %d 未遵守全局调试开关或禁转码限制，调试=%t", port, debug)
		}
		data, err := json.Marshal(entries[0])
		must(err)
		if strings.Contains(string(data), "hidden-") {
			t.Fatal("日志泄露敏感凭据")
		}
	}
	// 在切换期间保持副服流式连接，验证已开始的请求不被取消。
	stream, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/events", sidePort))
	must(err)
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != "first\n" {
		t.Fatal("副服流式连接未正常建立", err)
	}
	for _, debug := range []bool{false, true} {
		result := post("/debug", fmt.Sprintf(`{"debug":%t}`, debug), 200)
		if !result.Listening || result.Config.Port != port || result.Config.Debug != debug || !result.AllowDownload || builds != 2 {
			t.Fatal("调试切换重建了处理器或更改了反代设置")
		}
		raw, err := db.EmbyProxyConfig(ctx)
		must(err)
		var saved service.EmbyProxyConfig
		must(json.Unmarshal([]byte(raw), &saved))
		if saved != result.Config {
			t.Fatal("已保存配置与返回配置不符")
		}
		checkRequest(port, debug)
		checkRequest(sidePort, debug)
	}
	close(finishStream)
	if tail, err := io.ReadAll(reader); err != nil || string(tail) != "last\n" {
		t.Fatal("调试开关切换中断了在途连接", err)
	}
	if !post("", config+"}", 200).Config.Debug || !logs.DebugEnabled() {
		t.Fatal("省略调试字段时应保留已开启的全局开关")
	}
	if post("", config+`,"debug":false}`, 200).Config.Debug || logs.DebugEnabled() {
		t.Fatal("旧接口显式关闭调试未生效")
	}
	checkRequest(sidePort, false)
}

func TestProxyDebugToggleRoutesAndRedaction(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://cdn.115.com/private-location?token=secret-location")
		w.WriteHeader(307)
		_, _ = io.WriteString(w, "unchanged")
	}))
	defer upstream.Close()
	for _, enabled := range []bool{false, true} {
		logs := service.NewEmbyProxyLogs(&service.GenerationLogs{})
		h := NewEmbyProxyHandler(service.EmbyProxyConfig{URL: upstream.URL, Debug: enabled}, nil, NewShareAPI(func() string { return "" }), logs)
		for _, tc := range []struct {
			path, route string
			status      int
		}{
			{"/api/stream/share/secret-signature?api_key=secret-token&receive_code=secret-password", "普通透传", 307},
			{"/emby/Items/secret-id/Images/Primary", "图片透传", 307},
			{"/Videos/movie/master.m3u8", "拒绝转码", 403},
			{"/cinema115/play", "302 解析入口", 401},
		} {
			before := len(logs.Snapshot())
			r := httptest.NewRequest("GET", tc.path, nil)
			r.Header.Set("User-Agent", "Yamby/1 secret-ua")
			r.Header.Set("Cookie", "secret-cookie")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatal("response changed", w.Code)
			}
			if tc.status == 307 && (w.Body.String() != "unchanged" || !strings.Contains(w.Header().Get("Location"), "secret-location")) {
				t.Fatal("passthrough changed")
			}
			debug := make([]service.GenerationLog, 0, 2)
			entries := logs.Snapshot()
			for _, entry := range entries[:len(entries)-before] {
				if entry.Details != nil && entry.Details.RequestHeaders != "" {
					debug = append(debug, entry)
				}
				raw, _ := json.Marshal(entry)
				for _, secret := range []string{"secret-signature", "secret-token", "secret-password", "secret-id", "secret-cookie", "secret-location"} {
					if strings.Contains(string(raw), secret) {
						t.Fatal("debug leaked secret", secret)
					}
				}
			}
			if enabled && tc.status != 307 {
				if len(debug) != 1 {
					t.Fatal("missing request/response logs", len(debug))
				}
				all := debug[0].Message + debug[0].Details.Steps
				if !strings.Contains(all, tc.route) || !strings.Contains(all, "yamby") || !strings.Contains(all, fmt.Sprintf("HTTP %d", tc.status)) {
					t.Fatal("missing debug details", all)
				}
				if !strings.Contains(debug[0].Details.RequestHeaders, "Yamby/1 secret-ua") {
					t.Fatal("raw UA missing")
				}
			} else if len(debug) != 0 {
				t.Fatal("debug switch ignored")
			}
		}
	}
}

func TestProxyDebugPreservesStreamingAndUpgrade(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/socket" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: first\n\n")
			_ = http.NewResponseController(w).Flush()
			_, _ = io.WriteString(w, "data: second\n\n")
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		if err := rw.Flush(); err != nil {
			return
		}
		data := make([]byte, 4)
		if _, err := io.ReadFull(rw, data); err == nil {
			_, _ = conn.Write(data)
		}
	}))
	defer upstream.Close()
	h := NewEmbyProxyHandler(service.EmbyProxyConfig{URL: upstream.URL, Debug: true}, nil, NewShareAPI(func() string { return "" }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/events", nil))
	if !rec.Flushed || rec.Code != 200 || rec.Body.String() != "data: first\n\ndata: second\n\n" {
		t.Fatal("streaming changed")
	}
	proxy := httptest.NewServer(h)
	defer proxy.Close()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(proxy.URL, "http://"), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = io.WriteString(conn, "GET /socket HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 101 {
		t.Fatal("upgrade failed", resp.StatusCode)
	}
	_, _ = io.WriteString(conn, "ping")
	echo := make([]byte, 4)
	if _, err := io.ReadFull(reader, echo); err != nil || string(echo) != "ping" {
		t.Fatal("upgrade data failed", err)
	}
}
