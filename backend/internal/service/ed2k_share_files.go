package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

var errED2KShareFilePending = errors.New("ED2K 分享文件尚未就绪")

const (
	ed2kShareFileSubmitPending = "submit_pending"
	ed2kShareFileWaiting       = "waiting"
	ed2kShareFileReady         = "ready"
	ed2kShareFileFailed        = "failed"
	ed2kShareFileRetry         = "retry"
	ed2kShareFileRemovePending = "remove_pending"
)

type ed2kShareFileDrive interface {
	CreateDirectory(context.Context, string, string, string) (string, error)
	ReadDirectory(context.Context, string, string) (p115.DriveDirectory, error)
	ReadDirectoryFiles(context.Context, string, string) (p115.DriveDirectory, []p115.ShareFile, error)
	PickCodeInstantInfo(context.Context, string, string) (*p115.DownloadInfo, error)
}

type ed2kShareDirectoryState struct {
	CID       string `json:"cid,omitempty"`
	Name      string `json:"name,omitempty"`
	Attempted bool   `json:"attempted,omitempty"`
}

type ed2kShareFileState struct {
	DeliveryPath string                  `json:"deliveryPath,omitempty"`
	RelayJobID   string                  `json:"relayJobId,omitempty"`
	RelayAttempt int                     `json:"relayAttempt,omitempty"`
	RelayMessage string                  `json:"relayMessage,omitempty"`
	Directory    ed2kShareDirectoryState `json:"directory"`
	Stage        string                  `json:"stage,omitempty"`
	ResultID     string                  `json:"resultId,omitempty"`
	File         p115.ShareFile          `json:"file"`
}

// advanceED2KShareDirectory 先保存建目录意图，回执未知时按同一父目录和确切名称核对空目录。
func advanceED2KShareDirectory(ctx context.Context, drive ed2kShareFileDrive, account P115Account, parentCID, name string, state *ed2kShareDirectoryState, beforeWrite func() error, save func() error) error {
	if state.CID != "" {
		directory, err := drive.ReadDirectory(ctx, state.CID, account.Cookie)
		if err != nil {
			return ed2kShareDirectoryReadError("核对 ED2K 分享目录", err)
		}
		return verifyED2KShareDirectory(directory, state.CID, parentCID, name)
	}
	parent, entries, err := drive.ReadDirectoryFiles(ctx, parentCID, account.Cookie)
	if err != nil {
		return ed2kShareDirectoryReadError("读取 ED2K 分享父目录", err)
	}
	if parent.CID != parentCID {
		return generationInputError("ED2K 分享父目录身份不一致")
	}
	var cid string
	for _, entry := range entries {
		if entry.Name != name {
			continue
		}
		if !state.Attempted || !entry.Directory || !organizeID(entry.ID) || entry.ID == "0" || cid != "" {
			return generationInputError("ED2K 分享目录名称冲突")
		}
		cid = entry.ID
	}
	if cid == "" {
		if state.Attempted {
			return fmt.Errorf("%w：建目录结果未确认，等待核对原目录", errED2KShareFilePending)
		}
		state.Attempted = true
		if err := save(); err != nil {
			state.Attempted = false
			return err
		}
		if err := beforeWrite(); err != nil {
			return resetED2KShareDirectoryAttempt(state, save, err)
		}
		cid, err = drive.CreateDirectory(ctx, parentCID, name, account.Cookie)
		if err != nil {
			var deferred *p115.CloudRequestDeferredError
			if errors.As(err, &deferred) {
				return resetED2KShareDirectoryAttempt(state, save, fmt.Errorf("%w：%w", errED2KShareFilePending, err))
			}
			return fmt.Errorf("%w：建目录结果未确认: %w", errED2KShareFilePending, err)
		}
	}
	if !organizeID(cid) || cid == "0" || cid == parentCID {
		return fmt.Errorf("%w：115 返回的目录编号无效", errED2KShareFilePending)
	}
	directory, files, err := drive.ReadDirectoryFiles(ctx, cid, account.Cookie)
	if err != nil {
		return fmt.Errorf("%w：核对新目录: %w", errED2KShareFilePending, err)
	}
	if err := verifyED2KShareDirectory(directory, cid, parentCID, name); err != nil {
		return err
	}
	if len(files) != 0 {
		return generationInputError("ED2K 分享工作目录已有其他条目")
	}
	state.CID, state.Name = cid, name
	if err := save(); err != nil {
		state.CID, state.Name = "", ""
		return err
	}
	return nil
}

func ed2kShareDirectoryReadError(operation string, err error) error {
	var httpErr *p115.HTTPError
	transientHTTP := errors.As(err, &httpErr) && (httpErr.Status == 405 || httpErr.Status == 429 || httpErr.Status >= 500)
	if !p115.CloudRequestRetryAt(err).IsZero() || CloudDownloadUncertain(err) || transientHTTP {
		return fmt.Errorf("%w：%s: %w", errED2KShareFilePending, operation, err)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func resetED2KShareDirectoryAttempt(state *ed2kShareDirectoryState, save func() error, cause error) error {
	state.Attempted = false
	if err := save(); err != nil {
		state.Attempted = true
		return err
	}
	return cause
}

func verifyED2KShareDirectory(directory p115.DriveDirectory, cid, parentCID, name string) error {
	if !organizeID(cid) || cid == "0" || cid == parentCID || directory.CID != cid || directory.ParentCID != parentCID || directory.Name != name {
		return generationInputError("ED2K 分享工作目录身份或归属不一致")
	}
	return nil
}

func ed2kShareFileDirectoryName(claim strm.ED2K) string {
	// 旧非平铺任务先截取 90 字符再去首尾点空格，恢复核验沿用原设备名集合。
	raw := []rune(cleanSTRMPart(strings.TrimSuffix(claim.Name, path.Ext(claim.Name))))
	name := strings.Trim(string(raw[:min(len(raw), 90)]), ". ")
	if name == "" {
		name = "未命名"
	}
	base, _, _ := strings.Cut(name, ".")
	if legacySTRMDevice(strings.ToUpper(base)) {
		name = "_" + name
	}
	stem := []rune(name)
	return string(stem[:min(len(stem), 48)]) + " - " + claim.Hash
}

// advanceED2KShareFile 将一条 ED2K 离线限制在其独立子目录，按任务结果和网盘元数据核验文件。
func advanceED2KShareFile(ctx context.Context, drive ed2kShareFileDrive, cloud ED2KTaskReader, downloads *CloudDownloadService, account P115Account, batchCID string, claim strm.ED2K, state *ed2kShareFileState, beforeWrite func() error, save func() error) error {
	if !organizeID(batchCID) || batchCID == "0" {
		return generationInputError("ED2K 分享批次目录编号无效")
	}
	switch state.Stage {
	case ed2kShareFileReady:
		return nil
	case ed2kShareFileFailed:
		return errED2KCloudFailed
	case "", ed2kShareFileRetry, ed2kShareFileRemovePending:
		if state.Directory.CID == "" && state.Stage != "" {
			return generationInputError("ED2K 失败离线记录缺少本批目标目录")
		}
		return submitED2KShareFile(ctx, drive, cloud, downloads, account, batchCID, claim, state, beforeWrite, save)
	case ed2kShareFileSubmitPending, ed2kShareFileWaiting:
	default:
		return generationInputError("ED2K 分享文件阶段无效")
	}
	if !organizeID(state.Directory.CID) || state.Directory.CID == "0" || state.Directory.CID == batchCID {
		return generationInputError("ED2K 原离线任务缺少本批目标目录")
	}
	task, err := cloud.InspectED2KTask(ctx, account.Cookie, claim.Hash)
	if err != nil {
		return fmt.Errorf("%w：读取离线任务: %w", errED2KShareFilePending, err)
	}
	if !task.Present {
		return fmt.Errorf("%w：尚未找到本次离线任务", errED2KShareFilePending)
	}
	if task.Hash != claim.Hash || task.TargetCID != "" && task.TargetCID != state.Directory.CID {
		return generationInputError("同一 ED2K 离线任务不属于本次分享目录")
	}
	switch task.State {
	case "failed":
		if state.Stage != ed2kShareFileWaiting || task.TargetCID != state.Directory.CID {
			return generationInputError("115 离线已失败，但未确认原提交回执或本批目标目录，仅可核对原任务")
		}
		if err := saveED2KShareFileStage(state, ed2kShareFileFailed, save); err != nil {
			return err
		}
		return errED2KCloudFailed
	case "downloading":
		return fmt.Errorf("%w：115 云下载中", errED2KShareFilePending)
	case "completed":
	default:
		return fmt.Errorf("%w：115 离线任务状态尚未确认", errED2KShareFilePending)
	}
	file, err := readED2KShareFile(ctx, drive, account, batchCID, claim, state.Directory.CID, task.ResultID)
	if err != nil {
		return err
	}
	previous := *state
	state.Stage, state.ResultID, state.File = ed2kShareFileReady, task.ResultID, file
	if err := save(); err != nil {
		*state = previous
		return err
	}
	return nil
}

func submitED2KShareFile(ctx context.Context, drive ed2kShareFileDrive, cloud ED2KTaskReader, downloads *CloudDownloadService, account P115Account, batchCID string, claim strm.ED2K, state *ed2kShareFileState, beforeWrite func() error, save func() error) error {
	ctx, cancel := context.WithTimeout(ctx, CloudDownloadTimeout)
	defer cancel()
	resource := p115.CloudResource{Protocol: "ed2k", Hash: claim.Hash}
	release, err := downloads.acquireDirectResources(ctx, account, []p115.CloudResource{resource})
	if err != nil {
		if errors.Is(err, ErrCloudTaskBusy) {
			return fmt.Errorf("%w：%w", errED2KShareFilePending, err)
		}
		return err
	}
	defer release()
	name := ed2kShareFileDirectoryName(claim)
	if state.Directory.CID == "" {
		// 创建或找回目录时已在本次资源锁内核对目录身份与内容。
		if err := advanceED2KShareDirectory(ctx, drive, account, batchCID, name, &state.Directory, beforeWrite, save); err != nil {
			return err
		}
	} else {
		directory, files, err := drive.ReadDirectoryFiles(ctx, state.Directory.CID, account.Cookie)
		if err != nil {
			return fmt.Errorf("%w：读取本次离线目录: %w", errED2KShareFilePending, err)
		}
		if err := verifyED2KShareDirectory(directory, state.Directory.CID, batchCID, name); err != nil {
			return err
		}
		if len(files) != 0 {
			return generationInputError("本次离线目录已有其他条目")
		}
	}
	task, err := cloud.InspectED2KTask(ctx, account.Cookie, claim.Hash)
	if err != nil {
		return fmt.Errorf("%w：查询是否已有相同离线任务: %w", errED2KShareFilePending, err)
	}
	if task.Present {
		if state.Stage == "" || task.Hash != claim.Hash || task.TargetCID != state.Directory.CID || task.State != "failed" {
			return generationInputError("115 已存在相同 ED2K 离线任务，无法确认可重试本次分享的失败记录")
		}
		if state.Stage == ed2kShareFileRemovePending {
			return fmt.Errorf("%w：原失败记录仍存在，继续核对移除结果", errED2KShareFilePending)
		}
		return removeED2KShareFailedTask(ctx, downloads.Client, account, claim.Hash, state, beforeWrite, save)
	}
	previous := state.Stage
	if err := saveED2KShareFileStage(state, ed2kShareFileSubmitPending, save); err != nil {
		return err
	}
	if err := beforeWrite(); err != nil {
		return restoreED2KShareFileStage(state, previous, save, err)
	}
	link := ed2kLink(model.ED2KSTRMResource{Hash: claim.Hash, Size: claim.Size, Name: claim.Name})
	if err := downloads.addDirectURL(ctx, account.Cookie, link, state.Directory.CID); err != nil {
		var deferred *p115.CloudRequestDeferredError
		if errors.As(err, &deferred) {
			// 限速门在请求发送前明确拒绝，可恢复待提交阶段。
			return restoreED2KShareFileStage(state, previous, save, fmt.Errorf("%w：%w", errED2KShareFilePending, err))
		}
		if errors.Is(err, p115.ErrCloudSubmissionRejected) || errors.Is(err, p115.ErrCloudInput) {
			return restoreED2KShareFileStage(state, previous, save, err)
		}
		return fmt.Errorf("%w：离线提交结果未确认: %w", errED2KShareFilePending, err)
	}
	if err := saveED2KShareFileStage(state, ed2kShareFileWaiting, save); err != nil {
		return err
	}
	return fmt.Errorf("%w：已提交 115 云下载", errED2KShareFilePending)
}

// removeED2KShareFailedTask 只由已确认本批失败记录和用户重试授权的分支调用。
func removeED2KShareFailedTask(ctx context.Context, client CloudURLAdder, account P115Account, hash string, state *ed2kShareFileState, beforeWrite func() error, save func() error) error {
	if err := saveED2KShareFileStage(state, ed2kShareFileRemovePending, save); err != nil {
		return err
	}
	if err := beforeWrite(); err != nil {
		return restoreED2KShareFileStage(state, ed2kShareFileRetry, save, err)
	}
	if err := client.DeleteTaskKeepFiles(ctx, account.Cookie, hash); err != nil {
		var deferred *p115.CloudRequestDeferredError
		if errors.As(err, &deferred) {
			return restoreED2KShareFileStage(state, ed2kShareFileRetry, save, fmt.Errorf("%w：%w", errED2KShareFilePending, err))
		}
		return fmt.Errorf("%w：移除原失败记录的结果未确认: %w", errED2KShareFilePending, err)
	}
	return fmt.Errorf("%w：正在确认原失败离线记录已移除", errED2KShareFilePending)
}

func restoreED2KShareFileStage(state *ed2kShareFileState, stage string, save func() error, cause error) error {
	if err := saveED2KShareFileStage(state, stage, save); err != nil {
		return err
	}
	return cause
}

func saveED2KShareFileStage(state *ed2kShareFileState, stage string, save func() error) error {
	previous := state.Stage
	state.Stage = stage
	if err := save(); err != nil {
		state.Stage = previous
		return err
	}
	return nil
}

// readED2KShareFile 只接受通向唯一视频的一条目录路径，防止分享包含批次之外的文件。
func readED2KShareFile(ctx context.Context, drive ed2kShareFileDrive, account P115Account, batchCID string, claim strm.ED2K, directoryCID, resultID string) (p115.ShareFile, error) {
	if resultID == "" {
		return p115.ShareFile{}, fmt.Errorf("%w：115 尚未提供结果编号", errED2KShareFilePending)
	}
	cid, parent, name := directoryCID, batchCID, ed2kShareFileDirectoryName(claim)
	matchedResult := false
	for depth := 0; depth <= 3; depth++ {
		directory, entries, err := drive.ReadDirectoryFiles(ctx, cid, account.Cookie)
		if err != nil {
			return p115.ShareFile{}, fmt.Errorf("%w：读取离线结果目录: %w", errED2KShareFilePending, err)
		}
		if err := verifyED2KShareDirectory(directory, cid, parent, name); err != nil {
			return p115.ShareFile{}, err
		}
		matchedResult = matchedResult || resultID == cid
		if len(entries) == 0 {
			return p115.ShareFile{}, fmt.Errorf("%w：离线文件尚未落盘", errED2KShareFilePending)
		}
		if len(entries) != 1 || !organizeID(entries[0].ID) || entries[0].ID == "0" {
			return p115.ShareFile{}, generationInputError("离线结果目录无法核对为唯一视频")
		}
		file := entries[0]
		if file.Directory {
			cid, parent, name = file.ID, cid, file.Name
			continue
		}
		if !matchedResult && file.ID != resultID {
			return p115.ShareFile{}, generationInputError("离线任务结果编号不在本次分享目录中")
		}
		if file.Size != claim.Size || !strings.EqualFold(path.Ext(file.Name), path.Ext(claim.Name)) {
			return p115.ShareFile{}, generationInputError("离线文件大小或视频格式与 ED2K 链接不一致")
		}
		if file.PickCode == "" || !validMaterialHash(file.SHA1) {
			return p115.ShareFile{}, fmt.Errorf("%w：落盘文件身份资料尚未齐全", errED2KShareFilePending)
		}
		if claim.SHA1 != "" && !strings.EqualFold(claim.SHA1, file.SHA1) {
			return p115.ShareFile{}, generationInputError("离线文件 SHA1 与已知内容身份不一致")
		}
		info, err := drive.PickCodeInstantInfo(ctx, file.PickCode, account.Cookie)
		if err != nil {
			return p115.ShareFile{}, fmt.Errorf("%w：核对落盘视频: %w", errED2KShareFilePending, err)
		}
		if info == nil || info.FileID != file.ID || info.Size != file.Size || info.Name != file.Name || !strings.EqualFold(info.SHA1, file.SHA1) {
			return p115.ShareFile{}, generationInputError("离线文件身份核验失败")
		}
		return p115.ShareFile{ID: file.ID, Name: file.Name, Size: file.Size, SHA1: strings.ToUpper(file.SHA1)}, nil
	}
	return p115.ShareFile{}, generationInputError("ED2K 分享离线结果目录层级超出范围")
}
