package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

type EmbyProxyConfig struct {
	SecondaryID            string `json:"-"`
	ServerID               string `json:"-"`
	Enabled                bool   `json:"enabled"`
	Debug                  bool   `json:"debug"`
	KeepDebug              bool   `json:"-"` // 本次写入未指定调试开关，提交时保留最新值。
	DirectLinkCacheMinutes int    `json:"directLinkCacheMinutes"`
	Port                   int    `json:"port"`
	URL                    string `json:"url"`
	AccountID              string `json:"accountId"`
}

type EmbyProxyStatus struct {
	Config    EmbyProxyConfig `json:"config"`
	Listening bool            `json:"listening"`
	Error     string          `json:"error"`
}

type directLinkCacheHandler interface {
	DirectLinkStatus() DirectLinkCacheStatus
	ClearDirectLinks(string)
}

func (s *EmbyProxy) DirectLinkStatus() DirectLinkCacheStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.handler.(directLinkCacheHandler); ok {
		return h.DirectLinkStatus()
	}
	return DirectLinkCacheStatus{Entries: []DirectLinkCacheEntry{}}
}
func (s *EmbyProxy) ClearDirectLinks(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.handler.(directLinkCacheHandler); ok {
		h.ClearDirectLinks(id)
	}
}

type embyProxyLifecycleKey struct{}

// EmbyProxyStopping 区分监听关闭与单个 HTTP 请求取消。
func EmbyProxyStopping(ctx context.Context) bool {
	lifecycle, ok := ctx.Value(embyProxyLifecycleKey{}).(context.Context)
	return ok && lifecycle.Err() != nil
}

type embyProxyConfigStore interface {
	EmbyProxyConfig(context.Context) (string, error)
	SaveEmbyProxyConfig(context.Context, string, *model.MemberPlaybackSettings) error
}

// EmbyProxy 管理独立监听，绑定或保存失败时保留正在运行的监听。
type EmbyProxy struct {
	secondaries  *SecondaryEmbyService
	Logs         *EmbyProxyLogs
	mu           sync.Mutex
	store        embyProxyConfigStore
	accounts     *P115Accounts
	factory      func(EmbyProxyConfig) http.Handler
	config       EmbyProxyConfig
	handler      http.Handler
	server       *http.Server
	listener     net.Listener
	serverCancel context.CancelFunc
	ctx          context.Context
	closed       bool
	lastError    string
	wg           sync.WaitGroup
}

func NewEmbyProxy(ctx context.Context, store embyProxyConfigStore, legacy func() (string, error), accounts *P115Accounts, factory func(EmbyProxyConfig) http.Handler, logs ...*EmbyProxyLogs) (*EmbyProxy, error) {
	s := &EmbyProxy{store: store, accounts: accounts, factory: factory, ctx: ctx, config: EmbyProxyConfig{Port: 8097, DirectLinkCacheMinutes: 9}}
	if len(logs) > 0 {
		s.Logs = logs[0]
	}
	raw, err := store.EmbyProxyConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Emby 302 配置: %w", err)
	}
	if raw == "" && legacy != nil {
		raw, err = legacy()
		if err != nil {
			return nil, fmt.Errorf("读取旧 Emby 302 配置: %w", err)
		}
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &s.config); err != nil {
			return nil, fmt.Errorf("读取 Emby 302 配置: %w", err)
		}
	}
	s.Logs.SetDebug(s.config.Debug)
	// 启动只恢复监听，绑定失败时可在管理页修复。
	if s.config.Enabled {
		if err := s.apply(ctx, s.config, nil); err != nil {
			s.lastError = err.Error()
		}
	}
	return s, nil
}

func (s *EmbyProxy) Status() EmbyProxyStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.config
	c.AccountID = s.accounts.PrimaryID()
	return EmbyProxyStatus{Config: c, Listening: s.server != nil, Error: s.lastError}
}

// 按实际 TCP 端口比较，含省略的协议默认端口和带前导零的端口。
func embyUpstreamPort(u *url.URL) (int, error) {
	if u.Port() == "" {
		if u.Scheme == "https" {
			return 443, nil
		}
		return 80, nil
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return 0, fmt.Errorf("Emby 上游端口须为 1～65535")
	}
	return int(port), nil
}

var errEmbyProxyLoop = errors.New("Emby 上游端口不能与反代监听端口相同")

func normalizeEmbyProxy(c EmbyProxyConfig) (EmbyProxyConfig, error) {
	if c.DirectLinkCacheMinutes < 0 || c.DirectLinkCacheMinutes > 30 {
		return c, fmt.Errorf("直链缓存时间须为 0～30 分钟，0 表示关闭")
	}
	if c.Port < 1024 || c.Port > 65535 {
		return c, fmt.Errorf("反代端口须为 1024～65535，且不能使用已占用的端口")
	}
	var err error

	if c.Enabled || c.URL != "" {
		c.URL, err = emby.NormalizeURL(c.URL)
		if err != nil {
			return c, err
		}
		u, _ := url.Parse(c.URL)
		// 禁止使用与监听相同的上游端口，避免通过 NAS 别名绕过循环检查。
		port, err := embyUpstreamPort(u)
		if err != nil {
			return c, err
		}
		if port == c.Port {
			return c, errEmbyProxyLoop
		}
	}
	return c, nil
}

func (s *EmbyProxy) Apply(ctx context.Context, input EmbyProxyConfig) error {
	return s.apply(ctx, input, func(ctx context.Context, raw string) error {
		return s.store.SaveEmbyProxyConfig(ctx, raw, nil)
	})
}

// SetDebug 只持久化主反代的调试开关，保留监听、处理器和在途请求。
func (s *EmbyProxy) SetDebug(ctx context.Context, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return fmt.Errorf("反代服务正在退出")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("保存调试日志开关取消: %w", err)
	}
	if s.config.SecondaryID != "" || s.store == nil {
		return fmt.Errorf("请通过主反代设置全局调试日志")
	}
	if s.config.Debug != enabled {
		c := s.config
		c.Debug = enabled
		data, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("编码反代配置: %w", err)
		}
		if err := s.store.SaveEmbyProxyConfig(ctx, string(data), nil); err != nil {
			return fmt.Errorf("保存调试日志开关: %w", err)
		}
		s.config.Debug = enabled
	}
	s.Logs.SetDebug(enabled)
	return nil
}

func (s *EmbyProxy) apply(ctx context.Context, input EmbyProxyConfig, persist func(context.Context, string) error) error {
	c, err := normalizeEmbyProxy(input)
	if err != nil {
		return err
	}
	return s.applyNormalized(ctx, c, persist)
}

func (s *EmbyProxy) applyNormalized(ctx context.Context, c EmbyProxyConfig, persist func(context.Context, string) error) (resultErr error) {
	ctx = s.Logs.Trace(ctx)
	defer func() {
		if resultErr != nil {
			s.Logs.Add(ctx, "ERROR", "反代配置未生效，请检查页面错误提示；原配置与监听保持不变")
		}
	}()
	if s.secondaries != nil && s.secondaries.portUsed(c.Port, "") {
		return fmt.Errorf("端口与已配置的副 Emby 反代冲突")
	}
	// 主账号已删除时仍可停用反代。
	if c.Enabled {
		if err := s.accounts.ValidatePrimary(c.AccountID); err != nil {
			return err
		}
	}
	c.AccountID = s.accounts.PrimaryID()
	s.mu.Lock()
	var previousHandler http.Handler
	defer func() {
		s.mu.Unlock()
		if closer, ok := previousHandler.(interface{ Close() }); ok {
			closer.Close()
		}
	}()
	if s.closed || s.ctx.Err() != nil {
		return fmt.Errorf("反代服务正在退出")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("保存反代配置取消: %w", err)
	}
	if c.KeepDebug {
		// 在写锁内取当前值，避免普通保存或自动迁址覆盖并发完成的调试切换。
		c.Debug, c.KeepDebug = s.config.Debug, false
	}
	var listener net.Listener
	if c.Enabled && (s.server == nil || c.Port != s.config.Port) {
		var err error
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+strconv.Itoa(c.Port))
		if err != nil {
			return fmt.Errorf("无法监听端口 %d，请检查占用或权限: %w", c.Port, err)
		}
	}
	if persist != nil {
		data, err := json.Marshal(c)
		if err == nil {
			err = persist(ctx, string(data))
		}
		if err != nil {
			if listener != nil {
				_ = listener.Close()
			}
			return fmt.Errorf("保存反代配置: %w", err)
		}
	}
	old, oldListener, oldCancel := s.server, s.listener, s.serverCancel
	s.config, s.lastError = c, ""
	if c.SecondaryID == "" {
		s.Logs.SetDebug(c.Debug)
	}
	previousHandler = s.handler
	s.handler = s.factory(c)
	if !c.Enabled {
		s.server = nil
		s.listener = nil
		s.serverCancel = nil
	}
	if listener != nil {
		serverContext, serverCancel := context.WithCancel(s.ctx)
		server := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10, BaseContext: func(net.Listener) context.Context {
			return context.WithValue(serverContext, embyProxyLifecycleKey{}, serverContext)
		}}
		s.server = server
		s.listener = listener
		s.serverCancel = serverCancel
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer serverCancel()
			err := server.Serve(listener)
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.server == server {
				s.server = nil
				s.listener = nil
				s.serverCancel = nil
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					s.lastError = "反代监听已停止，请重新保存配置"
					s.Logs.Add(s.ctx, "ERROR", s.lastError)
				}
			}
		}()
	}
	if old != nil && old != s.server {
		// 返回前释放端口，旧请求可继续异步退出。
		if oldListener != nil {
			_ = oldListener.Close()
		}
		s.wg.Add(1)
		go func() { defer s.wg.Done(); stopEmbyProxy(old, oldCancel) }()
	}
	if c.Enabled {
		s.Logs.Add(ctx, "INFO", fmt.Sprintf("反代配置生效，监听端口 %d", c.Port))
	} else {
		s.Logs.Add(ctx, "INFO", "反代已停用")
	}
	return nil
}

func (s *EmbyProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h, enabled := s.handler, s.config.Enabled && !s.closed
	s.mu.Unlock()
	if h == nil || !enabled {
		http.Error(w, "Emby 302 已停用", http.StatusServiceUnavailable)
		return
	}
	h.ServeHTTP(w, r)
}

func stopEmbyProxy(server *http.Server, cancelRequests context.CancelFunc) {
	// 通过请求上下文同时终止 WebSocket 升级后的连接。
	if cancelRequests != nil {
		cancelRequests()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
	}
}

func (s *EmbyProxy) Close() {
	s.mu.Lock()
	s.closed = true
	server := s.server
	listener := s.listener
	cancelRequests := s.serverCancel
	handler := s.handler
	s.server = nil
	s.listener = nil
	s.serverCancel = nil
	s.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	if closer, ok := handler.(interface{ Close() }); ok {
		closer.Close()
	}
	if server != nil {
		stopEmbyProxy(server, cancelRequests)
	}
	s.wg.Wait()
}
