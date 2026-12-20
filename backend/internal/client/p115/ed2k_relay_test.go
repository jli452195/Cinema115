package p115

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestED2KRelayChecksAfterRequestBudget(t *testing.T) {
	c := NewCloudClient()
	c.HTTP = &http.Client{Transport: metadataTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("撤权后仍发送了离线 POST")
		return nil, nil
	})}
	allowed, checked := true, false
	b := &RequestBudget{wait: func(context.Context, time.Time) error {
		allowed = false
		return nil
	}}
	ctx := WithRequestBudget(c.WithRequestGate(context.Background()), b)
	revoked := errors.New("已撤权")
	err := c.SubmitURLWithCheck(ctx, "UID=2_A", "ed2k://|file|video.mkv|100|0123456789abcdef0123456789abcdef|/", "12", func() error {
		checked = true
		if allowed {
			t.Fatal("在限速等待之前调用了复核")
		}
		return revoked
	})
	if !checked || !errors.Is(err, revoked) || CloudSubmissionCause(err) != ErrCloudDeferred {
		t.Fatal(err)
	}
}

func TestED2KRelayOfflineQuota(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want CloudOfflineQuota
	}{
		{`{"state":true,"data":{"surplus":"3","count":5,"used":2}}`, CloudOfflineQuota{true, 3, 5, 2}},
		{`{"count":"5","used":"5"}`, CloudOfflineQuota{true, 0, 5, 5}},
		{`{"data":{"quota":{"surplus":4}}}`, CloudOfflineQuota{Known: true, Surplus: 4}},
		{`{"state":false,"surplus":0}`, CloudOfflineQuota{}}, {`{"count":0}`, CloudOfflineQuota{}}, {`{"surplus":null}`, CloudOfflineQuota{}}, {`{"surplus":-1}`, CloudOfflineQuota{}}, {`{"count":4,"used":5}`, CloudOfflineQuota{}}, {`{"surplus":0,"count":9,"used":1}`, CloudOfflineQuota{}}, {`{"surplus":1,"surplus":0}`, CloudOfflineQuota{}},
	} {
		if got := parseOfflineQuota([]byte(tc.raw)); got != tc.want {
			t.Fatalf("%s: %+v", tc.raw, got)
		}
	}
	c := NewCloudClient()
	c.BaseURL = "https://quota.invalid"
	c.HTTP = &http.Client{Transport: metadataTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "quota.invalid" || r.URL.Path != "/lixian/" || r.URL.Query().Get("ac") != "get_quota_package_info" || r.URL.Query().Get("ct") != "lixian" || r.Method != "GET" || r.Header.Get("User-Agent") != cloudDownloadUserAgent || r.Header.Get("Cookie") != "UID=22_A" {
			t.Fatal("配额请求有误")
		}
		if cloudRequestGateFrom(r.Context()) == nil {
			t.Fatal("未携带门控")
		}
		resp := instantResponse(302, nil)
		resp.Header.Set("Location", "https://other.invalid")
		return resp, nil
	})}
	if q, err := c.OfflineQuota(c.WithRequestGate(context.Background()), "UID=22_A"); err == nil || q.Known {
		t.Fatal("重定向未拒绝")
	}
}
func TestED2KRelaySubmissionClassification(t *testing.T) {
	link := "ed2k://|file|a.mkv|100|" + strings.Repeat("a", 32) + "|/"
	for _, tc := range []struct {
		body string
		want error
	}{
		{`{"state":true,"data":{}}`, nil},
		{`{"info_hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, nil},
		{`{"info_hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","code":10008}`, ErrCloudSubmissionUncertain},
		{`{"data":{"state":true,"code":10008}}`, ErrCloudSubmissionUncertain},
		{`{}`, ErrCloudSubmissionUncertain},
		{`{"state":false,"errcode":10008,"error":"离线配额不足"}`, ErrCloudSubmissionUncertain},
		{`{"state":false,"errcode":99,"error":"离线配额不足"}`, ErrCloudQuotaExhausted},
		{`{"state":true,"data":{"errcode":99,"error":"离线配额不足"}}`, ErrCloudQuotaExhausted},
		{`{"state":true,"file_id":"88","data":{"errcode":99,"error":"离线配额不足"}}`, ErrCloudSubmissionUncertain},
		{`{"state":false,"error":"任务列表已满"}`, ErrCloudListFull},
		{`{"state":false,"error":"任务已存在"}`, ErrCloudTaskExists},
		{`{"state":true,"errcode":99,"error":"离线配额不足"}`, ErrCloudSubmissionUncertain},
		{`{"state":true,"data":{"wp_path_id":"122"}}`, ErrCloudSubmissionUncertain},
		{`{"state":false,"data":{"state":true},"error":"离线配额不足"}`, ErrCloudSubmissionUncertain},
		{`{"state":false,"error":"UID=private"}`, ErrCloudSubmissionUncertain},
		{`{"state":true,`, ErrCloudSubmissionUncertain},
	} {
		c := NewCloudClient()
		n := 0
		c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) { n++; return instantResponse(200, []byte(tc.body)), nil })
		err := c.SubmitURL(context.Background(), "UID=22_A", link, "123")
		if n != 1 || CloudSubmissionCause(err) != tc.want || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatal(tc.body, err)
		}
	}
	for code, want := range map[int]error{401: ErrCloudCredentials, 403: ErrCloudCredentials, 405: ErrCloudDeferred, 429: ErrCloudDeferred, 500: ErrCloudSubmissionUncertain} {
		if CloudSubmissionCause(&HTTPError{Status: code}) != want {
			t.Fatal(code)
		}
	}
	if CloudSubmissionCause(context.DeadlineExceeded) != ErrCloudSubmissionUncertain || CloudSubmissionCause(&CloudRequestDeferredError{}) != ErrCloudDeferred {
		t.Fatal("超时与未发出未区分")
	}
	c := NewCloudClient()
	budget := &RequestBudget{}
	ctx := WithBackgroundBudget(WithRequestBudget(context.Background(), budget))
	c.HTTP.Transport = metadataTransport(func(*http.Request) (*http.Response, error) { return instantResponse(429, nil), nil })
	if err := c.SubmitURL(ctx, "UID=22_A", link, "123"); CloudSubmissionCause(err) != ErrCloudDeferred || budget.CoolingUntil() <= time.Now().UnixMilli() || !errors.Is(WaitRequestBudget(ctx, "UID=33_A"), ErrShareThrottled) {
		t.Fatal("未共享播放全局冷却")
	}
}
func TestED2KRelayExcludePlaybackSearch(t *testing.T) {
	hash := strings.Repeat("A", 40)
	c := newTestShareClient()
	c.ExcludeRelayFile = func(uid, id, cid string) bool { return uid == "22" && (id == "12" || cid == "99") }
	c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/files/shasearch":
			return instantResponse(200, []byte(`{"state":true,"data":{"file_id":"11","category_id":"99","file_size":"100","pick_code":"pick123"}}`)), nil
		case "/files/search":
			return instantResponse(200, []byte(strings.ReplaceAll(`{"state":true,"count":3,"data":[{"fid":"11","cid":"99","sha":"HASH","pc":"pick123"},{"fid":"12","cid":"8","sha":"HASH","pc":"pick222"},{"fid":"13","cid":"7","sha":"HASH","pc":"pick333"}]}`, "HASH", hash))), nil
		default:
			t.Fatal("不应核验被排除的文件")
			return nil, nil
		}
	})
	for _, quick := range []func(context.Context, string, string) (*DrivePlaybackFile, error){c.FindPlaybackCandidateBySHA1, c.FindPlaybackFileBySHA1Quick} {
		if f, err := quick(context.Background(), hash, "UID=22_A"); err != nil || f != nil {
			t.Fatal(f, err)
		}
	}
	if f, err := c.FindPlaybackFileBySHA1(context.Background(), hash, "UID=22_A"); err != nil || f == nil || f.ID != "13" {
		t.Fatal(f, err)
	}
}
