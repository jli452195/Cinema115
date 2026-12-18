package service

import (
	"context"
	"fmt"
	"time"

	"strm115/backend/internal/model"
)

// 转移临时目录所有权，不改变主交付状态。共享批次目录由目录级统一清理接管；历史单任务目录沿用原清理队列。
func queueRelayCleanup(j *model.ED2KRelayJob) {
	a := j.Attempt
	if a.ExecutorKind != "pool" || a.TempDirCID == "" {
		return
	}
	if a.TempDirGroupID != "" {
		j.TempDirGroupID = a.TempDirGroupID
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待共享临时目录统一清理", 0
		return
	}
	a.TriedUIDs = nil
	j.Cleanup = append(j.Cleanup, a)
	j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
	j.Attempt.TempDirCID, j.Attempt.TempFileID, j.Attempt.TempPickCode = "", "", ""
}

// 脱组后共享目录自行清理，任务只保留历史单目录队列的调度状态。
func detachRelayDirectory(j *model.ED2KRelayJob) {
	if j.TempDirGroupID == "" && j.Attempt.TempDirGroupID == "" {
		queueRelayCleanup(j)
		return
	}
	j.TempDirGroupID = ""
	if len(j.Cleanup) == 0 {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "none", "", 0
	}
}

func (s *ED2KRelayService) cleanupAccount(j *model.ED2KRelayJob) (P115Account, bool) {
	if len(j.Cleanup) == 0 {
		return P115Account{}, false
	}
	a := j.Cleanup[0]
	account, ok := s.executor(a)
	validName := a.TempDirName == fmt.Sprintf("Cinema115-ed2k-relay-%s-%d", j.ID, a.AttemptSeq) || validShortRelayDirName(a.TempDirName)
	return account, ok && a.ExecutorKind == "pool" && a.ExecutorUID != j.PrimaryUID && a.AttemptSeq > 0 && validName && organizeID(a.TempDirCID) && a.TempDirCID != "0"
}

func scheduleRelayCleanup(j *model.ED2KRelayJob) {
	j.CleanupState, j.CleanupNextAt, j.CleanupMessage = "pending", 0, "等待重新核对清理"
}

// 只唤醒清理队列，绝不按交付状态调用业务重试。账号停用后也只能清理原凭据下已确认的目录。
func (m *MemberPlaybackService) RetryPoolCleanup(ctx context.Context, id string, revision *uint64) (retried, skipped int, err error) {
	s := m.relay
	if s == nil {
		return 0, 0, memberError("中转服务未就绪")
	}
	account, e := m.accounts.Get(id)
	if e != nil || !relayAdmin(account) {
		return 0, 0, memberError("仅管理员共享小号可重试清理")
	}
	if revision != nil && account.Revision != *revision {
		return 0, 0, ErrAccountChanged
	}
	primary, _ := m.accounts.Primary("")
	if account.UID == "" || account.Cookie == "" || accountUID(account.Cookie) != account.UID || primary.UID == account.UID {
		return 0, 0, memberError("共享小号身份无效")
	}
	jobs, skipped, e := s.store.RelayCleanupAttention(ctx, account.ID, account.UID)
	if e != nil {
		return 0, 0, e
	}
	for i := range jobs {
		j := &jobs[i]
		current, ok := s.cleanupAccount(j)
		if !ok || current.ID != account.ID || current.UID != account.UID || current.Revision != account.Revision || j.CleanupState != "attention" {
			skipped++
			continue
		}
		scheduleRelayCleanup(j)
		scheduled, err := s.store.ScheduleRelayCleanup(ctx, *j)
		if err != nil {
			return retried, skipped, err
		}
		if scheduled {
			retried++
		} else {
			skipped++
		}
	}
	dirRetried, dirErr := s.store.ScheduleRelayDirCleanup(ctx, account.ID, account.UID, "等待重新核对清理")
	if dirErr != nil {
		return retried, skipped, dirErr
	}
	retried += dirRetried
	if retried > 0 {
		s.notify()
	}
	return retried, skipped, nil
}

func (s *ED2KRelayService) cleanup(parent context.Context, j *model.ED2KRelayJob) error {
	if len(j.Cleanup) == 0 && j.TempDirGroupID != "" {
		d, err := s.store.GetED2KRelayDir(parent, j.TempDirGroupID)
		if err != nil {
			return err
		}
		if err := s.cleanupSharedDir(parent, &d); err != nil {
			return err
		}
		if updated, err := s.Get(parent, j.ID); err == nil {
			*j = updated
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()
	retry := func() error {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "attention", "清理未确认，将重新核对原账号和目录", time.Now().Add(time.Minute).UnixMilli()
		return s.saveCleanup(parent, j)
	}
	done := func() error {
		j.Cleanup = j.Cleanup[1:]
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
		if len(j.Cleanup) == 0 {
			j.CleanupState, j.CleanupMessage = "done", "临时目录清理完成"
		}
		return s.saveCleanup(parent, j)
	}
	account, ok := s.cleanupAccount(j)
	if !ok {
		return retry()
	}
	a := &j.Cleanup[0]
	release, err := s.coordinator.Acquire(ctx, account.UID, "ed2k", j.ED2KHash)
	if err != nil {
		return retry()
	}
	defer release()
	if a.DeletePending {
		// 移出根目录不能证明已删除，必须按原 CID 精查。
		missing, err := s.drive.DirectoryMissing(ctx, a.TempDirCID, account.Cookie)
		if err != nil {
			return retry()
		}
		if missing {
			return done()
		}
	}
	if a.TempFileID == "" {
		// 只有明确未受理且本次新建的空目录才能免去文件核验。
		if a.ResultID != "" || !a.FreshDirectory {
			return retry()
		}
		dir, files, err := s.drive.ReadDirectoryFiles(ctx, a.TempDirCID, account.Cookie)
		if err != nil || !relayDirectory(dir, *a) || len(files) != 0 {
			return retry()
		}
	} else if !validMaterialHash(a.ExpectedSHA1) {
		return retry()
	}
	if a.TempFileID != "" && !a.TaskRemoved {
		if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok {
			return retry()
		}
		task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, j.ED2KHash)
		if err != nil {
			return retry()
		}
		if task.Present {
			if a.TaskStrippedSpaces && (task.Size != j.Size || task.Name != relayOfflineName(j.Name, *a)) {
				return retry()
			}
			if task.Hash != j.ED2KHash || task.TargetCID != a.TempDirCID && !(task.TargetCID == "" && task.ResultID != "") || task.State != "completed" || task.ResultID != a.ResultID {
				return retry()
			}
			if _, ok := s.executor(*a); !ok {
				return retry()
			}
			if err := s.cloud.DeleteTaskKeepFiles(ctx, account.Cookie, j.ED2KHash); err != nil {
				return retry()
			}
		}
		a.TaskRemoved = true
	}
	a.DeletePending = true
	if err := s.saveCleanup(ctx, j); err != nil {
		return err
	}
	// 本地锁不能阻止外部客户端在删除任务期间移动目录或新增文件。
	if a.TempFileID != "" {
		if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok {
			return retry()
		}
	}
	if _, ok := s.executor(*a); !ok {
		return retry()
	}
	if err := s.drive.DeleteDirectory(ctx, a.TempDirCID, account.Cookie); err != nil {
		return retry()
	}
	return done()
}
