package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/jying"
	"strm115/backend/internal/client/tmdb"
)

type jyingFake struct {
	cfg   jying.Config
	calls []string
	times []time.Time
	fail  error
	match string
	empty bool
}

func (f *jyingFake) record(cfg jying.Config, call string) {
	f.cfg = cfg
	f.calls = append(f.calls, call)
	f.times = append(f.times, time.Now())
}

func (f *jyingFake) Checkin(_ context.Context, cfg jying.Config, submit bool) (jying.Checkin, error) {
	method := "stats"
	if submit {
		method = "checkin"
	}
	f.record(cfg, method)
	return jying.Checkin{CheckedToday: &submit, MyTotalDays: 24, RewardPoints: 5, Today: "2026-12-31", PointsAwarded: 5, Message: "成功"}, f.fail
}

func (f *jyingFake) Movies(_ context.Context, cfg jying.Config, kind, method, q string) (jying.MoviePage, error) {
	f.record(cfg, kind+":"+method+":"+q)
	if method != f.match {
		return jying.MoviePage{}, f.fail
	}
	return jying.MoviePage{PrimaryID: 2, Results: []jying.Movie{{ID: 1, Title: "候选"}, {ID: 2, Title: "主条目", TMDBID: "42", MovieType: kind, ResourceCount: 13}}}, f.fail
}

func (f *jyingFake) Resources(_ context.Context, cfg jying.Config, id int) (jying.ResourcePage, error) {
	f.record(cfg, "resources:"+strconv.Itoa(id))
	if f.empty {
		return jying.ResourcePage{}, f.fail
	}
	return jying.ResourcePage{Resources: []jying.RawResource{{ID: 100 + id, ResourceType: "115", LinkExposed: true, ShareLink: "https://115.com/s/abc", Specs: jying.Specs{Audio: []string{"ddp"}}}},
		AvailableSpecBadges: []jying.Badge{{Code: "4k", Count: 12}}, HasMore: true}, f.fail
}

func jyingFixture(t *testing.T) (*JyingService, *jyingFake) {
	t.Helper()
	store, err := NewSessionStore(filepath.Join(t.TempDir(), "jying-config.enc"), "fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewJyingService(store)
	if err != nil {
		t.Fatal(err)
	}
	f := &jyingFake{match: "tmdb"}
	s.client = f
	s.interval = 0
	return s, f
}

var jyingFixtureConfig = jying.Config{Route: "cn", APIKey: "test-key-XgT8"}

func jyingInput() JyingSearchInput {
	return JyingSearchInput{Kind: "movie", TMDBID: "42", Details: func(context.Context, string, int) (*tmdb.Detail, error) {
		return &tmdb.Detail{Item: tmdb.Item{Title: "标题", OriginalTitle: "Original"}, IMDBID: "tt42"}, nil
	}}
}

func TestJyingEncryptedConfigurationAndValidation(t *testing.T) {
	s, f := jyingFixture(t)
	ctx := context.Background()
	empty := JyingConfigView{Route: "cn", BaseURL: "https://jying.top"}
	if s.View() != empty {
		t.Fatal("默认配置异常")
	}
	if _, err := s.Stats(ctx); !errors.Is(err, jying.ErrNotConfigured) {
		t.Fatal(err)
	}
	for _, cfg := range []jying.Config{{Route: "cn"}, {Route: "http://localhost", APIKey: "abc"}, {Route: "cn", APIKey: "\nabc"}, {Route: "global", APIKey: "abc\x7f"}, {Route: "cn", APIKey: strings.Repeat("a", 513)}} {
		if _, err := s.Configure(ctx, cfg); !errors.Is(err, jying.ErrInput) {
			t.Fatal("非法输入未拦截")
		}
	}
	if len(f.calls) > 0 {
		t.Fatal("无效配置触发上游请求")
	}
	view, err := s.Configure(ctx, jyingFixtureConfig)
	if err != nil || !view.Configured || view.APIKeyMasked != "********XgT8" || f.cfg != jyingFixtureConfig || !slices.Equal(f.calls, []string{"stats"}) {
		t.Fatal("首次保存未验证或脱敏异常", err)
	}
	raw, err := os.ReadFile(s.store.path)
	if err != nil || bytes.Contains(raw, []byte(jyingFixtureConfig.APIKey)) {
		t.Fatal("加密保存失败")
	}
	if _, err = s.Search(ctx, jyingInput()); err != nil {
		t.Fatal(err)
	}
	f.fail = jying.ErrUnauthorized
	if _, err = s.Configure(ctx, jying.Config{Route: "global", APIKey: "wrong-key"}); !errors.Is(err, f.fail) || s.View() != view || len(s.cache) != 1 {
		t.Fatal("鉴权失败覆盖原配置或缓存")
	}
	store, err := NewSessionStore(s.store.path, "fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := NewJyingService(store)
	if err != nil || restored.View() != view || restored.config != jyingFixtureConfig {
		t.Fatal("重启后无法恢复原配置")
	}
	f.fail = nil
	view, err = s.Configure(ctx, jying.Config{Route: "global"})
	if err != nil || view.BaseURL != "https://www.jying.top" || f.cfg.Route != "global" || f.cfg.APIKey != jyingFixtureConfig.APIKey || len(s.cache) != 0 {
		t.Fatal("切换线路没有沿用密钥和清空缓存", err)
	}
	stats, err := s.Stats(ctx)
	if err != nil || stats.CheckedToday || stats.RewardPoints != 5 || stats.MyTotalDays != 24 {
		t.Fatal("读取签到状态失败")
	}
	result, err := s.Checkin(ctx)
	if err != nil || !result.CheckedToday || result.PointsAwarded != 5 || result.Message == "" {
		t.Fatal("签到失败")
	}
	view, err = s.Clear(ctx)
	if err != nil || view != empty || s.store.Value() != "" {
		t.Fatal("清除配置失败")
	}
	if _, err = os.Stat(s.store.path); !os.IsNotExist(err) {
		t.Fatal("密文文件未删除")
	}
}

func TestJyingSearchFallbackCandidatesAndRefresh(t *testing.T) {
	s, f := jyingFixture(t)
	s.config = jyingFixtureConfig
	f.match = "original"
	ctx := context.Background()
	input := jyingInput()
	result, err := s.Search(ctx, input)
	want := []string{"movie:tmdb:42", "movie:imdb:tt42", "movie:title:标题", "movie:original:Original", "resources:2"}
	if err != nil || !slices.Equal(f.calls, want) || result.Movie == nil || result.Movie.ID != 2 || result.MatchedBy != "original" || result.Query != "Original" || result.Cached || result.TotalResources != 13 || !result.HasMore || len(result.Candidates) != 2 || result.Movie.WebURL != "https://jying.top/movie/2" || time.Until(result.CacheExpiresAt).Round(time.Second) != 15*time.Minute {
		t.Fatal("匹配、主条目或缓存时间错误", f.calls, err)
	}
	f.calls = nil
	result.Movie.Title = "不可写回"
	result.Candidates[0].ID = 0
	result.Resources[0].Specs.Audio[0] = ""
	result.AvailableSpecBadges[0].Count = 0
	input.Details = func(context.Context, string, int) (*tmdb.Detail, error) {
		t.Fatal("重复请求 TMDB")
		return nil, nil
	}
	cached, err := s.Search(ctx, input)
	if err != nil || !cached.Cached || len(f.calls) != 0 {
		t.Fatal("缓存未命中")
	}
	if cached.Movie.Title != "主条目" || cached.Candidates[0].ID != 1 || cached.Resources[0].Specs.Audio[0] != "ddp" || cached.AvailableSpecBadges[0].Count != 12 {
		t.Fatal("返回值污染缓存")
	}
	input.MovieID = 999
	if _, err = s.Search(ctx, input); !errors.Is(err, jying.ErrInput) || len(f.calls) != 0 {
		t.Fatal("未拒绝无关的候选编号")
	}
	input.MovieID = 1
	other, err := s.Search(ctx, input)
	if err != nil || other.Movie.ID != 1 || other.Resources[0].ID != 101 || other.Cached || !slices.Equal(f.calls, []string{"resources:1"}) {
		t.Fatal("切换候选重复搜索或资源串用", err)
	}
	input.Refresh = true
	f.empty = true
	other, err = s.Search(ctx, input)
	if err != nil || other.Cached || len(other.Resources) != 0 || time.Until(other.CacheExpiresAt).Round(time.Second) != 3*time.Minute || !slices.Equal(f.calls, []string{"resources:1", "resources:1"}) {
		t.Fatal("未针对指定候选刷新")
	}
	input.Refresh = false
	if other, err = s.Search(ctx, input); err != nil || !other.Cached || len(other.Resources) != 0 {
		t.Fatal("刷新未更新缓存")
	}
	input = jyingInput()
	input.Refresh = true
	f.match = "tmdb"
	f.calls = nil
	if result, err = s.Search(ctx, input); err != nil || result.Cached || result.MatchedBy != "tmdb" || !slices.Equal(f.calls, []string{"movie:tmdb:42", "resources:2"}) || len(s.cache) != 1 {
		t.Fatal("整页刷新未重新匹配")
	}
}

func TestJyingNegativeCacheAndCapacity(t *testing.T) {
	s, f := jyingFixture(t)
	s.config = jyingFixtureConfig
	f.match = ""
	input := jyingInput()
	input.Kind = "tv"
	input.Details = func(context.Context, string, int) (*tmdb.Detail, error) {
		return &tmdb.Detail{Item: tmdb.Item{Title: "A", OriginalTitle: "A"}}, nil
	}
	ctx := context.Background()
	result, err := s.Search(ctx, input)
	if err != nil || result.Movie != nil || result.Resources == nil || result.AvailableSpecBadges == nil || result.Candidates == nil || !slices.Equal(f.calls, []string{"tv:tmdb:42", "tv:title:A"}) || time.Until(result.CacheExpiresAt).Round(time.Second) != 3*time.Minute {
		t.Fatal("空结果格式或去重错误", err)
	}
	raw, _ := json.Marshal(result)
	for _, field := range []string{`"movie":null`, `"resources":[]`, `"availableSpecBadges":[]`, `"candidates":[]`} {
		if !bytes.Contains(raw, []byte(field)) {
			t.Fatal("缺少字段", field)
		}
	}
	if result, err = s.Search(ctx, input); err != nil || !result.Cached {
		t.Fatal("空结果没有缓存")
	}
	for key, entry := range s.cache {
		entry.result.CacheExpiresAt = time.Now().Add(-time.Second)
		s.cache[key] = entry
	}
	if result, err = s.Search(ctx, input); err != nil || result.Cached {
		t.Fatal("缓存未过期")
	}
	for i := 1; i < 135; i++ {
		input.TMDBID = strconv.Itoa(i)
		if _, err = s.Search(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.cache) != 128 {
		t.Fatal("缓存容量异常", len(s.cache))
	}
}

func TestJyingCooldownAndErrorIsolation(t *testing.T) {
	s, f := jyingFixture(t)
	ctx := context.Background()
	s.config = jyingFixtureConfig
	f.fail = jying.ErrUpstream
	if _, err := s.Search(ctx, jyingInput()); !errors.Is(err, f.fail) || len(s.cache) != 0 {
		t.Fatal("错误结果被缓存")
	}
	f.fail = &jying.LimitError{Until: time.Now().Add(time.Minute), Cooldown: true}
	if _, err := s.Search(ctx, jyingInput()); err != f.fail || s.View().CooldownUntil == "" || len(s.cache) != 0 {
		t.Fatal("冷却状态未保存")
	}
	calls := len(f.calls)
	if _, err := s.Configure(ctx, jyingFixtureConfig); err != f.fail {
		t.Fatal(err)
	}
	if _, err := s.Stats(ctx); err != f.fail {
		t.Fatal(err)
	}
	if _, err := s.Checkin(ctx); err != f.fail {
		t.Fatal(err)
	}
	if _, err := s.Search(ctx, jyingInput()); err != f.fail || len(f.calls) != calls {
		t.Fatal("冷却期仍访问上游")
	}
	if view, err := s.Clear(ctx); err != nil || view.CooldownUntil != "" {
		t.Fatal("清除后仍在冷却")
	}
}

func TestJyingGatePacingAndCancellation(t *testing.T) {
	s, f := jyingFixture(t)
	s.config = jyingFixtureConfig
	s.interval = jying.Interval
	ctx := context.Background()
	if err := s.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel()
	if _, err := s.Stats(wait); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrJyingWaitTimeout) {
		t.Fatal("无法取消排队")
	}
	s.release()
	if _, err := s.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	wait, cancel = context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel()
	if _, err := s.Checkin(wait); !errors.Is(err, ErrJyingWaitTimeout) || len(f.calls) != 1 {
		t.Fatal("取消间隔等待后仍发起请求")
	}
	if _, err := s.Search(ctx, jyingInput()); err != nil {
		t.Fatal(err)
	}
	if len(f.times) != 3 || f.times[1].Sub(f.times[0]) < 450*time.Millisecond || f.times[2].Sub(f.times[1]) < 450*time.Millisecond {
		t.Fatal("未在跨操作及同一搜索中限制请求间隔")
	}
}

func TestJyingMetadataTimeoutAndFailedValidation(t *testing.T) {
	s, f := jyingFixture(t)
	s.config = jyingFixtureConfig
	input := jyingInput()
	input.Details = func(context.Context, string, int) (*tmdb.Detail, error) {
		return nil, context.DeadlineExceeded
	}
	if _, err := s.Search(context.Background(), input); !errors.Is(err, ErrJyingMetadataTimeout) || len(f.calls) != 0 {
		t.Fatal("TMDB 超时不应发起聚影请求")
	}
	f.fail = &jying.TimeoutError{}
	_, err := s.Configure(context.Background(), jying.Config{Route: "global"})
	if !errors.Is(err, context.DeadlineExceeded) || len(f.calls) != 1 || f.cfg.Route != "global" || s.config != jyingFixtureConfig {
		t.Fatal("路线验证超时后不应重试或覆盖原配置")
	}
}
