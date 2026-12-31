package jying

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/netproxy"
)

type roundTrip func(*http.Request) *http.Response

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r), nil }
func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

var testConfig = Config{Route: "cn", APIKey: "test-key-XgT8"}

func TestJyingCheckinProtocol(t *testing.T) {
	c := New()
	if c.http.Transport != netproxy.Transport("jying") || c.http.Jar != nil {
		t.Fatal("未使用聚影专用代理或启用了 Cookie")
	}
	cfg := testConfig
	cfg.Route = "global"
	calls := 0
	c.http.Transport = roundTrip(func(r *http.Request) *http.Response {
		calls++
		if r.URL.Scheme != "https" || r.URL.Host != "www.jying.top" || r.Header.Get("X-API-Key") != cfg.APIKey || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "" {
			t.Fatal("聚影站点、鉴权、Cookie 或查询参数不正确")
		}
		if calls == 1 {
			if r.Method != "GET" || r.URL.Path != "/api/key/v1/checkin/stats/" {
				t.Fatal("统计请求错误")
			}
			res := reply(200, `{"checked_today":false,"my_total_days":24,"reward_points":5,"today":"2026-12-31","next_reset_at":"2027-01-01T00:00:00+08:00","today_checkin_count":56,"total_checkin_users":128}`)
			res.Header.Set("Set-Cookie", "sid=ignored")
			return res
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "{}" || r.Method != "POST" || r.URL.Path != "/api/key/v1/checkin/do/" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("签到请求错误")
		}
		if calls == 2 {
			return reply(200, `{"checked_today":true,"message":"签到成功","points_awarded":5,"my_total_days":25}`)
		}
		return reply(400, `{"status":"error","checked_today":true,"message":"今日已签到","my_total_days":25}`)
	})
	stats, err := c.Checkin(context.Background(), cfg, false)
	if err != nil || *stats.CheckedToday || stats.MyTotalDays != 24 || stats.RewardPoints != 5 || stats.TotalCheckinUsers != 128 || stats.TodayCheckinCount != 56 || stats.NextResetAt == "" || stats.Today == "" {
		t.Fatal("签到统计异常", err)
	}
	for _, duplicate := range []bool{false, true} {
		result, err := c.Checkin(context.Background(), cfg, true)
		if err != nil || result.AlreadyChecked != duplicate || !*result.CheckedToday || result.MyTotalDays != 25 || result.Message == "" || !duplicate && result.PointsAwarded != 5 {
			t.Fatal("签到结果异常", err)
		}
	}
}

func TestJyingReadQueriesAndResources(t *testing.T) {
	c := New()
	var want string
	c.http.Transport = roundTrip(func(r *http.Request) *http.Response {
		if r.Method != "GET" || r.URL.String() != "https://jying.top"+want || r.Header.Get("X-API-Key") != testConfig.APIKey || r.Header.Get("Cookie") != "" {
			t.Fatal("读取请求参数不正确")
		}
		if r.URL.Path == "/api/read/v1/movies/" {
			return reply(200, `{"status":"success","primary_movie_id":42,"results":[{"id":42,"title":"片名","release_year":2026,"tmdb_id":"72","season_count":null,"episode_count":5,"resource_count":13}]}`)
		}
		return reply(200, `{"status":"success","movie_id":42,"has_more":true,"resources":[
   {"id":1,"resource_type":"MagnetLink","specs":{"audio":"ddp","season_span":2,"episode_range":{"start":1,"end":3}}},
   {"id":2,"resource_type":"other","share_link":"https://115cdn.com/s/item","link_exposed":true,"extraction_code":"WENG🔑","match_score":null,"package_kind":"movie_file","specs":{"audio":["atmos","ddp"],"resolution":"4k","hdr":"hdr","source":"web_dl","codec":"h265","file_size":"18.68GB","subtitle_language":"zh_cn","subtitle_type":"internal"},"spec_badges":["4K","HDR"],"spec_badge_items":[{"code":"4k","label":"4K","category":"resolution"}]},
   {"id":3,"resource_type":"ED2K","match_score":88.5,"share_link":"ed2k://hidden","link_exposed":false,"link_hidden_reason":"积分不足","specs":[]},
   {"id":4,"share_link":"magnet:?xt=test","specs":{"audio":null,"season_span":[1,2],"episode_range":"1-10"}}
   ],"available_spec_badges":[{"code":"4k","label":"4K","category":"resolution","count":12}]}`)
	})
	for _, tc := range []struct{ method, value, query string }{
		{"tmdb", "72", "media_type=tv&page=1&page_size=20&tmdb_id=72"},
		{"imdb", "tt123", "imdb_id=tt123&page=1&page_size=20"},
		{"title", "片名", "page=1&page_size=20&q=" + url.QueryEscape("片名") + "&type=tv"},
		{"original", "A & B", "page=1&page_size=20&q=A+%26+B&type=tv"},
	} {
		want = "/api/read/v1/movies/?" + tc.query
		page, err := c.Movies(context.Background(), testConfig, "tv", tc.method, tc.value)
		if err != nil || page.PrimaryID != 42 || len(page.Results) != 1 || page.Results[0].SeasonCount != nil || *page.Results[0].EpisodeCount != 5 {
			t.Fatal("影片结果异常", err)
		}
	}
	want = "/api/read/v1/movie/42/resources/?include_specs=true&page=1&page_size=50"
	page, err := c.Resources(context.Background(), testConfig, 42)
	if err != nil || !page.HasMore || len(page.AvailableSpecBadges) != 1 || page.AvailableSpecBadges[0].Count != 12 {
		t.Fatal("资源结果异常", err)
	}
	items := page.Normalized()
	if len(items) != 4 || items[0].ID != 2 || items[1].ID != 1 || items[2].ID != 4 || items[3].ID != 3 {
		t.Fatal("没有按类型稳定排序")
	}
	r := items[0]
	if r.Type != "115" || r.Category != "pan" || r.TypeLabel != "115 网盘" || r.PackageKindLabel != "电影" || r.MatchScore != nil || r.Password != "WENG🔑" || r.Size != "" || r.Resolution != "4k" || r.ResolutionLabel != "4K" || !slices.Equal(r.Specs.Audio, []string{"atmos", "ddp"}) || r.Specs.FileSize != "18.68GB" || r.Specs.SubtitleLanguage != "zh_cn" || len(r.SpecBadges) != 2 {
		t.Fatal("资源规格转换错误")
	}
	if items[1].Specs.SeasonSpan != "2" || !strings.Contains(items[1].Specs.EpisodeRange, "start") || !slices.Equal(items[1].Specs.Audio, []string{"ddp"}) || items[2].Specs.Audio == nil || items[3].URL != "" || items[3].LinkHiddenReason == "" || *items[3].MatchScore != 88.5 {
		t.Fatal("规格兼容或链接隐藏异常")
	}
}

func TestJyingResourceOrder(t *testing.T) {
	unsafe := ResourcePage{Resources: []RawResource{{LinkExposed: true, ShareLink: "data:text/plain,a", ExtractionCode: "hidden"}}}
	if item := unsafe.Normalized()[0]; item.LinkExposed || item.URL != "" || item.Password != "" || item.LinkHiddenReason == "" {
		t.Fatal("不支持的地址不应返回给浏览器")
	}
	page := ResourcePage{}
	for _, raw := range []string{"unknown", "mobile", "tianyi", "uc", "pan123", "xunlei", "guangya", "alipan", "baidu", "quark", "ED2K", "MagnetLink", "115"} {
		page.Resources = append(page.Resources, RawResource{ResourceType: raw})
	}
	var order []string
	for _, r := range page.Normalized() {
		order = append(order, r.Type)
	}
	if strings.Join(order, ",") != "115,magnet,ed2k,quark,baidu,aliyun,guangya,xunlei,123,uc,tianyi,mobile,other" {
		t.Fatal(order)
	}
	for link, want := range map[string]string{"https://anxia.com/s/1": "115", "https://a.115.com/s/1": "115", "https://115.com.example.org": "other", "https://not115cdn.com": "other", "ED2K://file": "ed2k", "MAGNET:?xt=test": "magnet"} {
		if resourceTypes[resourceRank("", link)].id != want {
			t.Fatal("链接分类错误", link)
		}
	}
}

func TestJyingLimitsAndSafeErrors(t *testing.T) {
	c := New()
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{401, testConfig.APIKey, ErrUnauthorized}, {403, `{"code":"api_key_disabled"}`, ErrDisabled},
		{403, testConfig.APIKey, ErrUpstream}, {400, `{"checked_today":false}`, ErrUpstream},
		{200, `{"message":"无效"}`, ErrUpstream}, {200, `{"checked_today":true,"message":"test-key-\u0058gT8"}`, ErrUpstream},
		{200, `{"status":"error","checked_today":true}`, ErrUpstream}, {200, "<html>", ErrUpstream},
	} {
		c.http.Transport = roundTrip(func(*http.Request) *http.Response { return reply(tc.status, tc.body) })
		if _, err := c.Checkin(context.Background(), testConfig, true); !errors.Is(err, tc.want) || strings.Contains(err.Error(), testConfig.APIKey) {
			t.Fatal("错误未隔离", tc.status)
		}
	}
	date := time.Now().UTC().Add(3 * time.Minute).Truncate(time.Second)
	for _, tc := range []struct {
		header   string
		cooldown bool
		delay    time.Duration
	}{{"17", true, 17 * time.Second}, {"invalid", false, time.Minute}, {date.Format(http.TimeFormat), false, 0}} {
		c.http.Transport = roundTrip(func(*http.Request) *http.Response {
			r := reply(429, "")
			if tc.cooldown {
				r = reply(429, `{"code":"api_key_cooldown"}`)
			}
			r.Header.Set("Retry-After", tc.header)
			return r
		})
		_, err := c.Checkin(context.Background(), testConfig, false)
		var limit *LimitError
		if !errors.As(err, &limit) || limit.Cooldown != tc.cooldown {
			t.Fatal("未正确识别限流", err)
		}
		if tc.delay == 0 && !limit.Until.Equal(date) || tc.delay != 0 && time.Until(limit.Until).Round(time.Second) != tc.delay {
			t.Fatal("重试时间错误")
		}
	}
}

type timeoutTransport struct{ phase string }

func (tr timeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if tr.phase == "等待响应" {
		httptrace.ContextClientTrace(req.Context()).WroteRequest(httptrace.WroteRequestInfo{})
	}
	if tr.phase == "读取响应" {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(tr)}, nil
	}
	return nil, fmt.Errorf("%s: %w", testConfig.APIKey, context.DeadlineExceeded)
}

func (tr timeoutTransport) Read([]byte) (int, error) { return 0, context.DeadlineExceeded }

func TestJyingTimeoutPhaseAndRoute(t *testing.T) {
	for _, tc := range []struct{ route, site, phase, alternative string }{
		{"cn", "国内路线（jying.top）", "连接或发送请求", "海外主路线"},
		{"cn", "国内路线（jying.top）", "等待响应", "海外主路线"},
		{"global", "海外主路线（www.jying.top）", "读取响应", "国内路线"},
	} {
		c := New()
		c.http.Transport = timeoutTransport{tc.phase}
		cfg := testConfig
		cfg.Route = tc.route
		_, err := c.Checkin(context.Background(), cfg, false)
		var timeout *TimeoutError
		if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &timeout) ||
			!strings.Contains(err.Error(), tc.site+tc.phase+"超时") || !strings.Contains(err.Error(), "切换到"+tc.alternative) ||
			strings.Contains(err.Error(), cfg.APIKey) {
			t.Fatal("超时错误未隔离或路线、阶段提示不正确", tc.phase)
		}
	}
}

func TestJyingOriginAndRedirects(t *testing.T) {
	c := New()
	for _, dest := range []string{"https://www.jying.top/", "https://jying.top.evil.test/", "http://jying.top/", "https://user@jying.top/", "/loop"} {
		calls := 0
		c.http.Transport = roundTrip(func(r *http.Request) *http.Response {
			calls++
			if calls > 4 || r.URL.Host != "jying.top" || r.URL.Scheme != "https" || r.URL.User != nil || r.Header.Get("X-API-Key") != testConfig.APIKey {
				t.Fatal("重定向越界")
			}
			res := reply(302, "")
			res.Header.Set("Location", dest)
			return res
		})
		_, err := c.Checkin(context.Background(), testConfig, false)
		if !errors.Is(err, ErrUpstream) || dest == "/loop" && calls != 4 || dest != "/loop" && calls != 1 {
			t.Fatal("重定向限制未生效", dest, calls, err)
		}
	}
}
