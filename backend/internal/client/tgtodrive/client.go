package tgtodrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"strm115/backend/internal/client/nanshare"
	"strm115/backend/internal/netproxy"
)

var (
	ErrInput        = errors.New("TgtoDrive 配置或请求参数无效")
	ErrUnauthorized = errors.New("TgtoDrive 会话已失效，请重新验证")
	ErrAuth         = errors.New("TgtoDrive 鉴权失败，请检查登录凭据")
	ErrUpstream     = errors.New("TgtoDrive 请求失败，请检查服务状态")
)

type Client struct {
	base, token, cookie string
}

func NormalizeBaseURL(value string) (string, error) {
	base, err := nanshare.NormalizeBaseURL(value)
	if err != nil || strings.ContainsAny(value, "\r\n") {
		return "", ErrInput
	}
	return base, nil
}

func New(base, token, cookie string) *Client {
	return &Client{base: base, token: token, cookie: cookie}
}

var direct = &http.Client{
	Transport: netproxy.DirectTransport(),
	Timeout:   30 * time.Second,
	// 不向重定向目标转发凭据或重放解锁请求。
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *Client) request(ctx context.Context, path string, body, result any) error {
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return ErrInput
		}
		method, reader = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api"+path, reader)
	if err != nil {
		return ErrInput
	}
	req.Header.Set("Content-Type", "application/json")
	if path != "/login" {
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		} else {
			req.Header.Set("Cookie", c.cookie)
		}
	}
	resp, err := direct.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return ErrUpstream
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrAuth
	case http.StatusOK:
	default:
		return ErrUpstream
	}
	var envelope struct {
		Success bool `json:"success"`
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &envelope) != nil {
		return ErrUpstream
	}
	if path == "/login" {
		var session http.Request
		session.Header = make(http.Header)
		for _, cookie := range resp.Cookies() {
			if cookie.Value != "" && cookie.MaxAge >= 0 {
				session.AddCookie(cookie)
			}
		}
		if !envelope.Success || session.Header.Get("Cookie") == "" {
			return ErrAuth
		}
		c.cookie = session.Header.Get("Cookie")
		return nil
	}
	if !envelope.Success || json.Unmarshal(data, result) != nil {
		return ErrUpstream
	}
	return nil
}

func (c *Client) Login(ctx context.Context, username, password string) (string, error) {
	err := c.request(ctx, "/login", map[string]string{"username": username, "password": password}, nil)
	if err != nil {
		return "", err
	}
	return c.cookie, nil
}

type Status struct {
	Authorized bool  `json:"authorized"`
	Available  *bool `json:"status_available"`
	User       struct {
		ID             json.Number `json:"id"`
		Username       string      `json:"username"`
		Nickname       string      `json:"nickname"`
		Points         *int        `json:"points"`
		CheckedInToday bool        `json:"checked_in_today"`
	} `json:"user"`
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var result Status
	err := c.request(ctx, "/re0/status", nil, &result)
	return result, err
}

type SearchInput struct {
	Kind          string `json:"kind"`
	TMDBID        int64  `json:"tmdbId"`
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle"`
	Year          string `json:"year"`
	Refresh       bool   `json:"refresh"`
}

type item struct {
	Provider       string   `json:"provider"`
	LinkType       string   `json:"link_type"`
	Slug           string   `json:"slug"`
	Key            string   `json:"item_key"`
	Title          string   `json:"title"`
	Remark         string   `json:"remark"`
	Body           string   `json:"message_body"`
	Text           string   `json:"message_text"`
	ResolutionTags []string `json:"resolution_tags"`
	Resolution     string   `json:"resolution"`
	SourceTags     []string `json:"source_tags"`
	Quality        string   `json:"quality"`
	Size           string   `json:"size"`
	Sharer         string   `json:"sharer"`
	Published      string   `json:"published_at"`
	Languages      []string `json:"subtitle_languages"`
	Subtitles      []string `json:"subtitle_types"`
	PointsKnown    bool     `json:"points_known"`
	Points         *int     `json:"unlock_points"`
	Unlocked       bool     `json:"is_unlocked"`
	Users          int      `json:"unlocked_users_count"`
	Official       bool     `json:"is_official"`
	Validity       string   `json:"validate_status"`
}

func first(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func tags(values []string, fallback string) []string {
	if len(values) == 0 && fallback != "" {
		return []string{fallback}
	}
	return values
}

func (c *Client) Search(ctx context.Context, in SearchInput) ([]nanshare.Resource, error) {
	if (in.Kind != "movie" && in.Kind != "tv") || in.TMDBID < 1 || in.TMDBID > 9007199254740991 {
		return nil, ErrInput
	}
	var response struct {
		Data struct {
			Items  []item            `json:"items"`
			Errors []json.RawMessage `json:"errors"`
		} `json:"data"`
	}
	body := map[string]any{"media_type": in.Kind, "tmdb_id": in.TMDBID, "title": in.Title, "original_title": in.OriginalTitle, "year": in.Year, "sources": []string{"re0"}}
	if err := c.request(ctx, "/media/resources/search", body, &response); err != nil {
		return nil, err
	}
	if response.Data.Items == nil || (len(response.Data.Errors) > 0 && len(response.Data.Items) == 0) {
		return nil, ErrUpstream
	}
	items := make([]nanshare.Resource, 0, len(response.Data.Items))
	seen := make(map[string]bool)
	for _, v := range response.Data.Items {
		slug := strings.TrimSpace(v.Slug)
		if !strings.EqualFold(v.Provider, "115") || (v.LinkType != "" && v.LinkType != "share") || slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		remark := first(v.Remark, v.Body, v.Text)
		if !v.PointsKnown || (v.Points != nil && *v.Points < 0) {
			v.Points = nil
		}
		items = append(items, nanshare.Resource{
			Source: "re0", Key: first(v.Key, slug), Slug: slug, PanType: "115", Title: v.Title,
			Remark: remark, Name: first(remark, v.Title), Resolution: tags(v.ResolutionTags, v.Resolution),
			Sources: tags(v.SourceTags, v.Quality), Size: v.Size, Publisher: v.Sharer, PublishedAt: v.Published,
			SubtitleLanguage: v.Languages, SubtitleType: v.Subtitles, Points: v.Points, Unlocked: v.Unlocked,
			UnlockedUsers: v.Users, Official: v.Official, Validity: v.Validity,
		})
	}
	return items, nil
}

func (c *Client) CopyLink(ctx context.Context, slug string) (string, error) {
	var response struct {
		Data struct {
			ShareURL string `json:"share_url"`
		} `json:"data"`
	}
	err := c.request(ctx, "/media/resources/copy-link", map[string]string{"source": "re0", "provider": "115", "slug": slug}, &response)
	return response.Data.ShareURL, err
}
