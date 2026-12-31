package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"strm115/backend/internal/model"
)

// GenerateBatch 为每个来源预先落盘，审核项可独立定时重试，不重复执行成功来源。
func (s *ShareTasks) GenerateBatch(ctx context.Context, inputs []GenerateInput) ([]BatchOutcome, error) {
	ctx = s.pinAccount(ctx)
	tasks := make([]*model.ShareTask, len(inputs))
	requests := make([]shareTaskRequest, len(inputs))
	for i, input := range inputs {
		task, req, err := s.prepareTask(shareReplyItemContext(ctx, i), input)
		if err != nil {
			// 尚未调用云端，已记录的任务明确标记失败。
			for j := 0; j < i; j++ {
				_, saveErr := s.finish(ctx, tasks[j], requests[j], nil, err, 0)
				err = errors.Join(err, saveErr)
			}
			return nil, err
		}
		tasks[i], requests[i] = task, req
	}
	return s.executePreparedBatch(ctx, tasks, requests, inputs)
}

// executePreparedBatch 执行已在接收阶段落盘的批次，供网页、Telegram 和订阅共用同一后台队列。
func (s *ShareTasks) executePreparedBatch(ctx context.Context, tasks []*model.ShareTask, requests []shareTaskRequest, inputs []GenerateInput) ([]BatchOutcome, error) {
	if len(tasks) != len(inputs) || len(requests) != len(inputs) {
		return nil, fmt.Errorf("后台批次任务数量不一致")
	}
	if len(tasks) > 1 {
		// 同一条汇总回执包含多个来源，单项重试只能回复原消息。
		for _, req := range requests {
			if req.TelegramReply != nil {
				req.TelegramReply.EditMessageID = 0
			}
		}
	}
	_, mergeNotifications := s.Notifier.(ShareBatchSuccessNotifier)
	mergeNotifications = mergeNotifications && len(inputs) > 1
	executionCtx := ctx
	if mergeNotifications {
		executionCtx = withShareBatchNotificationManaged(ctx)
	}
	notifyBatch := func(outcomes []BatchOutcome) {
		if !mergeNotifications || len(tasks) == 0 {
			return
		}
		for i, task := range tasks {
			if i < len(outcomes) && outcomes[i].Result != nil && outcomes[i].Result.Written > 0 && task.Status == "running" {
				return
			}
		}
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.notifyBatchSuccess(notifyCtx, "batch:"+tasks[0].ID, requests, outcomes)
	}
	if len(requests) > 0 {
		executionCtx = context.WithValue(executionCtx, automationContextKey{}, requests[0].Settings)
		executionCtx = s.withAccountCheck(executionCtx, requests[0].Settings.AccountID)
	}
	if err := checkGenerationAccount(executionCtx); err != nil {
		outcomes := make([]BatchOutcome, len(inputs))
		for i := range outcomes {
			outcomes[i].Result, outcomes[i].Err = s.finish(executionCtx, tasks[i], requests[i], nil, err, 0)
		}
		notifyBatch(outcomes)
		return outcomes, nil
	}
	batch, ok := s.Generator.(BatchGenerator)
	if !ok {
		outcomes := make([]BatchOutcome, len(inputs))
		for i := range inputs {
			if err := executionCtx.Err(); err != nil {
				outcomes[i].Result, outcomes[i].Err = s.finish(executionCtx, tasks[i], requests[i], nil, err, 0)
				continue
			}
			outcomes[i].Result, outcomes[i].Err = s.execute(executionCtx, tasks[i], requests[i])
		}
		notifyBatch(outcomes)
		return outcomes, nil
	}
	started := time.Now()
	outcomes, batchErr := batch.GenerateBatch(executionCtx, inputs)
	if len(outcomes) != len(inputs) {
		outcomes = make([]BatchOutcome, len(inputs))
		batchErr = errors.Join(batchErr, errors.New("合并转存返回结果数量不正确"))
	}
	elapsed := time.Since(started)
	for i := range outcomes {
		out := &outcomes[i]
		if out.Result == nil && out.Err == nil {
			out.Err = batchErr
			if out.Err == nil {
				out.Err = errors.New("合并转存未返回本来源结果")
			}
		}
		requests[i].Merged = out.merged || len(out.RetryRootIDs) > 0 || out.RetryCID != "" && out.RetryCID != "0"
		requests[i].OwnShareCID = out.RetryCID
		requests[i].OwnRootIDs = out.RetryRootIDs
		if requests[i].Merged && out.Result != nil && out.Result.ReshareURL != "" {
			tasks[i].Note = "本来源已纳入合并分享，和同批正常来源共用一个长期分享链接。"
			if !out.Result.Cleaned {
				tasks[i].Note += "共同临时目录尚未清理，请核对转存任务记录。"
			}
		}
		out.Result, out.Err = s.finish(executionCtx, tasks[i], requests[i], out.Result, out.Err, elapsed)
	}
	notifyBatch(outcomes)
	return outcomes, nil
}
