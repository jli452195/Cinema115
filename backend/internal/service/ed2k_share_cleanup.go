package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *ED2KShareService) cleanupED2KShare(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite func() error) error {
	if state.Layout == ed2kShareFlatLayout {
		return s.cleanupFlatED2KShare(parent, ctx, batch, state, account, beforeWrite)
	}
	finish := func(status, stage, message string) error {
		return s.finishED2KShareCleanup(parent, batch, state, status, stage, message)
	}
	if state.RecycleAttempted {
		return finish("attention", "cleanup-uncertain", "STRM 已生成，目录回收结果未确认，请核对 115 回收站")
	}
	root := state.Root
	if !root.Attempted || root.CID == "0" || !organizeID(root.CID) || root.Name != "Cinema115-ED2K分享-"+batch.ID ||
		batch.Written <= 0 || batch.ShareURL == "" || batch.ShareURL != state.Publish.URL() {
		return finish("attention", "cleanup", "STRM 已生成，工作目录或生成回执无法核对")
	}
	if state.Deadline.IsZero() {
		state.Deadline = time.Now().Add(ed2kShareFileDeadline)
	}
	if s.shares == nil || s.shares.OwnClient == nil {
		return finish("attention", "cleanup", "STRM 已生成，115 回收服务暂不可用")
	}
	known := make(map[string]string, len(batch.Items))
	members := make([]ED2KSharePublishMember, 0, len(batch.Items))
	var next time.Time
	for i := range batch.Items {
		item := &batch.Items[i]
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return err
		}
		if cid := value.File.Directory.CID; cid != "" {
			if _, duplicate := known[cid]; duplicate || cid == root.CID || cid == "0" || !organizeID(cid) || value.File.Directory.Name == "" {
				return finish("attention", "cleanup", "STRM 已生成，批次子目录无法核对")
			}
			known[cid] = value.File.Directory.Name
		}
		switch item.Status {
		case "ready":
			if value.File.Directory.CID == "" {
				return finish("attention", "cleanup", "STRM 已生成，已分享文件的目录无法核对")
			}
			members = append(members, ED2KSharePublishMember{
				DirectoryID: value.File.Directory.CID, DirectoryName: value.File.Directory.Name, File: value.File.File,
			})
		case "excluded":
			if value.CleanupSafe {
				continue
			}
			now := time.Now().UTC()
			if now.Before(value.Next) {
				next = earlierED2KShareCleanupCheck(next, value.Next)
				continue
			}
			done, err := s.excludedED2KShareDone(ctx, account, root.CID, *item, value.File)
			if done {
				value.CleanupSafe = true
			} else {
				value.Next = ed2kShareNext(err)
				next = earlierED2KShareCleanupCheck(next, value.Next)
			}
			if err := writeED2KSharePrivate(&item.Private, value); err != nil {
				return err
			}
		default:
			return finish("attention", "cleanup", "STRM 已生成，批次仍有未封存的条目")
		}
	}
	if len(members) != batch.Written {
		return finish("attention", "cleanup", "STRM 已生成，写入数量与批次就绪项不一致")
	}
	if !next.IsZero() {
		state.Publish.RecycleRootVerified = false
		if !time.Now().Before(state.Deadline) {
			return finish("attention", "cleanup", "STRM 已生成，未能确认剩余离线任务已结束；可继续核对后回收")
		}
		batch.NextRunAt = next
		return finish("publishing", "cleanup", "STRM 已生成，等待剩余离线任务结束后回收目录")
	}
	if !state.Publish.RecycleRootVerified {
		directory, entries, err := s.drive.ReadDirectoryFiles(ctx, root.CID, account.Cookie)
		if err != nil {
			if deferred := p115.CloudRequestRetryAt(err); !deferred.IsZero() && time.Now().Before(state.Deadline) {
				batch.NextRunAt = ed2kShareNext(err)
				return finish("publishing", "cleanup", "STRM 已生成，等待 115 目录核对")
			}
			return finish("attention", "cleanup", "STRM 已生成，暂时无法核对原工作目录；重试仅处理回收")
		}
		if verifyED2KShareDirectory(directory, root.CID, "0", root.Name) != nil ||
			!matchesED2KShareRecycleRoot(entries, known) || !matchesED2KShareDirectories(entries, members) {
			return finish("attention", "cleanup", "STRM 已生成，工作目录身份或内容已变化，请核对后重试回收")
		}
		for _, member := range members {
			if err := verifyED2KShareMember(ctx, s.shares.OwnClient, account.Cookie, member); err != nil {
				if !p115.CloudRequestRetryAt(err).IsZero() && time.Now().Before(state.Deadline) {
					batch.NextRunAt = ed2kShareNext(err)
					return finish("publishing", "cleanup", "STRM 已生成，等待 115 文件核对")
				}
				return finish("attention", "cleanup", "STRM 已生成，工作目录中的分享文件无法核对；重试仅处理回收")
			}
		}
	}
	_, err := s.recycleED2KShareDirectory(parent, ctx, batch, state, account, root.CID, &state.RecycleAttempted, beforeWrite, func(saveCtx context.Context) error {
		return s.finishED2KShareCleanup(saveCtx, batch, state, "completed", "completed", "115 分享和 STRM 已生成，工作目录已移入回收站")
	})
	return err
}

func (s *ED2KShareService) cleanupFlatED2KShare(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite func() error) error {
	finish := func(status, stage, message string) error {
		return s.finishED2KShareCleanup(parent, batch, state, status, stage, message)
	}
	if state.StagingRecycleAttempted || state.RecycleAttempted && !state.RootRecycled {
		return finish("attention", "cleanup-uncertain", "STRM 已生成，目录回收结果未确认，请核对 115 回收站")
	}
	root, staging := state.Root, state.Staging
	multiple := len(batch.Items) > 1
	if !root.Attempted || root.CID == "0" || !organizeID(root.CID) || root.Name != ed2kShareRootName(batch.ID) ||
		len(state.MovePending) != 0 || !state.Publish.Flat || batch.Written <= 0 || batch.ShareURL == "" || batch.ShareURL != state.Publish.URL() {
		return finish("attention", "cleanup", "STRM 已生成，分享目录或生成回执无法核对")
	}
	if multiple {
		if !staging.Attempted || staging.CID == root.CID || staging.CID == "0" || !organizeID(staging.CID) ||
			staging.Name != ed2kShareStagingName(batch.ID) || !organizeID(state.StagingParentCID) ||
			state.StagingParentCID == staging.CID || state.StagingParentCID == root.CID {
			return finish("attention", "cleanup", "STRM 已生成，离线暂存目录无法核对")
		}
	} else if state.StagingParentCID != "" || staging != (ed2kShareDirectoryState{}) {
		return finish("attention", "cleanup", "STRM 已生成，单条任务的目录检查点不一致")
	}
	if s.shares == nil || s.shares.OwnClient == nil {
		return finish("attention", "cleanup", "STRM 已生成，115 回收服务暂不可用")
	}
	if state.Deadline.IsZero() {
		state.Deadline = time.Now().Add(ed2kShareFileDeadline)
	}
	members := make([]ED2KSharePublishMember, 0, len(batch.Items))
	moved := make(map[string]bool, len(batch.Items))
	download := root
	if multiple {
		download = staging
	}
	for _, item := range batch.Items {
		switch item.Status {
		case "ready":
			var value ed2kShareItemState
			if err := readED2KSharePrivate(item.Private, &value); err != nil {
				return err
			}
			file := value.File.File
			if value.File.Stage != ed2kShareFileReady || value.File.Directory.CID != download.CID ||
				value.File.Directory.Name != download.Name || file.ID == "0" || !organizeID(file.ID) || file.Directory ||
				file.Name == "" || file.Size <= 0 || !validMaterialHash(file.SHA1) || moved[file.ID] {
				return finish("attention", "cleanup", "STRM 已生成，已分享文件的身份无法核对")
			}
			moved[file.ID] = true
			members = append(members, ED2KSharePublishMember{File: file})
		case "excluded":
			if multiple {
				continue
			}
			fallthrough
		default:
			return finish("attention", "cleanup", "STRM 已生成，批次仍有未封存的条目")
		}
	}
	if len(members) != batch.Written {
		return finish("attention", "cleanup", "STRM 已生成，写入数量与批次就绪项不一致")
	}
	if !state.RootRecycled {
		directory, entries, err := s.drive.ReadDirectoryFiles(ctx, root.CID, account.Cookie)
		if err != nil {
			return s.finishFlatED2KShareDirectoryRead(parent, batch, state, err)
		}
		if verifyED2KShareDirectory(directory, root.CID, "0", root.Name) != nil || !matchesED2KShareFlatWorkspace(entries, members) {
			return finish("attention", "cleanup", "STRM 已生成，分享目录身份或内容已变化，请核对后重试回收")
		}
		recycled, err := s.recycleED2KShareDirectory(parent, ctx, batch, state, account, root.CID, &state.RecycleAttempted, beforeWrite, func(saveCtx context.Context) error {
			state.RootRecycled = true
			if !multiple {
				return s.finishED2KShareCleanup(saveCtx, batch, state, "completed", "completed", "115 分享和 STRM 已生成，工作目录已移入回收站")
			}
			batch.Message = "STRM 已生成，分享目录已回收，正在核对离线暂存目录"
			return s.saveED2KShareBatch(saveCtx, batch, *state)
		})
		if err != nil || !recycled || !multiple {
			return err
		}
	}
	return s.cleanupFlatED2KShareStaging(parent, ctx, batch, state, account, moved, beforeWrite)
}

func (s *ED2KShareService) finishFlatED2KShareDirectoryRead(ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, err error) error {
	if !p115.CloudRequestRetryAt(err).IsZero() && time.Now().Before(state.Deadline) {
		batch.NextRunAt = ed2kShareNext(err)
		return s.finishED2KShareCleanup(ctx, batch, state, "publishing", "cleanup", "STRM 已生成，等待 115 目录核对")
	}
	return s.finishED2KShareCleanup(ctx, batch, state, "attention", "cleanup", "STRM 已生成，暂时无法核对原工作目录；重试仅处理回收")
}

type ed2kShareStagingFile struct {
	name, id, sha1 string
	size           int64
	required       bool
}

func (s *ED2KShareService) cleanupFlatED2KShareStaging(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, moved map[string]bool, beforeWrite func() error) error {
	finish := func(status, message string) error {
		return s.finishED2KShareCleanup(parent, batch, state, status, "cleanup", message)
	}
	staging := state.Staging
	expected := make([]ed2kShareStagingFile, 0, len(batch.Items)-batch.Written)
	var next time.Time
	for i := range batch.Items {
		item := &batch.Items[i]
		if item.Status != "excluded" {
			continue
		}
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return err
		}
		file := &value.File
		if file.Directory.CID != "" && (file.Directory.CID != staging.CID || file.Directory.Name != staging.Name) {
			return finish("attention", "STRM 已生成，排除项的原离线目录无法核对")
		}
		switch file.Stage {
		case "":
			continue
		case ed2kShareFileRemovePending:
			if file.Directory.CID == "" {
				continue
			}
		default:
			if file.Directory.CID == "" {
				return finish("attention", "STRM 已生成，排除项缺少原离线目录")
			}
		}
		// 部分发布时，被排除的中转仍可能向暂存目录写入，须等原交付终止。
		if file.DeliveryPath == "relay" && !value.CleanupSafe {
			if s.Relay == nil || file.RelayJobID == "" {
				return finish("attention", "排除项中转身份未确认，保留暂存目录")
			}
			j, err := s.Relay.Get(ctx, file.RelayJobID)
			if errors.Is(err, storage.ErrNotFound) {
				return finish("attention", "排除项中转记录已删除，保留暂存目录")
			}
			if err != nil || j.Status == "queued" || j.Status == "running" {
				next = earlierED2KShareCleanupCheck(next, time.Now().Add(3*time.Second))
				continue
			}
			if verifiedRelayDelivery(j, "ed2k_share", item.ID, item.Size, account.ID, account.UID, staging.CID) && j.Name == item.Name {
				file.File = relayShareFile(j)
			} else if !relayCanRestart(j) && !cancelledBeforeShareWrite(j) {
				return finish("attention", "排除项中转结果未确认，保留暂存目录")
			}
			value.CleanupSafe = true
			if err := writeED2KSharePrivate(&item.Private, value); err != nil {
				return err
			}
		}
		if !value.CleanupSafe && time.Now().Before(value.Next) {
			next = earlierED2KShareCleanupCheck(next, value.Next)
			continue
		}
		if !value.CleanupSafe {
			terminal, resultID, err := s.inspectFlatED2KShareCleanup(ctx, account, staging.CID, item.ID, file.Stage)
			if !terminal {
				value.Next = ed2kShareNext(err)
				next = earlierED2KShareCleanupCheck(next, value.Next)
			} else {
				value.CleanupSafe = true
				if resultID != "" {
					file.ResultID = resultID
				}
			}
			if err := writeED2KSharePrivate(&item.Private, value); err != nil {
				return err
			}
		}
		// 失败或未提交只能证明不再写入，不能凭文件名猜测归属。
		if verified := file.File; verified.ID != "" {
			expected = append(expected, ed2kShareStagingFile{name: verified.Name, id: verified.ID, sha1: verified.SHA1, size: verified.Size})
		} else if file.ResultID != "" {
			entry := ed2kShareStagingFile{name: item.Name, size: item.Size, required: true}
			if file.ResultID != staging.CID {
				entry.id = file.ResultID
			}
			expected = append(expected, entry)
		}
	}
	if !next.IsZero() {
		if !time.Now().Before(state.Deadline) {
			return finish("attention", "STRM 已生成，未能确认剩余离线任务已结束；可继续核对后回收")
		}
		batch.NextRunAt = next
		return finish("publishing", "STRM 已生成，等待剩余离线任务结束后回收暂存目录")
	}
	directory, entries, err := s.drive.ReadDirectoryFiles(ctx, staging.CID, account.Cookie)
	if err != nil {
		return s.finishFlatED2KShareDirectoryRead(parent, batch, state, err)
	}
	matches, pending := verifyED2KShareStagingFiles(entries, expected, moved)
	if verifyED2KShareDirectory(directory, staging.CID, state.StagingParentCID, staging.Name) != nil || !matches {
		return finish("attention", "STRM 已生成，离线暂存目录有无法核对的条目，请检查后重试回收")
	}
	if pending {
		if time.Now().Before(state.Deadline) {
			batch.NextRunAt = ed2kShareNext(nil)
			return finish("publishing", "STRM 已生成，等待核对剩余离线文件后回收暂存目录")
		}
		return finish("attention", "STRM 已生成，暂存目录缺少离线任务的结果文件，请检查后重试回收")
	}
	_, err = s.recycleED2KShareDirectory(parent, ctx, batch, state, account, staging.CID, &state.StagingRecycleAttempted, beforeWrite, func(saveCtx context.Context) error {
		return s.finishED2KShareCleanup(saveCtx, batch, state, "completed", "completed", "115 分享和 STRM 已生成，工作目录已移入回收站")
	})
	return err
}

// 完成回执中的结果编号用于后续核对落盘文件，目录编号仅允许匹配唯一同名、同大小文件。
func (s *ED2KShareService) inspectFlatED2KShareCleanup(ctx context.Context, account P115Account, cid, hash, stage string) (terminal bool, resultID string, err error) {
	switch stage {
	case ed2kShareFileReady, ed2kShareFileFailed, ed2kShareFileRetry, ed2kShareFileRemovePending:
		return true, "", nil
	case ed2kShareFileWaiting, ed2kShareFileSubmitPending:
	default:
		return false, "", nil
	}
	if s.cloud == nil {
		return false, "", nil
	}
	task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, hash)
	if err != nil || !task.Present || task.Hash != hash || task.TargetCID != "" && task.TargetCID != cid {
		return false, "", err
	}
	switch task.State {
	case "failed":
		return task.TargetCID == cid, "", nil
	case "completed":
		if task.TargetCID == cid && task.ResultID == "" {
			return true, "", nil
		}
		if task.ResultID != "0" && organizeID(task.ResultID) {
			return true, task.ResultID, nil
		}
	}
	return false, "", nil
}

// 仅确认尚未向主账号发起写入时，才继续按原规则核对暂存目录的全部内容。
func cancelledBeforeShareWrite(j model.ED2KRelayJob) bool {
	if j.Status != "cancelled" || j.SourceModule != "ed2k_share" {
		return false
	}
	switch j.Stage {
	case "instant_check", "select_account", "relay_mkdir", "relay_ready", "relay_submit", "relay_wait", "relay_verify", "relay_failed", "primary_ready":
		return true
	}
	return false
}

func verifyED2KShareStagingFiles(entries []p115.ShareFile, expected []ed2kShareStagingFile, moved map[string]bool) (matches, pending bool) {
	seen := make(map[string]bool, len(entries))
	matched := make(map[int]bool, len(expected))
	for _, entry := range entries {
		if entry.Directory || entry.ID == "0" || !organizeID(entry.ID) || !validMaterialHash(entry.SHA1) ||
			seen[entry.ID] || moved[entry.ID] {
			return false, false
		}
		seen[entry.ID] = true
		index, fallback := -1, -1
		for i, want := range expected {
			if want.id == entry.ID {
				if index >= 0 {
					return false, false
				}
				index = i
			} else if want.id == "" && want.name == entry.Name && want.size == entry.Size {
				if fallback != -1 {
					fallback = -2
				} else {
					fallback = i
				}
			}
		}
		if index < 0 {
			index = fallback
		}
		if index < 0 || matched[index] {
			return false, false
		}
		want := expected[index]
		if want.name != entry.Name || want.size != entry.Size || want.sha1 != "" && !strings.EqualFold(want.sha1, entry.SHA1) {
			return false, false
		}
		matched[index] = true
	}
	for i, want := range expected {
		if want.required && !matched[i] {
			return true, true
		}
	}
	return true, false
}

func (s *ED2KShareService) finishED2KShareCleanup(ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, status, stage, message string) error {
	batch.Status, batch.Stage, batch.Message = status, stage, message
	batch.Finished = status == "completed"
	return s.saveED2KShareBatch(ctx, batch, *state)
}

// 持久化单个目录的回收意图与确定结果。不明确的结果交由管理员核对。
func (s *ED2KShareService) recycleED2KShareDirectory(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, cid string, attempted *bool, beforeWrite func() error, confirm func(context.Context) error) (bool, error) {
	finish := func(status, stage, message string) (bool, error) {
		return false, s.finishED2KShareCleanup(parent, batch, state, status, stage, message)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	*attempted = true
	if err := s.saveED2KShareBatch(parent, batch, *state); err != nil {
		return false, err
	}
	if err := beforeWrite(); err != nil {
		*attempted = false
		return finish("attention", "account-changed", ed2kShareSafeError(err, "原主账号不可用"))
	}
	err := s.shares.OwnClient.DeleteDirectory(ctx, cid, account.Cookie)
	parent, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	if err == nil {
		return true, confirm(parent)
	}
	var deferred *p115.CloudRequestDeferredError
	if errors.As(err, &deferred) {
		*attempted = false
		state.Publish.RecycleRootVerified = false
		if time.Now().Before(state.Deadline) {
			batch.NextRunAt = ed2kShareNext(err)
			return finish("publishing", "cleanup", "STRM 已生成，等待 115 回收请求排队")
		}
		return finish("attention", "cleanup", "STRM 已生成，回收请求尚未发送；重试仅处理回收")
	}
	var upstream *p115.HTTPError
	if errors.As(err, &upstream) {
		switch upstream.Status {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
			*attempted = false
			return finish("attention", "cleanup", "STRM 已生成，115 拒绝目录回收；重试仅处理回收")
		}
	}
	return finish("attention", "cleanup-uncertain", "STRM 已生成，目录回收结果未确认，请核对 115 回收站")
}

func earlierED2KShareCleanupCheck(first, second time.Time) time.Time {
	if first.IsZero() || second.Before(first) {
		return second
	}
	return first
}

func (s *ED2KShareService) excludedED2KShareDone(ctx context.Context, account P115Account, root string, item model.ED2KShareItem, file ed2kShareFileState) (bool, error) {
	switch file.Stage {
	case "", ed2kShareFileReady, ed2kShareFileFailed, ed2kShareFileRetry, ed2kShareFileRemovePending:
		return true, nil
	case ed2kShareFileWaiting, ed2kShareFileSubmitPending:
	default:
		return false, nil
	}
	cid := file.Directory.CID
	if cid == "0" || cid == root || !organizeID(cid) || s.cloud == nil {
		return false, nil
	}
	task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, item.ID)
	if err != nil || !task.Present || task.Hash != item.ID || task.TargetCID != "" && task.TargetCID != cid {
		return false, err
	}
	if task.State == "failed" || task.State == "completed" {
		if task.TargetCID == cid {
			return true, nil
		}
		if task.State == "completed" && task.ResultID != "" {
			claim, err := parseED2KImport(item.Link)
			if err != nil {
				return false, err
			}
			_, err = readED2KShareFile(ctx, s.drive, account, root, claim, cid, task.ResultID)
			return err == nil, err
		}
	}
	return false, nil
}
