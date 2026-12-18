package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func TestED2KRelayLegacyProofAfterUpload(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []string{"instant_upload", "primary_verify", "cleanup", "empty"} {
		t.Run(stage, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "legacy")
			relayUntil(t, s, &j, "primary_verify")
			task := r.tasks["2"]
			task.ResultID = ""
			r.tasks["2"] = task
			if stage == "cleanup" || stage == "empty" {
				relayUntil(t, s, &j, "completed")
				// 构造历史单任务清理队列（v82 及以前不关联共享目录）验证旧清理核验护栏。
				legacy := j.Attempt
				legacy.TempDirGroupID = ""
				j.TempDirGroupID = ""
				j.Cleanup = []model.ED2KRelayAttempt{legacy}
				a := &j.Cleanup[0]
				if stage == "empty" {
					a.TempFileID = ""
					r.files[a.TempDirCID] = nil
				} else {
					a.ResultID = ""
				}
				if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "attention" || r.deleted != 0 || r.removed != 0 {
					t.Fatal("错误回收旧记录", err, j)
				}
				return
			}
			j.Stage = stage
			j.Attempt.ResultID = ""
			if err := s.save(ctx, &j); err != nil {
				t.Fatal(err)
			}
			s = restartRelay(t, s, r, &j)
			relayUntil(t, s, &j, "attention")
			if len(j.Cleanup) != 0 || j.DeliveredFileID != "" {
				t.Fatal("取链后哈希被用于交付", j)
			}
		})
	}
}

func TestED2KRelayPrimaryDirectoryProof(t *testing.T) {
	for _, tc := range []string{"目标目录有哈希", "目标目录无哈希", "无编号有哈希", "无编号无哈希", "子目录", "子目录异名", "子目录脱离", "子目录多文件", "旧子目录"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, "primary_only")
			j := relayJob(t, s, "proof")
			relayUntil(t, s, &j, "primary_wait")
			task := r.tasks["1"]
			switch tc {
			case "目标目录有哈希", "目标目录无哈希":
				task.ResultID = "55"
			case "无编号有哈希", "无编号无哈希":
				task.ResultID = ""
			default:
				task.ResultID = "456"
				f := r.files["55"][0]
				if tc == "子目录异名" {
					f.Name = "other.mkv"
					r.actual.Name = f.Name
				}
				parent := "55"
				if tc == "子目录脱离" {
					parent = "88"
				}
				if tc == "旧子目录" {
					j.Attempt.TargetWasEmpty = false
				}
				r.files["55"] = []p115.ShareFile{{ID: "456", Name: "wrapper", Directory: true}}
				r.dirs["456"] = p115.DriveDirectory{CID: "456", ParentCID: parent, Name: "wrapper"}
				r.files["456"] = []p115.ShareFile{f}
				if tc == "子目录多文件" {
					r.files["456"] = append(r.files["456"], f)
				}
				r.actual.CID = "456"
			}
			if strings.HasSuffix(tc, "有哈希") {
				j.Attempt.ExpectedSHA1 = relaySHA
			}
			r.tasks["1"] = task
			if tc == "子目录" || tc == "目标目录无哈希" || strings.HasSuffix(tc, "有哈希") {
				relayUntil(t, s, &j, "completed")
				if !verifiedRelayDelivery(j, "cloud_download", relayHash, 100, "main", "1", "55") || j.DeliveredParentCID != r.actual.CID {
					t.Fatal(j)
				}
			} else {
				relayUntil(t, s, &j, "attention")
				if j.DeliveredFileID != "" || len(j.Cleanup) > 0 {
					t.Fatal("缺少独立证据仍交付", j)
				}
			}
		})
	}
}

func TestED2KRelayPolicyBeforeEnqueue(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	relayMode(t, s, "pool_only")
	d := &CloudDownloadService{Accounts: s.members.accounts, Relay: s, Coordinator: s.coordinator, Client: &cloudWorkflowStub{}}
	b, err := d.PrepareBatchWithKey(CloudDownloadConfig{AccountID: "main", TargetCID: "55", TargetPath: "/target"}, []string{ed2kSTRMTestLink("video.mkv", relayHash, 100)}, "web-batch:policy")
	if err != nil {
		t.Fatal(err)
	}
	relayMode(t, s, "primary_only")
	events, stop := b.SubmitChunk(ctx, 0)
	if stop || len(events) != 1 || !events[0].Relayed {
		t.Fatal(events)
	}
	j, err := s.Get(ctx, events[0].RelayJobID)
	if err != nil || j.InitialPolicy != "pool_only" {
		t.Fatal(j, err)
	}
	relayUntil(t, s, &j, "attention")
	if len(r.sent) != 0 || r.creates != 0 || !strings.Contains(j.Message, "策略") {
		t.Fatal(j)
	}
}

func TestED2KRelayRevokeWhileWaiting(t *testing.T) {
	for _, mode := range []string{"draining", "disabled", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, r := newRelayTest(t)
			j := relayJob(t, s, "beforeSend")
			relayUntil(t, s, &j, "relay_ready")
			r.beforeSubmit = func() {
				var err error
				if mode == "revoke" {
					err = s.members.SetED2KRelay(ctx, "a", false, nil)
				} else {
					err = s.members.Pool.SetMode(ctx, "a", mode)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			relayUntil(t, s, &j, "attention")
			if len(r.sent) != 0 || j.Stage != "select_account" || j.PendingWrite() || j.TempDirGroupID == "" {
				t.Fatal("排队撤权仍提交", j)
			}
			if err := s.cleanup(ctx, &j); err != nil || r.deleted != 1 || r.removed != 0 {
				t.Fatal(j, err)
			}
		})
	}
}

func TestED2KRelayLegacySTRMHash(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []string{"instant_check", "relay_verify", "primary_verify", "同哈希", "其他账号"} {
		t.Run(stage, func(t *testing.T) {
			s, r := newRelayTest(t)
			j, err := s.Submit(ctx, ED2KRelayInput{SourceModule: "ed2k_strm", RequestKey: "v81", RawURL: ed2kSTRMTestLink("video.mkv", relayHash, 100), PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target"})
			if err != nil {
				t.Fatal(err)
			}
			if stage == "relay_verify" || stage == "primary_verify" {
				relayUntil(t, s, &j, stage)
			}
			parent := model.ED2KSTRMResource{AccountID: j.PrimaryAccountID, UID: j.PrimaryUID, Hash: j.ED2KHash, Size: j.Size, Status: "downloading", SHA1: strings.Repeat("b", 40)}
			if stage == "同哈希" {
				parent.SHA1 = strings.ToLower(relaySHA)
			}
			if stage == "其他账号" {
				parent.UID = "99"
			}
			if err := s.store.SaveED2KSTRMResource(ctx, parent); err != nil {
				t.Fatal(err)
			}
			s = restartRelay(t, s, r, &j)
			if stage == "同哈希" || stage == "其他账号" {
				relayUntil(t, s, &j, "completed")
				if stage == "同哈希" && j.ExpectedSHA1 != relaySHA || stage == "其他账号" && j.ExpectedSHA1 != "" {
					t.Fatal(j)
				}
				return
			}
			relayUntil(t, s, &j, "attention")
			stored, err := s.Get(ctx, j.ID)
			if err != nil || stored.ExpectedSHA1 != strings.ToUpper(parent.SHA1) || stored.DeliveredFileID != "" || len(stored.Cleanup) != 0 || stage != "primary_verify" && (r.picks != 0 || r.posts != 0) {
				t.Fatal(stored, err)
			}
			if sha, err := s.store.RelayVerifiedSHA1(ctx, j.ResourceKey); err != nil || sha != "" {
				t.Fatal(sha, err)
			}
		})
	}
}

func TestED2KRelayMissingDirectoryCheckpoint(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	j := relayJob(t, s, "missing-dir")
	j.Status, j.Stage = "attention", "relay_submit"
	if err := s.save(ctx, &j); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retry(ctx, j.ID); !errors.Is(err, storage.ErrED2KRelayConflict) {
		t.Fatal(err)
	}
	j, err := s.Get(ctx, j.ID)
	if err != nil || j.Status != "attention" || !strings.Contains(j.Message, "目录编号") {
		t.Fatal(j, err)
	}
	j.Status = "running"
	if err := s.step(ctx, &j); err != nil || j.Status != "attention" || len(r.sent) != 0 {
		t.Fatal(j, err)
	}
}

func TestEpisodeFillCloudRelayPolicyRecoveryAndRelease(t *testing.T) {
	ctx := context.Background()
	fill, _, _ := fillFixture(t, 1)
	target := fillCloudFixture(fill, &cloudWorkflowStub{})
	s := fixtureRelay(t, fill.shares.accounts)
	s.store = fill.store
	s.Bind(fill.shares, &ED2KSTRMService{}, fill.CloudDownloads, fill)
	plan := fillPreview(t, fill, fillCandidate(1, "Show.S01E01.mkv", ""))
	parent, err := fill.Apply(ctx, 72505, EpisodeFillSelection{PlanID: plan.PlanID, RequestID: "freeze-policy", Delivery: fillCloud, CloudDownloadTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	parent = runFillWorker(t, fill, parent.ID)
	rec, err := fill.store.EpisodeFill(ctx, parent.ID)
	if err != nil || rec.Dispatches[0].InitialPolicy != "pool_only" {
		t.Fatal(err, rec.Dispatches)
	}
	// 模拟保存投递意图后、子任务入队前断电，恢复时沿用父分片策略。
	rec.Dispatches[0].RequestID = "recovery"
	rec.Job.Items[0].RelayJobID = ""
	rec.Job.Batches[0].Status = "preparing"
	relayMode(t, s, "primary_only")
	if err := fill.dispatchCloud(ctx, &rec); err != nil {
		t.Fatal(err)
	}
	child, err := s.Get(ctx, rec.Job.Items[0].RelayJobID)
	if err != nil || child.InitialPolicy != "pool_only" {
		t.Fatal(child, err)
	}
	relayUntil(t, s, &child, "attention")
	rec.Job.Items[0].Status, rec.Job.Status, rec.Job.Batches[0].Status = "failed", "failed", "failed"
	if err := fill.store.SaveEpisodeFill(ctx, rec, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if active, err := fill.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) != 0 {
		t.Fatal(active, err)
	}
	if _, err := s.Retry(ctx, child.ID); !errors.Is(err, storage.ErrED2KRelayConflict) {
		t.Fatal("已释放占位仍可重试", err)
	}
}
