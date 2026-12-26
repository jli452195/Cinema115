package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func fixtureRelay(t *testing.T, accounts *P115Accounts) *ED2KRelayService {
	t.Helper()
	s, _ := newRelayTest(t)
	s.members.accounts = accounts
	settings := s.members.Pool.Settings()
	settings.ED2KRelayMode = "pool_only"
	if err := s.members.ConfigurePool(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	return s
}

func finishRelayFixture(t *testing.T, s *ED2KRelayService, id, status, kind, fileID string) model.ED2KRelayJob {
	t.Helper()
	ctx := context.Background()
	j, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	j.Status, j.Attempt.ExecutorKind = status, kind
	switch status {
	case "completed":
		j.Stage, j.DeliveredFileID, j.DeliveredPickCode, j.DeliveredParentCID, j.DeliveredName, j.DeliveredSHA1 = status, fileID, "pick12345", j.PrimaryTargetCID, j.Name, relaySHA
	case "failed":
		j.Stage, j.Message = "instant_upload", "已停止"
	case "attention":
		j.Stage, j.Message = "select_account", "没有可用小号"
	}
	if err := s.save(ctx, &j); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestED2KRelayRoutingAndCloudBatch(t *testing.T) {
	ctx := context.Background()
	s, _ := newRelayTest(t)
	if !s.ShouldRelay() {
		t.Fatal("优先小号未生效")
	}
	for _, id := range []string{"a", "b"} {
		if err := s.members.SetED2KRelay(ctx, id, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if s.ShouldRelay() {
		t.Fatal("无授权应保持原路径")
	}
	for _, mode := range []string{"primary_only", "pool_only"} {
		cfg := s.members.Pool.Settings()
		cfg.ED2KRelayMode = mode
		if err := s.members.ConfigurePool(ctx, cfg); err != nil || s.ShouldRelay() != (mode == "pool_only") {
			t.Fatal(err, mode)
		}
	}
	urls := []string{"magnet:?xt=urn:btih:" + strings.Repeat("a", 40), ed2kSTRMTestLink("file.iso", relayHash, 100), ed2kSTRMTestLink("zero.mkv", strings.Repeat("c", 32), 0), ed2kSTRMTestLink("A.zip", strings.Repeat("e", 32), 4)}
	if CanRelayED2K(urls[2]) || CanRelayED2K(ed2kSTRMTestLink("token=hidden", relayHash, 100)) || CanRelayED2K(ed2kSTRMTestLink("a/b", relayHash, 1)) {
		t.Fatal("预检放行不安全文件")
	}
	writes := 0
	client := &cloudWorkflowStub{addURLs: func(_ context.Context, cookie string, got []string, cid string) ([]p115.CloudURLAddResult, error) {
		writes++
		if cid != "55" || !slices.Equal(got, []string{urls[0], urls[2]}) {
			t.Fatal(got)
		}
		return []p115.CloudURLAddResult{{URL: got[1], Confirmed: true}, {URL: got[0], Confirmed: true}}, nil
	}}
	d := &CloudDownloadService{Accounts: s.members.accounts, Relay: s, Coordinator: s.coordinator, Client: client}
	cfg := CloudDownloadConfig{AccountID: "main", TargetCID: "55", TargetPath: "/target"}
	if _, err := d.PrepareBatch(cfg, append(urls, urls[1])); err == nil {
		t.Fatal("重复预检失效")
	}
	b, err := d.PrepareBatchWithKey(cfg, urls, "web-batch:test")
	if err != nil {
		t.Fatal(err)
	}
	events, stop := b.SubmitChunk(ctx, 0)
	if stop || len(events) != 4 || writes != 1 {
		t.Fatal(events)
	}
	for i, v := range events {
		if v.Index != i || !v.Accepted || v.Total != 4 || v.Relayed != (i%2 == 1) || v.Relayed != (v.RelayJobID != "") {
			t.Fatal(v)
		}
	}
	var first string
	for range 2 {
		b, err = d.PrepareBatchWithKey(cfg, urls[1:2], "telegram:bot:42")
		if err != nil {
			t.Fatal(err)
		}
		out, _ := b.SubmitChunk(ctx, 0)
		if !out[0].Relayed || first != "" && first != out[0].RelayJobID {
			t.Fatal("同一消息重放未找回原任务")
		}
		first = out[0].RelayJobID
	}
	if d.CloudRelayReceipt(ctx, cfg, "telegram:bot:42", 0) != first || d.CloudRelayReceipt(ctx, cfg, "telegram:other:42", 0) != "" {
		t.Fatal("Bot 中转索引未隔离")
	}
	j, _ := s.Get(ctx, first)
	relayUntil(t, s, &j, "attention")
	if j.Attempts != 0 {
		t.Fatal("仅小号策略发生回退")
	}
}

func TestED2KShareRelayTargetsAndPartial(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			ctx := context.Background()
			fill, _, _ := fillFixture(t, 3)
			svc := fill.shares
			relay := fixtureRelay(t, svc.accounts)
			relay.store = fill.store
			svc.Relay = relay
			svc.cloud = &ed2kSTRMTaskStub{t: t}
			drive := &ed2kSTRMClientStub{t: t, dirs: map[string]p115.DriveDirectory{}}
			svc.drive = drive
			links := []string{}
			for i := 1; i <= n; i++ {
				links = append(links, fillCandidate(i, fmt.Sprintf("film%d.mkv", i), "").URL)
			}
			task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "relay-share-test", Links: links})
			if err != nil {
				t.Fatal(err)
			}
			batch, err := svc.store.GetED2KShareBatch(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			var st ed2kShareBatchState
			if err := readED2KSharePrivate(batch.Private, &st); err != nil {
				t.Fatal(err)
			}
			dir, parent, name := &st.Root, "0", ed2kShareRootName(task.ID)
			if n > 1 {
				dir, parent, name = &st.Staging, st.StagingParentCID, ed2kShareStagingName(task.ID)
			}
			dir.CID, dir.Name = "12", name
			drive.dirs["12"] = p115.DriveDirectory{CID: "12", Name: name, ParentCID: parent, Path: "/" + name}
			if err := svc.saveED2KShareBatch(ctx, &batch, st); err != nil {
				t.Fatal(err)
			}
			if err := svc.stepED2KShare(ctx, &batch); err != nil {
				t.Fatal(err)
			}
			batch, err = svc.store.GetED2KShareBatch(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			for i, it := range batch.Items {
				var v ed2kShareItemState
				if err := readED2KSharePrivate(it.Private, &v); err != nil || v.File.RelayJobID == "" || it.Status != "downloading" {
					t.Fatal(err, it.Message)
				}
				if i == 2 {
					continue
				}
				j := finishRelayFixture(t, relay, v.File.RelayJobID, "completed", []string{"pool", "primary"}[i], fmt.Sprint(80+i))
				if j.PrimaryTargetCID != "12" || j.PrimaryTargetPath != "/"+name || j.SourceModule != "ed2k_share" {
					t.Fatal("目标错误")
				}
			}
			drive.dirs = nil
			if err := svc.stepED2KShare(ctx, &batch); err != nil {
				t.Fatal(err)
			}
			if n < 3 && batch.Stage != "publish" {
				t.Fatal(batch.Status, batch.Message)
			}
			if n == 3 {
				selected, err := svc.PublishReady(ctx, batch.ID, batch.Revision)
				if err != nil || selected.ReadyCount != 2 || selected.ExcludedCount != 1 {
					t.Fatal(err, selected)
				}
			}
		})
	}
}

func TestED2KRelayParentRetryNoPrimaryFallback(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, accounts *P115Accounts, db *storage.Store) (*ED2KRelayService, *relayStub) {
		t.Helper()
		s, r := newRelayTest(t)
		primary, err := accounts.Primary("")
		if err != nil {
			t.Fatal(err)
		}
		s.members.accounts.value.Accounts[0] = primary
		s.store = db
		oneRelayPool(t, s)
		relayMode(t, s, "prefer_pool")
		return s, r
	}
	conflict := func(t *testing.T, s *ED2KRelayService, r *relayStub, id string) {
		t.Helper()
		j, err := s.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		r.dirs[j.PrimaryTargetCID] = p115.DriveDirectory{CID: j.PrimaryTargetCID, Path: j.PrimaryTargetPath}
		r.tasks["2"] = p115.ED2KTaskObservation{Present: true, Hash: j.ED2KHash, TargetCID: "999"}
		relayUntil(t, s, &j, "attention")
		if j.Stage != "select_account" || !j.Attempt.NoPrimaryFallback || len(r.sent) != 0 {
			t.Fatal("未拦截异目录冲突", j, r.sent)
		}
		if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil || s.ShouldRelay() {
			t.Fatal("未停用全部小号", err)
		}
	}
	checkRetry := func(t *testing.T, s *ED2KRelayService, r *relayStub, id string) {
		t.Helper()
		j, err := s.Get(ctx, id)
		if err != nil || j.Status != "queued" || j.Stage != "instant_check" || !j.Attempt.NoPrimaryFallback {
			t.Fatal("父任务未沿用原中转任务重试", j, err)
		}
		relayUntil(t, s, &j, "attention")
		if !strings.Contains(j.Message, "异目录冲突") || len(r.sent) != 0 {
			t.Fatal("停用全部小号后不应向主账号发包", j, r.sent)
		}
	}
	t.Run("分享批次重试", func(t *testing.T) {
		f, _, _ := fillFixture(t, 1)
		svc := f.shares
		s, r := setup(t, svc.accounts, f.store)
		svc.Relay = s
		svc.cloud = &ed2kSTRMTaskStub{t: t}
		task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "share-conflict", Links: []string{fillCandidate(1, "film.mkv", "").URL}})
		if err != nil {
			t.Fatal(err)
		}
		b, err := svc.store.GetED2KShareBatch(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		var state ed2kShareBatchState
		if err := readED2KSharePrivate(b.Private, &state); err != nil {
			t.Fatal(err)
		}
		state.Root.CID, state.Root.Name = "12", ed2kShareRootName(b.ID)
		svc.drive = &ed2kSTRMClientStub{t: t, dirs: map[string]p115.DriveDirectory{"12": {CID: "12", ParentCID: "0", Name: state.Root.Name, Path: "/" + state.Root.Name}}}
		if err := svc.saveED2KShareBatch(ctx, &b, state); err != nil {
			t.Fatal(err)
		}
		if err := svc.stepED2KShare(ctx, &b); err != nil {
			t.Fatal(err)
		}
		id := svc.taskDetail(ctx, b).Items[0].RelayJobID
		conflict(t, s, r, id)
		if err := svc.stepED2KShare(ctx, &b); err != nil || b.Status != "attention" {
			t.Fatal(err, b.Status)
		}
		view, err := svc.Retry(ctx, b.ID, b.Revision)
		if err != nil || view.Items[0].RelayJobID != id {
			t.Fatal("分享重试丢失原中转绑定", view, err)
		}
		checkRetry(t, s, r, id)
	})
	t.Run("STRM 显式恢复", func(t *testing.T) {
		f := newED2KSTRMFixture(t)
		s, r := setup(t, f.accounts, f.store)
		f.service.Relay = s
		v := f.imported(t)
		v.CacheCID, v.CacheParentCID = "11", "10"
		f.client.dirs = map[string]p115.DriveDirectory{"10": {CID: "10", ParentCID: "0", Name: ed2kSTRMCacheDirectoryName}, "11": {CID: "11", ParentCID: "10", Name: "ed2k-" + v.Hash + "-1234"}}
		if err := f.service.advance(ctx, &v); err != nil || v.Stage != "relay_wait" {
			t.Fatal(err, v)
		}
		conflict(t, s, r, v.RelayJobID)
		if err := f.service.advance(ctx, &v); err != nil || v.Status != "failed" {
			t.Fatal(err, v)
		}
		resumed, err := f.service.Request(ctx, v.Hash, v.Size, false)
		if err != nil || resumed.RelayJobID != v.RelayJobID || resumed.RelayAttempt != v.RelayAttempt || resumed.Stage != "relay_wait" {
			t.Fatal("STRM 恢复丢失原中转绑定", resumed, err)
		}
		checkRetry(t, s, r, v.RelayJobID)
	})
}

func TestED2KSTRMRelayRestartAndRetry(t *testing.T) {
	for _, status := range []string{"failed", "cancelled"} {
		t.Run(status, func(t *testing.T) { testSTRMRelayRetry(t, status) })
	}
}

func testSTRMRelayRetry(t *testing.T, status string) {
	ctx := context.Background()
	f := newED2KSTRMFixture(t)
	s := fixtureRelay(t, f.accounts)
	s.store = f.store
	f.service.Relay = s
	v := f.imported(t)
	v.CacheCID, v.CacheParentCID = "11", "10"
	f.client.dirs = map[string]p115.DriveDirectory{"10": {CID: "10", ParentCID: "0", Name: ed2kSTRMCacheDirectoryName}, "11": {CID: "11", ParentCID: "10", Name: "ed2k-" + v.Hash + "-1234"}}
	if err := f.service.advance(ctx, &v); err != nil || v.RelayJobID == "" || v.Stage != "relay_wait" || v.SHA1 != "" {
		t.Fatal(err, v.Message)
	}
	f.finishExports(t)
	if matches, _ := filepath.Glob(filepath.Join(f.service.Root, "ed2k", "*.strm")); len(matches) != 0 {
		t.Fatal("提前导出")
	}
	f.restart(t)
	s.store = f.store
	f.service.Relay = s
	orig := v.RelayJobID
	v = f.service.List()[0]
	if v.RelayJobID != orig {
		t.Fatal("重启丢失关联")
	}
	if status == "cancelled" {
		finishRelayFixture(t, s, orig, "attention", "pool", "")
		if _, err := s.Dismiss(ctx, orig); err != nil {
			t.Fatal(err)
		}
	} else {
		finishRelayFixture(t, s, orig, "failed", "pool", "")
	}
	old, err := s.Get(ctx, orig)
	if err != nil || old.Status != status {
		t.Fatal(old, err)
	}
	if err := f.service.advance(ctx, &v); err != nil || v.Status != "failed" || v.Stage != "relay_wait" {
		t.Fatal(err, v.Status)
	}
	f.finishExports(t)
	checked, err := f.service.Request(ctx, v.Hash, v.Size, true)
	if err != nil || checked.RelayJobID != orig {
		t.Fatal(err)
	}
	if err := f.service.advance(ctx, &checked); err != nil || checked.RelayJobID != orig {
		t.Fatal("只读检查发生重投")
	}
	if s.View(old).CanDelete || !errors.Is(s.Delete(ctx, orig), storage.ErrED2KRelayConflict) {
		t.Fatal("只读核对不应解除旧回执引用")
	}
	v, err = f.service.Request(ctx, v.Hash, v.Size, false)
	if err != nil || v.RelayAttempt != 1 || v.RelayJobID != "" || v.Stage != "locate" {
		t.Fatal(err, v)
	}
	if !s.View(old).CanDelete {
		t.Fatal("显式恢复后应解除旧回执引用")
	}
	if err := s.Delete(ctx, orig); err != nil {
		t.Fatal(err)
	}
	v.CacheParentCID = "10"
	if err := f.service.advance(ctx, &v); err != nil || v.RelayJobID == "" || v.RelayJobID == orig {
		t.Fatal(err, v.Message)
	}
	j := finishRelayFixture(t, s, v.RelayJobID, "completed", "pool", "22")
	if j.PrimaryTargetCID != v.CacheCID || j.SourceModule != "ed2k_strm" {
		t.Fatal("缓存目录错误")
	}
	if err := f.service.advance(ctx, &v); err != nil || v.Status != "ready" || v.SHA1 != relaySHA {
		t.Fatal(err, v.Message)
	}
	f.finishExports(t)
	if matches, _ := filepath.Glob(filepath.Join(f.service.Root, "ed2k", "*.strm")); len(matches) != 1 {
		t.Fatal("未恢复导出", matches)
	}
	if err := s.Delete(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	resumed, err := f.service.Request(ctx, v.Hash, v.Size, false)
	if err != nil || resumed.RelayJobID != "" || resumed.RelayAttempt != v.RelayAttempt+1 || resumed.Stage != "locate" {
		t.Fatal("已消费的历史记录删除后应可安全解绑", resumed, err)
	}
}

func TestEpisodeFillCloudRelayReconciliation(t *testing.T) {
	ctx := context.Background()
	s, _, lib := fillFixture(t, 3)
	cloud := fillCloudFixture(s, &cloudWorkflowStub{})
	s.Relay = fixtureRelay(t, s.shares.accounts)
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", "a"), fillCandidate(2, "Show.S01E02.mkv", "a"), fillCandidate(3, "Show.S01E03.mkv", "a"))
	j, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "fill-relay", Delivery: fillCloud, CloudDownloadTarget: cloud})
	if err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	if j.WrittenCount != 0 || j.Stage != "relay_wait" || j.Status != "running" {
		t.Fatal(j)
	}
	lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 3}}
	if check := runFillWorker(t, s, j.ID); check.InLibraryCount != 0 {
		t.Fatal("未核验交付即标记入库")
	}
	for i, status := range []string{"completed", "failed", "attention"} {
		finishRelayFixture(t, s.Relay, j.Items[i].RelayJobID, status, "pool", fmt.Sprint(i+20))
		if i == 0 {
			j = runFillWorker(t, s, j.ID)
			if j.WrittenCount != 1 || j.Status != "running" {
				t.Fatal(j)
			}
		}
	}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "partial" || j.InLibraryCount != 1 || j.WrittenCount != 1 || j.FailedCount != 1 || j.Items[2].Status != "attention" {
		t.Fatal(j)
	}
	if again := runFillWorker(t, s, j.ID); again.WrittenCount != 1 {
		t.Fatal("重复记账")
	}
}

type restoreRelayClient struct {
	*ed2kSTRMClientStub
	uploads int
}

func (c *restoreRelayClient) InstantUpload(ctx context.Context, info *p115.DownloadInfo, cid, cookie string, _ func(p115.InstantProgress)) (*p115.InstantUploadResult, error) {
	c.uploads++
	if info.ResolveRangeSHA1 == nil {
		c.t.Fatal("未准备共享副本校验")
	}
	if _, err := info.ResolveRangeSHA1(ctx, 1, 3); err != nil {
		c.t.Fatal(err)
	}
	return &p115.InstantUploadResult{FileID: "44", PickCode: "pick123"}, nil
}
func (c *restoreRelayClient) CompletePlaybackUpload(_ context.Context, info *p115.DownloadInfo, cid string, r *p115.InstantUploadResult, cookie, ua string) (p115.DrivePlaybackFile, string, error) {
	return p115.DrivePlaybackFile{ID: r.FileID, PickCode: r.PickCode, Size: info.Size, Name: info.Name, SHA1: info.SHA1, CID: cid}, "", nil
}

func TestED2KSTRMRelayCacheAndSharedCopyFirst(t *testing.T) {
	ctx := context.Background()
	for _, exists := range []bool{true, false} {
		f := newED2KSTRMFixture(t)
		f.service.Relay = fixtureRelay(t, f.accounts)
		v := f.knownResource(t)
		claim := ed2kPlaybackTestClaim()
		v.Hash, v.Size, v.Name, v.SHA1, v.CacheCID, v.CacheParentCID = claim.Hash, claim.Size, claim.Name, claim.SHA1, "11", "10"
		f.client.dirs = map[string]p115.DriveDirectory{"10": {CID: "10", ParentCID: "0", Name: ed2kSTRMCacheDirectoryName}, "11": {CID: "11", ParentCID: "10", Name: "ed2k-" + claim.Hash + "-100"}}
		f.client.find = func(string, string) (*p115.DrivePlaybackFile, error) {
			if !exists {
				return nil, nil
			}
			return &p115.DrivePlaybackFile{ID: "88", PickCode: "existing", Size: v.Size, SHA1: v.SHA1, Name: v.Name}, nil
		}
		drive := &restoreRelayClient{ed2kSTRMClientStub: f.client}
		f.service.Client = drive
		cache, base, selected := setupFastCache(t)
		donor := &materialFake{fastCacheFake: base}
		cache.client = donor
		if _, _, err := cache.ResolveED2KWithReport(ctx, selected, claim, "player", nil); err != nil {
			t.Fatal(err)
		}
		f.service.Playback = cache
		if err := f.service.advance(ctx, &v); err != nil || v.RelayJobID != "" || v.Status != "ready" {
			t.Fatal(err, v.Message)
		}
		if exists && (drive.uploads != 0 || v.FileID != "88") || !exists && (drive.uploads != 1 || v.FileID != "44" || donor.donorReads != 1) {
			t.Fatal("未优先复用已有文件或共享副本")
		}
	}
}

func TestED2KRelayRetryUncertainAndRestart(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	j := relayJob(t, s, "retry-check")
	relayUntil(t, s, &j, "relay_wait")
	calls := 0
	s.OnDone(func(done model.ED2KRelayJob) {
		if done.ID == j.ID {
			calls++
		}
	})
	if err := s.attention(ctx, &j, "等待原任务"); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	var err error
	j, err = s.Retry(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	s = restartRelay(t, s, r, &j)
	if !s.Excluded("2", "", "101") {
		t.Fatal("重检期间排除丢失")
	}
	relayUntil(t, s, &j, "completed")
	if len(r.sent) != 1 || r.creates != 1 {
		t.Fatal("不明写入重检发生重复提交")
	}
}

func TestED2KShareRelayRetryAndLegacy(t *testing.T) {
	ctx := context.Background()
	f, _, _ := fillFixture(t, 2)
	svc := f.shares
	svc.Relay = fixtureRelay(t, svc.accounts)
	task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "share-retry", Links: []string{fillCandidate(1, "first.mkv", "").URL, fillCandidate(2, "next.mkv", "").URL}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.store.GetED2KShareBatch(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var st ed2kShareBatchState
	if err := readED2KSharePrivate(b.Private, &st); err != nil {
		t.Fatal(err)
	}
	st.Staging = ed2kShareDirectoryState{CID: "12", Name: ed2kShareStagingName(b.ID)}
	svc.drive = &ed2kSTRMClientStub{t: t, dirs: map[string]p115.DriveDirectory{"12": {CID: "12", ParentCID: st.StagingParentCID, Name: st.Staging.Name, Path: "/staging"}}}
	reader := &ed2kSTRMTaskStub{t: t, read: func(cookie, hash string) (p115.ED2KTaskObservation, error) {
		return p115.ED2KTaskObservation{Present: true, TargetCID: "12", Hash: hash, State: "downloading"}, nil
	}}
	svc.cloud = reader
	if err := svc.saveED2KShareBatch(ctx, &b, st); err != nil {
		t.Fatal(err)
	}
	if err := svc.stepED2KShare(ctx, &b); err != nil {
		t.Fatal(err)
	}
	var oldID string
	for i, it := range b.Items {
		var v ed2kShareItemState
		if err := readED2KSharePrivate(it.Private, &v); err != nil {
			t.Fatal(err)
		}
		finishRelayFixture(t, svc.Relay, v.File.RelayJobID, []string{"completed", "attention"}[i], "pool", "71")
		oldID = v.File.RelayJobID
	}
	if err := svc.stepED2KShare(ctx, &b); err != nil || b.Status != "attention" || b.Items[1].Status != "attention" {
		t.Fatal(err, b.Status)
	}
	if _, err := svc.Retry(ctx, b.ID, b.Revision); err != nil {
		t.Fatal(err)
	}
	b, err = svc.store.GetED2KShareBatch(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.stepED2KShare(ctx, &b); err != nil {
		t.Fatal(err)
	}
	var retried ed2kShareItemState
	if err := readED2KSharePrivate(b.Items[1].Private, &retried); err != nil || retried.File.RelayAttempt != 1 || retried.File.RelayJobID == oldID || retried.File.RelayJobID == "" || b.Items[0].Status != "ready" {
		t.Fatal("重试范围错误", err)
	}
	// 管理员已取消的尝试必须换新幂等键，不能反复读取原来的取消回执。
	abandoned := retried.File.RelayJobID
	finishRelayFixture(t, svc.Relay, abandoned, "attention", "pool", "")
	if _, err := svc.Relay.Dismiss(ctx, abandoned); err != nil {
		t.Fatal(err)
	}
	b.Status, b.Items[1].Status = "attention", "attention"
	b.Revision, err = svc.store.SaveED2KShareBatch(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	view, err := svc.Retry(ctx, b.ID, b.Revision)
	if err != nil || view.Items[1].RelayJobID != "" || view.Items[1].Status != "queued" {
		t.Fatal(view, err)
	}
	b, err = svc.store.GetED2KShareBatch(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.stepED2KShare(ctx, &b); err != nil {
		t.Fatal(err)
	}
	var next ed2kShareItemState
	if err := readED2KSharePrivate(b.Items[1].Private, &next); err != nil || next.File.RelayAttempt != 2 || next.File.RelayJobID == "" || next.File.RelayJobID == abandoned || next.File.RelayJobID == oldID {
		t.Fatal("取消后未开启新尝试", next, err)
	}
	legacy := ed2kShareItemState{File: ed2kShareFileState{Stage: ed2kShareFileWaiting, Directory: st.Staging}}
	b.Items[1].Status = "waiting"
	if err := writeED2KSharePrivate(&b.Items[1].Private, legacy); err != nil {
		t.Fatal(err)
	}
	if err := svc.stepED2KShare(ctx, &b); err != nil || reader.calls != 1 || b.Items[1].Status != "waiting" {
		t.Fatal("旧任务未按直提阶段核对", err)
	}
}

func TestEpisodeFillCloudRelayCrashRecovery(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t, 1)
	target := fillCloudFixture(s, &cloudWorkflowStub{})
	s.Relay = fixtureRelay(t, s.shares.accounts)
	s.CloudDownloads.Relay = s.Relay
	plan := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", "a"))
	j, err := s.Apply(ctx, 72505, EpisodeFillSelection{PlanID: plan.PlanID, RequestID: "relay-crash", Delivery: fillCloud, CloudDownloadTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	r, err := s.store.EpisodeFill(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.Job.Batches[0].Status = "preparing"
	r.Job.Items[0].RelayJobID = ""
	if err := s.dispatchCloud(ctx, &r); err != nil || r.Job.Items[0].RelayJobID != j.Items[0].RelayJobID || r.Job.Batches[0].Written != 0 {
		t.Fatal("写前检查点未恢复原中转", err)
	}
	job := finishRelayFixture(t, s.Relay, j.Items[0].RelayJobID, "completed", "pool", "88")
	job.DeliveredParentCID = "88"
	if err := s.Relay.save(ctx, &job); err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "failed" || j.WrittenCount != 0 || j.InLibraryCount != 0 {
		t.Fatal("错误目录被当作已交付", j)
	}
}
