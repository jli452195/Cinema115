package service

import (
	"context"
	"fmt"
	"path"
	"strings"

	"strm115/backend/internal/client/p115"
)

func media115SameSHA1(e MediaOrganizeEntry, target p115.ShareFile) bool {
	const digits = "0123456789abcdefABCDEF"
	return !e.File.Directory && !target.Directory && e.File.ID != "" && target.ID != "" && e.File.ID != target.ID &&
		len(e.File.SHA1) == 40 && strings.Trim(e.File.SHA1, digits) == "" &&
		len(target.SHA1) == 40 && strings.Trim(target.SHA1, digits) == "" && strings.EqualFold(e.File.SHA1, target.SHA1)
}

func (f *mediaOrganizeFiles) delete115Duplicate(ctx context.Context, e MediaOrganizeEntry, targetCID string, targetFile p115.ShareFile) error {
	if !f.rule.DeleteDuplicates || !media115SameSHA1(e, targetFile) || !strings.EqualFold(targetFile.Name, path.Base(e.Relative)) {
		return errMediaTargetExists
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	drive, ok := f.drive.(mediaOrganizeDrive)
	if !ok {
		return fmt.Errorf("115 目录核验服务不可用")
	}
	recycle, ok := f.drive.(organizeRecycleDrive)
	if !ok {
		return fmt.Errorf("115 回收站服务不可用")
	}
	for _, relative := range []string{e.File.SourcePath, e.Relative} {
		if relative == "" || path.IsAbs(relative) || path.Clean(relative) != relative || relative == ".." || strings.HasPrefix(relative, "../") {
			return fmt.Errorf("115 去重文件路径无效，请重新扫描")
		}
	}
	for _, selected := range []struct{ cid, full string }{
		{e.File.ParentID, path.Join(f.rule.Source, path.Dir(e.File.SourcePath))},
		{targetCID, path.Join(f.rule.Target, path.Dir(e.Relative))},
	} {
		dir, err := drive.ReadDirectory(ctx, selected.cid, f.cookie)
		if err != nil {
			return fmt.Errorf("核验 115 去重目录: %w", err)
		}
		if selected.cid == "" || dir.CID != selected.cid || dir.Path != selected.full {
			return fmt.Errorf("115 去重目录已变化，请重新扫描")
		}
	}
	// 移动入口已在本次预留内刷新目标列表，源目录只在删除后重新读取。
	source, err := f.list(ctx, e.File.ParentID)
	if err != nil {
		return fmt.Errorf("核验 115 去重来源: %w", err)
	}
	var actual *p115.ShareFile
	for i := range source {
		if source[i].ID == e.File.ID {
			actual = &source[i]
			break
		}
	}
	quarantine := e.Failure != nil && e.Failure.State == "moving" && f.rule.Target == f.rule.Failure && f.rule.TargetID == f.rule.FailureID
	recovering := actual == nil && quarantine
	if actual == nil && !recovering || actual != nil && (actual.Directory || actual.Size != e.File.Size ||
		(actual.Name != e.File.Name && actual.Name != path.Base(e.Relative)) || !strings.EqualFold(actual.SHA1, e.File.SHA1)) {
		return fmt.Errorf("115 来源文件已变化，请重新扫描")
	}
	// 失败目录会保存保留文件编号供纠正使用，删除前后只按该编号精查。
	checkKeeper := func() error {
		reader, ok := f.drive.(interface {
			RelayFileInfo(context.Context, string, string) (p115.DrivePlaybackFile, error)
		})
		if !ok {
			return fmt.Errorf("115 失败目录文件核验服务不可用")
		}
		file, err := reader.RelayFileInfo(ctx, targetFile.ID, f.cookie)
		if err != nil {
			return fmt.Errorf("核验失败目录保留文件: %w", err)
		}
		if file.ID != targetFile.ID || file.CID != targetCID || file.Name != targetFile.Name || file.Size != targetFile.Size || !strings.EqualFold(file.SHA1, targetFile.SHA1) {
			return fmt.Errorf("115 失败目录保留文件已变化")
		}
		return nil
	}
	if quarantine {
		if err := checkKeeper(); err != nil {
			return err
		}
	}
	target, err := f.list(ctx, targetCID)
	if err != nil {
		return fmt.Errorf("核验 115 去重目标: %w", err)
	}
	confirmed, names := false, 0
	for _, file := range target {
		if strings.EqualFold(file.Name, targetFile.Name) {
			names++
		}
		if file.ID == targetFile.ID && file.Name == targetFile.Name && file.Size == targetFile.Size && media115SameSHA1(e, file) {
			confirmed = true
		}
	}
	if !confirmed || recovering && names != 1 {
		return fmt.Errorf("115 目标文件已变化，保留来源")
	}
	if actual != nil {
		if err := recycle.DeleteEntries(ctx, []string{e.File.ID}, f.cookie); err != nil {
			delete(f.lists, e.File.ParentID)
			delete(f.lists, targetCID)
			return fmt.Errorf("115 来源重复文件回收结果待核实: %w", err)
		}
	}
	// 只核验本次回收结果；请求失败或结果不明时不自动再次发起删除。
	delete(f.lists, e.File.ParentID)
	source, err = f.list(ctx, e.File.ParentID)
	if err != nil {
		return fmt.Errorf("核验 115 重复文件回收结果: %w", err)
	}
	for _, file := range source {
		if file.ID == e.File.ID {
			return fmt.Errorf("115 来源重复文件仍存在，回收结果待核实")
		}
	}
	if quarantine && actual != nil {
		if err := checkKeeper(); err != nil {
			return err
		}
	}
	return &mediaDuplicateReceipt{fileID: targetFile.ID, parentID: targetCID, size: targetFile.Size}
}

// 同一批的来源和目标已按路径、编号、名称及 SHA1 核验，回收后只需重新读取来源。
func (f *mediaOrganizeFiles) recycle115Duplicates(ctx context.Context, drive media115DirectoryDrive, recycle organizeRecycleBatchDrive, entries []*MediaOrganizeEntry, sourcePath string) {
	parent := entries[0].File.ParentID
	ids := make([]string, len(entries))
	for i, entry := range entries {
		ids[i] = entry.File.ID
	}
	delete(f.lists, parent)
	writeErr := recycle.DeleteEntriesBatch(ctx, parent, ids, f.cookie)
	current, err := f.read115BatchDirectory(ctx, drive, parent, sourcePath)
	for _, entry := range entries {
		if err != nil {
			media115BatchResult(entry, err, f.cookie)
			continue
		}
		if current.ids[entry.File.ID] {
			if writeErr == nil {
				writeErr = fmt.Errorf("115 来源重复文件仍存在，回收结果待核实")
			}
			media115BatchResult(entry, writeErr, f.cookie)
			continue
		}
		media115BatchResult(entry, nil, f.cookie)
		entry.Result.Action, entry.Result.Message = "duplicate", mediaCompletionMessage("115", "duplicate")
		f.forget115SourceEntry(*entry)
	}
}
