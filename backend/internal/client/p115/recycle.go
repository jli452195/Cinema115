package p115

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var (
	ErrRecyclePasswordRequired = errors.New("回收站安全码缺失或错误，请重新设置安全码")
	ErrRecycleCleanFailed      = errors.New("115 回收站清空失败，请稍后重试")
)

// CleanRecycleBin 只发一次写请求，不跟随跳转，也不返回上游正文或网络错误中的请求信息。
func (a *AccountClient) CleanRecycleBin(ctx context.Context, cookie, password string) error {
	return a.CleanRecycleBinWithCheck(ctx, cookie, password, nil)
}

// 等到预算放行后再复核本次写入的授权。复核失败时原样返回调用方提供的取消错误。
func (a *AccountClient) CleanRecycleBinWithCheck(ctx context.Context, cookie, password string, beforeSend func() error) error {
	if strings.ContainsAny(cookie, "\r\n") || CookieUserID(cookie) == "" {
		return ErrShareLoginRequired
	}
	// 拒绝含多个 UID 的歧义凭据，避免客户端与上游选择不同身份。
	seenUID := false
	for _, part := range strings.Split(cookie, ";") {
		if strings.HasPrefix(strings.TrimSpace(part), "UID=") {
			if seenUID {
				return ErrShareLoginRequired
			}
			seenUID = true
		}
	}
	// 与 115 网页版回收站接口保持一致：未设置安全码时默认发送 000000。
	secret := password
	if secret == "" {
		secret = "000000"
	}
	form := url.Values{"password": {secret}}
	ctx = withBudgetStage(ctx, "recycle_clean")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.RecycleCleanURL, strings.NewReader(form.Encode()))
	if err != nil {
		return ErrRecycleCleanFailed
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", PlaybackUserAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err = WaitRequestBudget(ctx, cookie); err != nil {
		return err
	}
	client := *a.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if beforeSend != nil {
		if err := beforeSend(); err != nil {
			return err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrRecycleCleanFailed
	}
	defer resp.Body.Close()
	delay := retryAfter(resp.Header.Get("Retry-After"))
	ObserveRequestBudget(ctx, resp.StatusCode, delay)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusFound, http.StatusSeeOther:
		return ErrShareLoginRequired
	case http.StatusOK:
	default:
		return &HTTPError{Method: http.MethodPost, Endpoint: "/rb/clean", Status: resp.StatusCode, RetryAfter: delay}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return ErrRecycleCleanFailed
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(raw, &data) != nil {
		page := strings.ToLower(strings.TrimSpace(string(raw)))
		if strings.HasPrefix(page, "<html") || strings.HasPrefix(page, "<!doctype html") || strings.HasPrefix(page, "<script") && strings.Contains(page, "location") || strings.HasPrefix(page, "<meta") && strings.Contains(page, "refresh") {
			return ErrShareLoginRequired
		}
		return ErrRecycleCleanFailed
	}
	if upstreamOK(data["state"]) || responseMessage(data["state"]) == "1" {
		return nil
	}
	for _, key := range []string{"errno", "errNo", "errcode", "code"} {
		switch strings.Trim(string(data[key]), "\"") {
		case "99", "990001":
			return ErrShareLoginRequired
		}
	}
	messages := make([]string, 0, 6)
	for _, key := range []string{"error", "message", "msg", "error_msg", "errMsg", "errmsg"} {
		messages = append(messages, responseMessage(data[key]))
	}
	message := strings.ToLower(strings.Join(messages, " "))
	for _, hint := range []string{"登录", "登陆", "login", "log in"} {
		if strings.Contains(message, hint) {
			return ErrShareLoginRequired
		}
	}
	for _, hint := range []string{"密码", "安全码", "安全密钥", "安全秘钥", "口令", "password"} {
		if strings.Contains(message, hint) {
			return ErrRecyclePasswordRequired
		}
	}
	return ErrRecycleCleanFailed
}
