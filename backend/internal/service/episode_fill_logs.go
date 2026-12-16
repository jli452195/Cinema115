package service

import (
	"fmt"

	"strm115/backend/internal/model"
)

// 只记录内部枚举、受控文案与计数，不拼接上游响应、原始标题、文件名和分享链接。
func (s *EpisodeFillService) fillLog(id, level, format string, args ...any) {
	if s.shares != nil && s.shares.logs != nil {
		s.shares.logs.Append("STRM", id, fillLogSource, level, fmt.Sprintf(format, args...))
	}
}

func (s *EpisodeFillService) refreshFill(r *model.EpisodeFillRecord, paths []string) {
	if library, ok := s.matcher.Library.(interface{ queueMediaRefresh([]string, string) int }); ok && len(paths) > 0 {
		if n := library.queueMediaRefresh(paths, r.LibraryScope); n > 0 {
			s.fillLog(r.Job.ID, "INFO", "已将 %d 条映射路径加入 Emby 刷新队列", n)
		}
	}
}

// 仅在版本检查及持久化成功后报告状态变化，前端轮询与后台复核共用此入口。
func (s *EpisodeFillService) logFillChanges(before, job model.EpisodeFillJob) {
	for i, b := range job.Batches {
		if before.Batches[i].Status == b.Status {
			continue
		}
		level, result := "INFO", "投递完成"
		switch b.Status {
		case "completed":
			if b.Written < b.Total {
				level, result = "WARNING", "部分完成"
			}
		case "failed":
			level, result = "ERROR", "投递失败"
		case "attention":
			level, result = "WARNING", "投递结果待核对"
		default:
			continue
		}
		s.fillLog(job.ID, level, "%s第 %d/%d 批%s，已完成 %d/%d 集", fillDeliveryName(job.Delivery), i+1, len(job.Batches), result, b.Written, b.Total)
	}
	if job.CleanupWarning != "" && before.CleanupWarning != job.CleanupWarning {
		s.fillLog(job.ID, "WARNING", "临时目录回收未确认，已保留写入回执，请在补集任务中核对")
	}
	if before.Status == job.Status {
		return
	}
	switch job.Status {
	case "in_library":
		s.fillLog(job.ID, "INFO", "Emby 已确认全部 %d 集入库", job.Total)
	case "failed":
		s.fillLog(job.ID, "ERROR", "补集失败，共 %d 集，请核对分片结果", job.Total)
	case "attention", "partial":
		s.fillLog(job.ID, "WARNING", "补集需要核对，已完成 %d/%d 集，失败或跳过 %d 集", job.WrittenCount, job.Total, job.FailedCount)
	}
}
