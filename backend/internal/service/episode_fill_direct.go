package service

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"
	"time"

	"strm115/backend/internal/model"
)

// 输出任务按资源独立保存，完成后只有短期收据；按子请求与内容键定位，不能依赖任务遍历顺序。
func (s *ED2KSTRMService) fillReceipts(request string, items []model.EpisodeFillItem) map[string]model.ED2KSTRMTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	receipts := make(map[string]model.ED2KSTRMTask, len(items))
	key := DirectLinkKey("ed2k-output-request", request)
	for _, item := range items {
		taskID := DirectLinkKey("ed2k-output", key, item.CandidateID)
		if t, ok := s.tasks[taskID]; ok && t.RequestID == key && ed2kResourceKey(t.Hash, t.Size) == item.CandidateID {
			if v := s.resources[item.CandidateID]; v.SHA1 == "" && ed2kCredentialPaused(v) && t.Status != "completed" {
				t.Status, t.Message = "attention", "原主账号凭据已变化，请在 ED2K STRM 中核对"
			}
			receipts[item.CandidateID] = t
		}
	}
	return receipts
}

func (s *EpisodeFillService) reconcileDirect(ctx context.Context, r *model.EpisodeFillRecord, i int, items []model.EpisodeFillItem, dispatch bool) ([]string, error) {
	j := &r.Job
	b := &j.Batches[i]
	if b.Status == "completed" || b.Status == "failed" {
		return nil, nil
	}
	if s.ED2KSTRM == nil {
		return nil, fillError("setup_not_ready", "ED2K STRM 未就绪")
	}
	d := r.Dispatches[i]
	receipts := s.ED2KSTRM.fillReceipts(d.RequestID, items)
	if len(receipts) == 0 && b.Status == "queued" && b.TaskID == "" && time.Since(j.CreatedAt) < ed2kOutputReceiptTTL {
		if !dispatch {
			return nil, nil
		}
		if err := s.checkFillScope(ctx, r); err != nil {
			if changed, ok := err.(*EpisodeFillError); ok {
				failFillBatch(b, items, changed.Message)
				return nil, nil
			}
			return nil, err
		}
		if s.directTargets(ctx)[r.Target.TargetID] != r.Target {
			failFillBatch(b, items, "ED2K STRM 主账号或目录配置已变化，未投递此分片")
			return nil, nil
		}
		_, err := s.ED2KSTRM.importTo(ctx, r.Target.TargetID, nil, d.Links, d.RequestID, &r.Target)
		if err != nil {
			var changed *EpisodeFillError
			if errors.Is(err, ErrGenerationInput) || errors.As(err, &changed) {
				failFillBatch(b, items, "ED2K STRM 目录、设置或资源归属异常，未投递此分片")
				return nil, nil
			}
			return nil, err
		}
		receipts = s.ED2KSTRM.fillReceipts(d.RequestID, items)
	}
	var paths []string
	dir, dirErr := ResolveOutputDirectory(s.ED2KSTRM.Root, r.Target.OutputDir)
	b.Written = 0
	b.Status, b.Message = "preparing", "正在核验 ED2K 资料并输出 STRM"
	failed := 0
	for n := range items {
		it := &items[n]
		if it.WrittenPath != "" {
			b.Written++
			continue
		}
		if it.Status == "failed" {
			failed++
			continue
		}
		t, ok := receipts[it.CandidateID]
		if !ok {
			it.Status, it.Message = "attention", "ED2K STRM 收据缺失，请核对原输出，不会自动重投"
			b.Status, b.Message = it.Status, it.Message
			continue
		}
		it.TaskID = t.ID
		if b.TaskID == "" {
			b.TaskID = t.ID
		}
		switch {
		case t.Status == "completed" && t.Exported:
			name := safeSTRMName(strings.TrimSuffix(it.FileName, path.Ext(it.FileName))) + ".strm"
			it.WrittenPath = path.Join(j.OutputDir, name)
			it.Status, it.Message = "written", "ED2K STRM 已写入，等待 Emby 入库"
			b.Written++
			if dirErr == nil {
				paths = append(paths, filepath.ToSlash(filepath.Join(dir, name)))
			}
		case t.Status == "completed":
			it.Status, it.Message = "failed", "已清理失败的 ED2K STRM 任务，未写入文件"
			failed++
		case t.Status == "failed" || t.Status == "attention":
			it.Status, it.Message = "attention", t.Message
			b.Status, b.Message = "attention", "请在 ED2K STRM 中核对或重试原任务"
		default:
			it.Status, it.Message = "preparing", t.Message
		}
	}
	if b.Written+failed == b.Total {
		b.Status, b.Message = "completed", "ED2K STRM 输出结束"
		if failed == b.Total {
			b.Status, b.Message = "failed", "ED2K STRM 输出失败"
		}
	}
	return paths, nil
}
