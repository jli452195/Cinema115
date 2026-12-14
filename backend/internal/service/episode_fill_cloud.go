package service

import (
	"context"
	"time"

	"strm115/backend/internal/model"
)

const cloudFillWritten = "已提交至 115 云下载，等待离线与整理入库"
const cloudFillUncertain = "115 云下载提交结果不明，请核对原任务，不会自动重投"

func failFillBatch(b *model.EpisodeFillBatch, items []model.EpisodeFillItem, message string) {
	b.Status, b.Message = "failed", message
	for n := range items {
		items[n].Status, items[n].Message = "failed", message
	}
}

// 每轮最多投递一组。先用父任务版本抢占提交权，再调 115；断电丢失回执只能转人工核对。
func (s *EpisodeFillService) dispatchCloud(ctx context.Context, r *model.EpisodeFillRecord) error {
	j := &r.Job
	pos := 0
	stop := false
	for i := range j.Batches {
		b := &j.Batches[i]
		items := j.Items[pos : pos+b.Total]
		pos += b.Total
		switch b.Status {
		case "completed", "failed":
			continue
		case "attention":
			stop = true
			continue
		case "preparing":
			b.Status, b.Message = "attention", cloudFillUncertain
			for n := range items {
				items[n].Status, items[n].Message = "attention", b.Message
			}
			stop = true
			continue
		case "queued":
			if stop {
				failFillBatch(b, items, "前一组已停止，未提交此组云下载")
				continue
			}
		default:
			return fillError("invalid_request", "云下载分片状态异常")
		}
		t := r.Target
		if err := s.checkFillScope(ctx, r); err != nil {
			if changed, ok := err.(*EpisodeFillError); ok {
				failFillBatch(b, items, changed.Message)
				stop = true
				continue
			}
			return err
		}
		if s.CloudSettings == nil || s.CloudDownloads == nil {
			return fillError("setup_not_ready", "云下载服务尚未就绪")
		}
		cfg, err := s.CloudSettings.ResolveTarget(CloudTargetSelection{ProfileID: t.TargetID, AccountID: t.AccountID, TargetCID: t.StagingCID})
		if err != nil || cfg.TargetPath != t.StagingPath || t.CredentialScope == "" {
			failFillBatch(b, items, "云下载目标目录已变化，未提交此组")
			stop = true
			continue
		}
		batch, err := s.CloudDownloads.prepareBatch(cfg, r.Dispatches[i].Links, t.CredentialScope)
		if err != nil || b.Total > CloudDownloadBatchSize {
			failFillBatch(b, items, "主账号凭据或云下载参数已变化，未提交此组")
			stop = true
			continue
		}
		b.Status, b.Message = "preparing", "正在提交至 115 云下载"
		for n := range items {
			items[n].Status, items[n].Message = "preparing", b.Message
		}
		j.UpdatedAt = time.Now().UTC()
		summarizeEpisodeFill(j)
		if err := s.store.SaveEpisodeFill(ctx, *r, time.Now().Add(CloudDownloadTimeout)); err != nil {
			return err
		}
		r.Revision++
		events, stopped := batch.SubmitChunk(ctx, 0)
		b.Status, b.Message = "completed", cloudFillWritten
		for n := range items {
			it := &items[n]
			switch {
			case n >= len(events) || events[n].Index != n || events[n].OutcomeUncertain:
				it.Status, it.Message = "attention", cloudFillUncertain
				b.Status, b.Message = "attention", cloudFillUncertain
				stopped = true
			case events[n].Accepted:
				it.Status, it.Message = "written", cloudFillWritten
				b.Written++
			default:
				it.Status, it.Message = "failed", events[n].Error
				if it.Message == "" {
					it.Message = "115 云下载提交失败"
				}
			}
		}
		if b.Status == "completed" && b.Written < b.Total {
			b.Message = "部分链接未获 115 接受，请查看各集回执"
			if b.Written == 0 {
				b.Status, b.Message = "failed", "本组云下载提交失败"
			}
		}
		if !stopped {
			break
		}
		stop = true
	}
	return nil
}
