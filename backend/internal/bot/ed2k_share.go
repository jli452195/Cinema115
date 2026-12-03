package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

const ed2kShareMode = "ed2k_share"

// ED2KShareSubmitter 只创建持久化批次，离线、发布和回收由分享服务处理。
type ED2KShareSubmitter interface {
	Submit(context.Context, service.ED2KShareInput) (service.ED2KShareTask, error)
}

func ed2kShareLinkLimitHint(kind string, count int) string {
	if kind == ed2kShareMode && count > service.MaxED2KShareLinks {
		return fmt.Sprintf("ED2K 转 115 分享每批最多 %d 个链接，请拆分后重新发送", service.MaxED2KShareLinks)
	}
	return ""
}

func (b *Telegram) resolveED2KShareTarget(expected *service.ED2KShareBotTarget) (service.ED2KShareBotTarget, string) {
	const changed = "ED2K 转 115 分享的 Bot 分配或目录已变化，请检查配置后重新发送"
	if b.ED2KShareTarget == nil || b.ED2KShare == nil {
		return service.ED2KShareBotTarget{}, changed
	}
	current, err := b.ED2KShareTarget()
	if errors.Is(err, service.ErrED2KShareNotReady) || errors.Is(err, service.ErrGenerationInput) {
		return current, strings.TrimPrefix(err.Error(), service.ErrGenerationInput.Error()+"：")
	}
	if err != nil || expected != nil && current != *expected {
		return current, changed
	}
	return current, ""
}

func (b *Telegram) enqueueED2KShareBatch(state *telegramState, updateID int64, message *telegramMessage, items []messageShare, target service.ED2KShareBotTarget, textDocument bool, now time.Time) {
	state.Queue = append(state.Queue, &messageBatch{
		UpdateID: updateID, ChatID: message.Chat.ID, MessageID: message.ID, ThreadID: message.ThreadID,
		Mode: ed2kShareMode, ReadyAt: now, TextDocument: textDocument, Items: items,
		ED2KShareTarget: &target, ED2KRequestID: ed2kShareRequestID(b.ed2kShareBotID(), updateID),
	})
	b.Logs.Append("Telegram", fmt.Sprintf("消息-%d", message.ID), "ED2K 转 115 分享", "INFO", fmt.Sprintf("收到 %d 个链接并加入提交队列", len(items)))
}

func (b *Telegram) ed2kShareBotID() string {
	return strings.SplitN(b.Token, ":", 2)[0]
}

// 同一 Bot 更新重放时继续使用原请求号，轮换同一 Bot 的令牌也不影响请求号。
func ed2kShareRequestID(botID string, updateID int64) string {
	sum := sha256.Sum256([]byte("cinema115-ed2k-share-telegram\x00" + botID + "\x00" + strconv.FormatInt(updateID, 10)))
	return hex.EncodeToString(sum[:])
}

func (b *Telegram) processED2KShare(ctx context.Context, state *telegramState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	batch := state.Batch
	botID := b.ed2kShareBotID()
	text := "ED2K 转 115 分享的原消息已失效，请重新发送。"
	if botID != "" && batch.ChatID > 0 && batch.MessageID > 0 && batch.ED2KShareTarget != nil &&
		batch.ED2KRequestID == ed2kShareRequestID(botID, batch.UpdateID) {
		text = b.submitED2KShare(ctx, batch, botID)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	batch.Next = len(batch.Items)
	state.Pending = &pendingReply{UpdateID: batch.UpdateID, ChatID: batch.ChatID, MessageID: batch.MessageID, ThreadID: batch.ThreadID, Text: text}
	if err := b.save(*state); err != nil {
		return fmt.Errorf("保存 Telegram ED2K 转 115 分享提交结果: %w", err)
	}
	return nil
}

func (b *Telegram) submitED2KShare(ctx context.Context, batch *messageBatch, botID string) string {
	if _, hint := b.resolveED2KShareTarget(batch.ED2KShareTarget); hint != "" {
		return hint + "。"
	}
	links := make([]string, len(batch.Items))
	for i, item := range batch.Items {
		links[i] = item.URL
	}
	result, err := b.ED2KShare.Submit(ctx, service.ED2KShareInput{
		RequestID: batch.ED2KRequestID, Links: links, BotTarget: batch.ED2KShareTarget,
		Telegram: &model.ED2KShareTelegram{BotID: botID, ChatID: batch.ChatID, MessageID: batch.MessageID, ThreadID: batch.ThreadID},
	})
	if ctx.Err() != nil {
		return ""
	}
	if err != nil {
		b.Logs.Append("Telegram", fmt.Sprintf("批次-%d", batch.UpdateID), "ED2K 转 115 分享", "ERROR", "未能确认 ED2K 转 115 分享批次已接收")
		if errors.Is(err, service.ErrED2KShareNotReady) || errors.Is(err, service.ErrGenerationInput) {
			return strings.TrimPrefix(err.Error(), service.ErrGenerationInput.Error()+"：")
		}
		return "未能确认 ED2K 转 115 分享批次已接收，请查看管理页任务记录。"
	}
	b.Logs.Append("Telegram", result.ID, "ED2K 转 115 分享", "INFO", fmt.Sprintf("批次已接收，共 %d 个文件", result.Total))
	return fmt.Sprintf("已接收 ED2K 转 115 分享批次，共 %d 个文件。\n批次号：%s\n可在管理页查看处理进度。", result.Total, result.ID)
}
