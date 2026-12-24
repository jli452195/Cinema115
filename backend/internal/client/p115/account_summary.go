package p115

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/model"
)

var (
	ErrAccountResponse    = errors.New("账号资料响应格式异常")
	ErrAccountUIDMismatch = errors.New("账号资料身份不一致")
	errAccountClient      = errors.New("115 账号资料客户端未配置")
)

type summaryEntry struct {
	done    chan struct{}
	value   model.P115Summary
	valid   bool
	err     error
	expires time.Time
}

// QuerySummary coalesces callers without detached goroutines. The initiating
// request owns all I/O. Entries are isolated by configuration and credential.
func (a *AccountClient) QuerySummary(ctx context.Context, id, cookie string) (model.P115Summary, bool, error) {
	if a == nil {
		return model.P115Summary{}, false, errAccountClient
	}
	key := sha256.Sum256([]byte(id + "\x00" + cookie))
	a.summaryMu.Lock()
	if a.summaries == nil {
		a.summaries = make(map[[32]byte]*summaryEntry)
	}
	if entry := a.summaries[key]; entry != nil && (entry.expires.IsZero() || time.Now().Before(entry.expires)) {
		a.summaryMu.Unlock()
		select {
		case <-ctx.Done():
			return model.P115Summary{}, false, ctx.Err()
		case <-entry.done:
			return entry.value, entry.valid, entry.err
		}
	}
	for k, entry := range a.summaries {
		if !entry.expires.IsZero() && time.Now().After(entry.expires) {
			delete(a.summaries, k)
		}
	}
	// Bound memory even if credentials are frequently changed.
	if len(a.summaries) >= 128 {
		for k, entry := range a.summaries {
			if !entry.expires.IsZero() {
				delete(a.summaries, k)
				break
			}
		}
	}
	if len(a.summaries) >= 128 {
		a.summaryMu.Unlock()
		return model.P115Summary{}, false, errors.New("账号查询繁忙，请重试")
	}
	entry := &summaryEntry{done: make(chan struct{})}
	a.summaries[key] = entry
	a.summaryMu.Unlock()
	value, valid, err := a.QueryFreshSummary(ctx, cookie)
	a.summaryMu.Lock()
	entry.value, entry.valid, entry.err = value, valid, err
	entry.expires = time.Now().Add(30 * time.Second)
	if err != nil || !valid {
		delete(a.summaries, key)
	}
	close(entry.done)
	a.summaryMu.Unlock()
	return value, valid, err
}

func (a *AccountClient) summaryJSON(ctx context.Context, address, cookie string, out any) error {
	if a == nil || a.HTTP == nil || strings.TrimSpace(address) == "" {
		return errAccountClient
	}
	if err := WaitRequestBudget(ctx, cookie); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("创建账号资料请求: %w", err)
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", PlaybackUserAgent)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("查询账号资料: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		retry := retryAfter(resp.Header.Get("Retry-After"))
		ObserveRequestBudget(ctx, resp.StatusCode, retry)
		return &HTTPError{Status: resp.StatusCode, Method: req.Method, Endpoint: req.URL.Host + req.URL.Path, RetryAfter: retry}
	}
	const limit = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("读取账号资料: %w", err)
	}
	if len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return ErrAccountResponse
	}
	return nil
}

// QueryMembership 只查询账号资料，核验 UID 后返回会员状态。
func (a *AccountClient) QueryMembership(ctx context.Context, cookie string) (model.P115Summary, bool, error) {
	var summary model.P115Summary
	if err := ctx.Err(); err != nil {
		return summary, false, err
	}
	uid := CookieUserID(cookie)
	if uid == "" || strings.ContainsAny(cookie, "\r\n") {
		return summary, false, nil
	}
	if a == nil {
		return summary, false, errAccountClient
	}
	var info struct {
		State json.RawMessage `json:"state"`
		Data  json.RawMessage `json:"data"`
	}
	if err := a.summaryJSON(ctx, a.InfoURL, cookie, &info); err != nil {
		return summary, false, err
	}
	state := strings.TrimSpace(string(info.State))
	if state == "false" || state == "0" || state == `"0"` {
		return summary, false, nil
	}
	// 失效响应的 data 可能是空数组，只有成功时才要求账号对象和数字身份。
	var data struct {
		UID json.Number     `json:"user_id"`
		VIP json.RawMessage `json:"vip"`
	}
	if !deviceFlag(info.State) || json.Unmarshal(info.Data, &data) != nil || !validDriveID(data.UID.String(), false) {
		return summary, false, ErrAccountResponse
	}
	if data.UID.String() != uid {
		return summary, false, ErrAccountUIDMismatch
	}
	switch strings.TrimSpace(string(data.VIP)) {
	case "1", `"1"`, "true":
		summary.VIP = "vip"
	case "0", `"0"`, "false":
		summary.VIP = "normal"
	}
	summary.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	return summary, true, nil
}

// QueryFreshSummary 用于主动检测和登录保存，不读取展示用的历史摘要。
func (a *AccountClient) QueryFreshSummary(ctx context.Context, cookie string) (model.P115Summary, bool, error) {
	summary, valid, err := a.QueryMembership(ctx, cookie)
	if err != nil || !valid {
		return summary, valid, err
	}
	type spaceItem struct {
		Size json.RawMessage `json:"size"`
	}
	var space struct {
		State json.RawMessage `json:"state"`
		Data  struct {
			Space struct {
				Remaining spaceItem `json:"all_remain"`
				Total     spaceItem `json:"all_total"`
			} `json:"space_info"`
		} `json:"data"`
	}
	// Space errors don't invalidate the independently verified login or VIP data.
	if err := a.summaryJSON(ctx, a.SpaceURL, cookie, &space); err == nil && deviceFlag(space.State) {
		summary.RemainingBytes, summary.SpaceKnown = spaceBytes(space.Data.Space.Remaining.Size)
		// 只有同一份响应中的总量和余量均可信时才计算使用率。
		if total, ok := spaceBytes(space.Data.Space.Total.Size); ok && summary.SpaceKnown && total >= summary.RemainingBytes {
			summary.TotalBytes = total
		}
	}
	return summary, true, nil
}

func spaceBytes(raw json.RawMessage) (int64, bool) {
	value, err := strconv.ParseFloat(strings.Trim(string(raw), `"`), 64)
	if err != nil || math.IsNaN(value) || value < 0 || value >= math.MaxInt64 {
		return 0, false
	}
	return int64(value), true
}
