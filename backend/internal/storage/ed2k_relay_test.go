package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestED2KRelayStorage(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("DROP TABLE ed2k_relay_jobs; PRAGMA user_version=79;"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	in := model.ED2KRelayJob{ID: "job", RequestKey: "r", ResourceKey: "hash:1", ED2KHash: "hash", SourceModule: "cloud_download", Size: 1, Name: "file", PrimaryAccountID: "main", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "2"}
	j, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || !created || j.Revision != 1 || j.Status != "queued" {
		t.Fatal(err, j)
	}
	in.ID = "new"
	if prev, created, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil || created || prev.ID != j.ID {
		t.Fatal("幂等提交错误", err)
	}
	in.PrimaryTargetCID = "3"
	if _, _, err = db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("异目标复用")
	}
	if list, err := db.DueED2KRelayJobs(ctx, time.Now(), 1); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	j.Status = "completed"
	j.CleanupState = "pending"
	j.Cleanup = []model.ED2KRelayAttempt{{ExecutorUID: "11", TempDirCID: "9"}}
	if n, err := db.SaveED2KRelayJob(ctx, j); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := db.SaveED2KRelayJob(ctx, j); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("旧版本覆盖")
	}
	if list, err := db.DueED2KRelayJobs(ctx, time.Now(), 1); err != nil || len(list) != 0 {
		t.Fatal(err, list)
	}
	if list, err := db.DueED2KRelayCleanups(ctx, time.Now(), 1); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	if list, err := db.ListActiveRelayExclusions(ctx); err != nil || len(list) != 1 || len(list[0].Cleanup) != 1 || list[0].Cleanup[0].TempDirCID != "9" {
		t.Fatal(err, list)
	}
	if list, err := db.FilterED2KRelayJobs(ctx, "", "", 2, 0); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
}

func TestED2KRelayDeleteProtectsParentReceipts(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, source := range []string{"cloud_download", "ed2k_share", "ed2k_strm", "legacy"} {
		t.Run(source, func(t *testing.T) {
			j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: source, SourceModule: source, RequestKey: source, ResourceKey: source, PrimaryAccountID: "main", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "55", Size: 1})
			if err != nil {
				t.Fatal(err)
			}
			j.Status = "completed"
			j.Revision, err = db.SaveED2KRelayJob(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			checkBlocked := func() {
				t.Helper()
				if ids, err := db.DeletableED2KRelayJobs(ctx, []string{j.ID}); err != nil || ids[j.ID] {
					t.Fatal("未消费的回执不应展示删除入口", ids, err)
				}
				if err := db.DeleteED2KRelayJob(ctx, j.ID); !errors.Is(err, ErrED2KRelayConflict) {
					t.Fatal("未消费的回执可被删除", err)
				}
				if _, err := db.GetED2KRelayJob(ctx, j.ID); err != nil {
					t.Fatal(err)
				}
			}
			switch source {
			case "cloud_download":
				item := model.EpisodeFillItem{EpisodeKey: model.EpisodeKey{Season: 1, Episode: 1}, Status: "relay_wait", RelayJobID: j.ID}
				job := model.EpisodeFillJob{ID: "fill", TMDBID: 5, Status: "running", Total: 1, Items: []model.EpisodeFillItem{item}, Batches: []model.EpisodeFillBatch{{Total: 1, Status: "relay_wait"}}}
				r, err := db.CreateEpisodeFill(ctx, "fill-request", model.EpisodeFillRecord{Job: job, Dispatches: []model.EpisodeFillDispatch{{RequestID: "cloud", Links: []string{"link"}}}})
				if err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				r.Job.Items[0].Status = "attention"
				if err = db.SaveEpisodeFill(ctx, r, time.Time{}); err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				r.Revision++
				r.Job.Items[0].Status = "written"
				if err = db.SaveEpisodeFill(ctx, r, time.Time{}); err != nil {
					t.Fatal(err)
				}
			case "ed2k_share":
				b := newED2KShareStoreBatch("share", time.Now())
				b.Items[0].Private = []byte(`{"file":{"deliveryPath":"relay","relayJobId":"ed2k_share"}}`)
				b, _, err = db.CreateED2KShareBatch(ctx, b)
				if err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				b.Status = "attention"
				b.Revision, err = db.SaveED2KShareBatch(ctx, b)
				if err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				b.Status, b.Finished = "completed", true
				if _, err = db.SaveED2KShareBatch(ctx, b); err != nil {
					t.Fatal(err)
				}
			case "ed2k_strm":
				v := model.ED2KSTRMResource{Hash: "h", Size: 1, RelayJobID: j.ID, Status: "downloading", Stage: "relay_wait"}
				if err := db.SaveED2KSTRMResource(ctx, v); err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				v.Status = "ready"
				if err := db.SaveED2KSTRMResource(ctx, v); err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				v.Stage = "ready"
				if err := db.SaveED2KSTRMResource(ctx, v); err != nil {
					t.Fatal(err)
				}
			case "legacy":
				j.Status = "cancelled"
				j.Cleanup = []model.ED2KRelayAttempt{{ExecutorKind: "pool", ExecutorUID: "2", TempDirCID: "7"}}
				j.Revision, err = db.SaveED2KRelayJob(ctx, j)
				if err != nil {
					t.Fatal(err)
				}
				checkBlocked()
				if active, err := db.ListActiveRelayExclusions(ctx); err != nil || len(active) != 1 || active[0].ID != j.ID {
					t.Fatal("清理队列丢失播放排除", active, err)
				}
				j.Cleanup, j.CleanupState = nil, "done"
				if _, err = db.SaveED2KRelayJob(ctx, j); err != nil {
					t.Fatal(err)
				}
			}
			if ids, err := db.DeletableED2KRelayJobs(ctx, []string{j.ID}); err != nil || !ids[j.ID] {
				t.Fatal("消费完毕后应展示删除入口", ids, err)
			}
			if err := db.DeleteED2KRelayJob(ctx, j.ID); err != nil {
				t.Fatal("消费完毕后无法删除", err)
			}
		})
	}
}

func TestED2KRelayDeleteRequiresClosedDirectory(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d, err := db.CreateED2KRelayDir(ctx, model.ED2KRelayDir{ID: "group", UID: "2", AccountID: "pool", Revision: 1, CredentialScope: "pool-scope", DirCID: "8", DirName: "Cinema115-r-11223344"})
	if err != nil {
		t.Fatal(err)
	}
	j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: "j", RequestKey: "k", ResourceKey: "h", PrimaryAccountID: "main", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "55", Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	j.Status, j.TempDirGroupID = "completed", d.ID
	for _, state := range []string{"pending", "attention", "done"} {
		j.CleanupState = state
		j.Revision, err = db.SaveED2KRelayJob(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if ids, err := db.DeletableED2KRelayJobs(ctx, []string{j.ID}); err != nil || ids[j.ID] {
			t.Fatal("共享目录关闭前不应展示删除入口", state, ids, err)
		}
		if err = db.DeleteED2KRelayJob(ctx, j.ID); !errors.Is(err, ErrED2KRelayConflict) {
			t.Fatal("共享目录关闭前允许删除", state, err)
		}
	}
	d.State, d.CleanupState = "closed", "done"
	if _, err = db.SaveED2KRelayDir(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err = db.DeleteED2KRelayJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.DeleteED2KRelayJob(ctx, j.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestED2KShareRelayCancellationRollback(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := newED2KShareStoreBatch("batch", time.Now())
	b.Status = "attention"
	b, _, err = db.CreateED2KShareBatch(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []*model.ED2KRelayJob
	for _, id := range []string{"first", "second"} {
		j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: id, RequestKey: id, ResourceKey: id, SourceModule: "ed2k_share", PrimaryAccountID: "main", PrimaryUID: "1000", PrimaryCredentialScope: "scope", PrimaryTargetCID: "55", Size: 1})
		if err != nil {
			t.Fatal(err)
		}
		j.Status = "cancelled"
		jobs = append(jobs, &j)
	}
	jobs[1].Revision++
	for _, remove := range []bool{true, false} {
		b.Status = "publishing"
		if _, err = db.ResolveED2KShareBatch(ctx, b, jobs, remove); !errors.Is(err, ErrED2KRelayConflict) {
			t.Fatal(err)
		}
		if got, err := db.GetED2KShareBatch(ctx, b.ID); err != nil || got.Status != "attention" || got.Revision != b.Revision {
			t.Fatal("批次未回滚", got, err)
		}
		if got, err := db.GetED2KRelayJob(ctx, "first"); err != nil || got.Status != "queued" {
			t.Fatal("首项未回滚", got, err)
		}
	}
}

func TestED2KRelayCleanupHead(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := model.ED2KRelayAttempt{ExecutorKind: "pool", ExecutorAccountID: "a", ExecutorUID: "1"}
	b := model.ED2KRelayAttempt{ExecutorKind: "pool", ExecutorAccountID: "b", ExecutorUID: "1"}
	other := a
	other.ExecutorUID = "2"
	for id, q := range map[string][]model.ED2KRelayAttempt{"first": {a, b}, "second": {b, a}, "changed": {other}, "empty": {}, "pending": {a}, "done": {a}} {
		j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: id, RequestKey: id, ResourceKey: id, PrimaryAccountID: "main", PrimaryUID: "9", PrimaryTargetCID: "55", PrimaryCredentialScope: "scope", Size: 1})
		if err != nil {
			t.Fatal(err)
		}
		j.CleanupState = "attention"
		if id == "pending" || id == "done" {
			j.CleanupState = id
		}
		j.Cleanup = q
		if _, err := db.SaveED2KRelayJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	for id, raw := range map[string]string{
		"broken": "[{", "wrong-root": "{}", "no-head": "[]",
		"bad-tail":        `[{"executorKind":"pool","executorAccountId":"a","executorUid":"1"},{"executorUid":2}]`,
		"bad-cid":         `[{"executorKind":"pool","executorAccountId":"a","executorUid":"1","tempDirCid":3}]`,
		"numeric-uid":     `[{"executorKind":"pool","executorAccountId":"a","executorUid":1}]`,
		"numeric-account": `[{"executorKind":"pool","executorAccountId":2,"executorUid":"1"}]`,
	} {
		_, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: id, RequestKey: id, ResourceKey: id, PrimaryAccountID: "main", PrimaryUID: "9", PrimaryTargetCID: "55", PrimaryCredentialScope: "scope", Size: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "UPDATE ed2k_relay_jobs SET cleanup_state='attention',cleanup_json=? WHERE id=?", raw, id); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := db.RelayCleanupCounts(ctx)
	if err != nil || len(counts) != 3 || counts[RelayCleanupOwner{"a", "1"}] != 3 || counts[RelayCleanupOwner{"b", "1"}] != 1 || counts[RelayCleanupOwner{"a", "2"}] != 1 {
		t.Fatal("异常统计未按队首身份隔离", err)
	}
	jobs, skipped, err := db.RelayCleanupAttention(ctx, "a", "1")
	if err != nil || skipped != 2 || len(jobs) != 1 || jobs[0].ID != "first" {
		t.Fatal("清理队列筛选错误", err)
	}
	jobs[0].CleanupState = "pending"
	if ok, err := db.ScheduleRelayCleanup(ctx, jobs[0]); err != nil || !ok {
		t.Fatal("坏数据影响合法队首重排", err)
	}
	if counts, err := db.RelayCleanupCounts(ctx); err != nil || len(counts) != 3 || counts[RelayCleanupOwner{"a", "1"}] != 2 {
		t.Fatal("重排影响其他队首", err)
	}
}

func TestED2KRelayDeliveryPreservesCleanupSchedule(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: "job", RequestKey: "r", ResourceKey: "key", PrimaryAccountID: "main", PrimaryUID: "9", PrimaryTargetCID: "55", PrimaryCredentialScope: "scope", Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	j.Status, j.Stage = "running", "relay_wait"
	j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "attention", "等待", time.Now().Add(time.Hour).UnixMilli()
	j.Cleanup = []model.ED2KRelayAttempt{{ExecutorKind: "pool", ExecutorAccountID: "a", ExecutorUID: "1", TempDirCID: "33"}}
	if _, err = db.SaveED2KRelayJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	stale, err := db.GetED2KRelayJob(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	wake := stale
	wake.CleanupState, wake.CleanupMessage = "pending", "重新核对"
	if ok, err := db.ScheduleRelayCleanup(ctx, wake); err != nil || !ok {
		t.Fatal("未重排", err)
	}
	stale.Stage = "relay_verify"
	if stale.Revision, err = db.SaveED2KRelayJob(ctx, stale); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetED2KRelayJob(ctx, j.ID)
	if err != nil || got.Stage != stale.Stage || got.CleanupState != "pending" || got.CleanupNextAt != 0 || got.CleanupMessage != wake.CleanupMessage || len(got.Cleanup) != 1 {
		t.Fatal("交付覆盖并发重排", err)
	}
	stale.CleanupState = "pending"
	stale.Cleanup = append(stale.Cleanup, model.ED2KRelayAttempt{TempDirCID: "44"})
	if stale.Revision, err = db.SaveED2KRelayJob(ctx, stale); err != nil {
		t.Fatal(err)
	}
	stale.Stage = "不应写入"
	stale.CleanupState, stale.CleanupMessage = "attention", "再次失败"
	if _, err = db.SaveED2KRelayCleanup(ctx, stale); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetED2KRelayJob(ctx, j.ID)
	if err != nil || got.Stage != "relay_verify" || got.CleanupState != "attention" || got.CleanupMessage != "再次失败" || len(got.Cleanup) != 2 || got.Cleanup[1].TempDirCID != "44" {
		t.Fatal("新增清理被吞掉或清理覆盖交付", err)
	}
}

func TestED2KRelayMigrationAndExpectedHash(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "old.db")
	db, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	in := model.ED2KRelayJob{ID: "old", RequestKey: "old", SourceModule: "ed2k_strm", ResourceKey: "key", PrimaryUID: "1", PrimaryAccountID: "main", PrimaryTargetCID: "0", PrimaryCredentialScope: "scope", Size: 1}
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("ALTER TABLE ed2k_relay_jobs DROP COLUMN initial_policy; ALTER TABLE ed2k_relay_jobs DROP COLUMN expected_sha1; PRAGMA user_version=81"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old, err := db.ED2KRelayByRequest(ctx, "old")
	if err != nil || old.ID != "old" || old.InitialPolicy != "" || old.ExpectedSHA1 != "" {
		t.Fatal(old, err)
	}
	in.ExpectedSHA1 = strings.Repeat("a", 40)
	wrong := in
	wrong.PrimaryUID = "9"
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, wrong); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("异账号错误回填", err)
	}
	if got, err := db.GetED2KRelayJob(ctx, old.ID); err != nil || got.ExpectedSHA1 != "" {
		t.Fatal(got, err)
	}
	backfilled, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || created || backfilled.ID != old.ID || backfilled.ExpectedSHA1 != strings.ToUpper(in.ExpectedSHA1) || backfilled.Revision != old.Revision+1 {
		t.Fatal(backfilled, err)
	}
	if _, err := db.SaveED2KRelayJob(ctx, old); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("回填未废止旧版本", err)
	}
	in.ExpectedSHA1 = strings.Repeat("b", 40)
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("已绑定哈希被覆盖", err)
	}
	in.ID, in.RequestKey, in.InitialPolicy, in.ExpectedSHA1 = "new", "new", "pool_only", strings.Repeat("a", 40)
	j, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || !created || j.InitialPolicy != "pool_only" || j.ExpectedSHA1 != in.ExpectedSHA1 || j.CreatedAt == 0 || j.Status != "queued" || j.Revision != 1 {
		t.Fatal(j, err)
	}
	in.InitialPolicy = "primary_only"
	if prev, created, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil || created || prev.InitialPolicy != "pool_only" {
		t.Fatal(prev, err)
	}
	in.ExpectedSHA1 = strings.Repeat("B", 40)
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("复用不兼容的哈希", err)
	}
	j.Status, j.DeliveredSHA1 = "completed", in.ExpectedSHA1
	if _, err := db.SaveED2KRelayJob(ctx, j); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("冲突写入可信映射", err)
	}
	if sha, err := db.RelayVerifiedSHA1(ctx, j.ResourceKey); err != nil || sha != "" {
		t.Fatal(sha, err)
	}
}

func TestED2KRelayCleanupQueueAndAtomicDirectoryState(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d, err := db.CreateED2KRelayDir(ctx, model.ED2KRelayDir{ID: "group", AccountID: "pool", UID: "2"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"shared", "empty", "legacy"} {
		j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: id, RequestKey: id, ResourceKey: id, Size: 1, PrimaryAccountID: "main", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "55"})
		if err != nil {
			t.Fatal(err)
		}
		j.CleanupState, j.Status = "pending", "completed"
		j.TempDirGroupID = d.ID
		switch id {
		case "shared":
			j.Cleanup = nil
		case "legacy":
			j.Cleanup = []model.ED2KRelayAttempt{{TempDirCID: "99"}}
		}
		if _, err := db.SaveED2KRelayJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	due, err := db.DueED2KRelayCleanups(ctx, time.Now(), 1)
	if err != nil || len(due) != 1 || due[0].ID != "legacy" {
		t.Fatal("空队列挤占了旧目录清理槽位", due, err)
	}
	if _, err := db.db.Exec(`CREATE TRIGGER reject_cleanup BEFORE UPDATE OF cleanup_state ON ed2k_relay_jobs BEGIN SELECT RAISE(ABORT,'sync failed'); END`); err != nil {
		t.Fatal(err)
	}
	d.State, d.CleanupState = "closed", "done"
	if _, err := db.SaveED2KRelayDir(ctx, d); err == nil {
		t.Fatal("任务同步失败时应回滚目录状态")
	}
	if got, err := db.GetED2KRelayDir(ctx, d.ID); err != nil || got.State != "open" || got.Version != d.Version {
		t.Fatal("目录提前关闭", got, err)
	}
	if _, err := db.db.Exec("DROP TRIGGER reject_cleanup"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveED2KRelayDir(ctx, d); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetED2KRelayJob(ctx, "legacy"); err != nil || got.CleanupState != "pending" {
		t.Fatal("覆盖了旧清理队列", got, err)
	}
}
