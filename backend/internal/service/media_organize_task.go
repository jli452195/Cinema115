package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/naming"
)

type MediaOrganizeCorrection struct {
	FileID       string `json:"fileId"`
	Kind         string `json:"kind,omitempty"`
	TMDBID       int    `json:"tmdbId,omitempty"`
	IgnoreTMDBID bool   `json:"ignoreTmdbId,omitempty"`
	Season       *int   `json:"season,omitempty"`
	Episode      *int   `json:"episode,omitempty"`
}

func (input MediaOrganizeCorrection) conflictingIgnore() bool {
	return input.IgnoreTMDBID && (input.TMDBID > 0 || input.Season != nil || input.Episode != nil)
}

// 单任务重试仅选择当前视频及其附件，选择范围随检查点保存。
func (s *MediaOrganizer) Retry(id string, input MediaOrganizeCorrection) (MediaOrganizeTask, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.RetryContext(ctx, id, input)
}

func (s *MediaOrganizer) RetryContext(ctx context.Context, id string, input MediaOrganizeCorrection) (MediaOrganizeTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if input.FileID == "" || input.TMDBID < 0 || input.conflictingIgnore() || input.TMDBID > 0 && input.Kind != "movie" && input.Kind != "tv" ||
		input.Season != nil && (*input.Season < 0 || *input.Season > 1000) ||
		input.Episode != nil && (*input.Episode < 0 || *input.Episode > 10000) {
		return MediaOrganizeTask{}, ErrMediaOrganizeInput
	}
	defer s.releaseHistoryLocked()
	if err := s.reconcileResolvedFailuresLocked(ctx, []string{id}); err != nil {
		return MediaOrganizeTask{}, err
	}
	if err := s.loadHistoryLocked(ctx, []string{id}, "", ""); err != nil {
		return MediaOrganizeTask{}, err
	}
	for i := range s.doc.Runs {
		run := &s.doc.Runs[i]
		if run.ID != id {
			continue
		}
		if s.busyRunLocked(id) || mediaRunActive(run.Status) || s.eventRecoveryPendingLocked(id) {
			return MediaOrganizeTask{}, ErrMediaOrganizeBusy
		}
		if err := mediaPrepareRetry(run, input); err != nil {
			return MediaOrganizeTask{}, err
		}
		run.TaskFileIDs = nil
		run.RetryBatchID = ""
		run.TaskFileID, run.Status = input.FileID, "queued"
		run.UpdatedAt = s.localMonitorSettings().now()
		run.Message = "等待重新整理当前任务"
		if err := s.persistLocked(run.ID); err != nil {
			return MediaOrganizeTask{}, err
		}
		s.enqueueActionLocked(id, "retry")
		s.notify()
		var snapshot MediaOrganizeRun
		cloneMediaRun(*run, &snapshot)
		for _, task := range mediaTasks(snapshot) {
			if task.FileID == input.FileID {
				return task, nil
			}
		}
	}
	return MediaOrganizeTask{}, ErrMediaOrganizeInput
}

// 重试准备仅修改传入快照，由调用方统一持久化并登记队列。
func mediaPrepareRetry(run *MediaOrganizeRun, input MediaOrganizeCorrection) error {
	pos := slices.IndexFunc(run.Entries, func(e MediaOrganizeEntry) bool { return e.File.MediaType == "video" && e.File.ID == input.FileID })
	if pos < 0 || input.conflictingIgnore() {
		return ErrMediaOrganizeInput
	}
	video := &run.Entries[pos]
	unfinished := false
	for _, e := range run.Entries {
		if mediaInTask(e, input.FileID) && e.Status != "done" && e.Status != "retained" {
			unfinished = true
		}
	}
	if !unfinished {
		return fmt.Errorf("%w：当前任务已完成", ErrMediaOrganizeInput)
	}
	correcting := input.IgnoreTMDBID || input.TMDBID > 0 || input.Season != nil || input.Episode != nil
	if video.Status == "done" && correcting {
		return fmt.Errorf("%w：已完成的主文件不能修改，仅可重试失败附件", ErrMediaOrganizeInput)
	}
	if correcting {
		for _, entry := range run.Entries {
			if !mediaInTask(entry, input.FileID) {
				continue
			}
			if entry.P115Move != nil {
				return fmt.Errorf("%w：文件写入结果待核实，请先直接重试，核实后再修改作品或季集", ErrMediaOrganizeInput)
			}
		}
	}
	if err := run.prepareClassification(); err != nil {
		return err
	}
	if err := run.prepareRecognition(); err != nil {
		return err
	}
	if video.Status != "done" {
		old := slices.IndexFunc(run.Groups, func(g MediaOrganizeGroup) bool { return g.ID == video.Group })
		if old < 0 {
			return ErrMediaOrganizeInput
		}
		group := run.Groups[old]
		if input.IgnoreTMDBID && group.IgnoreTMDBID {
			return fmt.Errorf("%w：已忽略旧编号，请直接重试", ErrMediaOrganizeInput)
		}
		if input.IgnoreTMDBID && group.TMDBID > 0 {
			return fmt.Errorf("%w：已匹配作品，请直接更换作品", ErrMediaOrganizeInput)
		}
		// 先在副本中核实来源声明，拒绝无效修正时不改动原文件和附件。
		candidate := *video
		if candidate.P115Move == nil && candidate.File.Episode == 0 && !candidate.File.EpisodeExplicit && input.Episode == nil {
			inferred := candidate.File
			mediaOrganizeFileNumbering(&inferred)
			if mediaOrganizeHasNumbering(inferred) {
				candidate.File.Episode, candidate.File.EndEpisode = inferred.Episode, inferred.EndEpisode
				candidate.File.EpisodeExplicit = inferred.EpisodeExplicit
			}
		}
		if group.TMDBID == 0 && input.TMDBID == 0 {
			group.Identity = mediaRetryIdentity(run, &candidate, group.Identity)
		}
		if input.IgnoreTMDBID && strings.TrimSpace(group.Identity.Name) == "" {
			return fmt.Errorf("%w：来源中没有可供重搜的片名，请手动选择作品", ErrMediaOrganizeInput)
		}
		if input.IgnoreTMDBID && group.Identity.TMDBID == 0 && !mediaHasTMDBIDConflict(group.Identity) {
			return fmt.Errorf("%w：来源中没有可忽略的 TMDB 编号", ErrMediaOrganizeInput)
		}
		// 普通重试也会重新读取原始路径，必须在重建后持续排除已忽略的编号。
		if input.IgnoreTMDBID || group.IgnoreTMDBID {
			group.IgnoreTMDBID = true
			// 按片名重搜时解除目录弱分类，明确类型和季集编号仍约束搜索范围。
			if group.Identity.KindFromCategory && !group.Identity.SeasonExplicit && !mediaOrganizeHasNumbering(candidate.File) &&
				input.Season == nil && input.Episode == nil {
				group.Identity.Kind, group.Identity.KindSource = "", ""
			}
			group.Identity.TMDBID, group.Identity.TMDBIDSource, group.Identity.KindFromCategory = 0, "", false
			conflicts := strings.Split(group.Identity.Conflict, ",")
			group.Identity.Conflict = strings.Join(slices.DeleteFunc(conflicts, func(code string) bool { return code == "TMDB_ID_CONFLICT" }), ",")
			if input.IgnoreTMDBID {
				group.Message, group.ResultCode, candidate.Message = "", "", ""
			}
		}
		// 重试时补齐旧记录缺失的分辨率，保留已有命名标签及目录继承信息。
		if video.P115Move == nil && video.File.NamingValues[naming.Resolution] == "" {
			values, err := mediafacts.ValuesWithRecognition(video.File.Name, DownloadFileSpec{}.Spec, run.Recognition)
			if err != nil {
				return fmt.Errorf("补齐重试文件信息: %w", err)
			}
			if resolution := values[naming.Resolution]; resolution != "" {
				if candidate.File.NamingValues == nil {
					candidate.File.NamingValues = values
				} else {
					candidate.File.NamingValues[naming.Resolution] = resolution
				}
			}
		}
		*video = candidate
		group.ID = "task:" + input.FileID
		// 人工填写的零集也是明确编号，再次重试时同样保留季集约束。
		if input.Season != nil || input.Episode != nil || group.Identity.SeasonExplicit || mediaOrganizeHasNumbering(video.File) {
			group.constrainNumberedKind()
		}
		if input.Season != nil {
			group.Identity.Season, group.Identity.SeasonExplicit = *input.Season, true
			group.MatchedSeason = mediaOptionalNumber(input.Season)
		}
		if input.TMDBID > 0 {
			group.IgnoreTMDBID = false
			group.Kind, group.TMDBID = input.Kind, input.TMDBID
			group.Title, group.Year, group.Message = "", "", ""
			group.ResultCode = "MATCHED"
		}
		gi := slices.IndexFunc(run.Groups, func(g MediaOrganizeGroup) bool { return g.ID == group.ID })
		if gi < 0 {
			run.Groups = append(run.Groups, group)
		} else {
			run.Groups[gi] = group
		}
		for j := range run.Entries {
			if mediaInTask(run.Entries[j], input.FileID) {
				run.Entries[j].Group = group.ID
			}
		}
	}
	// 附件按当前文件事实重新判断，不重放上次尝试的回收选择。
	for j := range run.Entries {
		if mediaInTask(run.Entries[j], input.FileID) {
			run.Entries[j].AttachmentKeep = nil
		}
	}
	if input.Season != nil {
		video.File.Season = *input.Season
	}
	if input.Episode != nil {
		video.File.Episode = *input.Episode
		video.File.EpisodeExplicit = true
		video.File.EndEpisode = 0
	}
	if video.Status != "done" {
		video.Result, video.ResultCode = nil, ""
		video.UpdatedAt = time.Now()
	}
	return nil
}

// 未匹配任务按原始路径重建文件和目录声明，保留人工季集和待核实的写入计划。
func mediaRetryIdentity(run *MediaOrganizeRun, video *MediaOrganizeEntry, old mediafacts.Identity) mediafacts.Identity {
	if old.Conflict != "" || video.P115Move != nil || video.CD2Current != nil && (video.Failure == nil || video.Failure.State != "stored") ||
		video.Failure != nil && video.Failure.State == "moving" {
		return old
	}
	facts := mediaOrganizeFilenameFacts(video.File.Name)
	video.File.filenameFacts = &facts
	entries := []MediaOrganizeEntry{*video}
	// 带描述标签的裸编号仍需同目录连续集号佐证。
	if mediaIdentityDescriptionTag.MatchString(video.File.Name) {
		entries = run.Entries
	}
	identities, contexts := mediaScanIdentities(run, entries)
	fresh := identities[video.File.ID]
	if fresh.Conflict != "" || fresh.Name == "" && fresh.TMDBID == 0 || old.TMDBID != 0 && old.TMDBID != fresh.TMDBID {
		return old
	}
	if mediaOrganizeHasNumbering(video.File) {
		inferred := video.File
		fresh = mediaResolveEpisodeIdentity(fresh, &inferred, contexts)
		if !video.File.EpisodeExplicit {
			video.File.Episode, video.File.EndEpisode = inferred.Episode, inferred.EndEpisode
		}
	}
	if old.SeasonExplicit {
		fresh.Season, fresh.SeasonExplicit, fresh.SeasonSource = old.Season, true, old.SeasonSource
	}
	return fresh
}
