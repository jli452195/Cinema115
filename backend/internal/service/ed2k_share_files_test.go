package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/strm"
)

func TestED2KShareLegacyFileDirectoryName(t *testing.T) {
	claim := strm.ED2K{Name: strings.Repeat("剧", 80) + ".mkv", Hash: strings.Repeat("a", 32)}
	legacy := p115.DriveDirectory{CID: "23", ParentCID: "17", Name: strings.Repeat("剧", 48) + " - " + claim.Hash}
	if err := verifyED2KShareDirectory(legacy, "23", "17", ed2kShareFileDirectoryName(claim)); err != nil {
		t.Fatal("旧任务重启后应能核验原目录", err)
	}
	claim.Name = strings.Repeat("𠮷", 80) + ".mp4"
	if got := ed2kShareFileDirectoryName(claim); len(got) > 255 || got != strings.Repeat("𠮷", 48)+" - "+claim.Hash {
		t.Fatal(got)
	}
	for stem, want := range map[string]string{
		"CON": "_CON", "lpt0.en": "_lpt0.en", "com9": "_com9",
		"CONIN$": "CONIN$", "conout$.en": "conout$.en", "COM¹": "COM¹", "lpt³": "lpt³", "CON .en": "CON .en",
	} {
		claim.Name = stem + ".mkv"
		if got := ed2kShareFileDirectoryName(claim); got != want+" - "+claim.Hash {
			t.Fatalf("旧目录保留名规则发生变化，输入 %q，结果 %q", stem, got)
		}
	}
}

func TestED2KShareDirectoryReadsRetainRateLimitDeferral(t *testing.T) {
	until := time.Now().Add(time.Minute)
	for _, cid := range []string{"", "21"} {
		drive := &ed2kSTRMClientStub{t: t}
		deferred := &p115.CloudRequestDeferredError{RetryAt: until}
		drive.listing = func(string, string) (p115.DriveDirectory, []p115.ShareFile, error) {
			return p115.DriveDirectory{}, nil, deferred
		}
		drive.directory = func(string, string) (p115.DriveDirectory, error) {
			return p115.DriveDirectory{}, deferred
		}
		state := ed2kShareDirectoryState{CID: cid}
		unexpected := func() error { t.Fatal("延后目录读取不得执行写入或保存意图"); return nil }
		err := advanceED2KShareDirectory(context.Background(), drive, P115Account{}, "0", "工作目录", &state, unexpected, unexpected)
		if !errors.Is(err, errED2KShareFilePending) || !p115.CloudRequestRetryAt(err).Equal(until) {
			t.Fatalf("目录读取应沿用限速截止时间：%v", err)
		}
	}
}

func TestED2KShareDirectoryReconcilesLostReceipt(t *testing.T) {
	const name = "Cinema115-ED2K分享-示例"
	ctx := context.Background()
	state, persisted := ed2kShareDirectoryState{}, ed2kShareDirectoryState{}
	created := 0
	drive := &ed2kSTRMClientStub{t: t}
	drive.listing = func(cid, _ string) (p115.DriveDirectory, []p115.ShareFile, error) {
		if cid == "0" {
			dir := p115.DriveDirectory{CID: "0"}
			if created == 0 {
				return dir, nil, nil
			}
			return dir, []p115.ShareFile{{ID: "99", Name: name, Directory: true}}, nil
		}
		return p115.DriveDirectory{CID: "99", ParentCID: "0", Name: name}, nil, nil
	}
	drive.create = func(parent, dirname, cookie string) (string, error) {
		created++
		if !persisted.Attempted || parent != "0" || dirname != name || cookie != "UID=123_A" {
			t.Fatal("建目录请求未固定目录和凭据，或意图尚未保存")
		}
		return "", io.EOF
	}
	account := P115Account{Cookie: "UID=123_A"}
	beforeWrite := func() error { return nil }
	save := func() error { persisted = state; return nil }
	if err := advanceED2KShareDirectory(ctx, drive, account, "0", name, &state, beforeWrite, save); !errors.Is(err, errED2KShareFilePending) {
		t.Fatalf("丢失回执未进入核对阶段: %v", err)
	}
	state = persisted
	if err := advanceED2KShareDirectory(ctx, drive, account, "0", name, &state, beforeWrite, save); err != nil {
		t.Fatal(err)
	}
	if created != 1 || persisted.CID != "99" || persisted.Name != name {
		t.Fatalf("建目录次数=%d，保存状态=%+v", created, persisted)
	}
}

func TestED2KShareFileNeverReliesOnOrDeletesUnrelatedOfflineTask(t *testing.T) {
	for _, older := range []bool{false, true} {
		name := "提交回执未知时从独立子目录恢复"
		if older {
			name = "已有离线任务时禁止提交和删除"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			accounts, config := cloudWorkflowAccounts(t)
			account, err := accounts.CloudDownloadPrimary(config.AccountID)
			if err != nil {
				t.Fatal(err)
			}
			claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
			directory := ed2kShareDirectoryState{CID: "21", Name: ed2kShareFileDirectoryName(claim)}
			state := ed2kShareFileState{Directory: directory}
			if !older {
				state.Directory = ed2kShareDirectoryState{}
			}
			persisted := state
			creates, directoryReads, submits := 0, 0, 0
			coordinator := &CloudDownloadCoordinator{}
			video := p115.ShareFile{ID: "24", Name: claim.Name, Size: claim.Size, SHA1: ed2kSTRMTestSHA1, PickCode: "pickcode"}
			drive := &ed2kSTRMClientStub{t: t}
			drive.create = func(parent, name, cookie string) (string, error) {
				creates++
				if !persisted.Directory.Attempted || parent != "20" || name != directory.Name || cookie != account.Cookie {
					t.Fatal("创建成员目录前应保存意图并固定目标和凭据")
				}
				release, err := coordinator.Acquire(ctx, p115.CookieUserID(account.Cookie), "ed2k", claim.Hash)
				if release != nil {
					release()
				}
				if !errors.Is(err, ErrCloudTaskBusy) {
					t.Fatalf("创建成员目录时应持有本次资源锁: %v", err)
				}
				return directory.CID, nil
			}
			drive.listing = func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
				if cookie != account.Cookie {
					t.Fatal("目录核对使用了其他凭据")
				}
				if cid == "20" {
					return p115.DriveDirectory{CID: cid}, nil, nil
				}
				if cid == directory.CID {
					directoryReads++
					dir := p115.DriveDirectory{CID: cid, ParentCID: "20", Name: directory.Name}
					if submits == 0 {
						return dir, nil, nil
					}
					return dir, []p115.ShareFile{{ID: "23", Name: "115 离线结果", Directory: true}}, nil
				}
				return p115.DriveDirectory{CID: "23", ParentCID: directory.CID, Name: "115 离线结果"}, []p115.ShareFile{video}, nil
			}
			drive.info = func(pickCode, cookie string) (*p115.DownloadInfo, error) {
				if pickCode != video.PickCode || cookie != account.Cookie {
					t.Fatal("视频核对使用了其他文件或凭据")
				}
				return &p115.DownloadInfo{FileID: video.ID, Name: video.Name, Size: video.Size, SHA1: video.SHA1}, nil
			}
			cloud := &ed2kSTRMTaskStub{t: t, read: func(cookie, hash string) (p115.ED2KTaskObservation, error) {
				if cookie != account.Cookie || hash != claim.Hash {
					t.Fatal("离线核对使用了其他任务或凭据")
				}
				if older {
					return p115.ED2KTaskObservation{Present: true, Hash: hash, ResultID: "98", State: "completed"}, nil
				}
				if submits == 0 {
					return p115.ED2KTaskObservation{}, nil
				}
				return p115.ED2KTaskObservation{Present: true, Hash: hash, ResultID: "23", State: "completed"}, nil
			}}
			client := &cloudWorkflowStub{add: func(_ context.Context, cookie, link, cid string) (json.RawMessage, error) {
				submits++
				if persisted.Stage != ed2kShareFileSubmitPending || cookie != account.Cookie || link != ed2kSTRMTestLink(claim.Name, claim.Hash, claim.Size) || cid != directory.CID {
					t.Fatal("提交请求未固定凭据、资源和目标目录，或提交意图尚未保存")
				}
				if creates != 1 || directoryReads != 1 || persisted.Directory.CID != directory.CID {
					t.Fatalf("首次离线前应仅创建并核验成员目录一次: 创建=%d，核验=%d", creates, directoryReads)
				}
				return nil, io.EOF
			}}
			downloads := &CloudDownloadService{Accounts: accounts, Client: client, Coordinator: coordinator}
			beforeWrite := func() error { return nil }
			save := func() error { persisted = state; return nil }
			err = advanceED2KShareFile(ctx, drive, cloud, downloads, account, "20", claim, &state, beforeWrite, save)
			if older {
				if !errors.Is(err, ErrGenerationInput) || creates != 0 || directoryReads != 1 || submits != 0 || persisted.Stage != "" {
					t.Fatalf("旧离线任务未挡住提交: 创建=%d，核验=%d，提交=%d，状态=%+v，错误=%v", creates, directoryReads, submits, persisted, err)
				}
				return
			}
			if !errors.Is(err, errED2KShareFilePending) || persisted.Stage != ed2kShareFileSubmitPending {
				t.Fatalf("离线回执丢失后未进入核对阶段: %+v, %v", persisted, err)
			}
			state = persisted
			if err := advanceED2KShareFile(ctx, drive, cloud, downloads, account, "20", claim, &state, beforeWrite, save); err != nil {
				t.Fatal(err)
			}
			if submits != 1 || persisted.Stage != ed2kShareFileReady || persisted.ResultID != "23" || persisted.File.ID != video.ID || persisted.File.SHA1 != video.SHA1 || persisted.File.PickCode != "" {
				t.Fatalf("落盘核对未完成或重复提交: 提交次数=%d，状态=%+v", submits, persisted)
			}
		})
	}
}

func TestED2KShareRetryReconcilesFailedTaskRemovalBeforeSubmitting(t *testing.T) {
	ctx := context.Background()
	accounts, config := cloudWorkflowAccounts(t)
	account, err := accounts.CloudDownloadPrimary(config.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
	directory := ed2kShareDirectoryState{CID: "21", Name: ed2kShareFileDirectoryName(claim)}
	state := ed2kShareFileState{Directory: directory, Stage: ed2kShareFileWaiting}
	persisted := state
	observation := p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, TargetCID: directory.CID, State: "failed"}
	cloud := &ed2kSTRMTaskStub{t: t, read: func(cookie, hash string) (p115.ED2KTaskObservation, error) {
		if cookie != account.Cookie || hash != claim.Hash {
			t.Fatal("使用了其他凭据或资源查询失败记录")
		}
		return observation, nil
	}}
	drive := &ed2kSTRMClientStub{t: t, listing: func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
		if cid != directory.CID || cookie != account.Cookie {
			t.Fatal("核对了其他离线目录")
		}
		return p115.DriveDirectory{CID: cid, ParentCID: "20", Name: directory.Name}, nil, nil
	}}
	removals, submits := 0, 0
	client := &cloudWorkflowStub{
		remove: func(_ context.Context, cookie, hash string) error {
			removals++
			if persisted.Stage != ed2kShareFileRemovePending || cookie != account.Cookie || hash != claim.Hash {
				t.Fatal("尚未记录移除意图，或准备删除其他账号或资源的任务")
			}
			return io.EOF
		},
		add: func(_ context.Context, cookie, link, cid string) (json.RawMessage, error) {
			submits++
			if observation.Present || persisted.Stage != ed2kShareFileSubmitPending || cookie != account.Cookie || cid != directory.CID || link != ed2kSTRMTestLink(claim.Name, claim.Hash, claim.Size) {
				t.Fatal("提交前没有核对移除结果、保存意图或确认原目标")
			}
			return nil, nil
		},
	}
	downloads := &CloudDownloadService{Accounts: accounts, Client: client, Coordinator: &CloudDownloadCoordinator{}}
	beforeWrite := func() error { return nil }
	save := func() error {
		persisted = state
		return nil
	}
	advance := func() error {
		return advanceED2KShareFile(ctx, drive, cloud, downloads, account, "20", claim, &state, beforeWrite, save)
	}
	if err := advance(); !errors.Is(err, errED2KCloudFailed) || persisted.Stage != ed2kShareFileFailed || removals != 0 || submits != 0 {
		t.Fatalf("仅观察到本批失败任务时不应写入: 状态=%+v，错误=%v", persisted, err)
	}
	state.Stage = ed2kShareFileRetry
	persisted = state
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || persisted.Stage != ed2kShareFileRemovePending || removals != 1 || submits != 0 {
		t.Fatalf("用户重试时应只移除失败记录: 移除=%d，提交=%d，状态=%+v，错误=%v", removals, submits, persisted, err)
	}
	state = persisted
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || removals != 1 || submits != 0 {
		t.Fatalf("移除回执未知时不应重复写入: 移除=%d，提交=%d，错误=%v", removals, submits, err)
	}
	observation = p115.ED2KTaskObservation{}
	if err := advance(); !errors.Is(err, errED2KShareFilePending) || persisted.Stage != ed2kShareFileWaiting || removals != 1 || submits != 1 {
		t.Fatalf("明确移除后应重新提交一次: 移除=%d，提交=%d，状态=%+v，错误=%v", removals, submits, persisted, err)
	}
}

func TestED2KShareRetryRequiresKnownSubmissionAndOwnedTerminalTask(t *testing.T) {
	for _, tc := range []struct {
		name, stage, targetCID, status string
	}{
		{"未知的原提交回执", ed2kShareFileSubmitPending, "21", "failed"},
		{"原记录没有 CID", ed2kShareFileWaiting, "", "failed"},
		{"复核时缺少 CID", ed2kShareFileRetry, "", "failed"},
		{"复核时属于其他目录", ed2kShareFileRetry, "22", "failed"},
		{"复核时任务仍在进行", ed2kShareFileRetry, "21", "downloading"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts, config := cloudWorkflowAccounts(t)
			account, err := accounts.CloudDownloadPrimary(config.AccountID)
			if err != nil {
				t.Fatal(err)
			}
			claim := strm.ED2K{Hash: ed2kSTRMTestHash, Name: "影片.mkv", Size: ed2kSTRMTestSize}
			directory := ed2kShareDirectoryState{CID: "21", Name: ed2kShareFileDirectoryName(claim)}
			state := ed2kShareFileState{Directory: directory, Stage: tc.stage}
			cloud := &ed2kSTRMTaskStub{t: t, read: func(_, _ string) (p115.ED2KTaskObservation, error) {
				return p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, TargetCID: tc.targetCID, State: tc.status}, nil
			}}
			drive := &ed2kSTRMClientStub{t: t, listing: func(cid, _ string) (p115.DriveDirectory, []p115.ShareFile, error) {
				return p115.DriveDirectory{CID: cid, ParentCID: "20", Name: directory.Name}, nil, nil
			}}
			downloads := &CloudDownloadService{Accounts: accounts, Client: &cloudWorkflowStub{}, Coordinator: &CloudDownloadCoordinator{}}
			beforeWrite := func() error {
				t.Fatal("此阶段不允许写入网盘")
				return nil
			}
			save := func() error {
				t.Fatal("不可重试的任务不能推进到删除或提交阶段")
				return nil
			}
			err = advanceED2KShareFile(context.Background(), drive, cloud, downloads, account, "20", claim, &state, beforeWrite, save)
			if !errors.Is(err, ErrGenerationInput) || state.Stage != tc.stage {
				t.Fatalf("原阶段未保留: 状态=%+v，错误=%v", state, err)
			}
		})
	}
}
