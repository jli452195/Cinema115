package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
	"strm115/backend/internal/strm"
)

const (
	ed2kShareFileDeadline    = 24 * time.Hour
	ed2kShareStepDeadline    = 100 * time.Second
	ed2kSharePublishDeadline = ShareGenerationTimeout
	ed2kShareFlatLayout      = "flat"
)

type ed2kShareBatchState struct {
	CredentialScope         string                   `json:"credentialScope"`
	Layout                  string                   `json:"layout,omitempty"`
	Root                    ed2kShareDirectoryState  `json:"root"`
	StagingParentCID        string                   `json:"stagingParentCid,omitempty"`
	Staging                 ed2kShareDirectoryState  `json:"staging,omitempty"`
	MovePending             []string                 `json:"movePending,omitempty"`
	Publish                 ED2KSharePublishState    `json:"publish"`
	Deadline                time.Time                `json:"deadline,omitempty"`
	RecycleAttempted        bool                     `json:"recycleAttempted,omitempty"`
	RootRecycled            bool                     `json:"rootRecycled,omitempty"`
	StagingRecycleAttempted bool                     `json:"stagingRecycleAttempted,omitempty"`
	Telegram                *model.ED2KShareTelegram `json:"telegram,omitempty"`
}

func ed2kShareRootName(id string) string    { return "Cinema115-" + id }
func ed2kShareStagingName(id string) string { return "ed2k-" + id }

type ed2kShareItemState struct {
	File        ed2kShareFileState `json:"file"`
	Next        time.Time          `json:"next,omitempty"`
	Deadline    time.Time          `json:"deadline,omitempty"`
	CleanupSafe bool               `json:"cleanupSafe,omitempty"`
}

func readED2KSharePrivate(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("读取 ED2K 分享的恢复状态: %w", err)
	}
	return nil
}

func writeED2KSharePrivate(dst *json.RawMessage, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码 ED2K 分享的恢复状态: %w", err)
	}
	*dst = raw
	return nil
}

func (s *ED2KShareService) saveED2KShareBatch(ctx context.Context, batch *model.ED2KShareBatch, state ed2kShareBatchState) error {
	if err := writeED2KSharePrivate(&batch.Private, state); err != nil {
		return err
	}
	batch.UpdatedAt = time.Now().UTC()
	revision, err := s.store.SaveED2KShareBatch(ctx, *batch)
	if err != nil {
		return err
	}
	batch.Revision = revision
	return nil
}

func ed2kShareCredentialScope(account P115Account) string {
	return DirectLinkKey("ed2k-share", account.ID, account.UID, account.Cookie)
}

func (s *ED2KShareService) batchAccount(batch model.ED2KShareBatch, scope string) (P115Account, error) {
	account, err := s.accounts.CloudDownloadPrimary(batch.AccountID)
	if err != nil || account.UID != batch.UID || scope == "" || ed2kShareCredentialScope(account) != scope {
		return P115Account{}, generationInputError("原任务的 115 主账号凭据已变化，请核对原批次和分享记录")
	}
	return account, nil
}

// Run 只推进持久化快照，离线等待期间不占用调度协程。
func (s *ED2KShareService) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	reported := false
	for ctx.Err() == nil {
		advanced, err := s.advanceED2KShareWork(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !reported && s.logs != nil {
			s.logs.Append("STRM", "ED2K 分享", "ED2K 分享", "WARNING", "暂时无法读取或保存 ED2K 分享进度，将继续核对原任务")
		}
		reported = err != nil
		if advanced && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *ED2KShareService) advanceED2KShareWork(ctx context.Context) (bool, error) {
	batches, err := s.store.DueED2KShareBatches(ctx, time.Now(), 16)
	if err != nil {
		return false, err
	}
	advanced := false
	var checkpointErr error
	for _, queued := range batches {
		if ctx.Err() != nil {
			break
		}
		if !s.claim(queued.ID) {
			continue
		}
		batch, err := s.store.GetED2KShareBatch(ctx, queued.ID)
		if err == nil && batch.Revision == queued.Revision {
			advanced = true
			err = s.stepED2KShare(ctx, &batch)
		}
		s.release(queued.ID)
		if err != nil && !errors.Is(err, storage.ErrED2KShareRevision) {
			checkpointErr = err
		}
	}
	return advanced, checkpointErr
}

func (s *ED2KShareService) stepED2KShare(parent context.Context, batch *model.ED2KShareBatch) error {
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &state); err != nil {
		return err
	}
	account, err := s.batchAccount(*batch, state.CredentialScope)
	if err != nil {
		batch.Status, batch.Stage, batch.Message = "attention", "account-changed", ed2kShareSafeError(err, "原主账号不可用")
		return s.saveED2KShareBatch(parent, batch, state)
	}
	beforeWrite := func() error {
		current, err := s.batchAccount(*batch, state.CredentialScope)
		if err != nil {
			return err
		}
		if current.Cookie != account.Cookie {
			return generationInputError("原任务的 115 主账号凭据已变化")
		}
		return nil
	}
	budget := ed2kShareStepDeadline
	if batch.Stage == "publish" || batch.Stage == "cleanup" || batch.Stage == "upgrade" {
		budget = ed2kSharePublishDeadline
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	if gate, ok := s.cloud.(ed2kRequestGate); ok {
		ctx = gate.WithRequestGate(ctx)
	}
	switch batch.Stage {
	case "publish":
		return s.publishED2KShare(parent, ctx, batch, &state, account, beforeWrite)
	case "cleanup":
		return s.cleanupED2KShare(parent, ctx, batch, &state, account, beforeWrite)
	case "upgrade":
		return s.upgradeED2KShareWorkspace(parent, ctx, batch, &state, account, beforeWrite)
	}
	return s.prepareED2KShare(parent, ctx, batch, &state, account, beforeWrite)
}

func (s *ED2KShareService) prepareED2KShare(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite func() error) error {
	batch.Status, batch.Stage = "preparing", "prepare"
	now := time.Now().UTC()
	save := func() error { return s.saveED2KShareBatch(parent, batch, *state) }
	advance := func(claim strm.ED2K, file *ed2kShareFileState, checkpoint func() error) error {
		return advanceED2KShareFile(ctx, s.drive, s.cloud, s.downloads, account, state.Root.CID, claim, file, beforeWrite, checkpoint)
	}
	if state.Layout == ed2kShareFlatLayout {
		dir, parentCID, name := &state.Root, "0", ed2kShareRootName(batch.ID)
		if state.StagingParentCID != "" {
			dir, parentCID, name = &state.Staging, state.StagingParentCID, ed2kShareStagingName(batch.ID)
		}
		var snapshot *p115.SharePage
		var relayTargetDir *p115.DriveDirectory
		advance = func(claim strm.ED2K, file *ed2kShareFileState, checkpoint func() error) error {
			if file.Directory.CID != "" && file.Directory.CID != dir.CID {
				return generationInputError("保存的离线目录与批次目标不一致")
			}
			ensureTarget := func() (string, error) {
				if dir.CID == "" {
					if err := advanceED2KShareDirectory(ctx, s.drive, account, parentCID, name, dir, beforeWrite, checkpoint); err != nil {
						return "", err
					}
					// 建目录流程已核对当前目录为空，复用本轮扫描结果。
					snapshot = &p115.SharePage{OwnerID: p115.CookieUserID(account.Cookie)}
				}
				return dir.CID, nil
			}
			if file.DeliveryPath == "relay" || file.RelayJobID != "" {
				cid, err := ensureTarget()
				if err != nil {
					return err
				}
				return s.advanceShareRelay(ctx, batch, account, claim, file, cid, name, &relayTargetDir, beforeWrite, checkpoint)
			}
			return s.advanceFlatED2KShareFile(ctx, batch, account, parentCID, name, claim, file, &snapshot, ensureTarget, beforeWrite, checkpoint)
		}
	} else {
		if state.Deadline.IsZero() {
			state.Deadline = now.Add(ed2kSharePublishDeadline)
		}
		var checkpointErr error
		checkpoint := func() error {
			checkpointErr = save()
			return checkpointErr
		}
		if err := advanceED2KShareDirectory(ctx, s.drive, account, "0", "Cinema115-ED2K分享-"+batch.ID, &state.Root, beforeWrite, checkpoint); err != nil {
			if checkpointErr != nil {
				return checkpointErr
			}
			if parent.Err() != nil {
				return nil
			}
			if errors.Is(err, errED2KShareFilePending) && time.Now().Before(state.Deadline) {
				batch.NextRunAt, batch.Message = ed2kShareNext(err), "正在核对本批次的 115 工作目录"
			} else {
				batch.Status, batch.Message = "attention", ed2kShareSafeError(err, "本批次的 115 工作目录尚未确认，请核对后重试")
			}
			return save()
		}
		state.Deadline = time.Time{}
	}
	for i := range batch.Items {
		if ctx.Err() != nil {
			break
		}
		item := &batch.Items[i]
		if item.Status != "queued" && item.Status != "waiting" && item.Status != "downloading" {
			continue
		}
		var fileState ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &fileState); err != nil {
			return err
		}
		if now.Before(fileState.Next) && fileState.File.RelayJobID == "" {
			continue
		}
		if err := s.prepareED2KShareItem(parent, batch, state, item, &fileState, advance); err != nil {
			return err
		}
		if state.Layout != ed2kShareFlatLayout {
			break
		}
	}
	if parent.Err() != nil {
		return nil
	}
	return s.scheduleED2KShare(parent, batch, *state)
}

func (s *ED2KShareService) prepareED2KShareItem(parent context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, item *model.ED2KShareItem, fileState *ed2kShareItemState, advance func(strm.ED2K, *ed2kShareFileState, func() error) error) error {
	claim, err := parseED2KImport(item.Link)
	if err != nil {
		item.Status, item.Message = "failed", "保存的 ED2K 链接无效"
		return nil
	}
	if fileState.Deadline.IsZero() {
		fileState.Deadline = time.Now().Add(ed2kShareFileDeadline)
	}
	var checkpointErr error
	checkpoint := func() error {
		checkpointErr = writeED2KSharePrivate(&item.Private, *fileState)
		if checkpointErr == nil {
			checkpointErr = s.saveED2KShareBatch(parent, batch, *state)
		}
		return checkpointErr
	}
	err = advance(claim, &fileState.File, checkpoint)
	if checkpointErr != nil {
		return checkpointErr
	}
	if parent.Err() != nil {
		return nil
	}
	if err == nil {
		var settings AutomationSettings
		if decodeErr := json.Unmarshal(batch.Settings, &settings); decodeErr != nil {
			return fmt.Errorf("读取 ED2K 分享设置快照: %w", decodeErr)
		}
		if !ed2kShareVideoAllowed(settings.Generation, fileState.File.File.Name, fileState.File.File.Size) {
			err = generationInputError("115 落盘文件不符合本批分享的后缀或最小大小设置")
		}
	}
	switch {
	case err == nil:
		item.Status, item.Message = "ready", ""
	case fileState.File.Stage == "relay_attention":
		item.Status, item.Message = "attention", fileState.File.RelayMessage
	case errors.Is(err, errED2KShareFilePending) && fileState.File.RelayJobID != "" && time.Now().Before(fileState.Deadline):
		item.Status, item.Message, fileState.Next = "downloading", fileState.File.RelayMessage, time.Now().UTC().Add(3*time.Second)
	case errors.Is(err, errED2KShareFilePending) && time.Now().Before(fileState.Deadline):
		item.Status, item.Message, fileState.Next = "waiting", "正在等待 115 文件并核对内容", ed2kShareNext(err)
	case errors.Is(err, errED2KShareFilePending):
		item.Status, item.Message = "failed", "等待 115 文件超时，可继续核对原任务"
	default:
		item.Status, item.Message = "failed", ed2kShareSafeError(err, "未能核验 115 文件，请检查后重试")
	}
	return writeED2KSharePrivate(&item.Private, *fileState)
}

func (s *ED2KShareService) scheduleED2KShare(ctx context.Context, batch *model.ED2KShareBatch, state ed2kShareBatchState) error {
	var next time.Time
	failed, unfinished := false, false
	for _, item := range batch.Items {
		if item.Status == "failed" || item.Status == "attention" {
			failed = true
		}
		if item.Status != "queued" && item.Status != "waiting" && item.Status != "downloading" {
			continue
		}
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return err
		}
		if !unfinished || value.Next.Before(next) {
			next = value.Next
		}
		unfinished = true
	}
	if next.IsZero() {
		next = time.Now().UTC()
	}
	batch.NextRunAt = next
	switch {
	case unfinished:
		batch.Message = "等待本批文件就绪"
	case failed:
		batch.Status, batch.Message = "attention", "部分文件未就绪，可以重试或确认只分享已就绪项"
	default:
		batch.Status, batch.Stage, batch.Message = "publishing", "publish", "文件已就绪，正在生成本批分享"
	}
	return s.saveED2KShareBatch(ctx, batch, state)
}

func (s *ED2KShareService) publishED2KShare(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, beforeWrite func() error) error {
	var settings AutomationSettings
	if err := json.Unmarshal(batch.Settings, &settings); err != nil {
		return fmt.Errorf("读取 ED2K 分享设置快照: %w", err)
	}
	members := make([]ED2KSharePublishMember, 0, len(batch.Items))
	batchDirectories := make(map[string]string, len(batch.Items))
	for _, item := range batch.Items {
		var value ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &value); err != nil {
			return err
		}
		file := value.File
		if file.Directory.CID != "" {
			batchDirectories[file.Directory.CID] = file.Directory.Name
		}
		if item.Status == "ready" {
			members = append(members, ED2KSharePublishMember{DirectoryName: file.Directory.Name, DirectoryID: file.Directory.CID, File: file.File})
		}
	}
	if state.Deadline.IsZero() {
		state.Deadline = time.Now().Add(ed2kSharePublishDeadline)
	}
	if err := beforeWrite(); err != nil {
		batch.Status, batch.Stage, batch.Message = "attention", "account-changed", ed2kShareSafeError(err, "原主账号不可用")
		return s.saveED2KShareBatch(parent, batch, *state)
	}
	flat := state.Layout == ed2kShareFlatLayout
	rootName := "Cinema115-ED2K分享-" + batch.ID
	var rootSnapshot *ed2kSharePublishRootSnapshot
	if flat {
		rootName = ed2kShareRootName(batch.ID)
		if state.Publish.Code == "" && !state.Publish.Attempted {
			var err error
			rootSnapshot, err = s.prepareFlatED2KSharePublication(parent, ctx, batch, state, account, members, beforeWrite)
			if err != nil {
				if errors.Is(err, errED2KShareFlatPublishCheckpoint) {
					return err
				}
				if parent.Err() != nil {
					return nil
				}
				if errors.Is(err, errED2KShareFilePending) && time.Now().Before(state.Deadline) {
					batch.NextRunAt, batch.Message = ed2kShareNext(err), "正在核对分享目录和批量移动结果"
				} else {
					batch.Status, batch.Message = "attention", ed2kShareSafeError(err, "发布目录尚未确认，可继续本次任务核对")
				}
				return s.saveED2KShareBatch(parent, batch, *state)
			}
		}
	}
	var checkpointErr error
	checkpoint := func(checkCtx context.Context, publish ED2KSharePublishState) error {
		private := *state
		private.Publish = publish
		batch.ShareURL = publish.URL()
		checkpointErr = s.saveED2KShareBatch(checkCtx, batch, private)
		return checkpointErr
	}
	result, err := s.shares.PublishED2KShare(ctx, ED2KSharePublishInput{
		Account: account, DirectoryID: state.Root.CID, DirectoryName: rootName,
		Members: members, BatchDirectories: batchDirectories, Settings: settings, FlatWorkspace: flat, RootSnapshot: rootSnapshot,
	}, &state.Publish, checkpoint)
	if checkpointErr != nil {
		return checkpointErr
	}
	if parent.Err() != nil {
		return nil
	}
	batch.ShareURL = state.Publish.URL()
	if result != nil {
		batch.Written = result.Written
	}
	switch {
	case err == nil:
		state.Deadline = time.Time{}
		batch.Status, batch.Stage, batch.Message = "publishing", "cleanup", "115 分享和 STRM 已生成，正在回收工作目录"
		batch.NextRunAt = time.Now().UTC()
		if err := s.saveED2KShareBatch(parent, batch, *state); err != nil {
			return err
		}
		return s.cleanupED2KShare(parent, ctx, batch, state, account, beforeWrite)
	case errors.Is(err, ErrED2KShareCreationUncertain) || state.Publish.Attempted && state.Publish.Code == "":
		batch.Status, batch.Stage, batch.Message = "attention", "share-uncertain", "创建分享的结果未确认，请核对 115 分享记录"
	case errors.Is(err, errED2KSharePublishRootRead):
		if errors.Is(err, errED2KShareFilePending) && time.Now().Before(state.Deadline) {
			batch.NextRunAt, batch.Message = ed2kShareNext(err), "正在等待核对 115 工作目录"
		} else {
			batch.Status, batch.Message = "attention", errED2KSharePublishRootRead.Error()
		}
	case isED2KSharePublishPending(err) && time.Now().Before(state.Deadline):
		batch.NextRunAt, batch.Message = ed2kShareNext(err), "正在等待 115 分享快照完整"
		if state.Publish.Code == "" {
			batch.Message = "正在排队创建 115 分享"
		}
	default:
		batch.Status, batch.Message = "attention", ed2kShareSafeError(err, "分享或 STRM 生成未完成，可继续原任务")
	}
	return s.saveED2KShareBatch(parent, batch, *state)
}

func isED2KSharePublishPending(err error) bool {
	return errors.Is(err, p115.ErrShareSnapshotPending) || errors.Is(err, p115.ErrShareUnderReview) || !p115.CloudRequestRetryAt(err).IsZero()
}

func ed2kShareNext(err error) time.Time {
	next := time.Now().UTC().Add(30 * time.Second)
	if upstream := p115.CloudRequestRetryAt(err); upstream.After(next) {
		return upstream
	}
	return next
}

func ed2kShareSafeError(err error, fallback string) string {
	if errors.Is(err, ErrGenerationInput) {
		return strings.TrimPrefix(err.Error(), ErrGenerationInput.Error()+"：")
	}
	return fallback
}
