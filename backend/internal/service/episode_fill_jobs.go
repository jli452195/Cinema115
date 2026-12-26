package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *EpisodeFillService) Get(ctx context.Context, id string) (model.EpisodeFillJob, error) {
	r, err := s.store.EpisodeFill(ctx, id)
	if err != nil {
		return model.EpisodeFillJob{}, err
	}
	return s.reconcile(ctx, r, false)
}
func (s *EpisodeFillService) List(ctx context.Context, id, limit int) ([]model.EpisodeFillJob, error) {
	if id < 1 || limit < 1 || limit > 20 {
		return nil, fillError("invalid_request", "请检查剧集编号和查询数量")
	}
	ids, err := s.store.EpisodeFillIDs(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	jobs := make([]model.EpisodeFillJob, 0, len(ids))
	for _, key := range ids {
		j, err := s.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func (s *EpisodeFillService) Dismiss(ctx context.Context, id string) (model.EpisodeFillJob, error) {
	r, err := s.store.EpisodeFill(ctx, id)
	if err != nil {
		return r.Job, err
	}
	switch r.Job.Status {
	case "in_library", "partial", "attention", "failed":
		if !r.Job.Dismissed {
			if err := s.store.DismissEpisodeFill(ctx, r); err != nil {
				if errors.Is(err, storage.ErrEpisodeFillRevision) {
					return r.Job, fillError("job_active", "任务进度已变化，请刷新后重试")
				}
				return r.Job, err
			}
		}
		return s.Get(ctx, id)
	default:
		return r.Job, fillError("job_active", "任务仍在进行中，请等待当前步骤结束")
	}
}

func (s *EpisodeFillService) wakeFill() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// 受理任务立即唤醒。空闲时仅按最近到期时间或每分钟检查一次索引。
func (s *EpisodeFillService) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
		}
		due, err := s.store.NextEpisodeFill(ctx)
		if err == nil && (due.IsZero() || time.Now().Before(due)) {
			delay := time.Minute
			if !due.IsZero() {
				delay = min(delay, time.Until(due))
			}
			timer.Reset(delay)
			continue
		}
		var ids []string
		if err == nil {
			ids, err = s.store.EpisodeFillIDs(ctx, 0, 16)
		}
		if err == nil {
			for _, id := range ids {
				r, e := s.store.EpisodeFill(ctx, id)
				if e != nil {
					err = e
					continue
				}
				if _, e = s.reconcile(ctx, r, true); e != nil {
					err = errors.Join(e, s.store.DeferEpisodeFill(ctx, r, time.Now().Add(time.Minute)))
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			s.fillLog("", "WARNING", "补集任务对账未完成，稍后自动复核")
		}
		timer.Reset(3 * time.Second)
	}
}

func (s *EpisodeFillService) owned(ctx context.Context, r model.EpisodeFillRecord) map[model.EpisodeKey]bool {
	if r.LibraryScope != s.libraryScope() {
		return nil
	}
	if source, ok := s.matcher.Metadata.(interface {
		NumberingRevision(context.Context, int) (int64, error)
	}); ok {
		revision, err := source.NumberingRevision(ctx, r.Job.TMDBID)
		if err != nil || revision != r.NumberingRevision {
			return nil
		}
	}
	matches, err := s.matcher.Library.Matches(ctx, []model.EmbyMatch{{Kind: "tv", TMDB: strconv.Itoa(r.Job.TMDBID)}}, true)
	if err != nil || len(matches) != 1 || matches[0].State != "present" || r.LibraryScope != s.libraryScope() {
		return nil
	}
	owned := make(map[model.EpisodeKey]bool)
	for _, v := range matches[0].Items {
		if v.Type != "Episode" || v.Season <= 0 || v.Episode <= 0 {
			continue
		}
		end := v.EndEpisode
		if end < v.Episode || end-v.Episode > 100 {
			end = v.Episode
		}
		for n := v.Episode; n <= end; n++ {
			owned[model.EpisodeKey{Season: v.Season, Episode: n}] = true
		}
	}
	return owned
}

func (s *EpisodeFillService) reconcile(ctx context.Context, r model.EpisodeFillRecord, dispatch bool) (view model.EpisodeFillJob, resultErr error) {
	j := &r.Job
	// 只在返回管理员视图时还原新分享，任务记录中不出现明文提取码。
	if !dispatch && j.Source == fillSourceShare && j.Delivery == fillShare && s.share115 != nil {
		defer func() {
			cloned := false
			for i, d := range r.Dispatches {
				if d.Publication == "" || i >= len(view.Batches) {
					continue
				}
				p, err := s.share115.readPublication(d)
				if err == nil && p.Publish.Configured {
					if !cloned {
						view.Batches = slices.Clone(view.Batches)
						cloned = true
					}
					view.Batches[i].ShareURL = p.Publish.URL()
				}
			}
		}()
	}
	if j.Delivery == "" {
		j.Delivery = fillShare
	}
	if _, busy := s.active.LoadOrStore(j.ID, true); busy {
		return *j, nil
	}
	defer s.active.Delete(j.ID)
	if j.Status == "failed" || j.Status == "in_library" && allBatchesDone(*j) {
		return *j, nil
	}
	before := *j
	before.Items = slices.Clone(j.Items)
	before.Batches = slices.Clone(j.Batches)
	if j.Source != fillSourceShare {
		j.CleanupWarning = ""
	}
	paths := make([]string, 0)
	if j.Source == fillSourceShare && dispatch {
		files, err := s.dispatchShare(ctx, &r)
		if err != nil {
			return before, err
		}
		paths = append(paths, files...)
	}
	if j.Delivery == fillCloud && dispatch {
		if err := s.dispatchCloud(ctx, &r); err != nil {
			return before, err
		}
		for n, it := range j.Items {
			if it.RelayJobID != "" && it.Status == "written" && (before.Items[n].Status == "relay_wait" || before.Items[n].Status == "attention") {
				paths = append(paths, path.Join(r.Target.StagingPath, it.FileName))
			}
		}
	}
	pos := 0
	for i := range j.Batches {
		b := &j.Batches[i]
		items := j.Items[pos : pos+b.Total]
		pos += b.Total
		if b.Status == "failed" || j.Delivery == fillCloud || j.Source == fillSourceShare {
			continue
		}
		if j.Delivery == fillDirect {
			files, err := s.reconcileDirect(ctx, &r, i, items, dispatch)
			if err != nil {
				return before, err
			}
			paths = append(paths, files...)
			continue
		}
		if j.Delivery != fillShare {
			return before, fillError("invalid_request", "未知交付方式，已停止投递")
		}
		batch, err := s.resolveBatch(ctx, &r, i, dispatch)
		if err != nil {
			var changed *EpisodeFillError
			switch {
			case errors.Is(err, sql.ErrNoRows) && b.TaskID != "":
				// 已受理的分享被管理员删除，保留写盘回执，不再用原请求号重新提交。
				b.Status, b.Message = "completed", "关联分享批次已删除"
				for n := range items {
					item := &items[n]
					switch item.Status {
					case "in_library", "written", "excluded":
					default:
						if item.WrittenPath != "" {
							item.Status = "written"
						} else {
							item.Status, item.Message = "excluded", b.Message
						}
					}
				}
				continue
			case errors.Is(err, sql.ErrNoRows) && b.TaskID == "" && !dispatch:
				continue
			case errors.Is(err, ErrED2KShareNotReady), errors.Is(err, ErrGenerationInput), errors.As(err, &changed):
				failFillBatch(b, items, "配置或季集方案已变化，未投递此分片，请重新预览")
				continue
			default:
				return before, err
			}
		}
		var state ed2kShareBatchState
		if err := readED2KSharePrivate(batch.Private, &state); err != nil {
			return before, err
		}
		b.TaskID, b.Status, b.Message, b.Written, b.ShareURL = batch.ID, batch.Status, batch.Message, batch.Written, batch.ShareURL
		cleanup := batch.Stage == "cleanup" || batch.Stage == "cleanup-uncertain"
		if cleanup && batch.Status == "attention" {
			j.CleanupWarning = batch.Message
		}
		readyIndex := 0
		for n, entry := range batch.Items {
			item := &items[n]
			item.TaskID = batch.ID
			if entry.Status == "ready" {
				if readyIndex < len(state.Publish.WrittenPaths) && readyIndex < batch.Written && item.WrittenPath == "" {
					file := state.Publish.WrittenPaths[readyIndex]
					if file != "" && path.Base(file) == file && filepath.Base(file) == file && filepath.IsLocal(file) && path.Ext(file) == ".strm" {
						item.WrittenPath = path.Join(j.OutputDir, file)
						if dir, e := ResolveOutputDirectory(s.shares.shares.Settings.root, batch.OutputDir); e == nil {
							paths = append(paths, filepath.ToSlash(filepath.Join(dir, file)))
						}
					}
				}
				readyIndex++
			}
			if item.Status == "in_library" {
				continue
			}
			item.Message = entry.Message
			switch {
			case item.WrittenPath != "":
				item.Status, item.Message = "written", "STRM 已写入，等待 Emby 入库"
			case entry.Status == "excluded" || entry.Status == "failed":
				item.Status = entry.Status
			case batch.Status == "attention":
				item.Status, item.Message = "attention", batch.Message
			case batch.Status == "queued":
				item.Status = "queued"
			default:
				item.Status = "preparing"
			}
		}
	}
	var owned map[model.EpisodeKey]bool
	awaiting := func(v model.EpisodeFillItem) bool {
		return v.Status == "written" || (j.Delivery == fillCloud || j.Source == fillSourceShare) && v.Status == "attention" && v.RelayJobID == ""
	}
	if slices.ContainsFunc(j.Items, awaiting) {
		owned = s.owned(ctx, r)
	}
	for i := range j.Items {
		item := &j.Items[i]
		if owned[item.EpisodeKey] && awaiting(*item) {
			item.Status, item.Message = "in_library", "已在 Emby 入库"
		}
	}
	if j.Delivery == fillCloud || j.Source == fillSourceShare {
		pos = 0
		for i := range j.Batches {
			b := &j.Batches[i]
			if b.Status == "attention" && !slices.ContainsFunc(j.Items[pos:pos+b.Total], func(it model.EpisodeFillItem) bool { return it.Status == "attention" }) {
				b.Status, b.Message = "completed", "提交结果未确认的剧集已在 Emby 入库"
			}
			pos += b.Total
		}
	}
	summarizeEpisodeFill(j)
	next := time.Now().Add(10 * time.Second)
	if j.Stage == "relay_wait" {
		next = time.Now().Add(3 * time.Second)
	}
	if j.Status == "written" || j.Status == "attention" || j.Status == "partial" {
		next = time.Now().Add(time.Minute)
	}
	if (j.Delivery == fillCloud || j.Source == fillSourceShare) && slices.ContainsFunc(j.Batches, func(b model.EpisodeFillBatch) bool { return b.Status == "queued" }) {
		next = time.Now()
	}
	if allBatchesDone(*j) && j.InLibraryCount+j.FailedCount+j.ExcludedCount == j.Total {
		next = time.Time{}
	}
	if before.ExcludedCount == j.ExcludedCount && before.FailedCount == j.FailedCount && before.WrittenCount == j.WrittenCount && before.InLibraryCount == j.InLibraryCount &&
		before.Status == j.Status && before.Message == j.Message && before.Stage == j.Stage && before.CleanupWarning == j.CleanupWarning && slices.Equal(before.Items, j.Items) && slices.Equal(before.Batches, j.Batches) {
		if dispatch && !next.IsZero() {
			return *j, s.store.DeferEpisodeFill(ctx, r, next)
		}
		return *j, nil
	}
	j.UpdatedAt = time.Now().UTC()
	if err := s.saveFill(ctx, &r, next, -1); err != nil {
		if errors.Is(err, storage.ErrEpisodeFillRevision) {
			current, e := s.store.EpisodeFill(ctx, j.ID)
			return current.Job, e
		}
		return before, err
	}
	s.refreshFill(&r, paths)
	s.logFillChanges(before, *j)
	return *j, nil
}

func allBatchesDone(j model.EpisodeFillJob) bool {
	for _, b := range j.Batches {
		if b.Status != "completed" && b.Status != "failed" {
			return false
		}
	}
	return true
}

func summarizeEpisodeFill(j *model.EpisodeFillJob) {
	j.WrittenCount, j.FailedCount, j.InLibraryCount, j.ExcludedCount = 0, 0, 0, 0
	attention, running, publishing := false, false, false
	for _, b := range j.Batches {
		running = running || b.Status != "queued"
		publishing = publishing || b.Status == "publishing"
		attention = attention || b.Status == "attention" && b.Written < b.Total
		if j.Delivery == fillCloud || j.Delivery == fillTransfer {
			j.WrittenCount += b.Written
		}
	}
	for _, item := range j.Items {
		if item.WrittenPath != "" {
			j.WrittenCount++
		}
		switch item.Status {
		case "in_library":
			j.InLibraryCount++
		case "excluded":
			j.ExcludedCount++
		case "failed":
			j.FailedCount++
		case "attention":
			attention = true
		}
	}
	name := fillDeliveryName(j.Delivery)
	switch {
	case slices.ContainsFunc(j.Batches, func(b model.EpisodeFillBatch) bool { return b.Status == "relay_wait" }):
		j.Status, j.Stage, j.Message = "running", "relay_wait", fmt.Sprintf("等待中转交付，已写入 %d/%d 集", j.WrittenCount, j.Total)
	case j.InLibraryCount == j.Total:
		j.Status, j.Stage, j.Message = "in_library", "in_library", "所选剧集已在 Emby 入库"
	case allBatchesDone(*j) && j.ExcludedCount > 0 && j.FailedCount == 0 && j.InLibraryCount+j.ExcludedCount == j.Total:
		j.Status, j.Stage, j.Message = "partial", "completed", "已入库其余剧集，已跳过手动排除项"
	case j.WrittenCount == j.Total || allBatchesDone(*j) && j.ExcludedCount > 0 && j.WrittenCount+j.ExcludedCount == j.Total:
		j.Status, j.Stage, j.Message = "written", "written", name+" 已写入，等待 Emby 入库"
		if j.Delivery == fillCloud {
			j.Message = cloudFillWritten
		} else if j.Delivery == fillTransfer {
			j.Message = "已提交至 115 分享转存，等待整理入库"
		}
	case j.FailedCount == j.Total && allBatchesDone(*j):
		j.Status, j.Stage, j.Message = "failed", "failed", name+" 投递失败，请核对分片状态"
	case (j.FailedCount > 0 || attention) && (j.WrittenCount > 0 || j.InLibraryCount > 0):
		j.Status, j.Stage, j.Message = "partial", "attention", name+" 部分投递成功，请核对剩余文件"
	case attention || j.FailedCount > 0:
		j.Status, j.Stage, j.Message = "attention", "attention", "请核对 "+name+" 的分片结果"
	case publishing:
		j.Status, j.Stage, j.Message = "running", "publishing", "正在发布 115 分享并生成 STRM"
		if j.Source == fillSourceShare {
			for _, b := range j.Batches {
				if b.Status == "publishing" {
					j.Message = b.Message
					break
				}
			}
		}
	case running:
		j.Status, j.Stage, j.Message = "running", "preparing", fmt.Sprintf("正在投递至 %s，已完成 %d/%d 集", name, j.WrittenCount, j.Total)
	}
}
