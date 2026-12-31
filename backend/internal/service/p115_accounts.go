package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"
	"strm115/backend/internal/model"
)

var ErrAccountMissing = errors.New("账号配置不存在，请刷新页面")
var ErrAccountChanged = errors.New("账号配置已发生变化，请刷新后重试")
var ErrAccountInput = errors.New("账号配置无效")

type P115Account struct {
	RecycleClean       P115RecycleClean `json:"recycleClean,omitempty"`
	CredentialRevision uint64           `json:"credentialRevision,omitempty"`
	// 清除凭据或更换身份时推进，防止重新登录同一 UID 后恢复旧中转授权。
	RelayEpoch        uint64            `json:"relayEpoch,omitempty"`
	Summary           model.P115Summary `json:"summary"`
	LoginClient       string            `json:"loginClient,omitempty"`
	OwnerUserID       string            `json:"ownerUserId"`
	Ownership         string            `json:"ownership"`
	Primary           bool              `json:"primary"`
	UID               string            `json:"uid"`
	PlaybackParentCID string            `json:"playbackParentCid"`
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Cookie            string            `json:"cookie"`
	Revision          uint64            `json:"revision"`
}

// 旧配置沿用原版本。管理编辑始终推进版本，改名时保留运行中任务绑定的凭据版本。
func (a P115Account) credentialRevision() uint64 {
	if a.CredentialRevision != 0 {
		return a.CredentialRevision
	}
	return a.Revision
}

func (a *P115Account) advanceRevision(credentialsChanged bool) {
	a.CredentialRevision = a.credentialRevision()
	a.Revision++
	if credentialsChanged {
		a.CredentialRevision = a.Revision
	}
}

type P115AccountView struct {
	RecycleClean      *P115RecycleCleanView `json:"recycleClean,omitempty"`
	Summary           model.P115Summary     `json:"summary"`
	LoginClient       string                `json:"loginClient,omitempty"`
	OwnerUserID       string                `json:"ownerUserId"`
	Ownership         string                `json:"ownership"`
	Primary           bool                  `json:"primary"`
	PlaybackParentCID string                `json:"playbackParentCid"`
	ID                string                `json:"id"`
	Name              string                `json:"name"`
	UID               string                `json:"uid"`
	Configured        bool                  `json:"configured"`
	Revision          uint64                `json:"revision"`
}
type accountDocument struct {
	Version int `json:"version"`
	// 仅解码旧文件，用于迁移为功能明确绑定，不能作为账号读取的默认值。
	LegacyActiveID string        `json:"activeId,omitempty"`
	Accounts       []P115Account `json:"accounts"`
}
type accountSecretStore interface {
	Value() string
	Save(string) error
}
type P115Accounts struct {
	quotaReads   singleflight.Group
	mu           sync.RWMutex
	store        accountSecretStore
	value        accountDocument
	playbackWake chan<- struct{}
	recycleWake  chan<- struct{}
	recyclePool  *DynamicPool
}

// Signals only; never call back into member/account code while holding mu.
func (s *P115Accounts) notifyPlayback() {
	select {
	case s.playbackWake <- struct{}{}:
	default:
	}
}

func newP115Accounts(store accountSecretStore, legacy string) (*P115Accounts, error) {
	s := &P115Accounts{store: store}
	if store.Value() != "" {
		if json.Unmarshal([]byte(store.Value()), &s.value) != nil {
			return nil, fmt.Errorf("115 多账号配置无法解析")
		}
		if s.value.Version != 1 || len(s.value.Accounts) > 120 {
			return nil, fmt.Errorf("115 多账号配置版本或数量无效")
		}
		seen := make(map[string]bool, len(s.value.Accounts))
		primaryCount := 0
		for i, a := range s.value.Accounts {
			if a.ID == "" || seen[a.ID] || a.Revision == 0 || !validAccountName(a.Name) {
				return nil, fmt.Errorf("115 多账号配置损坏")
			}
			seen[a.ID] = true
			// 旧版仅保存暂停标志，首次加载时从上次执行状态恢复原因。
			if a.RecycleClean.Paused && a.RecycleClean.PausedReason == "" {
				s.value.Accounts[i].RecycleClean.PausedReason = a.RecycleClean.LastStatus
			}
			if a.Ownership != "" && a.Ownership != "admin" && a.Ownership != "member" {
				return nil, fmt.Errorf("115 账号归属无效")
			}
			if a.Ownership == "member" || a.OwnerUserID != "" {
				if a.Ownership != "member" || len(a.OwnerUserID) != 64 || strings.Trim(a.OwnerUserID, "0123456789abcdef") != "" || a.Primary {
					return nil, fmt.Errorf("115 个人网盘归属损坏")
				}
			}
			if a.Primary {
				primaryCount++
			}
			if a.UID == "" {
				s.value.Accounts[i].UID = accountUID(a.Cookie)
			}
		}
		if primaryCount > 1 {
			return nil, fmt.Errorf("115 主账号配置重复")
		}
		if s.value.LegacyActiveID != "" && !seen[s.value.LegacyActiveID] {
			return nil, fmt.Errorf("115 旧账号配置缺失")
		}
		s.value.LegacyActiveID = ""
		return s, nil
	}
	initial := accountDocument{Version: 1, Accounts: []P115Account{}}
	if legacy != "" {
		initial.Accounts = append(initial.Accounts, P115Account{ID: "default", Name: "账号 1", Cookie: legacy, Revision: 1})
	}
	if err := s.commit(initial); err != nil {
		return nil, err
	}
	return s, nil
}
func validAccountName(name string) bool {
	return strings.TrimSpace(name) != "" && len([]rune(name)) <= 50 && !strings.ContainsAny(name, "\r\n\x00")
}
func accountUID(cookie string) string {
	for _, part := range strings.Split(cookie, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && key == "UID" {
			id, _, _ := strings.Cut(value, "_")
			if n, err := strconv.ParseUint(id, 10, 64); err == nil && n > 0 {
				return id
			}
		}
	}
	return ""
}
func (s *P115Accounts) commit(value accountDocument) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码账号配置: %w", err)
	}
	if err := s.store.Save(string(raw)); err != nil {
		return fmt.Errorf("保存账号配置失败: %w", err)
	}
	s.value = value
	s.notifyPlayback()
	signalRecycle(s.recycleWake)
	return nil
}
func (s *P115Accounts) copy() accountDocument {
	value := s.value
	value.Accounts = append([]P115Account{}, value.Accounts...)
	return value
}
func (s *P115Accounts) List() []P115AccountView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]P115AccountView, 0, len(s.value.Accounts))
	for _, a := range s.value.Accounts {
		view := P115AccountView{Summary: a.Summary, LoginClient: a.LoginClient, OwnerUserID: a.OwnerUserID, Ownership: a.Ownership, Primary: a.Primary, ID: a.ID, Name: a.Name, UID: a.UID, Configured: a.Cookie != "", Revision: a.Revision, PlaybackParentCID: a.PlaybackParentCID}
		if !a.personal() {
			v := a.RecycleClean.view()
			view.RecycleClean = &v
		}
		result = append(result, view)
	}
	return result
}
func (s *P115Accounts) Get(id string) (P115Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.value.Accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return P115Account{}, ErrAccountMissing
}

// 固定配置缺失或已清空时返回空凭据，禁止退回其他账号。
func (s *P115Accounts) CookieFor(id string) string { a, _ := s.Get(id); return a.Cookie }

func (s *P115Accounts) ValidateSelection(id string) error {
	if id == "" {
		return generationInputError("请先选择此功能使用的 115 账号配置")
	}
	a, err := s.Get(id)
	if err != nil {
		return generationInputError("所选 115 配置已删除，请重新选择")
	}
	if a.Cookie == "" {
		return generationInputError("所选 115 配置尚未登录，请先在 115 助手中保存凭据")
	}
	return nil
}
func (s *P115Accounts) Add(name string) (string, error) {
	return s.add(name, false)
}

func (s *P115Accounts) AddPrimary(name string) (string, error) {
	return s.add(name, true)
}

func (s *P115Accounts) add(name string, primary bool) (string, error) {
	name = strings.TrimSpace(name)
	if !validAccountName(name) {
		return "", fmt.Errorf("%w：名称应为 1～50 字", ErrAccountInput)
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(nonce[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if primary {
		for _, account := range s.value.Accounts {
			if account.Primary {
				return "", fmt.Errorf("%w：主账号已存在", ErrAccountInput)
			}
		}
	}
	managedCount := 0
	for _, account := range s.value.Accounts {
		if account.OwnerUserID == "" && account.Ownership != "member" && !IsMemberAccount(account.ID) {
			managedCount++
		}
	}
	if managedCount >= 20 || len(s.value.Accounts) >= 120 {
		return "", fmt.Errorf("%w：最多保存 20 个账号配置", ErrAccountInput)
	}
	value := s.copy()
	value.Accounts = append(value.Accounts, P115Account{Ownership: "admin", ID: id, Name: name, Primary: primary, Revision: 1})
	if err := s.commit(value); err != nil {
		return "", err
	}
	return id, nil
}

// 版本校验避免迟到的 Cookie 验证和扫码响应覆盖后来保存的凭据。
func (s *P115Accounts) Update(id string, revision uint64, name string, cookie *string) error {
	return s.update(id, revision, name, cookie, "")
}

func (s *P115Accounts) update(id string, revision uint64, name string, cookie *string, preparedCID string, loginClient ...string) error {
	return s.updateWithSummary(id, revision, name, cookie, preparedCID, nil, loginClient...)
}

func (s *P115Accounts) updateWithSummary(id string, revision uint64, name string, cookie *string, preparedCID string, summary *model.P115Summary, loginClient ...string) error {
	name = strings.TrimSpace(name)
	if !validAccountName(name) {
		return fmt.Errorf("%w：名称应为 1～50 字", ErrAccountInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value := s.copy()
	for i, a := range value.Accounts {
		if a.ID != id {
			continue
		}
		if a.Revision != revision {
			return ErrAccountChanged
		}
		a.advanceRevision(cookie != nil && *cookie != a.Cookie)
		a.Name = name
		if cookie != nil {
			previous := a.Summary
			a.Summary = model.P115Summary{}
			if summary != nil && *cookie != "" {
				a.Summary = *summary
			}
			uid := accountUID(*cookie)
			if uid != "" && uid == a.UID && a.Cookie != "" {
				preserveOfflineQuota(&a.Summary, previous)
			}
			changed := a.UID != "" && uid != "" && a.UID != uid
			if changed && !a.Primary && preparedCID == "" {
				return fmt.Errorf("%w：更换小号请填写并验证新网盘的播放目录", ErrAccountInput)
			}
			if changed && a.Primary {
				// Feature directories are scoped to this ID. Rotate it so old settings
				// and persisted tasks cannot address the new identity.
				var nonce [12]byte
				if _, err := rand.Read(nonce[:]); err != nil {
					return err
				}
				a.ID = hex.EncodeToString(nonce[:])
			}
			if *cookie == "" || changed {
				a.PlaybackParentCID = ""
				a.RelayEpoch = a.Revision
				a.RecycleClean = P115RecycleClean{}
			} else if uid != "" && uid == a.UID {
				a.RecycleClean.resolve("invalid_login")
				if a.RecycleClean.LastStatus == "invalid_login" {
					a.RecycleClean.LastStatus = ""
					a.RecycleClean.LastMessage = ""
				}
			}
			if changed && !a.Primary {
				a.PlaybackParentCID = preparedCID
			}
			if uid != "" {
				a.UID = uid
			}
			a.Cookie = *cookie
			a.LoginClient = ""
			if *cookie != "" && len(loginClient) > 0 {
				a.LoginClient = loginClient[0]
			}
		}
		value.Accounts[i] = a
		return s.commit(value)
	}
	return ErrAccountMissing
}

// Playback directories belong to a specific persisted account, never a global selection.
func (s *P115Accounts) UpdatePlaybackDirectory(id string, revision uint64, cid string) error {
	if cid != "" {
		if _, err := strconv.ParseUint(cid, 10, 64); err != nil || strings.Trim(cid, "0123456789") != "" {
			return fmt.Errorf("%w：缓存父目录须为数字，根目录请填写 0", ErrAccountInput)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value := s.copy()
	for i, a := range value.Accounts {
		if a.ID != id {
			continue
		}
		if a.Revision != revision {
			return ErrAccountChanged
		}
		if a.Primary {
			return fmt.Errorf("%w：播放缓存目录仅适用于小号", ErrAccountInput)
		}
		if cid != "" && a.Cookie == "" {
			return fmt.Errorf("%w：请先登录该账号", ErrAccountInput)
		}
		a.advanceRevision(a.PlaybackParentCID != cid)
		a.PlaybackParentCID = cid
		value.Accounts[i] = a
		return s.commit(value)
	}
	return ErrAccountMissing
}
func (s *P115Accounts) Delete(id string, revision uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value := s.copy()
	for i, a := range value.Accounts {
		if a.ID != id {
			continue
		}
		if a.Revision != revision {
			return ErrAccountChanged
		}
		value.Accounts = append(value.Accounts[:i], value.Accounts[i+1:]...)
		return s.commit(value)
	}
	return ErrAccountMissing
}
