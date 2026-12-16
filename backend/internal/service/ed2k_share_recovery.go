package service

import (
	"context"
	"errors"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type ed2kShareOfflineHistory interface {
	CompletedED2KShareOfflineOwners(context.Context, string, string, string, string, string) ([]model.ED2KShareBatch, error)
}

// canReplaceRecycledED2KTask 仅允许替换已经回收、能精确对应本项目离线回执的旧记录。
func (s *ED2KShareService) canReplaceRecycledED2KTask(ctx context.Context, batch model.ED2KShareBatch, size int64, task p115.ED2KTaskObservation) (bool, error) {
	history, ok := s.store.(ed2kShareOfflineHistory)
	if !ok || !task.Present || task.State != "completed" || !organizeID(task.ResultID) || task.ResultID == "0" {
		return false, nil
	}
	owners, err := history.CompletedED2KShareOfflineOwners(ctx, batch.AccountID, batch.UID, batch.ID, task.Hash, task.ResultID)
	if err != nil || len(owners) != 1 {
		return false, err
	}
	owner := owners[0]
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(owner.Private, &state); err != nil {
		return false, err
	}
	if owner.Written <= 0 || state.Publish.URL() == "" || state.Publish.URL() != owner.ShareURL {
		return false, nil
	}
	for _, item := range owner.Items {
		if item.ID != task.Hash || item.Status != "ready" || item.Size != size {
			continue
		}
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return false, err
		}
		f := value.File
		// 秒传交付的文件编号不能作为主账号原离线任务的删除凭证。
		if f.DeliveryPath == "relay" {
			return false, nil
		}
		if f.Stage != ed2kShareFileReady || f.ResultID != task.ResultID || f.File.Size != size ||
			!organizeID(f.Directory.CID) || f.Directory.CID == "0" || !validMaterialHash(f.File.SHA1) ||
			task.TargetCID != "" && task.TargetCID != f.Directory.CID {
			return false, nil
		}
		switch {
		case state.Layout != ed2kShareFlatLayout:
			return state.RecycleAttempted && state.Root.Attempted && organizeID(state.Root.CID) && state.Root.CID != "0" &&
				state.Root.Name == "Cinema115-ED2K分享-"+owner.ID, nil
		case state.StagingParentCID != "":
			return state.RootRecycled && state.StagingRecycleAttempted && f.Directory.CID == state.Staging.CID, nil
		default:
			return state.RootRecycled && state.RecycleAttempted && f.Directory.CID == state.Root.CID, nil
		}
	}
	return false, nil
}

// canUpgradeED2KShareWorkspace 仅升级从未提交离线或创建分享的旧批次。
func canUpgradeED2KShareWorkspace(batch model.ED2KShareBatch, state ed2kShareBatchState) bool {
	if state.Layout != "" || state.Publish.Attempted || state.Publish.Code != "" || state.RecycleAttempted ||
		state.Root.Attempted && state.Root.CID == "" {
		return false
	}
	for _, item := range batch.Items {
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil ||
			value.File.Stage != "" || value.File.ResultID != "" || value.File.File.ID != "" {
			return false
		}
	}
	return true
}

func (s *ED2KShareService) upgradeED2KShareWorkspace(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite func() error) error {
	save := func() error { return s.saveED2KShareBatch(parent, batch, *state) }
	preserve := func(stage, message string) error {
		batch.Status, batch.Stage, batch.Message = "attention", stage, message
		return save()
	}
	if state.Deadline.IsZero() {
		state.Deadline = time.Now().Add(ed2kSharePublishDeadline)
	}
	root := state.Root
	if root.CID != "" {
		if !root.Attempted || !organizeID(root.CID) || root.CID == "0" || root.Name != "Cinema115-ED2K分享-"+batch.ID {
			return preserve("upgrade", "旧工作目录身份异常，请核对后继续")
		}
		if state.RecycleAttempted {
			// 旧空目录回收回执丢失时只查询原目录，避免重复发出删除。
			reader, ok := s.drive.(interface {
				DirectoryMissing(context.Context, string, string) (bool, error)
			})
			if !ok {
				return preserve("upgrade-uncertain", "旧工作目录回收结果未确认，请核对 115 回收站；重试只核对原目录")
			}
			missing, err := reader.DirectoryMissing(ctx, root.CID, account.Cookie)
			if err != nil || !missing {
				return preserve("upgrade-uncertain", "旧工作目录回收结果未确认，请核对 115 回收站；重试只核对原目录")
			}
		} else if err := s.recycleEmptyLegacyED2KShare(ctx, batch, state, account, beforeWrite, save); err != nil {
			if parent.Err() != nil {
				return err
			}
			if !p115.CloudRequestRetryAt(err).IsZero() && !state.RecycleAttempted && time.Now().Before(state.Deadline) {
				batch.NextRunAt, batch.Message = ed2kShareNext(err), "等待核对旧批次空目录"
				return save()
			}
			if state.RecycleAttempted {
				return preserve("upgrade-uncertain", "旧工作目录回收结果未确认，请核对 115 回收站；重试只核对原目录")
			}
			return preserve("upgrade", ed2kShareSafeError(err, "旧工作目录尚未确认可清理"))
		}
	}
	for i := range batch.Items {
		batch.Items[i].Private = nil
	}
	state.Root, state.RecycleAttempted = ed2kShareDirectoryState{}, false
	state.Deadline = time.Time{}
	batch.Stage, batch.Message, batch.NextRunAt = "prepare", "继续按新目录布局提交原批次", time.Now().UTC()
	return save()
}

func (s *ED2KShareService) recycleEmptyLegacyED2KShare(ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite, save func() error) error {
	root := state.Root
	dir, entries, err := s.drive.ReadDirectoryFiles(ctx, root.CID, account.Cookie)
	if err != nil {
		return err
	}
	if err := verifyED2KShareDirectory(dir, root.CID, "0", root.Name); err != nil {
		return err
	}
	known := make(map[string]string, len(batch.Items))
	for _, item := range batch.Items {
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return err
		}
		if cid := value.File.Directory.CID; cid != "" {
			known[cid] = value.File.Directory.Name
		}
	}
	if len(entries) != 0 && !matchesED2KShareRecycleRoot(entries, known) {
		return generationInputError("旧工作目录包含未登记的条目，请核对后继续")
	}
	for _, entry := range entries {
		found, files, err := s.drive.ReadDirectoryFiles(ctx, entry.ID, account.Cookie)
		if err != nil {
			return err
		}
		if err := verifyED2KShareDirectory(found, entry.ID, root.CID, entry.Name); err != nil {
			return err
		}
		if len(files) != 0 {
			return generationInputError("旧批次子目录包含文件，请核对后继续")
		}
	}
	state.RecycleAttempted = true
	if err := save(); err != nil {
		state.RecycleAttempted = false
		return err
	}
	if err := beforeWrite(); err != nil {
		state.RecycleAttempted = false
		return err
	}
	err = s.shares.OwnClient.DeleteDirectory(ctx, root.CID, account.Cookie)
	var deferred *p115.CloudRequestDeferredError
	if errors.As(err, &deferred) {
		state.RecycleAttempted = false
	}
	return err
}
