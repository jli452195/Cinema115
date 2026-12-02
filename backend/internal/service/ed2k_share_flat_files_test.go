package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

func TestFlatED2KShareFileChecksTaskBeforeCreatingSharedTarget(t *testing.T) {
	ctx := context.Background()
	accounts, config := cloudWorkflowAccounts(t)
	account, err := accounts.CloudDownloadPrimary(config.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
	const name = "Cinema115-ED2K分享-示例"
	const cid = "20"
	batch := model.ED2KShareBatch{}
	file, persisted := ed2kShareFileState{}, ed2kShareFileState{}
	var snapshot *p115.SharePage
	observation := p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, TargetCID: "19", State: "downloading"}
	drive := &ed2kSTRMClientStub{t: t, listing: func(got, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
		if got != cid || cookie != account.Cookie {
			t.Fatal("离线文件目录不是本批共享目录")
		}
		var files []p115.ShareFile
		if observation.State == "completed" {
			files = []p115.ShareFile{{ID: "24", Name: claim.Name, Size: claim.Size, SHA1: ed2kSTRMTestSHA1, PickCode: "不保存此字段"}}
		}
		return p115.DriveDirectory{CID: cid, ParentCID: "0", Name: name}, files, nil
	}}
	cloud := &ed2kSTRMTaskStub{t: t, read: func(cookie, hash string) (p115.ED2KTaskObservation, error) {
		if cookie != account.Cookie || hash != claim.Hash {
			t.Fatal("未核对本主账号下的精确哈希")
		}
		return observation, nil
	}}
	var submits, targets int
	coordinator := &CloudDownloadCoordinator{}
	client := &cloudWorkflowStub{add: func(_ context.Context, cookie, raw, targetCID string) (json.RawMessage, error) {
		submits++
		if cookie != account.Cookie || raw != ed2kSTRMTestLink(claim.Name, claim.Hash, claim.Size) || targetCID != cid ||
			persisted.Directory.CID != cid || persisted.Stage != ed2kShareFileSubmitPending {
			t.Fatal("共享目标和提交意图未在发送前保存")
		}
		return nil, io.EOF
	}}
	svc := &ED2KShareService{drive: drive, cloud: cloud, downloads: &CloudDownloadService{Accounts: accounts, Client: client, Coordinator: coordinator}}
	target := func() (string, error) {
		targets++
		release, err := coordinator.Acquire(ctx, p115.CookieUserID(account.Cookie), "ed2k", claim.Hash)
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrCloudTaskBusy) || observation.Present || cloud.calls != 2 {
			t.Fatalf("确认无记录之后才可在同哈希资源锁内确定目标: %v", err)
		}
		return cid, nil
	}
	advance := func() error {
		return svc.advanceFlatED2KShareFile(ctx, &batch, account, "0", name, claim, &file, &snapshot, target,
			func() error { return nil }, func() error { persisted = file; return nil })
	}
	if err := advance(); !errors.Is(err, ErrGenerationInput) || targets != 0 || submits != 0 || snapshot != nil {
		t.Fatalf("无关的现存任务应在建目录前拦截: %v", err)
	}
	observation = p115.ED2KTaskObservation{}
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || persisted.Stage != ed2kShareFileSubmitPending {
		t.Fatalf("回执不明确时必须保留提交意图: %v, %+v", err, persisted)
	}
	file, snapshot = persisted, nil
	observation = p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, ResultID: "24", State: "completed"}
	if err := advance(); err != nil || submits != 1 || targets != 1 || persisted.Stage != ed2kShareFileReady ||
		persisted.ResultID != "24" || persisted.File.SHA1 != ed2kSTRMTestSHA1 || persisted.File.PickCode != "" {
		t.Fatalf("须直接认领本目录文件并保留原提交: %v, %+v", err, persisted)
	}
}

func TestFlatED2KShareFileConfirmsFailedTaskRemovalBeforeResubmitting(t *testing.T) {
	ctx := context.Background()
	accounts, config := cloudWorkflowAccounts(t)
	account, err := accounts.CloudDownloadPrimary(config.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
	const name = "Cinema115-ED2K分享-示例"
	const cid = "20"
	file := ed2kShareFileState{Directory: ed2kShareDirectoryState{CID: cid, Name: name, Attempted: true}, Stage: ed2kShareFileWaiting}
	persisted := file
	observation := p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, TargetCID: cid, State: "failed"}
	cloud := &ed2kSTRMTaskStub{t: t, read: func(string, string) (p115.ED2KTaskObservation, error) { return observation, nil }}
	drive := &ed2kSTRMClientStub{t: t, listing: func(string, string) (p115.DriveDirectory, []p115.ShareFile, error) {
		return p115.DriveDirectory{CID: cid, ParentCID: "0", Name: name}, nil, nil
	}}
	var submits, removals int
	deferred := &p115.CloudRequestDeferredError{RetryAt: time.Now().Add(time.Minute)}
	client := &cloudWorkflowStub{
		remove: func(_ context.Context, cookie, hash string) error {
			removals++
			if cookie != account.Cookie || hash != claim.Hash || persisted.Stage != ed2kShareFileRemovePending || persisted.Directory.CID != cid {
				t.Fatal("未保存本批精确失败任务的移除意图")
			}
			if removals == 1 {
				return deferred
			}
			return io.EOF
		},
		add: func(_ context.Context, cookie, raw, targetCID string) (json.RawMessage, error) {
			submits++
			if observation.Present || cookie != account.Cookie || raw != ed2kSTRMTestLink(claim.Name, claim.Hash, claim.Size) ||
				targetCID != cid || persisted.Stage != ed2kShareFileSubmitPending {
				t.Fatal("必须确认原记录已消失，且复用原批共享目标")
			}
			return nil, nil
		},
	}
	svc := &ED2KShareService{drive: drive, cloud: cloud, downloads: &CloudDownloadService{Accounts: accounts, Client: client, Coordinator: &CloudDownloadCoordinator{}}}
	var snapshot *p115.SharePage
	advance := func() error {
		return svc.advanceFlatED2KShareFile(ctx, &model.ED2KShareBatch{}, account, "0", name, claim, &file, &snapshot,
			func() (string, error) { t.Fatal("已有批次目标不得新建"); return "", nil },
			func() error { return nil }, func() error { persisted = file; return nil })
	}
	if err := advance(); !errors.Is(err, errED2KCloudFailed) || persisted.Stage != ed2kShareFileFailed || removals != 0 {
		t.Fatalf("本批失败记录第一次发现时仅保存状态: %v, %+v", err, persisted)
	}
	file.Stage = ed2kShareFileRetry
	if err := advance(); !errors.Is(err, deferred) || persisted.Stage != ed2kShareFileRetry {
		t.Fatalf("限速未发送须恢复重试状态: %v, %+v", err, persisted)
	}
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || persisted.Stage != ed2kShareFileRemovePending {
		t.Fatalf("不明确的移除回执须保留检查点: %v, %+v", err, persisted)
	}
	file = persisted
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || removals != 2 || submits != 0 {
		t.Fatalf("尚能看到旧记录时禁止再次移除或提交: %v", err)
	}
	observation = p115.ED2KTaskObservation{}
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || submits != 1 || persisted.Stage != ed2kShareFileWaiting {
		t.Fatalf("记录消失后在原批次目录重提: %v, %+v", err, persisted)
	}
}

func TestFlatED2KShareFileBlocksExistingSameNameBeforeSubmitting(t *testing.T) {
	accounts, config := cloudWorkflowAccounts(t)
	account, err := accounts.CloudDownloadPrimary(config.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
	const name = "Cinema115-ED2K分享-示例"
	const cid = "20"
	file := ed2kShareFileState{Directory: ed2kShareDirectoryState{CID: cid, Name: name, Attempted: true}}
	var snapshot *p115.SharePage
	drive := &ed2kSTRMClientStub{t: t, listing: func(string, string) (p115.DriveDirectory, []p115.ShareFile, error) {
		return p115.DriveDirectory{CID: cid, ParentCID: "0", Name: name},
			[]p115.ShareFile{{ID: "24", Name: "影片.MKV", Size: claim.Size + 1, SHA1: ed2kSTRMTestSHA1}}, nil
	}}
	cloud := &ed2kSTRMTaskStub{t: t, read: func(string, string) (p115.ED2KTaskObservation, error) {
		return p115.ED2KTaskObservation{}, nil
	}}
	unexpected := func() error {
		t.Fatal("目录已有同名条目时禁止记录提交意图或发送离线")
		return nil
	}
	svc := &ED2KShareService{drive: drive, cloud: cloud, downloads: &CloudDownloadService{Accounts: accounts, Coordinator: &CloudDownloadCoordinator{}}}
	err = svc.advanceFlatED2KShareFile(context.Background(), &model.ED2KShareBatch{}, account, "0", name, claim, &file, &snapshot,
		func() (string, error) { t.Fatal("已有批次目标不得新建"); return "", nil }, unexpected, unexpected)
	if !errors.Is(err, ErrGenerationInput) || file.Stage != "" || snapshot == nil {
		t.Fatalf("应从已核对的批次目录快照发现同名条目并拦截: %v, %+v", err, file)
	}
}

func TestReadFlatED2KShareResultChecksIdentityAndReusesSnapshot(t *testing.T) {
	ctx := context.Background()
	account := P115Account{Cookie: "UID=123_A"}
	parentCID := "19"
	directory := ed2kShareDirectoryState{CID: "20", Name: "批次暂存"}
	claim := strm.ED2K{Name: "影片.mkv", Size: ed2kSTRMTestSize}
	video := p115.ShareFile{ID: "24", Name: claim.Name, Size: claim.Size, SHA1: ed2kSTRMTestSHA1}
	other := p115.ShareFile{ID: "25", Name: "另一部影片.mkv", Size: claim.Size, SHA1: ed2kSTRMTestSHA1}
	var snapshot *p115.SharePage
	drive := &ed2kSTRMClientStub{t: t, listing: func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
		if cid != directory.CID || cookie != account.Cookie {
			t.Fatal("读取了其他账号或目录")
		}
		return p115.DriveDirectory{CID: cid, ParentCID: parentCID, Name: directory.Name}, []p115.ShareFile{other, video}, nil
	}}
	read := func(resultID string) (p115.ShareFile, error) {
		return readFlatED2KShareResult(ctx, drive, account, "19", directory, claim, resultID, &snapshot)
	}
	for _, id := range []string{video.ID, directory.CID} {
		if actual, err := read(id); actual != video || err != nil {
			t.Fatalf("未从完整目录中核对文件: %+v, %v", actual, err)
		}
	}
	if len(drive.calls) != 1 {
		t.Fatalf("一轮应复用批次目录快照: %v", drive.calls)
	}
	if _, err := read(other.ID); !errors.Is(err, ErrGenerationInput) {
		t.Fatalf("结果编号对应其他文件时禁止按名称回退: %v", err)
	}
	if _, err := read("26"); !errors.Is(err, errED2KShareFilePending) {
		t.Fatalf("快照未看到新文件时等待下轮: %v", err)
	}
	snapshot.Offset = 1
	if _, err := read(video.ID); !errors.Is(err, ErrGenerationInput) {
		t.Fatalf("拒绝偏移不完整的快照: %v", err)
	}
	snapshot.Offset = 0
	other.Name = video.Name
	snapshot.Files[0] = other
	if _, err := read(directory.CID); !errors.Is(err, ErrGenerationInput) {
		t.Fatalf("拒绝目录结果下同名同大小的歧义: %v", err)
	}
	snapshot = nil
	parentCID = "18"
	if _, err := read(video.ID); !errors.Is(err, ErrGenerationInput) || snapshot != nil {
		t.Fatalf("目录归属不符不可形成缓存快照: %v", err)
	}
}
