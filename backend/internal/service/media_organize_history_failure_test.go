package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/naming"
)

type mediaFailureCountingMetadata struct {
	*mediaRecognitionFake
	details int
}

func (m *mediaFailureCountingMetadata) Details(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	m.details++
	return m.mediaRecognitionFake.Details(ctx, kind, id)
}

type mediaFailureTemplateVersion int64

func (v mediaFailureTemplateVersion) NamingTemplate(ctx context.Context, kind naming.Kind) (naming.Snapshot, error) {
	snapshot, err := (organizeDefaultTemplates{}).NamingTemplate(ctx, kind)
	snapshot.Revision = int64(v)
	return snapshot, err
}

func mediaFailureScan(t *testing.T, s *MediaOrganizer, rule MediaOrganizeRule, trigger string) MediaOrganizeRun {
	t.Helper()
	run, err := s.queueTriggeredScanLocked(rule, trigger)
	if err != nil {
		t.Fatal(err)
	}
	mediaTestProcess(t, s, &run, "auto")
	return run
}

func TestMediaHistoryFailureAutoScanSkipsUnchangedAndRechecksEdits(t *testing.T) {
	s, db, dir := newMediaSQLiteTest(t)
	metadata := &mediaFailureCountingMetadata{mediaRecognitionFake: &mediaRecognitionFake{}}
	s.metadata = metadata
	rule, err := s.SaveRule(MediaOrganizeRule{Name: "定时整理", Storage: "local", Source: t.TempDir(), Target: t.TempDir(), IntervalSeconds: 300, AttachmentCleanupEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	const name = "season/Unknown.S01E01.strm"
	for _, file := range []string{name, "season/Unknown.S01E01.ass", "season/Unknown.S01E01.nfo"} {
		mediaTestFile(t, rule.Source, file, file)
	}
	first := mediaFailureScan(t, s, rule, "schedule")
	if metadata.browseCalls == 0 || first.Entries[0].Status != "needs_match" || first.Entries[0].Result.NamingRevision == "" {
		t.Fatal("首次扫描应查询并保存失败上下文", first)
	}
	s, err = OpenMediaOrganizerSQLite(context.Background(), db, dir, "test", metadata, organizeDefaultTemplates{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	initialCalls, initialDetails := metadata.browseCalls, metadata.details
	rule.LastScan, rule.NextScanAt = time.Now(), time.Now().Add(time.Hour)
	for _, trigger := range []string{"schedule", "realtime"} {
		next := mediaFailureScan(t, s, rule, trigger)
		if len(next.Entries) != 0 || len(next.Groups) != 0 || metadata.browseCalls != initialCalls || metadata.details != initialDetails {
			t.Fatal("未变化视频和附件不应重复识别", next, metadata)
		}
		if rows, err := db.LoadMediaOrganizeRuns(context.Background(), []string{next.ID}, "", ""); err != nil || len(rows) != 0 {
			t.Fatal("没有新任务的自动扫描不应保留空批次", rows, err)
		}
		if page := mediaHistoryTest(t, s, "", "failed", 1); page.Total != 1 || page.Items[0].RunID != first.ID {
			t.Fatal("跳过时保留原失败记录", page)
		}
	}
	for _, file := range []string{"season/Unknown.S01E01.ass", "season/Unknown.S01E01.nfo"} {
		if _, err := os.Stat(filepath.Join(rule.Source, file)); err != nil {
			t.Fatal("跳过视频时不能清理关联附件", err)
		}
	}
	for _, reason := range []string{"manual", "template", "rule", "file"} {
		trigger := "schedule"
		switch reason {
		case "manual":
			trigger = "manual"
		case "template":
			s.templates = mediaFailureTemplateVersion(2)
		case "rule":
			rule.Name = "规则已修改"
		case "file":
			mediaTestFile(t, rule.Source, name, "文件已修改")
		}
		before := metadata.browseCalls
		next := mediaFailureScan(t, s, rule, trigger)
		if metadata.browseCalls <= before || len(next.Entries) == 0 {
			t.Fatal("必须重新发起识别", reason, next)
		}
		page := mediaHistoryTest(t, s, "", "failed", 1)
		want := 1
		if reason == "file" {
			want = 2
		}
		if page.Total != want || page.Items[0].RunID != next.ID {
			t.Fatal("只收敛同一未变化来源", reason, page)
		}
	}
}

func TestMediaHistoryFailureTransientAndRealtimeCooldown(t *testing.T) {
	s, metadata, _, rule := newMediaOrganizeTest(t)
	metadata.items = nil
	metadata.err = errors.New("测试元数据暂不可用")
	const name = "Unknown.S01E01.mkv"
	mediaTestFile(t, rule.Source, name, "source")
	for _, trigger := range []string{"schedule", "realtime", "schedule"} {
		before := metadata.browseCalls
		next := mediaFailureScan(t, s, rule, trigger)
		page := mediaHistoryTest(t, s, "", "failed", 1)
		if before == metadata.browseCalls || page.Total != 1 || page.Items[0].RunID != next.ID || !strings.Contains(page.Items[0].Message, "查询暂未完成") {
			t.Fatal("临时故障应允许重查但只保留一张卡片", page, next)
		}
	}
	metadata.err = nil
	rule.Failure = t.TempDir()
	rule, err := s.SaveRule(rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rule.Failure); err != nil {
		t.Fatal(err)
	}
	mediaTestFile(t, rule.Source, "Unknown.S01E02.mkv", "second")
	broken := mediaFailureScan(t, s, rule, "realtime")
	task, err := s.Task(broken.ID, name)
	if err != nil || !strings.Contains(task.Message, "移入失败目录失败：") || !strings.Contains(task.Message, broken.Entries[0].Failure.Message) {
		t.Fatal("详情应包含隔离错误", task, err)
	}
	if page := mediaHistoryTest(t, s, "", "failed", 1); page.Total != 2 || !slices.ContainsFunc(page.Items, func(item MediaOrganizeHistoryItem) bool {
		return item.FileID == name && item.Message == task.Message
	}) {
		t.Fatal("历史应展示与详情相同的隔离错误", page)
	}
	before := metadata.browseCalls
	if next := mediaFailureScan(t, s, rule, "realtime"); len(next.Entries) != 0 || before != metadata.browseCalls {
		t.Fatal("失败目录不可用时合并短时事件", next)
	}
	if err := os.Mkdir(rule.Failure, 0755); err != nil {
		t.Fatal(err)
	}
	if next := mediaFailureScan(t, s, rule, "schedule"); len(next.Entries) == 0 || next.Entries[0].Failure.State != "stored" {
		t.Fatal("定时扫描应重新尝试隔离", next)
	}
}

func TestMediaHistoryFailureManualRetryAndMixedScan(t *testing.T) {
	s, metadata, _, rule := newMediaOrganizeTest(t)
	metadata.items = nil
	const name = "Unknown.S01E01.mkv"
	mediaTestFile(t, rule.Source, name, "source")
	first := mediaFailureScan(t, s, rule, "schedule")
	before := metadata.browseCalls
	if _, err := s.Retry(first.ID, MediaOrganizeCorrection{FileID: name}); err != nil {
		t.Fatal(err)
	}
	retry, err := s.Snapshot(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	mediaTestProcess(t, s, &retry, "retry")
	if metadata.browseCalls == before {
		t.Fatal("定时扫描创建的失败任务手动重试必须查询")
	}
	mediaTestFile(t, rule.Source, "Other.S01E01.mkv", "other")
	mixed := mediaFailureScan(t, s, rule, "realtime")
	if len(mixed.Entries) != 1 || mixed.Entries[0].File.ID != "Other.S01E01.mkv" {
		t.Fatal("仅跳过旧视频，新视频仍要识别", mixed)
	}
}

func TestMediaHistoryFailureMergeBatchProgress(t *testing.T) {
	s, _, _ := newMediaSQLiteTest(t)
	old := mediaRecordFixture("batch", "partial", 1)
	e := &old.Entries[0]
	e.Status, e.Result.Status, e.Modified, e.LocalIdentity = "invalid", "error", 123, "native"
	var current MediaOrganizeRun
	cloneMediaRun(old, &current)
	current.ID, current.Trigger, current.UpdatedAt = "latest", "realtime", time.Now()
	current.Entries[0].Result.At = current.UpdatedAt
	old.RetryBatchID, old.TaskFileIDs = "batch", []string{e.File.ID}
	s.doc.RetryBatch = &MediaOrganizeRetryProgress{ID: old.RetryBatchID, Status: "running", Total: 1, Pending: 1}
	saveMediaFixtures(t, s, old)
	saveMediaFixtures(t, s, current)
	page := mediaHistoryTest(t, s, "", "failed", 1)
	if page.Total != 1 || page.Items[0].RunID != current.ID || page.RetryBatch == nil || page.RetryBatch.Status != "completed" ||
		page.RetryBatch.Skipped != 1 || page.RetryBatch.Pending != 0 || page.RetryBatch.Failed != 0 {
		t.Fatal("旧重试选择被收敛时只能结算一次跳过", page)
	}
}

func TestMediaHistoryFailurePreservesStoredEvidence(t *testing.T) {
	for _, scenario := range []string{"失败根目录改变", "同名字幕改变"} {
		t.Run(scenario, func(t *testing.T) {
			s, metadata, _, rule := newMediaOrganizeTest(t)
			metadata.items = nil
			rule.Failure = t.TempDir()
			rule, err := s.SaveRule(rule)
			if err != nil {
				t.Fatal(err)
			}
			const video = "Unknown.S01E01.mkv"
			const sub = "Unknown.S01E01.ass"
			mediaTestFile(t, rule.Source, video, "video")
			mediaTestFile(t, rule.Source, sub, "first")
			first := mediaFailureScan(t, s, rule, "manual")
			original := rule.Failure
			if err := os.Link(filepath.Join(original, video), filepath.Join(rule.Source, video)); err != nil {
				t.Fatal(err)
			}
			if scenario == "失败根目录改变" {
				rule.Failure = t.TempDir()
				rule, err = s.SaveRule(rule)
				if err != nil {
					t.Fatal(err)
				}
			}
			mediaTestFile(t, rule.Source, sub, "later")
			next := mediaFailureScan(t, s, rule, "schedule")
			if len(next.Entries) != 2 || next.Entries[0].Failure == nil || next.Entries[0].Failure.State != "stored" || next.Entries[1].Failure == nil || next.Entries[1].Failure.State != "stored" {
				t.Fatal("再次入源后应确认第二次隔离", next.Entries)
			}
			task, err := s.Task(first.ID, video)
			if err != nil || task.Rule.Failure != original || len(task.Entries) != 2 || task.Entries[1].Failure == nil || task.Entries[1].Failure.State != "stored" {
				t.Fatal("同一主视频再次隔离不能丢掉原任务证据", task, err)
			}
			if body, err := os.ReadFile(filepath.Join(original, mediaFailureRelative(task.Entries[1]))); err != nil || string(body) != "first" {
				t.Fatal("旧字幕的隔离证据必须仍指向原文件", string(body), err)
			}
		})
	}
}

func TestMediaHistoryFailureNumberingContext(t *testing.T) {
	for _, scenario := range []string{"新集补全连续编号", "跳过的旧集仍提供编号证据"} {
		t.Run(scenario, func(t *testing.T) {
			adjacent := scenario == "跳过的旧集仍提供编号证据"
			s, _, _, rule := newMediaOrganizeTest(t)
			metadata := &mediaCollectionMetadata{}
			s.metadata = metadata
			mediaTestFile(t, rule.Source, "Show 10.mkv", "10")
			if adjacent {
				mediaTestFile(t, rule.Source, "Show 11.mkv", "11")
			}
			first := mediaFailureScan(t, s, rule, "schedule")
			if first.Status != "partial" || len(first.Entries) == 0 || len(first.Groups) != 1 || first.Entries[0].Status != "needs_match" || (first.Groups[0].Identity.Kind == "tv") != adjacent {
				t.Fatal("首轮应保留未识别文件及其编号上下文", first.Groups, first.Entries)
			}
			if unchanged := mediaFailureScan(t, s, rule, "realtime"); len(unchanged.Entries) != 0 {
				t.Fatal("编号上下文未变化时应继续跳过", unchanged.Entries)
			}
			item := tmdb.Item{ID: 42, Kind: "tv", Title: "Show", Date: "2024-01-01"}
			metadata.items = []tmdb.Item{item}
			metadata.details = map[int]*tmdb.Detail{42: {Item: item}}
			want := []int{10, 11}
			if adjacent {
				mediaTestFile(t, rule.Source, "Show 24.mkv", "24")
				want = []int{24}
			} else {
				mediaTestFile(t, rule.Source, "Show 11.mkv", "11")
			}
			next := mediaFailureScan(t, s, rule, "schedule")
			if len(next.Groups) != 1 || next.Groups[0].TMDBID != 42 || next.Groups[0].Kind != "tv" || len(next.Entries) != len(want) {
				t.Fatal("应按完整稳定文件集判断连续编号", next.Groups, next.Entries)
			}
			for i, e := range next.Entries {
				if e.Status != "done" || e.File.Episode != want[i] {
					t.Fatal("集号或整理结果错误", e)
				}
			}
		})
	}
}

func TestMediaHistoryFailureMergesColdBacklog(t *testing.T) {
	s, db, _ := newMediaSQLiteTest(t)
	base := mediaRecordFixture("current", "partial", 3)
	for i := range base.Entries {
		entry := &base.Entries[i]
		entry.LocalIdentity, entry.Modified = entry.File.ID, 123
		entry.Status, entry.Result.Status = "needs_match", "error"
	}
	history := make([]MediaOrganizeRun, 0, 64)
	for i := range cap(history) {
		old := base
		old.ID = fmt.Sprintf("old-%d", i)
		history = append(history, old)
	}
	saveMediaFixtures(t, s, history...)
	s.releaseHistoryLocked()
	base.Trigger, base.UpdatedAt = "schedule", time.Now()
	for i := range base.Entries {
		base.Entries[i].Result.At = base.UpdatedAt
	}
	saveMediaFixtures(t, s, base)
	rows, err := db.LoadMediaOrganizeRuns(context.Background(), nil, base.Rule.ID, "")
	if err != nil || len(rows) != 1 || len(s.doc.Runs) != 0 {
		t.Fatal("应删除全部重复批次并释放冷历史", len(rows), len(s.doc.Runs), err)
	}
	page := mediaHistoryTest(t, s, "", "failed", 1)
	if page.Total != 3 || slices.ContainsFunc(page.Items, func(item MediaOrganizeHistoryItem) bool { return item.RunID != base.ID }) {
		t.Fatal("同批三个新任务必须全部保留", page)
	}
}

func TestMediaHistoryFailureMergeGuards(t *testing.T) {
	for _, storageType := range []string{"local", "115", "cd2"} {
		t.Run(storageType, func(t *testing.T) {
			s, _, _ := newMediaSQLiteTest(t)
			old := mediaRecordFixture("same", "partial", 1)
			old.Rule.Storage = storageType
			e := &old.Entries[0]
			e.Status, e.Result.Status, e.Modified, e.LocalIdentity, e.CD2FileID = "needs_match", "error", 123, "native", "cd2-native"
			e.File.Size, e.File.SHA1 = 42, strings.Repeat("a", 40)
			e.CD2Hashes = map[uint32]string{2: e.File.SHA1}
			duplicate := func(id string) MediaOrganizeRun {
				var run MediaOrganizeRun
				cloneMediaRun(old, &run)
				run.ID = id
				return run
			}
			current := duplicate("new")
			current.Trigger, current.UpdatedAt = "schedule", time.Now()
			current.Entries[0].Result.At = current.UpdatedAt
			saved := []MediaOrganizeRun{old}
			for _, id := range []string{"active", "inFlight", "queued", "running", "recovery", "moving", "stored", "pending115", "attachment", "storedSubtitle", "changed", "binding", "differentRule", "newer", "mixed"} {
				run := duplicate(id)
				entry := &run.Entries[0]
				switch id {
				case "queued", "running":
					run.Status = id
				case "moving", "stored":
					entry.Failure = &MediaOrganizeFailure{State: id}
				case "pending115":
					entry.P115Move = &Media115MoveIntent{}
				case "attachment", "storedSubtitle", "mixed":
					sub := *entry
					sub.File.ID, sub.File.MediaType, sub.VideoID = "subtitle.ass", "subtitle", entry.File.ID
					if id == "attachment" {
						sub.AttachmentKeep = &MediaAttachmentKeepIntent{Phase: "moving"}
					} else if id == "storedSubtitle" {
						sub.Failure = &MediaOrganizeFailure{State: "stored", RelativePath: "subtitle.ass"}
						other := sub
						other.Failure = &MediaOrganizeFailure{State: "stored", RelativePath: "subtitle (冲突 2).ass"}
						current.Entries = append(current.Entries, other)
					} else {
						sub.File.ID, sub.File.MediaType, sub.VideoID = "other.mkv", "video", ""
					}
					run.Entries = append(run.Entries, sub)
				case "changed":
					entry.LocalIdentity, entry.CD2FileID, entry.File.SHA1 = "other", "other", "other"
				case "binding":
					run.Rule.Target = "/other"
				case "differentRule":
					run.Rule.ID = "other"
				case "newer":
					entry.Result.At = current.UpdatedAt.Add(time.Minute)
				}
				saved = append(saved, run)
			}
			saveMediaFixtures(t, s, saved...)
			s.active = "active"
			s.inFlight = map[string]map[string]int{"inFlight": {e.File.ID: 1}}
			s.cloudMonitors = map[string]*mediaCloudRuntime{old.Rule.ID: {eventRecoveryIDs: []string{"recovery"}}}
			saveMediaFixtures(t, s, current)
			rows, err := s.db.LoadMediaOrganizeRuns(context.Background(), nil, "", "")
			if err != nil {
				t.Fatal(err)
			}
			found := make([]string, 0, len(rows))
			for _, raw := range rows {
				run, err := mediaDecodeStoredRun(raw)
				if err != nil {
					t.Fatal(err)
				}
				found = append(found, run.ID)
				if run.ID == "mixed" && (len(run.Entries) != 1 || run.Entries[0].File.ID != "other.mkv") {
					t.Fatal("同批其他视频应保留", run)
				}
			}
			if len(found) != len(saved) || slices.Contains(found, old.ID) || !slices.Contains(found, current.ID) {
				t.Fatal("只可删除未受保护的旧失败", found)
			}
		})
	}
}

func TestMediaHistoryFailureRenderDiagnostics(t *testing.T) {
	for _, code := range []string{"METADATA_QUERY_FAILED", "SEARCH_INCOMPLETE", "DECLARATION_CONFLICT", "AMBIGUOUS_KIND", "CONTENT_TYPE_MISMATCH", "CONTENT_TYPE_UNKNOWN", "NO_CANDIDATE", ""} {
		t.Run(code, func(t *testing.T) {
			s, _, _, _ := newMediaOrganizeTest(t)
			run := mediaRecordFixture("diagnostic", "partial", 1)
			run.Entries[0].Status, run.Entries[0].Result = "pending", nil
			run.Groups[0].ResultCode = code
			want := "同名候选过多，请指定作品"
			if code == "" {
				want = "请选择对应作品"
			} else {
				run.Groups[0].Message = want
			}
			if err := s.render(context.Background(), &mediaOrganizeFiles{}, &run); err != nil {
				t.Fatal(err)
			}
			if run.Entries[0].Message != want || mediaTasks(run)[0].Message != want {
				t.Fatal("文件和卡片必须优先展示具体诊断", run.Entries[0])
			}
			run.Entries[0].Failure = &MediaOrganizeFailure{State: "pending", Message: want}
			if mediaTasks(run)[0].Message != want {
				t.Fatal("隔离错误不能重复追加")
			}
		})
	}
}

func TestMediaHistoryFailureCloudScanSkipsUnchanged(t *testing.T) {
	for _, storageType := range []string{"115", "cd2"} {
		t.Run(storageType, func(t *testing.T) {
			var s *MediaOrganizer
			var rule MediaOrganizeRule
			const name = "Unknown.S01E01.mkv"
			const sub = "Unknown.S01E01.ass"
			var change func()
			if storageType == "115" {
				organizer, drive, files, run, _ := newMedia115PipelineTest(t)
				defer files.close()
				s, rule = organizer, run.Rule
				drive.dirs["10"] = []p115.ShareFile{{ID: "501", Name: name, Size: 123, SHA1: strings.Repeat("a", 40)}, {ID: "502", Name: sub, Size: 5}}
				change = func() { drive.dirs["10"][0].SHA1 = strings.Repeat("b", 40) }
			} else {
				organizer, _, _, connection, config := newMediaCD2Organizer(t)
				s, rule = organizer, config
				fs := connection.filesystem
				file := fs.add(path.Join(rule.Source, name), false, 123)
				fs.add(path.Join(rule.Source, sub), false, 5)
				change = func() {
					file.ID = "new-native-id"
					fs.files[file.Path] = file
				}
			}
			metadata := &mediaFailureCountingMetadata{mediaRecognitionFake: &mediaRecognitionFake{}}
			s.metadata = metadata
			first := mediaFailureScan(t, s, rule, "manual")
			if len(first.Entries) != 2 || metadata.browseCalls == 0 {
				t.Fatal("首次扫描应产生未匹配视频和关联字幕", first)
			}
			before, details := metadata.browseCalls, metadata.details
			if next := mediaFailureScan(t, s, rule, "schedule"); len(next.Entries) != 0 || before != metadata.browseCalls || details != metadata.details {
				t.Fatal("云端重复扫描应跳过视频及附件", next)
			}
			change()
			if next := mediaFailureScan(t, s, rule, "schedule"); len(next.Entries) != 2 || before == metadata.browseCalls {
				t.Fatal("云端身份变化必须重新识别", next)
			}
		})
	}
}

func TestMediaHistoryFailureSkipBoundaries(t *testing.T) {
	current := mediaRecordFixture("current", "scanning", 1)
	current.Trigger, current.RecognitionVersion = "schedule", MediaRecognitionPolicyVersion
	old := current
	old.Status = "partial"
	e := old.Entries[0]
	e.Status, e.Result.Status, e.Result.NamingRevision = "invalid", "error", "templates"
	if !mediaReusableFailure(old, current, e, MediaOrganizeGroup{}, "templates") {
		t.Fatal("确定性无效命名应允许跳过")
	}
	for _, reason := range []string{"version", "classification", "recognition", "target", "temporary", "conflict", "failure-dir", "template"} {
		previous, entry := old, e
		var group MediaOrganizeGroup
		revision := "templates"
		switch reason {
		case "version":
			previous.RecognitionVersion = "old"
		case "classification":
			previous.Classification.Revision = "changed"
		case "recognition":
			previous.Recognition.Revision = "changed"
		case "target":
			entry.ResultCode = "TARGET_EXISTS"
		case "temporary":
			group.ResultCode = "METADATA_QUERY_FAILED"
		case "conflict":
			entry.Status = "conflict"
		case "failure-dir":
			previous.Rule.Failure = "changed"
		case "template":
			revision = "changed"
		}
		if mediaReusableFailure(previous, current, entry, group, revision) {
			t.Fatal("不能跳过", reason)
		}
	}
}
