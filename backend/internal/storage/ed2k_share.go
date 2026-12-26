package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/model"
)

const ed2kShareSchema = `
CREATE TABLE IF NOT EXISTS ed2k_share_batches (
  id TEXT PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  fingerprint TEXT NOT NULL,
  account_id TEXT NOT NULL,
  uid TEXT NOT NULL,
  account_revision TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK(revision > 0),
  status TEXT NOT NULL,
  stage TEXT NOT NULL,
  message TEXT NOT NULL,
  share_url TEXT NOT NULL,
  output_dir TEXT NOT NULL,
  written INTEGER NOT NULL CHECK(written >= 0),
  finished INTEGER NOT NULL CHECK(finished IN (0, 1)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  next_run_at TEXT NOT NULL,
  items_json TEXT NOT NULL,
  settings_json TEXT NOT NULL,
  private_json TEXT NOT NULL
);
`

const ed2kShareIndexes = `
CREATE INDEX IF NOT EXISTS idx_ed2k_share_created ON ed2k_share_batches(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_ed2k_share_due ON ed2k_share_batches(next_run_at, created_at, id)
WHERE finished=0 AND status IN ('queued','preparing','publishing');
DROP INDEX IF EXISTS idx_ed2k_share_active;
`

const ed2kShareBatchColumns = `id, request_id, fingerprint, account_id, uid, account_revision, revision, status, stage, message, share_url, output_dir, written, finished, created_at, updated_at, next_run_at, items_json, settings_json, private_json`

var ErrED2KShareRequestConflict = errors.New("同一请求编号的 ED2K 分享内容已更改")
var ErrED2KShareRevision = errors.New("ED2K 分享任务已由其他处理更新")

// migrateED2KShareSchema 兼容早期和完整的 v76 表结构，只补齐缺失字段。
func migrateED2KShareSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, ed2kShareSchema); err != nil {
		return err
	}
	for _, column := range []struct {
		name, add, backfill string
	}{
		{
			name: "output_dir",
			add:  `ALTER TABLE ed2k_share_batches ADD COLUMN output_dir TEXT NOT NULL DEFAULT ''`,
			backfill: `UPDATE ed2k_share_batches SET output_dir=CASE WHEN json_valid(settings_json) THEN
CASE WHEN json_type(settings_json, '$.generation.outputDir')='text' THEN json_extract(settings_json, '$.generation.outputDir') ELSE '' END ELSE '' END`,
		},
		{
			name: "written",
			add:  `ALTER TABLE ed2k_share_batches ADD COLUMN written INTEGER NOT NULL DEFAULT 0 CHECK(written >= 0)`,
		},
		{
			name:     "next_run_at",
			add:      `ALTER TABLE ed2k_share_batches ADD COLUMN next_run_at TEXT NOT NULL DEFAULT '0001-01-01T00:00:00.000000000Z'`,
			backfill: `UPDATE ed2k_share_batches SET next_run_at=updated_at`,
		},
	} {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('ed2k_share_batches') WHERE name=?`, column.name).Scan(&exists); err != nil {
			return fmt.Errorf("检查 %s 字段: %w", column.name, err)
		}
		if exists != 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, column.add); err != nil {
			return fmt.Errorf("添加 %s 字段: %w", column.name, err)
		}
		if column.backfill != "" {
			if _, err := tx.ExecContext(ctx, column.backfill); err != nil {
				return fmt.Errorf("补齐 %s 字段: %w", column.name, err)
			}
		}
	}
	_, err := tx.ExecContext(ctx, ed2kShareIndexes)
	return err
}

type ed2kShareItemRecord struct {
	model.ED2KShareItem
	Link    string          `json:"link"`
	Private json.RawMessage `json:"private,omitempty"`
}

func validateED2KShareBatch(batch model.ED2KShareBatch) error {
	if batch.ID == "" || batch.RequestID == "" || batch.Fingerprint == "" || batch.AccountID == "" ||
		batch.UID == "" || batch.AccountRevision == 0 || batch.Status == "" || batch.CreatedAt.IsZero() ||
		batch.UpdatedAt.Before(batch.CreatedAt) || len(batch.Items) == 0 {
		return fmt.Errorf("ED2K 分享批次缺少任务标识、主账号、状态或条目")
	}
	if (len(batch.Settings) != 0 && !json.Valid(batch.Settings)) || (len(batch.Private) != 0 && !json.Valid(batch.Private)) {
		return fmt.Errorf("ED2K 分享批次设置或检查点无效")
	}
	return nil
}

func encodeED2KShareItems(items []model.ED2KShareItem) (string, error) {
	records := make([]ed2kShareItemRecord, 0, len(items))
	for _, item := range items {
		records = append(records, ed2kShareItemRecord{ED2KShareItem: item, Link: item.Link, Private: item.Private})
	}
	data, err := json.Marshal(records)
	if err != nil {
		return "", fmt.Errorf("编码 ED2K 分享条目: %w", err)
	}
	return string(data), nil
}

func scanED2KShareBatch(row interface{ Scan(...any) error }) (model.ED2KShareBatch, error) {
	var batch model.ED2KShareBatch
	var createdAt, updatedAt, nextRunAt, itemsJSON, settingsJSON, privateJSON string
	if err := row.Scan(&batch.ID, &batch.RequestID, &batch.Fingerprint, &batch.AccountID, &batch.UID, &batch.AccountRevision,
		&batch.Revision, &batch.Status, &batch.Stage, &batch.Message, &batch.ShareURL, &batch.OutputDir, &batch.Written,
		&batch.Finished, &createdAt, &updatedAt, &nextRunAt, &itemsJSON, &settingsJSON, &privateJSON); err != nil {
		return batch, err
	}
	var err error
	batch.CreatedAt, err = time.Parse(databaseTime, createdAt)
	if err != nil {
		return batch, fmt.Errorf("解析 ED2K 分享批次创建时间: %w", err)
	}
	batch.UpdatedAt, err = time.Parse(databaseTime, updatedAt)
	if err != nil {
		return batch, fmt.Errorf("解析 ED2K 分享批次更新时间: %w", err)
	}
	batch.NextRunAt, err = time.Parse(databaseTime, nextRunAt)
	if err != nil {
		return batch, fmt.Errorf("解析 ED2K 分享批次执行时间: %w", err)
	}
	var records []ed2kShareItemRecord
	if err := json.Unmarshal([]byte(itemsJSON), &records); err != nil {
		return batch, fmt.Errorf("解析 ED2K 分享条目: %w", err)
	}
	batch.Items = make([]model.ED2KShareItem, 0, len(records))
	for _, record := range records {
		item := record.ED2KShareItem
		item.Link, item.Private = record.Link, record.Private
		batch.Items = append(batch.Items, item)
	}
	batch.Settings, batch.Private = json.RawMessage(settingsJSON), json.RawMessage(privateJSON)
	return batch, nil
}

// CreateED2KShareBatch 原子登记提交请求。重复提交只返回原批次和原账号绑定。
func (s *Store) CreateED2KShareBatch(ctx context.Context, batch model.ED2KShareBatch) (model.ED2KShareBatch, bool, error) {
	if err := validateED2KShareBatch(batch); err != nil {
		return model.ED2KShareBatch{}, false, err
	}
	items, err := encodeED2KShareItems(batch.Items)
	if err != nil {
		return model.ED2KShareBatch{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.ED2KShareBatch{}, false, fmt.Errorf("开启 ED2K 分享登记事务: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO ed2k_share_batches (`+ed2kShareBatchColumns+`)
VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(request_id) DO NOTHING`,
		batch.ID, batch.RequestID, batch.Fingerprint, batch.AccountID, batch.UID, strconv.FormatUint(batch.AccountRevision, 10),
		batch.Status, batch.Stage, batch.Message, batch.ShareURL, batch.OutputDir, batch.Written, batch.Finished,
		batch.CreatedAt.UTC().Format(databaseTime), batch.UpdatedAt.UTC().Format(databaseTime),
		batch.NextRunAt.UTC().Format(databaseTime), items, string(batch.Settings), string(batch.Private))
	if err != nil {
		return model.ED2KShareBatch{}, false, fmt.Errorf("登记 ED2K 分享批次: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return model.ED2KShareBatch{}, false, fmt.Errorf("核对 ED2K 分享批次登记结果: %w", err)
	}
	stored, err := scanED2KShareBatch(tx.QueryRowContext(ctx, `SELECT `+ed2kShareBatchColumns+` FROM ed2k_share_batches WHERE request_id=?`, batch.RequestID))
	if err != nil {
		return model.ED2KShareBatch{}, false, fmt.Errorf("读取已登记的 ED2K 分享批次: %w", err)
	}
	if stored.Fingerprint != batch.Fingerprint {
		return model.ED2KShareBatch{}, false, ErrED2KShareRequestConflict
	}
	if err := tx.Commit(); err != nil {
		return model.ED2KShareBatch{}, false, fmt.Errorf("提交 ED2K 分享登记事务: %w", err)
	}
	return stored, count != 0, nil
}

// SaveED2KShareBatch 按批次版本更新整组检查点，同时保留创建时固定的账号和设置。
func (s *Store) SaveED2KShareBatch(ctx context.Context, batch model.ED2KShareBatch) (int64, error) {
	if err := validateED2KShareBatch(batch); err != nil {
		return 0, err
	}
	if batch.Revision < 1 || batch.Revision == math.MaxInt64 {
		return 0, ErrED2KShareRevision
	}
	items, err := encodeED2KShareItems(batch.Items)
	if err != nil {
		return 0, err
	}
	outcome := ed2kShareNotificationOutcome(batch.Status, batch.Stage, batch.ShareURL, batch.Written)
	if outcome == "" {
		return saveED2KShareBatch(ctx, s.db, batch, items)
	}
	origin, err := ed2kShareTelegramOrigin(batch.Private)
	if err != nil {
		return 0, err
	}
	if origin == nil {
		return saveED2KShareBatch(ctx, s.db, batch, items)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启 ED2K 分享完成事务: %w", err)
	}
	defer tx.Rollback()
	next, err := saveED2KShareBatch(ctx, tx, batch, items)
	if err != nil {
		return 0, err
	}
	if err := enqueueTelegramNotification(ctx, tx, ed2kShareNotification(batch, *origin, outcome, next)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("提交 ED2K 分享完成事务: %w", err)
	}
	return next, nil
}

// 发布可用项或删除批次与子任务的取消意图同事务提交，防止并发推进后残留一半变更。
func (s *Store) ResolveED2KShareBatch(ctx context.Context, batch model.ED2KShareBatch, jobs []*model.ED2KRelayJob, remove bool) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var next int64
	if remove {
		err = tx.QueryRowContext(ctx, `DELETE FROM ed2k_share_batches WHERE id=? AND revision=? AND status IN ('completed','attention','failed') RETURNING revision`, batch.ID, batch.Revision).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrED2KShareRevision
		}
	} else {
		items, e := encodeED2KShareItems(batch.Items)
		if e != nil {
			return 0, e
		}
		next, err = saveED2KShareBatch(ctx, tx, batch, items)
	}
	if err != nil {
		return 0, err
	}
	if err = saveRelayJobs(ctx, tx, jobs); err != nil {
		return 0, err
	}
	return next, tx.Commit()
}

func saveED2KShareBatch(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, batch model.ED2KShareBatch, items string) (int64, error) {
	var next int64
	err := db.QueryRowContext(ctx, `UPDATE ed2k_share_batches SET revision=revision+1, status=?, stage=?, message=?, share_url=?, written=?, finished=?,
updated_at=?, next_run_at=?, items_json=?, private_json=? WHERE id=? AND revision=? AND request_id=? AND fingerprint=? AND account_id=?
AND uid=? AND account_revision=? AND output_dir=? AND settings_json=? RETURNING revision`,
		batch.Status, batch.Stage, batch.Message, batch.ShareURL, batch.Written, batch.Finished, batch.UpdatedAt.UTC().Format(databaseTime),
		batch.NextRunAt.UTC().Format(databaseTime), items, string(batch.Private), batch.ID, batch.Revision, batch.RequestID,
		batch.Fingerprint, batch.AccountID, batch.UID, strconv.FormatUint(batch.AccountRevision, 10), batch.OutputDir, string(batch.Settings)).Scan(&next)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrED2KShareRevision
	}
	if err != nil {
		return 0, fmt.Errorf("保存 ED2K 分享检查点: %w", err)
	}
	return next, nil
}

func ed2kShareTelegramOrigin(data json.RawMessage) (*model.ED2KShareTelegram, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var private struct {
		Telegram *model.ED2KShareTelegram `json:"telegram"`
	}
	if err := json.Unmarshal(data, &private); err != nil {
		return nil, fmt.Errorf("读取 ED2K 分享通知来源: %w", err)
	}
	return private.Telegram, nil
}

func ed2kShareNotificationOutcome(status, stage, shareURL string, written int) string {
	if status == "completed" && shareURL != "" && written > 0 {
		return "completed"
	}
	if status != "attention" {
		return ""
	}
	if (stage == "cleanup" || stage == "cleanup-uncertain") && shareURL != "" && written > 0 {
		return "cleanup"
	}
	return "failed"
}

func ed2kShareNotification(batch model.ED2KShareBatch, origin model.ED2KShareTelegram, outcome string, revision int64) model.TelegramNotification {
	message := "ED2K 分享未完成，请在管理页检查任务。"
	switch outcome {
	case "completed":
		message = fmt.Sprintf("ED2K 分享已完成，已生成 %d 个 STRM，工作目录已回收。\n%s", batch.Written, batch.ShareURL)
	case "cleanup":
		message = fmt.Sprintf("115 分享和 %d 个 STRM 已生成，工作目录回收需要处理。\n%s", batch.Written, batch.ShareURL)
	}
	if outcome != "completed" && batch.Message != "" {
		message += "\n" + batch.Message
	}
	message += "\n任务编号：" + batch.ID
	return model.TelegramNotification{
		TaskID: model.ED2KShareNotificationPrefix + batch.ID + ":" + strconv.FormatInt(revision, 10),
		BotID:  origin.BotID, ChatID: origin.ChatID, MessageID: origin.MessageID, ThreadID: origin.ThreadID, Text: message,
	}
}

func (s *Store) ed2kShareNotificationCurrent(ctx context.Context, n model.TelegramNotification, key string) (bool, error) {
	batchID, revisionText, ok := strings.Cut(key, ":")
	revision, err := strconv.ParseInt(revisionText, 10, 64)
	if !ok || batchID == "" || err != nil || revision < 1 {
		return false, nil
	}
	var current bool
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ed2k_share_batches b
JOIN telegram_notifications n ON n.id=? AND n.task_id=? AND n.status='pending'
WHERE b.id=? AND b.revision=?
 AND n.bot_id=? AND n.chat_id=? AND n.message_id=? AND n.thread_id=?
 AND CASE WHEN json_valid(b.private_json) THEN
  json_extract(b.private_json,'$.telegram.botId')=n.bot_id AND
  json_extract(b.private_json,'$.telegram.chatId')=n.chat_id AND
  json_extract(b.private_json,'$.telegram.messageId')=n.message_id AND
  COALESCE(json_extract(b.private_json,'$.telegram.threadId'),0)=n.thread_id
 ELSE 0 END)`, n.ID, n.TaskID, batchID, revision, n.BotID, n.ChatID, n.MessageID, n.ThreadID).Scan(&current)
	return current, err
}

func (s *Store) GetED2KShareBatch(ctx context.Context, id string) (model.ED2KShareBatch, error) {
	batch, err := scanED2KShareBatch(s.db.QueryRowContext(ctx, `SELECT `+ed2kShareBatchColumns+` FROM ed2k_share_batches WHERE id=?`, id))
	if err != nil {
		return batch, fmt.Errorf("读取 ED2K 分享批次: %w", err)
	}
	return batch, nil
}

func (s *Store) GetED2KShareBatchByRequest(ctx context.Context, requestID string) (model.ED2KShareBatch, error) {
	batch, err := scanED2KShareBatch(s.db.QueryRowContext(ctx, `SELECT `+ed2kShareBatchColumns+` FROM ed2k_share_batches WHERE request_id=?`, requestID))
	if err != nil {
		return batch, fmt.Errorf("读取 ED2K 分享提交记录: %w", err)
	}
	return batch, nil
}

func (s *Store) ListED2KShareBatches(ctx context.Context, limit, offset int) ([]model.ED2KShareBatch, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, fmt.Errorf("ED2K 分享批次的分页参数无效")
	}
	return s.listED2KShareBatches(ctx, limit, `ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
}

func (s *Store) DueED2KShareBatches(ctx context.Context, now time.Time, limit int) ([]model.ED2KShareBatch, error) {
	if now.IsZero() || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("ED2K 分享批次的调度参数无效")
	}
	return s.listED2KShareBatches(ctx, limit, `WHERE finished=0 AND status IN ('queued','preparing','publishing')
AND next_run_at<=? ORDER BY next_run_at, created_at, id LIMIT ?`, now.UTC().Format(databaseTime), limit)
}

// CompletedED2KShareOfflineOwners 按主账号和精确离线回执查找可能的旧批次。
func (s *Store) CompletedED2KShareOfflineOwners(ctx context.Context, accountID, uid, currentID, hash, resultID string) ([]model.ED2KShareBatch, error) {
	return s.listED2KShareBatches(ctx, 2, `WHERE account_id=? AND uid=? AND id<>? AND finished=1 AND status='completed' AND stage='completed'
AND EXISTS (SELECT 1 FROM json_each(items_json) AS item
 WHERE json_extract(item.value,'$.id')=? AND json_extract(item.value,'$.status')='ready'
 AND json_extract(item.value,'$.private.file.resultId')=?)
LIMIT 2`, accountID, uid, currentID, hash, resultID)
}

func (s *Store) listED2KShareBatches(ctx context.Context, capacity int, clause string, args ...any) ([]model.ED2KShareBatch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ed2kShareBatchColumns+` FROM ed2k_share_batches `+clause, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 ED2K 分享批次: %w", err)
	}
	defer rows.Close()
	batches := make([]model.ED2KShareBatch, 0, capacity)
	for rows.Next() {
		batch, err := scanED2KShareBatch(rows)
		if err != nil {
			return nil, fmt.Errorf("解析 ED2K 分享批次列表: %w", err)
		}
		batches = append(batches, batch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取 ED2K 分享批次列表: %w", err)
	}
	return batches, nil
}
