package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

var errED2KShareFlatPublishCheckpoint = errors.New("保存 ED2K 平铺分享检查点失败")

type ed2kShareBatchMover interface {
	MoveEntriesBatch(context.Context, []string, string, string) error
}

type ed2kSharePublishRootSnapshot struct {
	directory p115.DriveDirectory
	entries   []p115.ShareFile
}

func readED2KSharePublishRoot(ctx context.Context, reader ed2kSharePublishRootReader, cookie, cid, name string) (*ed2kSharePublishRootSnapshot, error) {
	directory, entries, err := reader.ReadDirectoryFiles(ctx, cid, cookie)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errED2KSharePublishRootRead, ed2kShareDirectoryReadError("核对批次工作目录", err))
	}
	if err := verifyED2KShareDirectory(directory, cid, "0", name); err != nil {
		return nil, err
	}
	return &ed2kSharePublishRootSnapshot{directory: directory, entries: entries}, nil
}

// prepareFlatED2KSharePublication 将多条离线结果中的选定文件集中到同一个网盘目录。
func (s *ED2KShareService) prepareFlatED2KSharePublication(parent, ctx context.Context, batch *model.ED2KShareBatch, state *ed2kShareBatchState, account P115Account, members []ED2KSharePublishMember, beforeWrite func() error) (*ed2kSharePublishRootSnapshot, error) {
	if len(members) == 1 && state.StagingParentCID == "" {
		return nil, nil
	}
	if len(members) == 0 || !organizeID(state.StagingParentCID) ||
		!organizeID(state.Staging.CID) || state.Staging.CID == "0" || state.Staging.CID == state.Root.CID || state.Staging.CID == state.StagingParentCID {
		return nil, generationInputError("ED2K 分享缺少有效的离线暂存目录")
	}
	rootName := ed2kShareRootName(batch.ID)
	if err := validateED2KShareFileIdentities(members); err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(members))
	for _, member := range members {
		name := strings.ToLower(member.File.Name)
		if names[name] {
			return nil, generationInputError("ED2K 落盘文件存在同名，无法平铺到工作目录")
		}
		names[name] = true
	}
	save := func() error {
		if err := s.saveED2KShareBatch(parent, batch, *state); err != nil {
			return fmt.Errorf("%w: %w", errED2KShareFlatPublishCheckpoint, err)
		}
		return nil
	}
	savePending := func(ids []string) error {
		previous := state.MovePending
		state.MovePending = ids
		if err := save(); err != nil {
			state.MovePending = previous
			return err
		}
		return nil
	}
	var root *ed2kSharePublishRootSnapshot
	if state.Root.CID == "" {
		if len(state.MovePending) != 0 {
			return nil, generationInputError("ED2K 文件移动记录缺少原工作目录")
		}
		if err := advanceED2KShareDirectory(ctx, s.drive, account, "0", rootName, &state.Root, beforeWrite, save); err != nil {
			return nil, err
		}
		// 目录身份和空目录内容已由建目录流程核对。
		root = &ed2kSharePublishRootSnapshot{directory: p115.DriveDirectory{CID: state.Root.CID, ParentCID: "0", Name: rootName}}
	} else {
		var err error
		root, err = readED2KSharePublishRoot(ctx, s.drive, account.Cookie, state.Root.CID, rootName)
		if err != nil {
			return nil, err
		}
	}
	want := ed2kShareFlatWorkspaceFiles(members)
	present, err := checkedED2KShareFlatWorkspace(root.entries, want, true)
	if err != nil {
		return nil, err
	}
	if len(state.MovePending) != 0 {
		if err := verifyED2KSharePendingMove(state.MovePending, present, want); err != nil {
			return nil, err
		}
		if err := savePending(nil); err != nil {
			return nil, err
		}
	}
	if len(present) == len(want) {
		return root, nil
	}
	mover, ok := s.drive.(ed2kShareBatchMover)
	if !ok {
		return nil, generationInputError("115 网盘服务未提供批量移动")
	}
	ids, err := s.ed2kShareUnmovedIDs(ctx, batch.ID, state, account, members, want, present)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(ids); start += p115.DriveMutationBatchLimit {
		chunk := make([]string, 0, p115.DriveMutationBatchLimit)
		for _, id := range ids[start:min(start+p115.DriveMutationBatchLimit, len(ids))] {
			if !present[id] {
				chunk = append(chunk, id)
			}
		}
		if len(chunk) == 0 {
			continue
		}
		if err := savePending(chunk); err != nil {
			return nil, err
		}
		if err := beforeWrite(); err != nil {
			if saveErr := savePending(nil); saveErr != nil {
				return nil, saveErr
			}
			return nil, err
		}
		if err := mover.MoveEntriesBatch(ctx, chunk, state.Root.CID, account.Cookie); err != nil {
			var deferred *p115.CloudRequestDeferredError
			if errors.As(err, &deferred) {
				if saveErr := savePending(nil); saveErr != nil {
					return nil, saveErr
				}
				return nil, fmt.Errorf("%w：ED2K 文件移动已延后: %w", errED2KShareFilePending, err)
			}
			return nil, fmt.Errorf("%w：文件移动结果尚未确认: %w", errED2KShareFilePending, err)
		}
		root, err = readED2KSharePublishRoot(ctx, s.drive, account.Cookie, state.Root.CID, rootName)
		if err != nil {
			return nil, err
		}
		present, err = checkedED2KShareFlatWorkspace(root.entries, want, true)
		if err != nil {
			return nil, err
		}
		if err := verifyED2KSharePendingMove(chunk, present, want); err != nil {
			return nil, err
		}
		if err := savePending(nil); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func (s *ED2KShareService) ed2kShareUnmovedIDs(ctx context.Context, batchID string, state *ed2kShareBatchState, account P115Account, members []ED2KSharePublishMember, want map[string]p115.ShareFile, present map[string]bool) ([]string, error) {
	staging := state.Staging
	directory, entries, err := s.drive.ReadDirectoryFiles(ctx, staging.CID, account.Cookie)
	if err != nil {
		return nil, ed2kShareDirectoryReadError("核对 ED2K 离线暂存目录", err)
	}
	if err := verifyED2KShareDirectory(directory, staging.CID, state.StagingParentCID, ed2kShareStagingName(batchID)); err != nil {
		return nil, err
	}
	source, err := checkedED2KShareFlatWorkspace(entries, want, false)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(members)-len(present))
	for _, member := range members {
		if present[member.File.ID] {
			continue
		}
		if member.DirectoryID != directory.CID || member.DirectoryName != directory.Name || !source[member.File.ID] {
			return nil, generationInputError("ED2K 离线暂存目录中的待移动文件已变化")
		}
		ids = append(ids, member.File.ID)
	}
	return ids, nil
}

func verifyED2KSharePendingMove(ids []string, present map[string]bool, want map[string]p115.ShareFile) error {
	for _, id := range ids {
		if _, ok := want[id]; !ok {
			return generationInputError("ED2K 文件移动记录含有未知条目")
		}
		if !present[id] {
			return fmt.Errorf("%w：等待核对已提交的 ED2K 文件移动", errED2KShareFilePending)
		}
	}
	return nil
}

func ed2kShareFlatWorkspaceFiles(members []ED2KSharePublishMember) map[string]p115.ShareFile {
	files := make(map[string]p115.ShareFile, len(members))
	for _, member := range members {
		files[member.File.ID] = member.File
	}
	return files
}

func checkedED2KShareFlatWorkspace(entries []p115.ShareFile, want map[string]p115.ShareFile, rejectExtra bool) (map[string]bool, error) {
	present := make(map[string]bool, len(want))
	for _, entry := range entries {
		expected, ok := want[entry.ID]
		if !ok && !rejectExtra {
			continue
		}
		if !ok || entry.Directory || present[entry.ID] || ed2kShareIdentity(entry) != ed2kShareIdentity(expected) {
			return nil, generationInputError("ED2K 工作目录中的文件身份或清单已变化")
		}
		present[entry.ID] = true
	}
	return present, nil
}

func matchesED2KShareFlatWorkspace(entries []p115.ShareFile, members []ED2KSharePublishMember) bool {
	if len(members) == 0 || len(entries) != len(members) || validateED2KShareFileIdentities(members) != nil {
		return false
	}
	_, err := checkedED2KShareFlatWorkspace(entries, ed2kShareFlatWorkspaceFiles(members), true)
	return err == nil
}
