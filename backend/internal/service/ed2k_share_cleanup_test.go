package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type ed2kShareCleanupDrive struct {
	ed2kSharePublishFake
	owner            string
	cleanupRootReads int
	memberReads      int
	shareReads       int
	deletes          int
	recycle          func(context.Context, string, string) error
}

func (f *ed2kShareCleanupDrive) DriveFiles(ctx context.Context, cid string, offset int, cookie string) (*p115.SharePage, error) {
	f.memberReads++
	return f.ed2kSharePublishFake.DriveFiles(ctx, cid, offset, cookie)
}

func (f *ed2kShareCleanupDrive) List(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	f.shareReads++
	page, err := f.ed2kSharePublishFake.List(ctx, share, cid, offset, cookie)
	if err != nil {
		return nil, err
	}
	page.OwnerID = f.owner
	return page, nil
}

func (f *ed2kShareCleanupDrive) DeleteDirectory(ctx context.Context, cid, cookie string) error {
	f.deletes++
	return f.recycle(ctx, cid, cookie)
}

func setupED2KShareCleanup(t *testing.T, items ...model.ED2KShareItem) (*ED2KShareService, *ed2kShareCleanupDrive, string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store, err := storage.Open(ctx, filepath.Join(root, "cinema115.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	accounts, cfg := cloudWorkflowAccounts(t)
	account, err := accounts.CloudDownloadPrimary(cfg.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	const id = "cleanup-test"
	directory := p115.DriveDirectory{CID: "101", ParentCID: "0", Name: "Cinema115-ED2K分享-" + id}
	readyDirectory := ed2kShareDirectoryState{CID: "103", Name: "已就绪文件", Attempted: true}
	file := p115.ShareFile{ID: "301", Name: "ready.mkv", Size: 128, SHA1: ed2kSTRMTestSHA1}
	ready := model.ED2KShareItem{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: file.Name, Size: file.Size, Status: "ready"}
	readyState := ed2kShareItemState{File: ed2kShareFileState{
		Stage: ed2kShareFileReady, Directory: readyDirectory, ResultID: file.ID, File: file,
	}}
	if err := writeED2KSharePrivate(&ready.Private, readyState); err != nil {
		t.Fatal(err)
	}
	items = append([]model.ED2KShareItem{ready}, items...)
	entries := make([]p115.ShareFile, 0, len(items))
	for _, item := range items {
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			t.Fatal(err)
		}
		if member := value.File.Directory; member.CID != "" {
			entries = append(entries, p115.ShareFile{ID: member.CID, Name: member.Name, Directory: true})
		}
	}
	client := &ed2kShareCleanupDrive{owner: account.UID, ed2kSharePublishFake: ed2kSharePublishFake{
		root: directory, drive: map[string][]p115.ShareFile{directory.CID: entries, readyDirectory.CID: {file}},
	}}
	settings := AutomationSettings{
		AccountID: account.ID, FixedSharePassword: "ab12",
		Generation: GenerateInput{BaseURL: "https://example.test", OutputDir: "strm"},
	}
	state := ed2kShareBatchState{
		CredentialScope: ed2kShareCredentialScope(account),
		Root:            ed2kShareDirectoryState{CID: directory.CID, Name: directory.Name, Attempted: true},
		Publish:         ED2KSharePublishState{Attempted: true, Code: "original", Password: "ab12", Configured: true},
	}
	now := time.Now().UTC()
	batch := model.ED2KShareBatch{
		ID: id, RequestID: id, Fingerprint: id, AccountID: account.ID, UID: account.UID, AccountRevision: account.Revision,
		Status: "publishing", Stage: "cleanup", ShareURL: state.Publish.URL(), OutputDir: settings.Generation.OutputDir, Written: 1,
		CreatedAt: now, UpdatedAt: now, NextRunAt: now,
		Items: items,
	}
	if err := writeED2KSharePrivate(&batch.Private, state); err != nil {
		t.Fatal(err)
	}
	if err := writeED2KSharePrivate(&batch.Settings, settings); err != nil {
		t.Fatal(err)
	}
	if _, created, err := store.CreateED2KShareBatch(ctx, batch); err != nil || !created {
		t.Fatalf("登记待清理批次失败：%v", err)
	}
	client.recycle = func(ctx context.Context, cid, cookie string) error {
		got, persisted := readED2KShareCleanupBatch(t, ctx, store, id)
		if !persisted.RecycleAttempted || got.Stage != "cleanup" || got.Finished || cid != directory.CID || cookie != account.Cookie {
			t.Fatalf("回收前未保存检查点，或回收目标不匹配：目录 %q，阶段 %q", cid, got.Stage)
		}
		return nil
	}
	drive := &ed2kSTRMClientStub{t: t}
	drive.directory = func(cid, cookie string) (p115.DriveDirectory, error) {
		if cid != directory.CID || cookie != account.Cookie {
			t.Fatalf("目录核验目标不匹配：%q", cid)
		}
		return directory, nil
	}
	drive.listing = func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
		client.cleanupRootReads++
		dir, err := drive.directory(cid, cookie)
		return dir, client.drive[cid], err
	}
	shares := &ShareTasks{OwnClient: client, Generator: &STRMGenerator{Client: client, Root: root}, Settings: &AutomationStore{root: root}}
	svc := NewED2KShareService(store, accounts, nil, nil, nil, shares, nil)
	svc.drive = drive
	svc.cloud = &ed2kSTRMTaskStub{t: t}
	return svc, client, id
}

func readED2KShareCleanupBatch(t *testing.T, ctx context.Context, store ED2KShareStore, id string) (model.ED2KShareBatch, ed2kShareBatchState) {
	t.Helper()
	batch, err := store.GetED2KShareBatch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &state); err != nil {
		t.Fatal(err)
	}
	return batch, state
}

func TestED2KShareCleanupFollowsPublishInSameWorkerStep(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupED2KShareCleanup(t)
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	batch.Stage, batch.ShareURL, batch.Written = "publish", "", 0
	state.Publish = ED2KSharePublishState{}
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	member := client.drive[client.root.CID][0]
	sourceFile := client.drive[member.ID][0]
	sharedFile := sourceFile
	sharedFile.ID = "999"
	client.shared = map[string][]p115.ShareFile{"0": {sharedFile}}
	recycle := client.recycle
	client.recycle = func(ctx context.Context, cid, cookie string) error {
		if err := recycle(ctx, cid, cookie); err != nil {
			return err
		}
		persisted, private := readED2KShareCleanupBatch(t, ctx, svc.store, id)
		if persisted.Written != 1 || persisted.ShareURL != "https://115cdn.com/s/batch1?password=ab12" || private.Publish.RecycleRootVerified {
			t.Fatal("回收开始前须已保存分享和 STRM 产出，目录快照仅供当轮使用")
		}
		return nil
	}
	if advanced, err := svc.advanceED2KShareWork(ctx); err != nil || !advanced {
		t.Fatalf("未推进发布与清理任务：%v", err)
	}
	batch, _ = readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "completed" || !batch.Finished || batch.Written != 1 || client.deletes != 1 {
		t.Fatalf("发布后未完成回收：状态 %q，回收次数 %d", batch.Status, client.deletes)
	}
	if client.sent != 1 || client.configured != 1 || !slices.Equal(client.requested, []string{sourceFile.ID}) ||
		client.rootReads != 1 || client.memberReads != 1 || client.shareReads != 1 || client.cleanupRootReads != 0 {
		t.Fatalf("平铺发布或同轮核验复用异常：发布 %d，配置 %d，发布条目 %v，根目录 %d，成员 %d，分享 %d，回收核对 %d",
			client.sent, client.configured, client.requested, client.rootReads, client.memberReads, client.shareReads, client.cleanupRootReads)
	}
	content, err := os.ReadFile(filepath.Join(svc.shares.Settings.root, batch.OutputDir, "ready.strm"))
	if err != nil || !strings.HasSuffix(string(content), "/ab12/999\n") {
		t.Fatalf("STRM 应使用已公开分享的实际文件 ID：%v", err)
	}
}

func TestED2KShareCleanupRecyclesOnlyOnce(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupED2KShareCleanup(t)
	if advanced, err := svc.advanceED2KShareWork(ctx); err != nil || !advanced {
		t.Fatalf("未推进清理任务：%v", err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "completed" || !batch.Finished || batch.ShareURL != state.Publish.URL() || batch.Written != 1 || client.deletes != 1 {
		t.Fatalf("清理后未完成批次或丢失产出：状态 %q，回收次数 %d", batch.Status, client.deletes)
	}
	if advanced, err := svc.advanceED2KShareWork(ctx); err != nil || advanced || client.deletes != 1 {
		t.Fatalf("已完成的批次仍被调度：推进 %t，回收次数 %d，错误 %v", advanced, client.deletes, err)
	}
}

func TestED2KShareCleanupDeferralRestoresWriteIntent(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupED2KShareCleanup(t)
	recycle := client.recycle
	retryAt := time.Now().Add(time.Minute)
	client.recycle = func(ctx context.Context, cid, cookie string) error {
		if err := recycle(ctx, cid, cookie); err != nil {
			return err
		}
		return &p115.CloudRequestDeferredError{RetryAt: retryAt}
	}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "publishing" || batch.Stage != "cleanup" || batch.Finished || state.RecycleAttempted || batch.NextRunAt.Before(retryAt) || client.deletes != 1 {
		t.Fatalf("发送前限速应撤销回收意图并延后调度：状态 %q，执行时间 %v，回收次数 %d", batch.Status, batch.NextRunAt, client.deletes)
	}
}

func TestED2KShareCleanupRetainsRootWithUnregisteredEntries(t *testing.T) {
	for _, scope := range []string{"批次根目录", "已就绪成员目录"} {
		t.Run(scope, func(t *testing.T) {
			ctx := context.Background()
			svc, client, id := setupED2KShareCleanup(t)
			cid := client.root.CID
			if scope == "已就绪成员目录" {
				cid = client.drive[cid][0].ID
			}
			client.drive[cid] = append(client.drive[cid], p115.ShareFile{ID: "200", Name: "其他目录", Directory: true})
			if _, err := svc.advanceED2KShareWork(ctx); err != nil {
				t.Fatal(err)
			}
			batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
			if batch.Status != "attention" || batch.Stage != "cleanup" || batch.ShareURL != state.Publish.URL() ||
				batch.Written != 1 || state.RecycleAttempted || client.deletes != 0 {
				t.Fatalf("工作目录出现其他条目时应保留目录与发布结果：状态 %q，回收次数 %d", batch.Status, client.deletes)
			}
		})
	}
}

func TestED2KShareCleanupDoesNotRepeatUncertainRecycle(t *testing.T) {
	for _, alreadyAttempted := range []bool{false, true} {
		name := "回执丢失"
		if alreadyAttempted {
			name = "重启时发现已有意图"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			svc, client, id := setupED2KShareCleanup(t)
			recycle := client.recycle
			client.recycle = func(ctx context.Context, cid, cookie string) error {
				if alreadyAttempted {
					t.Fatal("已有持久化回收意图时重复发起回收")
				}
				if err := recycle(ctx, cid, cookie); err != nil {
					return err
				}
				return io.ErrUnexpectedEOF
			}
			wantDeletes := 1
			if alreadyAttempted {
				wantDeletes = 0
				batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
				state.RecycleAttempted = true
				if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
					t.Fatal(err)
				}
			}
			if advanced, err := svc.advanceED2KShareWork(ctx); err != nil || !advanced {
				t.Fatalf("没有处理未知回收状态：%v", err)
			}
			batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
			if batch.Status != "attention" || batch.Stage != "cleanup-uncertain" ||
				!state.RecycleAttempted || batch.ShareURL != state.Publish.URL() || client.deletes != wantDeletes {
				t.Fatalf("回收结果未知时状态、分享或请求次数发生变化：状态 %q，阶段 %q，回收次数 %d", batch.Status, batch.Stage, client.deletes)
			}
			if _, err := svc.Retry(ctx, id, batch.Revision); !errors.Is(err, ErrED2KShareConflict) {
				t.Fatalf("未知回收结果不应开放批次重试：%v", err)
			}
		})
	}
}

func TestED2KShareCleanupObservesOnlySubmittedExcludedItems(t *testing.T) {
	ctx := context.Background()
	const excludedHash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	excluded := model.ED2KShareItem{ID: excludedHash, Name: "waiting.mkv", Status: "excluded",
		Link: "ed2k://|file|waiting.mkv|128|" + excludedHash + "|/"}
	waiting := ed2kShareItemState{File: ed2kShareFileState{
		Stage: ed2kShareFileWaiting, Directory: ed2kShareDirectoryState{CID: "102", Name: "等待文件", Attempted: true},
	}}
	if err := writeED2KSharePrivate(&excluded.Private, waiting); err != nil {
		t.Fatal(err)
	}
	neverSubmitted := model.ED2KShareItem{ID: "cccccccccccccccccccccccccccccccc", Name: "queued.mkv", Status: "excluded"}
	svc, client, id := setupED2KShareCleanup(t, excluded, neverSubmitted)
	reads := 0
	svc.cloud = &ed2kSTRMTaskStub{t: t, read: func(_ string, hash string) (p115.ED2KTaskObservation, error) {
		if hash != excludedHash {
			t.Fatalf("清理检查了不相关的离线任务：%q", hash)
		}
		reads++
		state := "downloading"
		if reads > 1 {
			state = "failed"
		}
		return p115.ED2KTaskObservation{Present: true, Hash: hash, TargetCID: "102", State: state}, nil
	}}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if reads != 1 || client.deletes != 0 || state.RecycleAttempted || batch.Finished || batch.Status != "publishing" || !batch.NextRunAt.After(time.Now()) {
		t.Fatalf("离线任务仍运行时未保留当前批次：状态 %q，检查次数 %d，回收次数 %d", batch.Status, reads, client.deletes)
	}
	batch.NextRunAt = time.Now()
	var value ed2kShareItemState
	if err := readED2KSharePrivate(batch.Items[1].Private, &value); err != nil {
		t.Fatal(err)
	}
	value.Next = time.Time{}
	if err := writeED2KSharePrivate(&batch.Items[1].Private, value); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, _ = readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if reads != 2 || client.deletes != 1 || batch.Status != "completed" || !batch.Finished {
		t.Fatalf("已排除的离线任务结束后未完成清理：状态 %q，检查次数 %d，回收次数 %d", batch.Status, reads, client.deletes)
	}
}

func setupFlatED2KShareCleanup(t *testing.T, excludedStage string) (*ED2KShareService, *ed2kShareCleanupDrive, string) {
	t.Helper()
	ctx := context.Background()
	var items []model.ED2KShareItem
	if excludedStage != "" {
		const hash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		excluded := model.ED2KShareItem{ID: hash, Name: "waiting.mkv", Size: 128, Status: "excluded",
			Link: "ed2k://|file|waiting.mkv|128|" + hash + "|/"}
		items = append(items, excluded)
	}
	svc, client, id := setupED2KShareCleanup(t, items...)
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	state.Layout = ed2kShareFlatLayout
	state.Root.Name = ed2kShareRootName(id)
	client.root.Name = state.Root.Name
	state.Publish.Flat = true
	ready := &batch.Items[0]
	var readyState ed2kShareItemState
	if err := readED2KSharePrivate(ready.Private, &readyState); err != nil {
		t.Fatal(err)
	}
	client.drive[state.Root.CID] = []p115.ShareFile{readyState.File.File}
	readyState.File.Directory = state.Root
	if excludedStage != "" {
		state.StagingParentCID = "0"
		state.Staging = ed2kShareDirectoryState{CID: "102", Name: ed2kShareStagingName(id), Attempted: true}
		readyState.File.Directory = state.Staging
		excludedState := ed2kShareItemState{File: ed2kShareFileState{Stage: excludedStage, Directory: state.Staging}}
		if err := writeED2KSharePrivate(&batch.Items[1].Private, excludedState); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeED2KSharePrivate(&ready.Private, readyState); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	account, err := svc.accounts.CloudDownloadPrimary(batch.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	drive := svc.drive.(*ed2kSTRMClientStub)
	drive.directory = func(cid, cookie string) (p115.DriveDirectory, error) {
		if cookie != account.Cookie {
			t.Fatal("目录核验使用了其他账号")
		}
		switch cid {
		case state.Root.CID:
			return client.root, nil
		case state.Staging.CID:
			return p115.DriveDirectory{CID: cid, Name: state.Staging.Name, ParentCID: state.StagingParentCID}, nil
		default:
			t.Fatalf("核验了本批之外的目录 %q", cid)
			return p115.DriveDirectory{}, nil
		}
	}
	client.recycle = func(ctx context.Context, cid, cookie string) error {
		if cookie != account.Cookie {
			t.Fatal("目录回收使用了其他账号")
		}
		_, checkpoint := readED2KShareCleanupBatch(t, ctx, svc.store, id)
		switch cid {
		case state.Root.CID:
			if !checkpoint.RecycleAttempted || checkpoint.RootRecycled || checkpoint.StagingRecycleAttempted {
				t.Fatal("先确认本批根目录回收意图")
			}
		case state.Staging.CID:
			if !checkpoint.RootRecycled || !checkpoint.StagingRecycleAttempted {
				t.Fatal("根目录须先确认回收，再记录暂存目录回收意图")
			}
		default:
			t.Fatalf("尝试回收本批之外的目录 %q", cid)
		}
		return nil
	}
	return svc, client, id
}

func TestED2KShareCleanupFlatSingleOnlyRecyclesRoot(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupFlatED2KShareCleanup(t, "")
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if !batch.Finished || batch.Status != "completed" || !state.RootRecycled || state.StagingRecycleAttempted ||
		client.deletes != 1 || client.cleanupRootReads != 1 {
		t.Fatalf("单条平铺任务没有只回收根目录：状态 %q，目录读取 %d，回收 %d", batch.Status, client.cleanupRootReads, client.deletes)
	}
}

func TestED2KShareCleanupFlatRechecksRootAfterPublish(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupFlatED2KShareCleanup(t, "")
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	state.Publish.RecycleRootVerified = true
	account, err := svc.accounts.CloudDownloadPrimary(batch.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	cid := state.Root.CID
	client.drive[cid] = append(client.drive[cid], p115.ShareFile{ID: "777", Name: "其他文件.mkv", Size: 128, SHA1: ed2kSTRMTestSHA1})
	if err := svc.cleanupED2KShare(ctx, ctx, &batch, &state, account, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	batch, state = readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "attention" || client.cleanupRootReads != 1 || client.deletes != 0 || state.RootRecycled {
		t.Fatalf("发布后目录有新增条目时必须保留：状态 %q，目录读取 %d，回收 %d", batch.Status, client.cleanupRootReads, client.deletes)
	}
}

func TestED2KShareCleanupFlatRecyclesRootWhileExcludedDownloadFinishes(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupFlatED2KShareCleanup(t, ed2kShareFileWaiting)
	terminal := false
	svc.cloud = &ed2kSTRMTaskStub{t: t, read: func(_ string, hash string) (p115.ED2KTaskObservation, error) {
		if hash != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
			t.Fatalf("误查其他离线任务：%q", hash)
		}
		task := p115.ED2KTaskObservation{Present: true, Hash: hash, TargetCID: "102", State: "downloading"}
		if terminal {
			task.State, task.TargetCID, task.ResultID = "completed", "", "102"
		}
		return task, nil
	}}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if !state.RootRecycled || state.StagingRecycleAttempted || batch.Status != "publishing" || batch.Finished ||
		client.deletes != 1 || client.cleanupRootReads != 1 {
		t.Fatalf("排除项仍下载时应仅回收分享目录：状态 %q，目录读取 %d，回收 %d", batch.Status, client.cleanupRootReads, client.deletes)
	}
	batch.NextRunAt = time.Now()
	var value ed2kShareItemState
	if err := readED2KSharePrivate(batch.Items[1].Private, &value); err != nil {
		t.Fatal(err)
	}
	value.Next = time.Time{}
	if err := writeED2KSharePrivate(&batch.Items[1].Private, value); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	terminal = true
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state = readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "publishing" || client.deletes != 1 || client.cleanupRootReads != 2 {
		t.Fatalf("目录结果回执先到达时应继续等文件落盘：状态 %q，回收 %d", batch.Status, client.deletes)
	}
	client.drive[state.Staging.CID] = []p115.ShareFile{{ID: "302", Name: "waiting.mkv", Size: 128, SHA1: ed2kSTRMTestSHA1}}
	batch.NextRunAt = time.Now()
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state = readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if !batch.Finished || batch.Status != "completed" || !state.RootRecycled ||
		client.deletes != 2 || client.cleanupRootReads != 3 {
		t.Fatalf("重调度后应仅核对及回收暂存目录：状态 %q，目录读取 %d，回收 %d", batch.Status, client.cleanupRootReads, client.deletes)
	}
}

func TestED2KShareCleanupFlatRejectsUnknownStagingContent(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupFlatED2KShareCleanup(t, ed2kShareFileFailed)
	_, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	client.drive[state.Staging.CID] = []p115.ShareFile{{ID: "103", Name: "waiting.mkv", Size: 128, SHA1: ed2kSTRMTestSHA1}}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "attention" || !state.RootRecycled || state.StagingRecycleAttempted ||
		batch.ShareURL != state.Publish.URL() || client.deletes != 1 {
		t.Fatalf("应保留混有未知条目的暂存目录和原分享：状态 %q，回收 %d", batch.Status, client.deletes)
	}
}

func TestED2KShareCleanupFlatKeepsUncertainStagingReceipt(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupFlatED2KShareCleanup(t, ed2kShareFileFailed)
	_, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	recycle := client.recycle
	client.recycle = func(ctx context.Context, cid, cookie string) error {
		if err := recycle(ctx, cid, cookie); err != nil {
			return err
		}
		if cid == state.Staging.CID {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	if _, err := svc.advanceED2KShareWork(ctx); err != nil {
		t.Fatal(err)
	}
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if batch.Status != "attention" || batch.Stage != "cleanup-uncertain" || !state.RootRecycled ||
		!state.StagingRecycleAttempted || client.deletes != 2 {
		t.Fatalf("暂存目录回执丢失时应保留两步状态：状态 %q，回收 %d", batch.Status, client.deletes)
	}
	if _, err := svc.Retry(ctx, id, batch.Revision); !errors.Is(err, ErrED2KShareConflict) {
		t.Fatalf("未知回收结果不应重复发送：%v", err)
	}
}
