package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func TestED2KShareRecycledOfflineRequiresExactPriorReceipt(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "cinema115.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const hash = "aab0a716d3a59b5bf8b08211324c06f1"
	const account, uid = "main", "123"
	part := ed2kShareItemState{File: ed2kShareFileState{
		Stage: ed2kShareFileReady, ResultID: "21",
		Directory: ed2kShareDirectoryState{CID: "21", Name: "old"},
		File:      p115.ShareFile{ID: "31", Name: "episode.mkv", Size: 128, SHA1: strings.Repeat("A", 40)},
	}}
	state := ed2kShareBatchState{
		Root:             ed2kShareDirectoryState{CID: "11", Name: "Cinema115-ED2K分享-old", Attempted: true},
		Publish:          ED2KSharePublishState{Attempted: true, Configured: true, Code: "old", Password: "ab12"},
		RecycleAttempted: true,
	}
	now := time.Now()
	owner := model.ED2KShareBatch{
		ID: "old", RequestID: "request-old", AccountID: account, UID: uid, AccountRevision: 1, Fingerprint: "old",
		Status: "completed", Stage: "completed", Finished: true, Written: 1, ShareURL: state.Publish.URL(),
		CreatedAt: now, UpdatedAt: now, NextRunAt: now,
		Items: []model.ED2KShareItem{{ID: hash, Name: part.File.File.Name, Status: "ready", Size: 128}},
	}
	if err := writeED2KSharePrivate(&owner.Private, state); err != nil {
		t.Fatal(err)
	}
	if err := writeED2KSharePrivate(&owner.Items[0].Private, part); err != nil {
		t.Fatal(err)
	}
	owner, _, err = db.CreateED2KShareBatch(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	svc := &ED2KShareService{store: db}
	current := model.ED2KShareBatch{ID: "new", AccountID: account, UID: uid}
	task := p115.ED2KTaskObservation{Present: true, Hash: hash, ResultID: "21", State: "completed"}
	check := func(t *testing.T, batch model.ED2KShareBatch, size int64, task p115.ED2KTaskObservation, want bool) {
		t.Helper()
		ok, err := svc.canReplaceRecycledED2KTask(ctx, batch, size, task)
		if err != nil || ok != want {
			t.Fatalf("旧离线回执核对结果 %t，期望 %t，错误 %v", ok, want, err)
		}
	}
	check(t, current, 128, task, true)
	check(t, current, 129, task, false)
	otherAccount := current
	otherAccount.AccountID = "other"
	check(t, otherAccount, 128, task, false)
	mismatch := task
	mismatch.TargetCID = "22"
	check(t, current, 128, mismatch, false)
	mismatch = task
	mismatch.ResultID = "22"
	check(t, current, 128, mismatch, false)
	mismatch = task
	mismatch.State = "downloading"
	check(t, current, 128, mismatch, false)
	state.RecycleAttempted = false
	if err := writeED2KSharePrivate(&owner.Private, state); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveED2KShareBatch(ctx, owner); err != nil {
		t.Fatal(err)
	}
	check(t, current, 128, task, false)
}

func TestED2KShareRetryConfirmsUpgradeWithoutReplayingRecycle(t *testing.T) {
	ctx := context.Background()
	svc, client, id := setupED2KShareCleanup(t)
	batch, state := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	batch.Status, batch.Stage, batch.ShareURL, batch.Written = "attention", "upgrade-uncertain", "", 0
	state.Layout, state.RecycleAttempted, state.Publish = ed2kShareFlatLayout, true, ED2KSharePublishState{}
	batch.Items[0].Status, batch.Items[0].Private = "queued", nil
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	checks := 0
	svc.drive = &ed2kSTRMClientStub{t: t, missing: func(cid, _ string) (bool, error) {
		checks++
		if cid != state.Root.CID {
			t.Fatalf("查询了其他目录 %q", cid)
		}
		return checks == 2, nil
	}}
	for i := 1; i <= 2; i++ {
		if _, err := svc.Retry(ctx, id, batch.Revision); err != nil {
			t.Fatal(err)
		}
		if advanced, err := svc.advanceED2KShareWork(ctx); err != nil || !advanced {
			t.Fatalf("无法推进只读核对：%t，%v", advanced, err)
		}
		batch, _ = readED2KShareCleanupBatch(t, ctx, svc.store, id)
		if i == 1 && batch.Stage != "upgrade-uncertain" {
			t.Fatalf("旧目录未确认移除时不应继续：%s", batch.Stage)
		}
	}
	_, saved := readED2KShareCleanupBatch(t, ctx, svc.store, id)
	if checks != 2 || client.deletes != 0 || batch.Stage != "prepare" || saved.Root.CID != "" || saved.RecycleAttempted {
		t.Fatalf("应仅核对原目录后继续：查询 %d，回收 %d，阶段 %s", checks, client.deletes, batch.Stage)
	}
}
