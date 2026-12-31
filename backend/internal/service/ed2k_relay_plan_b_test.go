package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type batchRelayStub struct {
	*relayStub
	mu                 sync.Mutex
	taskMap            map[string]map[string]p115.ED2KTaskObservation
	singleCalls        int
	listCalls          int
	batchDel           int
	failDeleteAt       int
	timeoutAfterDelete int
	deletedHash        []string
	entryDeletes       [][]string
	entryDeleteErr     error
	uploadOverride     func(context.Context, *p115.DownloadInfo, string, string, string) (*p115.InstantUploadResult, error)
}

func newBatchRelayStub(t *testing.T) (*ED2KRelayService, *batchRelayStub) {
	t.Helper()
	s, r := newRelayTest(t)
	oneRelayPool(t, s)
	r.quota = p115.CloudOfflineQuota{Known: true, Surplus: 100}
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
	b.singleCalls++
	return b.storeRelayResult(cookie, link, cid)
}

func (b *batchRelayStub) storeRelayResult(cookie, link, cid string) error {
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
	if b.batchDel == b.failDeleteAt {
		return context.DeadlineExceeded
	}
	for _, h := range hashes {
		delete(b.taskMap[uid], h)
		b.deletedHash = append(b.deletedHash, h)
		b.removed++
	}
	if b.batchDel == b.timeoutAfterDelete {
		return context.DeadlineExceeded
	}
	return nil
}

func (b *batchRelayStub) DeleteEntriesBatch(_ context.Context, cid string, ids []string, cookie string) error {
	if p115.CookieUserID(cookie) != "2" || !validShortRelayDirName(b.dirs[cid].Name) || len(ids) == 0 || len(ids) > p115.DriveMutationBatchLimit || b.batchDel == 0 {
		b.t.Fatal("提前清理的账号、目录、数量或顺序错误")
	}
	b.entryDeletes = append(b.entryDeletes, slices.Clone(ids))
	if b.entryDeleteErr != nil {
		return b.entryDeleteErr
	}
	b.files[cid] = slices.DeleteFunc(b.files[cid], func(f p115.ShareFile) bool { return slices.Contains(ids, f.ID) })
	return nil
}

func (b *batchRelayStub) UploadRelay(ctx context.Context, info *p115.DownloadInfo, scope, cid, cookie string) (*p115.InstantUploadResult, error) {
	if b.uploadOverride != nil {
		return b.uploadOverride(ctx, info, scope, cid, cookie)
	}
	return b.defaultUploadRelay(ctx, info, cid, cookie)
}

func (b *batchRelayStub) defaultUploadRelay(_ context.Context, info *p115.DownloadInfo, cid, cookie string) (*p115.InstantUploadResult, error) {
	if cookie != "UID=1_A" {
		b.t.Fatal("秒传凭据错误")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.posts++
	fid := fmt.Sprintf("99%d", b.posts)
	pc := fmt.Sprintf("px%06d", b.posts)
	b.files[cid] = append(b.files[cid], p115.ShareFile{ID: fid, Name: info.Name, Size: info.Size, SHA1: info.SHA1, PickCode: pc})
	return &p115.InstantUploadResult{FileID: fid, PickCode: pc}, nil
}

func (b *batchRelayStub) RelayFileInfo(_ context.Context, id, cookie string) (p115.DrivePlaybackFile, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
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

	if blocker := s.View(newJob).Blocker; blocker == nil || blocker.JobID != oldJob.ID || !blocker.CanDismiss || blocker.PrimaryTargetPath != oldJob.PrimaryTargetPath {
		t.Fatal("阻塞源缺失", blocker)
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

	// 正常交付后出现未知文件，后台清理仍须拒绝整目录删除。
	j2, err = s.Retry(ctx, j2.ID)
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &j2, "completed")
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

func TestED2KRelayConcurrentAccountSelectionRespectsLimit(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		mode, uid string
		limit     int
	}{
		{"prefer_pool", "2", 4},
		{"primary_only", "1", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s, _ := newBatchRelayStub(t)
			s.maxConcurrentPerUID = 4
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
			if tc == "忽略未确认任务" {
				if b.batchDel != 1 || b.deleted != 1 || d.State != "closed" || s.Excluded("2", "", d.DirCID) {
					t.Fatal("放弃后未回收任务与目录", d)
				}
				return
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

type relaySubmitBatchStub struct {
	*batchRelayStub
	packets  [][]string
	response func([]string) ([]p115.CloudURLAddResult, error)
}

func (b *relaySubmitBatchStub) AddURLsWithCheck(_ context.Context, cookie string, links []string, cid string, check func() error) ([]p115.CloudURLAddResult, error) {
	if b.beforeSubmit != nil {
		b.beforeSubmit()
	}
	if err := check(); err != nil {
		return nil, err
	}
	if p115.CookieUserID(cookie) != "2" || !validShortRelayDirName(b.dirs[cid].Name) || len(links) < 2 || len(links) > 100 {
		b.t.Fatal("批量离线账号、目录或数量不符")
	}
	b.packets = append(b.packets, links)
	results := make([]p115.CloudURLAddResult, len(links))
	var err error
	if b.response != nil {
		results, err = b.response(links)
	} else {
		for i, link := range links {
			results[i] = p115.CloudURLAddResult{URL: link, Confirmed: true}
		}
	}
	if err == nil || errors.Is(err, p115.ErrCloudSubmissionUncertain) {
		for _, link := range links {
			rejected := false
			for _, r := range results {
				if r.URL == link && r.Rejected {
					rejected = true
				}
			}
			if !rejected {
				if err := b.storeRelayResult(cookie, link, cid); err != nil {
					return nil, err
				}
			}
		}
	}
	return results, err
}

func setupRelaySubmitBatch(t *testing.T, count int, quota int64) (*ED2KRelayService, *relaySubmitBatchStub, []model.ED2KRelayJob) {
	t.Helper()
	s, b := newBatchRelayStub(t)
	b.quota = p115.CloudOfflineQuota{Known: true, Surplus: quota, Total: quota}
	cloud := &relaySubmitBatchStub{batchRelayStub: b}
	s.cloud = cloud
	jobs := make([]model.ED2KRelayJob, count)
	for i := range jobs {
		jobs[i] = submitRelayNamedHash(t, s, fmt.Sprintf("episode %03d.mkv", i), fmt.Sprintf("%032x", i+10), fmt.Sprintf("submit-%d", i))
	}
	return s, cloud, jobs
}

func runRelaySubmitRound(t *testing.T, s *ED2KRelayService, jobs []model.ED2KRelayJob) {
	t.Helper()
	ctx := context.Background()
	if err := s.runJobBatch(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	for i, j := range jobs {
		got, err := s.Get(ctx, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		jobs[i] = got
	}
}

func TestED2KRelayBatchSubmitAndCleanup(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 5, 12)
	runRelaySubmitRound(t, s, jobs)
	if b.creates != 1 || b.light != 1 || len(b.packets) != 1 || len(b.packets[0]) != 5 || b.singleCalls != 0 || b.listCalls != 1 || b.inspections != 0 || b.quotaReads != 1 {
		t.Fatalf("批量请求次数异常，建目录 %d，主目录 %d，批次 %d，单条 %d，列表 %d，精查 %d，配额 %d", b.creates, b.light, len(b.packets), b.singleCalls, b.listCalls, b.inspections, b.quotaReads)
	}
	for _, j := range jobs {
		if j.Stage != "relay_wait" || j.Attempt.WaitPolls != 0 || j.TempDirGroupID == "" || j.TempDirGroupID != jobs[0].TempDirGroupID {
			t.Fatal("批量任务检查点错误", j)
		}
	}
	if q := s.members.AccountOptions()[0].ED2KRelayQuota; !q.Known || q.Surplus != 7 {
		t.Fatal("未按确认数扣减配额", q)
	}
	runRelaySubmitRound(t, s, jobs)
	runRelaySubmitRound(t, s, jobs)
	ctx := context.Background()
	d, err := s.store.GetED2KRelayDir(ctx, jobs[0].TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if b.listCalls != 2 || b.batchDel != 1 || len(b.deletedHash) != 5 || b.deleted != 1 || len(b.entryDeletes) != 0 || d.State != "closed" || s.Excluded("2", "", d.DirCID) {
		t.Fatal("未合并对账或清理", b.listCalls, b.batchDel, len(b.deletedHash), b.deleted, d)
	}
	for _, j := range jobs {
		got, err := s.Get(ctx, j.ID)
		if err != nil || got.Status != "completed" || got.CleanupState != "done" {
			t.Fatal("交付清理未完成", got, err)
		}
	}
}

func TestED2KRelayFinalCleanupCheckpointsChunks(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 41, 50)
	ctx := context.Background()
	for range 3 {
		runRelaySubmitRound(t, s, jobs)
	}
	d, err := s.store.GetED2KRelayDir(ctx, jobs[0].TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	b.failDeleteAt = 2
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.CleanupState != "attention" || len(b.deletedHash) != 40 || b.deleted != 0 {
		t.Fatal("第二包失败时应保存首包并保留目录", d, b.batchDel, err)
	}
	hash := b.deletedHash[0]
	b.taskMap["2"][hash] = p115.ED2KTaskObservation{Present: true, Hash: hash, TargetCID: "999"}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "closed" || len(b.deletedHash) != 41 || b.taskMap["2"][hash].TargetCID != "999" {
		t.Fatal("重试误删同哈希的新任务", b.deletedHash, err)
	}
}

func TestED2KRelayFinalCleanupLostResponseProtectsNewTask(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 41, 50)
	ctx := context.Background()
	for range 3 {
		runRelaySubmitRound(t, s, jobs)
	}
	d, err := s.store.GetED2KRelayDir(ctx, jobs[0].TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	b.timeoutAfterDelete = 1
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.CleanupState != "attention" || len(b.deletedHash) != 40 {
		t.Fatal("首包实际删除后丢失回执", err, d)
	}
	hash := b.deletedHash[0]
	next := submitRelayNamedHash(t, s, "new.mkv", hash, "new")
	// 从选号检查点恢复，模拟新任务已完成秒传前置检查。
	next.Status, next.Stage = "running", "select_account"
	if err := s.save(ctx, &next); err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &next, "relay_wait")
	cid := next.Attempt.TempDirCID
	if cid == d.DirCID || b.taskMap["2"][hash].TargetCID != cid || cid == "" {
		t.Fatal("同哈希任务未投至新目录")
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "closed" || b.taskMap["2"][hash].TargetCID != cid || b.inspections != 0 {
		t.Fatal("旧清理重试误删新任务或增加精查", d, err)
	}
}

func TestED2KRelayReuseChecksDirectoryAndAvailableQuota(t *testing.T) {
	for _, collision := range []bool{false, true} {
		s, b, jobs := setupRelaySubmitBatch(t, 4, 4)
		runRelaySubmitRound(t, s, jobs[:2])
		cid := jobs[0].Attempt.TempDirCID
		if collision {
			b.files[cid] = append(b.files[cid], p115.ShareFile{ID: "998", Name: relayNormalizedFileName(jobs[2].Name), Size: 100})
		}
		runRelaySubmitRound(t, s, jobs[2:])
		if b.creates != 1 || b.temps != 1 || jobs[2].Attempt.FreshDirectory || jobs[2].Attempt.TargetWasEmpty {
			t.Fatal("复用目录应读一次列表且无新建空目录证据", b.temps, jobs[2])
		}
		if collision {
			if len(b.packets) != 1 || jobs[2].Status != "attention" {
				t.Fatal("已存在同名文件仍提交")
			}
		} else if len(b.packets) != 2 || len(b.packets[1]) != 2 || jobs[2].Stage != "relay_wait" || !jobs[2].Attempt.TargetNameAbsent {
			t.Fatal("已扣款的在途任务重复占用余量", jobs[2])
		}
	}
}

func TestED2KRelayDeferredKeepsPoolAndRename(t *testing.T) {
	until := time.Now().Add(time.Minute)
	for _, cause := range []error{&p115.CloudRequestDeferredError{RetryAt: until}, &p115.HTTPError{Status: 405, RetryAfter: time.Minute}, &p115.HTTPError{Status: 429, RetryAfter: time.Minute}} {
		s, b, jobs := setupRelaySubmitBatch(t, 2, 4)
		b.response = func([]string) ([]p115.CloudURLAddResult, error) { return nil, cause }
		runRelaySubmitRound(t, s, jobs)
		j := &jobs[0]
		if j.Stage != "relay_ready" || j.NextRunAt < until.UnixMilli() || j.Attempt.ExecutorUID != "2" || len(j.Attempt.TriedUIDs) != 0 {
			t.Fatal("短冷却应保留原小号并延期", j)
		}
		if err := s.members.accounts.Update("a", j.Attempt.ExecutorRevision, "新的显示名", nil); err != nil {
			t.Fatal(err)
		}
		relayUntil(t, s, j, "completed")
		if !slices.Equal(b.sent, []string{"2"}) {
			t.Fatal("改名导致在途任务换号", b.sent)
		}
	}
}

func TestED2KRelayDeferredResumesOneBatch(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 40, 50)
	b.response = func([]string) ([]p115.CloudURLAddResult, error) {
		return nil, &p115.CloudRequestDeferredError{RetryAt: time.Now().Add(time.Minute)}
	}
	runRelaySubmitRound(t, s, jobs)
	for i := range jobs {
		jobs[i].NextRunAt = 0
	}
	for _, id := range []string{"main", "a"} {
		a, _ := s.members.accounts.Get(id)
		if err := s.members.accounts.Update(id, a.Revision, "改名"+id, nil); err != nil {
			t.Fatal(err)
		}
	}
	b.response = nil
	runRelaySubmitRound(t, s, jobs)
	if b.temps != 1 || len(b.packets) != 2 || len(b.packets[1]) != 40 || b.singleCalls != 0 || b.creates != 1 {
		t.Fatal("冷却后未按原目录批量恢复", b.temps, len(b.packets), b.singleCalls, b.creates)
	}
	for range 2 {
		runRelaySubmitRound(t, s, jobs)
	}
	ctx := context.Background()
	d, err := s.store.GetED2KRelayDir(ctx, jobs[0].TempDirGroupID)
	if err != nil || s.cleanupSharedDir(ctx, &d) != nil || d.State != "closed" {
		t.Fatal("改名后无法完成原目录清理", d, err)
	}
}

func TestED2KRelayGrantCannotResumeRevokedAttempt(t *testing.T) {
	s, b := newRelayTest(t)
	j := relayJob(t, s, "renew")
	relayUntil(t, s, &j, "relay_ready")
	for _, enabled := range []bool{false, true} {
		if err := s.members.SetED2KRelay(context.Background(), j.Attempt.ExecutorAccountID, enabled, nil); err != nil {
			t.Fatal(err)
		}
	}
	relayUntil(t, s, &j, "attention")
	if len(b.sent) != 0 {
		t.Fatal("重新授权不能恢复旧尝试")
	}
}

func TestED2KRelaySharedDirReuseWindow(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	if s.sharedDirReuseWindow() != 15*time.Second || s.earlyCleanupDelay() != time.Minute {
		t.Fatal("共享目录默认时间不符")
	}
	slow := relayJob(t, s, "slow")
	relayUntil(t, s, &slow, "relay_wait")
	d, err := s.store.GetED2KRelayDir(ctx, slow.TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	s.dirReuseWindow = time.Nanosecond
	next := submitRelayNamedHash(t, s, "next.mkv", fmt.Sprintf("%032x", 1001), "next")
	relayUntil(t, s, &next, "completed")
	if b.creates != 2 || next.TempDirGroupID == d.ID {
		t.Fatal("后续任务复用了已过期目录", next)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "closing" || d.CleanupNextAt <= time.Now().UnixMilli() {
		t.Fatal("慢任务目录未封口或未退避", d, err)
	}
	// 即使仍有任务等待选号，过期目录也不再聚批。
	submitRelayNamedHash(t, s, "queued.mkv", fmt.Sprintf("%032x", 1002), "queued")
	if err := s.cleanup(ctx, &next); err != nil || next.CleanupState != "done" || b.deleted != 1 || !s.Excluded("2", "", d.DirCID) {
		t.Fatal("新目录未独立收尾或慢任务目录被误删", next, err)
	}
}

func setupSlowRelayBatch(t *testing.T, count int) (*ED2KRelayService, *relaySubmitBatchStub, []model.ED2KRelayJob, model.ED2KRelayDir) {
	t.Helper()
	s, b, jobs := setupRelaySubmitBatch(t, count, 100)
	runRelaySubmitRound(t, s, jobs)
	hash := jobs[count-1].ED2KHash
	task := b.taskMap["2"][hash]
	task.State = "downloading"
	b.taskMap["2"][hash] = task
	runRelaySubmitRound(t, s, jobs)
	runRelaySubmitRound(t, s, jobs)
	if jobs[count-1].Stage != "relay_wait" || jobs[0].Status != "completed" {
		t.Fatal("未形成快慢混合批次", jobs)
	}
	d, err := s.store.GetED2KRelayDir(context.Background(), jobs[0].TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	s.dirReuseWindow = time.Nanosecond
	return s, b, jobs, d
}

func TestED2KRelayEarlyCleanupAndWake(t *testing.T) {
	ctx := context.Background()
	s, b, jobs, d := setupSlowRelayBatch(t, 3)
	reads := b.temps
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.temps != reads || b.batchDel != 0 || d.CleanupNextAt <= time.Now().UnixMilli() {
		t.Fatal("未满提前清理时限就访问了网盘或未退避", d, err)
	}
	s.cleanupDelay = time.Nanosecond
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if d.State != "closing" || b.deleted != 0 || b.batchDel != 1 || len(b.entryDeletes) != 1 ||
		!slices.Equal(b.entryDeletes[0], []string{"881", "882"}) || !slices.Equal(b.deletedHash, []string{jobs[0].ED2KHash, jobs[1].ED2KHash}) ||
		len(b.files[d.DirCID]) != 1 || b.files[d.DirCID][0].ID != "883" || !s.Excluded("2", "", d.DirCID) {
		t.Fatal("提前清理范围不符", d, b.entryDeletes, b.deletedHash)
	}
	for _, j := range jobs[:2] {
		got, err := s.Get(ctx, j.ID)
		if err != nil || got.Status != "completed" || got.CleanupState != "done" || got.CleanupMessage != "临时文件已提前清理" || !got.Attempt.TaskRemoved || s.Excluded("2", got.Attempt.TempFileID, "") {
			t.Fatal("提前清理检查点或排除集不符", got, err)
		}
	}
	if due, err := s.store.DueED2KRelayDirCleanups(ctx, time.Now(), 8); err != nil || len(due) != 0 {
		t.Fatal("慢任务仍在运行时不应频繁轮询", due, err)
	}
	slow := &jobs[2]
	task := b.taskMap["2"][slow.ED2KHash]
	task.State = "completed"
	b.taskMap["2"][slow.ED2KHash] = task
	relayUntil(t, s, slow, "completed")
	due, err := s.store.DueED2KRelayDirCleanups(ctx, time.Now(), 8)
	if err != nil || len(due) != 1 || due[0].ID != d.ID {
		t.Fatal("慢任务完成后未立即唤醒目录", due, err)
	}
	if err := s.cleanupSharedDir(ctx, &due[0]); err != nil || due[0].State != "closed" || b.batchDel != 2 || len(b.deletedHash) != 3 ||
		b.deletedHash[2] != slow.ED2KHash || b.deleted != 1 || len(b.entryDeletes) != 1 {
		t.Fatal("目录收尾遗漏或重复删除", err, due, b.deletedHash)
	}
}

func TestED2KRelayEarlyCleanupIsolated(t *testing.T) {
	ctx := context.Background()
	s, b, jobs, d := setupSlowRelayBatch(t, 2)
	s.cleanupDelay = time.Nanosecond
	if err := s.cleanupSharedDir(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if err := s.attention(ctx, &jobs[1], "等待人工核对"); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.deleted != 0 {
		t.Fatal("待核对任务仍占用目录", err)
	}
	if _, err := s.Dismiss(ctx, jobs[1].ID); err != nil {
		t.Fatal(err)
	}
	due, err := s.store.DueED2KRelayDirCleanups(ctx, time.Now(), 8)
	if err != nil || len(due) != 1 {
		t.Fatal("取消任务后目录未唤醒", err, due)
	}
	// 其余项已交付并提前清理，显式放弃慢任务后可回收目录。
	if err := s.cleanupSharedDir(ctx, &due[0]); err != nil || due[0].CleanupState != "done" || b.deleted != 1 {
		t.Fatal("放弃后未完成整目录清理", err, due)
	}
	if got, err := s.Get(ctx, jobs[0].ID); err != nil || got.Status != "completed" || got.CleanupState != "done" || got.CleanupMessage != "临时文件已提前清理" {
		t.Fatal("目录异常覆盖了已清理任务", got, err)
	}
}

func TestED2KRelayEarlyCleanupRetry(t *testing.T) {
	ctx := context.Background()
	s, b, jobs, d := setupSlowRelayBatch(t, 3)
	s.cleanupDelay = time.Nanosecond
	// 第一条为单文件结果子目录，第二条的文件已消失。
	leaf := b.files[d.DirCID][0]
	wrapper := p115.ShareFile{ID: "500", Name: "result", Directory: true}
	b.dirs[wrapper.ID] = p115.DriveDirectory{CID: wrapper.ID, ParentCID: d.DirCID, Name: wrapper.Name}
	b.files[wrapper.ID] = []p115.ShareFile{leaf}
	b.files[d.DirCID] = []p115.ShareFile{wrapper, b.files[d.DirCID][2]}
	jobs[0].Attempt.ResultID = wrapper.ID
	if err := s.save(ctx, &jobs[0]); err != nil {
		t.Fatal(err)
	}
	b.entryDeleteErr = context.DeadlineExceeded
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.CleanupNextAt <= time.Now().UnixMilli() || d.CleanupState == "attention" {
		t.Fatal("提前删除失败未独立退避", err, d)
	}
	got, err := s.Get(ctx, jobs[0].ID)
	if err != nil || got.Status != "completed" || got.CleanupState != "pending" || !got.Attempt.TaskRemoved {
		t.Fatal("删除任务后的检查点未保存", err, got)
	}
	b.entryDeleteErr = nil
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.batchDel != 1 || len(b.deletedHash) != 2 || len(b.entryDeletes) != 2 ||
		!slices.Equal(b.entryDeletes[1], []string{wrapper.ID}) || b.deleted != 0 {
		t.Fatal("重试重复删任务或误删条目", err, b.deletedHash, b.entryDeletes)
	}
	for _, j := range jobs[:2] {
		if got, err := s.Get(ctx, j.ID); err != nil || got.CleanupState != "done" {
			t.Fatal("重试后未完成提前清理", err, got)
		}
	}
}

func TestED2KRelayEarlyCleanupSkipsConflicts(t *testing.T) {
	ctx := context.Background()
	s, b, jobs, d := setupSlowRelayBatch(t, 4)
	s.cleanupDelay = time.Nanosecond
	jobs[3].Attempt.ResultID = jobs[0].Attempt.TempFileID
	jobs[3].Attempt.TempFileID = jobs[1].Attempt.TempFileID
	if err := s.attention(ctx, &jobs[3], "等待核对"); err != nil {
		t.Fatal(err)
	}
	b.files[d.DirCID][2].Size++
	if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "closing" || b.batchDel != 0 || len(b.entryDeletes) != 0 || b.deleted != 0 {
		t.Fatal("提前清理误删冲突文件或大小不符的条目", err, d)
	}
}

func TestED2KRelayBatchOfflineNames(t *testing.T) {
	for _, tc := range []string{"原名与规范名", "两条无名", "仅一条落盘", "同任务多重命中", "两任务命中同一文件"} {
		t.Run(tc, func(t *testing.T) {
			s, b, jobs := setupRelaySubmitBatch(t, 2, 10)
			runRelaySubmitRound(t, s, jobs)
			cid := jobs[0].Attempt.TempDirCID
			for i, j := range jobs {
				task := b.taskMap["2"][j.ED2KHash]
				task.Name = fmt.Sprintf("[Group] Release %02d.mkv", i+1)
				b.files[cid][i].Name = task.Name
				if i == 1 {
					b.files[cid][i].Name = relayNormalizedFileName(task.Name)
				}
				if tc == "两条无名" || tc == "仅一条落盘" {
					task.Name = ""
				}
				b.taskMap["2"][j.ED2KHash] = task
			}
			switch tc {
			case "仅一条落盘":
				b.files[cid] = b.files[cid][:1]
			case "同任务多重命中":
				b.files[cid][1].Name = jobs[0].Name
			case "两任务命中同一文件":
				task := b.taskMap["2"][jobs[1].ED2KHash]
				task.Name = b.files[cid][0].Name
				b.taskMap["2"][jobs[1].ED2KHash] = task
			}
			runRelaySubmitRound(t, s, jobs)
			runRelaySubmitRound(t, s, jobs)
			if tc != "原名与规范名" {
				if jobs[0].Status != "attention" || jobs[1].Status != "attention" || b.posts != 0 {
					t.Fatal("共享目录缺少唯一匹配仍被交付", jobs)
				}
				return
			}
			for i, j := range jobs {
				if j.Status != "completed" || j.DeliveredName != j.Name || j.Attempt.TempFileID != b.files[cid][i].ID {
					t.Fatal("未按离线原名匹配并按链接名交付", j)
				}
			}
			ctx := context.Background()
			d, err := s.store.GetED2KRelayDir(ctx, jobs[0].TempDirGroupID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.cleanupSharedDir(ctx, &d); err != nil || d.State != "closed" || b.batchDel != 1 || len(b.deletedHash) != 2 || b.deleted != 1 {
				t.Fatal("共享目录未完整清理", err, d)
			}
		})
	}
}

func TestED2KRelayBatchLinkNameConflictsWithSibling(t *testing.T) {
	for _, tc := range []string{"其他任务结果编号", "其他任务落盘名"} {
		t.Run(tc, func(t *testing.T) {
			s, b, jobs := setupRelaySubmitBatch(t, 2, 10)
			runRelaySubmitRound(t, s, jobs)
			cid := jobs[0].Attempt.TempDirCID
			file := b.files[cid][1]
			file.Name = jobs[0].Name
			b.files[cid] = []p115.ShareFile{file}
			task := b.taskMap["2"][jobs[1].ED2KHash]
			if tc == "其他任务结果编号" {
				task.ResultID = file.ID
			} else {
				task.Name = file.Name
			}
			b.taskMap["2"][jobs[1].ED2KHash] = task
			runRelaySubmitRound(t, s, jobs)
			relayUntil(t, s, &jobs[0], "attention")
			if jobs[0].Attempt.TempFileID != "" || jobs[0].DeliveredFileID != "" || b.posts != 0 {
				t.Fatal("凭链接名误认同组其他任务的文件", jobs[0])
			}
		})
	}
}

func TestED2KRelayAnonymousReceiptSettlesOnce(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 3, 12)
	old := jobs[0].ED2KHash
	b.taskMap["2"][old] = p115.ED2KTaskObservation{Present: true, Hash: old, TargetCID: "101", State: "downloading"}
	b.response = func(links []string) ([]p115.CloudURLAddResult, error) {
		return []p115.CloudURLAddResult{{Confirmed: true}, {URL: links[1], Confirmed: true}}, nil
	}
	runRelaySubmitRound(t, s, jobs)
	if q := s.members.AccountOptions()[0].ED2KRelayQuota; q.Surplus != 11 {
		t.Fatal("匿名回执不应立即扣款", q)
	}
	for hash, task := range b.taskMap["2"] {
		task.State = "downloading"
		b.taskMap["2"][hash] = task
	}
	for range 2 {
		runRelaySubmitRound(t, s, jobs)
		if q := s.members.AccountOptions()[0].ED2KRelayQuota; q.Surplus != 10 || jobs[0].Attempt.QuotaDebited || !jobs[1].Attempt.QuotaDebited || b.listCalls != 2 || b.inspections != 0 {
			t.Fatal("补扣应复用轮询结果，仅结算本次匿名受理项一次", q, b.listCalls, b.inspections)
		}
	}
}

func TestED2KRelayResultOnlySettlesAfterVerification(t *testing.T) {
	s, b, jobs := setupRelaySubmitBatch(t, 2, 12)
	b.response = func([]string) ([]p115.CloudURLAddResult, error) {
		return []p115.CloudURLAddResult{{Confirmed: true}, {Confirmed: true}}, nil
	}
	runRelaySubmitRound(t, s, jobs)
	for i, j := range jobs {
		task := b.taskMap["2"][j.ED2KHash]
		task.TargetCID, task.ResultID = "", b.files[task.TargetCID][i].ID
		b.taskMap["2"][j.ED2KHash] = task
	}
	runRelaySubmitRound(t, s, jobs)
	if !jobs[0].Attempt.QuotaPending || s.members.AccountOptions()[0].ED2KRelayQuota.Surplus != 12 {
		t.Fatal("仅有结果编号时不应提前补扣")
	}
	runRelaySubmitRound(t, s, jobs)
	if q := s.members.AccountOptions()[0].ED2KRelayQuota; q.Surplus != 10 || !jobs[0].Attempt.QuotaDebited || jobs[0].Attempt.QuotaPending || b.listCalls != 2 || b.inspections != 0 {
		t.Fatal("应复用目录核验结果补扣", q, b.listCalls, b.inspections)
	}
}

func TestED2KRelayBatchSubmitReceipts(t *testing.T) {
	for _, tc := range []string{"混合", "单项列表已满", "整包未知", "发包前撤权", "整包拒绝", "建目录拒绝", "建目录延后", "余额为零", "余量不足", "已有任务"} {
		t.Run(tc, func(t *testing.T) {
			s, b, jobs := setupRelaySubmitBatch(t, 3, 12)
			ctx := context.Background()
			switch tc {
			case "混合":
				b.response = func(links []string) ([]p115.CloudURLAddResult, error) {
					return []p115.CloudURLAddResult{{URL: links[1], Rejected: true, Code: 10004}, {InfoHash: strings.ToUpper(jobs[0].ED2KHash), Confirmed: true}, {Confirmed: true}}, nil
				}
			case "单项列表已满":
				b.response = func(links []string) ([]p115.CloudURLAddResult, error) {
					return []p115.CloudURLAddResult{{URL: links[1], Rejected: true, RejectionCause: p115.ErrCloudListFull}, {URL: links[0], Confirmed: true}}, nil
				}
			case "整包未知":
				b.response = func([]string) ([]p115.CloudURLAddResult, error) { return nil, p115.ErrCloudSubmissionUncertain }
			case "发包前撤权":
				b.beforeSubmit = func() {
					if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil {
						t.Fatal(err)
					}
				}
			case "整包拒绝":
				b.response = func([]string) ([]p115.CloudURLAddResult, error) { return nil, p115.ErrCloudListFull }
			case "建目录拒绝":
				b.createErr = p115.ErrDriveRejected
			case "建目录延后":
				b.createErr = &p115.CloudRequestDeferredError{}
			case "余额为零":
				b.quota.Surplus = 0
			case "余量不足":
				b.quota.Surplus = 2
			case "已有任务":
				for i, j := range jobs[:2] {
					b.taskMap["2"][j.ED2KHash] = p115.ED2KTaskObservation{Present: true, Hash: j.ED2KHash, State: "downloading", TargetCID: fmt.Sprint(101 + i)}
				}
			}
			runRelaySubmitRound(t, s, jobs)
			switch tc {
			case "混合":
				if jobs[0].Stage != "relay_wait" || jobs[1].Stage != "relay_wait" || jobs[1].Attempt.ExecutorUID != "2" || jobs[2].Stage != "relay_wait" || s.members.AccountOptions()[0].ED2KRelayQuota.Surplus != 11 {
					t.Fatal("错配乱序或无身份回执", jobs)
				}
			case "单项列表已满":
				if jobs[0].Stage != "relay_wait" || jobs[1].Stage != "select_account" || jobs[1].TempDirGroupID != "" || jobs[2].Stage != "relay_wait" || s.members.AccountOptions()[0].ED2KRelayQuota.Surplus != 11 {
					t.Fatal("单项拒绝或缺失回执影响同批任务", jobs)
				}
			case "整包未知":
				for _, j := range jobs {
					if j.Stage != "relay_wait" {
						t.Fatal("未进入待核对", j)
					}
				}
				runRelaySubmitRound(t, s, jobs)
				for _, j := range jobs {
					if j.Stage != "relay_verify" {
						t.Fatal("未原地核对", j)
					}
				}
				if len(b.packets) != 1 || b.singleCalls != 0 || b.listCalls != 2 || s.members.AccountOptions()[0].ED2KRelayQuota.Surplus != 9 {
					t.Fatal("未知提交重投、重复查询或未按核对结果补扣")
				}
			case "余量不足":
				if len(b.packets) != 1 || len(b.packets[0]) != 2 || b.singleCalls != 0 || jobs[2].Stage != "select_account" || jobs[2].Attempt.ExecutorUID != "" {
					t.Fatal("超额或提前回退", jobs)
				}
			case "已有任务":
				if len(b.packets) != 0 || b.singleCalls != 1 || jobs[0].Stage != "relay_wait" || jobs[1].Status != "attention" || jobs[2].Stage != "relay_wait" || b.listCalls != 1 {
					t.Fatal("已有任务被重投或未降为单条", jobs)
				}
			default:
				if tc != "整包拒绝" && len(b.packets) != 0 || b.singleCalls != 0 {
					t.Fatal("未拦截提交")
				}
				for _, j := range jobs {
					if tc == "发包前撤权" || tc == "建目录拒绝" {
						if j.Status != "attention" || j.Stage != "select_account" {
							t.Fatal("未安全停止", j)
						}
					} else if tc == "建目录延后" {
						if j.NextRunAt <= time.Now().UnixMilli() || len(j.Attempt.TriedUIDs) != 0 || j.Stage != "select_account" {
							t.Fatal("短冷却不应永久排除小号", j)
						}
					} else if j.Stage != "select_account" || j.Status != "running" || j.TempDirGroupID != "" || len(j.Attempt.TriedUIDs) != 1 {
						t.Fatal("明确拒绝未重新选号", j)
					}
				}
				dirs, err := s.store.ListActiveED2KRelayDirs(ctx)
				if err != nil || (tc == "建目录延后" || tc == "建目录拒绝" || tc == "余额为零") && len(dirs) != 0 || tc == "整包拒绝" && (len(dirs) != 1 || dirs[0].State != "closing") {
					t.Fatal("目录未正确收尾", dirs, err)
				}
			}
		})
	}
}

func TestED2KRelayBatchSubmitCollisionAndLimit(t *testing.T) {
	t.Run("同名隔离", func(t *testing.T) {
		s, b, jobs := setupRelaySubmitBatch(t, 2, 10)
		jobs = append(jobs, submitRelayNamedHash(t, s, "episode000.mkv", fmt.Sprintf("%032x", 99), "collision"))
		runRelaySubmitRound(t, s, jobs)
		if len(b.packets) != 1 || len(b.packets[0]) != 2 || b.singleCalls != 1 || b.creates != 2 || jobs[0].TempDirGroupID == jobs[2].TempDirGroupID {
			t.Fatal("去空格重名未隔离", jobs)
		}
	})
	t.Run("一百条", func(t *testing.T) {
		s, b, jobs := setupRelaySubmitBatch(t, 100, 300)
		if s.uidConcurrencyLimit() != 100 || relayMaxJobsPerSharedDir != 100 {
			t.Fatal("上限未对齐")
		}
		runRelaySubmitRound(t, s, jobs)
		if len(b.packets) != 1 || len(b.packets[0]) != 100 || b.creates != 1 || b.singleCalls != 0 || b.listCalls != 1 {
			t.Fatal("未整批提交一百条", len(b.packets), b.creates, b.singleCalls, b.listCalls)
		}
		// 释放一个并发名额，已满的目录仍不能再接新任务。
		jobs[0].Status = "completed"
		if err := s.save(context.Background(), &jobs[0]); err != nil {
			t.Fatal(err)
		}
		next := submitRelayNamedHash(t, s, "extra.mkv", fmt.Sprintf("%032x", 999), "extra")
		relayUntil(t, s, &next, "relay_wait")
		if next.TempDirGroupID == jobs[0].TempDirGroupID || b.creates != 2 {
			t.Fatal("满目录仍接收任务")
		}
	})
}

func TestED2KRelayTwoWayRangeOverlapReleasesPrimaryWriteLock(t *testing.T) {
	if relayWorkerConcurrency != 2 {
		t.Fatalf("并行上限应为 2，实际 %d", relayWorkerConcurrency)
	}
	s, b := newBatchRelayStub(t)
	ctx := context.Background()
	primary, err := s.members.accounts.Primary("")
	if err != nil {
		t.Fatal(err)
	}
	j1 := submitRelayNamedHash(t, s, "pipe-1.mkv", fmt.Sprintf("%032x", 801), "pipe-1")
	j2 := submitRelayNamedHash(t, s, "pipe-2.mkv", fmt.Sprintf("%032x", 802), "pipe-2")
	for _, j := range []*model.ED2KRelayJob{&j1, &j2} {
		j.Status, j.Stage = "running", "relay_verify"
		j.Attempt = model.ED2KRelayAttempt{RelayGrant: s.members.AccountOptions()[0].relayGrant, ExecutorKind: "pool", ExecutorAccountID: "a", ExecutorUID: "2", ExecutorRevision: 1, ExecutorCredentialScope: ed2kCredentialScope(poolTestAccount("a", "2")), ExpectedSHA1: relaySHA, TempFileID: "88", TempDirCID: "101", ResultID: "88"}
		if err := s.save(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	// 用双路栅栏验证两路 ResolveRangeSHA1 必须同时进入（若主账号写锁未在片段读取期间释放，将发生超时死锁）。
	entered := make(chan struct{}, 2)
	releaseBoth := make(chan struct{})
	b.uploadOverride = func(uctx context.Context, info *p115.DownloadInfo, _, cid, cookie string) (*p115.InstantUploadResult, error) {
		if info.ResolveRangeSHA1 != nil {
			if _, err := info.ResolveRangeSHA1(uctx, 0, 10); err != nil {
				return nil, err
			}
		}
		return b.defaultUploadRelay(uctx, info, cid, cookie)
	}
	makeInfo := func(name string) *p115.DownloadInfo {
		return &p115.DownloadInfo{
			FileID: "88", Name: name, Size: 100, SHA1: relaySHA,
			ResolveRangeSHA1: func(context.Context, int64, int64) (string, error) {
				entered <- struct{}{}
				<-releaseBoth
				return relaySHA, nil
			},
		}
	}
	errs := make(chan error, 2)
	go func() { errs <- s.upload(ctx, &j1, primary, makeInfo(j1.Name)) }()
	go func() { errs <- s.upload(ctx, &j2, primary, makeInfo(j2.Name)) }()

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-timer.C:
			close(releaseBoth)
			t.Fatal("两路二次校验片段读取未能重叠并发，主账号写锁未在读段期间释放")
		}
	}
	close(releaseBoth)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("流水线上传失败: %v", err)
		}
	}
	if j1.Status != "completed" || j2.Status != "completed" {
		t.Fatalf("两路任务未完成: %s / %s", j1.Status, j2.Status)
	}
}
