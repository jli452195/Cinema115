package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/jying"
	"strm115/backend/internal/client/tmdb"
)

type JyingConfigInput = jying.Config

var (
	ErrJyingWaitTimeout     = fmt.Errorf("等待聚影请求名额: %w", context.DeadlineExceeded)
	ErrJyingMetadataTimeout = fmt.Errorf("读取聚影搜索所需的 TMDB 详情: %w", context.DeadlineExceeded)
)

func jyingWaitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrJyingWaitTimeout
	}
	return err
}

type JyingConfigView struct {
	Route         string `json:"route"`
	BaseURL       string `json:"baseUrl"`
	Configured    bool   `json:"configured"`
	APIKeyMasked  string `json:"apiKeyMasked"`
	CooldownUntil string `json:"cooldownUntil"`
}

type JyingCheckinStatus struct {
	CheckedToday      bool   `json:"checkedToday"`
	MyTotalDays       int    `json:"myTotalDays"`
	Today             string `json:"today"`
	NextResetAt       string `json:"nextResetAt"`
	TodayCheckinCount int    `json:"todayCheckinCount"`
	TotalCheckinUsers int    `json:"totalCheckinUsers"`
}
type JyingCheckinStats struct {
	JyingCheckinStatus
	RewardPoints int `json:"rewardPoints"`
}
type JyingCheckinResult struct {
	JyingCheckinStatus
	AlreadyChecked bool   `json:"alreadyChecked"`
	PointsAwarded  int    `json:"pointsAwarded"`
	Message        string `json:"message"`
}

type JyingSearchInput struct {
	Kind    string                                                   `json:"kind"`
	TMDBID  string                                                   `json:"tmdbId"`
	MovieID int                                                      `json:"movieId"`
	Refresh bool                                                     `json:"refresh"`
	Details func(context.Context, string, int) (*tmdb.Detail, error) `json:"-"`
}

type JyingCandidate struct {
	ID             int    `json:"id"`
	Title          string `json:"title"`
	OriginalTitle  string `json:"originalTitle"`
	MovieType      string `json:"movieType"`
	ReleaseYear    int    `json:"releaseYear"`
	ResourceCount  int    `json:"resourceCount"`
	IsPrimaryMatch bool   `json:"isPrimaryMatch"`
	WebURL         string `json:"webUrl"`
}
type JyingMovie struct {
	JyingCandidate
	TMDBID        string `json:"tmdbId"`
	TMDBMediaType string `json:"tmdbMediaType"`
	IMDBID        string `json:"imdbId"`
	SeasonCount   *int   `json:"seasonCount"`
	EpisodeCount  *int   `json:"episodeCount"`
}

type JyingSearchResult struct {
	MatchedBy           string           `json:"matchedBy"`
	Query               string           `json:"query"`
	Movie               *JyingMovie      `json:"movie"`
	Candidates          []JyingCandidate `json:"candidates"`
	Resources           []jying.Resource `json:"resources"`
	AvailableSpecBadges []jying.Badge    `json:"availableSpecBadges"`
	HasMore             bool             `json:"hasMore"`
	TotalResources      int              `json:"totalResources"`
	Cached              bool             `json:"cached"`
	CacheExpiresAt      time.Time        `json:"cacheExpiresAt"`
}

func jyingCopyValue[T any](p *T) *T {
	if p == nil {
		return nil
	}
	value := *p
	return &value
}

// 缓存中的候选及规格切片不与调用方共享可写数据。
func (r JyingSearchResult) clone() JyingSearchResult {
	r.Movie = jyingCopyValue(r.Movie)
	if r.Movie != nil {
		r.Movie.SeasonCount = jyingCopyValue(r.Movie.SeasonCount)
		r.Movie.EpisodeCount = jyingCopyValue(r.Movie.EpisodeCount)
	}
	r.Candidates = slices.Clone(r.Candidates)
	r.AvailableSpecBadges = slices.Clone(r.AvailableSpecBadges)
	r.Resources = slices.Clone(r.Resources)
	for i := range r.Resources {
		item := &r.Resources[i]
		item.MatchScore = jyingCopyValue(item.MatchScore)
		item.Specs.Audio = slices.Clone(item.Specs.Audio)
		item.SpecBadges = slices.Clone(item.SpecBadges)
		item.SpecBadgeItems = slices.Clone(item.SpecBadgeItems)
	}
	return r
}

type jyingClient interface {
	Checkin(context.Context, jying.Config, bool) (jying.Checkin, error)
	Movies(context.Context, jying.Config, string, string, string) (jying.MoviePage, error)
	Resources(context.Context, jying.Config, int) (jying.ResourcePage, error)
}

type jyingMatches struct {
	method, query string
	movies        []JyingMovie
	primary       int
}
type jyingCacheKey struct {
	work    string
	movieID int
}
type jyingCacheEntry struct {
	matches *jyingMatches
	result  JyingSearchResult
}

type JyingService struct {
	// 读配置不等待网络。所有写入和搜索持有同一个令牌，避免换配置时混用凭据、写回旧缓存。
	mu       sync.RWMutex
	config   jying.Config
	limit    *jying.LimitError
	gate     chan struct{}
	store    *SessionStore
	client   jyingClient
	interval time.Duration
	last     time.Time
	cache    map[jyingCacheKey]jyingCacheEntry
}

func NewJyingService(store *SessionStore) (*JyingService, error) {
	cfg := jying.Config{Route: "cn"}
	if raw := store.Value(); raw != "" {
		if json.Unmarshal([]byte(raw), &cfg) != nil || !cfg.Valid() {
			return nil, errors.New("聚影配置无法解析")
		}
	}
	return &JyingService{
		config: cfg, gate: make(chan struct{}, 1), store: store, client: jying.New(),
		interval: jying.Interval, cache: make(map[jyingCacheKey]jyingCacheEntry),
	}, nil
}

func (s *JyingService) View() JyingConfigView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.config
	v := JyingConfigView{Route: cfg.Route, BaseURL: cfg.BaseURL(), Configured: cfg.APIKey != ""}
	if v.Configured {
		v.APIKeyMasked = "********"
		if len(cfg.APIKey) > 4 {
			v.APIKeyMasked += cfg.APIKey[len(cfg.APIKey)-4:]
		}
	}
	if s.limit != nil && s.limit.Until.After(time.Now()) {
		v.CooldownUntil = s.limit.Until.UTC().Format(time.RFC3339Nano)
	}
	return v
}

func (s *JyingService) acquire(ctx context.Context) error {
	select {
	case s.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.release()
			return jyingWaitError(err)
		}
		return nil
	case <-ctx.Done():
		return jyingWaitError(ctx.Err())
	}
}
func (s *JyingService) release() { <-s.gate }

func (s *JyingService) ready() error {
	if s.config.APIKey == "" {
		return jying.ErrNotConfigured
	}
	if s.limit != nil && s.limit.Until.After(time.Now()) {
		return s.limit
	}
	return nil
}

// 在同一搜索的每次回退、资源拉取以及配置验证、签到之间都留出请求间隔。
func jyingCall[T any](ctx context.Context, s *JyingService, call func() (T, error)) (T, error) {
	var zero T
	if s.limit != nil && s.limit.Until.After(time.Now()) {
		return zero, s.limit
	}
	if err := jying.Wait(ctx, s.interval-time.Since(s.last)); err != nil {
		return zero, jyingWaitError(err)
	}
	value, err := call()
	s.last = time.Now()
	var limit *jying.LimitError
	if errors.As(err, &limit) {
		s.mu.Lock()
		s.limit = limit
		s.mu.Unlock()
	}
	return value, err
}

func (s *JyingService) save(cfg jying.Config) (JyingConfigView, error) {
	raw := ""
	if cfg.APIKey != "" {
		data, err := json.Marshal(cfg)
		if err != nil {
			return JyingConfigView{}, fmt.Errorf("编码聚影配置: %w", err)
		}
		raw = string(data)
	}
	if err := s.store.Save(raw); err != nil {
		return JyingConfigView{}, fmt.Errorf("保存聚影配置: %w", err)
	}
	clear(s.cache)
	s.mu.Lock()
	s.config, s.limit = cfg, nil
	s.mu.Unlock()
	return s.View(), nil
}

func (s *JyingService) Configure(ctx context.Context, cfg JyingConfigInput) (JyingConfigView, error) {
	if err := s.acquire(ctx); err != nil {
		return JyingConfigView{}, err
	}
	defer s.release()
	if cfg.APIKey == "" {
		cfg.APIKey = s.config.APIKey
	}
	if !cfg.Valid() {
		return JyingConfigView{}, jying.ErrInput
	}
	_, err := jyingCall(ctx, s, func() (jying.Checkin, error) { return s.client.Checkin(ctx, cfg, false) })
	if err != nil {
		return JyingConfigView{}, err
	}
	if err = ctx.Err(); err != nil {
		return JyingConfigView{}, err
	}
	return s.save(cfg)
}

func (s *JyingService) Clear(ctx context.Context) (JyingConfigView, error) {
	if err := s.acquire(ctx); err != nil {
		return JyingConfigView{}, err
	}
	defer s.release()
	return s.save(jying.Config{Route: "cn"})
}

func (s *JyingService) checkin(ctx context.Context, submit bool) (JyingCheckinStatus, jying.Checkin, error) {
	if err := s.acquire(ctx); err != nil {
		return JyingCheckinStatus{}, jying.Checkin{}, err
	}
	defer s.release()
	if err := s.ready(); err != nil {
		return JyingCheckinStatus{}, jying.Checkin{}, err
	}
	raw, err := jyingCall(ctx, s, func() (jying.Checkin, error) { return s.client.Checkin(ctx, s.config, submit) })
	if err != nil {
		return JyingCheckinStatus{}, jying.Checkin{}, err
	}
	status := JyingCheckinStatus{
		CheckedToday: *raw.CheckedToday, MyTotalDays: raw.MyTotalDays,
		Today: raw.Today, NextResetAt: raw.NextResetAt,
		TodayCheckinCount: raw.TodayCheckinCount, TotalCheckinUsers: raw.TotalCheckinUsers,
	}
	return status, raw, nil
}

func (s *JyingService) Stats(ctx context.Context) (JyingCheckinStats, error) {
	status, raw, err := s.checkin(ctx, false)
	return JyingCheckinStats{JyingCheckinStatus: status, RewardPoints: raw.RewardPoints}, err
}

func (s *JyingService) Checkin(ctx context.Context) (JyingCheckinResult, error) {
	status, raw, err := s.checkin(ctx, true)
	return JyingCheckinResult{JyingCheckinStatus: status, AlreadyChecked: raw.AlreadyChecked, Message: raw.Message, PointsAwarded: raw.PointsAwarded}, err
}

func (s *JyingService) find(ctx context.Context, input JyingSearchInput, id int) (*jyingMatches, error) {
	metaCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	detail, err := input.Details(metaCtx, input.Kind, id)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, ErrJyingMetadataTimeout
	}
	if err != nil {
		return nil, err
	}
	if detail == nil {
		return nil, jying.ErrUpstream
	}
	title, original := strings.TrimSpace(detail.Title), strings.TrimSpace(detail.OriginalTitle)
	if original == title {
		original = ""
	}
	queries := []struct{ method, value string }{
		{"tmdb", input.TMDBID}, {"imdb", strings.TrimSpace(detail.IMDBID)}, {"title", title}, {"original", original},
	}
	for _, q := range queries {
		if q.value == "" {
			continue
		}
		page, err := jyingCall(ctx, s, func() (jying.MoviePage, error) { return s.client.Movies(ctx, s.config, input.Kind, q.method, q.value) })
		if err != nil {
			return nil, err
		}
		if len(page.Results) == 0 {
			continue
		}
		match := &jyingMatches{method: q.method, query: q.value, movies: make([]JyingMovie, 0, len(page.Results))}
		for _, m := range page.Results {
			if m.ID <= 0 {
				return nil, jying.ErrUpstream
			}
			primary := m.ID == page.PrimaryID || page.PrimaryID == 0 && m.IsPrimaryMatch
			if primary && match.primary == 0 {
				match.primary = m.ID
			}
			candidate := JyingCandidate{ID: m.ID, Title: m.Title, OriginalTitle: m.OriginalTitle, MovieType: m.MovieType, ReleaseYear: m.ReleaseYear,
				ResourceCount: m.ResourceCount, IsPrimaryMatch: primary, WebURL: s.config.BaseURL() + "/movie/" + strconv.Itoa(m.ID)}
			match.movies = append(match.movies, JyingMovie{JyingCandidate: candidate, TMDBID: m.TMDBID, TMDBMediaType: m.TMDBMediaType, IMDBID: m.IMDBID,
				SeasonCount: m.SeasonCount, EpisodeCount: m.EpisodeCount})
		}
		if match.primary == 0 {
			match.primary = match.movies[0].ID
		}
		return match, nil
	}
	return &jyingMatches{}, nil
}

func (s *JyingService) cachedMatches(work string) *jyingMatches {
	now := time.Now()
	var matches *jyingMatches
	for key, entry := range s.cache {
		if !entry.result.CacheExpiresAt.After(now) {
			delete(s.cache, key)
			continue
		}
		if key.work == work {
			matches = entry.matches
		}
	}
	return matches
}

func (s *JyingService) remember(key jyingCacheKey, matches *jyingMatches, result JyingSearchResult) {
	// 重新匹配后移除同一作品的旧候选，确保后续切换只允许本轮查到的影片。
	for k, entry := range s.cache {
		if k.work == key.work && entry.matches != matches {
			delete(s.cache, k)
		}
	}
	if _, exists := s.cache[key]; !exists && len(s.cache) >= 128 {
		var oldest jyingCacheKey
		var earliest time.Time
		for k, e := range s.cache {
			if earliest.IsZero() || e.result.CacheExpiresAt.Before(earliest) {
				oldest, earliest = k, e.result.CacheExpiresAt
			}
		}
		delete(s.cache, oldest)
	}
	s.cache[key] = jyingCacheEntry{matches: matches, result: result}
}

func (s *JyingService) Search(ctx context.Context, input JyingSearchInput) (JyingSearchResult, error) {
	var result JyingSearchResult
	id, err := strconv.Atoi(input.TMDBID)
	if err != nil || id <= 0 || input.TMDBID != strconv.Itoa(id) || input.Kind != "movie" && input.Kind != "tv" || input.MovieID < 0 || input.Details == nil {
		return result, jying.ErrInput
	}
	if err = s.acquire(ctx); err != nil {
		return result, err
	}
	defer s.release()
	if err = s.ready(); err != nil {
		return result, err
	}
	key := jyingCacheKey{work: input.Kind + ":" + input.TMDBID, movieID: input.MovieID}
	matches := s.cachedMatches(key.work)
	if matches == nil || input.Refresh && input.MovieID == 0 {
		matches, err = s.find(ctx, input, id)
		if err != nil {
			return result, err
		}
	}
	if key.movieID == 0 {
		key.movieID = matches.primary
	}
	if entry, ok := s.cache[key]; ok && !input.Refresh {
		result = entry.result.clone()
		result.Cached = true
		return result, nil
	}
	result = JyingSearchResult{MatchedBy: matches.method, Query: matches.query, Candidates: make([]JyingCandidate, 0, len(matches.movies)),
		Resources: []jying.Resource{}, AvailableSpecBadges: []jying.Badge{}}
	for _, m := range matches.movies {
		result.Candidates = append(result.Candidates, m.JyingCandidate)
		if m.ID == key.movieID {
			result.Movie = &m
		}
	}
	ttl := 3 * time.Minute
	if key.movieID > 0 {
		if result.Movie == nil {
			return JyingSearchResult{}, jying.ErrInput
		}
		page, err := jyingCall(ctx, s, func() (jying.ResourcePage, error) { return s.client.Resources(ctx, s.config, key.movieID) })
		if err != nil {
			return JyingSearchResult{}, err
		}
		result.Resources = page.Normalized()
		result.AvailableSpecBadges = append(result.AvailableSpecBadges, page.AvailableSpecBadges...)
		result.HasMore = page.HasMore
		result.TotalResources = max(result.Movie.ResourceCount, len(result.Resources))
		if len(result.Resources) > 0 {
			ttl = 15 * time.Minute
		}
	}
	result.CacheExpiresAt = time.Now().UTC().Add(ttl)
	s.remember(key, matches, result)
	return result.clone(), nil
}
