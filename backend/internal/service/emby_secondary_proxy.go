package service

import (
	"context"
	"errors"
	"fmt"

	"strm115/backend/internal/model"
)

// 内部路由标识与真实上游地址分离，删除后重建也不能继承旧登录摘要。
func (c EmbyProxyConfig) PlaybackServer() string {
	if c.SecondaryID == "" {
		return c.URL
	}
	return "secondary:" + DirectLinkKey(c.SecondaryID, c.ServerID, c.URL)
}

func (x *secondaryInstance) proxyConfig() EmbyProxyConfig {
	// 旧记录的独立调试值不参与请求，副服只读取主服共享的日志开关。
	return EmbyProxyConfig{SecondaryID: x.ID, ServerID: x.ServerID, URL: x.URL, Enabled: x.ProxyEnabled, Port: x.ProxyPort, Debug: false, DirectLinkCacheMinutes: x.DirectLinkCacheMinutes}
}
func (s *SecondaryEmbyService) newProxy() *EmbyProxy {
	return &EmbyProxy{ctx: s.ctx, accounts: s.main.accounts, factory: s.main.factory, Logs: s.main.Logs}
}

func (s *SecondaryEmbyService) portUsed(port int, except string) bool {
	for _, x := range s.instances() {
		if x.ID != except && port == x.ProxyPort {
			return true
		}
	}
	return false
}

func (s *SecondaryEmbyService) checkPort(x *secondaryInstance) error {
	if _, err := normalizeEmbyProxy(x.proxyConfig()); err != nil {
		return err
	}
	if x.ProxyPort == s.port || x.ProxyPort == s.main.Status().Config.Port || s.portUsed(x.ProxyPort, x.ID) {
		return errors.New("副 Emby 端口与主服务或其他反代冲突")
	}
	return nil
}

func NewSecondaryEmbyService(ctx context.Context, m *MemberPlaybackService, main *EmbyProxy, port int) (*SecondaryEmbyService, error) {
	s := &SecondaryEmbyService{ctx: ctx, members: m, main: main, port: port, servers: make(map[string]*secondaryInstance)}
	rows, err := m.db.SecondaryServers(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		x := &secondaryInstance{SecondaryEmby: v.SecondaryEmby, proxy: s.newProxy()}
		x.Debug = false
		a := m.emby.secrets.aead
		n := a.NonceSize()
		if len(v.Secret) > n {
			if key, err := a.Open(nil, v.Secret[:n], v.Secret[n:], secondaryAAD(v.SecondaryEmby)); err == nil {
				x.apiKey = string(key)
			}
		}
		s.publish(x)
	}
	m.emby.secondaries.Store(s)
	main.secondaries = s
	for _, x := range s.instances() {
		// 单个端口被占用或密钥异常只影响该实例，保留原配置供管理端修复。
		err := s.checkPort(x)
		if x.apiKey == "" || x.ServerID == m.emby.snapshot().ServerID {
			err = errors.New("副 Emby 密钥不可用或服务器编号冲突")
		}
		if err == nil && x.ProxyEnabled {
			err = x.proxy.apply(ctx, x.proxyConfig(), nil)
		}
		if err != nil {
			x.proxy.mu.Lock()
			x.proxy.lastError = err.Error()
			x.proxy.mu.Unlock()
		}
	}
	return s, nil
}

// 每台服务器单独合并刷新请求，保留已排队的路径及当时的目标凭据。
func (s *SecondaryEmbyService) publish(x *secondaryInstance) {
	x.route = x.proxyConfig().PlaybackServer()
	if x.refresh == nil {
		ctx, cancel := context.WithCancel(s.ctx)
		x.cancel = cancel
		x.refresh = &EmbyService{config: x.config(), refreshWake: make(chan struct{}, 1), Logs: s.members.emby.Logs}
		s.wg.Add(1)
		go func() { defer s.wg.Done(); x.refresh.RunMediaRefresh(ctx) }()
	} else {
		x.refresh.mu.Lock()
		x.refresh.config = x.config()
		x.refresh.mu.Unlock()
	}
	s.servers[x.ID] = x
}

func (s *SecondaryEmbyService) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	for _, x := range s.instances() {
		x.cancel()
		x.proxy.Close()
	}
	s.wg.Wait()
}

func (s *SecondaryEmbyService) Delete(ctx context.Context, id string) error {
	if err := s.members.lockCreation(ctx); err != nil {
		return err
	}
	x := s.get(id)
	if x == nil {
		s.members.unlock()
		return errSecondaryMissing
	}
	err := s.retire(ctx, x)
	s.members.unlock()
	if err != nil {
		return fmt.Errorf("删除副 Emby 失败: %w", err)
	}
	x.cancel()
	x.proxy.Close()
	return nil
}

func (s *SecondaryEmbyService) retire(ctx context.Context, x *secondaryInstance) error {
	m := s.members
	u, p := m.UserPlayback, m.Pool
	u.mu.Lock()
	defer u.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	ud, pd := u.clone(), p.clone()
	for k, l := range ud.Leases {
		if actorServer(l) == x.ServerID {
			delete(ud.Leases, k)
			delete(ud.Stopped, l.EventKey)
		}
	}
	for k, l := range pd.Leases {
		if l.ServerID == x.ServerID {
			delete(pd.Leases, k)
		}
	}
	for k, a := range pd.Assignments {
		if a.StandaloneServerID == x.ServerID {
			delete(pd.Assignments, k)
		}
	}
	if err := m.db.DeleteSecondaryServer(ctx, x.ID, x.ServerID, ud, pd); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.servers, x.ID)
	s.mu.Unlock()
	for k, b := range m.bindings {
		if b.ServerID == x.ServerID {
			delete(m.bindings, k)
		}
	}
	u.doc, p.doc = ud, pd
	return nil
}

// 用户租约按主成员做设备准入，按实际服务器处理观测、心跳与退休。
func actorServer(l model.UserPlaybackLease) string {
	if l.ActorServerID != "" {
		return l.ActorServerID
	}
	return l.ServerID
}
