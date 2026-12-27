package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/netproxy"
)

var ErrInput = errors.New("看板查询参数无效")
var ErrNotConfigured = errors.New("请先在根目录 .env 中填写 TMDB_API_KEY 并重启后端")
var ErrNotFound = errors.New("未找到对应的影视或季信息")

var errResponseTooLarge = errors.New("TMDB 响应超过大小限制")

const defaultResponseLimit = 2 << 20
const tvDetailResponseLimit = 8 << 20
const seasonResponseLimit = 8 << 20

type cachedResponse struct {
	data    []byte
	expires time.Time
}

// Client 只访问固定的 TMDB API，密钥不会出现在对外响应或错误信息中。
type Client struct {
	key   string
	http  *http.Client
	base  string
	mu    sync.Mutex
	cache map[string]cachedResponse
}

func New(key string) *Client {
	return &Client{key: strings.TrimSpace(key), base: "https://api.themoviedb.org/3", http: &http.Client{Transport: netproxy.Transport("tmdb"), Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, cache: make(map[string]cachedResponse)}
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}
type Item struct {
	ID            int     `json:"id"`
	Kind          string  `json:"kind"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"originalTitle"`
	Overview      string  `json:"overview"`
	PosterURL     string  `json:"posterUrl"`
	Date          string  `json:"date"`
	Rating        float64 `json:"rating"`
	Votes         int     `json:"votes"`
}
type Page struct {
	Items      []Item `json:"items"`
	Page       int    `json:"page"`
	TotalPages int    `json:"totalPages"`
	Total      int    `json:"total"`
}
type Options struct {
	Kind, Category, Genre, Region, Year, Sort, Query string
	Page                                             int
}

func validKind(kind string) bool { return kind == "tv" || kind == "movie" }

type freshKey struct{}

// WithFresh 用于手动刷新，跳过客户端的短期内存缓存。
func WithFresh(ctx context.Context) context.Context { return context.WithValue(ctx, freshKey{}, true) }
func WantsFresh(ctx context.Context) bool           { value, _ := ctx.Value(freshKey{}).(bool); return value }

func (c *Client) get(ctx context.Context, endpoint string, query url.Values, target any) error {
	return c.getLimited(ctx, endpoint, query, target, defaultResponseLimit)
}

func (c *Client) getLimited(ctx context.Context, endpoint string, query url.Values, target any, limit int64) error {
	if c.key == "" {
		return ErrNotConfigured
	}
	cacheKey := endpoint + "?" + query.Encode()
	c.mu.Lock()
	cached, ok := c.cache[cacheKey]
	c.mu.Unlock()
	if ok && !WantsFresh(ctx) && time.Now().Before(cached.expires) {
		if err := json.Unmarshal(cached.data, target); err != nil {
			return fmt.Errorf("解析 TMDB 缓存失败")
		}
		return nil
	}
	query.Set("api_key", c.key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return fmt.Errorf("创建 TMDB 请求失败")
	}
	req.Header.Set("Accept", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return requestError(ctx, err, "无法连接 TMDB，请检查后端网络")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		switch response.StatusCode {
		case 404:
			return ErrNotFound
		case 401, 403:
			return fmt.Errorf("TMDB 密钥无效或无权访问，请检查 TMDB_API_KEY")
		case 429:
			return fmt.Errorf("TMDB 请求过于频繁，请稍后重试")
		default:
			return fmt.Errorf("TMDB 返回 HTTP %d，请稍后重试", response.StatusCode)
		}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return requestError(ctx, err, "读取 TMDB 响应失败")
	}
	if int64(len(data)) > limit {
		return errResponseTooLarge
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("TMDB 返回的数据格式不正确")
	}
	// 长剧详情和长季由服务层缓存归一化后的数据，这里不保留大型原始响应。
	if len(data) > defaultResponseLimit {
		return nil
	}
	c.mu.Lock()
	// 有界缓存限制 NAS 内存占用，只缓存成功请求五分钟。
	if len(c.cache) >= 128 {
		for key, value := range c.cache {
			if time.Now().After(value.expires) {
				delete(c.cache, key)
			}
		}
		if len(c.cache) >= 128 {
			for key := range c.cache {
				delete(c.cache, key)
				break
			}
		}
	}
	c.cache[cacheKey] = cachedResponse{data: data, expires: time.Now().Add(5 * time.Minute)}
	c.mu.Unlock()
	return nil
}

// 只保留超时、取消类别，避免上游错误中的请求地址泄漏密钥。
func requestError(ctx context.Context, err error, message string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("TMDB 请求超时: %w", context.DeadlineExceeded)
	}
	return errors.New(message)
}

func (c *Client) Genres(ctx context.Context, kind string) ([]Genre, error) {
	if !validKind(kind) {
		return nil, ErrInput
	}
	var result struct {
		Genres []Genre `json:"genres"`
	}
	if err := c.get(ctx, "/genre/"+kind+"/list", url.Values{"language": {"zh-CN"}}, &result); err != nil {
		return nil, err
	}
	if result.Genres == nil {
		return nil, fmt.Errorf("TMDB 未返回类型列表")
	}
	return result.Genres, nil
}

// ValidSearchYear 限定搜索可用的年份，允许已建档的未来两年作品。
func ValidSearchYear(value string) bool {
	year, err := strconv.Atoi(value)
	return len(value) == 4 && err == nil && year >= 1900 && year <= time.Now().Year()+2
}

func optionsQuery(options Options) (string, url.Values, error) {
	if (!validKind(options.Kind) && !(options.Kind == "multi" && strings.TrimSpace(options.Query) != "")) || options.Page < 1 || options.Page > 500 {
		return "", nil, ErrInput
	}
	query := url.Values{"language": {"zh-CN"}, "page": {strconv.Itoa(options.Page)}, "include_adult": {"false"}}
	if options.Category != "" && (!validKind(options.Kind) || options.Query != "") {
		return "", nil, ErrInput
	}
	if options.Query != "" {
		if len([]rune(options.Query)) > 100 || options.Genre != "" || options.Region != "" || options.Sort != "" {
			return "", nil, ErrInput
		}
		if options.Year != "" {
			if !validKind(options.Kind) || !ValidSearchYear(options.Year) {
				return "", nil, ErrInput
			}
			field := "year"
			if options.Kind == "tv" {
				field = "first_air_date_year"
			}
			query.Set(field, options.Year)
		}
		query.Set("query", options.Query)
		return "/search/" + options.Kind, query, nil
	}
	if options.Genre != "" {
		id, err := strconv.Atoi(options.Genre)
		if err != nil || id < 1 || id > 99999 {
			return "", nil, ErrInput
		}
		query.Set("with_genres", strconv.Itoa(id))
	}
	// 类别在上游查询中筛选，保留 TMDB 的准确总数与分页。逗号取交集，竖线取并集。
	categoryGenres := ""
	switch options.Category {
	case "":
	case "series":
		if options.Kind != "tv" {
			return "", nil, ErrInput
		}
		query.Set("without_genres", "16,99,10764,10767,10763")
		for _, excluded := range []string{"16", "99", "10764", "10767", "10763"} {
			if query.Get("with_genres") == excluded {
				return "", nil, ErrInput
			}
		}
	case "film":
		if options.Kind != "movie" {
			return "", nil, ErrInput
		}
		query.Set("without_genres", "16,99")
		if genre := query.Get("with_genres"); genre == "16" || genre == "99" {
			return "", nil, ErrInput
		}
	case "animation":
		categoryGenres = "16"
	case "documentary":
		categoryGenres = "99"
	case "variety":
		if options.Kind != "tv" {
			return "", nil, ErrInput
		}
		categoryGenres = "10764|10767"
	default:
		return "", nil, ErrInput
	}
	if categoryGenres != "" {
		genre := query.Get("with_genres")
		if genre == "" || genre == categoryGenres {
			query.Set("with_genres", categoryGenres)
		} else {
			query.Set("with_genres", categoryGenres+","+genre)
		}
	}
	regions := map[string]string{"CN": "CN", "HK": "HK", "TW": "TW", "JP": "JP", "KR": "KR", "TH": "TH", "western": "US|GB|FR|DE|CA|AU"}
	if options.Region != "" {
		region, ok := regions[options.Region]
		if !ok {
			return "", nil, ErrInput
		}
		query.Set("with_origin_country", region)
	}
	dateField, yearField := "first_air_date", "first_air_date_year"
	if options.Kind == "movie" {
		dateField, yearField = "primary_release_date", "primary_release_year"
	}
	if options.Year != "" {
		year, err := strconv.Atoi(options.Year)
		if err != nil || year < 1900 || year > time.Now().Year() {
			return "", nil, ErrInput
		}
		query.Set(yearField, strconv.Itoa(year))
	}
	query.Set(dateField+".lte", time.Now().Format("2006-01-02"))
	switch options.Sort {
	case "", "popular":
		query.Set("sort_by", "popularity.desc")
	case "latest":
		query.Set("sort_by", dateField+".desc")
	case "rating":
		query.Set("sort_by", "vote_average.desc")
		query.Set("vote_count.gte", "100")
	default:
		return "", nil, ErrInput
	}
	return "/discover/" + options.Kind, query, nil
}

func posterURL(path string) string {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?\\#") {
		return ""
	}
	for _, r := range strings.TrimPrefix(path, "/") {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return ""
		}
	}
	return "https://image.tmdb.org/t/p/w342" + path
}

func (c *Client) Browse(ctx context.Context, options Options) (*Page, error) {
	options.Query = strings.TrimSpace(options.Query)
	endpoint, query, err := optionsQuery(options)
	if err != nil {
		return nil, err
	}
	return c.readPage(ctx, options.Kind, endpoint, query)
}

// 看板和相关推荐共用列表归一化、海报地址校验及缓存。
func (c *Client) readPage(ctx context.Context, kind, endpoint string, query url.Values) (*Page, error) {
	var result struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
		Total      int `json:"total_results"`
		Results    []struct {
			MediaType     string  `json:"media_type"`
			ID            int     `json:"id"`
			Name          string  `json:"name"`
			Title         string  `json:"title"`
			OriginalName  string  `json:"original_name"`
			OriginalTitle string  `json:"original_title"`
			Overview      string  `json:"overview"`
			Poster        string  `json:"poster_path"`
			AirDate       string  `json:"first_air_date"`
			ReleaseDate   string  `json:"release_date"`
			Rating        float64 `json:"vote_average"`
			Votes         int     `json:"vote_count"`
			Adult         bool    `json:"adult"`
		} `json:"results"`
	}
	if err := c.get(ctx, endpoint, query, &result); err != nil {
		return nil, err
	}
	if result.Results == nil || result.Page < 1 {
		return nil, fmt.Errorf("TMDB 未返回有效列表")
	}
	page := &Page{Items: make([]Item, 0, len(result.Results)), Page: result.Page, Total: result.Total, TotalPages: min(result.TotalPages, 500)}
	for _, entry := range result.Results {
		itemKind := kind
		if kind == "multi" {
			itemKind = entry.MediaType
		}
		// 聚合搜索沿用上游相关度和分页，只展示电影与剧集，过滤人物结果。
		if !validKind(itemKind) {
			continue
		}
		if entry.Adult || entry.ID <= 0 {
			continue
		}
		title, original, date := entry.Name, entry.OriginalName, entry.AirDate
		if itemKind == "movie" {
			title, original, date = entry.Title, entry.OriginalTitle, entry.ReleaseDate
		}
		if title == "" {
			title = original
		}
		if title == "" {
			title = "未命名"
		}
		page.Items = append(page.Items, Item{ID: entry.ID, Kind: itemKind, Title: title, OriginalTitle: original, Overview: entry.Overview, PosterURL: posterURL(entry.Poster), Date: date, Rating: entry.Rating, Votes: entry.Votes})
	}
	return page, nil
}
