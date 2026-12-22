package service

import (
	"context"
	"errors"

	"strm115/backend/internal/model"
)

// ShareTelegramReply 只记录原会话及回执位置，发送时再读取当前 Bot 配置。
type ShareTelegramReply struct {
	BotConfigID      string  `json:"botConfigId,omitempty"`
	BotID            string  `json:"botId,omitempty"`
	ChatID           int64   `json:"chatId,omitempty"`
	SourceMessageID  int64   `json:"sourceMessageId,omitempty"`
	SourceMessageIDs []int64 `json:"-"`
	ThreadID         int64   `json:"threadId,omitempty"`
	EditMessageID    int64   `json:"editMessageId,omitempty"`
}

type ShareReplyNotifier interface {
	NotifyShareReply(context.Context, ShareTelegramReply, string, int, GenerateInput, *GenerationResult, error) error
}

type shareTelegramReplyKey struct{}

func WithShareTelegramReply(ctx context.Context, reply ShareTelegramReply) context.Context {
	return context.WithValue(ctx, shareTelegramReplyKey{}, reply)
}

// 合并批次按来源拆分，单项任务只保留自己的原消息编号。
func shareReplyItemContext(ctx context.Context, index int) context.Context {
	reply, ok := ctx.Value(shareTelegramReplyKey{}).(ShareTelegramReply)
	if !ok || len(reply.SourceMessageIDs) == 0 {
		return ctx
	}
	if index < len(reply.SourceMessageIDs) && reply.SourceMessageIDs[index] > 0 {
		reply.SourceMessageID = reply.SourceMessageIDs[index]
	}
	reply.SourceMessageIDs = nil
	return WithShareTelegramReply(ctx, reply)
}

// ShareSuccessNotifier 只接收完成后的分享信息，不接收 Cookie 或账号配置。
type ShareSuccessNotifier interface {
	NotifyShareSuccess(context.Context, string, string, GenerateInput, *GenerationResult, error) error
}

type ShareBatchSuccessNotifier interface {
	NotifyShareBatchSuccess(context.Context, string, string, []GenerateInput, []BatchOutcome) error
}

type shareReplyManagedKey struct{}
type shareBatchNotificationManagedKey struct{}

// WithShareReplyManaged 表示调用者会更新原 Telegram 回执，避免再次发送独立通知。
// 标记只属于当前调用，后台重试从任务记录恢复回执位置。
func WithShareReplyManaged(ctx context.Context) context.Context {
	return context.WithValue(ctx, shareReplyManagedKey{}, true)
}

func withShareBatchNotificationManaged(ctx context.Context) context.Context {
	return context.WithValue(ctx, shareBatchNotificationManagedKey{}, true)
}

func (s *ShareTasks) notifyShareReply(ctx context.Context, task *model.ShareTask, req shareTaskRequest, result *GenerationResult) {
	managed, _ := ctx.Value(shareReplyManagedKey{}).(bool)
	notifier, ok := s.Notifier.(ShareReplyNotifier)
	if managed || !ok || req.TelegramReply == nil || req.TelegramReply.ChatID == 0 || task.Status == "waiting_review" {
		return
	}
	// 使用已脱敏并落盘的终态原因，避免把上游错误中的凭据带入通知。
	var finalErr error
	if task.Error != "" {
		finalErr = errors.New(task.Error)
	}
	// 复用新分享执行重试时，回执仍应区分用户提交的原链接和已创建的分享。
	if task.ShareURL != "" && req.Input.URL == task.ShareURL && task.SourceURL != "" {
		req.Input.URL, req.Input.Password = task.SourceURL, ""
		var display GenerationResult
		if result != nil {
			display = *result
		}
		display.ReshareURL = task.ShareURL
		result = &display
	}
	if err := notifier.NotifyShareReply(ctx, *req.TelegramReply, task.ID, task.ManualRetries, req.Input, result, finalErr); err != nil && s.Logs != nil {
		s.Logs.Append("Telegram", task.ID, "生成通知", "ERROR", "分享任务回执未能入队："+err.Error())
	}
}

func (s *ShareTasks) notifySuccess(ctx context.Context, taskID string, input GenerateInput, result *GenerationResult, generationErr error) {
	managed, _ := ctx.Value(shareReplyManagedKey{}).(bool)
	batchManaged, _ := ctx.Value(shareBatchNotificationManagedKey{}).(bool)
	if s.Notifier == nil || managed || batchManaged || result == nil || result.Written < 1 {
		return
	}
	settings, _ := ctx.Value(automationContextKey{}).(AutomationSettings)
	if !settings.TelegramEnabled {
		return
	}
	if err := s.Notifier.NotifyShareSuccess(ctx, settings.BotID, taskID, input, result, generationErr); err != nil {
		// 通知属于独立副作用，不能触发重新生成或重复转存。
		if s.Logs != nil {
			s.Logs.Append("Telegram", taskID, "生成通知", "ERROR", "STRM 已生成，但通知未能入队："+err.Error())
		}
	}
}

func (s *ShareTasks) notifyBatchSuccess(ctx context.Context, taskID string, requests []shareTaskRequest, outcomes []BatchOutcome) {
	managed, _ := ctx.Value(shareReplyManagedKey{}).(bool)
	notifier, ok := s.Notifier.(ShareBatchSuccessNotifier)
	if managed || !ok || len(requests) < 2 || len(requests) != len(outcomes) {
		return
	}
	settings := requests[0].Settings
	if !settings.TelegramEnabled {
		return
	}
	written := 0
	inputs := make([]GenerateInput, len(requests))
	for i := range requests {
		inputs[i] = requests[i].Input
		var waiting *ShareReviewRetryError
		if outcomes[i].Result != nil && !errors.As(outcomes[i].Err, &waiting) {
			written += outcomes[i].Result.Written
		}
	}
	if written < 1 {
		return
	}
	if err := notifier.NotifyShareBatchSuccess(ctx, settings.BotID, taskID, inputs, outcomes); err != nil && s.Logs != nil {
		s.Logs.Append("Telegram", taskID, "生成通知", "ERROR", "STRM 批次已生成，但汇总通知未能入队："+err.Error())
	}
}
