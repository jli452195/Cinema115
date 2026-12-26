package p115

import (
	"context"
	"net/http"
	"sync"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/netproxy"
)

// AccountClient 查询 Cookie 对应的真实登录状态。
type AccountClient struct {
	HTTP            *http.Client
	DevicesURL      string
	InfoURL         string
	SpaceURL        string
	RecycleCleanURL string
	summaryMu       sync.Mutex
	summaries       map[[32]byte]*summaryEntry
}

func NewAccountClient() *AccountClient {
	return &AccountClient{
		HTTP:            &http.Client{Transport: netproxy.DirectTransport(), Timeout: 15 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		DevicesURL:      "https://qrcodeapi.115.com/app/1.0/web/1.0/login_log/login_devices",
		InfoURL:         "https://my.115.com/?ct=ajax&ac=nav",
		SpaceURL:        "https://webapi.115.com/files/index_info?count_space_nums=1",
		RecycleCleanURL: "https://webapi.115.com/rb/clean",
	}
}

func (a *AccountClient) CheckCookie(ctx context.Context, cookie string) (bool, error) {
	_, valid, err := a.CheckCookieWithMembership(ctx, cookie)
	return valid, err
}

// CheckCookieWithMembership 只发起一次实时身份核验，不能复用展示摘要的缓存。
func (a *AccountClient) CheckCookieWithMembership(ctx context.Context, cookie string) (model.P115Summary, bool, error) {
	return a.QueryMembership(withBudgetStage(ctx, "credential_check"), cookie)
}
