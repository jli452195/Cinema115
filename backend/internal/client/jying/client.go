// Package jying 封装聚影个人 API，只允许通过预设站点发送密钥。
package jying

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"strm115/backend/internal/netproxy"
)

const (
	Interval = 450 * time.Millisecond
	maxBytes = 4 << 20
)

var (
	ErrInput         = errors.New("聚影参数无效，请检查输入")
	ErrNotConfigured = errors.New("请先配置聚影 API Key")
	ErrUnauthorized  = errors.New("聚影鉴权失败，请检查 API Key")
	ErrDisabled      = errors.New("聚影 API Key 已被停用")
	ErrUpstream      = errors.New("聚影请求失败或响应异常，请稍后重试")
)

type LimitError struct {
	Until    time.Time
	Cooldown bool
}

func (e *LimitError) Error() string {
	if e.Cooldown {
		return "聚影 API Key 冷却中，请稍后重试"
	}
	return "聚影请求过于频繁，请稍后重试"
}

func retryTime(s string, now time.Time) time.Time {
	if n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32); err == nil && n > 0 {
		return now.Add(time.Duration(n) * time.Second)
	}
	if t, err := http.ParseTime(s); err == nil && t.After(now) {
		return t
	}
	return now.Add(time.Minute)
}

type Config struct {
	Route  string `json:"route"`
	APIKey string `json:"apiKey"`
}

func (cfg Config) BaseURL() string {
	switch cfg.Route {
	case "cn":
		return "https://jying.top"
	case "global":
		return "https://www.jying.top"
	}
	return ""
}

func (cfg Config) Valid() bool {
	if cfg.BaseURL() == "" || cfg.APIKey == "" || len(cfg.APIKey) > 512 {
		return false
	}
	for _, c := range cfg.APIKey {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

type Client struct {
	http *http.Client
}

func New() *Client {
	return &Client{http: &http.Client{
		Transport: netproxy.Transport("jying"),
		Timeout:   18 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			origin := via[0].URL
			if len(via) > 3 || req.URL.User != nil || req.URL.Scheme != origin.Scheme || !strings.EqualFold(req.URL.Host, origin.Host) {
				return ErrUpstream
			}
			// 重定向同样占用一次上游请求间隔。
			return Wait(req.Context(), Interval)
		},
	}}
}

func Wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TimeoutError 只记录已校验的路线和阶段，不保留原始错误、请求地址或凭据。
type TimeoutError struct {
	route string
	phase string
}

func (e *TimeoutError) Unwrap() error { return context.DeadlineExceeded }

func (e *TimeoutError) Error() string {
	site, alternative := "国内路线（jying.top）", "海外主路线"
	if e.route == "global" {
		site, alternative = "海外主路线（www.jying.top）", "国内路线"
	}
	return "聚影" + site + e.phase + "超时。请尝试切换到" + alternative + "，或检查服务器网络和聚影代理设置。"
}

func networkError(ctx context.Context, err error, route, phase string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	var timeout net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &timeout) && timeout.Timeout() {
		return &TimeoutError{route: route, phase: phase}
	}
	return ErrUpstream
}

func (c *Client) request(ctx context.Context, cfg Config, path string, query url.Values, dst any) (bool, error) {
	if !cfg.Valid() {
		return false, ErrInput
	}
	method := http.MethodGet
	var body io.Reader
	if path == "/api/key/v1/checkin/do/" {
		method = http.MethodPost
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.BaseURL()+path, body)
	if err != nil {
		return false, ErrInput
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", cfg.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// 请求写出后才进入等待响应阶段，避免将上游迟迟未响应误报为连接失败。
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{
		GetConn:      func(string) { sent.Store(false) },
		WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) },
	}
	resp, err := c.http.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		phase := "连接或发送请求"
		if sent.Load() {
			phase = "等待响应"
		}
		return false, networkError(ctx, err, cfg.Route, phase)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return false, ErrUnauthorized
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	var meta struct {
		Code         string `json:"code"`
		CheckedToday bool   `json:"checked_today"`
	}
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(data, &meta)
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			return false, &LimitError{Until: retryTime(resp.Header.Get("Retry-After"), time.Now()), Cooldown: meta.Code == "api_key_cooldown"}
		case http.StatusForbidden:
			if meta.Code == "api_key_disabled" {
				return false, ErrDisabled
			}
		}
	}
	if err != nil {
		return false, networkError(ctx, err, cfg.Route, "读取响应")
	}
	duplicate := method == http.MethodPost && resp.StatusCode == http.StatusBadRequest && meta.CheckedToday
	if len(data) > maxBytes || resp.StatusCode != http.StatusOK && !duplicate || json.Unmarshal(data, dst) != nil {
		return false, ErrUpstream
	}
	// 只检查已解码、会使用的字段，拦截上游把密钥（包括 JSON 转义形式）回显到成功响应的情况。
	encoded, err := json.Marshal(dst)
	key, _ := json.Marshal(cfg.APIKey)
	if err != nil || bytes.Contains(encoded, key[1:len(key)-1]) {
		return false, ErrUpstream
	}
	return duplicate, nil
}

type Checkin struct {
	Status            string `json:"status"`
	CheckedToday      *bool  `json:"checked_today"`
	MyTotalDays       int    `json:"my_total_days"`
	RewardPoints      int    `json:"reward_points"`
	Today             string `json:"today"`
	NextResetAt       string `json:"next_reset_at"`
	TodayCheckinCount int    `json:"today_checkin_count"`
	TotalCheckinUsers int    `json:"total_checkin_users"`
	PointsAwarded     int    `json:"points_awarded"`
	Message           string `json:"message"`
	AlreadyChecked    bool   `json:"-"`
}

func (c *Client) Checkin(ctx context.Context, cfg Config, submit bool) (Checkin, error) {
	path := "/api/key/v1/checkin/stats/"
	if submit {
		path = "/api/key/v1/checkin/do/"
	}
	var result Checkin
	duplicate, err := c.request(ctx, cfg, path, nil, &result)
	if err != nil {
		return Checkin{}, err
	}
	if result.CheckedToday == nil || submit && !*result.CheckedToday || !duplicate && result.Status != "" && result.Status != "success" {
		return Checkin{}, ErrUpstream
	}
	result.AlreadyChecked = duplicate
	return result, nil
}

type Movie struct {
	ID             int    `json:"id"`
	Title          string `json:"title"`
	OriginalTitle  string `json:"original_title"`
	MovieType      string `json:"movie_type"`
	ReleaseYear    int    `json:"release_year"`
	TMDBID         string `json:"tmdb_id"`
	TMDBMediaType  string `json:"tmdb_media_type"`
	IMDBID         string `json:"imdb_id"`
	SeasonCount    *int   `json:"season_count"`
	EpisodeCount   *int   `json:"episode_count"`
	ResourceCount  int    `json:"resource_count"`
	IsPrimaryMatch bool   `json:"is_primary_match"`
}

type MoviePage struct {
	Status    string  `json:"status"`
	PrimaryID int     `json:"primary_movie_id"`
	Results   []Movie `json:"results"`
}

func (c *Client) Movies(ctx context.Context, cfg Config, kind, method, value string) (MoviePage, error) {
	q := url.Values{"page": {"1"}, "page_size": {"20"}}
	switch method {
	case "tmdb":
		q.Set("tmdb_id", value)
		q.Set("media_type", kind)
	case "imdb":
		q.Set("imdb_id", value)
	case "title", "original":
		q.Set("q", value)
		q.Set("type", kind)
	default:
		return MoviePage{}, ErrInput
	}
	var page MoviePage
	if _, err := c.request(ctx, cfg, "/api/read/v1/movies/", q, &page); err != nil {
		return MoviePage{}, err
	}
	if page.Status != "success" || page.Results == nil {
		return MoviePage{}, ErrUpstream
	}
	return page, nil
}

func (c *Client) Resources(ctx context.Context, cfg Config, movieID int) (ResourcePage, error) {
	q := url.Values{"page": {"1"}, "page_size": {"50"}, "include_specs": {"true"}}
	var page ResourcePage
	if _, err := c.request(ctx, cfg, "/api/read/v1/movie/"+strconv.Itoa(movieID)+"/resources/", q, &page); err != nil {
		return ResourcePage{}, err
	}
	if page.Status != "success" || page.MovieID != movieID || page.Resources == nil {
		return ResourcePage{}, ErrUpstream
	}
	return page, nil
}
