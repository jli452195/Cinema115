package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
)

var ErrRecyclePersonal = errors.New("个人网盘不允许配置或清空回收站")

type P115RecycleClean struct {
	Revision        uint64 `json:"revision,omitempty"`
	Enabled         bool   `json:"enabled,omitempty"`
	Cron            string `json:"cron,omitempty"`
	Password        string `json:"password,omitempty"`
	LastRunAt       string `json:"lastRunAt,omitempty"`
	LastStatus      string `json:"lastStatus,omitempty"`
	LastMessage     string `json:"lastMessage,omitempty"`
	Paused          bool   `json:"paused,omitempty"`
	PausedReason    string `json:"pausedReason,omitempty"`
	AdditionalPause string `json:"additionalPause,omitempty"`
}

type P115RecycleCleanView struct {
	Revision    uint64 `json:"revision"`
	Timezone    string `json:"timezone,omitempty"`
	Enabled     bool   `json:"enabled"`
	Cron        string `json:"cron,omitempty"`
	PasswordSet bool   `json:"passwordSet"`
	NextRunAt   string `json:"nextRunAt,omitempty"`
	LastRunAt   string `json:"lastRunAt,omitempty"`
	LastStatus  string `json:"lastStatus,omitempty"`
	LastMessage string `json:"lastMessage,omitempty"`
	Paused      bool   `json:"paused,omitempty"`
}

func (r P115RecycleClean) view() P115RecycleCleanView {
	return P115RecycleCleanView{
		Revision: r.Revision, Timezone: time.Now().Format("UTC-07:00"),
		Enabled: r.Enabled, Cron: r.Cron, PasswordSet: r.Password != "",
		LastRunAt: r.LastRunAt, LastStatus: r.LastStatus, LastMessage: r.LastMessage, Paused: r.Paused,
	}
}

// 手动重试可能先后暴露登录和安全码问题，修正其中一项不能清掉另一项。
func (r *P115RecycleClean) pause(reason string) {
	if !r.Paused {
		r.Paused, r.PausedReason = true, reason
	} else if r.PausedReason != reason {
		r.AdditionalPause = reason
	}
}

func (r *P115RecycleClean) resolve(reason string) {
	if r.PausedReason == reason {
		r.PausedReason, r.AdditionalPause = r.AdditionalPause, ""
	} else if r.AdditionalPause == reason {
		r.AdditionalPause = ""
	}
	r.Paused = r.PausedReason != ""
}

func (v *P115RecycleCleanView) setNextRun() {
	if !v.Enabled || v.Paused {
		return
	}
	if cron, err := parseCron(v.Cron); err == nil {
		if next, ok := cron.Next(time.Now()); ok {
			v.NextRunAt = next.Format(time.RFC3339)
		}
	}
}

// 查询模式不能持有账号锁，播放池的其他操作按池锁、账号锁顺序访问。
func (s *P115Accounts) recycleDisabled(id string, primary bool) bool {
	if primary {
		return false
	}
	s.mu.RLock()
	pool := s.recyclePool
	s.mu.RUnlock()
	if pool == nil {
		return false
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return pool.doc.Modes[id] == "disabled"
}

func (s *P115Accounts) recycleView(a P115Account) P115RecycleCleanView {
	v := a.RecycleClean.view()
	if a.Cookie != "" && !s.recycleDisabled(a.ID, a.Primary) {
		v.setNextRun()
	}
	return v
}

func (a P115Account) checkRecycle(revision uint64) error {
	switch {
	case a.personal():
		return ErrRecyclePersonal
	case a.Revision != revision:
		return ErrAccountChanged
	case a.UID == "" || accountUID(a.Cookie) != a.UID || strings.ContainsAny(a.Cookie, "\r\n"):
		return fmt.Errorf("%w：请先登录该 115 账号", ErrAccountInput)
	}
	return nil
}

type RecycleCleanSettings struct {
	Revision        uint64  `json:"revision"`
	RecycleRevision *uint64 `json:"recycleRevision"`
	Enabled         bool    `json:"enabled"`
	Cron            string  `json:"cron"`
	Password        string  `json:"password"`
	ClearPassword   bool    `json:"clearPassword"`
}

func (s *P115Accounts) UpdateRecycleClean(id string, in RecycleCleanSettings) (P115RecycleCleanView, error) {
	var empty P115RecycleCleanView
	a, err := s.Get(id)
	if err != nil {
		return empty, err
	}
	if err = a.checkRecycle(in.Revision); err != nil {
		return empty, err
	}
	if in.RecycleRevision == nil {
		return empty, ErrAccountInput
	}
	expected := *in.RecycleRevision
	if in.ClearPassword && in.Password != "" {
		return empty, fmt.Errorf("%w：不能同时设置和清除安全码", ErrAccountInput)
	}
	in.Cron = strings.TrimSpace(in.Cron)
	if in.Enabled || in.Cron != "" {
		if err := validateRecycleCron(in.Cron, time.Now()); err != nil {
			return empty, fmt.Errorf("%w：%v", ErrAccountInput, err)
		}
	}
	updated, err := s.editRecycle(id, func(current *P115Account) error {
		if err := current.checkRecycle(in.Revision); err != nil {
			return err
		}
		r := &current.RecycleClean
		if expected != r.Revision {
			return ErrAccountChanged
		}
		r.Enabled, r.Cron = in.Enabled, in.Cron
		if (in.ClearPassword || in.Password != "") && in.Password != r.Password {
			r.Password = in.Password
			r.resolve("password_required")
		}
		// 账号版本参与 ED2K 的凭据指纹，回收站设置独立计数。
		r.Revision++
		return nil
	})
	if err != nil {
		return empty, err
	}
	return s.recycleView(updated), nil
}

func (s *P115Accounts) editRecycle(id string, edit func(*P115Account) error) (P115Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc := s.copy()
	for i := range doc.Accounts {
		a := &doc.Accounts[i]
		if a.ID != id {
			continue
		}
		if a.personal() {
			return P115Account{}, ErrRecyclePersonal
		}
		if err := edit(a); err != nil {
			return P115Account{}, err
		}
		if err := s.commit(doc); err != nil {
			// 写盘失败时只保留本次执行的暂停结果，避免持续尝试错误凭据。
			// 设置变更会推进版本，保存失败时仍完整保留原配置。
			if a.RecycleClean.Revision == s.value.Accounts[i].RecycleClean.Revision && a.RecycleClean.Paused {
				s.value.Accounts[i].RecycleClean = a.RecycleClean
				signalRecycle(s.recycleWake)
			}
			return P115Account{}, err
		}
		return *a, nil
	}
	return P115Account{}, ErrAccountMissing
}

// 结果不推进配置版本。旧凭据、旧安全码的迟到响应不能暂停新配置。
func (s *P115Accounts) RecordRecycleCleanResult(snapshot P115Account, runErr error) (P115RecycleCleanView, error) {
	status, message, paused := recycleResult(runErr)
	updated, err := s.editRecycle(snapshot.ID, func(a *P115Account) error {
		r, old := &a.RecycleClean, snapshot.RecycleClean
		if a.UID != snapshot.UID || a.Cookie != snapshot.Cookie || a.Cookie == "" || a.RelayEpoch != snapshot.RelayEpoch || r.Revision != old.Revision {
			return ErrAccountChanged
		}
		r.LastRunAt = time.Now().Format(time.RFC3339)
		r.LastStatus, r.LastMessage = status, message
		switch {
		case paused:
			r.pause(status)
		case status == "ok":
			r.Paused, r.PausedReason, r.AdditionalPause = false, "", ""
		}
		return nil
	})
	if err != nil {
		return P115RecycleCleanView{}, err
	}
	return s.recycleView(updated), nil
}

func recycleResult(err error) (string, string, bool) {
	switch {
	case err == nil:
		return "ok", "回收站已清空", false
	case errors.Is(err, p115.ErrRecyclePasswordRequired):
		return "password_required", p115.ErrRecyclePasswordRequired.Error(), true
	case errors.Is(err, p115.ErrShareLoginRequired):
		return "invalid_login", "115 登录失效，请重新登录", true
	case errors.Is(err, p115.ErrShareThrottled), errors.Is(err, p115.ErrRateQueueFull):
		return "error", "115 请求受限，请稍后重试", false
	default:
		return "error", p115.ErrRecycleCleanFailed.Error(), false
	}
}
