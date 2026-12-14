package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func TestEpisodeFillConanIgnoresUnrelatedFiles(t *testing.T) {
	s, _, l := fillFixture(t, 1223)
	for start := 1; start <= 1220; start += 100 {
		l.match.Items = append(l.match.Items, model.EmbyItem{Type: "Episode", Season: 1, Episode: start, EndEpisode: min(start+99, 1220)})
	}
	var inputs []EpisodeFillCandidate
	for i := 1; i <= 811; i++ {
		inputs = append(inputs, fillCandidate(i, fmt.Sprintf("Conan.S01E%04d.mkv", i), "a"))
	}
	for range 17 {
		inputs = append(inputs, EpisodeFillCandidate{URL: "bad"})
	}
	for i := 1221; i <= 1223; i++ {
		inputs = append(inputs, fillCandidate(i, fmt.Sprintf("名侦探柯南 S01E%d.mkv", i), "a"))
	}
	p := fillPreview(t, s, inputs...)
	if len(inputs) != 831 || p.Summary.MissingTotal != 3 || len(p.Episodes) != 3 || p.Summary.IgnoredCandidateCount != 828 || p.Skipped == nil || len(p.Skipped) != 0 || p.Summary.SkippedCount != 0 || len(p.Uncovered) != 0 {
		t.Fatal(p.Summary, p.Skipped)
	}
	for _, v := range p.Episodes {
		link, err := parseED2KImport(v.URL)
		if err != nil || link.Name != v.FileName || ed2kResourceKey(link.Hash, link.Size) != v.CandidateID || strings.Contains(v.URL, " ") {
			t.Fatal(v, err)
		}
	}
	inputs = append(inputs, fillCandidate(2000, "Conan.S01E1221.txt", ""), fillCandidate(2001, "Conan.S01E1222-E1223.mkv", ""))
	if p = fillPreview(t, s, inputs...); len(p.Skipped) != 0 || p.Summary.IgnoredCandidateCount != 828 {
		t.Fatal(p)
	}
}

func fillDirectFixture(t *testing.T, s *EpisodeFillService) model.ED2KSTRMTarget {
	t.Helper()
	ctx := context.Background()
	d, err := NewED2KSTRMService(ctx, s.store, s.shares.accounts, nil, nil, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.ED2KSTRM = d
	if _, err = d.SaveSettings(ctx, model.ED2KSTRMSettings{BaseURL: "https://cinema.example"}); err != nil {
		t.Fatal(err)
	}
	target, err := d.SaveTarget(ctx, model.ED2KSTRMTarget{Name: "剧集", OutputDir: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func fillCloudFixture(s *EpisodeFillService, stub *cloudWorkflowStub) *CloudTargetSelection {
	account := s.shares.accounts.PrimaryID()
	s.CloudDownloads = &CloudDownloadService{Accounts: s.shares.accounts, Client: stub, Coordinator: &CloudDownloadCoordinator{}}
	s.CloudSettings = &CloudDownloadSettings{value: cloudDownloadDocument{Targets: []CloudDownloadTarget{{ID: "download", Name: "剧集", AccountID: account, TargetCID: "9", TargetPath: "/剧集"}}}}
	return &CloudTargetSelection{ProfileID: "download", AccountID: account, TargetCID: "9"}
}

func runFillWorker(t *testing.T, s *EpisodeFillService, id string) model.EpisodeFillJob {
	t.Helper()
	ctx := context.Background()
	r, err := s.store.EpisodeFill(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.reconcile(ctx, r, true)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestEpisodeFillDirectImportAndConfirm(t *testing.T) {
	ctx := context.Background()
	s, _, lib := fillFixture(t, 1, 1)
	target := fillDirectFixture(t, s)
	s.shares.DownloadSettings = nil
	s.shares.shares.Settings.value.Generation.MinSizeMB = 100
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", ""), fillCandidate(2, "Show.S02E01.mkv", ""))
	if p.Readiness.Ready || len(p.Episodes) != 2 || len(p.Batches) != 2 {
		t.Fatal(p)
	}
	s.shares.shares.Settings.value.Generation.OutputDir = "changed"
	in := EpisodeFillSelection{PlanID: p.PlanID, RequestID: "direct-test-1", Delivery: fillDirect, ED2KSTRMTargetID: target.ID}
	j, err := s.Apply(ctx, 72505, in)
	if err != nil || j.Delivery != fillDirect || j.Status != "running" || j.OutputDir != "/strm/direct" || len(j.Batches) != 1 || j.Items[0].TaskID == "" || j.Items[0].TaskID == j.Items[1].TaskID {
		t.Fatal(j, err)
	}
	d := s.ED2KSTRM
	replay, err := s.Apply(ctx, 72505, in)
	if err != nil || replay.ID != j.ID || len(d.Tasks()) != 2 {
		t.Fatal(replay, err)
	}
	conflict := in
	conflict.ED2KSTRMTargetID = "other"
	_, err = s.Apply(ctx, 72505, conflict)
	assertFillError(t, err, "request_conflict")
	_, err = s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: in.RequestID})
	assertFillError(t, err, "request_conflict")
	for _, v := range d.List() {
		if v.SHA1 != "" {
			t.Fatal("不能把 ED2K 哈希当作 SHA1")
		}
		v.SHA1, v.Status, v.Stage = ed2kSTRMTestSHA1, "ready", "ready"
		if err := d.save(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if ok, err := d.advanceExport(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	s.ED2KSTRM, err = NewED2KSTRMService(ctx, s.store, s.shares.accounts, nil, nil, nil, d.Root)
	if err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "written" || j.WrittenCount != 2 || j.Items[0].WrittenPath != "/strm/direct/Show.S01E01.strm" {
		t.Fatal(j)
	}
	raw, err := os.ReadFile(filepath.Join(d.Root, "direct", "Show.S01E01.strm"))
	if err != nil || !strings.Contains(string(raw), ed2kSTRMTestSHA1) {
		t.Fatal(err, string(raw))
	}
	lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1}, {Type: "Episode", Season: 2, Episode: 1}}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "in_library" || j.InLibraryCount != 2 {
		t.Fatal(j)
	}
}

func TestEpisodeFillDirectDiscardIsNotExport(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t, 1)
	target := fillDirectFixture(t, s)
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", ""))
	j, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "discard-test", Delivery: fillDirect, ED2KSTRMTargetID: target.ID})
	if err != nil {
		t.Fatal(err)
	}
	d := s.ED2KSTRM
	task := d.Tasks()[0]
	task.Status, task.Message = "failed", "写入失败"
	if err := d.saveExport(ctx, task); err != nil {
		t.Fatal(err)
	}
	if j = runFillWorker(t, s, j.ID); j.Status != "attention" {
		t.Fatal(j)
	}
	if err := d.DeleteTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if j = runFillWorker(t, s, j.ID); j.Status != "failed" || j.WrittenCount != 0 || j.Items[0].WrittenPath != "" {
		t.Fatal(j)
	}
}

func TestEpisodeFillCloudPartialStopsFollowingChunks(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t, 101)
	calls := 0
	cloud := fillCloudFixture(s, &cloudWorkflowStub{addURLs: func(_ context.Context, _ string, urls []string, _ string) ([]p115.CloudURLAddResult, error) {
		calls++
		if len(urls) != 100 {
			t.Fatal(len(urls))
		}
		results := make([]p115.CloudURLAddResult, 99)
		for i := range results {
			results[i] = p115.CloudURLAddResult{URL: urls[i], Confirmed: true, Rejected: i == 0}
		}
		return results, nil
	}})
	var files []EpisodeFillCandidate
	for i := 1; i <= 101; i++ {
		files = append(files, fillCandidate(i, fmt.Sprintf("Show.S01E%03d.mkv", i), "a"))
	}
	p := fillPreview(t, s, files...)
	in := EpisodeFillSelection{PlanID: p.PlanID, RequestID: "cloud-partial", Delivery: fillCloud, CloudDownloadTarget: cloud}
	j, err := s.Apply(ctx, 72505, in)
	if err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	j = runFillWorker(t, s, j.ID)
	if calls != 1 || j.Status != "partial" || j.WrittenCount != 98 || j.FailedCount != 2 || j.Items[99].Status != "attention" || j.Items[100].Status != "failed" {
		t.Fatal(j.Batches, calls)
	}
	if active, err := s.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) != 99 {
		t.Fatal(len(active), err)
	}
	cloud.TargetCID = "other"
	_, err = s.Apply(ctx, 72505, in)
	assertFillError(t, err, "request_conflict")
}

func TestEpisodeFillDeliveryChanges(t *testing.T) {
	for _, mode := range []string{"direct_directory", "direct_base", "direct_account", "cloud_directory", "cloud_account"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, _, _ := fillFixture(t, 1)
			target := fillDirectFixture(t, s)
			cloud := fillCloudFixture(s, &cloudWorkflowStub{})
			p := fillPreview(t, s, fillCandidate(1, "Test.S01E01.mkv", ""))
			in := EpisodeFillSelection{PlanID: p.PlanID, RequestID: "test-drift", Delivery: fillDirect, ED2KSTRMTargetID: target.ID}
			if strings.HasPrefix(mode, "cloud") {
				in.Delivery, in.ED2KSTRMTargetID, in.CloudDownloadTarget = fillCloud, "", cloud
			}
			switch mode {
			case "direct_directory":
				target.OutputDir = "another"
				if _, err := s.ED2KSTRM.SaveTarget(ctx, target); err != nil {
					t.Fatal(err)
				}
			case "direct_base":
				if _, err := s.ED2KSTRM.SaveSettings(ctx, model.ED2KSTRMSettings{BaseURL: "https://changed.example"}); err != nil {
					t.Fatal(err)
				}
			case "cloud_directory":
				s.CloudSettings.value.Targets[0].TargetCID = "10"
			default:
				a, err := s.shares.accounts.Get(cloud.AccountID)
				if err != nil {
					t.Fatal(err)
				}
				cookie := "UID=456_B; CID=changed"
				if err := s.shares.accounts.Update(a.ID, a.Revision, a.Name, &cookie); err != nil {
					t.Fatal(err)
				}
			}
			_, err := s.Apply(ctx, 72505, in)
			assertFillError(t, err, "config_changed")
			if active, err := s.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) > 0 {
				t.Fatal(active, err)
			}
		})
	}
}

func TestEpisodeFillCloudDownload(t *testing.T) {
	for _, mode := range []string{"accepted", "uncertain", "interrupted", "changed", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, _, lib := fillFixture(t, 1)
			calls := 0
			cloud := fillCloudFixture(s, &cloudWorkflowStub{add: func(_ context.Context, cookie, raw, cid string) (json.RawMessage, error) {
				calls++
				if cid != "9" || cookie != "UID=123_A; CID=original" || !strings.Contains(raw, "Test.S01E01.mkv") {
					t.Fatal("凭据或目录错误")
				}
				if mode == "uncertain" {
					return nil, context.DeadlineExceeded
				}
				if mode == "rejected" {
					return nil, p115.ErrCloudSubmissionRejected
				}
				return nil, nil
			}})
			p := fillPreview(t, s, fillCandidate(1, "Test.S01E01.mkv", ""))
			in := EpisodeFillSelection{PlanID: p.PlanID, RequestID: "cloud-test-1", Delivery: fillCloud, CloudDownloadTarget: cloud}
			j, err := s.Apply(ctx, 72505, in)
			if err != nil || j.Delivery != fillCloud || j.OutputDir != "/剧集" || j.Status != "queued" || calls != 0 {
				t.Fatal(j, err)
			}
			if mode == "interrupted" {
				r, err := s.store.EpisodeFill(ctx, j.ID)
				if err != nil {
					t.Fatal(err)
				}
				r.Job.Batches[0].Status = "preparing"
				if err := s.store.SaveEpisodeFill(ctx, r, j.CreatedAt); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "changed" {
				s.CloudSettings.value.Targets[0].TargetCID = "15"
			}
			j = runFillWorker(t, s, j.ID)
			replay, err := s.Apply(ctx, 72505, in)
			if err != nil || replay.ID != j.ID {
				t.Fatal(replay, err)
			}
			j = runFillWorker(t, s, j.ID)
			expectedCalls := 1
			if mode == "interrupted" || mode == "changed" {
				expectedCalls = 0
			}
			if calls != expectedCalls || j.Items[0].WrittenPath != "" {
				t.Fatal(calls, j)
			}
			switch mode {
			case "uncertain", "interrupted":
				if j.Status != "attention" || j.Items[0].Status != "attention" || j.WrittenCount != 0 {
					t.Fatal(j)
				}
			case "accepted":
				if j.Status != "written" || j.WrittenCount != 1 || j.Message != cloudFillWritten {
					t.Fatal(j)
				}
			case "changed", "rejected":
				if j.Status != "failed" || j.FailedCount != 1 {
					t.Fatal(j)
				}
				return
			}
			lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1}}
			j = runFillWorker(t, s, j.ID)
			if j.Status != "in_library" || calls != expectedCalls {
				t.Fatal(j, calls)
			}
			if active, err := s.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) != 0 {
				t.Fatal(active, err)
			}
		})
	}
}
