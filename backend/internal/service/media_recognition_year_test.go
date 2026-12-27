package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
)

// 固定季资料和请求计数，同时验证作品准确性与补查开销。
type mediaYearMetadata struct {
	*mediaDecisionMetadata
	seasons      map[mediaRecognitionSeasonKey]*tmdb.SeasonDetail
	seasonErrors map[mediaRecognitionSeasonKey]error
	seasonCalls  map[mediaRecognitionSeasonKey]int
}

func newMediaYearMetadata(items ...tmdb.Item) *mediaYearMetadata {
	return &mediaYearMetadata{
		mediaDecisionMetadata: newMediaDecisionMetadata(items...),
		seasons:               make(map[mediaRecognitionSeasonKey]*tmdb.SeasonDetail),
		seasonErrors:          make(map[mediaRecognitionSeasonKey]error),
		seasonCalls:           make(map[mediaRecognitionSeasonKey]int),
	}
}

func (f *mediaYearMetadata) Season(ctx context.Context, id, number int) (*tmdb.SeasonDetail, error) {
	key := mediaRecognitionSeasonKey{id: id, season: number}
	f.seasonCalls[key]++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.seasons[key], f.seasonErrors[key]
}

func TestMediaRecognitionExplicitSeasonYearEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, file, parent string
		summaries          []tmdb.SeasonSummary
		season             *tmdb.SeasonDetail
		seasonError        error
		wantCode           string
		wantCalls          int
		wantSeason         int
		wantMatch          bool
	}{
		{name: "首播年份无需季资料", file: "Show.2013.S00E9999.mkv", wantCode: "TITLE_EXACT", wantMatch: true},
		{name: "无年份缺季资料待确认且不补查日期", file: "Show.S00E169.mkv", wantCode: "SEASON_METADATA_INSUFFICIENT"},
		{name: "明确ID不按日期换作品", file: "Show.2021.{tmdb-42}.S00E169.mkv", wantCode: "TMDB_ID", wantMatch: true},
		{name: "对应季年份直接通过", file: "Show.2021.S02E99.mkv", summaries: []tmdb.SeasonSummary{{Number: 2, Date: "2021-12-01", EpisodeCount: 1}}, wantCode: "TITLE_EXACT", wantSeason: 2, wantMatch: true},
		{name: "特别篇跨年", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 0, Date: "2014-01-01"}}, season: &tmdb.SeasonDetail{Number: 0, Episodes: []tmdb.Episode{{Number: 1, Date: "2014-01-01"}, {Number: 2, Date: "2021-01-01"}}}, wantCode: "TITLE_EXACT", wantCalls: 1, wantMatch: true},
		{name: "普通季跨年", file: "Show.2021.S02E99.mkv", summaries: []tmdb.SeasonSummary{{Number: 2, Date: "2020-12-01"}}, season: &tmdb.SeasonDetail{Number: 2, Episodes: []tmdb.Episode{{Date: "2020-12-01"}, {Date: "2021-01-01"}}}, wantCode: "TITLE_EXACT", wantCalls: 1, wantSeason: 2, wantMatch: true},
		{name: "第一季跨年", file: "Show.2014.S01E99.mkv", summaries: []tmdb.SeasonSummary{{Number: 1, Date: "2013-12-01"}}, season: &tmdb.SeasonDetail{Number: 1, Episodes: []tmdb.Episode{{Date: "2014-01-01"}}}, wantCode: "TITLE_EXACT", wantCalls: 1, wantSeason: 1, wantMatch: true},
		{name: "缺少特别季拒绝撞名", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 1, Date: "2021-01-01"}}, wantCode: "SEASON_METADATA_INSUFFICIENT"},
		{name: "其他季年份不替代当前季", file: "Show.2021.S02E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 2, Date: "2014-01-01"}, {Number: 3, Date: "2021-01-01"}}, season: &tmdb.SeasonDetail{Number: 2, Episodes: []tmdb.Episode{{Date: "2014-01-01"}}}, wantCode: "YEAR_MISMATCH", wantCalls: 1},
		{name: "空季资料", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 0}}, wantCode: "SEASON_METADATA_INSUFFICIENT", wantCalls: 1},
		{name: "404资料不足", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 0}}, seasonError: tmdb.ErrNotFound, wantCode: "SEASON_METADATA_INSUFFICIENT", wantCalls: 1},
		{name: "返回季号不符", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 0}}, season: &tmdb.SeasonDetail{Number: 1, Episodes: []tmdb.Episode{{Date: "2021-01-01"}}}, wantCode: "SEASON_METADATA_INSUFFICIENT", wantCalls: 1},
		{name: "空日期不作为证据", file: "Show.2021.S00E169.mkv", summaries: []tmdb.SeasonSummary{{Number: 0}}, season: &tmdb.SeasonDetail{Number: 0, Episodes: []tmdb.Episode{{Date: "2014-01-01"}, {Date: ""}}}, wantCode: "SEASON_METADATA_INSUFFICIENT", wantCalls: 1},
		{name: "文件年份覆盖目录年份", file: "Show.2021.S00E169.mkv", parent: "Show (2013)", wantCode: "SEASON_METADATA_INSUFFICIENT"},
		{name: "作品目录年份仍需核实", file: "Show.S00E169.mkv", parent: "Show (2021)", wantCode: "SEASON_METADATA_INSUFFICIENT"},
		{name: "跨语言明确目录年份不丢失", file: "Show.S00E169.mkv", parent: "中文剧名 (2021)", wantCode: "SEASON_METADATA_INSUFFICIENT"},
		{name: "无关目录裸年份保持弱提示但明确季必须存在", file: "Show.S02E169.mkv", parent: "Unrelated Show 2021", summaries: []tmdb.SeasonSummary{{Number: 2}}, wantCode: "TITLE_EXACT", wantSeason: 2, wantMatch: true},
		{name: "已核实副标题不能使不存在的明确季通过", file: "Show.S02E169.mkv", parent: "Show Later Chapter (2021)", summaries: []tmdb.SeasonSummary{{Number: 3, Name: "第 3 季 Later Chapter", Date: "2021-01-01"}}, wantCode: "SEASON_MISMATCH", wantSeason: 2},
		{name: "地区版前缀不能冒充季副标题", file: "Show.S01E169.mkv", parent: "Show Australia (2021)", wantCode: "SEASON_METADATA_INSUFFICIENT", wantSeason: 1},
		{name: "第一季仍核实相关目录裸年份", file: "Show.S01E169.mkv", parent: "Show Australia 2021", wantCode: "SEASON_METADATA_INSUFFICIENT", wantSeason: 1},
		{name: "未核实副标题不能清空强年份", file: "Show.S02E169.mkv", parent: "Show Later Chapter (2021)", wantCode: "SEASON_METADATA_INSUFFICIENT", wantSeason: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaYearMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: "Show", Date: "2013-01-01"})
			f.details["tv:42"].Seasons = tc.summaries
			identity := mediafacts.ParseIdentity(tc.file, tc.parent)
			key := mediaRecognitionSeasonKey{id: 42, season: identity.Season}
			f.seasons[key], f.seasonErrors[key] = tc.season, tc.seasonError
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || (match != nil) != tc.wantMatch || decision.ResultCode != tc.wantCode || f.seasonCalls[key] != tc.wantCalls {
				t.Fatalf("match=%+v decision=%+v err=%v calls=%v identity=%+v", match, decision, err, f.seasonCalls, identity)
			}
			if match != nil && (match.Detail.ID != 42 || match.Season != tc.wantSeason) {
				t.Fatalf("年份校验不能改变作品或明确季号: %+v", match)
			}
		})
	}
}

func TestMediaRecognitionSeasonYearErrorsAndReuse(t *testing.T) {
	for _, queryError := range []error{nil, tmdb.ErrNotFound, context.DeadlineExceeded, context.Canceled, errors.New("读取失败")} {
		t.Run(fmt.Sprint(queryError), func(t *testing.T) {
			f := newMediaYearMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: "Show", Date: "2013-01-01"})
			f.details["tv:42"].Seasons = []tmdb.SeasonSummary{{Number: 0}}
			key := mediaRecognitionSeasonKey{id: 42, season: 0}
			f.seasonErrors[key] = queryError
			identity := mediafacts.ParseIdentity("Show.2021.S00E169.mkv", "Different Work (2021)")
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if match != nil || f.seasonCalls[key] != 1 {
				t.Fatalf("拒绝候选应复用季资料，不跨片名或匹配层级重复查询: match=%+v calls=%v", match, f.seasonCalls)
			}
			if queryError != nil && !errors.Is(queryError, tmdb.ErrNotFound) {
				if !errors.Is(err, queryError) || decision.ResultCode != "METADATA_QUERY_FAILED" {
					t.Fatalf("查询异常不能归类为无结果: decision=%+v err=%v", decision, err)
				}
			} else if err != nil || decision.ResultCode != "SEASON_METADATA_INSUFFICIENT" {
				t.Fatalf("未取得日期不能匹配: decision=%+v err=%v", decision, err)
			}
		})
	}
}

func TestMediaRecognitionSeasonYearBudget(t *testing.T) {
	for _, withValid := range []bool{false, true} {
		t.Run(fmt.Sprint(withValid), func(t *testing.T) {
			items := make([]tmdb.Item, 8)
			for i := range items {
				items[i] = tmdb.Item{ID: i + 1, Kind: "tv", Title: "Show", Date: "2013-01-01"}
			}
			if withValid {
				items = append(items, tmdb.Item{ID: 99, Kind: "tv", Title: "Show", Date: "2021-01-01"})
			}
			f := newMediaYearMetadata(items...)
			for _, item := range items[:8] {
				f.details[fmt.Sprintf("tv:%d", item.ID)].Seasons = []tmdb.SeasonSummary{{Number: 0, Date: "2014-01-01"}}
				f.seasons[mediaRecognitionSeasonKey{id: item.ID, season: 0}] = &tmdb.SeasonDetail{Number: 0, Episodes: []tmdb.Episode{{Date: "2014-01-01"}}}
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Show.2021.S00E169.mkv"))
			calls := 0
			for _, count := range f.seasonCalls {
				calls += count
			}
			wantCalls := mediaRecognitionSeasonLimit
			if withValid {
				wantCalls = 0
			}
			if err != nil || (match != nil) != withValid || calls != wantCalls {
				t.Fatalf("补查必须有界且不阻断无需补查的候选: match=%+v decision=%+v err=%v calls=%d", match, decision, err, calls)
			}
			if withValid && match.Detail.ID != 99 || !withValid && decision.ResultCode != "SEASON_METADATA_INSUFFICIENT" {
				t.Fatalf("查询额度不能变成自动放宽或虚假年份冲突: match=%+v decision=%+v", match, decision)
			}
		})
	}
}

func TestMediaRecognitionMissingIDSeasonIntegrity(t *testing.T) {
	identity := mediafacts.Identity{Name: "Show", Kind: "tv", Season: 2, SeasonExplicit: true, Year: "2025", TMDBID: 42}
	for _, tc := range []struct {
		name                                 string
		others                               int
		missingSeason, incomplete, wantMatch bool
	}{
		{"同年无季列表保持兼容", 0, false, false, true},
		{"同年明确不存在第二季", 0, true, false, false},
		{"跨年候选均可排除", mediaRecognitionSeasonLimit, false, false, true},
		{"跨年候选超出额度", mediaRecognitionSeasonLimit + 1, false, false, false},
		{"跨年候选缺少日期证据", 1, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []tmdb.Item{{ID: 1, Kind: "tv", Title: identity.Name, Date: "2025-01-01"}}
			for i := 0; i < tc.others; i++ {
				items = append(items, tmdb.Item{ID: i + 2, Kind: "tv", Title: identity.Name, Date: "2023-01-01"})
			}
			f := newMediaYearMetadata(items...)
			if tc.missingSeason {
				f.details["tv:1"].Seasons = []tmdb.SeasonSummary{{Number: 1}}
			}
			for _, item := range items[1:] {
				f.details[fmt.Sprintf("tv:%d", item.ID)].Seasons = []tmdb.SeasonSummary{{Number: 2}}
				if !tc.incomplete {
					key := mediaRecognitionSeasonKey{id: item.ID, season: 2}
					f.seasons[key] = &tmdb.SeasonDetail{Number: 2, Episodes: []tmdb.Episode{{Date: "2024-01-01"}}}
				}
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || (match != nil) != tc.wantMatch || len(f.seasonCalls) != min(tc.others, mediaRecognitionSeasonLimit) ||
				tc.wantMatch && (match.Detail.ID != 1 || match.Season != 2) ||
				!tc.wantMatch && (decision.ResultCode != "NO_CANDIDATE" || !strings.Contains(decision.Message, "编号 42")) {
				t.Fatalf("失效编号的季日期核验错误: %+v %+v %v 请求=%v", match, decision, err, f.seasonCalls)
			}
		})
	}
}

func TestMediaRecognitionUntypedMovieYear(t *testing.T) {
	for _, tc := range []struct {
		source     string
		match      bool
		aliasCalls int
	}{
		{"霹雳火 (1985) {tmdb-10348}/霹雳火 (1985).strm", false, 0},
		{"火烧岛 (1989) {tmdb-18767}/火烧岛 (1989).strm", false, 1},
		{"火烧岛 (1990) {tmdb-18767}/火烧岛 (1990).strm", true, 1},
		{"火烧岛 (1992) {tmdb-18767}/火烧岛 (1992).strm", true, 1},
		{"火烧岛 (1990).strm", false, 0},
	} {
		t.Run(tc.source, func(t *testing.T) {
			identity := mediaRegressionRun(tc.source).Groups[0].Identity
			f := newMediaRegressionMetadata()
			got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || (got != nil) != tc.match || got != nil && (got.Detail.Kind != "movie" || got.Detail.ID != 18767 || decision.ResultCode != "TMDB_ID") {
				t.Fatalf("只有未定型电影标识允许相邻年份: %+v %+v %v", got, decision, err)
			}
			if f.aliasCalls != tc.aliasCalls {
				t.Fatalf("仅同标识异名剧集需要补查别名: got=%d want=%d", f.aliasCalls, tc.aliasCalls)
			}
		})
	}
}

func TestMediaRecognitionUntypedMovieAlias(t *testing.T) {
	f := newMediaDecisionMetadata(tmdb.Item{ID: 18767, Kind: "movie", Title: "Island of Fire", Date: "1991-03-28"})
	f.items = nil
	f.aliases["movie:18767"] = []string{"火燒島"}
	identity := mediafacts.Identity{Name: "火烧岛", Year: "1990", TMDBID: 18767}
	got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
	if err != nil || got == nil || got.Detail.ID != 18767 || decision.ResultCode != "TMDB_ID" || f.aliasCalls != 1 {
		t.Fatalf("未定型标识应按别名核对片名: %+v %+v %v aliases=%d", got, decision, err, f.aliasCalls)
	}
}

func TestMediaRecognitionMovieYearBeforeDetail(t *testing.T) {
	for _, date := range []string{"2026-10-21", "", "20260-10-21"} {
		t.Run("索引日期"+date, func(t *testing.T) {
			items := make([]tmdb.Item, 25)
			for i := range items {
				items[i] = tmdb.Item{ID: i + 1, Kind: "movie", Title: "Killing Time", Date: "2000-01-01"}
			}
			items[24].ID, items[24].Date = 1376681, date
			f := newMediaDecisionMetadata(items...)
			f.details["movie:1376681"].Date = "2026-10-21"
			f.pages = map[int]*tmdb.Page{
				1: {Page: 1, TotalPages: 2, Items: items[:20]},
				2: {Page: 2, TotalPages: 2, Items: items[20:]},
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.Identity{Name: "Killing Time", Year: "2026"})
			if err != nil || match == nil || match.Detail.ID != 1376681 || decision.ResultCode != "TITLE_EXACT" ||
				len(f.queries) != 2 || f.detailCalls != 1 || f.aliasCalls != 0 {
				t.Fatalf("应跳过异年电影，保留日期不完整的候选: %+v %+v %v 搜索=%+v 详情=%d 别名=%d", match, decision, err, f.queries, f.detailCalls, f.aliasCalls)
			}
			for i, q := range f.queries {
				if q.Kind != "movie" || q.Year != "2026" || q.Page != i+1 {
					t.Fatalf("未按年搜索电影: %+v", f.queries)
				}
			}
		})
	}
}

func TestMediaRecognitionFirstSeasonYearFallback(t *testing.T) {
	for _, tc := range []struct {
		name, currentTitle string
		missingID          int
	}{
		{"首播年搜索仅有不合格候选", "Other", 0},
		{"旧编号失效后跨年同名剧集不唯一", "Show", 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &mediaRegressionMetadata{works: []mediaRegressionWork{
				{detail: tmdb.Detail{Item: tmdb.Item{ID: 1, Kind: "tv", Title: tc.currentTitle, Date: "2025-01-01"}}, queries: []string{"Show"}},
				{detail: tmdb.Detail{Item: tmdb.Item{ID: 2, Kind: "tv", Title: "Show", Date: "2024-12-31"},
					Seasons: []tmdb.SeasonSummary{{Number: 1, Date: "2025-01-01"}}}},
			}}
			identity := mediafacts.ParseIdentity("Show.2025.S01E02.strm")
			identity.TMDBID = tc.missingID
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || f.browseCalls != 2 || f.firstQuery.Kind != "tv" || f.firstQuery.Year != "2025" ||
				f.lastQuery.Kind != "tv" || f.lastQuery.Year != "" {
				t.Fatalf("应补查不带首播年份的剧集: %+v %+v %v 首次=%+v 末次=%+v", match, decision, err, f.firstQuery, f.lastQuery)
			}
			if tc.missingID == 0 {
				if match == nil || match.Detail.ID != 2 || match.Season != 1 || decision.ResultCode != "TITLE_EXACT" || f.detailCalls != 1 {
					t.Fatalf("跨年第一季应按季年份确认: %+v %+v 详情=%d", match, decision, f.detailCalls)
				}
			} else if match != nil || decision.ResultCode != "NO_CANDIDATE" || f.detailCalls != 3 {
				t.Fatalf("两部剧集都符合年份时不得自动替换旧编号: %+v %+v 详情=%d", match, decision, f.detailCalls)
			}
		})
	}
}

func TestMediaRecognitionLaterSeasonSearch(t *testing.T) {
	for _, season := range []int{2, 3} {
		file := fmt.Sprintf("Show.2026.S%02dE01.strm", season)
		t.Run(file, func(t *testing.T) {
			f := &mediaRegressionMetadata{works: []mediaRegressionWork{{detail: tmdb.Detail{
				Item:    tmdb.Item{ID: 42, Kind: "tv", Title: "Show", Date: "2020-01-01"},
				Seasons: []tmdb.SeasonSummary{{Number: season, Date: "2026-02-03"}},
			}}}}
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity(file))
			if err != nil || match == nil || match.Detail.ID != 42 || match.Season != season || decision.ResultCode != "TITLE_EXACT" ||
				f.browseCalls != 2 || f.firstQuery.Kind != "tv" || f.firstQuery.Year != "2026" || f.lastQuery.Kind != "tv" || f.lastQuery.Year != "" ||
				f.detailCalls != 1 || f.aliasCalls != 0 {
				t.Fatalf("按首播年份搜索无结果时应放开年份并核实对应季: %+v %+v %v 首次=%+v 末次=%+v 详情=%d", match, decision, err, f.firstQuery, f.lastQuery, f.detailCalls)
			}
		})
	}
}

func TestMediaRecognitionParentSearchUsesAlternativeTitle(t *testing.T) {
	identity := mediaRegressionRun("杀戮时刻/Killing.Time.2026.1080p.strm").Groups[0].Identity
	f := &mediaRegressionMetadata{works: []mediaRegressionWork{{
		detail: tmdb.Detail{Item: tmdb.Item{ID: 1376681, Kind: "movie", Title: "杀戮时刻", OriginalTitle: "킬링타임", Date: "2026-10-21"}},
	}}}
	// 仅父目录能召回，文件片名仍须通过别名核验。
	metadata := &mediaParentSearchMetadata{f}
	match, decision, err := recognizeMediaWithDecision(context.Background(), metadata, identity)
	if err != nil || match == nil || match.Detail.ID != 1376681 || decision.ResultCode != "ALIAS_EXACT" ||
		f.browseCalls != 4 || f.detailCalls != 1 || f.aliasCalls != 1 {
		t.Fatalf("父目录搜索应复用结果核对备用片名: %+v %+v %v 搜索=%d 详情=%d 别名=%d", match, decision, err, f.browseCalls, f.detailCalls, f.aliasCalls)
	}
}

type mediaParentSearchMetadata struct{ *mediaRegressionMetadata }

func (f *mediaParentSearchMetadata) AlternativeNames(ctx context.Context, kind string, id int) ([]string, error) {
	f.aliasCalls++
	return []string{"Killing Time"}, ctx.Err()
}

func TestMediaRecognitionKillingTimeYearSearch(t *testing.T) {
	const file = "Killing.Time.2026.1080p.AMZN.WEB-DL.DDP2.0.H.264-COKEMV.strm"
	for _, tc := range []struct {
		source   string
		searches int
	}{
		{"杀戮时刻 (2026)/" + file, 1},
		{file, 2},
	} {
		t.Run(tc.source, func(t *testing.T) {
			f := newMediaRegressionMetadata()
			identity := mediaRegressionRun(tc.source).Groups[0].Identity
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || match == nil || match.Detail.Kind != "movie" || match.Detail.ID != 1376681 || decision.ResultCode != "ALIAS_EXACT" ||
				f.browseCalls != tc.searches || f.aliasCalls != 1 || f.detailCalls != 1 {
				t.Fatalf("搜索=%d 别名=%d 详情=%d 身份=%+v 匹配=%+v 决策=%+v 错误=%v", f.browseCalls, f.aliasCalls, f.detailCalls, identity, match, decision, err)
			}
			last := f.lastQuery
			if last.Kind != "movie" || last.Query != "Killing Time" || last.Year != "2026" ||
				tc.searches == 2 && (f.firstQuery.Query != "Killing Time 2026" || f.firstQuery.Year != "") {
				t.Fatalf("无目录时先核对完整数字片名，随后按年搜索电影: 首次=%+v 末次=%+v", f.firstQuery, last)
			}
		})
	}
}

func TestMediaRecognitionYearMatchedAliasBeyondTopThree(t *testing.T) {
	// 模拟搜索接口仍混入旧剧，且旧缓存中有效译名前有大量空白和重复项。
	f := newMediaDecisionMetadata(
		tmdb.Item{ID: 1, Kind: "tv", Title: "贾斯汀的冒险", Date: "2012-01-01"},
		tmdb.Item{ID: 2, Kind: "tv", Title: "贾斯汀的世界", Date: "2016-01-01"},
		tmdb.Item{ID: 3, Kind: "tv", Title: "贾斯汀秀", Date: "2020-01-01"},
		tmdb.Item{ID: 343253, Kind: "tv", Title: "TIMBERLAKE", Date: "2026-12-10"},
	)
	f.aliases["tv:343253"] = append(strings.Split(strings.Repeat("TIMBERLAKE, ,", 30), ","), "賈斯汀")
	identity := mediafacts.ParseIdentity("贾斯汀 (2026) - S01E03.strm")
	got, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
	if err != nil || got == nil || got.Detail.ID != 343253 || decision.ResultCode != "ALIAS_EXACT" || f.aliasCalls != 1 {
		t.Fatalf("应优先核对第 4 位同年剧集的繁中译名: %+v %+v %v aliases=%d", got, decision, err, f.aliasCalls)
	}
}

func TestMediaRecognitionYearRejectsWrongFirstCandidate(t *testing.T) {
	wrong := tmdb.Item{ID: 48936, Kind: "tv", Title: "Wonderland", Date: "2013-08-21"}
	right := tmdb.Item{ID: 126398, Kind: "tv", Title: "五十公里桃花坞", OriginalTitle: "Wonderland", Date: "2021-05-23"}
	f := newMediaYearMetadata(wrong, right)
	match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Wonderland.2021.S00E169.strm"))
	if err != nil || match == nil || match.Detail.ID != right.ID || match.Season != 0 || f.detailCalls != 1 || len(f.seasonCalls) != 0 {
		t.Fatalf("应跳过年份不符的首候选，继续查找正确作品: match=%+v decision=%+v err=%v", match, decision, err)
	}
}

func TestMediaRecognitionSeasonYearBatchReuse(t *testing.T) {
	f := newMediaYearMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: "Wonderland", Date: "2013-01-01"})
	f.details["tv:42"].Seasons = []tmdb.SeasonSummary{{Number: 0, Date: "2021-01-01"}}
	key := mediaRecognitionSeasonKey{id: 42, season: 0}
	f.seasons[key] = &tmdb.SeasonDetail{Number: 0, Episodes: []tmdb.Episode{{Number: 1, Date: "2022-01-01"}}}
	entries := wonderlandBatchEntries(289)
	for i := range entries {
		file := &entries[i].File
		file.Name = strings.ReplaceAll(file.Name, "Wonderland.2021.", "Wonderland.2022.")
		file.SourcePath = "Show/S*******/" + file.Name
		mediaOrganizeFileNumbering(file)
	}
	run := MediaOrganizeRun{Rule: MediaOrganizeRule{Source: "/strm/待整理"}}
	mediaAppendScanEntries(&run, entries)
	s := &MediaOrganizer{metadata: f}
	if err := s.recognize(context.Background(), &run, nil); err != nil {
		t.Fatal(err)
	}
	if len(run.Groups) != 1 || run.Groups[0].TMDBID != 42 || len(f.queries) != 1 || f.detailCalls != 1 || f.seasonCalls[key] != 1 {
		t.Fatalf("无ID跨年特别篇也应整组复用一次季核验: groups=%+v queries=%d details=%d seasons=%v", run.Groups, len(f.queries), f.detailCalls, f.seasonCalls)
	}
	for i, entry := range run.Entries {
		if entry.File.Season != 0 || entry.File.Episode != i+1 {
			t.Fatalf("季日期证据不能充当集数上限或改写编号: %+v", entry)
		}
	}
}

func TestMediaRecognitionAlternativeYearDoesNotInheritParentDeclaration(t *testing.T) {
	f := newMediaYearMetadata(tmdb.Item{ID: 42, Kind: "movie", Title: "Known Film", Date: "2020-01-01"})
	identity := mediafacts.ParseIdentity("Known Film 2020.mkv", "Unrelated Work (2021)")
	match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
	if err != nil || match == nil || match.Detail.ID != 42 || len(f.queries) != 2 {
		t.Fatalf("备用文件年份不应继续使用目录的年份来源或强声明: match=%+v decision=%+v err=%v identity=%+v", match, decision, err, identity)
	}
}

func TestMediaRecognitionParentBareYearRequiresDeclaredSeason(t *testing.T) {
	for _, tc := range []struct {
		source          string
		season          int
		explicit, match bool
	}{
		{"天涯织女.2010【1080P】/天涯织女.S02E01.strm", 2, false, false},
		{"天涯织女.2010【1080P】/天涯织女S01E36.strm", 1, false, true},
		{"天涯织女 (2010)/天涯织女.S02E01.strm", 2, true, true},
	} {
		t.Run(tc.source, func(t *testing.T) {
			identity := mediaRegressionRun(tc.source).Groups[0].Identity
			if identity.Year != "2010" || !identity.YearFromParent || identity.YearExplicit != tc.explicit ||
				!identity.SeasonExplicit || identity.Season != tc.season {
				t.Fatalf("目录年份或文件季号声明不符: %+v", identity)
			}
			match, decision, err := recognizeMediaWithDecision(context.Background(), newMediaRegressionMetadata(), identity)
			if err != nil || (match != nil) != tc.match || match == nil && decision.ResultCode != "SEASON_MISMATCH" ||
				match != nil && (match.Detail.ID != 106507 || match.Season != tc.season) {
				t.Fatalf("弱目录年份不能替代显式季核验，强年份仍沿用原规则: %+v %+v %v", match, decision, err)
			}
		})
	}
}

func TestMediaRecognitionBilingualYearEvidence(t *testing.T) {
	const film = "夏日福星.Twinkle.Twinkle.Lucky.Stars.1985.BluRay.REMUX.1080p.AVC.DTS-HD.MA.7.1.strm"
	const episode = "[天涯赤子心].The.Champ.2010.Ep38.WEB-DL.4K.HEVC.AAC-CMCTV.strm"
	for _, tc := range []struct {
		name, source, kind, title, date string
	}{
		{"电影同名错年", film, "movie", "夏日福星", "1986-08-15"},
		{"仅英文名和年份相符", film, "movie", "Twinkle, Twinkle, Lucky Stars", "1985-08-15"},
		{"同英文名旧电影", episode, "movie", "The Champ", "1979-04-04"},
		{"同年电影不能替代剧集", episode, "movie", "天涯赤子心", "2010-11-12"},
		{"同年剧集只有英文名", episode, "tv", "The Champ", "2010-11-12"},
		{"剧集同名错年", episode, "tv", "天涯赤子心", "2011-11-12"},
		{"同名目录裸年份约束", "天涯织女.2010【1080P】/天涯织女S01E36.strm", "tv", "天涯织女", "2009-08-14"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaDecisionMetadata(tmdb.Item{ID: 1, Kind: tc.kind, Title: tc.title, Date: tc.date})
			identity := mediaRegressionRun(tc.source).Groups[0].Identity
			match, decision, err := recognizeMediaWithDecision(context.Background(), f, identity)
			if err != nil || match != nil || len(f.queries) == 0 {
				t.Fatalf("不能放宽中文片名、年份或类型: %+v %+v %v", identity, decision, err)
			}
		})
	}
	identity := mediafacts.ParseIdentity(film)
	f := newMediaDecisionMetadata(tmdb.Item{ID: 18707, Kind: "movie", Title: "夏日福星", Date: "1985-08-15"})
	match, _, err := recognizeMediaWithDecision(context.Background(), f, identity)
	if err != nil || match == nil || match.Detail.ID != 18707 || len(f.queries) != 2 ||
		f.queries[0].Query != identity.Name || f.queries[1].Query != "夏日福星" {
		t.Fatalf("先查完整数字标题，备选优先查中文整名: %+v %+v %v", match, f.queries, err)
	}
}

func TestMediaRecognitionSeasonYearWithoutSeasonReader(t *testing.T) {
	f := &mediaRecognitionFake{items: []tmdb.Item{{ID: 42, Kind: "tv", Title: "Work", Date: "2013-01-01"}}}
	match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Work.2021.S00E169.mkv"))
	if err != nil || match != nil || decision.ResultCode != "SEASON_METADATA_INSUFFICIENT" {
		t.Fatalf("不支持季资料的来源也不能放行年份冲突: match=%+v decision=%+v err=%v", match, decision, err)
	}
}

type mediaYearNumberingKey struct{}

// 模拟详情返回后管理员切换编排，后续季日期仍须使用固定的旧选择。
type mediaYearPinnedMetadata struct {
	*mediaYearMetadata
	revision, pins, seasonRevision int
}

func (f *mediaYearPinnedMetadata) PinNumbering(ctx context.Context, _ int) (context.Context, error) {
	f.pins++
	return context.WithValue(ctx, mediaYearNumberingKey{}, f.revision), nil
}

func (f *mediaYearPinnedMetadata) Details(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	result, err := f.mediaYearMetadata.Details(ctx, kind, id)
	f.revision++
	return result, err
}

func (f *mediaYearPinnedMetadata) Season(ctx context.Context, _ int, number int) (*tmdb.SeasonDetail, error) {
	f.seasonRevision, _ = ctx.Value(mediaYearNumberingKey{}).(int)
	date := "2022-01-01"
	if f.seasonRevision == 1 {
		date = "2021-01-01"
	}
	return &tmdb.SeasonDetail{Number: number, Episodes: []tmdb.Episode{{Date: date}}}, nil
}

func TestMediaRecognitionSeasonYearPinsNumbering(t *testing.T) {
	f := &mediaYearPinnedMetadata{mediaYearMetadata: newMediaYearMetadata(tmdb.Item{ID: 42, Kind: "tv", Title: "Show", Date: "2013-01-01"}), revision: 1}
	f.details["tv:42"].Seasons = []tmdb.SeasonSummary{{Number: 0, Date: "2014-01-01"}}
	match, decision, err := recognizeMediaWithDecision(context.Background(), f, mediafacts.ParseIdentity("Show.2021.S00E169.mkv"))
	if err != nil || match == nil || f.pins != 1 || f.seasonRevision != 1 || f.revision != 2 {
		t.Fatalf("详情和季日期必须来自同一编排: match=%+v decision=%+v err=%v pins=%d seasonRevision=%d", match, decision, err, f.pins, f.seasonRevision)
	}
}
