package bot

import (
	"context"
	"slices"
	"time"
)

const (
	maxActivePanels  = 50
	maxPanelCleanups = 100
	panelLifetime    = 10 * time.Minute
)

type activePanel struct {
	CommandMessageID int64     `json:"commandMessageID,omitempty"`
	ChatID           int64     `json:"chatID"`
	MessageID        int64     `json:"messageID"`
	UpdateID         int64     `json:"updateID"`
	KeepText         bool      `json:"keepText"`
	Expires          time.Time `json:"expires"`
}

type panelCleanup struct {
	UserMessage bool  `json:"userMessage,omitempty"`
	ChatID      int64 `json:"chatID"`
	MessageID   int64 `json:"messageID"`
	KeepText    bool  `json:"keepText"`
}

func (s *telegramState) activePanel(chatID int64) *activePanel {
	for _, p := range s.ActivePanels {
		if p != nil && p.ChatID == chatID {
			return p
		}
	}
	return nil
}

func (s *telegramState) queuePanelCleanup(next panelCleanup) {
	if next.ChatID <= 0 || next.MessageID <= 0 {
		return
	}
	for i, task := range s.PanelCleanups {
		if task.ChatID == next.ChatID && task.MessageID == next.MessageID {
			// 主动关闭优先于已排队的撤按钮操作。
			s.PanelCleanups[i].KeepText = task.KeepText && next.KeepText
			s.PanelCleanups[i].UserMessage = task.UserMessage || next.UserMessage
			return
		}
	}
	if len(s.PanelCleanups) >= maxPanelCleanups {
		s.PanelCleanups = s.PanelCleanups[len(s.PanelCleanups)-maxPanelCleanups+1:]
	}
	s.PanelCleanups = append(s.PanelCleanups, next)
}

// 指令先于卡片到达，即使同轮被新命令取代、卡片尚未发出，也要单独回收纯指令。
func (s *telegramState) queuePanelPair(p *activePanel) {
	s.queuePanelCleanup(panelCleanup{ChatID: p.ChatID, MessageID: p.MessageID, KeepText: p.KeepText})
	if !p.KeepText && p.CommandMessageID > 0 {
		s.queuePanelCleanup(panelCleanup{ChatID: p.ChatID, MessageID: p.CommandMessageID, UserMessage: true})
	}
}

func (s *telegramState) retirePanel(chatID int64) {
	s.ActivePanels = slices.DeleteFunc(s.ActivePanels, func(p *activePanel) bool {
		if p == nil {
			return true
		}
		if p.ChatID != chatID {
			return false
		}
		s.queuePanelPair(p)
		return true
	})
}

func (s *telegramState) trackPanel(r *pendingReply, commandMessageID int64, now time.Time) {
	p := s.activePanel(r.ChatID)
	if p == nil || r.EditMessageID == 0 || p.MessageID != r.EditMessageID {
		s.retirePanel(r.ChatID)
		if len(s.ActivePanels) >= maxActivePanels {
			s.retirePanel(s.ActivePanels[0].ChatID)
		}
		p = &activePanel{ChatID: r.ChatID, MessageID: r.EditMessageID, CommandMessageID: commandMessageID}
		s.ActivePanels = append(s.ActivePanels, p)
	}
	p.UpdateID = r.UpdateID
	p.KeepText = r.Query != "" || r.ModeGeneration != 0
	p.Expires = now.Add(panelLifetime)
	r.CapturePanelMessage = r.EditMessageID == 0
	r.EditPanel = r.EditMessageID > 0
}

// 过期或超出上限时只处理原私聊的面板，不触碰业务回执和用途选择消息。
func (b *Telegram) prunePanels(s *telegramState, now time.Time) bool {
	n := len(s.ActivePanels)
	if n == 0 {
		return false
	}
	seen := make(map[int64]bool, min(n, maxActivePanels))
	for i := n - 1; i >= 0; i-- {
		p := s.ActivePanels[i]
		switch {
		case p == nil || p.ChatID <= 0 || !b.AllowedChats[p.ChatID]:
		case seen[p.ChatID]:
		case !now.Before(p.Expires) || len(seen) >= maxActivePanels:
			s.queuePanelPair(p)
		default:
			seen[p.ChatID] = true
			continue
		}
		s.ActivePanels[i] = nil
	}
	s.ActivePanels = slices.DeleteFunc(s.ActivePanels, func(p *activePanel) bool { return p == nil })
	return n != len(s.ActivePanels)
}

// 同轮更新可能连续打开多张卡片。仅最新一张挂按钮，已产生的查询正文仍然发送。
func (s *telegramState) preparePanelReply(r *pendingReply) bool {
	if !r.CapturePanelMessage && !r.EditPanel {
		return true
	}
	p := s.activePanel(r.ChatID)
	if p != nil && p.MessageID == r.EditMessageID && p.UpdateID == r.UpdateID {
		return true
	}
	if r.CapturePanelMessage && (r.Query != "" || r.ModeGeneration != 0) {
		if r.ModeGeneration != 0 && !slices.ContainsFunc(s.ChatModes, func(lock *chatModeLock) bool {
			return lock.ChatID == r.ChatID && lock.Generation == r.ModeGeneration
		}) {
			return false
		}
		r.CapturePanelMessage = false
		r.ReplyMarkup = nil
		return true
	}
	return false
}

func (b *Telegram) cleanPanel(ctx context.Context, task panelCleanup) {
	if task.ChatID <= 0 || task.MessageID <= 0 || !b.AllowedChats[task.ChatID] || ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	input := map[string]any{"chat_id": task.ChatID, "message_id": task.MessageID}
	if task.UserMessage {
		// 用户指令不能由 Bot 编辑，删除失败也不降级或重试。
		if err := b.call(ctx, "deleteMessage", input, nil); err != nil {
			b.Logs.Append("Telegram", "", "Bot", "DEBUG", "私聊指令清理未完成，已跳过")
		}
		return
	}
	if !task.KeepText {
		if err := b.call(ctx, "deleteMessage", input, nil); err == nil {
			return
		}
	}
	// 超过 Telegram 删除时限或卡片已删除时，最多再尝试一次撤销键盘。
	input["reply_markup"] = map[string]any{"inline_keyboard": keyboard{}}
	if err := b.call(ctx, "editMessageReplyMarkup", input, nil); err != nil {
		b.Logs.Append("Telegram", "", "Bot", "DEBUG", "面板清理未完成，已跳过")
	}
}

// 只有清理协程访问出站任务副本，不持有处理进度或等待队列的引用。
func (b *Telegram) panelCleaner(ctx context.Context) (chan<- panelCleanup, func()) {
	ctx, cancel := context.WithCancel(ctx)
	jobs := make(chan panelCleanup, maxPanelCleanups)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case task := <-jobs:
				b.cleanPanel(ctx, task)
			}
		}
	}()
	return jobs, func() { cancel(); <-done }
}

func (b *Telegram) dispatchPanelCleanups(s *telegramState, jobs chan<- panelCleanup) {
	for _, task := range s.PanelCleanups {
		select {
		case jobs <- task:
		default:
			b.Logs.Append("Telegram", "", "Bot", "DEBUG", "面板清理队列已满，已跳过")
		}
	}
	s.PanelCleanups = nil
}
