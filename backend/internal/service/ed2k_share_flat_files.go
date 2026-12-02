package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

// advanceFlatED2KShareFile 将批次视频直接下载到同一个工作目录。
func (s *ED2KShareService) advanceFlatED2KShareFile(ctx context.Context, batch *model.ED2KShareBatch, account P115Account, parentCID, directoryName string, claim strm.ED2K, file *ed2kShareFileState, snapshot **p115.SharePage, target func() (string, error), beforeWrite, save func() error) error {
	switch file.Stage {
	case ed2kShareFileReady:
		return nil
	case ed2kShareFileFailed:
		return errED2KCloudFailed
	case "", ed2kShareFileRetry, ed2kShareFileRemovePending, ed2kShareFileWaiting, ed2kShareFileSubmitPending:
	default:
		return generationInputError("ED2K 分享文件阶段无效")
	}
	cid := file.Directory.CID
	if cid != "" && (!organizeID(cid) || cid == "0" || cid == parentCID || file.Directory.Name != directoryName) ||
		cid == "" && (file.Stage == ed2kShareFileRetry || file.Stage == ed2kShareFileWaiting || file.Stage == ed2kShareFileSubmitPending) {
		return generationInputError("ED2K 离线任务缺少有效的批次目标目录")
	}
	if file.Stage == ed2kShareFileWaiting || file.Stage == ed2kShareFileSubmitPending {
		return s.awaitFlatED2KShareFile(ctx, batch, account, parentCID, claim, file, snapshot, save)
	}
	ctx, cancel := context.WithTimeout(ctx, CloudDownloadTimeout)
	defer cancel()
	resource := p115.CloudResource{Protocol: "ed2k", Hash: claim.Hash}
	release, err := s.downloads.acquireDirectResources(ctx, account, []p115.CloudResource{resource})
	if err != nil {
		if errors.Is(err, ErrCloudTaskBusy) {
			return fmt.Errorf("%w：%w", errED2KShareFilePending, err)
		}
		return err
	}
	defer release()

	task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, claim.Hash)
	if err != nil {
		return fmt.Errorf("%w：查询是否已有相同离线任务: %w", errED2KShareFilePending, err)
	}
	if task.Present {
		return s.handleFlatED2KShareTaskConflict(ctx, batch, account, claim, file, task, beforeWrite, save)
	}
	if cid == "" {
		cid, err = target()
		if err != nil {
			return err
		}
		if !organizeID(cid) || cid == "0" || cid == parentCID {
			return generationInputError("ED2K 分享批次目录编号无效")
		}
	}
	directory := ed2kShareDirectoryState{CID: cid, Name: directoryName, Attempted: true}
	page, err := readFlatED2KShareDirectory(ctx, s.drive, account, parentCID, directory, snapshot)
	if err != nil {
		return err
	}
	for _, entry := range page.Files {
		if strings.EqualFold(entry.Name, claim.Name) {
			return generationInputError("ED2K 批次目录已存在同名条目，请核对后重试")
		}
	}
	previous := *file
	file.Directory, file.Stage = directory, ed2kShareFileSubmitPending
	if err := save(); err != nil {
		*file = previous
		return err
	}
	if err := beforeWrite(); err != nil {
		return restoreED2KShareFileStage(file, previous.Stage, save, err)
	}
	link := ed2kLink(model.ED2KSTRMResource{Hash: claim.Hash, Size: claim.Size, Name: claim.Name})
	if err := s.downloads.addDirectURL(ctx, account.Cookie, link, cid); err != nil {
		var deferred *p115.CloudRequestDeferredError
		if errors.As(err, &deferred) {
			return restoreED2KShareFileStage(file, previous.Stage, save, fmt.Errorf("%w：%w", errED2KShareFilePending, err))
		}
		if errors.Is(err, p115.ErrCloudSubmissionRejected) || errors.Is(err, p115.ErrCloudInput) {
			return restoreED2KShareFileStage(file, previous.Stage, save, err)
		}
		return fmt.Errorf("%w：离线提交结果未确认: %w", errED2KShareFilePending, err)
	}
	if err := saveED2KShareFileStage(file, ed2kShareFileWaiting, save); err != nil {
		return err
	}
	return fmt.Errorf("%w：已提交 115 云下载", errED2KShareFilePending)
}

func (s *ED2KShareService) handleFlatED2KShareTaskConflict(ctx context.Context, batch *model.ED2KShareBatch, account P115Account, claim strm.ED2K, file *ed2kShareFileState, task p115.ED2KTaskObservation, beforeWrite, save func() error) error {
	if task.Hash != claim.Hash {
		return generationInputError("115 返回的 ED2K 离线任务哈希不一致")
	}
	if file.Stage == ed2kShareFileRemovePending {
		return fmt.Errorf("%w：原离线记录仍存在，继续核对移除结果", errED2KShareFilePending)
	}
	var replace bool
	if cid := file.Directory.CID; cid != "" && (task.TargetCID == cid || task.TargetCID == "" && task.ResultID == cid) {
		replace = file.Stage == ed2kShareFileRetry && task.State == "failed" && task.TargetCID == cid
	} else if task.State == "completed" || task.State == "failed" {
		var err error
		replace, err = s.canReplaceRecycledED2KTask(ctx, *batch, claim.Size, task)
		if err != nil {
			return fmt.Errorf("%w：核对原离线任务归属: %w", errED2KShareFilePending, err)
		}
	}
	if !replace {
		return generationInputError("115 已存在相同 ED2K 离线任务，无法确认是本批失败任务或已回收的 Cinema115 批次")
	}
	previous := file.Stage
	if err := saveED2KShareFileStage(file, ed2kShareFileRemovePending, save); err != nil {
		return err
	}
	if err := beforeWrite(); err != nil {
		return restoreED2KShareFileStage(file, previous, save, err)
	}
	if err := s.downloads.Client.DeleteTaskKeepFiles(ctx, account.Cookie, claim.Hash); err != nil {
		var deferred *p115.CloudRequestDeferredError
		if errors.As(err, &deferred) {
			return restoreED2KShareFileStage(file, previous, save, fmt.Errorf("%w：%w", errED2KShareFilePending, err))
		}
		return fmt.Errorf("%w：移除原离线记录的结果未确认: %w", errED2KShareFilePending, err)
	}
	return fmt.Errorf("%w：正在确认原离线记录已移除", errED2KShareFilePending)
}

func (s *ED2KShareService) awaitFlatED2KShareFile(ctx context.Context, batch *model.ED2KShareBatch, account P115Account, parentCID string, claim strm.ED2K, file *ed2kShareFileState, snapshot **p115.SharePage, save func() error) error {
	task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, claim.Hash)
	if err != nil {
		return fmt.Errorf("%w：读取离线任务: %w", errED2KShareFilePending, err)
	}
	if !task.Present {
		return fmt.Errorf("%w：尚未找到本次离线任务", errED2KShareFilePending)
	}
	cid := file.Directory.CID
	if task.Hash != claim.Hash || task.TargetCID != "" && task.TargetCID != cid {
		return generationInputError("同一 ED2K 离线任务不属于本次分享目录")
	}
	switch task.State {
	case "failed":
		if file.Stage != ed2kShareFileWaiting || task.TargetCID != cid {
			return generationInputError("115 离线已失败，但未确认原提交回执或本批目标目录，仅可核对原任务")
		}
		if err := saveED2KShareFileStage(file, ed2kShareFileFailed, save); err != nil {
			return err
		}
		return errED2KCloudFailed
	case "downloading":
		return fmt.Errorf("%w：115 云下载中", errED2KShareFilePending)
	case "completed":
	default:
		return fmt.Errorf("%w：115 离线任务状态尚未确认", errED2KShareFilePending)
	}
	result, err := readFlatED2KShareResult(ctx, s.drive, account, parentCID, file.Directory, claim, task.ResultID, snapshot)
	if err != nil {
		return err
	}
	for _, item := range batch.Items {
		if item.ID == claim.Hash {
			continue
		}
		var state ed2kShareItemState
		if err := readED2KSharePrivate(item.Private, &state); err != nil {
			return err
		}
		if state.File.Stage == ed2kShareFileReady && state.File.File.ID == result.ID {
			return generationInputError("同一网盘视频已被本批其他 ED2K 链接认领")
		}
	}
	previous := *file
	file.Stage, file.ResultID, file.File = ed2kShareFileReady, task.ResultID, result
	if err := save(); err != nil {
		*file = previous
		return err
	}
	return nil
}

func readFlatED2KShareResult(ctx context.Context, drive ed2kShareFileDrive, account P115Account, parentCID string, wanted ed2kShareDirectoryState, claim strm.ED2K, resultID string, snapshot **p115.SharePage) (p115.ShareFile, error) {
	if resultID == "" {
		return p115.ShareFile{}, fmt.Errorf("%w：115 尚未提供结果编号", errED2KShareFilePending)
	}
	if !organizeID(resultID) || resultID == "0" {
		return p115.ShareFile{}, generationInputError("115 离线任务结果编号无效")
	}
	page, err := readFlatED2KShareDirectory(ctx, drive, account, parentCID, wanted, snapshot)
	if err != nil {
		return p115.ShareFile{}, err
	}
	var matched p115.ShareFile
	for _, entry := range page.Files {
		if resultID == wanted.CID {
			if entry.Name != claim.Name || entry.Size != claim.Size {
				continue
			}
		} else if entry.ID != resultID {
			continue
		}
		if entry.Directory || entry.Name != claim.Name || entry.Size != claim.Size || !organizeID(entry.ID) || entry.ID == "0" || entry.ID == wanted.CID || matched.ID != "" {
			return p115.ShareFile{}, generationInputError("批次目录中的 ED2K 离线视频无法唯一核对")
		}
		matched = entry
	}
	if matched.ID == "" || matched.SHA1 == "" {
		return p115.ShareFile{}, fmt.Errorf("%w：离线文件尚未落盘或缺少 SHA1", errED2KShareFilePending)
	}
	if !validMaterialHash(matched.SHA1) || claim.SHA1 != "" && !strings.EqualFold(claim.SHA1, matched.SHA1) {
		return p115.ShareFile{}, generationInputError("离线文件 SHA1 与已知内容身份不一致")
	}
	return p115.ShareFile{ID: matched.ID, Name: matched.Name, Size: matched.Size, SHA1: strings.ToUpper(matched.SHA1)}, nil
}

// readFlatED2KShareDirectory 只有核对归属的完整目录可供本轮各文件复用。
func readFlatED2KShareDirectory(ctx context.Context, drive ed2kShareFileDrive, account P115Account, parentCID string, wanted ed2kShareDirectoryState, snapshot **p115.SharePage) (*p115.SharePage, error) {
	uid := p115.CookieUserID(account.Cookie)
	if uid == "" {
		return nil, generationInputError("ED2K 分享的主账号 UID 无法核验")
	}
	if *snapshot == nil {
		directory, entries, err := drive.ReadDirectoryFiles(ctx, wanted.CID, account.Cookie)
		if err != nil {
			return nil, fmt.Errorf("%w：读取 ED2K 批次目录: %w", errED2KShareFilePending, err)
		}
		if err := verifyED2KShareDirectory(directory, wanted.CID, parentCID, wanted.Name); err != nil {
			return nil, err
		}
		*snapshot = &p115.SharePage{OwnerID: uid, Files: entries, Count: len(entries)}
	}
	page := *snapshot
	if page.OwnerID != uid || page.Offset != 0 || page.Count != len(page.Files) {
		return nil, generationInputError("ED2K 批次目录快照的归属或分页不完整")
	}
	return page, nil
}
