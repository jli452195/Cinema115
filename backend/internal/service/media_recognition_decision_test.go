package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
)

// 固定元数据样本只验证匹配策略，不访问远程服务或实际文件。
type mediaDecisionMetadata struct {
	items       []tmdb.Item
	details     map[string]*tmdb.Detail
	aliases     map[string][]string
	detailError map[string]error
	browseError error
	aliasError  error
	queries     []tmdb.Options
	detailCalls int
	aliasCalls  int
	pages       map[int]*tmdb.Page
	itemsByKind map[string][]tmdb.Item
}

func newMediaDecisionMetadata(items ...tmdb.Item) *mediaDecisionMetadata {
	f := &mediaDecisionMetadata{items: items, details: make(map[string]*tmdb.Detail, len(items)), aliases: make(map[string][]string), detailError: make(map[string]error)}
	for _, item := range items {
		f.details[item.Kind+":"+strconv.Itoa(item.ID)] = &tmdb.Detail{Item: item}
	}
	return f
}

func (f *mediaDecisionMetadata) Browse(ctx context.Context, options tmdb.Options) (*tmdb.Page, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.queries = append(f.queries, options)
	if f.browseError != nil {
		return nil, f.browseError
	}
	if f.itemsByKind != nil {
		return &tmdb.Page{Items: f.itemsByKind[options.Kind], Page: options.Page, TotalPages: 1}, nil
	}
	if f.pages != nil {
		if page := f.pages[options.Page]; page != nil {
			return page, nil
		}
	}
	return &tmdb.Page{Items: f.items, Page: options.Page, TotalPages: 1}, nil
}

func (f *mediaDecisionMetadata) Details(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	f.detailCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := kind + ":" + strconv.Itoa(id)
	if err := f.detailError[key]; err != nil {
		return nil, err
	}
	if detail := f.details[key]; detail != nil {
		return detail, nil
	}
	return nil, tmdb.ErrNotFound
}

func (f *mediaDecisionMetadata) AlternativeNames(ctx context.Context, kind string, id int) ([]string, error) {
	f.aliasCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.aliases[kind+":"+strconv.Itoa(id)], f.aliasError
}

func (f *mediaDecisionMetadata) Season(context.Context, int, int) (*tmdb.SeasonDetail, error) {
	return &tmdb.SeasonDetail{}, nil
}

func TestMediaRecognitionTVEmptySearchFallsBackToMulti(t *testing.T) {
	show := tmdb.Item{ID: 340321, Kind: "tv", Title: "时尚战争", Date: "2026-11-11"}
	movie := tmdb.Item{ID: 1, Kind: "movie", Title: "时尚战争", Date: "2026-11-11"}
	unrelated := tmdb.Item{ID: 2, Kind: "tv", Title: "其他剧集", Date: "2026-11-11"}
	for _, tc := range []struct {
		name, file string
		tv, multi  []tmdb.Item
		wantMatch  bool
		wantCalls  int
	}{
		{"fallback-and-filter", "时尚战争 (2026) - S01E02 - 1080p.Disney+.WEB-DL.H264.AAC 2.0.strm", nil, []tmdb.Item{movie, show}, true, 3},
		{"direct-match", "时尚战争 (2026) - S01E01.strm", []tmdb.Item{show}, nil, true, 1},
		{"no-multi-after-results", "时尚战争 (2026) - S01E01.strm", []tmdb.Item{unrelated}, []tmdb.Item{show}, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaDecisionMetadata(show, movie, unrelated)
			f.itemsByKind = map[string][]tmdb.Item{"tv": tc.tv, "multi": tc.multi}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity(tc.file))
			if err != nil || (match != nil) != tc.wantMatch {
				t.Fatalf("剧集搜索回退结果错误: match=%+v decision=%+v err=%v", match, decision, err)
			}
			if match != nil && (match.Detail.Kind != "tv" || match.Detail.ID != show.ID || match.Season != 1) {
				t.Fatalf("回退搜索不能改变作品类型或季号: %+v", match)
			}
			if len(f.queries) != tc.wantCalls || f.queries[0].Kind != "tv" || f.queries[0].Year != "2026" ||
				tc.wantCalls >= 2 && (f.queries[1].Kind != "tv" || f.queries[1].Year != "") ||
				tc.wantCalls == 3 && (f.queries[2].Kind != "multi" || f.queries[2].Year != "") {
				t.Fatalf("搜索调用不符合回退条件: %+v", f.queries)
			}
		})
	}
}

func TestMediaRecognitionShortUndatedTitleAndFirstEligible(t *testing.T) {
	t.Run("short-title", func(t *testing.T) {
		f := newMediaDecisionMetadata(tmdb.Item{ID: 1, Kind: "tv", Title: "三体", Date: "2023-01-15"})
		f.details["tv:1"].Seasons = []tmdb.SeasonSummary{{Number: 1}}
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("三体.S01E01.mkv"))
		if err != nil || match == nil || match.Detail.ID != 1 || decision.ResultCode != "TITLE_EXACT" || f.detailCalls != 1 {
			t.Fatalf("短片名无年份应匹配: match=%+v decision=%+v err=%v", match, decision, err)
		}
	})
	t.Run("first-eligible", func(t *testing.T) {
		f := newMediaDecisionMetadata(
			tmdb.Item{ID: 3, Kind: "tv", Title: "其他作品", Date: "2021-01-01"},
			tmdb.Item{ID: 110070, Kind: "tv", Title: "堀与宫村", Date: "2021-01-10"},
			tmdb.Item{ID: 113980, Kind: "tv", Title: "堀与宫村", Date: "2021-02-16"},
		)
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("堀与宫村 (2021) - S01E01.mkv"))
		if err != nil || match == nil || match.Detail.ID != 110070 || f.detailCalls != 1 {
			t.Fatalf("应跳过无关首条，选中后停止额外详情请求: match=%+v decision=%+v err=%v", match, decision, err)
		}
	})
	t.Run("duplicate-alias", func(t *testing.T) {
		f := newMediaCollectionMetadata()
		other := &tmdb.Detail{Item: tmdb.Item{ID: 999, Kind: "tv", Title: "Another work", Date: "2014-10-05"}}
		f.details[999], f.items = other, append(f.items, other.Item)
		f.aliases[999] = []string{"Nanatsu no Taizai"}
		// 别名有界查询目前只看前 3 个排名，本样本将另一条放入该范围。
		f.items = []tmdb.Item{f.items[0], other.Item}
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Nanatsu no Taizai", Kind: "tv", Season: 1})
		if err != nil || match == nil || match.Detail.ID != f.items[0].ID || decision.ResultCode != "ALIAS_EXACT" {
			t.Fatalf("无年份时应匹配首个合格别名: match=%+v decision=%+v err=%v", match, decision, err)
		}
	})
}

func TestMediaRecognitionExplicitContentTypeAndConflict(t *testing.T) {
	for _, contentType := range []string{"", "animation", "live_action"} {
		t.Run(contentType, func(t *testing.T) {
			f := newMediaDecisionMetadata(
				tmdb.Item{ID: 1, Kind: "tv", Title: "堀与宫村", Date: "2021-01-10"},
				tmdb.Item{ID: 2, Kind: "tv", Title: "堀与宫村", Date: "2021-02-16"},
			)
			f.details["tv:1"].Genres = []tmdb.Genre{{ID: 16, Name: "动画"}}
			f.details["tv:2"].Genres = []tmdb.Genre{{ID: 35, Name: "喜剧"}}
			identity := mediafacts.Identity{Name: "堀与宫村", Year: "2021", Kind: "tv", Season: 1, ContentType: contentType}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			wanted := 1
			if contentType == "live_action" {
				wanted = 2
			}
			if err != nil || match == nil || match.Detail.ID != wanted {
				t.Fatalf("类型证据筛选异常: match=%+v decision=%+v err=%v", match, decision, err)
			}
		})
	}
	f := newMediaDecisionMetadata()
	_, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Work", Conflict: "TMDB_ID_CONFLICT"})
	if err != nil || decision.ResultCode != "DECLARATION_CONFLICT" || len(f.queries) != 0 {
		t.Fatalf("明确声明冲突不能执行搜索: %+v err=%v", decision, err)
	}
}

func TestMediaRecognitionFuzzyBoundsAndExactPriority(t *testing.T) {
	for _, tc := range []struct {
		name, title string
		match       bool
	}{
		{"Intersteller", "Interstellar", true},
		{"Interstellar", "The Martian", false},
		{"John Wick 3", "John Wick 2", false},
		{"Nanatsu no TaizaiZ", "Nanatsu no Taizai", false},
		{"三体", "三休", false},
	} {
		t.Run(tc.name+"/"+tc.title, func(t *testing.T) {
			f := newMediaDecisionMetadata(tmdb.Item{ID: 1, Kind: "movie", Title: tc.title, Date: "2014-01-01"})
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: tc.name, Year: "2014", Kind: "movie", Season: 1})
			if err != nil || (match != nil) != tc.match {
				t.Fatalf("模糊边界异常: match=%+v decision=%+v err=%v", match, decision, err)
			}
			if tc.match && decision.ResultCode != "TITLE_FUZZY" {
				t.Fatalf("模糊匹配结果错误: %+v", decision)
			}
		})
	}
	t.Run("exact-before-fuzzy-and-alias-io", func(t *testing.T) {
		f := newMediaDecisionMetadata(
			tmdb.Item{ID: 1, Kind: "movie", Title: "Interstellar", Date: "2014-01-01"},
			tmdb.Item{ID: 2, Kind: "movie", Title: "Intersteller", Date: "2014-01-01"},
		)
		f.aliasError = context.DeadlineExceeded
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Intersteller", Kind: "movie", Season: 1})
		if err != nil || match == nil || match.Detail.ID != 2 || decision.ResultCode != "TITLE_EXACT" || f.aliasCalls != 0 {
			t.Fatalf("精确结果不能受前置模糊项或别名异常影响: %+v %+v %v", match, decision, err)
		}
	})
}

func TestMediaRecognitionNumericTitleAlternativeAndUnknownIDKind(t *testing.T) {
	t.Run("numeric-title-first", func(t *testing.T) {
		f := newMediaDecisionMetadata(
			tmdb.Item{ID: 1, Kind: "movie", Title: "Blade Runner", Date: "2049-01-01"},
			tmdb.Item{ID: 2, Kind: "movie", Title: "Blade Runner 2049", Date: "2017-10-01"},
		)
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Blade Runner 2049.mkv"))
		if err != nil || match == nil || match.Detail.ID != 2 || len(f.queries) != 1 || f.queries[0].Query != "Blade Runner 2049" {
			t.Fatalf("完整数字片名应优先: match=%+v decision=%+v err=%v", match, decision, err)
		}
	})
	t.Run("alternative-year", func(t *testing.T) {
		f := newMediaDecisionMetadata(tmdb.Item{ID: 1, Kind: "movie", Title: "Known Film", Date: "2020-01-01"})
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Known Film 2020.mkv"))
		if err != nil || match == nil || match.Detail.ID != 1 || len(f.queries) != 2 || f.queries[1].Query != "Known Film" {
			t.Fatalf("实际裸年份仍有备用解释: match=%+v decision=%+v err=%v", match, decision, err)
		}
	})
	t.Run("same-id-different-kind", func(t *testing.T) {
		f := newMediaDecisionMetadata(
			tmdb.Item{ID: 1, Kind: "tv", Title: "Different Show", Date: "2014-01-01"},
			tmdb.Item{ID: 1, Kind: "movie", Title: "Known Film", Date: "2014-01-01"},
		)
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Known Film", TMDBID: 1, Season: 1})
		if err != nil || match == nil || match.Detail.Kind != "movie" || len(f.queries) != 1 || f.queries[0].Kind != "multi" {
			t.Fatalf("未知类型ID不能跨命名空间误选: %+v %+v %v", match, decision, err)
		}
	})
}

func TestMediaRecognitionQueryErrorsDoNotBecomeNoResult(t *testing.T) {
	t.Run("同年别名超时不再扩大搜索", func(t *testing.T) {
		f := newMediaDecisionMetadata(tmdb.Item{ID: 1, Kind: "movie", Title: "译名", Date: "2026-10-21"})
		f.aliasError = context.DeadlineExceeded
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Known Film", Year: "2026", ParentName: "电影名"})
		if match != nil || !errors.Is(err, context.DeadlineExceeded) || decision.ResultCode != "METADATA_QUERY_FAILED" ||
			len(f.queries) != 1 || f.aliasCalls != 1 || f.detailCalls != 0 {
			t.Fatalf("上游错误应保留原始诊断: %+v %+v %v 搜索=%+v", match, decision, err, f.queries)
		}
	})
	t.Run("browse", func(t *testing.T) {
		f := newMediaDecisionMetadata()
		f.browseError = context.DeadlineExceeded
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Known Film"})
		if match != nil || !errors.Is(err, context.DeadlineExceeded) || decision.ResultCode != "METADATA_QUERY_FAILED" {
			t.Fatalf("查询异常不能记作无结果: %+v %+v %v", match, decision, err)
		}
	})
	for _, failedID := range []int{1, 2} {
		t.Run("detail-"+strconv.Itoa(failedID), func(t *testing.T) {
			f := newMediaDecisionMetadata(
				tmdb.Item{ID: 1, Kind: "movie", Title: "Known Film", Date: "2014-01-01"},
				tmdb.Item{ID: 2, Kind: "movie", Title: "Known Film", Date: "2014-01-01"},
			)
			f.detailError["movie:"+strconv.Itoa(failedID)] = context.DeadlineExceeded
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Known Film", Kind: "movie", Season: 1})
			if failedID == 1 {
				if match != nil || !errors.Is(err, context.DeadlineExceeded) || decision.ResultCode != "METADATA_QUERY_FAILED" || f.detailCalls != 1 {
					t.Fatalf("候选查询错误不可视作不合格: %+v %+v %v", match, decision, err)
				}
			} else if err != nil || match == nil || match.Detail.ID != 1 || decision.ResultCode != "TITLE_EXACT" || f.detailCalls != 1 {
				t.Fatalf("首个候选合格后应停止核验: %+v %+v %v", match, decision, err)
			}
		})
	}
}

func TestMediaRecognitionBoundedSearch(t *testing.T) {
	items := make([]tmdb.Item, 20)
	for i := range items {
		items[i] = tmdb.Item{ID: i + 1, Kind: "movie", Title: "Unrelated " + strconv.Itoa(i), Date: "2000-01-01"}
	}
	f := newMediaDecisionMetadata(items...)
	f.pages = map[int]*tmdb.Page{1: {Items: items, TotalPages: 100}, 2: {Items: items, TotalPages: 100}}
	_, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Missing Film", AlternativeName: "Another Missing Film", AlternativeYear: "2020", ParentName: "Missing Series Subtitle", Kind: "tv"})
	if err != nil || len(f.queries) > mediaRecognitionSearchLimit || f.aliasCalls > mediaRecognitionAliasLimit || f.detailCalls > mediaRecognitionDetailLimit {
		t.Fatalf("查询必须有界: queries=%d aliases=%d details=%d decision=%+v err=%v", len(f.queries), f.aliasCalls, f.detailCalls, decision, err)
	}
}

func TestMediaRecognitionStopsAfterChosenCandidate(t *testing.T) {
	items := make([]tmdb.Item, 40)
	for i := range items {
		items[i] = tmdb.Item{ID: i + 1, Kind: "movie", Title: "Unrelated " + strconv.Itoa(i), Date: "2014-01-01"}
	}
	items[0].Title = "Known Film"
	f := newMediaDecisionMetadata(items...)
	f.pages = map[int]*tmdb.Page{
		1: {Items: items[:20], TotalPages: 2},
		2: {Items: items[20:], TotalPages: 2},
	}
	match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Missing Film 2014", AlternativeName: "Known Film", AlternativeYear: "2014", Kind: "movie", Season: 1})
	if err != nil || match == nil || match.Detail.ID != 1 || f.detailCalls != 1 {
		t.Fatalf("选中后不应继续请求候选详情: %+v %+v %v", match, decision, err)
	}
}

func TestMediaRecognitionMissingIDUnique(t *testing.T) {
	movie := tmdb.Item{ID: 90000003, Kind: "movie", Title: galaTitle, Date: "2025-01-28"}
	tv := movie
	tv.Kind = "tv"
	for _, tc := range []struct {
		name, file, kind string
		search           []string
		items            []tmdb.Item
		details          int
	}{
		{"无类型复用搜索页", galaSource, "movie", []string{"movie", "tv"}, []tmdb.Item{movie, movie}, 3},
		{"弱分类双侧缺失", strings.Replace(galaSource, "识别失败/", "电视剧/待整理/", 1), "movie", []string{"movie", "tv"}, []tmdb.Item{movie}, 3},
		{"剧集锁定原类型", galaTitle + " (2025) {tmdb-1425518}/" + galaTitle + ".S01E01.strm", "tv", []string{"tv", "tv"}, []tmdb.Item{movie, tv}, 2},
		{"电影锁定原类型", galaTitle + " (2025) {tmdb-1425518}/" + galaTitle + ".[Movie].strm", "movie", []string{"movie"}, []tmdb.Item{tv, movie}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity := mediaRegressionRun(tc.file).Groups[0].Identity
			f := newMediaDecisionMetadata(tc.items...)
			f.aliasError = context.DeadlineExceeded
			got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || got == nil || got.Detail.ID != movie.ID || got.Detail.Kind != tc.kind ||
				decision.ResultCode != "TITLE_EXACT" || !strings.Contains(decision.Message, "唯一匹配") ||
				f.detailCalls != tc.details || len(f.queries) != len(tc.search) || f.aliasCalls != 0 {
				t.Fatalf("失效编号的唯一匹配不符: %+v %+v %+v %v 搜索=%+v 详情=%d", identity, got, decision, err, f.queries, f.detailCalls)
			}
			for i, kind := range tc.search {
				wantYear := "2025"
				if i > 0 && kind == tc.search[i-1] {
					wantYear = ""
				}
				if f.queries[i].Kind != kind || f.queries[i].Year != wantYear {
					t.Fatalf("失效编号应在允许的类型中按年查找: %+v", f.queries)
				}
			}
		})
	}
}

func TestMediaRecognitionMissingIDGuards(t *testing.T) {
	const title = "午夜星空的秘密"
	movie := tmdb.Item{ID: 43, Kind: "movie", Title: title, Date: "2025-01-01"}
	for _, name := range []string{
		"两部同名电影", "跨类型同号同名", "跨页同名", "分页截断", "无年份", "无片名", "无关目录年份", "仅模糊近似", "电影邻年",
		"旧索引失真", "唯一别名", "两个别名", "类型冲突", "原编号异名", "原编号异年", "多编号冲突",
		"编号超时", "搜索超时", "候选超时", "别名超时",
	} {
		t.Run(name, func(t *testing.T) {
			identity := mediafacts.Identity{Name: title, Year: "2025", TMDBID: 42}
			f := newMediaDecisionMetadata(movie)
			second := movie
			second.ID = 44
			code := "NO_CANDIDATE"
			switch name {
			case "两部同名电影", "跨类型同号同名", "跨页同名":
				if name == "跨类型同号同名" {
					second.ID, second.Kind = movie.ID, "tv"
				}
				f = newMediaDecisionMetadata(movie, second)
				if name == "跨页同名" {
					f.pages = map[int]*tmdb.Page{1: {Page: 1, Items: f.items[:1], TotalPages: 2}, 2: {Page: 2, Items: f.items[1:], TotalPages: 2}}
				}
			case "分页截断":
				f.pages = map[int]*tmdb.Page{1: {Page: 1, Items: f.items, TotalPages: 3}, 2: {Page: 2, Items: f.items, TotalPages: 3}}
			case "无年份":
				identity.Year = ""
			case "无片名":
				identity.Name = ""
			case "无关目录年份":
				identity.YearFromParent, identity.ParentName = true, "无关作品"
			case "仅模糊近似":
				identity.Name = "午夜星空的秘境"
			case "电影邻年":
				f.details["movie:43"].Date = "2024-12-31"
			case "旧索引失真":
				f.details["movie:43"].Title = "另一部电影"
			case "唯一别名", "两个别名", "别名超时":
				f.details["movie:43"].Title = "另一译名"
				f.aliases["movie:43"] = []string{title}
				switch name {
				case "唯一别名":
					code = "ALIAS_EXACT"
				case "两个别名":
					second.Title = "同名异片"
					f.items = append(f.items, second)
					f.details["movie:44"] = &tmdb.Detail{Item: second}
					f.aliases["movie:44"] = []string{title}
				case "别名超时":
					f.aliasError, code = context.DeadlineExceeded, "METADATA_QUERY_FAILED"
				}
			case "类型冲突":
				identity.ContentType = "animation"
			case "原编号异名", "原编号异年":
				second.ID = 42
				if name == "原编号异名" {
					second.Title = "其他作品"
				} else {
					second.Date = "2019-01-01"
				}
				f.details["movie:42"] = &tmdb.Detail{Item: second}
				code = "NO_ELIGIBLE_CANDIDATE"
			case "多编号冲突":
				identity.Conflict, code = "TMDB_ID_CONFLICT", "DECLARATION_CONFLICT"
			case "编号超时":
				f.detailError["tv:42"], code = context.DeadlineExceeded, "METADATA_QUERY_FAILED"
			case "搜索超时":
				f.browseError, code = context.DeadlineExceeded, "METADATA_QUERY_FAILED"
			case "候选超时":
				f.detailError["movie:43"], code = context.DeadlineExceeded, "METADATA_QUERY_FAILED"
			}
			got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if decision.ResultCode != code || (got != nil) != (code == "ALIAS_EXACT") ||
				code == "NO_CANDIDATE" && !strings.Contains(decision.Message, "编号 42 在电影和剧集中均不存在") ||
				(err != nil) != (code == "METADATA_QUERY_FAILED") || err != nil && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("旧编号回退边界不符: %+v %+v %v", got, decision, err)
			}
		})
	}
}

func TestMediaRecognitionMissingIDPageIntegrity(t *testing.T) {
	identity := mediafacts.Identity{Name: "原片名", Year: "2025", TMDBID: 42}
	for _, tc := range []struct {
		name              string
		page, total       int
		repeat, wantMatch bool
	}{
		{"正常两页", 2, 2, false, true},
		{"错页", 1, 2, false, false},
		{"总页数缩小", 2, 1, false, false},
		{"重复首屏", 2, 2, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaDecisionMetadata(tmdb.Item{ID: 43, Kind: "movie", Title: identity.Name, Date: "2025-01-01"})
			next := []tmdb.Item{{ID: 44, Kind: "movie", Title: "其他作品", Date: "2025-01-01"}}
			if tc.repeat {
				next = f.items
			}
			f.pages = map[int]*tmdb.Page{
				1: {Page: 1, TotalPages: 2, Items: f.items},
				2: {Page: tc.page, TotalPages: tc.total, Items: next},
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || len(f.queries) != 4 || (match != nil) != tc.wantMatch ||
				!tc.wantMatch && (decision.ResultCode != "NO_CANDIDATE" || !strings.Contains(decision.Message, "编号 42")) {
				t.Fatalf("分页核验结果错误: %+v %+v %v", match, decision, err)
			}
		})
	}
}

func TestMediaRecognitionMissingIDAliasIntegrity(t *testing.T) {
	identity := mediafacts.Identity{Name: "原片名", Year: "2025", TMDBID: 42}
	for _, tc := range []struct {
		name             string
		count, names     int
		stale, wantMatch bool
	}{
		{"额度内完整核验", mediaRecognitionAliasLimit, 50, false, true},
		{"别名超过五十条", 2, 51, false, false},
		{"超额未核对", mediaRecognitionAliasLimit + 1, 1, false, false},
		{"旧索引异年但详情同年", 2, 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]tmdb.Item, tc.count)
			for i := range items {
				items[i] = tmdb.Item{ID: i + 1, Kind: "movie", Title: fmt.Sprintf("译名%d", i), Date: "2025-01-01"}
			}
			f := newMediaDecisionMetadata(items...)
			f.aliases["movie:1"] = []string{identity.Name}
			for i := 0; i < tc.names; i++ {
				f.aliases["movie:2"] = append(f.aliases["movie:2"], fmt.Sprintf("其他别名%d", i))
			}
			if tc.names > 50 || tc.stale {
				f.aliases["movie:2"][tc.names-1] = identity.Name
			}
			if tc.stale {
				f.items[1].Date = "2020-01-01"
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || (match != nil) != tc.wantMatch || f.aliasCalls != min(tc.count, mediaRecognitionAliasLimit) ||
				tc.wantMatch && decision.ResultCode != "ALIAS_EXACT" || tc.stale && f.detailCalls != 4 ||
				!tc.wantMatch && (decision.ResultCode != "NO_CANDIDATE" || !strings.Contains(decision.Message, "编号 42")) {
				t.Fatalf("不完整的别名核验不能确认唯一: %+v %+v %v 别名次数=%d 详情次数=%d", match, decision, err, f.aliasCalls, f.detailCalls)
			}
		})
	}
}

func TestMediaRecognitionMissingIDInvalidYear(t *testing.T) {
	for _, tc := range []struct{ year, date string }{
		{"202", "2025-01-01"}, {"20x5", "20x5-01-01"}, {"0000", "0000-01-01"}, {"2025", "20250-01-01"},
	} {
		for _, kind := range []string{"movie", "tv"} {
			identity := mediafacts.Identity{Name: "原片名", Year: tc.year, TMDBID: 42, Kind: kind}
			f := newMediaDecisionMetadata(tmdb.Item{ID: 43, Kind: kind, Title: identity.Name, Date: tc.date})
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || match != nil || decision.ResultCode != "NO_CANDIDATE" {
				t.Fatalf("%s 非法年份不应确认匹配: %+v %+v %+v %v", kind, tc, match, decision, err)
			}
		}
	}
}

func TestMediaRecognitionCategoryIDFallback(t *testing.T) {
	const source = "电视剧/作品名 (2025) {tmdb-42}/作品名 (2025).1080p.strm"
	for _, tc := range []struct {
		name, path, kind, title, date, alias, code string
	}{
		{"目录弱分类", source, "movie", "作品名", "2025-01-01", "", "TMDB_ID"},
		{"电影同年与别名", source, "movie", "Original", "2025-01-01", "作品名！", "TMDB_ID"},
		{"电影邻年与别名", source, "movie", "Original", "2024-01-01", "作品名！", "NO_ELIGIBLE_CANDIDATE"},
		{"反向核对剧集邻年", "电影/作品名 (2025) {tmdb-42}.strm", "tv", "作品名", "2024-01-01", "", "NO_ELIGIBLE_CANDIDATE"},
		{"英文裸年份", "电视剧/Example.Title.2025.{tmdb-42}.strm", "movie", "Example Title", "2025-01-01", "", "TMDB_ID"},
		{"反向核对剧集", "电影/作品名 (2025) {tmdb-42}.strm", "tv", "作品名", "2025-01-01", "", "TMDB_ID"},
		{"同号异名", source, "movie", "其他作品", "2025-01-01", "", "NO_ELIGIBLE_CANDIDATE"},
		{"年份不符", source, "movie", "作品名", "2022-01-01", "", "NO_ELIGIBLE_CANDIDATE"},
		{"缺发行年份", source, "movie", "作品名", "", "", "NO_ELIGIBLE_CANDIDATE"},
		{"内容类型冲突", "电视剧/动画/作品名 (2025) {tmdb-42}.strm", "movie", "作品名", "2025-01-01", "", "NO_ELIGIBLE_CANDIDATE"},
		{"两侧均缺失", source, "", "", "", "", "NO_CANDIDATE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity := mediaRegressionRun(tc.path).Groups[0].Identity
			// 恢复任务时目录来源字符串已丢弃，仍须保留分类与季集强度的区别。
			raw, err := json.Marshal(identity)
			if err != nil {
				t.Fatal(err)
			}
			var restored mediafacts.Identity
			if err := json.Unmarshal(raw, &restored); err != nil {
				t.Fatal(err)
			}
			f := newMediaDecisionMetadata(tmdb.Item{ID: 42, Kind: tc.kind, Title: tc.title, Date: tc.date})
			if tc.alias != "" {
				f.aliases[tc.kind+":42"] = []string{tc.alias}
			}
			got, decision, err := recognizeMediaWithDecision(context.Background(), f, restored)
			wantQueries := 0
			if tc.code == "NO_CANDIDATE" {
				wantQueries = 2
			}
			if err != nil || decision.ResultCode != tc.code || (got != nil) != (tc.code == "TMDB_ID") ||
				got != nil && (got.Detail.ID != 42 || got.Detail.Kind != tc.kind) || f.detailCalls != 2 || len(f.queries) != wantQueries {
				t.Fatalf("跨类型核对错误: %+v %+v %+v %v 详情次数=%d", identity, got, decision, err, f.detailCalls)
			}
		})
	}
}

func TestMediaRecognitionCategoryIDCollision(t *testing.T) {
	const source = "电视剧/作品名 (2025) {tmdb-42}/作品名 (2025).1080p.strm"
	for _, tc := range []struct {
		name, tvTitle, tvYear, movieTitle, wantKind string
		calls                                       int
	}{
		{"两侧同名优先目录类型", "作品名", "2025", "作品名", "tv", 1},
		{"同号异名", "另一部剧", "2025", "作品名", "movie", 2},
		{"同号异年", "作品名", "2024", "作品名", "movie", 2},
		{"两侧均不符", "另一部剧", "2024", "另一部电影", "", 2},
		{"首侧不符另一侧缺失", "另一部剧", "2024", "", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity := mediaRegressionRun(source).Groups[0].Identity
			f := newMediaDecisionMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: tc.tvTitle, Date: tc.tvYear + "-01-01"})
			if tc.movieTitle != "" {
				f.details["movie:42"] = &tmdb.Detail{Item: tmdb.Item{ID: 42, Kind: "movie", Title: tc.movieTitle, Date: "2025-01-01"}}
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || f.detailCalls != tc.calls || len(f.queries) != 0 {
				t.Fatalf("未按目录优先核对同一编号: %+v %v 详情次数=%d", decision, err, f.detailCalls)
			}
			if tc.wantKind != "" {
				if match == nil || match.Detail.Kind != tc.wantKind || match.Detail.ID != 42 || decision.ResultCode != "TMDB_ID" {
					t.Fatalf("同号核验结果不符: %+v %+v", match, decision)
				}
			} else if match != nil || decision.ResultCode != "NO_ELIGIBLE_CANDIDATE" ||
				!strings.Contains(decision.Message, "剧集《另一部剧 (2024)》") ||
				tc.movieTitle != "" && !strings.Contains(decision.Message, "电影《另一部电影 (2025)》") {
				t.Fatalf("不应选中不符的作品，须提示已查到的详情: %+v %+v", match, decision)
			}
		})
	}
}

func TestMediaRecognitionCategoryIDAlternativeYear(t *testing.T) {
	identity := mediaRegressionRun("电视剧/Example.Title.2025.{tmdb-42}.strm").Groups[0].Identity
	for _, year := range []string{"", "2024"} {
		identity.Year, identity.YearExplicit = year, year != ""
		f := newMediaDecisionMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: "Example Title", Date: "2025-01-01"})
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
		if err != nil || year == "" && (match == nil || match.Detail.Kind != "tv" || f.detailCalls != 1) ||
			year != "" && (match != nil || decision.ResultCode != "NO_ELIGIBLE_CANDIDATE" || f.detailCalls != 2) {
			t.Fatalf("裸年份备选不能覆盖明确年份: %+v %+v %v 详情次数=%d", identity, decision, err, f.detailCalls)
		}
	}
}

func TestMediaRecognitionUntypedIDStaleSearchTitle(t *testing.T) {
	identity := mediafacts.Identity{Name: "来源旧名", Year: "2025", TMDBID: 42}
	for _, tc := range []struct {
		name, date string
		alias      bool
		aliasErr   error
		code       string
	}{
		{"旧名已失效", "2025-01-01", false, nil, "NO_ELIGIBLE_CANDIDATE"},
		{"别名接口缺失", "2025-01-01", false, fmt.Errorf("别名: %w", tmdb.ErrNotFound), "NO_ELIGIBLE_CANDIDATE"},
		{"别名仍有效", "2025-01-01", true, nil, "TMDB_ID"},
		{"别名有效但年份冲突", "2022-01-01", true, nil, "NO_ELIGIBLE_CANDIDATE"},
		{"别名超时", "2025-01-01", false, context.DeadlineExceeded, "METADATA_QUERY_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaDecisionMetadata(tmdb.Item{ID: 42, Kind: "movie", Title: "详情新名", Date: tc.date})
			f.items = []tmdb.Item{{ID: 42, Kind: "movie", Title: identity.Name, Date: "2025-01-01"}}
			f.aliasError = tc.aliasErr
			if tc.alias {
				f.aliases["movie:42"] = []string{identity.Name}
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if decision.ResultCode != tc.code || (match != nil) != (tc.code == "TMDB_ID") ||
				(tc.code == "METADATA_QUERY_FAILED") != (err != nil) ||
				tc.code == "NO_ELIGIBLE_CANDIDATE" && !strings.Contains(decision.Message, "详情新名") ||
				tc.date == "2025-01-01" && f.aliasCalls != 1 {
				t.Fatalf("旧索引须以真实详情复核并缓存别名: %+v %+v %v 别名次数=%d", match, decision, err, f.aliasCalls)
			}
		})
	}
}

func TestMediaRecognitionCategoryIDStrongEvidence(t *testing.T) {
	for _, file := range []string{
		"电视剧/作品名 (2025) {tmdb-42}/作品名.S01E01.strm",
		"电视剧/作品名 (2025) {tmdb-42}/Season 01/作品名.strm",
		"电视剧/作品名 (2025) {tmdb-42}/作品名.[01].strm",
		"电视剧/作品名 (2025) {tmdb-42} 全24集/作品名.strm",
		"电影/作品名 (2025) {tmdb-42}/作品名.[Movie].strm",
		"电视剧/作品名 (2025) {tmdb-42}/作品名.[tmdb:tv:42].strm",
	} {
		identity := mediaRegressionRun(file).Groups[0].Identity
		other := "movie"
		if identity.Kind == "movie" {
			other = "tv"
		}
		f := newMediaDecisionMetadata(tmdb.Item{ID: 43, Kind: other, Title: identity.Name, Date: "2025-01-01"})
		f.detailError[other+":42"], f.detailError[other+":43"] = context.DeadlineExceeded, context.DeadlineExceeded
		got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
		if err != nil || got != nil || identity.KindFromCategory || decision.ResultCode != "NO_CANDIDATE" || f.detailCalls != 1 ||
			len(f.queries) == 0 || f.queries[0].Kind != identity.Kind {
			t.Errorf("%s 不得跨类型查询: %+v %+v %v 详情次数=%d", file, identity, decision, err, f.detailCalls)
		}
	}
	identity := mediaRegressionRun("电视剧/作品名 (2025) {tmdb-42}.strm").Groups[0].Identity
	f := newMediaDecisionMetadata()
	f.detailError["tv:42"] = context.DeadlineExceeded
	got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
	if got != nil || !errors.Is(err, context.DeadlineExceeded) || decision.ResultCode != "METADATA_QUERY_FAILED" || f.detailCalls != 1 {
		t.Fatalf("非 404 错误不得跨类型查询: %+v %v 详情次数=%d", decision, err, f.detailCalls)
	}
}

func TestMediaRecognitionUntypedIDFallback(t *testing.T) {
	movie := tmdb.Item{ID: 42, Kind: "movie", Title: "快跑！孩子", Date: "2026-12-06"}
	tv := movie
	tv.Kind = "tv"
	other := tv
	other.Title = "另一部作品"
	wrongYear := movie
	wrongYear.Date = "2024-01-01"
	adjacentYear := movie
	adjacentYear.Date = "2025-01-01"
	for _, tc := range []struct {
		name           string
		details        []tmdb.Item
		err            error
		wantKind, code string
	}{
		{"只有电影", []tmdb.Item{movie}, nil, "movie", "TMDB_ID"},
		{"无类型电影保留邻年", []tmdb.Item{adjacentYear}, nil, "movie", "TMDB_ID"},
		{"只有剧集", []tmdb.Item{tv}, nil, "tv", "TMDB_ID"},
		{"重号不同名", []tmdb.Item{other, movie}, nil, "movie", "TMDB_ID"},
		{"重号同名同年", []tmdb.Item{tv, movie}, nil, "", "AMBIGUOUS_KIND"},
		{"年份不符", []tmdb.Item{wrongYear}, nil, "", "NO_ELIGIBLE_CANDIDATE"},
		{"片名不符", []tmdb.Item{other}, nil, "", "NO_ELIGIBLE_CANDIDATE"},
		{"没有详情", nil, nil, "", "NO_CANDIDATE"},
		{"另一侧查询失败", []tmdb.Item{movie}, context.DeadlineExceeded, "", "METADATA_QUERY_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaDecisionMetadata(tc.details...)
			f.items = nil
			f.detailError["tv:42"] = tc.err
			got, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: movie.Title, Year: "2026", TMDBID: 42, Season: 1})
			if !errors.Is(err, tc.err) || decision.ResultCode != tc.code || (got == nil) != (tc.wantKind == "") || got != nil && got.Detail.Kind != tc.wantKind || f.detailCalls != 2 {
				t.Fatalf("%+v %+v %v calls=%d", got, decision, err, f.detailCalls)
			}
		})
	}
}
