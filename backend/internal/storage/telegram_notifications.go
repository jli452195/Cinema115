package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/model"
)

func (s *Store) EnqueueTelegramNotification(ctx context.Context, n model.TelegramNotification) error {
	return enqueueTelegramNotification(ctx, s.db, n)
}

func enqueueTelegramNotification(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, n model.TelegramNotification) error {
	now := time.Now().Unix()
	result, err := db.ExecContext(ctx, `INSERT INTO telegram_notifications(task_id,bot_id,chat_id,message_id,edit_message_id,thread_id,text,parse_mode,preview_url,photo_url,photo_sent,due,created_at,anime_job_id,anime_generation,anime_kind,anime_phase,anime_block_code,anime_bot_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(task_id,bot_id,chat_id) DO NOTHING`,
		n.TaskID, n.BotID, n.ChatID, n.MessageID, n.EditMessageID, n.ThreadID, n.Text, n.ParseMode, n.PreviewURL, n.PhotoURL, n.PhotoSent, now, now, n.AnimeJobID, n.AnimeGeneration, n.AnimeKind, n.AnimePhase, n.AnimeBlockCode, n.AnimeBotID)
	if err != nil {
		return fmt.Errorf("保存 Telegram 通知: %w", err)
	}
	if n.AnimeJobID == "" && !strings.HasPrefix(n.TaskID, "anime:") {
		return nil
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取 Telegram 通知保存结果: %w", err)
	}
	if inserted == 0 {
		var sameEvent bool
		if n.AnimeJobID != "" {
			if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telegram_notifications WHERE task_id=? AND bot_id=? AND chat_id=? AND anime_job_id=? AND anime_generation=? AND anime_kind=? AND anime_phase=? AND anime_block_code=? AND anime_bot_id=?)`, n.TaskID, n.BotID, n.ChatID, n.AnimeJobID, n.AnimeGeneration, n.AnimeKind, n.AnimePhase, n.AnimeBlockCode, n.AnimeBotID).Scan(&sameEvent); err != nil {
				return fmt.Errorf("复核 Telegram 通知去重归属: %w", err)
			}
		}
		if !sameEvent {
			return fmt.Errorf("Telegram 通知去重键已属于其他事件: %w", ErrAnimeConflict)
		}
	}
	return nil
}

func (s *Store) DueTelegramNotifications(ctx context.Context, botID string, chatID int64, now time.Time) ([]model.TelegramNotification, error) {
	return s.dueTelegramNotifications(ctx, botID, now, `chat_id=? AND task_id NOT GLOB ? AND task_id NOT GLOB ?`, chatID, model.ED2KShareNotificationPrefix+"*", model.ShareReplyNotificationPrefix+"*")
}

// DueED2KShareNotifications 只查询当前允许投递的来源会话。
func (s *Store) DueED2KShareNotifications(ctx context.Context, botID string, chatIDs []int64, now time.Time) ([]model.TelegramNotification, error) {
	return s.dueChatNotifications(ctx, botID, chatIDs, now, model.ED2KShareNotificationPrefix)
}

func (s *Store) DueShareReplyNotifications(ctx context.Context, botID string, chatIDs []int64, now time.Time) ([]model.TelegramNotification, error) {
	return s.dueChatNotifications(ctx, botID, chatIDs, now, model.ShareReplyNotificationPrefix)
}

func (s *Store) dueChatNotifications(ctx context.Context, botID string, chatIDs []int64, now time.Time, prefix string) ([]model.TelegramNotification, error) {
	if len(chatIDs) == 0 {
		return nil, nil
	}
	chats, err := json.Marshal(chatIDs)
	if err != nil {
		return nil, fmt.Errorf("编码分享通知会话: %w", err)
	}
	return s.dueTelegramNotifications(ctx, botID, now, `chat_id IN (SELECT value FROM json_each(?)) AND task_id GLOB ?`, string(chats), prefix+"*")
}

func (s *Store) dueTelegramNotifications(ctx context.Context, botID string, now time.Time, filter string, args ...any) ([]model.TelegramNotification, error) {
	parameters := append([]any{botID, now.Unix()}, args...)
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,bot_id,chat_id,message_id,edit_message_id,thread_id,text,parse_mode,preview_url,photo_url,photo_sent,attempts,anime_job_id,anime_generation,anime_kind,anime_phase,anime_block_code,anime_bot_id FROM telegram_notifications WHERE status='pending' AND bot_id=? AND due<=? AND `+filter+` ORDER BY due,id LIMIT 20`, parameters...)
	if err != nil {
		return nil, fmt.Errorf("查询待发送通知: %w", err)
	}
	defer rows.Close()
	result := make([]model.TelegramNotification, 0, 20)
	for rows.Next() {
		var n model.TelegramNotification
		if err := rows.Scan(&n.ID, &n.TaskID, &n.BotID, &n.ChatID, &n.MessageID, &n.EditMessageID, &n.ThreadID, &n.Text, &n.ParseMode, &n.PreviewURL, &n.PhotoURL, &n.PhotoSent, &n.Attempts, &n.AnimeJobID, &n.AnimeGeneration, &n.AnimeKind, &n.AnimePhase, &n.AnimeBlockCode, &n.AnimeBotID); err != nil {
			return nil, fmt.Errorf("读取通知: %w", err)
		}
		result = append(result, n)
	}
	return result, rows.Err()
}

// ValidateTelegramNotification 在每次外部投递前复核事件，丢弃已恢复或旧代次消息。
func (s *Store) ValidateTelegramNotification(ctx context.Context, n model.TelegramNotification) (bool, error) {
	var current bool
	if id, ok := strings.CutPrefix(n.TaskID, "pool-health:"); ok {
		var err error
		current, err = s.poolNotificationCurrent(ctx, n, id)
		if err != nil {
			return false, fmt.Errorf("复核待发送播放池通知: %w", err)
		}
	} else if key, ok := strings.CutPrefix(n.TaskID, model.ED2KShareNotificationPrefix); ok {
		var err error
		current, err = s.ed2kShareNotificationCurrent(ctx, n, key)
		if err != nil {
			return false, fmt.Errorf("复核待发送 ED2K 分享通知: %w", err)
		}
	} else if key, ok := strings.CutPrefix(n.TaskID, model.ShareReplyNotificationPrefix); ok {
		var err error
		current, err = s.shareReplyNotificationCurrent(ctx, key)
		if err != nil {
			return false, fmt.Errorf("复核待发送分享回执: %w", err)
		}
	} else if n.AnimeJobID != "" {
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telegram_notifications t JOIN anime_notification_events e ON e.job_id=t.anime_job_id AND e.generation=t.anime_generation AND e.kind=t.anime_kind AND e.phase=t.anime_phase AND e.block_code=t.anime_block_code AND e.bot_id=t.anime_bot_id JOIN anime_download_jobs j ON j.id=e.job_id JOIN anime_subscriptions p ON p.id=e.subscription_id JOIN anime_notification_settings c ON c.id=1 WHERE t.id=? AND t.status='pending' AND e.processed=1 AND e.invalidated=0 AND c.bot_id=e.bot_id AND CASE e.kind WHEN 'downloaded' THEN c.download_complete WHEN 'organized' THEN c.organized WHEN 'failed' THEN c.failed ELSE 0 END AND `+animeNotificationCurrentSQL+`)`, n.ID, time.Now().UnixMilli()).Scan(&current)
		if err != nil {
			return false, fmt.Errorf("复核待发送动漫通知: %w", err)
		}
	} else if !strings.HasPrefix(n.TaskID, "anime:") {
		return true, nil
	}
	if current {
		return true, nil
	}
	// 失效或缺少关联的消息统一终止，不从正文推断事件归属。
	if err := s.CompleteTelegramNotification(ctx, n.ID, false); err != nil {
		return false, err
	}
	return false, nil
}

func (s *Store) shareReplyNotificationCurrent(ctx context.Context, key string) (bool, error) {
	taskID, suffix, manual := strings.Cut(key, ":")
	if taskID == "" {
		return false, nil
	}
	expected := 0
	if manual {
		n, err := strconv.Atoi(suffix)
		if err != nil || n <= 0 || strconv.Itoa(n) != suffix {
			return false, nil
		}
		expected = n
	}
	var status string
	var retries int
	err := s.db.QueryRowContext(ctx, `SELECT status, COALESCE(json_extract(record,'$.manualRetries'),0) FROM share_tasks WHERE id=?`, taskID).Scan(&status, &retries)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch status {
	case "queued", "running", "waiting_review", "retry_queued":
		return false, nil
	}
	return retries == expected, nil
}

func (s *Store) poolNotificationCurrent(ctx context.Context, n model.TelegramNotification, rawID string) (bool, error) {
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		return false, nil
	}
	d, err := s.PlaybackPool(ctx)
	if err != nil {
		return false, err
	}
	for i, event := range d.Events {
		if event.ID != id {
			continue
		}
		h := d.Health[event.AccountID]
		if event.BotID == "" || event.BotID != d.Settings.NotificationBotID || event.Since <= 0 || h.FailureSince != event.Since {
			return false, nil
		}
		// 同毫秒内也可能恢复后再次失败，事件顺序补足时间戳的周期隔离。
		for _, later := range d.Events[i+1:] {
			if later.AccountID == event.AccountID && later.State == "ready" {
				return false, nil
			}
		}
		if event.State != "ready" {
			return h.State != "ready", nil
		}
		if h.State != "ready" || event.RecoveryOf == 0 {
			return false, nil
		}
		// 入队不代表送达，恢复消息仅对应同一 Bot 和聊天已发送的异常。
		var sent bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telegram_notifications WHERE task_id=? AND bot_id=? AND chat_id=? AND status='sent')`, "pool-health:"+strconv.FormatUint(event.RecoveryOf, 10), n.BotID, n.ChatID).Scan(&sent)
		return sent, err
	}
	return false, nil
}

func (s *Store) CompleteTelegramNotification(ctx context.Context, id int64, delivered bool) error {
	status := "failed"
	if delivered {
		status = "sent"
	}
	// 留下轻量去重记录，发送结束后不继续保存消息正文。
	_, err := s.db.ExecContext(ctx, `UPDATE telegram_notifications SET status=?,edit_message_id=0,text='',parse_mode='',preview_url='',photo_url='',photo_sent=0 WHERE id=?`, status, id)
	if err != nil {
		return fmt.Errorf("保存通知投递结果: %w", err)
	}
	return nil
}

// MarkTelegramNotificationPhotoSent 记录图片阶段完成或跳过，正文从独立重试预算开始。
func (s *Store) MarkTelegramNotificationPhotoSent(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE telegram_notifications SET photo_sent=1,attempts=0,due=? WHERE id=? AND status='pending'`, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("保存通知图片投递进度: %w", err)
	}
	return nil
}

func (s *Store) RetryTelegramNotification(ctx context.Context, id int64, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE telegram_notifications SET attempts=attempts+1,due=? WHERE id=? AND status='pending'`, next.Unix(), id)
	if err != nil {
		return fmt.Errorf("保存通知重试时间: %w", err)
	}
	return nil
}

func (s *Store) PruneTelegramNotifications(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM telegram_notifications WHERE created_at<?`, before.Unix())
	if err != nil {
		return fmt.Errorf("清理过期通知: %w", err)
	}
	return nil
}
