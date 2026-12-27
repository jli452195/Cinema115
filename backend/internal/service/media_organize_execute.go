package service

import (
	"context"
	"errors"
	"time"
)

func mediaClearMainFileWaiting(entry *MediaOrganizeEntry) {
	if entry.ResultCode == "WAITING_MAIN_FILE" {
		entry.ResultCode = ""
	}
}

// 单项执行与批量回退共用相同的字幕依赖、预约和结果检查点。
func (s *MediaOrganizer) executeMediaEntry(ctx context.Context, files *mediaOrganizeFiles, run *MediaOrganizeRun, index int) error {
	if err := s.checkOrganizeStop(run); err != nil {
		return err
	}
	e := &run.Entries[index]
	if !mediaInRunTask(run, *e) || e.Status != "ready" && e.Status != "error" || e.Relative == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		e.AttachmentKeep = nil
		return err
	}
	indices, releaseEntry := s.beginMediaEntries(run, []int{index})
	if len(indices) == 0 {
		return nil
	}
	defer releaseEntry()
	s.publishMediaEntryProgress(run, e.File.Name)
	defer s.publishMediaEntryProgress(run, "")
	if e.VideoID != "" {
		videoDone := false
		for _, video := range run.Entries {
			if video.File.ID == e.VideoID {
				videoDone = video.Status == "done"
				break
			}
		}
		if !videoDone {
			e.AttachmentKeep = nil
			e.Status, e.Message = "error", "对应视频尚未整理成功，关联文件保留来源"
			e.ResultCode = "WAITING_MAIN_FILE"
			e.Result = &MediaOrganizeResult{Status: e.Status, Message: e.Message, At: time.Now()}
			return s.checkpoint(run)
		}
	}
	mediaClearMainFileWaiting(e)
	var release func()
	var err error
	if run.Rule.Storage == "115" && s.reserve != nil {
		release, err = s.reserve()
		if err != nil {
			e.AttachmentKeep = nil
			e.Status, e.Message = "error", "115 目录忙，请稍后继续"
			e.Result = &MediaOrganizeResult{Status: e.Status, Message: e.Message, At: time.Now()}
			return s.checkpoint(run)
		}
	}
	chosen, choiceErr := s.executeAttachmentChoice(ctx, files, run, index)
	if chosen {
		if release != nil {
			defer release()
		}
		if choiceErr != nil {
			e.Status, e.Message = "error", organizePublicError(choiceErr, files.cookie)
			e.Result = &MediaOrganizeResult{Status: e.Status, Message: e.Message, At: time.Now(), Target: e.Target}
			if err := ctx.Err(); err != nil {
				return err
			}
			if errors.Is(choiceErr, errMediaAttachmentCheckpoint) {
				return choiceErr
			}
		} else {
			mediaAttachmentChoiceResult(e)
			files.forget115SourceEntry(*e)
		}
		return s.checkpoint(run)
	}
	err = files.move(ctx, *e)
	if release != nil {
		release()
	}
	action := ""
	switch {
	case errors.Is(err, errMediaDuplicateDone):
		mediaCD2ApplyDuplicateReceipt(e, err)
		action = "duplicate"
	case errors.Is(err, errMediaTargetExistsDeleted):
		action = "target_exists"
	}
	if err != nil && action == "" {
		e.Status, e.Message = "error", organizePublicError(err, files.cookie)
		if errors.Is(err, errMediaTargetExists) {
			if e.File.MediaType == "subtitle" {
				mediaMarkSubtitleConflict(e)
			} else {
				e.Status, e.ResultCode = "conflict", "TARGET_EXISTS"
			}
		}
	} else {
		e.Status, e.Message, e.Failure = "done", "", nil
	}
	e.Result = &MediaOrganizeResult{Status: e.Status, Action: action, Message: e.Message, At: time.Now(), Target: e.Target}
	if action != "" {
		e.Result.Message = mediaCompletionMessage(run.Rule.Storage, action)
	}
	if err := s.checkpoint(run); err != nil {
		return err
	}
	files.forget115SourceEntry(*e)
	s.tryCleanup115EmptyDirectories(ctx, files, run)
	return ctx.Err()
}
