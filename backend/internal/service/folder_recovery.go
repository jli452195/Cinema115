package service

import (
	"context"
	"fmt"
	"time"

	"strm115/backend/internal/model"
)

type directoryMissingClient interface {
	DirectoryMissing(context.Context, string, string) (bool, error)
}

// 仅回收本批已登记的空目录，与后台任务共用执行占位。
func (s *FolderMonitorService) Recover(ctx context.Context, id, expectedTaskID string) (model.FolderMonitor, error) {
	s.mu.Lock()
	value, err := s.Store.GetFolderMonitor(ctx, id)
	if err != nil {
		s.mu.Unlock()
		return value, err
	}
	if value.LogTaskID != expectedTaskID || s.running[id] {
		s.mu.Unlock()
		return value, generationInputError("任务已变化或正在执行，请稍后核对")
	}
	if configuredFolderShare(value.Stage) {
		s.mu.Unlock()
		return value, generationInputError("分享已创建，系统将保存本批结果")
	}
	if value.LastError == "" || (value.BatchDirectoryID == "" && !value.BatchCreationPending) {
		s.mu.Unlock()
		return value, nil
	}
	s.running[id] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.running, id); s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if s.ReserveWork != nil {
		release, err := s.ReserveWork()
		if err != nil {
			return value, generationInputError("整理或字幕导入正在执行，请稍后核对残留")
		}
		defer release()
	}
	if s.Accounts == nil || s.Client == nil {
		return value, generationInputError("残留核对服务尚未初始化")
	}
	account, err := s.Accounts.Primary(value.AccountID)
	if err != nil {
		return value, generationInputError("原批次主账号已变化或未登录，保留目录，请检查账号配置")
	}
	parent := s.sharedParentCID(&value)
	if value.BatchCreationPending && value.BatchDirectoryID == "" {
		entries, err := s.listRootEntries(ctx, parent, account.Cookie)
		if err != nil {
			return value, fmt.Errorf("核对临时目录位置: %w", err)
		}
		matches := 0
		for _, entry := range entries {
			if entry.Name == value.BatchDirectoryName {
				matches++
				if entry.Directory {
					value.BatchDirectoryID = entry.ID
				}
			}
		}
		if matches != 1 || value.BatchDirectoryID == "" {
			return value, generationInputError("创建结果尚未确认：未找到唯一匹配的临时目录，不会重新创建或删除")
		}
		// 随机名称已在创建前保存并确认未被使用。
		value.BatchCreationPending = false
		if err := s.checkpoint(ctx, &value); err != nil {
			return value, err
		}
	}
	if value.BatchDirectoryID == "" || value.BatchDirectoryID == "0" || value.BatchDirectoryID == parent || value.BatchDirectoryID == value.SourceCID {
		return value, generationInputError("临时目录归属无效，未执行清理")
	}
	dir, empty, err := s.Client.ProbeEmptyDirectory(ctx, value.BatchDirectoryID, account.Cookie)
	present := err == nil
	recoveryMessage := "失败批次的空临时目录已移入回收站，已解除占用；未删除原文件。"
	if !present {
		missing, missErr := s.Client.DirectoryMissing(ctx, value.BatchDirectoryID, account.Cookie)
		if missErr != nil || !missing {
			return value, fmt.Errorf("核对临时目录失败: %w", err)
		}
		recoveryMessage = "本批临时目录已确认不存在，已结束失败批次；未将任务标记为已分享。"
	} else if dir.CID != value.BatchDirectoryID || dir.ParentCID != parent || dir.Name != value.BatchDirectoryName || dir.Name == "" {
		return value, generationInputError("临时目录归属已变化，未执行清理")
	} else if !empty {
		return value, generationInputError("临时目录仍有文件，已保留；可继续原任务或结束任务后自行整理")
	}
	if err := s.retireBatchTask(ctx, value); err != nil {
		return value, err
	}
	if present {
		// 停用关联任务或上次搬运结果不明时，删除前再排除迟到文件。
		if value.GenerationTaskID != "" || value.Stage == "moving" && value.BatchMoveIndex < len(value.BatchIDs) {
			current, empty, err := s.Client.ProbeEmptyDirectory(ctx, value.BatchDirectoryID, account.Cookie)
			if err != nil || current != dir || !empty {
				return value, generationInputError("无法确认原临时目录仍为空，已保留，请重新核对")
			}
		}
		if err := s.Accounts.ValidatePrimary(value.AccountID); err != nil {
			return value, err
		}
		value.Stage, value.TaskPending = "recovering", false
		if err := s.checkpoint(ctx, &value); err != nil {
			return value, err
		}
		if err := s.Client.DeleteEntries(ctx, []string{value.BatchDirectoryID}, account.Cookie); err != nil {
			return value, fmt.Errorf("回收空临时目录: %w", err)
		}
		missing, err := s.Client.DirectoryMissing(ctx, value.BatchDirectoryID, account.Cookie)
		if err != nil || !missing {
			return value, generationInputError("清理响应已收到，但目录移除结果尚未确认，请再次核对残留")
		}
		value.CleanupIndex = 1
	}
	value.RecoveryMessage = recoveryMessage
	archiveFolderBatch(&value)
	if err := s.checkpoint(ctx, &value); err != nil {
		return value, err
	}
	s.Logs.Append("STRM", value.LogTaskID, "目录分享", "INFO", value.RecoveryMessage)
	return value, nil
}
