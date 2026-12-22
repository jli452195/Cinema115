package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"strm115/backend/internal/client/nanshare"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/client/tgtodrive"
)

type TgtoDriveConflict string

func (e TgtoDriveConflict) Error() string { return string(e) }

const staleTgtoDriveSearch TgtoDriveConflict = "搜索结果已失效，请重新搜索"

type TgtoDriveConfigInput struct {
	BaseURL   string `json:"baseUrl"`
	AuthMode  string `json:"authMode"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Token     string `json:"token"`
	AutoLogin bool   `json:"autoLogin"`
}

type TgtoDriveView struct {
	Configured bool   `json:"configured"`
	AuthMode   string `json:"authMode"`
	AutoLogin  bool   `json:"autoLogin"`
	BaseURL    string `json:"baseUrl"`
	Username   string `json:"username"`
	HasToken   bool   `json:"hasToken"`
	CheckedAt  string `json:"checkedAt"`
	Session    struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	} `json:"session"`
	RE0 struct {
		OK             bool   `json:"ok"`
		Message        string `json:"message"`
		Nickname       string `json:"nickname"`
		Username       string `json:"username"`
		Points         *int   `json:"points,omitempty"`
		CheckedInToday bool   `json:"checkedInToday"`
	} `json:"re0"`
}

type tgtoDriveDocument struct {
	View                             TgtoDriveView
	Password, Token, Cookie, RE0User string
}

func (d tgtoDriveDocument) client() *tgtodrive.Client {
	return tgtodrive.New(d.View.BaseURL, d.Token, d.Cookie)
}

type TgtoDriveLink struct {
	ShareURL   string    `json:"shareUrl"`
	UnlockedAt time.Time `json:"unlockedAt"`
}

type TgtoDriveSearchView struct {
	ID        string                   `json:"id"`
	Items     []nanshare.Resource      `json:"items"`
	Links     map[string]TgtoDriveLink `json:"links"`
	RE0Points *int                     `json:"re0Points"`
	ExpiresAt time.Time                `json:"expiresAt"`
}

type tgtoDriveSearch struct {
	kind     string
	tmdbID   int64
	view     TgtoDriveSearchView
	attempts map[string]bool
}

type TgtoDriveUnlockInput struct {
	SearchID       string `json:"searchId"`
	Slug           string `json:"slug"`
	RequestID      string `json:"requestId"`
	ExpectedPoints *int   `json:"expectedPoints"`
	ConfirmPaid    bool   `json:"confirmPaid"`
}

type TgtoDriveUnlockView struct {
	TgtoDriveLink
	Slug   string `json:"slug"`
	Cached bool   `json:"cached"`
}

type TgtoDriveService struct {
	store *SessionStore
	// 解锁全程持读锁，配置和账号切换不能跨越一次扣分操作。
	mu       sync.RWMutex
	doc      tgtoDriveDocument
	version  uint64
	cacheMu  sync.Mutex
	searches map[string]*tgtoDriveSearch
	links    map[string]TgtoDriveLink
	unlocks  singleflight.Group
}

func NewTgtoDriveService(store *SessionStore) (*TgtoDriveService, error) {
	s := &TgtoDriveService{store: store, searches: make(map[string]*tgtoDriveSearch), links: make(map[string]TgtoDriveLink)}
	s.doc.View.AuthMode = "password"
	if data := store.Value(); data != "" && json.Unmarshal([]byte(data), &s.doc) != nil {
		return nil, errors.New("TgtoDrive 配置文件损坏")
	}
	return s, nil
}

func (s *TgtoDriveService) View() TgtoDriveView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.doc.View
}

// 调用时持有配置写锁，搜索与解锁缓存仅属于当前配置和 RE0 账号。
func (s *TgtoDriveService) save(d tgtoDriveDocument, changed bool) (TgtoDriveView, error) {
	var value string
	if d.View.Configured {
		data, err := json.Marshal(d)
		if err != nil {
			return TgtoDriveView{}, err
		}
		value = string(data)
	}
	if err := s.store.Save(value); err != nil {
		return TgtoDriveView{}, err
	}
	if changed || s.doc.RE0User != d.RE0User || s.doc.View.RE0.OK != d.View.RE0.OK {
		s.version++
		clear(s.searches)
		clear(s.links)
	}
	s.doc = d
	return d.View, nil
}

func (s *TgtoDriveService) Clear() (TgtoDriveView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(tgtoDriveDocument{View: TgtoDriveView{AuthMode: "password"}}, true)
}

func (s *TgtoDriveService) Configure(ctx context.Context, in TgtoDriveConfigInput) (TgtoDriveView, error) {
	base, err := tgtodrive.NormalizeBaseURL(in.BaseURL)
	if err != nil {
		return TgtoDriveView{}, err
	}
	if in.AuthMode == "" {
		in.AuthMode = "password"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := TgtoDriveView{Configured: true, BaseURL: base, AuthMode: in.AuthMode, Username: strings.TrimSpace(in.Username)}
	old := s.doc.View
	same := old.Configured && old.BaseURL == base && old.AuthMode == v.AuthMode && old.Username == v.Username
	d := tgtoDriveDocument{}
	switch v.AuthMode {
	case "password":
		d.Password = in.Password
		if d.Password == "" && same {
			d.Password = s.doc.Password
		}
		if v.Username == "" || d.Password == "" {
			return TgtoDriveView{}, tgtodrive.ErrInput
		}
		v.AutoLogin = in.AutoLogin
	case "token":
		d.Token = in.Token
		if d.Token == "" && same {
			d.Token = s.doc.Token
		}
		if d.Token == "" || strings.ContainsAny(d.Token, " \r\n\t\x00") {
			return TgtoDriveView{}, tgtodrive.ErrInput
		}
		v.HasToken = true
	default:
		return TgtoDriveView{}, tgtodrive.ErrInput
	}
	d.View = v
	return s.check(ctx, d, true, v.AuthMode == "password")
}

func (s *TgtoDriveService) check(ctx context.Context, d tgtoDriveDocument, changed, login bool) (TgtoDriveView, error) {
	v := &d.View
	if !v.Configured {
		return TgtoDriveView{}, tgtodrive.ErrInput
	}
	client := d.client()
	if login {
		cookie, err := client.Login(ctx, v.Username, d.Password)
		if err != nil {
			return TgtoDriveView{}, err
		}
		d.Cookie = cookie
	}
	status, err := client.Status(ctx)
	if errors.Is(err, tgtodrive.ErrUnauthorized) && !login && v.AuthMode == "password" && v.AutoLogin {
		return s.check(ctx, d, changed, true)
	}
	if err != nil {
		return TgtoDriveView{}, err
	}
	v.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	v.Session.OK, v.Session.Message = true, "会话有效"
	available := status.Available == nil || *status.Available
	v.RE0.OK = status.Authorized && available
	switch {
	case !status.Authorized:
		v.RE0.Message = "未授权"
	case !available:
		v.RE0.Message = "状态不可用"
	default:
		v.RE0.Message = "已授权"
	}
	u := status.User
	d.RE0User = u.ID.String()
	if d.RE0User == "" {
		d.RE0User = u.Username
	}
	v.RE0.Username, v.RE0.Nickname, v.RE0.Points, v.RE0.CheckedInToday = u.Username, u.Nickname, u.Points, u.CheckedInToday
	return s.save(d, changed)
}

func (s *TgtoDriveService) Verify(ctx context.Context) (TgtoDriveView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(ctx, s.doc, false, false)
}

func (s *TgtoDriveService) SearchTest(ctx context.Context, in tgtodrive.SearchInput) ([]nanshare.Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.doc.View.Configured {
		return nil, tgtodrive.ErrInput
	}
	return s.doc.client().Search(ctx, in)
}

func (s *TgtoDriveService) renew(ctx context.Context, version uint64, cookie string) (tgtoDriveDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.version != version {
		return tgtoDriveDocument{}, staleTgtoDriveSearch
	}
	if s.doc.Cookie == cookie {
		if _, err := s.check(ctx, s.doc, false, true); err != nil {
			return tgtoDriveDocument{}, err
		}
		if s.version != version {
			return tgtoDriveDocument{}, staleTgtoDriveSearch
		}
	}
	return s.doc, nil
}

func (s *TgtoDriveService) searchView(view TgtoDriveSearchView) TgtoDriveSearchView {
	view.Links = make(map[string]TgtoDriveLink)
	view.RE0Points = s.doc.View.RE0.Points
	for _, item := range view.Items {
		if link, ok := s.links[item.Slug]; ok {
			view.Links[item.Slug] = link
		}
	}
	return view
}

func (s *TgtoDriveService) Search(ctx context.Context, in tgtodrive.SearchInput) (TgtoDriveSearchView, error) {
	s.mu.RLock()
	doc, version := s.doc, s.version
	s.cacheMu.Lock()
	var hit TgtoDriveSearchView
	for id, cached := range s.searches {
		if time.Now().After(cached.view.ExpiresAt) {
			delete(s.searches, id)
		} else if !in.Refresh && cached.kind == in.Kind && cached.tmdbID == in.TMDBID {
			hit = s.searchView(cached.view)
		}
	}
	s.cacheMu.Unlock()
	s.mu.RUnlock()
	if hit.ID != "" {
		return hit, nil
	}
	if !doc.View.Configured {
		return TgtoDriveSearchView{}, tgtodrive.ErrInput
	}
	items, err := doc.client().Search(ctx, in)
	if errors.Is(err, tgtodrive.ErrUnauthorized) && doc.View.AuthMode == "password" && doc.View.AutoLogin {
		doc, err = s.renew(ctx, version, doc.Cookie)
		if err == nil {
			items, err = doc.client().Search(ctx, in)
		}
	}
	if err != nil {
		return TgtoDriveSearchView{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return TgtoDriveSearchView{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if version != s.version {
		return TgtoDriveSearchView{}, staleTgtoDriveSearch
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	for key, old := range s.searches {
		if old.kind == in.Kind && old.tmdbID == in.TMDBID {
			if !in.Refresh {
				return s.searchView(old.view), nil
			}
			delete(s.searches, key)
		}
	}
	view := TgtoDriveSearchView{ID: hex.EncodeToString(id[:]), Items: items, ExpiresAt: time.Now().UTC().Add(15 * time.Minute)}
	s.searches[view.ID] = &tgtoDriveSearch{kind: in.Kind, tmdbID: in.TMDBID, view: view, attempts: make(map[string]bool)}
	return s.searchView(view), nil
}

func (search *tgtoDriveSearch) item(slug string) *nanshare.Resource {
	if search == nil || !time.Now().Before(search.view.ExpiresAt) {
		return nil
	}
	for i := range search.view.Items {
		if search.view.Items[i].Slug == slug {
			return &search.view.Items[i]
		}
	}
	return nil
}

func (s *TgtoDriveService) Unlock(ctx context.Context, in TgtoDriveUnlockInput) (TgtoDriveUnlockView, error) {
	if in.Slug == "" || strings.TrimSpace(in.RequestID) == "" || (in.ExpectedPoints != nil && *in.ExpectedPoints < 0) {
		return TgtoDriveUnlockView{}, tgtodrive.ErrInput
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.cacheMu.Lock()
	search := s.searches[in.SearchID]
	item := search.item(in.Slug)
	if item == nil {
		s.cacheMu.Unlock()
		return TgtoDriveUnlockView{}, staleTgtoDriveSearch
	}
	link, ok := s.links[in.Slug]
	s.cacheMu.Unlock()
	if ok {
		return TgtoDriveUnlockView{TgtoDriveLink: link, Slug: in.Slug, Cached: true}, nil
	}
	unknownPoints := !item.Unlocked && item.Points == nil
	paid := !item.Unlocked && item.Points != nil && *item.Points > 0
	needsConfirm := unknownPoints || paid
	if paid && (!in.ConfirmPaid || in.ExpectedPoints == nil || *in.ExpectedPoints != *item.Points) {
		return TgtoDriveUnlockView{}, TgtoDriveConflict("解锁所需积分未确认或已变化，请确认后再试")
	}
	if unknownPoints && (!in.ConfirmPaid || in.ExpectedPoints != nil) {
		return TgtoDriveUnlockView{}, TgtoDriveConflict("解锁所需积分未知，请确认后再试")
	}
	result, err, _ := s.unlocks.Do(in.Slug, func() (any, error) {
		s.cacheMu.Lock()
		if s.searches[in.SearchID] != search || !time.Now().Before(search.view.ExpiresAt) {
			s.cacheMu.Unlock()
			return nil, staleTgtoDriveSearch
		}
		if link, ok := s.links[in.Slug]; ok {
			s.cacheMu.Unlock()
			return TgtoDriveUnlockView{TgtoDriveLink: link, Slug: in.Slug, Cached: true}, nil
		}
		if needsConfirm && search.attempts["paid:"+in.Slug] {
			s.cacheMu.Unlock()
			return nil, TgtoDriveConflict("该资源已发起过解锁，请刷新搜索确认解锁状态")
		}
		if search.attempts["req:"+in.RequestID] {
			s.cacheMu.Unlock()
			return nil, TgtoDriveConflict("解锁请求已提交或搜索已失效，请刷新后核对")
		}
		// 上游失败时也可能已扣分，同一搜索中需要确认解锁的资源不能换请求编号重试。
		search.attempts["req:"+in.RequestID] = true
		if needsConfirm {
			search.attempts["paid:"+in.Slug] = true
		}
		s.cacheMu.Unlock()
		raw, err := s.doc.client().CopyLink(ctx, in.Slug)
		if err != nil {
			return nil, err
		}
		share, err := p115.ParseShareURL(raw)
		if err != nil {
			return nil, tgtodrive.ErrUpstream
		}
		link := TgtoDriveLink{ShareURL: share.URL, UnlockedAt: time.Now().UTC()}
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		if len(s.links) >= 500 {
			var oldest string
			for slug, cached := range s.links {
				if oldest == "" || cached.UnlockedAt.Before(s.links[oldest].UnlockedAt) {
					oldest = slug
				}
			}
			delete(s.links, oldest)
		}
		s.links[in.Slug] = link
		return TgtoDriveUnlockView{TgtoDriveLink: link, Slug: in.Slug}, nil
	})
	if err != nil {
		return TgtoDriveUnlockView{}, err
	}
	return result.(TgtoDriveUnlockView), nil
}
