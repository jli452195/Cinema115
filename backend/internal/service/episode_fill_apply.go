package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *EpisodeFillService) Apply(ctx context.Context, id int, in EpisodeFillSelection) (model.EpisodeFillJob, error) {
	var empty model.EpisodeFillJob
	if in.Delivery == "" {
		in.Delivery = fillShare
	}
	if err := in.validateDelivery(); err != nil {
		return empty, err
	}
	if id < 1 || !validED2KShareRequestID(in.RequestID) || in.PlanID == "" || len(in.PlanID) > 128 || len(in.SelectedEpisodes) > maxFillCandidates {
		return empty, fillError("invalid_request", "请提供有效的补集计划与 8 至 128 位请求编号")
	}
	selected := slices.Clone(in.SelectedEpisodes)
	slices.SortFunc(selected, func(a, b model.EpisodeKey) int {
		if a.Season != b.Season {
			return cmp.Compare(a.Season, b.Season)
		}
		return cmp.Compare(a.Episode, b.Episode)
	})
	data, err := json.Marshal(selected)
	if err != nil {
		return empty, err
	}
	legacy := DirectLinkKey(strconv.Itoa(id), in.PlanID, string(data))
	cloud, err := json.Marshal(in.CloudDownloadTarget)
	if err != nil {
		return empty, err
	}
	fingerprint := DirectLinkKey(legacy, in.Delivery, in.ED2KSTRMTargetID, string(cloud))
	if v := in.ShareTransferTarget; v != nil {
		fingerprint = DirectLinkKey(fingerprint, v.ProfileID, v.AccountID, v.TargetCID)
	}
	existing, err := s.store.EpisodeFillByRequest(ctx, in.RequestID)
	if err == nil {
		// 老版本只有分享 STRM，已受理请求仍允许按旧指纹核对。
		if in.Delivery == fillShare && existing.Job.Delivery == fillShare && existing.Fingerprint == legacy {
			return s.replay(ctx, existing, legacy)
		}
		return s.replay(ctx, existing, fingerprint)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}

	s.mu.Lock()
	snapshot, ok := s.plans[in.PlanID]
	s.mu.Unlock()
	if !ok || snapshot.id != id || !time.Now().Before(snapshot.expires) {
		return empty, fillError("plan_expired", "补集预览已过期，请重新预览")
	}
	subset := make(map[model.EpisodeKey]bool, len(selected))
	for _, k := range selected {
		if subset[k] {
			return empty, fillError("invalid_request", "所选季集重复")
		}
		subset[k] = true
	}
	picks := make([]EpisodeFillPick, 0, len(snapshot.picks))
	for _, pick := range snapshot.picks {
		if in.SelectedEpisodes == nil || subset[pick.EpisodeKey] {
			picks = append(picks, pick)
		}
	}
	if len(picks) < len(subset) {
		return empty, fillError("invalid_request", "选择中包含预览之外的季集")
	}
	if len(picks) == 0 {
		return empty, fillError("empty_selection", "请至少选择一集")
	}
	identity, missing, _, err := s.matcher.mediaSnapshot(ctx, "tv", id)
	var revision int64
	if identity.Numbering != nil {
		revision = identity.Numbering.Revision
	}
	if revision != snapshot.numbering || identity.Numbering != nil && identity.Numbering.GroupID != "" {
		return empty, fillError("numbering_changed", "季集方案已变化，请重新预览")
	}
	if err != nil || s.libraryScope() != snapshot.scope {
		return empty, fillError("missing_changed", "入库或播出信息已变化，请重新预览")
	}
	remaining := make(map[model.EpisodeKey]bool, len(missing))
	for _, m := range missing {
		remaining[model.EpisodeKey{Season: m.Season, Episode: m.Episode}] = true
	}
	for _, v := range picks {
		if !remaining[v.EpisodeKey] {
			return empty, fillError("missing_changed", "选中的剧集已入库或播出信息发生变化，请重新预览")
		}
	}
	_, policy, err := s.store.MediaQualityPolicy(ctx)
	if err != nil {
		return empty, err
	}
	if policy != snapshot.policy {
		return empty, fillError("config_changed", "主账号、目录、评分策略或生成设置已变化，请重新预览")
	}
	target, dir, err := s.deliveryTarget(ctx, in, snapshot, picks)
	if err != nil {
		return empty, err
	}
	names := make(map[string]bool, len(picks))
	for _, v := range picks {
		key := fillNameKey(v.FileName)
		if names[key] {
			return empty, fillError("invalid_request", "候选文件同名")
		}
		names[key] = true
	}
	token, err := organizeToken()
	if err != nil {
		return empty, err
	}
	now := time.Now().UTC()
	job := model.EpisodeFillJob{ID: "efj_" + token, TMDBID: id, Source: snapshot.source, Delivery: in.Delivery, Strategy: snapshot.strategy, Status: "queued", Stage: "queued", Message: "已排队，等待投递至" + fillDeliveryName(in.Delivery), OutputDir: dir, CreatedAt: now, UpdatedAt: now, Total: len(picks)}
	var parts []EpisodeFillPart
	if job.Source == fillSourceShare {
		mode := snapshot.shareMode
		if job.Delivery == fillTransfer {
			mode = fillTransfer
		}
		parts = shareFillParts(picks, job.OutputDir, true, mode)
	} else {
		parts = splitEpisodeFill(picks, job.OutputDir, in.Delivery)
	}
	dispatches := make([]model.EpisodeFillDispatch, len(parts))
	for _, part := range parts {
		job.Batches = append(job.Batches, model.EpisodeFillBatch{Index: part.Index, Status: "queued", Total: part.Count})
	}
	for _, v := range picks {
		d := &dispatches[v.BatchIndex]
		if job.Source == fillSourceShare {
			d.Reshare = job.Delivery == fillShare && snapshot.shareMode == "reshare" && v.Ownership != "own"
			d.Links = append(d.Links, v.sealed)
		} else {
			d.Links = append(d.Links, v.URL)
		}
		job.Items = append(job.Items, model.EpisodeFillItem{EpisodeKey: v.EpisodeKey, CandidateID: v.CandidateID, FileName: v.FileName, BatchIndex: v.BatchIndex, Status: "queued"})
	}
	for i, d := range dispatches {
		dispatches[i].RequestID = "ef_" + DirectLinkKey(job.ID, strconv.Itoa(i), DirectLinkKey(d.Links...))
	}
	r, err := s.store.CreateEpisodeFill(ctx, in.RequestID, model.EpisodeFillRecord{Job: job, Target: target, NumberingRevision: revision, LibraryScope: snapshot.scope, Fingerprint: fingerprint, Dispatches: dispatches})
	if errors.Is(err, storage.ErrEpisodeInFlight) {
		return empty, fillError("already_in_flight", "选中的剧集已有在途补集任务，请刷新预览")
	}
	if err != nil {
		return empty, err
	}
	if r.Job.ID != job.ID {
		return s.replay(ctx, r, fingerprint)
	}
	s.fillLog(job.ID, "INFO", "已受理 TMDB %d，来源 %s，交付至%s，共 %d 集、%d 个分片", id, job.Source, fillDeliveryName(job.Delivery), job.Total, len(job.Batches))
	// 同步投递结束后再唤醒，避免后台工作器与当前请求争抢同一任务。
	defer s.wakeFill()
	// 云下载是同步的远端写入，由后台工作器处理，不受网页请求中断影响。
	if job.Delivery == fillCloud || job.Source == fillSourceShare {
		return job, nil
	}
	// 本地意图已经持久化，客户端断开不会丢失分片。后台按原请求号核对未确认的提交。
	updated, err := s.reconcile(ctx, r, true)
	if err != nil {
		return job, nil
	}
	return updated, nil
}

func (s *EpisodeFillService) replay(ctx context.Context, r model.EpisodeFillRecord, fingerprint string) (model.EpisodeFillJob, error) {
	if r.Fingerprint != fingerprint {
		return model.EpisodeFillJob{}, fillError("request_conflict", "该请求编号已用于其他补集选择")
	}
	return s.reconcile(ctx, r, false)
}

// 已知批次始终只读。没有本地受理记录时才允许走原请求号提交，云端动作由分享工作器独占。
func (s *EpisodeFillService) resolveBatch(ctx context.Context, r *model.EpisodeFillRecord, i int, dispatch bool) (model.ED2KShareBatch, error) {
	d := r.Dispatches[i]
	b := &r.Job.Batches[i]
	var batch model.ED2KShareBatch
	var err error
	if b.TaskID != "" {
		batch, err = s.shares.store.GetED2KShareBatch(ctx, b.TaskID)
	} else {
		batch, err = s.shares.store.GetED2KShareBatchByRequest(ctx, d.RequestID)
	}
	if errors.Is(err, sql.ErrNoRows) && b.TaskID == "" && dispatch {
		if e := s.checkFillScope(ctx, r); e != nil {
			return batch, e
		}
		task, e := s.shares.SubmitPrepared(ctx, ED2KShareInput{RequestID: d.RequestID, Links: d.Links}, r.Target)
		if e != nil {
			return batch, e
		}
		batch, err = s.shares.store.GetED2KShareBatch(ctx, task.ID)
	}
	if err != nil {
		return batch, err
	}
	if batch.RequestID != d.RequestID || batch.AccountID != r.Target.AccountID || batch.UID != r.Target.UID || batch.OutputDir != r.Target.OutputDir ||
		b.TaskID != "" && batch.ID != b.TaskID || len(batch.Items) != len(d.Links) {
		return batch, storage.ErrED2KShareRequestConflict
	}
	for n, item := range batch.Items {
		if item.Link != d.Links[n] {
			return batch, storage.ErrED2KShareRequestConflict
		}
	}
	return batch, nil
}

func (s *EpisodeFillService) checkFillScope(ctx context.Context, r *model.EpisodeFillRecord) error {
	if s.libraryScope() != r.LibraryScope {
		return fillError("config_changed", "媒体库范围已变化，未投递此分片")
	}
	if source, ok := s.matcher.Metadata.(interface {
		NumberingRevision(context.Context, int) (int64, error)
	}); ok {
		revision, err := source.NumberingRevision(ctx, r.Job.TMDBID)
		if err != nil {
			return err
		}
		if revision != r.NumberingRevision {
			return fillError("numbering_changed", "季集方案已变化，未投递此分片")
		}
	}
	return nil
}
