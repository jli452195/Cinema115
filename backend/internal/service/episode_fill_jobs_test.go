package service

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"strm115/backend/internal/model"
)

func TestEpisodeFillReceiptsAndLibrary(t *testing.T) {
	ctx := context.Background()
	s, _, library := fillFixture(t, 2)
	plan := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", ""), fillCandidate(2, "Show.S01E02.mkv", ""))
	job, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: plan.PlanID, RequestID: "receipt-1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.store.GetED2KShareBatch(ctx, job.Batches[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(b.Private, &state); err != nil {
		t.Fatal(err)
	}
	advance := func() {
		t.Helper()
		if err := writeED2KSharePrivate(&b.Private, state); err != nil {
			t.Fatal(err)
		}
		b.Revision, err = s.store.SaveED2KShareBatch(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		job, err = s.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	b.Status, b.Stage = "preparing", "prepare"
	b.Items[0].Status, b.Items[1].Status = "ready", "waiting"
	advance()
	if job.Status != "running" || job.WrittenCount != 0 || job.Items[0].Status != "preparing" {
		t.Fatal(job)
	}
	b.Status, b.Stage, b.Message = "attention", "cleanup-uncertain", "回收结果未确认"
	b.ShareURL = "https://115cdn.com/s/example"
	b.Items[1].Status = "ready"
	b.Written = 2
	state.Publish.WrittenPaths = []string{"Show.S01E01 (2).strm", "Show.S01E02.strm"}
	advance()
	if job.Status != "written" || job.WrittenCount != 2 || job.CleanupWarning != b.Message || job.FailedCount != 0 || job.Items[0].WrittenPath != "/strm/tv/Show.S01E01 (2).strm" {
		t.Fatal(job)
	}
	library.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 2}}
	listed, err := s.List(ctx, 72505, 5)
	if err != nil || len(listed) != 1 || listed[0].InLibraryCount != 2 || listed[0].Status != "in_library" || listed[0].CleanupWarning == "" {
		t.Fatal(listed, err)
	}
	active, err := s.store.EpisodeFillActive(ctx, 72505)
	if err != nil || len(active) != 0 {
		t.Fatal(active, err)
	}
}

func TestEpisodeFillPartialPublication(t *testing.T) {
	ctx := context.Background()
	s, _, library := fillFixture(t, 2)
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", ""), fillCandidate(2, "Show.S01E02.mkv", ""))
	job, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "partial-1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.store.GetED2KShareBatch(ctx, job.Batches[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	var state ed2kShareBatchState
	if err := json.Unmarshal(b.Private, &state); err != nil {
		t.Fatal(err)
	}
	b.Items[0].Status, b.Items[1].Status = "excluded", "ready"
	b.Status, b.Written, b.Finished = "completed", 1, true
	state.Publish.WrittenPaths = []string{"Show.S01E02.strm"}
	if err := writeED2KSharePrivate(&b.Private, state); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.SaveED2KShareBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	job, err = s.Get(ctx, job.ID)
	if err != nil || job.Status != "written" || job.WrittenCount != 1 || job.FailedCount != 0 || job.ExcludedCount != 1 || job.Items[0].Status != "excluded" || job.Items[1].WrittenPath != "/strm/tv/Show.S01E02.strm" {
		t.Fatal(job, err)
	}
	active, err := s.store.EpisodeFillActive(ctx, 72505)
	if err != nil || len(active) != 1 || !active[job.Items[1].EpisodeKey] {
		t.Fatal(active, err)
	}
	if _, err := s.Dismiss(ctx, job.ID); err == nil {
		t.Fatal("等待入库时不能关闭横幅")
	}
	library.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 2}}
	job, err = s.Get(ctx, job.ID)
	if err != nil || job.Status != "partial" || job.Stage != "completed" || job.FailedCount != 0 || job.ExcludedCount != 1 || job.Message != "已入库其余剧集，已跳过手动排除项" {
		t.Fatal(job, err)
	}
	r, err := s.store.EpisodeFill(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.Job.Stage, r.Job.ExcludedCount, r.Job.FailedCount = "attention", 0, 1
	if err := s.store.SaveEpisodeFill(ctx, r, job.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if job, err = s.Get(ctx, job.ID); err != nil || job.Stage != "completed" || job.ExcludedCount != 1 {
		t.Fatal(job, err)
	}
	if job, err = s.Dismiss(ctx, job.ID); err != nil || !job.Dismissed {
		t.Fatal(job, err)
	}
	if saved, err := s.store.EpisodeFill(ctx, job.ID); err != nil || !saved.Job.Dismissed || saved.Job.FailedCount != 0 || saved.Job.Stage != "completed" {
		t.Fatal(saved.Job, err)
	}
}

func TestEpisodeFillDeletedShareReleasesMissingEpisodes(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t, 2)
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", ""), fillCandidate(2, "Show.S01E02.mkv", ""))
	j, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "delete-share"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.store.GetED2KShareBatch(ctx, j.Batches[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	b.Status = "attention"
	if _, err = s.store.SaveED2KShareBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	r, err := s.store.EpisodeFill(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.Job.Items[0].WrittenPath, r.Job.Items[0].Status = "first.strm", "written"
	if err = s.store.SaveEpisodeFill(ctx, r, j.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if err = s.shares.Delete(ctx, b.ID, nil); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, 72505, 5)
	if err != nil || len(list) != 1 || list[0].Items[0].Status != "written" || list[0].Items[1].Status != "excluded" || list[0].Items[1].Message != "关联分享批次已删除" || !allBatchesDone(list[0]) {
		t.Fatal(list, err)
	}
	active, err := s.store.EpisodeFillActive(ctx, 72505)
	if err != nil || len(active) != 1 || !active[j.Items[0].EpisodeKey] {
		t.Fatal(active, err)
	}
	runFillWorker(t, s, j.ID)
	if batches, err := s.store.ListED2KShareBatches(ctx, 5, 0); err != nil || len(batches) > 0 {
		t.Fatal("已删除的分享被重新创建", err)
	}
}

func TestEpisodeFillPublishRecordsActualNames(t *testing.T) {
	s, _, in := setupED2KSharePublisher(t)
	var state ED2KSharePublishState
	_, err := s.PublishED2KShare(context.Background(), in, &state, func(context.Context, ED2KSharePublishState) error { return nil })
	if err != nil || !slices.Equal(state.WrittenPaths, []string{"同名.strm", "同名 (2).strm"}) {
		t.Fatal(state.WrittenPaths, err)
	}
}

func TestEpisodeFillRefreshRequiresMappingAndOriginalLibrary(t *testing.T) {
	s := &EmbyService{config: EmbyConfig{RefreshAfterOrganize: true, APIKey: "test", RefreshPathMappings: "/media => /library"}}
	scope := embyScope(s.config)
	s.queueMediaRefresh([]string{"/media/show.strm"}, "old")
	s.queueMediaRefresh([]string{"/media2/other.strm"}, scope)
	if s.refreshCount != 0 {
		t.Fatal("不应刷新另一服务或未映射的路径")
	}
	s.queueMediaRefresh([]string{"/media/show.strm", "/media/show.strm"}, scope)
	if s.refreshCount != 1 {
		t.Fatal("缺少正确的路径刷新")
	}
	for _, paths := range s.refreshPending {
		if _, ok := paths["/library/show.strm"]; !ok {
			t.Fatal(paths)
		}
	}
}

func TestEpisodeFillRecoveryCannotSwitchTarget(t *testing.T) {
	s, _, _ := fillFixture(t, 1)
	c := fillCandidate(1, "Show.S01E01.mkv", "a")
	p := fillPreview(t, s, c)
	snapshot := s.plans[p.PlanID]
	ctx := context.Background()
	j := model.EpisodeFillJob{ID: "test-recovery", TMDBID: 72505, Status: "queued", Total: 1,
		Items:   []model.EpisodeFillItem{{EpisodeKey: model.EpisodeKey{Season: 1, Episode: 1}, Status: "queued"}},
		Batches: []model.EpisodeFillBatch{{Index: 0, Total: 1, Status: "queued"}}}
	r, err := s.store.CreateEpisodeFill(ctx, "test-recovery-id", model.EpisodeFillRecord{Job: j, Target: snapshot.target, Dispatches: []model.EpisodeFillDispatch{{RequestID: "child-request", Links: []string{c.URL}}}})
	if err != nil {
		t.Fatal(err)
	}
	s.shares.shares.Settings.value.Generation.OutputDir = "other"
	recovered, err := s.reconcile(ctx, r, true)
	if err != nil || recovered.Status != "failed" || recovered.Items[0].TaskID != "" {
		t.Fatal(recovered, err)
	}
	active, err := s.store.EpisodeFillActive(ctx, 72505)
	if err != nil || len(active) != 0 {
		t.Fatal(active, err)
	}
	batches, err := s.store.ListED2KShareBatches(ctx, 5, 0)
	if err != nil || len(batches) != 0 {
		t.Fatal(batches, err)
	}
}
