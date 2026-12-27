package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
)

const galaTitle = "2025年中央广播电视总台春节联欢晚会"
const galaSource = "识别失败/" + galaTitle + " (2025) {tmdb-1425518}/" + galaTitle + " (2025) - 360p.Ultra HDTV.AVS3-P2.IEEE1857.10.10-bit.MP2 2.0.strm"
const galaFilename = galaTitle + " (2025).360p.HDTV.10bit.strm"

func TestMediaOrganizeNamePreviewFailureDirectoryTMDBID(t *testing.T) {
	const renamed = "中央广播电视总台2025年春节联欢晚会"
	for _, tc := range []struct {
		name, title, code, message string
		id                         int
	}{
		{"原编号有效", galaTitle, "TMDB_ID", "", 1425518},
		{"同编号改名", renamed, "NO_ELIGIBLE_CANDIDATE", "电影《" + renamed + " (2025)》", 1425518},
		{"旧编号不存在且同年同名唯一", galaTitle, "TITLE_EXACT", "", 90000003},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := newMediaDecisionMetadata(tmdb.Item{Kind: "movie", ID: tc.id, Title: tc.title, Date: "2025-01-28"})
			// 搜索结果为空时也应直接核对原编号。
			if tc.id == 1425518 {
				metadata.items = nil
			}
			identity := mediaRegressionRun(galaSource).Groups[0].Identity
			match, decision, err := recognizeMediaWithDecision(context.Background(), metadata, identity)
			if err != nil || decision.ResultCode != tc.code || (match != nil) != (tc.message == "") {
				t.Fatalf("作品判断不符: %+v %+v %v", identity, decision, err)
			}
			organizer := MediaOrganizer{metadata: metadata, templates: organizeDefaultTemplates{}}
			preview, err := organizer.PreviewName(context.Background(), galaSource)
			if err != nil || preview.Source != galaSource || preview.Title != galaTitle || preview.Year != "2025" || preview.Season != nil || preview.Episode != nil {
				t.Fatalf("春晚路径预览解析错误: %+v %v", preview, err)
			}
			if tc.message == "" {
				if preview.Work == nil || preview.Work.ID != tc.id || preview.Work.Kind != "movie" ||
					preview.RelativePath != galaTitle+" (2025) {tmdb-"+strconv.Itoa(tc.id)+"}/"+galaFilename || preview.Message != "" {
					t.Fatalf("命名结果应使用已确认的编号: %+v", preview)
				}
			} else if preview.Work != nil || preview.RelativePath != "" || preview.Message != decision.Message ||
				!strings.Contains(preview.Message, "1425518") || !strings.Contains(preview.Message, tc.message) || !strings.Contains(preview.Message, "忽略旧编号") {
				t.Fatalf("失效编号必须明确诊断并停止命名: %+v", preview)
			}
		})
	}
}

func TestMediaRecognitionTMDBIDDiagnostics(t *testing.T) {
	movie := tmdb.Item{ID: 42, Kind: "movie", Title: "同名作品", Date: "2025-01-01"}
	tv := movie
	tv.Kind = "tv"
	for _, tc := range []struct {
		identity      mediafacts.Identity
		items         []tmdb.Item
		code, message string
	}{
		{mediafacts.Identity{Kind: "tv", TMDBID: 42}, nil, "NO_CANDIDATE", "TMDB 剧集编号 42 不存在"},
		{mediafacts.Identity{Kind: "movie", TMDBID: 42}, nil, "NO_CANDIDATE", "TMDB 电影编号 42 不存在"},
		{mediafacts.Identity{Kind: "tv", KindFromCategory: true, Name: "来源片名", TMDBID: 42}, nil, "NO_CANDIDATE", "TMDB 编号 42 在电影和剧集中均不存在"},
		{mediafacts.Identity{Name: "来源片名", TMDBID: 42}, []tmdb.Item{movie, tv}, "NO_ELIGIBLE_CANDIDATE", "编号 42 对应电影《同名作品 (2025)》、剧集《同名作品 (2025)》"},
		{mediafacts.Identity{Name: "同名作品", TMDBID: 42}, []tmdb.Item{movie, tv}, "AMBIGUOUS_KIND", "编号 42 同时匹配电影与剧集"},
		{mediafacts.Identity{Conflict: "CONTENT_TYPE_CONFLICT,TMDB_ID_CONFLICT"}, nil, "DECLARATION_CONFLICT", "多个冲突的 TMDB 编号"},
	} {
		f := newMediaDecisionMetadata(tc.items...)
		f.items = nil
		match, decision, err := recognizeMediaWithDecision(context.Background(), f, tc.identity)
		if err != nil || match != nil || decision.ResultCode != tc.code || !strings.Contains(decision.Message, tc.message) {
			t.Errorf("编号诊断不符: %+v %+v %v", tc.identity, decision, err)
		}
	}
	movie.Title = "长标题\n" + strings.Repeat("字", 1000)
	summary := mediaRecognitionWorkSummary("movie", &tmdb.Detail{Item: movie})
	if len(summary) > 220 || strings.Contains(summary, "\n") || !strings.HasSuffix(summary, "… (2025)》") {
		t.Fatalf("作品摘要应限制长度并保留年份: %s", summary)
	}
}

func TestMediaOrganizeTaskIgnoreTMDBIDRetry(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		name := "直接恢复"
		if timeout {
			name = "超时重启后普通重试"
		}
		t.Run(name, func(t *testing.T) {
			s, _, store, rule := newMediaOrganizeTest(t)
			metadata := newMediaDecisionMetadata(tmdb.Item{ID: 90000003, Kind: "movie", Title: galaTitle, Date: "2025-01-28"})
			metadata.details["movie:1425518"] = &tmdb.Detail{Item: tmdb.Item{ID: 1425518, Kind: "movie", Title: "中央广播电视总台2025年春节联欢晚会", Date: "2025-01-28"}}
			s.metadata = metadata
			mediaTestFile(t, rule.Source, galaSource, "原文件内容")
			run, err := s.Start(rule.ID)
			if err != nil {
				t.Fatal(err)
			}
			mediaTestProcess(t, s, &run, "scan")
			task, err := s.Task(run.ID, galaSource)
			if err != nil || task.Group.ResultCode != "NO_ELIGIBLE_CANDIDATE" || task.Group.TMDBID != 0 || task.Target != "" ||
				task.Group.Identity.TMDBID != 1425518 || !strings.Contains(task.Message, "1425518") {
				t.Fatalf("未授权忽略旧编号时不能选择同名作品: %+v %v", task, err)
			}
			retry := func(ignore bool) {
				t.Helper()
				queued, err := s.Retry(run.ID, MediaOrganizeCorrection{FileID: galaSource, IgnoreTMDBID: ignore})
				if err != nil || !queued.Group.IgnoreTMDBID || queued.Group.Identity.TMDBID != 0 || queued.Group.Identity.KindFromCategory {
					t.Fatalf("重试未清除来源编号: %+v %v", queued.Group, err)
				}
				run, err = s.Snapshot(run.ID)
				if err != nil {
					t.Fatal(err)
				}
				mediaTestProcess(t, s, &run, "retry")
			}
			if timeout {
				metadata.browseError = context.DeadlineExceeded
				retry(true)
				metadata.browseError = nil
				s, err = NewMediaOrganizer(store, metadata, organizeDefaultTemplates{}, nil, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				task, err = s.Task(run.ID, galaSource)
				if err != nil || task.Group.ResultCode != "METADATA_QUERY_FAILED" || !task.Group.IgnoreTMDBID || task.Group.Identity.TMDBID != 0 {
					t.Fatalf("超时重启后丢失忽略状态: %+v %v", task.Group, err)
				}
			}
			if _, err := os.Stat(filepath.Join(rule.Source, galaSource)); err != nil {
				t.Fatalf("未匹配前来源文件必须保持不动: %v", err)
			}
			retry(!timeout)
			task, err = s.Task(run.ID, galaSource)
			if err != nil || task.Status != "done" || task.Group.TMDBID != 90000003 || task.Group.Kind != "movie" || filepath.Base(task.Target) != galaFilename {
				t.Fatalf("忽略旧编号后未命中新作品: %+v %v", task, err)
			}
		})
	}
}

func TestMediaOrganizeTaskMissingIDManualChoice(t *testing.T) {
	run := mediaRegressionRun(galaSource)
	metadata := newMediaDecisionMetadata(
		tmdb.Item{ID: 90000003, Kind: "movie", Title: galaTitle, Date: "2025-01-28"},
		tmdb.Item{ID: 90000004, Kind: "movie", Title: galaTitle, Date: "2025-01-28"},
	)
	organizer := MediaOrganizer{metadata: metadata}
	if err := organizer.recognize(context.Background(), &run, nil); err != nil || run.Groups[0].TMDBID != 0 ||
		run.Groups[0].ResultCode != "NO_CANDIDATE" || !strings.Contains(run.Groups[0].Message, "1425518") {
		t.Fatalf("同年重名时应保留原编号诊断: %+v %v", run.Groups, err)
	}
	if err := mediaPrepareRetry(&run, MediaOrganizeCorrection{FileID: galaSource, Kind: "movie", TMDBID: 90000004}); err != nil {
		t.Fatal(err)
	}
	if group := run.Groups[len(run.Groups)-1]; group.TMDBID != 90000004 || group.Kind != "movie" || group.IgnoreTMDBID {
		t.Fatalf("未保留手动选择的电影: %+v", group)
	}
}

func TestMediaOrganizeTaskIgnoreTMDBIDConflicts(t *testing.T) {
	const source = "作品名 (2025) {tmdb-42}/作品名 (2025) [tmdbid=43].strm"
	for _, other := range []string{"", "CONTENT_TYPE_CONFLICT"} {
		run := mediaRegressionRun(source)
		if run.Groups[0].Identity.Conflict != "TMDB_ID_CONFLICT" {
			t.Fatal("输入应含编号冲突")
		}
		if other != "" {
			run.Groups[0].Identity.Conflict += "," + other
		}
		input := MediaOrganizeCorrection{FileID: source, IgnoreTMDBID: true}
		if err := mediaPrepareRetry(&run, input); err != nil {
			t.Fatal(err)
		}
		group := &run.Groups[len(run.Groups)-1]
		if !group.IgnoreTMDBID || group.Identity.TMDBID != 0 || group.Identity.TMDBIDSource != "" || group.Identity.Conflict != other {
			t.Fatalf("只应移除编号及其冲突: %+v", group)
		}
		metadata := newMediaDecisionMetadata(tmdb.Item{Kind: "movie", ID: 44, Title: "作品名", Date: "2025-01-01"})
		organizer := MediaOrganizer{metadata: metadata}
		if err := organizer.recognize(context.Background(), &run, nil); err != nil ||
			other == "" && group.TMDBID != 44 || other != "" && (group.ResultCode != "DECLARATION_CONFLICT" || len(metadata.queries) != 0) {
			t.Fatalf("未按剩余声明核验: %+v %v", group, err)
		}
		if err := mediaPrepareRetry(&run, MediaOrganizeCorrection{FileID: source, Kind: "movie", TMDBID: 45}); err != nil || group.IgnoreTMDBID || group.TMDBID != 45 {
			t.Fatalf("手动更换作品未退出忽略状态: %+v %v", group, err)
		}
	}
}

func TestMediaOrganizeTaskIgnoreTMDBIDCategory(t *testing.T) {
	source := strings.Replace(galaSource, "识别失败/", "电视剧/待整理/", 1)
	run := mediaRegressionRun(source)
	metadata := newMediaDecisionMetadata(tmdb.Item{ID: 90000003, Kind: "movie", Title: galaTitle, Date: "2025-01-28"})
	metadata.details["tv:1425518"] = &tmdb.Detail{Item: tmdb.Item{ID: 1425518, Kind: "tv", Title: "同号其他剧集", Date: "2025-01-28"}}
	organizer := MediaOrganizer{metadata: metadata}
	if err := organizer.recognize(context.Background(), &run, nil); err != nil || run.Groups[0].ResultCode != "NO_ELIGIBLE_CANDIDATE" ||
		run.Groups[0].Identity.Kind != "tv" || metadata.detailCalls != 2 || len(metadata.queries) != 0 {
		t.Fatalf("忽略前仅应核对原编号: %+v %v", run.Groups, err)
	}
	input := MediaOrganizeCorrection{FileID: source, IgnoreTMDBID: true}
	if err := mediaPrepareRetry(&run, input); err != nil {
		t.Fatal(err)
	}
	if identity := run.Groups[len(run.Groups)-1].Identity; identity.Kind != "" || identity.KindSource != "" || identity.KindFromCategory {
		t.Fatalf("首次忽略旧编号应立即解除目录分类: %+v", identity)
	}
	if err := mediaPrepareRetry(&run, input); !errors.Is(err, ErrMediaOrganizeInput) {
		t.Fatalf("不应重复忽略编号: %v", err)
	}
	// 普通重试会重新读取原始路径，仍需解除目录分类。
	if err := mediaPrepareRetry(&run, MediaOrganizeCorrection{FileID: source}); err != nil {
		t.Fatal(err)
	}
	group := &run.Groups[len(run.Groups)-1]
	if !group.IgnoreTMDBID || group.Identity.TMDBID != 0 || group.Identity.Kind != "" || group.Identity.KindSource != "" || group.Identity.KindFromCategory {
		t.Fatalf("未释放弱分类和旧编号: %+v", group)
	}
	if err := organizer.recognize(context.Background(), &run, nil); err != nil || group.Kind != "movie" || group.TMDBID != 90000003 ||
		len(metadata.queries) != 1 || metadata.queries[0].Kind != "movie" || metadata.queries[0].Year != "2025" {
		t.Fatalf("解除弱分类后应按年搜索电影并在命中后停止: %+v %+v %v", group, metadata.queries, err)
	}
	t.Run("电影未命中时按年搜索剧集", func(t *testing.T) {
		run := mediaRegressionRun(source)
		if err := mediaPrepareRetry(&run, input); err != nil {
			t.Fatal(err)
		}
		show := tmdb.Item{ID: 90000004, Kind: "tv", Title: galaTitle, Date: "2025-01-28"}
		metadata := newMediaDecisionMetadata(show)
		metadata.itemsByKind = map[string][]tmdb.Item{"tv": {show}}
		organizer := MediaOrganizer{metadata: metadata}
		group := &run.Groups[len(run.Groups)-1]
		if err := organizer.recognize(context.Background(), &run, nil); err != nil || group.Kind != "tv" || group.TMDBID != show.ID ||
			len(metadata.queries) != 2 || metadata.queries[0].Kind != "movie" || metadata.queries[0].Year != "2025" ||
			metadata.queries[1].Kind != "tv" || metadata.queries[1].Year != "2025" || metadata.detailCalls != 1 {
			t.Fatalf("电影搜索为空后应按同年剧集继续核验: %+v %+v %v", group, metadata.queries, err)
		}
	})
}

func TestMediaOrganizeTaskIgnoreTMDBIDStrongKind(t *testing.T) {
	for source, kind := range map[string]string{
		"电视剧/作品名 (2025) {tmdb-42}/作品名.S01E01.strm": "tv",
		"电影/作品名 (2025) {tmdb-42}/作品名.[Movie].strm": "movie",
	} {
		run := mediaRegressionRun(source)
		if err := mediaPrepareRetry(&run, MediaOrganizeCorrection{FileID: source, IgnoreTMDBID: true}); err != nil {
			t.Fatal(err)
		}
		identity := run.Groups[len(run.Groups)-1].Identity
		if identity.TMDBID != 0 || identity.Kind != kind || identity.KindFromCategory {
			t.Fatalf("%s 忽略旧编号不能解除明确类型: %+v", source, identity)
		}
	}
}

func TestMediaOrganizeTaskRetryPendingEventRecovery(t *testing.T) {
	s, _, _, rule := newMediaOrganizeTest(t)
	run := mediaRegressionRun(galaSource)
	run.ID, run.Status, run.Rule = "pending-event", "interrupted", rule
	s.doc.Runs = []MediaOrganizeRun{run}
	s.cloudMonitors = map[string]*mediaCloudRuntime{rule.ID: {rule: rule, eventRecoveryIDs: []string{run.ID}}}
	zero := 0
	for _, input := range []MediaOrganizeCorrection{
		{FileID: galaSource, IgnoreTMDBID: true, Season: &zero},
		{FileID: galaSource, IgnoreTMDBID: true, Episode: &zero},
		{FileID: galaSource, IgnoreTMDBID: true, TMDBID: 42, Kind: "movie"},
	} {
		if _, err := s.RetryContext(context.Background(), run.ID, input); !errors.Is(err, ErrMediaOrganizeInput) {
			t.Fatalf("混传应在运行态检查前拒绝: %+v %v", input, err)
		}
	}
	for _, ignore := range []bool{false, true} {
		_, err := s.RetryContext(context.Background(), run.ID, MediaOrganizeCorrection{FileID: galaSource, IgnoreTMDBID: ignore})
		if !errors.Is(err, ErrMediaOrganizeBusy) || len(s.actions) != 0 || len(s.doc.Runs) != 1 || s.doc.Runs[0].Status != "interrupted" {
			t.Fatalf("事件待恢复时不得入队单条重试: %v %+v", err, s.actions)
		}
	}
}

func TestMediaOrganizeTaskIgnoreTMDBIDGuards(t *testing.T) {
	for _, state := range []string{"同时选片", "同时填季号", "同时填零集", "已完成", "待核实写入", "待核实附件", "已匹配", "无编号", "无片名"} {
		t.Run(state, func(t *testing.T) {
			run := mediaRegressionRun(galaSource)
			input := MediaOrganizeCorrection{FileID: galaSource, IgnoreTMDBID: true}
			zero := 0
			switch state {
			case "同时选片":
				input.Kind, input.TMDBID = "movie", 44
			case "同时填季号":
				input.Season = &zero
			case "同时填零集":
				input.Episode = &zero
			case "无片名":
				input.FileID = "识别失败/{tmdb-42}.strm"
				run = mediaRegressionRun(input.FileID)
				if identity := run.Groups[0].Identity; identity.Name != "" || identity.TMDBID != 42 {
					t.Fatalf("来源应仅含编号: %+v", identity)
				}
			case "已完成":
				run.Entries[0].Status = "done"
				run.Entries = append(run.Entries, MediaOrganizeEntry{VideoID: galaSource, Status: "error"})
			case "待核实写入":
				run.Entries[0].P115Move = &Media115MoveIntent{}
			case "待核实附件":
				run.Entries = append(run.Entries, MediaOrganizeEntry{VideoID: galaSource, P115Move: &Media115MoveIntent{}})
			case "已匹配":
				run.Groups[0].TMDBID = 44
			case "无编号":
				input.FileID = "识别失败/某作品 (2025).strm"
				run = mediaRegressionRun(input.FileID)
			}
			if err := mediaPrepareRetry(&run, input); !errors.Is(err, ErrMediaOrganizeInput) || len(run.Groups) != 1 || run.Groups[0].IgnoreTMDBID {
				t.Fatalf("不应允许忽略编号: %+v %v", run.Groups, err)
			}
		})
	}
}
