package service

import (
	"context"
	"fmt"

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
			if err := s.reconcileCloudRelay(ctx, r, i, items); err != nil {
				return err
			}
			continue
		case "preparing", "relay_wait":
			// 直提请求的回执丢失时不能重投；本地中转可按已保存的分片键找回。
			for n := range items {
				if items[n].Status == "relay_wait" && items[n].RelayJobID == "" {
					if err := s.recoverFillRelay(ctx, r, i, n, &items[n]); err != nil {
						return err
					}
				} else if b.Status == "preparing" && items[n].RelayJobID == "" &&
					(items[n].Status == "preparing" || items[n].Status == "queued" || items[n].Status == "") {
					// 旧检查点可能仅更新了批次，条目仍在排队，无法据此判定直提未发送。
					items[n].Status, items[n].Message = "attention", cloudFillUncertain
					stop = true
				}
			}
			if err := s.reconcileCloudRelay(ctx, r, i, items); err != nil {
				return err
			}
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
		if mode, relay := s.Relay.relayPolicy(); relay {
			r.Dispatches[i].InitialPolicy, batch.initialPolicy = mode, mode
			batch.relay, batch.key = s.Relay, fillRelayKey(r, i)
		}
		b.Status, b.Message = "preparing", "正在提交至 115 云下载"
		for n := range items {
			items[n].Status, items[n].Message = "preparing", b.Message
			if batch.relay != nil && CanRelayED2K(batch.urls[n]) {
				items[n].Status = "relay_wait"
			}
		}
		if err := s.prepareFillWrite(ctx, r); err != nil {
			return err
		}
		events, stopped := batch.SubmitChunk(ctx, 0)
		b.Status, b.Message = "completed", cloudFillWritten
		for n := range items {
			it := &items[n]
			switch {
			case n < len(events) && events[n].Index == n && events[n].OutcomeUncertain && it.Status == "relay_wait":
				// 本地中转提交回执丢失时保留原索引键，下一轮先找回，不释放占位。
				it.Message = "等待核对中转入队结果"
				stopped = true
			case n >= len(events) || events[n].Index != n || events[n].OutcomeUncertain:
				it.Status, it.Message = "attention", cloudFillUncertain
				b.Status, b.Message = "attention", cloudFillUncertain
				stopped = true
			case events[n].Accepted && events[n].Relayed:
				it.RelayJobID, it.Status, it.Message = events[n].RelayJobID, "relay_wait", "等待中转交付"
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
		for _, it := range items {
			if it.Status == "relay_wait" {
				b.Status, b.Message = "relay_wait", "正在等待中转交付"
				break
			}
		}
		if !stopped {
			break
		}
		stop = true
	}
	return nil
}

func fillRelayKey(r *model.EpisodeFillRecord, i int) string {
	return fmt.Sprintf("episode-fill:%s:%s", r.Job.ID, r.Dispatches[i].RequestID)
}

func (s *EpisodeFillService) recoverFillRelay(ctx context.Context, r *model.EpisodeFillRecord, i, n int, it *model.EpisodeFillItem) error {
	t := r.Target
	if s.Relay == nil {
		return fillError("setup_not_ready", "中转服务尚未就绪")
	}
	// 已登记的请求只读找回；若本地尚未入队，仍须重检当前授权和目录。
	key := fillRelayKey(r, i)
	previous, err := s.Relay.existingCloud(ctx, fmt.Sprintf("%s:%d", key, n), r.Dispatches[i].Links[n], P115Account{ID: t.AccountID, UID: t.UID}, t.StagingCID)
	if err != nil {
		return err
	}
	if previous != nil {
		if previous.PrimaryTargetPath != t.StagingPath || previous.PrimaryCredentialScope != t.CredentialScope {
			return ErrAccountChanged
		}
		it.RelayJobID = previous.ID
		return nil
	}
	if err := s.checkFillScope(ctx, r); err != nil {
		return err
	}
	if s.CloudSettings == nil {
		return fillError("setup_not_ready", "云下载服务尚未就绪")
	}
	current, err := s.CloudSettings.ResolveTarget(CloudTargetSelection{ProfileID: t.TargetID, AccountID: t.AccountID, TargetCID: t.StagingCID})
	if err != nil || current.TargetPath != t.StagingPath {
		it.Status, it.Message = "failed", "原目录已变化，未提交中转"
		return nil
	}
	a, err := s.Relay.members.accounts.Primary(t.AccountID)
	if err != nil || a.UID != t.UID || ed2kCredentialScope(a) != t.CredentialScope {
		it.Status, it.Message = "failed", "原凭据已变化，请核对中转任务"
		return nil
	}
	j, err := s.Relay.Submit(ctx, ED2KRelayInput{InitialPolicy: r.Dispatches[i].InitialPolicy, SourceModule: "cloud_download", RequestKey: fmt.Sprintf("%s:%d", fillRelayKey(r, i), n), RawURL: r.Dispatches[i].Links[n], PrimaryAccountID: t.AccountID, PrimaryRevision: a.Revision, PrimaryTargetCID: t.StagingCID, PrimaryTargetPath: t.StagingPath})
	if err != nil {
		return err
	}
	it.RelayJobID = j.ID
	return nil
}

func (s *EpisodeFillService) reconcileCloudRelay(ctx context.Context, r *model.EpisodeFillRecord, i int, items []model.EpisodeFillItem) error {
	b, t := &r.Job.Batches[i], r.Target
	waiting, attention := false, false
	for n := range items {
		it := &items[n]
		if it.Status != "relay_wait" && !(it.Status == "attention" && it.RelayJobID != "") {
			attention = attention || it.Status == "attention"
			continue
		}
		if s.Relay == nil {
			return fillError("setup_not_ready", "中转服务尚未就绪")
		}
		j, err := s.Relay.Get(ctx, it.RelayJobID)
		if err != nil {
			return err
		}
		it.Message = relayProgress(j)
		switch j.Status {
		case "queued", "running":
			it.Status = "relay_wait"
			waiting = true
		case "completed":
			claim, err := parseED2KFile(r.Dispatches[i].Links[n])
			if err != nil || !verifiedRelayDelivery(j, "cloud_download", claim.Hash, claim.Size, t.AccountID, t.UID, t.StagingCID) || j.Name != claim.Name || j.PrimaryCredentialScope != t.CredentialScope || j.PrimaryTargetPath != t.StagingPath {
				it.Status, it.Message = "failed", "中转交付与原补集目标不一致"
				continue
			}
			it.Status, it.Message = "written", "中转已落盘，等待整理入库"
			b.Written++
		case "attention":
			it.Status, attention = "attention", true
		default:
			it.Status = "failed"
		}
	}
	switch {
	case waiting:
		b.Status, b.Message = "relay_wait", "正在等待中转交付"
	case attention:
		b.Status, b.Message = "attention", "请核对未确认的云下载任务"
	case b.Written == 0:
		b.Status, b.Message = "failed", "本组云下载未交付"
	default:
		b.Status, b.Message = "completed", "云下载处理结束，请查看各集回执"
	}
	return nil
}
