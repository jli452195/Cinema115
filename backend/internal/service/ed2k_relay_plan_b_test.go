package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type batchRelayStub struct {
	*relayStub
	taskMap     map[string]map[string]p115.ED2KTaskObservation
	listCalls   int
	batchDel    int
	deletedHash []string
}

func newBatchRelayStub(t *testing.T) (*ED2KRelayService, *batchRelayStub) {
	t.Helper()
	s, r := newRelayTest(t)
	oneRelayPool(t, s)
	b := &batchRelayStub{
		relayStub: r,
		taskMap:   map[string]map[string]p115.ED2KTaskObservation{"2": {}, "1": {}},
	}
	s.drive, s.cloud, s.members.RelayQuotaClient = b, b, b
	return s, b
}

func (b *batchRelayStub) SubmitURLWithCheck(_ context.Context, cookie, link, cid string, beforeSend func() error) error {
	if err := beforeSend(); err != nil {
		return err
	}
	uid := p115.CookieUserID(cookie)
	claim, err := parseED2KFile(link)
	if err != nil {
		b.t.Fatal(err)
	}
	b.sent = append(b.sent, uid)
	fid := fmt.Sprintf("88%d", len(b.sent))
	pc := fmt.Sprintf("pc%06d", len(b.sent))
	if uid == "1" {
		fid, pc = fmt.Sprintf("99%d", len(b.sent)), fmt.Sprintf("px%06d", len(b.sent))
	}
	b.taskMap[uid][claim.Hash] = p115.ED2KTaskObservation{
		Present: true, Hash: claim.Hash, TargetCID: cid, ResultID: cid, State: "completed", Name: claim.Name, Size: claim.Size,
	}
	b.files[cid] = append(b.files[cid], p115.ShareFile{ID: fid, PickCode: pc, Name: claim.Name, Size: claim.Size, SHA1: relaySHA})
	return nil
}

func (b *batchRelayStub) InspectED2KTask(_ context.Context, cookie, hash string) (p115.ED2KTaskObservation, error) {
	b.inspections++
	uid := p115.CookieUserID(cookie)
	return b.taskMap[uid][hash], nil
}

func (b *batchRelayStub) ListED2KTasks(_ context.Context, cookie string, _ int) (map[string]p115.ED2KTaskObservation, bool, error) {
	b.listCalls++
	uid := p115.CookieUserID(cookie)
	out := make(map[string]p115.ED2KTaskObservation, len(b.taskMap[uid]))
	for k, v := range b.taskMap[uid] {
		out[k] = v
	}
	return out, true, nil
}

func (b *batchRelayStub) DeleteTasksKeepFiles(_ context.Context, cookie string, hashes []string) error {
	uid := p115.CookieUserID(cookie)
	if uid == "1" {
		b.t.Fatal("不得误删主账号任务")
	}
	b.batchDel++
	for _, h := range hashes {
		delete(b.taskMap[uid], h)
		b.deletedHash = append(b.deletedHash, h)
		b.removed++
	}
	return nil
}

func (b *batchRelayStub) UploadRelay(_ context.Context, info *p115.DownloadInfo, _, cid, cookie string) (*p115.InstantUploadResult, error) {
	if cookie != "UID=1_A" {
		b.t.Fatal("秒传凭据错误")
	}
	b.posts++
	fid := fmt.Sprintf("99%d", b.posts)
	pc := fmt.Sprintf("px%06d", b.posts)
	b.files[cid] = append(b.files[cid], p115.ShareFile{ID: fid, Name: info.Name, Size: info.Size, SHA1: info.SHA1, PickCode: pc})
	return &p115.InstantUploadResult{FileID: fid, PickCode: pc}, nil
}

func (b *batchRelayStub) RelayFileInfo(_ context.Context, id, cookie string) (p115.DrivePlaybackFile, error) {
	b.details++
	for cid, list := range b.files {
		for _, f := range list {
			if f.ID == id {
				return p115.DrivePlaybackFile{ID: f.ID, CID: cid, Name: f.Name, Size: f.Size, SHA1: f.SHA1, PickCode: f.PickCode}, nil
			}
		}
	}
	return p115.DrivePlaybackFile{}, fmt.Errorf("file %s not found", id)
}

func TestED2KRelayDeadlockDifferentTargetPrimaryAttentionDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	b.dirs["56"] = p115.DriveDirectory{CID: "56", Path: "/target-new"}

	// 模拟旧批次 #83c32701 在主账号目标 55 停留在 primary_verify attention。
	oldJob, err := s.Submit(ctx, ED2KRelayInput{
		SourceModule: "ed2k_share", RequestKey: "old-batch", RawURL: ed2kSTRMTestLink("video.mkv", relayHash, 100),
		PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldJob.Status = "attention"
	oldJob.Stage = "primary_verify"
	oldJob.Attempt = model.ED2KRelayAttempt{ExecutorKind: "primary", ExecutorUID: "1", ExecutorAccountID: "main"}
	if err := s.save(ctx, &oldJob); err != nil {
		t.Fatal(err)
	}

	// 新批次 #feb13f87 使用不同目标目录 56 提交同一 ED2K，不得被旧主账号 attention 永久锁死。
	newJob, err := s.Submit(ctx, ED2KRelayInput{
		SourceModule: "ed2k_share", RequestKey: "new-batch", RawURL: ed2kSTRMTestLink("video.mkv", relayHash, 100),
		PrimaryAccountID: "main", PrimaryTargetCID: "56", PrimaryTargetPath: "/target-new",
	})
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &newJob, "completed")
	if newJob.Status != "completed" || newJob.DeliveredParentCID != "56" {
		t.Fatalf("新批次不同目标目录不应被旧主账号 attention 阻塞：%+v", newJob)
	}
}

func TestED2KRelaySameTargetAttentionBlocksAndDismissUnblocks(t *testing.T) {
	ctx := context.Background()
	s, _ := newRelayTest(t)
	oldJob := relayJob(t, s, "same-target-old")
	oldJob.Status = "attention"
	oldJob.Stage = "primary_verify"
	oldJob.Attempt = model.ED2KRelayAttempt{ExecutorKind: "primary", ExecutorUID: "1", ExecutorAccountID: "main"}
	if err := s.save(ctx, &oldJob); err != nil {
		t.Fatal(err)
	}

	newJob := relayJob(t, s, "same-target-new")
	if err := s.step(ctx, &newJob); err != nil {
		t.Fatal(err)
	}
	if newJob.Status != "queued" || !strings.Contains(newJob.Message, "#"+oldJob.ID[:8]) {
		t.Fatalf("同目标 attention 应明确提示阻塞来源：%+v", newJob)
	}

	dismissed, err := s.Dismiss(ctx, oldJob.ID)
	if err != nil || dismissed.Status != "cancelled" {
		t.Fatalf("Dismiss 应将 attention 置为 cancelled：%+v %v", dismissed, err)
	}
	relayUntil(t, s, &newJob, "completed")
	if newJob.Status != "completed" {
		t.Fatalf("忽略旧任务后新任务应解除阻塞并完成：%+v", newJob)
	}
}

func TestED2KRelaySharedDirReusesOneDirAndBatchCleansUp(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	relayMode(t, s, "prefer_pool")

	jobs := make([]model.ED2KRelayJob, 4)
	for i := range jobs {
		name := fmt.Sprintf("ep-%02d.mkv", i+1)
		hash := fmt.Sprintf("%032x", i+10)
		jobs[i] = submitRelayNamedHash(t, s, name, hash, fmt.Sprintf("batch-%d", i))
	}
	for i := range jobs {
		relayUntil(t, s, &jobs[i], "completed")
	}
	if b.creates != 1 {
		t.Fatalf("同批 4 条任务应共用 1 个共享临时目录，实际创建 %d 个", b.creates)
	}
	groupID := jobs[0].TempDirGroupID
	if groupID == "" || !validShortRelayDirName(jobs[0].Attempt.TempDirName) {
		t.Fatalf("未使用短名共享目录：group=%s name=%s", groupID, jobs[0].Attempt.TempDirName)
	}
	for i := 1; i < len(jobs); i++ {
		if jobs[i].TempDirGroupID != groupID {
			t.Fatalf("第 %d 条任务未复用共享目录：%s != %s", i, jobs[i].TempDirGroupID, groupID)
		}
	}
	if b.inspections != 0 || b.listCalls == 0 {
		t.Fatalf("小号侧应通过 ListED2KTasks 合并查询，实际 inspections=%d listCalls=%d", b.inspections, b.listCalls)
	}

	// 统一清理共享目录：1 次批量删任务 + 1 次删目录。
	d, err := s.store.GetED2KRelayDir(ctx, groupID)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Excluded("2", "", d.DirCID) {
		t.Fatal("清理确认前共享目录必须在播放排除集中")
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if d.State != "closed" || d.CleanupState != "done" || b.batchDel != 1 || len(b.deletedHash) != 4 || b.deleted != 1 {
		t.Fatalf("共享目录统一清理异常：dir=%+v batchDel=%d hashes=%d deleted=%d", d, b.batchDel, len(b.deletedHash), b.deleted)
	}
	if s.Excluded("2", "", d.DirCID) {
		t.Fatal("关闭清理后应从播放排除集移除")
	}
	for i := range jobs {
		got, err := s.Get(ctx, jobs[i].ID)
		if err != nil || got.CleanupState != "done" {
			t.Fatalf("关联任务清理状态未同步更新：%+v %v", got, err)
		}
	}
}

func TestED2KRelaySharedDirNameCollisionSeparatesDir(t *testing.T) {
	s, b := newBatchRelayStub(t)
	relayMode(t, s, "prefer_pool")
	j1 := submitRelayNamedHash(t, s, "foo bar.mkv", fmt.Sprintf("%032x", 101), "col-1")
	j2 := submitRelayNamedHash(t, s, "foobar.mkv", fmt.Sprintf("%032x", 102), "col-2")
	relayUntil(t, s, &j1, "relay_wait")
	relayUntil(t, s, &j2, "relay_wait")
	if b.creates != 2 || j1.TempDirGroupID == j2.TempDirGroupID {
		t.Fatalf("去空格同名冲突必须隔离到不同共享目录：creates=%d g1=%s g2=%s", b.creates, j1.TempDirGroupID, j2.TempDirGroupID)
	}
}

func TestED2KRelaySharedDirRefusesCleanupWithAttentionOrExternalFile(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	relayMode(t, s, "prefer_pool")
	j1 := submitRelayNamedHash(t, s, "a.mkv", fmt.Sprintf("%032x", 201), "safe-1")
	j2 := submitRelayNamedHash(t, s, "b.mkv", fmt.Sprintf("%032x", 202), "safe-2")
	relayUntil(t, s, &j1, "completed")
	relayUntil(t, s, &j2, "relay_wait")

	// 将 j2 置为 attention，共享目录不得提前删除。
	j2.Status = "attention"
	if err := s.save(ctx, &j2); err != nil {
		t.Fatal(err)
	}
	d, err := s.store.GetED2KRelayDir(ctx, j1.TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if b.deleted != 0 || d.State == "closed" {
		t.Fatalf("存在未决 attention 任务时不得删除共享目录：deleted=%d dir=%+v", b.deleted, d)
	}

	// 忽略 j2 后，再向共享目录注入一个未知外部文件 -> 清理必须拒绝删除并计入小号池清理异常。
	if _, err := s.Dismiss(ctx, j2.ID); err != nil {
		t.Fatal(err)
	}
	b.files[d.DirCID] = append(b.files[d.DirCID], p115.ShareFile{ID: "777", Name: "stranger.mkv", Size: 999})
	d, _ = s.store.GetED2KRelayDir(ctx, j1.TempDirGroupID)
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if b.deleted != 0 || d.CleanupState != "attention" {
		t.Fatalf("存在未知外部文件时必须拒绝删除并置 attention：deleted=%d dir=%+v", b.deleted, d)
	}
	counts, err := s.store.RelayCleanupCounts(ctx)
	if err != nil || counts[storageOwner(d)] != 1 {
		t.Fatalf("小号池清理异常计数应包含共享目录：counts=%+v err=%v", counts, err)
	}
	retried, _, err := s.members.RetryPoolCleanup(ctx, "a", nil)
	if err != nil || retried != 1 {
		t.Fatalf("RetryPoolCleanup 应重排共享目录清理：retried=%d err=%v", retried, err)
	}
}

func storageOwner(d model.ED2KRelayDir) storage.RelayCleanupOwner {
	return storage.RelayCleanupOwner{AccountID: d.AccountID, UID: d.UID}
}

func TestED2KRelayConcurrentResourceClaimKeepsRunAlive(t *testing.T) {
	s, _ := newRelayTest(t)
	relayMode(t, s, "pool_only")
	for _, id := range []string{"a", "b"} {
		if err := s.members.SetED2KRelay(context.Background(), id, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b := relayJob(t, s, "claim-a"), relayJob(t, s, "claim-b")
	// 先确定性地制造唯一索引冲突，再让调度器从两个排队快照开始争用。
	a.Status, b.Status = "running", "running"
	if err := s.save(ctx, &a); err != nil {
		t.Fatal(err)
	}
	if err := s.save(ctx, &b); !errors.Is(err, storage.ErrED2KRelayConflict) {
		t.Fatal("争用应转为版本冲突", err)
	}
	a.Status = "queued"
	if err := s.save(ctx, &a); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 2)
	s.OnDone(func(j model.ED2KRelayJob) { done <- j.ID })
	stopped := make(chan error, 1)
	go func() { stopped <- s.Run(ctx) }()
	seen := make(map[string]bool)
	for len(seen) < 2 {
		select {
		case id := <-done:
			seen[id] = true
		case err := <-stopped:
			t.Fatal("同资源争用导致调度提前退出", err)
		case <-ctx.Done():
			<-stopped
			t.Fatal("争用后未继续推进两个任务")
		}
	}
	cancel()
	if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestED2KRelayConcurrentAccountReservations(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		mode, uid string
		limit     int
	}{
		{"prefer_pool", "2", relayMaxConcurrentPerUID},
		{"primary_only", "1", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s, _ := newBatchRelayStub(t)
			relayMode(t, s, tc.mode)
			pool, err := s.members.accounts.Get("a")
			if err != nil {
				t.Fatal(err)
			}
			s.members.Pool.recordRelayQuota(pool, p115.CloudOfflineQuota{Known: true, Surplus: 100}, time.Time{})
			jobs := make([]model.ED2KRelayJob, 8)
			for i := range jobs {
				j := submitRelayNamedHash(t, s, fmt.Sprintf("%d.mkv", i), fmt.Sprintf("%032x", i+1), fmt.Sprintf("reserve-%d", i))
				j.Status, j.Stage = "running", "select_account"
				if err := s.save(ctx, &j); err != nil {
					t.Fatal(err)
				}
				jobs[i] = j
			}
			// 小号先占三席，只余一个名额给同批并发选号的任务。
			first := tc.limit - 1
			for i := 0; i < first; i++ {
				if err := s.step(ctx, &jobs[i]); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.runJobBatch(ctx, jobs[first:]); err != nil {
				t.Fatal(err)
			}
			reserved := 0
			for _, j := range jobs {
				got, err := s.Get(ctx, j.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Attempt.ExecutorUID == tc.uid {
					reserved++
				} else if got.Attempt.ExecutorUID != "" || got.Stage != "select_account" || got.Status != "running" {
					t.Fatal("超额任务未排队", got)
				}
			}
			if reserved != tc.limit {
				t.Fatalf("已占用 %d，预期 %d", reserved, tc.limit)
			}
		})
	}
}

type invalidatingRelayCloud struct {
	*batchRelayStub
	invalidate func()
}

func (b *invalidatingRelayCloud) ListED2KTasks(ctx context.Context, cookie string, size int) (map[string]p115.ED2KTaskObservation, bool, error) {
	snapshot, complete, err := b.batchRelayStub.ListED2KTasks(ctx, cookie, size)
	b.invalidate()
	return snapshot, complete, err
}

func TestED2KRelayTaskCacheDiscardsObsoleteListing(t *testing.T) {
	s, b := newBatchRelayStub(t)
	a, err := s.members.accounts.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	s.cloud = &invalidatingRelayCloud{b, func() {
		b.taskMap[a.UID][relayHash] = p115.ED2KTaskObservation{Present: true, Hash: relayHash, State: "downloading"}
		s.invalidateTaskCache(a.UID)
	}}
	obs, err := s.inspectTask(context.Background(), a, relayHash, true)
	if err != nil || !obs.Present || b.inspections != 1 {
		t.Fatal("使用了已失效的在途列表", obs, err)
	}
	if _, _, ok := s.cachedTaskSnapshot(a.UID); ok {
		t.Fatal("失效后回填了旧列表")
	}
}

func TestED2KRelayPrimaryCacheFixedExpiryAndIsolation(t *testing.T) {
	s, r := newRelayTest(t)
	a, err := s.members.accounts.Primary("main")
	if err != nil {
		t.Fatal(err)
	}
	r.files["55"] = []p115.ShareFile{{ID: "99", Name: "old"}}
	before := time.Now()
	_, files, err := s.readPrimaryTargetFiles(context.Background(), a, "55", false)
	if err != nil {
		t.Fatal(err)
	}
	key := relayPrimaryDirKey(a, "55")
	entry := s.primaryDirCache[key]
	if entry.expires.Before(before.Add(10*time.Second)) || entry.expires.After(time.Now().Add(10*time.Second)) {
		t.Fatal("主目录有效期应为十秒")
	}
	files[0].Name = "external"
	_, hit, err := s.readPrimaryTargetFiles(context.Background(), a, "55", false)
	if err != nil || hit[0].Name != "old" || r.targets != 1 {
		t.Fatal("缓存和上游列表共享切片或重复读取", hit, err)
	}
	s.recordPrimaryTargetFile(a, "55", p115.ShareFile{ID: "99", Name: "updated"})
	next := s.primaryDirCache[key]
	if entry.files[0].Name != "old" || hit[0].Name != "old" || next.files[0].Name != "updated" || !next.expires.Equal(entry.expires) {
		t.Fatal("增量写修改了旧快照或延长了有效期")
	}
}

func TestED2KRelaySharedDirCleanupGuards(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"待核对", "替换文件", "忽略未确认任务"} {
		t.Run(tc, func(t *testing.T) {
			s, b := newBatchRelayStub(t)
			j := relayJob(t, s, tc)
			if tc == "替换文件" {
				relayUntil(t, s, &j, "completed")
				b.files[j.Attempt.TempDirCID][0].ID = "777"
			} else {
				relayUntil(t, s, &j, "relay_verify")
				if err := s.attention(ctx, &j, "等待核对"); err != nil {
					t.Fatal(err)
				}
				if tc == "忽略未确认任务" {
					woken := false
					s.OnDone(func(job model.ED2KRelayJob) { woken = job.ID == j.ID && job.Status == "cancelled" })
					if _, err := s.Dismiss(ctx, j.ID); err != nil || !woken {
						t.Fatal("忽略未唤醒父任务", err)
					}
				}
			}
			d, err := s.store.GetED2KRelayDir(ctx, j.TempDirGroupID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.cleanupSharedDir(ctx, &d); err != nil {
				t.Fatal(err)
			}
			if b.batchDel != 0 || b.deleted != 0 || d.State == "closed" || !s.Excluded("2", "", d.DirCID) {
				t.Fatal("清理了未确认的目录或任务", d)
			}
			if tc == "待核对" {
				if b.temps != 0 {
					t.Fatal("不应提前核验待核对目录")
				}
			} else if d.CleanupState != "attention" {
				t.Fatal("未提示未知文件", d)
			}
		})
	}
}

func TestED2KRelayDetachedCleanupState(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"拒绝后回退", "重试选号"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			oneRelayPool(t, s)
			j := relayJob(t, s, tc)
			if tc == "拒绝后回退" {
				r.reject["2"] = p115.ErrCloudQuotaExhausted
				relayUntil(t, s, &j, "completed")
			} else {
				relayUntil(t, s, &j, "relay_ready")
				if err := s.attention(ctx, &j, "重新选号"); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Retry(ctx, j.ID); err != nil {
					t.Fatal(err)
				}
			}
			got, err := s.Get(ctx, j.ID)
			if err != nil || got.TempDirGroupID != "" || got.CleanupState != "none" || got.CleanupMessage != "" || got.CleanupNextAt != 0 {
				t.Fatal("脱组后遗留清理状态", got, err)
			}
		})
	}
}

func TestED2KRelayDismissLegacyRetainsExclusionAfterRestart(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	j := relayJob(t, s, "legacy-dismiss")
	j.Stage, j.Status = "relay_verify", "attention"
	j.Attempt = model.ED2KRelayAttempt{ExecutorKind: "pool", ExecutorUID: "2", TempDirCID: "100", ResultID: "88", TempFileID: "88"}
	if err := s.save(ctx, &j); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Dismiss(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	s = restartRelay(t, s, r, &j)
	if !s.Excluded("2", "88", "100") || j.Status != "cancelled" {
		t.Fatal("重启后丢失未清理的旧目录排除项")
	}
}

func TestED2KRelaySharedDirGraceAndRetryScope(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	j := relayJob(t, s, "grace")
	relayUntil(t, s, &j, "completed")
	other := submitRelayHash(t, s, fmt.Sprintf("%032x", 12345), "pending")
	d, err := s.store.GetED2KRelayDir(ctx, j.TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "open" {
		t.Fatal("未保留待选号任务可复用的目录", err, d)
	}
	d.UpdatedAt = time.Now().Add(-6 * time.Second).UnixMilli()
	b.deleteErr = errors.New("删除失败")
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.CleanupState != "attention" {
		t.Fatal("超时未开始清理", err, d)
	}
	relayUntil(t, s, &other, "completed")
	d2, err := s.store.GetED2KRelayDir(ctx, other.TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d2); err != nil || d2.CleanupState != "attention" {
		t.Fatal("第二个目录未标记清理异常", err, d2)
	}
	if got, err := s.Retry(ctx, j.ID); err != nil || got.CleanupState != "pending" {
		t.Fatal("未重排当前目录", err, got)
	}
	if got, err := s.store.GetED2KRelayDir(ctx, d2.ID); err != nil || got.CleanupState != "attention" {
		t.Fatal("误重排同账号其他目录", err, got)
	}
}
