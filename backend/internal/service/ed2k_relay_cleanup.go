package service

import (
	"context"
	"fmt"
	"time"

	"strm115/backend/internal/model"
)

// 转移临时目录所有权，不改变主交付状态。空目录来自明确拒绝，不能删除同 Hash 的其他任务。
func queueRelayCleanup(j *model.ED2KRelayJob) {
	a := j.Attempt
	if a.ExecutorKind != "pool" || a.TempDirCID == "" {
		return
	}
	a.TriedUIDs = nil
	j.Cleanup = append(j.Cleanup, a)
	j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
	j.Attempt.TempDirCID, j.Attempt.TempFileID, j.Attempt.TempPickCode = "", "", ""
}

func (s *ED2KRelayService) cleanup(parent context.Context, j *model.ED2KRelayJob) error {
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()
	retry := func() error {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "attention", "清理未确认，将重新核对原账号和目录", time.Now().Add(time.Minute).UnixMilli()
		return s.save(parent, j)
	}
	done := func() error {
		j.Cleanup = j.Cleanup[1:]
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
		if len(j.Cleanup) == 0 {
			j.CleanupState, j.CleanupMessage = "done", "临时目录清理完成"
		}
		return s.save(parent, j)
	}
	if len(j.Cleanup) == 0 {
		return retry()
	}
	a := &j.Cleanup[0]
	account, ok := s.executor(*a)
	if !ok || a.ExecutorKind != "pool" || a.ExecutorUID == j.PrimaryUID || a.TempDirName != fmt.Sprintf("Cinema115-ed2k-relay-%s-%d", j.ID, a.AttemptSeq) || !organizeID(a.TempDirCID) || a.TempDirCID == "0" {
		return retry()
	}
	release, err := s.coordinator.Acquire(ctx, account.UID, "ed2k", j.ED2KHash)
	if err != nil {
		return retry()
	}
	defer release()
	if a.TempFileID != "" && !a.TaskRemoved {
		if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok || !validMaterialHash(a.ExpectedSHA1) {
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
		if err := s.save(ctx, j); err != nil {
			return err
		}
	}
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
	} else if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok || !validMaterialHash(a.ExpectedSHA1) {
		return retry()
	}
	a.DeletePending = true
	if err := s.save(ctx, j); err != nil {
		return err
	}
	if _, ok := s.executor(*a); !ok {
		return retry()
	}
	if err := s.drive.DeleteDirectory(ctx, a.TempDirCID, account.Cookie); err != nil {
		return retry()
	}
	return done()
}
