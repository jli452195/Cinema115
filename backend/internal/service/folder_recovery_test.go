package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func (f *folderMonitorClientFake) MoveEntriesBatch(ctx context.Context, ids []string, cid, cookie string) error {
	return f.MoveEntries(ctx, ids, cid, cookie)
}

func (f *folderMonitorClientFake) ReadDirectoryFiles(ctx context.Context, cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
	page, err := f.DriveFiles(ctx, cid, 0, cookie)
	if err != nil {
		return p115.DriveDirectory{}, nil, err
	}
	return p115.DriveDirectory{CID: cid}, page.Files, nil
}

func (f *folderMonitorClientFake) ProbeEmptyDirectory(ctx context.Context, id, cookie string) (p115.DriveDirectory, bool, error) {
	for parent, children := range f.drive {
		for _, child := range children {
			if child.Directory && child.ID == id {
				return p115.DriveDirectory{CID: id, ParentCID: parent, Name: child.Name}, len(f.drive[id]) == 0, nil
			}
		}
	}
	return p115.DriveDirectory{}, false, p115.ErrDriveFileMissing
}

func (f *folderMonitorClientFake) DirectoryMissing(_ context.Context, id, _ string) (bool, error) {
	_, ok := f.drive[id]
	return !ok, nil
}

func TestFolderMonitorBatchesMoves(t *testing.T) {
	svc, client, _, value := newMonitorScheduleTest(t)
	ctx := context.Background()
	client.drive["100"] = nil
	for i := range 1000 {
		client.drive["100"] = append(client.drive["100"], p115.ShareFile{ID: fmt.Sprint(1000 + i), Name: fmt.Sprintf("film%d.mkv", i), Size: 10})
	}
	if err := svc.ScanNow(ctx, value.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.runDue(ctx); err != nil {
		t.Fatal(err)
	}
	if len(client.moveCalls) != 20 || len(client.shareCalls) != 1 || len(client.shareCalls[0]) != 1000 {
		t.Fatal("千项搬运应分为 20 包并统一分享", len(client.moveCalls), len(client.shareCalls))
	}
	for _, ids := range client.moveCalls {
		if len(ids) != 50 {
			t.Fatal("批量搬运数量异常", len(ids))
		}
	}
}

type recoveryClient struct {
	*folderMonitorClientFake
	missing      bool
	missingErr   error
	lostCreate   bool
	beforeCreate func()
	beforeRead   func(string)
}

type creationCheckpointFailure struct {
	FolderMonitorStore
	failed bool
}

func (s *creationCheckpointFailure) SaveFolderMonitor(ctx context.Context, value model.FolderMonitor) error {
	if value.Stage == "moving" && !s.failed {
		s.failed = true
		return errors.New("simulated database failure after remote creation")
	}
	return s.FolderMonitorStore.SaveFolderMonitor(ctx, value)
}

func TestFolderCreationRecoversAfterCheckpointFailureAndRestart(t *testing.T) {
	svc, fake, _, value := newMonitorScheduleTest(t)
	ctx := context.Background()
	store := &creationCheckpointFailure{FolderMonitorStore: svc.Store}
	svc.Store = store
	if err := svc.ScanNow(ctx, value.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.runDue(ctx); err != nil {
		t.Fatal(err)
	}
	pending := loadMonitor(t, svc, value.ID)
	if pending.Stage != "creating" || !pending.BatchCreationPending || len(fake.createdNames) != 1 || len(fake.moveCalls) != 0 {
		t.Fatal("lost creation boundary")
	}
	restarted := NewFolderMonitorService(store.FolderMonitorStore, svc.Accounts, fake, svc.Root, nil)
	if err := restarted.runDue(ctx); err != nil {
		t.Fatal(err)
	}
	blocked := loadMonitor(t, restarted, value.ID)
	if blocked.Stage != "blocked" || len(fake.createdNames) != 1 || len(fake.deleted) != 0 {
		t.Fatal("创建结果不明时应留待人工核对")
	}
	ended, err := restarted.Recover(ctx, value.ID, blocked.LogTaskID)
	if err != nil || ended.Stage != "ended" || len(fake.deleted) != 1 {
		t.Fatal("核对后应回收本批空目录", err)
	}
}

func TestFolderRecoveryClaimRejectsConcurrentMutations(t *testing.T) {
	svc, client, value := failedRecoveryBatch(t)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	client.beforeRead = func(string) {
		if first {
			first = false
			close(entered)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { _, err := svc.Recover(context.Background(), value.ID, value.LogTaskID); done <- err }()
	<-entered
	_, recoverErr := svc.Recover(context.Background(), value.ID, value.LogTaskID)
	_, endErr := svc.EndBatch(context.Background(), value.ID, value.LogTaskID)
	triggerErr := svc.ScanNow(context.Background(), value.ID)
	close(release)
	err := <-done
	if err != nil || recoverErr == nil || endErr == nil || !errors.Is(triggerErr, ErrFolderMonitorBusy) {
		t.Fatal("claim failed", err, recoverErr, endErr, triggerErr)
	}
	if len(client.deleted) != 1 {
		t.Fatal("duplicate cleanup")
	}
}

func (c *recoveryClient) DirectoryMissing(context.Context, string, string) (bool, error) {
	return c.missing || len(c.deleted) != 0, c.missingErr
}
func (c *recoveryClient) CreateDirectory(ctx context.Context, parent, name, cookie string) (string, error) {
	if c.beforeCreate != nil {
		c.beforeCreate()
	}
	id, err := c.folderMonitorClientFake.CreateDirectory(ctx, parent, name, cookie)
	if c.lostCreate {
		return "", errors.New("response lost")
	}
	return id, err
}
func (c *recoveryClient) ProbeEmptyDirectory(ctx context.Context, id, cookie string) (p115.DriveDirectory, bool, error) {
	if c.beforeRead != nil {
		c.beforeRead(id)
	}
	if c.driveHook != nil {
		if err := c.driveHook(ctx, id, 0, cookie); err != nil {
			return p115.DriveDirectory{}, false, err
		}
	}
	return c.folderMonitorClientFake.ProbeEmptyDirectory(ctx, id, cookie)
}

func failedRecoveryBatch(t *testing.T) (*FolderMonitorService, *recoveryClient, model.FolderMonitor) {
	t.Helper()
	svc, fake, _, value := newMonitorScheduleTest(t)
	value.BatchDirectoryID, value.BatchDirectoryName, value.BatchParentCID = "900", "Cinema115-临时-owned", "0"
	value.Stage, value.LastError, value.LogTaskID = "blocked", "failed", "test-batch"
	fake.drive["0"] = []p115.ShareFile{{ID: "900", Name: value.BatchDirectoryName, Directory: true}}
	fake.drive["900"] = nil
	if err := svc.Store.SaveFolderMonitor(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	client := &recoveryClient{folderMonitorClientFake: fake}
	svc.Client = client
	return svc, client, value
}

func TestFolderRecoveryOnlyRecyclesEmptyOwnedDirectory(t *testing.T) {
	svc, client, value := failedRecoveryBatch(t)
	client.drive["0"] = append(client.drive["0"], p115.ShareFile{ID: "901", Name: "Cinema115-临时-unrelated", Directory: true})
	client.drive["901"] = nil
	reads := 0
	client.driveHook = func(_ context.Context, id string, _ int, _ string) error {
		reads++
		if id != "900" || reads != 1 {
			t.Fatal("已知目录只应按原编号探测一次", id, reads)
		}
		return nil
	}
	result, err := svc.Recover(context.Background(), value.ID, value.LogTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stage != "ended" || result.BatchDirectoryID != "" || len(result.EndedBatches) != 1 || !result.EndedBatches[0].Cleaned || result.RecoveryMessage == "" {
		t.Fatalf("bad recovery: %+v", result)
	}
	if len(client.deleted) != 1 || client.deleted[0] != "900" || len(client.drive["100"]) != 1 {
		t.Fatal("deleted unowned/source data")
	}
	if _, ok := client.drive["901"]; !ok {
		t.Fatal("swept by prefix")
	}
	if _, err := svc.Recover(context.Background(), value.ID, value.LogTaskID); err != nil || len(client.deleted) != 1 {
		t.Fatal("recovery was not idempotent", err)
	}
	if err := svc.Delete(context.Background(), value.ID); err != nil {
		t.Fatal("claim not released", err)
	}
}

func TestFolderRecoveryPreservesPartialMove(t *testing.T) {
	svc, client, value := failedRecoveryBatch(t)
	ctx := context.Background()
	value.Stage, value.BatchIDs, value.BatchMoveIndex = "moving", []string{"15", "11"}, 1
	if err := svc.Store.SaveFolderMonitor(ctx, value); err != nil {
		t.Fatal(err)
	}
	client.drive["900"] = []p115.ShareFile{{ID: "15", Name: "movie.mkv", Size: 10}}
	if _, err := svc.Recover(ctx, value.ID, value.LogTaskID); err == nil || len(client.deleted) != 0 {
		t.Fatal("未保留部分移动的目录", err)
	}
	if got := loadMonitor(t, svc, value.ID); got.Stage != "moving" || got.BatchMoveIndex != 1 || svc.ScanNow(ctx, value.ID) != nil {
		t.Fatal("非空目录核对后应能继续搬运", got.Stage, got.BatchMoveIndex)
	}
}

func TestFolderRecoveryPreservesNonemptyMovedAndUnknownDirectory(t *testing.T) {
	for _, scenario := range []string{"nonempty", "moved", "unknown", "account-cleared", "account-replaced", "stale", "running", "renamed"} {
		t.Run(scenario, func(t *testing.T) {
			svc, client, value := failedRecoveryBatch(t)
			taskID := value.LogTaskID
			switch scenario {
			case "nonempty":
				client.drive["900"] = []p115.ShareFile{{ID: "15", Name: "movie.mkv", Size: 10}}
			case "moved":
				client.drive["0"] = nil
			case "unknown":
				client.drive["0"] = nil
				client.missingErr = errors.New("timeout")
			case "account-cleared", "account-replaced":
				account, err := svc.Accounts.Primary(value.AccountID)
				if err != nil {
					t.Fatal(err)
				}
				cookie := ""
				if scenario == "account-replaced" {
					cookie = "UID=99_A; SEID=replacement"
				}
				if err := svc.Accounts.Update(account.ID, account.Revision, account.Name, &cookie); err != nil {
					t.Fatal(err)
				}
			case "stale":
				taskID = "old"
			case "running":
				svc.running[value.ID] = true
			case "renamed":
				client.drive["0"][0].Name = "other"
			}
			if _, err := svc.Recover(context.Background(), value.ID, taskID); err == nil {
				t.Fatal("unsafe recovery accepted")
			}
			if len(client.deleted) != 0 || loadMonitor(t, svc, value.ID).Stage == "ended" {
				t.Fatal("unsafe cleanup")
			}
		})
	}
}

func TestFolderRecoveryConfirmedMissingReleasesWithoutSuccess(t *testing.T) {
	svc, client, value := failedRecoveryBatch(t)
	client.drive["0"] = nil
	delete(client.drive, "900")
	client.missing = true
	result, err := svc.Recover(context.Background(), value.ID, value.LogTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stage != "ended" || len(client.deleted) != 0 || result.EndedBatches[0].Cleaned || !strings.Contains(result.RecoveryMessage, "不存在") {
		t.Fatalf("bad missing outcome: %+v", result)
	}
}

func TestFolderRecoveryAfterSameAccountLoginRefresh(t *testing.T) {
	svc, client, value := failedRecoveryBatch(t)
	account, err := svc.Accounts.Primary(value.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	cookie := "UID=42_B; SEID=refreshed"
	if err := svc.Accounts.Update(account.ID, account.Revision, "renamed", &cookie); err != nil {
		t.Fatal(err)
	}
	client.driveHook = func(_ context.Context, _ string, _ int, got string) error {
		if got != cookie {
			t.Fatal("recovery did not use refreshed credentials")
		}
		return nil
	}
	recovered, err := svc.Recover(context.Background(), value.ID, value.LogTaskID)
	if err != nil || recovered.Stage != "ended" || len(client.deleted) != 1 {
		t.Fatal("same-account refresh prevented recovery", recovered.Stage, err)
	}
}

func TestFolderCreationIntentSurvivesLostResponse(t *testing.T) {
	svc, fake, _, value := newMonitorScheduleTest(t)
	client := &recoveryClient{folderMonitorClientFake: fake, lostCreate: true}
	svc.Client = client
	client.beforeCreate = func() {
		v := loadMonitor(t, svc, value.ID)
		if v.Stage != "creating" || !v.BatchCreationPending || v.BatchDirectoryName == "" || v.AccountID != value.AccountID {
			t.Fatal("intent not durable before creation")
		}
	}
	if err := svc.ScanNow(context.Background(), value.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.runDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := loadMonitor(t, svc, value.ID)
	if result.Stage != "blocked" || len(client.createdNames) != 1 || len(client.deleted) != 0 || len(client.moveCalls) != 0 {
		t.Fatalf("lost response not recovered: %+v", result)
	}
	if err := svc.runDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(client.createdNames) != 1 {
		t.Fatal("created a second directory")
	}
}

func TestFolderCreationIntentDoesNotGuessAbsentOrAmbiguousDirectory(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "absent", true: "ambiguous"}[duplicate], func(t *testing.T) {
			svc, client, value := failedRecoveryBatch(t)
			value.BatchDirectoryID = ""
			value.BatchCreationPending = true
			value.Stage = "creating"
			value.LastError = ""
			value.TaskPending = true
			client.drive["0"] = nil
			if duplicate {
				client.drive["0"] = []p115.ShareFile{{ID: "901", Name: value.BatchDirectoryName, Directory: true}, {ID: "902", Name: value.BatchDirectoryName, Directory: true}}
			}
			if err := svc.Store.SaveFolderMonitor(context.Background(), value); err != nil {
				t.Fatal(err)
			}
			if err := svc.runDue(context.Background()); err != nil {
				t.Fatal(err)
			}
			result := loadMonitor(t, svc, value.ID)
			if result.Stage != "blocked" || !result.BatchCreationPending || len(client.deleted) != 0 || len(client.createdNames) != 0 {
				t.Fatalf("guessed uncertain creation: %+v", result)
			}
			if err := svc.ScanNow(context.Background(), value.ID); err == nil {
				t.Fatal("restarted uncertain creation")
			}
		})
	}
}

func TestFolderRecoveryRetiresLinkedTaskBeforeCleanup(t *testing.T) {
	svc, fake, generator, value := newMonitorScheduleTest(t)
	tasks := directorySharedTasks(t, svc, generator, value)
	ctx := context.Background()
	if err := svc.ScanNow(ctx, value.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.runDue(ctx); err != nil {
		t.Fatal(err)
	}
	value = loadMonitor(t, svc, value.ID)
	value.Stage, value.LastError = "blocked", "旧批次执行失败"
	value.BatchDirectoryID, value.BatchDirectoryName = "900", fake.createdNames[0]
	value.TaskPending = false
	if err := svc.Store.SaveFolderMonitor(ctx, value); err != nil {
		t.Fatal(err)
	}
	fake.drive[value.BatchDirectoryID] = nil
	task, err := tasks.Store.GetShareTask(ctx, value.GenerationTaskID)
	if err != nil {
		t.Fatal(err)
	}
	task.Status = "running"
	if err := tasks.Store.SaveShareTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Recover(ctx, value.ID, value.LogTaskID); err == nil {
		t.Fatal("cleaned while generation running")
	}
	if len(fake.deleted) != 0 {
		t.Fatal("deleted active batch")
	}
	task.Status = "failed"
	if err := tasks.Store.SaveShareTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	fake.drive["900"] = []p115.ShareFile{{ID: "41", Name: "已有.mkv"}}
	if _, err := svc.Recover(ctx, value.ID, value.LogTaskID); err == nil {
		t.Fatal("非空目录不能回收")
	}
	if current, err := tasks.Store.GetShareTask(ctx, task.ID); err != nil || current.Status != "failed" {
		t.Fatal("非空目录不应提前停用关联任务", err)
	}
	fake.drive["900"] = nil
	client := &recoveryClient{folderMonitorClientFake: fake}
	svc.Client = client
	client.beforeRead = func(id string) {
		if current, err := tasks.Store.GetShareTask(ctx, task.ID); err == nil && current.Status == "cancelled" {
			fake.drive[id] = []p115.ShareFile{{ID: "42", Name: "迟到.mkv"}}
		}
	}
	if _, err := svc.Recover(ctx, value.ID, value.LogTaskID); err == nil || len(fake.deleted) != 0 || len(fake.drive["900"]) != 1 {
		t.Fatal("停用批次后未在删除前核验迟到文件", err)
	}
	client.beforeRead, fake.drive["900"] = nil, nil
	if _, err := svc.Recover(ctx, value.ID, value.LogTaskID); err != nil {
		t.Fatal(err)
	}
	results, err := tasks.RetryTasks(ctx, []string{task.ID})
	if err != nil || results[0].Accepted {
		t.Fatal("retired task could retry", err)
	}
}
