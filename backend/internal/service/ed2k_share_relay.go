package service

import (
	"context"
	"fmt"
	"strings"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

func (s *ED2KShareService) advanceShareRelay(ctx context.Context, batch *model.ED2KShareBatch, a P115Account, claim strm.ED2K, file *ed2kShareFileState, cid, name string, cachedDir **p115.DriveDirectory, beforeWrite, save func() error) error {
	if s.Relay == nil {
		return generationInputError("中转服务尚未就绪，请核对原任务")
	}
	if file.RelayJobID == "" {
		index := -1
		for i, it := range batch.Items {
			if it.ID == claim.Hash {
				index = i
				break
			}
		}
		if index < 0 {
			return generationInputError("分享文件不属于当前批次")
		}
		var dir p115.DriveDirectory
		if cachedDir != nil && *cachedDir != nil && (*cachedDir).CID == cid {
			dir = **cachedDir
		} else {
			var err error
			dir, err = s.drive.ReadDirectory(ctx, cid, a.Cookie)
			if err != nil {
				return errED2KShareFilePending
			}
			var state ed2kShareBatchState
			if err := readED2KSharePrivate(batch.Private, &state); err != nil {
				return err
			}
			parent := state.StagingParentCID
			if parent == "" {
				parent = "0"
			}
			if err := verifyED2KShareDirectory(dir, cid, parent, name); err != nil {
				return err
			}
			if cachedDir != nil {
				copied := dir
				*cachedDir = &copied
			}
		}
		file.Directory = ed2kShareDirectoryState{CID: cid, Name: name}
		file.Stage = "relay_wait"
		if err := save(); err != nil {
			return err
		}
		if err := beforeWrite(); err != nil {
			return err
		}
		j, err := s.Relay.Submit(ctx, ED2KRelayInput{SourceModule: "ed2k_share", RequestKey: fmt.Sprintf("ed2k-share:%s:%d:%d", batch.ID, index, file.RelayAttempt), RawURL: batch.Items[index].Link, PrimaryAccountID: a.ID, PrimaryRevision: a.Revision, PrimaryTargetCID: cid, PrimaryTargetPath: dir.Path})
		if err != nil {
			return generationInputError("未能确认中转入队，请核对原批次")
		}
		file.RelayJobID = j.ID
		if err := save(); err != nil {
			return err
		}
	}
	j, err := s.Relay.Get(ctx, file.RelayJobID)
	if err != nil {
		file.RelayMessage = "等待核对原中转任务"
		return errED2KShareFilePending
	}
	file.Stage = "relay_wait"
	file.RelayMessage = relayProgress(j)
	switch j.Status {
	case "running", "queued":
		return errED2KShareFilePending
	case "completed":
		if !verifiedRelayDelivery(j, "ed2k_share", claim.Hash, claim.Size, a.ID, a.UID, cid) || j.Name != claim.Name {
			return generationInputError("中转交付与分享目标不一致")
		}
		for _, item := range batch.Items {
			if item.ID == claim.Hash {
				continue
			}
			var other ed2kShareItemState
			if err := readED2KSharePrivate(item.Private, &other); err != nil {
				return err
			}
			if other.File.File.ID == j.DeliveredFileID {
				return generationInputError("同一网盘视频已被本批其他 ED2K 链接认领")
			}
		}
		file.Stage, file.ResultID = ed2kShareFileReady, j.DeliveredFileID
		file.File = relayShareFile(j)
		return save()
	case "attention":
		file.Stage = "relay_attention"
		return generationInputError(file.RelayMessage)
	default:
		return generationInputError(file.RelayMessage)
	}
}

// 仅单文件分享首次投递可独占新建的批次根目录，重投和多文件暂存均不能凭同名认领。
func (s *ED2KRelayService) exclusiveShareTarget(ctx context.Context, j *model.ED2KRelayJob, a P115Account, dir p115.DriveDirectory) bool {
	id, ok := strings.CutPrefix(dir.Name, ed2kShareRootName(""))
	if !ok || dir.ParentCID != "0" || j.RequestKey != DirectLinkKey("ed2k-relay", fmt.Sprintf("ed2k-share:%s:0:0", id)) {
		return false
	}
	batch, err := s.store.GetED2KShareBatch(ctx, id)
	if err != nil || batch.Finished || batch.AccountID != a.ID || batch.UID != a.UID || len(batch.Items) != 1 || batch.Items[0].ID != j.ED2KHash || batch.Items[0].Size != j.Size {
		return false
	}
	var state ed2kShareBatchState
	return readED2KSharePrivate(batch.Private, &state) == nil && state.CredentialScope == ed2kShareCredentialScope(a) &&
		state.Layout == ed2kShareFlatLayout && state.StagingParentCID == "" && state.Root.Attempted && state.Root.CID == dir.CID && state.Root.Name == dir.Name
}

func relayShareFile(j model.ED2KRelayJob) p115.ShareFile {
	return p115.ShareFile{ID: j.DeliveredFileID, Name: j.DeliveredName, Size: j.Size, SHA1: j.DeliveredSHA1, PickCode: j.DeliveredPickCode}
}
