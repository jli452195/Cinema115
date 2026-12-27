package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// 主视频和附件共用一条历史，任一文件的未核实写入都要保留整个任务。
func mediaUnconfirmedOwners(run MediaOrganizeRun) map[string]bool {
	owners := make(map[string]bool)
	for _, e := range run.Entries {
		if e.P115Move != nil || e.Failure != nil && e.Failure.State == "moving" || e.AttachmentKeep != nil && e.AttachmentKeep.Phase != "retained" {
			owners[mediaEntryOwner(e)] = true
		}
	}
	return owners
}

func mediaSameFailedSource(old, current MediaOrganizeEntry, storageType string) bool {
	return old.File.SourcePath == current.File.SourcePath && old.Modified == current.Modified &&
		(storageType != "local" || old.LocalIdentity != "" && old.LocalIdentity == current.LocalIdentity) &&
		mediaResolvedSameSource(old, current, storageType)
}

func mediaFailureTime(run MediaOrganizeRun, e MediaOrganizeEntry) time.Time {
	if e.Result != nil && !e.Result.At.IsZero() {
		return e.Result.At
	}
	if !e.UpdatedAt.IsZero() {
		return e.UpdatedAt
	}
	return run.UpdatedAt
}

func mediaReusableFailure(old, current MediaOrganizeRun, e MediaOrganizeEntry, group MediaOrganizeGroup, revision string) bool {
	if e.Status != "needs_match" && e.Status != "invalid" || e.Result == nil || revision == "" || e.Result.NamingRevision != revision ||
		old.RecognitionVersion != current.RecognitionVersion || old.Recognition.Revision != current.Recognition.Revision ||
		old.Classification.Revision != current.Classification.Revision {
		return false
	}
	old.Rule.LastScan, old.Rule.NextScanAt = current.Rule.LastScan, current.Rule.NextScanAt
	if old.Rule != current.Rule {
		return false
	}
	for _, code := range []string{e.ResultCode, group.ResultCode} {
		if code == "METADATA_QUERY_FAILED" || code == "TARGET_EXISTS" {
			return false
		}
	}
	if strings.HasPrefix(group.Message, "查询暂未完成") || strings.HasPrefix(e.Message, "查询暂未完成") {
		return false
	}
	if current.Rule.Failure == "" {
		return e.Failure == nil
	}
	// 失败目录不可用时只合并短时间内的实时事件，下次定时扫描仍会尝试隔离。
	return current.Trigger == "realtime" && (e.Failure == nil || e.Failure.State == "pending") &&
		time.Since(old.UpdatedAt) < time.Minute
}

func (s *MediaOrganizer) skipUnchangedFailures(ctx context.Context, files *mediaOrganizeFiles, run *MediaOrganizeRun, entries []MediaOrganizeEntry) ([]MediaOrganizeEntry, error) {
	wanted := make(map[string]MediaOrganizeEntry)
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.File.MediaType == "video" {
			wanted[entry.File.ID] = entry
			ids = append(ids, entry.File.ID)
		}
	}
	if len(ids) == 0 {
		return entries, nil
	}
	rows, err := s.db.LoadMediaOrganizeFailures(ctx, run.Rule.ID, ids)
	if err != nil {
		return nil, fmt.Errorf("查询整理失败记录: %w", err)
	}
	history, err := s.mediaHistoryWithLive(ctx, rows, run.Rule.ID, run.ID)
	if err != nil {
		return nil, err
	}
	if len(history) == 0 {
		return entries, nil
	}
	// 先用完整稳定文件集确定本轮身份，再判断历史结论是否仍然适用。
	identities, contexts := mediaScanIdentities(run, entries)
	for id, entry := range wanted {
		identities[id] = mediaScanVideoIdentity(identities[id], &entry.File, contexts)
		wanted[id] = entry
	}
	latest := make(map[string]time.Time)
	skip := make(map[string]bool)
	for _, old := range history {
		if old.Rule.ID != run.Rule.ID || mediaRunActive(old.Status) || !mediaOrphanBinding(old.Rule).matches(run.Rule) {
			continue
		}
		blocked := mediaUnconfirmedOwners(old)
		// 隔离目录不可用时批次会在首个错误后停止，未尝试的后续文件同样需要限频。
		unavailable := old.Rule.Failure != "" && slices.ContainsFunc(old.Entries, func(e MediaOrganizeEntry) bool {
			return e.Failure != nil && e.Failure.State == "pending" && e.Failure.Message != ""
		})
		groups := make(map[string]MediaOrganizeGroup, len(old.Groups))
		for _, group := range old.Groups {
			groups[group.ID] = group
		}
		for _, e := range old.Entries {
			id := e.File.ID
			current, ok := wanted[id]
			if !ok || e.File.MediaType != "video" || e.Status == "done" || e.Status == "retained" || e.Reference ||
				!mediaSameFailedSource(e, current, run.Rule.Storage) {
				continue
			}
			at := mediaFailureTime(old, e)
			if !at.After(latest[id]) {
				continue
			}
			latest[id] = at
			// 先选最近结果，临时错误或配置变更不得回退到更早的确定性失败。
			group, exists := groups[e.Group]
			group.clearDefaultMovieSeason(&current.File)
			skip[id] = exists && !blocked[id] && (run.Rule.Failure == "" || unavailable) &&
				mediaGroupIdentityKey(identities[id]) == mediaGroupIdentityKey(group.Identity) &&
				current.File.Season == e.File.Season && current.File.Episode == e.File.Episode && current.File.EndEpisode == e.File.EndEpisode &&
				mediaReusableFailure(old, *run, e, group, files.namingRevision)
		}
	}
	var evidence []MediaOrganizeEntry
	for _, entry := range entries {
		if entry.File.MediaType == "video" && skip[entry.File.ID] {
			files.localPending[entry.File.ID] = true
			entry.Status = "retained"
			evidence = append(evidence, entry)
		}
	}
	if len(evidence) == 0 {
		return entries, nil
	}
	// 保留完整目录候选集，跨目录字幕和公共附件也不能因跳过视频而被误删或重新归属。
	entries = files.holdLocalCompanions(entries, skip)
	if len(evidence) < len(wanted) {
		entries = append(entries, evidence...)
	}
	return entries, nil
}

func mediaFinishedScanFailure(e MediaOrganizeEntry) bool {
	return e.File.MediaType == "video" && e.Status != "done" && e.Status != "retained" && !e.Reference &&
		e.Result != nil && e.Result.Status == "error"
}

// 与本轮终态一起提交，只按当前失败视频的索引读取旧批次。
func (s *MediaOrganizer) mergeScanFailuresLocked(ctx context.Context, run MediaOrganizeRun) ([]string, error) {
	current := make(map[string]MediaOrganizeEntry)
	ids := make([]string, 0, len(run.Entries))
	for _, e := range run.Entries {
		if mediaFinishedScanFailure(e) {
			current[e.File.ID] = e
			ids = append(ids, e.File.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.LoadMediaOrganizeFailures(ctx, run.Rule.ID, ids)
	if err != nil {
		return nil, fmt.Errorf("查询重复整理失败: %w", err)
	}
	if err := s.includeHistoryLocked(rows); err != nil {
		return nil, err
	}
	changed := make([]string, 0)
	kept := s.doc.Runs[:0]
	for _, old := range s.doc.Runs {
		if old.ID == run.ID || old.Rule.ID != run.Rule.ID || !mediaOrphanBinding(old.Rule).matches(run.Rule) ||
			mediaRunActive(old.Status) || s.busyRunLocked(old.ID) || len(s.inFlight[old.ID]) > 0 || s.eventRecoveryPendingLocked(old.ID) {
			kept = append(kept, old)
			continue
		}
		protected := mediaUnconfirmedOwners(old)
		for _, e := range old.Entries {
			// 来源编号可重复使用，不能证明两次隔离保留的是同一份视频和附件。
			if e.Failure != nil && e.Failure.State == "stored" {
				protected[mediaEntryOwner(e)] = true
			}
		}
		removed := make(map[string]bool)
		for _, e := range old.Entries {
			id := e.File.ID
			if e.File.MediaType != "video" || e.Status == "done" || e.Status == "retained" || e.Reference || protected[id] {
				continue
			}
			if newer, ok := current[id]; ok && mediaFailureTime(run, newer).After(mediaFailureTime(old, e)) && mediaSameFailedSource(e, newer, run.Rule.Storage) {
				removed[id] = true
			}
		}
		if len(removed) > 0 {
			s.skipRemovedRetryTasksLocked(&old, removed)
			mediaRemoveResolvedTasks(&old, removed)
			changed = append(changed, old.ID)
			if len(old.Entries) == 0 {
				continue
			}
		}
		kept = append(kept, old)
	}
	clear(s.doc.Runs[len(kept):])
	s.doc.Runs = kept
	if len(changed) > 0 {
		s.normalizeRetryBatchProgressLocked()
	}
	return changed, nil
}

// 仅以已保存的成功证据收敛旧失败；查询交集，不加载无关成功历史或访问存储服务。
func (s *MediaOrganizer) reconcileResolvedFailuresLocked(ctx context.Context, ids []string) error {
	candidates, err := s.db.LoadMediaOrganizeResolvedCandidates(ctx, ids)
	if err != nil {
		return fmt.Errorf("查询已解决的整理失败: %w", err)
	}
	if len(candidates) == 0 {
		return nil
	}
	failedIDs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		failedIDs = append(failedIDs, candidate.RunID)
	}
	slices.Sort(failedIDs)
	failedIDs = slices.Compact(failedIDs)
	if err := s.loadHistoryLocked(ctx, failedIDs, "", ""); err != nil {
		return err
	}
	removed := make(map[string]map[string]bool)
	for _, candidate := range candidates {
		completed, err := mediaDecodeStoredRun(candidate.Completed)
		if err != nil {
			return err
		}
		pos := slices.IndexFunc(s.doc.Runs, func(run MediaOrganizeRun) bool { return run.ID == candidate.RunID })
		if pos < 0 {
			continue
		}
		old := &s.doc.Runs[pos]
		if old.ID == s.active || len(s.inFlight[old.ID]) > 0 || s.eventRecoveryPendingLocked(old.ID) ||
			old.Rule.ID != completed.Rule.ID || !mediaOrphanBinding(old.Rule).matches(completed.Rule) {
			continue
		}
		for _, current := range completed.Entries {
			proof, ok := mediaPrimaryCompletion(current)
			// 成功后重新放回来源的新扫描属于新任务，不能被先前的成功历史吞掉。
			if !ok || proof.At.IsZero() || old.CreatedAt.IsZero() || old.CreatedAt.After(proof.At) {
				continue
			}
			for _, previous := range old.Entries {
				if previous.File.MediaType == "video" && previous.Status != "done" && mediaResolvedSameSource(previous, current, old.Rule.Storage) {
					if removed[old.ID] == nil {
						removed[old.ID] = make(map[string]bool)
					}
					removed[old.ID][previous.File.ID] = true
				}
			}
		}
	}
	changed := make([]string, 0, len(removed))
	for i := range s.doc.Runs {
		run := &s.doc.Runs[i]
		if len(removed[run.ID]) == 0 {
			continue
		}
		s.skipRemovedRetryTasksLocked(run, removed[run.ID])
		mediaRemoveResolvedTasks(run, removed[run.ID])
		changed = append(changed, run.ID)
	}
	if len(changed) == 0 {
		return nil
	}
	s.doc.Runs = slices.DeleteFunc(s.doc.Runs, func(run MediaOrganizeRun) bool { return len(removed[run.ID]) > 0 && len(run.Entries) == 0 })
	s.normalizeRetryBatchProgressLocked()
	if err := s.persistSQLiteLockedContext(ctx, changed); err != nil {
		return err
	}
	for _, id := range changed {
		pos := slices.IndexFunc(s.doc.Runs, func(run MediaOrganizeRun) bool { return run.ID == id })
		if pos < 0 || !mediaRunActive(s.doc.Runs[pos].Status) {
			s.removeActionLocked(id)
		}
	}
	return nil
}

func (s *MediaOrganizer) skipRemovedRetryTasksLocked(run *MediaOrganizeRun, removed map[string]bool) {
	if s.doc.RetryBatch == nil || run.RetryBatchID != s.doc.RetryBatch.ID || !mediaRetryBatchActive(s.doc.RetryBatch.Status) {
		return
	}
	for _, id := range run.TaskFileIDs {
		if removed[id] {
			s.doc.RetryBatch.Skipped++
		}
	}
	progress := s.doc.RetryBatch
	progress.Pending = max(0, progress.Total-progress.Success-progress.Failed-progress.Skipped)
}

func mediaRemoveResolvedTasks(run *MediaOrganizeRun, removed map[string]bool) {
	selected := mediaHasTaskSelection(run)
	run.Entries = slices.DeleteFunc(slices.Clone(run.Entries), func(entry MediaOrganizeEntry) bool {
		return removed[entry.File.ID] || removed[entry.VideoID]
	})
	if removed[run.TaskFileID] {
		run.TaskFileID = ""
	}
	run.TaskFileIDs = slices.DeleteFunc(slices.Clone(run.TaskFileIDs), func(id string) bool { return removed[id] })
	if selected && run.TaskFileID == "" && len(run.TaskFileIDs) == 0 {
		mediaFinishRun(run)
	}
	*run = mediaPersistentRun(*run)
}
