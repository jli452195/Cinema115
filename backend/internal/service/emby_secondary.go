package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type SecondaryEmbyOption struct {
	ServerID string `json:"serverId"`
	Name     string `json:"name"`
}

type SecondaryEmbyView struct {
	model.SecondaryEmby
	HasAPIKey    bool   `json:"hasApiKey"`
	Listening    bool   `json:"listening"`
	Error        string `json:"error"`
	BindingCount int    `json:"bindingCount"`
}

type SecondaryEmbyInput struct {
	Name                   *string `json:"name"`
	URL                    *string `json:"url"`
	APIKey                 string  `json:"apiKey"`
	ProxyEnabled           *bool   `json:"proxyEnabled"`
	ProxyPort              *int    `json:"proxyPort"`
	AllowDownload          *bool   `json:"allowDownload"`
	Debug                  *bool   `json:"debug"`
	DirectLinkCacheMinutes *int    `json:"directLinkCacheMinutes"`
	DefaultSource          *string `json:"defaultSource"`
	RefreshAfterOrganize   *bool   `json:"refreshAfterOrganize"`
	RefreshPathMappings    *string `json:"refreshPathMappings"`
}

type secondaryInstance struct {
	model.SecondaryEmby
	route   string
	apiKey  string
	proxy   *EmbyProxy
	refresh *EmbyService
	cancel  context.CancelFunc
}

func (x *secondaryInstance) config() EmbyConfig {
	return EmbyConfig{ServerID: x.ServerID, ServerName: x.ServerName, URL: x.URL, APIKey: x.apiKey, RefreshAfterOrganize: x.RefreshAfterOrganize, RefreshPathMappings: x.RefreshPathMappings}
}

// 每次修改发布新的配置快照。目录锁内不等待网络、监听退出或成员锁。
type SecondaryEmbyService struct {
	ctx     context.Context
	members *MemberPlaybackService
	main    *EmbyProxy
	port    int
	mu      sync.RWMutex
	servers map[string]*secondaryInstance
	closed  bool
	wg      sync.WaitGroup
}

var errSecondaryMissing = errors.New("副 Emby 不存在或配置已变化，请刷新重试")

func (s *SecondaryEmbyService) instances() []*secondaryInstance {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*secondaryInstance, 0, len(s.servers))
	for _, x := range s.servers {
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b *secondaryInstance) int {
		if a.CreatedAt != b.CreatedAt {
			return cmp.Compare(a.CreatedAt, b.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *SecondaryEmbyService) byServer(server string) *secondaryInstance {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, x := range s.servers {
		if x.ServerID == server {
			return x
		}
	}
	return nil
}
func (s *SecondaryEmbyService) byRoute(route string) *secondaryInstance {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, x := range s.servers {
		if x.route == route && x.ProxyEnabled && x.apiKey != "" {
			return x
		}
	}
	return nil
}

func (s *SecondaryEmbyService) get(id string) *secondaryInstance {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.servers[id]
}

func (s *SecondaryEmbyService) List() []SecondaryEmbyView {
	counts := make(map[string]int)
	for _, b := range s.members.bindingList() {
		counts[b.ServerID]++
	}
	out := []SecondaryEmbyView{}
	for _, x := range s.instances() {
		status := x.proxy.Status()
		out = append(out, SecondaryEmbyView{SecondaryEmby: x.SecondaryEmby, HasAPIKey: x.apiKey != "", Listening: status.Listening, Error: status.Error, BindingCount: counts[x.ServerID]})
	}
	return out
}

// 认证附加数据约束密文只能在本条副服配置使用。
func secondaryAAD(c model.SecondaryEmby) []byte {
	return []byte("emby-secondary\x00" + c.ID + "\x00" + c.ServerID + "\x00" + c.URL)
}

func (s *SecondaryEmbyService) seal(x *secondaryInstance) (storage.SecondaryEmbyRecord, error) {
	a := s.members.emby.secrets.aead
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return storage.SecondaryEmbyRecord{}, err
	}
	return storage.SecondaryEmbyRecord{SecondaryEmby: x.SecondaryEmby, Secret: a.Seal(nonce, nonce, []byte(x.apiKey), secondaryAAD(x.SecondaryEmby))}, nil
}

func (s *SecondaryEmbyService) verify(ctx context.Context, old *secondaryInstance, address, key string) (emby.Server, string, string, error) {
	var empty emby.Server
	address, err := emby.NormalizeURL(address)
	if err != nil {
		return empty, "", "", err
	}
	key = strings.TrimSpace(key)
	if key == "" && old != nil {
		if address != old.URL {
			return empty, "", "", errors.New("更换副 Emby 地址时请重新填写 API Key")
		}
		key = old.apiKey
	}
	if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return empty, "", "", errors.New("请输入有效的副 Emby API 密钥")
	}
	info, err := emby.New(address, key).Info(ctx)
	if err != nil || strings.TrimSpace(info.ID) == "" {
		return empty, "", "", errors.New("无法验证副 Emby，请检查地址、密钥和网络")
	}
	if old != nil && old.ServerID != info.ID {
		return empty, "", "", errors.New("目标地址属于另一台 Emby 服务器，请删除旧副服后重新添加")
	}
	if info.ID == s.members.emby.snapshot().ServerID {
		return empty, "", "", errors.New("副 Emby 不能与主 Emby 重复")
	}
	if x := s.byServer(info.ID); x != nil && x != old {
		return empty, "", "", errors.New("该副 Emby 已存在")
	}
	return info, address, key, nil
}

func (s *SecondaryEmbyService) Test(ctx context.Context, id, address, key string) (emby.Server, error) {
	old := s.get(id)
	if id != "" && old == nil {
		return emby.Server{}, errSecondaryMissing
	}
	info, _, _, err := s.verify(ctx, old, address, key)
	return info, err
}

func (s *SecondaryEmbyService) Save(ctx context.Context, id string, in SecondaryEmbyInput) (string, error) {
	old := s.get(id)
	now := time.Now().UnixMilli()
	var x secondaryInstance
	if old == nil {
		if id != "" {
			return "", errSecondaryMissing
		}
		var v [16]byte
		if _, err := rand.Read(v[:]); err != nil {
			return "", err
		}
		x.ID = hex.EncodeToString(v[:])
		x.CreatedAt = now
		x.DefaultSource = "primary"
		x.DirectLinkCacheMinutes = 9
		x.proxy = s.newProxy()
	} else {
		x = *old
	}
	x.UpdatedAt = max(now, x.UpdatedAt+1)
	if in.Name != nil {
		x.Name = strings.TrimSpace(*in.Name)
	}
	if in.URL != nil {
		x.URL = *in.URL
	}
	if in.ProxyPort != nil {
		x.ProxyPort = *in.ProxyPort
	}
	if in.ProxyEnabled != nil {
		x.ProxyEnabled = *in.ProxyEnabled
	}
	if in.AllowDownload != nil {
		x.AllowDownload = *in.AllowDownload
	}
	// 兼容旧请求和存储字段，副服不再保存单独的调试开关。
	x.Debug = false
	if in.DirectLinkCacheMinutes != nil {
		x.DirectLinkCacheMinutes = *in.DirectLinkCacheMinutes
	}
	if in.DefaultSource != nil {
		x.DefaultSource = *in.DefaultSource
	}
	if in.RefreshAfterOrganize != nil {
		x.RefreshAfterOrganize = *in.RefreshAfterOrganize
	}
	if in.RefreshPathMappings != nil {
		x.RefreshPathMappings = strings.TrimSpace(*in.RefreshPathMappings)
	}
	if x.Name == "" || len(x.Name) > 256 {
		return "", errors.New("请填写副 Emby 别名")
	}
	if x.DefaultSource != "primary" && x.DefaultSource != "assigned" && x.DefaultSource != "deny" {
		return "", errors.New("副 Emby 默认播放来源无效")
	}
	// 即使暂时关闭刷新，也不能保存非空的无效映射。
	if x.RefreshPathMappings != "" {
		if _, err := parseEmbyRefreshMappings(x.RefreshPathMappings); err != nil {
			return "", fmt.Errorf("副 Emby 刷新路径映射无效：%w", err)
		}
	}
	if old == nil || x.apiKey == "" || x.URL != old.URL || strings.TrimSpace(in.APIKey) != "" {
		info, address, key, err := s.verify(ctx, old, x.URL, in.APIKey)
		if err != nil {
			return "", err
		}
		x.URL, x.apiKey, x.ServerID, x.ServerName = address, key, info.ID, info.Name
	}
	// 上游核验不占用成员写锁，入锁后复核配置代次和所有唯一约束。
	m := s.members
	if err := m.lockCreation(ctx); err != nil {
		return "", err
	}
	defer m.unlock()
	if s.get(x.ID) != old {
		return "", errSecondaryMissing
	}
	if old == nil && len(s.instances()) >= 10 {
		return "", errors.New("最多配置 10 个副 Emby")
	}
	if other := s.byServer(x.ServerID); other != nil && other != old {
		return "", errors.New("该副 Emby 已存在")
	}
	if err := s.checkPort(&x); err != nil {
		return "", err
	}
	record, err := s.seal(&x)
	if err != nil {
		return "", err
	}
	err = x.proxy.apply(ctx, x.proxyConfig(), func(ctx context.Context, _ string) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.emby.mu.RLock()
		defer m.emby.mu.RUnlock()
		if m.emby.config.ServerID == x.ServerID {
			return errors.New("副 Emby 不能与主 Emby 重复")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return errSecondaryMissing
		}
		if err := m.db.SaveSecondaryServer(ctx, record); err != nil {
			return err
		}
		for k, b := range m.bindings {
			if b.ServerID == x.ServerID {
				b.EmbyURL, b.LoginAllowed = x.URL, false
				m.bindings[k] = b
			}
		}
		s.publish(&x)
		return nil
	})
	if err != nil {
		return "", err
	}
	return x.ID, nil
}

type SecondaryEmbyUser struct {
	LibraryAccess       *model.EmbyLibraryAccess `json:"libraryAccess,omitempty"`
	EmbyUserID          string                   `json:"embyUserId"`
	EmbyName            string                   `json:"embyName"`
	Administrator       bool                     `json:"administrator"`
	Disabled            bool                     `json:"disabled"`
	BoundToMemberID     string                   `json:"boundToMemberId"`
	BoundToMemberName   string                   `json:"boundToMemberName"`
	BindableAsSecondary bool                     `json:"bindableAsSecondary"`
}

func (s *SecondaryEmbyService) Users(ctx context.Context, id string) (model.SecondaryEmby, []SecondaryEmbyUser, error) {
	x := s.get(id)
	if x == nil || x.apiKey == "" {
		return model.SecondaryEmby{}, nil, errSecondaryMissing
	}
	client := emby.New(x.URL, x.apiKey)
	users, err := client.Users(ctx)
	if err != nil || s.get(id) != x {
		return model.SecondaryEmby{}, nil, fmt.Errorf("无法获取副 Emby 用户列表")
	}
	libCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	libs := readMemberLibraries(libCtx, client)
	cancel()
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = embyProfileID(x.ServerID, u.ID)
	}
	m := s.members
	constraints, err := m.db.SecondaryBindingConstraints(ctx, x.ServerID, ids)
	if err != nil {
		return model.SecondaryEmby{}, nil, err
	}

	// 关联、删除围栏及主成员名称同一次读取，列表构建中不逐用户查库或加锁。
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s.get(id) != x {
		return model.SecondaryEmby{}, nil, errSecondaryMissing
	}
	owners := make(map[string]bool, len(m.bindings))
	for _, b := range m.bindings {
		owners[b.MemberID] = true
	}
	out := make([]SecondaryEmbyUser, 0, len(users))
	for i, u := range users {
		uid := ids[i]
		b := m.bindings[uid]
		r := constraints.Archived[uid]
		r.UserID, r.EmbyID, r.EmbyName, r.Provisioned = uid, u.ID, u.Name, true
		eligible := u.ID != "" && !u.Policy.IsDisabled && !m.deleting[uid] && r.Source != "assigned" && bindingBlockReason(r, constraints, b.MemberID != "", owners[uid]) == ""
		out = append(out, SecondaryEmbyUser{
			EmbyUserID: u.ID, EmbyName: u.Name, Administrator: u.Policy.IsAdministrator, Disabled: u.Policy.IsDisabled,
			BoundToMemberID: b.MemberID, BoundToMemberName: m.records[b.MemberID].EmbyName,
			BindableAsSecondary: eligible, LibraryAccess: libs.userAccess(u),
		})
	}
	return x.SecondaryEmby, out, nil
}
func (s *SecondaryEmbyService) ClearDirectLinks(id string) error {
	x := s.get(id)
	if x == nil {
		return errSecondaryMissing
	}
	x.proxy.ClearDirectLinks("")
	return nil
}
