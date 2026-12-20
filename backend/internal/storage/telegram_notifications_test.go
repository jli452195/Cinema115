package storage

import (
	"context"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestNotificationMigrationRetryAndRetention(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, "DROP TABLE follow_bot_jobs; DROP TABLE website_notifications; DROP TABLE follow_checks; DROP TABLE follow_settings; DROP TABLE user_follows; DROP TABLE follow_requests;  DROP TABLE telegram_notifications; PRAGMA user_version=6;"); err != nil {
		t.Fatal(err)
	}
	if err := s.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	n := model.TelegramNotification{TaskID: "task", BotID: "123", ChatID: 42, Text: "生成成功", PreviewURL: "https://115.com/s/source"}
	if err := s.EnqueueTelegramNotification(ctx, n); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	list, err := s.DueTelegramNotifications(ctx, "123", 42, now)
	if err != nil || len(list) != 1 {
		t.Fatal("通知未入队", err)
	}
	if err := s.RetryTelegramNotification(ctx, list[0].ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, err = s.DueTelegramNotifications(ctx, "123", 42, now)
	if err != nil || len(list) != 0 {
		t.Fatal("重试时间不正确", err)
	}
	list, err = s.DueTelegramNotifications(ctx, "123", 42, now.Add(time.Hour))
	if err != nil || len(list) != 1 || list[0].Attempts != 1 {
		t.Fatal("重试次数未持久化", err)
	}
	if err := s.CompleteTelegramNotification(ctx, list[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueueTelegramNotification(ctx, n); err != nil {
		t.Fatal(err)
	}
	list, err = s.DueTelegramNotifications(ctx, "123", 42, now.Add(time.Hour))
	if err != nil || len(list) != 0 {
		t.Fatal("已终止任务重新进入发送队列", err)
	}
	var text, preview string
	if err := s.db.QueryRowContext(ctx, "SELECT text,preview_url FROM telegram_notifications").Scan(&text, &preview); err != nil || text != "" || preview != "" {
		t.Fatal("结束后未清除正文", err)
	}
	if err := s.PruneTelegramNotifications(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM telegram_notifications").Scan(&count); err != nil || count != 0 {
		t.Fatal("过期记录未清理", err)
	}
}

func TestShareReplyNotificationMigrationAndRouting(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE telegram_notifications DROP COLUMN edit_message_id;
INSERT INTO telegram_notifications(task_id,bot_id,chat_id,text,preview_url,due,created_at) VALUES('legacy','123',-42,'旧消息','',0,0);
PRAGMA user_version=83;`); err != nil {
		t.Fatal(err)
	}
	if err := s.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion || version < 84 {
		t.Fatal(version, err)
	}
	n := model.TelegramNotification{TaskID: model.ShareReplyNotificationPrefix + "task", BotID: "123", ChatID: -42, MessageID: 101, ThreadID: 8, EditMessageID: 900, Text: "审核结束"}
	if err := s.SaveShareTask(ctx, model.ShareTask{ID: "task", Status: "success"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueueTelegramNotification(ctx, n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA user_version=83"); err != nil {
		t.Fatal(err)
	}
	if err := s.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Minute)
	if due, err := s.DueTelegramNotifications(ctx, "123", -42, now); err != nil || len(due) != 1 || due[0].TaskID != "legacy" || due[0].EditMessageID != 0 {
		t.Fatal(due, err)
	}
	if due, err := s.DueShareReplyNotifications(ctx, "123", []int64{42}, now); err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	due, err := s.DueShareReplyNotifications(ctx, "123", []int64{42, -42}, now)
	if err != nil || len(due) != 1 || due[0].EditMessageID != 900 || due[0].MessageID != 101 || due[0].ThreadID != 8 {
		t.Fatal(due, err)
	}
	if valid, err := s.ValidateTelegramNotification(ctx, due[0]); err != nil || !valid {
		t.Fatal("终态回执未通过复核", err)
	}
	if err := s.CompleteTelegramNotification(ctx, due[0].ID, true); err != nil {
		t.Fatal(err)
	}
	var editID int64
	if err := s.db.QueryRow("SELECT edit_message_id FROM telegram_notifications WHERE id=?", due[0].ID).Scan(&editID); err != nil || editID != 0 {
		t.Fatal(editID, err)
	}
}

func TestShareReplyNotificationChecksStatusAndManualRetries(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	for _, tc := range []struct {
		key, status string
		retries     int
		want        bool
	}{
		{"task", "queued", 0, false},
		{"task", "retry_queued", 0, false},
		{"task:1", "running", 1, false},
		{"task:1", "waiting_review", 1, false},
		{"task", "success", 1, false},
		{"task:1", "success", 1, true},
		{"task:2", "cancelled", 2, true},
		{"task", "review", 0, true},
		{"missing", "failed", 0, false},
		{"", "failed", 0, false},
		{"task:", "failed", 0, false},
		{"task:0", "failed", 0, false},
		{"task:1:2", "failed", 1, false},
		{"task:invalid", "failed", 0, false},
	} {
		if err := s.SaveShareTask(ctx, model.ShareTask{ID: "task", Status: tc.status, ManualRetries: tc.retries}); err != nil {
			t.Fatal(err)
		}
		n := model.TelegramNotification{TaskID: model.ShareReplyNotificationPrefix + tc.key}
		if got, err := s.ValidateTelegramNotification(ctx, n); err != nil || got != tc.want {
			t.Errorf("回执 %q，状态 %s，手动重试 %d 次，复核结果 %t，错误 %v", tc.key, tc.status, tc.retries, got, err)
		}
	}
}

func TestTelegramNotificationPhotoProgressSurvivesRetryAndInitialization(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	n := model.TelegramNotification{TaskID: "anime:photo", BotID: "123", ChatID: 42, Text: "<b>动漫整理完成</b>", ParseMode: "HTML", PhotoURL: "https://example.org/cover.jpg"}
	if err := s.EnqueueTelegramNotification(ctx, n); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Second)
	due, err := s.DueTelegramNotifications(ctx, n.BotID, n.ChatID, now)
	if err != nil || len(due) != 1 || due[0].PhotoURL != n.PhotoURL || due[0].PhotoSent {
		t.Fatal("图片未入队或提前标记送达", due, err)
	}
	id := due[0].ID
	if _, err := s.db.ExecContext(ctx, `UPDATE telegram_notifications SET attempts=7,due=? WHERE id=?`, now.Add(time.Hour).Unix(), id); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTelegramNotificationPhotoSent(ctx, id); err != nil {
		t.Fatal(err)
	}
	due, err = s.DueTelegramNotifications(ctx, n.BotID, n.ChatID, time.Now().Add(time.Second))
	if err != nil || len(due) != 1 || !due[0].PhotoSent || due[0].Attempts != 0 {
		t.Fatal("图片阶段结束后正文没有立即获得独立重试预算", due, err)
	}
	if err := s.RetryTelegramNotification(ctx, id, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	due, err = s.DueTelegramNotifications(ctx, n.BotID, n.ChatID, now.Add(time.Hour))
	if err != nil || len(due) != 1 || !due[0].PhotoSent || due[0].PhotoURL != n.PhotoURL || due[0].Text != n.Text || due[0].Attempts != 1 {
		t.Fatal("正文重试丢失已发送的图片进度", due, err)
	}
	if err := s.CompleteTelegramNotification(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTelegramNotificationPhotoSent(ctx, id); err != nil {
		t.Fatal(err)
	}
	var photo string
	var sent bool
	if err := s.db.QueryRowContext(ctx, `SELECT photo_url,photo_sent FROM telegram_notifications WHERE id=?`, id).Scan(&photo, &sent); err != nil || photo != "" || sent {
		t.Fatal("完成的通知仍保留图片或被旧请求标记", photo, sent, err)
	}
}
