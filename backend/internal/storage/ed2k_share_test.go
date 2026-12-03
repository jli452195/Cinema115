package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestED2KShareBatchCheckpointsAndRequestReceiptSurviveReopen(t *testing.T) {
	ctx := context.Background()
	filename := filepath.Join(t.TempDir(), "ed2k-share.db")
	store, err := Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()
	now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	batch := newED2KShareStoreBatch("original", now)
	first, created, err := store.CreateED2KShareBatch(ctx, batch)
	if err != nil || !created || first.Revision != 1 {
		t.Fatalf("新增批次: %+v, 新建=%v, err=%v", first, created, err)
	}
	changed := batch
	changed.ID, changed.AccountID, changed.UID = "duplicate", "new-main", "other-uid"
	changed.AccountRevision = 77
	if repeated, created, err := store.CreateED2KShareBatch(ctx, changed); err != nil || created || repeated.ID != first.ID || repeated.AccountID != first.AccountID || repeated.UID != first.UID {
		t.Fatalf("重放应保留原批次和原账号: %+v, 新建=%v, err=%v", repeated, created, err)
	}
	changed.Fingerprint = "modified-fingerprint"
	if _, _, err := store.CreateED2KShareBatch(ctx, changed); !errors.Is(err, ErrED2KShareRequestConflict) {
		t.Fatalf("应拒绝使用同一请求编号创建不同批次: %v", err)
	}
	first.Status, first.Stage = "preparing", "directory"
	first.Private = json.RawMessage(`{"intent":"mkdir"}`)
	first.Items[0].Status, first.Items[0].Progress = "waiting", 66
	first.Items[0].Private = json.RawMessage(`{"intent":"add-offline","cid":"7"}`)
	first.UpdatedAt, first.NextRunAt = now.Add(time.Second), now.Add(time.Minute)
	currentRevision, err := store.SaveED2KShareBatch(ctx, first)
	if err != nil || currentRevision != 2 {
		t.Fatalf("持久检查点: %d, %v", currentRevision, err)
	}
	if _, err := store.SaveED2KShareBatch(ctx, first); !errors.Is(err, ErrED2KShareRevision) {
		t.Fatalf("应拒绝写入过期检查点: %v", err)
	}
	first.Revision = currentRevision
	first.Settings = json.RawMessage(`{"prefix":"另一个配置"}`)
	if _, err := store.SaveED2KShareBatch(ctx, first); !errors.Is(err, ErrED2KShareRevision) {
		t.Fatalf("应拒绝在执行期间变更输出设置: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.GetED2KShareBatchByRequest(ctx, batch.RequestID)
	if err != nil || got.Revision != currentRevision || got.AccountRevision != batch.AccountRevision || got.OutputDir != batch.OutputDir ||
		string(got.Settings) != string(batch.Settings) || string(got.Private) != string(first.Private) || !got.NextRunAt.Equal(first.NextRunAt) {
		t.Fatalf("重启后批次快照错误: %+v, %v", got, err)
	}
	if len(got.Items) != 1 || got.Items[0].Link != batch.Items[0].Link || got.Items[0].Progress != 66 || string(got.Items[0].Private) != string(first.Items[0].Private) {
		t.Fatalf("重启后条目与副作用意图错误: %+v", got.Items)
	}
	public, err := json.Marshal(got)
	if err != nil || strings.Contains(string(public), "ed2k://") || strings.Contains(string(public), "account") ||
		strings.Contains(string(public), "intent") || strings.Contains(string(public), "nextRunAt") || strings.Contains(string(public), "prefix") {
		t.Fatalf("公开信息不应携带内部快照字段: %s, %v", public, err)
	}
}

func TestED2KShareBatchDueFilterAndHistoryPage(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "ed2k-share.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	for i, entry := range []struct {
		id, status string
		executeAt  time.Time
		finished   bool
	}{
		{"queued-first", "queued", now.Add(-time.Minute), false},
		{"attention", "attention", now, false},
		{"completed", "completed", now, true},
		{"future", "preparing", now.Add(time.Minute), false},
		{"publishing", "publishing", now, false},
		{"orphan-finished", "queued", now, true},
	} {
		batch := newED2KShareStoreBatch(entry.id, now.Add(time.Duration(i)*time.Second))
		batch.Status, batch.NextRunAt, batch.Finished = entry.status, entry.executeAt, entry.finished
		if _, _, err := store.CreateED2KShareBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	due, err := store.DueED2KShareBatches(ctx, now, 10)
	if got := ed2kShareStoreBatchIDs(due); err != nil || !slices.Equal(got, []string{"queued-first", "publishing"}) {
		t.Fatalf("只应返回到期的运行态批次: %v, %v", got, err)
	}
	history, err := store.ListED2KShareBatches(ctx, 2, 1)
	if got := ed2kShareStoreBatchIDs(history); err != nil || !slices.Equal(got, []string{"publishing", "future"}) {
		t.Fatalf("历史分页应按创建时间倒序: %v, %v", got, err)
	}
}

func TestED2KShareTerminalMessageIsAtomicAndScoped(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	batch := newED2KShareStoreBatch("telegram-original", now)
	batch.Private = json.RawMessage(`{"telegram":{"botId":"101","chatId":42,"messageId":55,"threadId":8}}`)
	batch, _, err := store.CreateED2KShareBatch(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	batch.Status, batch.Stage = "attention", "prepare"
	batch.Message = "暂未就绪"
	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER fail_ed2k_terminal_notice BEFORE INSERT ON telegram_notifications
WHEN NEW.task_id GLOB 'ed2k-share:*' BEGIN SELECT RAISE(ABORT, 'fail notification'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveED2KShareBatch(ctx, batch); err == nil {
		t.Fatal("结果通知写入失败时应回滚批次检查点")
	}
	checkpoint, err := store.GetED2KShareBatch(ctx, batch.ID)
	if err != nil || checkpoint.Revision != batch.Revision || checkpoint.Status != "queued" {
		t.Fatalf("任务终态与通知没有一起回滚: %+v, %v", checkpoint, err)
	}
	if _, err := store.db.ExecContext(ctx, `DROP TRIGGER fail_ed2k_terminal_notice`); err != nil {
		t.Fatal(err)
	}
	batch.Revision, err = store.SaveED2KShareBatch(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	dueAt := now.Add(time.Minute)
	if got, err := store.DueTelegramNotifications(ctx, "101", 42, dueAt); err != nil || len(got) != 0 {
		t.Fatalf("ED2K 原消息不能从通用通知队列取出: %+v, %v", got, err)
	}
	if got, err := store.DueED2KShareNotifications(ctx, "101", []int64{6, 7}, dueAt); err != nil || len(got) != 0 {
		t.Fatalf("不能向其他会话发送: %+v, %v", got, err)
	}
	if got, err := store.DueED2KShareNotifications(ctx, "102", []int64{42}, dueAt); err != nil || len(got) != 0 {
		t.Fatalf("不能由其他 Bot 发送: %+v, %v", got, err)
	}
	got, err := store.DueED2KShareNotifications(ctx, "101", []int64{6, 42}, dueAt)
	if err != nil || len(got) != 1 || got[0].MessageID != 55 || got[0].ThreadID != 8 || !strings.Contains(got[0].Text, batch.ID) {
		t.Fatalf("应取得原消息的待处理通知: %+v, %v", got, err)
	}
	if valid, err := store.ValidateTelegramNotification(ctx, got[0]); err != nil || !valid {
		t.Fatalf("当前消息无法核对: %v, %v", valid, err)
	}
	batch.Status, batch.Stage, batch.ShareURL, batch.Written, batch.Finished = "completed", "completed", "https://115cdn.com/s/sample", 1, true
	if _, err := store.SaveED2KShareBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if valid, err := store.ValidateTelegramNotification(ctx, got[0]); err != nil || valid {
		t.Fatalf("成功恢复后曾经排队的失败消息必须停发: %v, %v", valid, err)
	}
	got, err = store.DueED2KShareNotifications(ctx, "101", []int64{42}, dueAt)
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Text, batch.ShareURL) {
		t.Fatalf("恢复后须保留正确信息: %+v, %v", got, err)
	}
}

func TestED2KShareMigrationFromVersion76(t *testing.T) {
	for _, earlySchema := range []bool{true, false} {
		name := "完整结构"
		if earlySchema {
			name = "早期结构"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			filename := filepath.Join(t.TempDir(), "ed2k-share.db")
			store, err := Open(ctx, filename)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if store != nil {
					_ = store.Close()
				}
			})

			now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
			batch := newED2KShareStoreBatch("existing", now)
			batch.OutputDir, batch.Written, batch.NextRunAt = "history", 2, now.Add(time.Minute)
			batch.Settings = json.RawMessage(`{"generation":{"outputDir":"history"}}`)
			batch.Private = json.RawMessage(`{"root":{"cid":"7"}}`)
			batch.Items[0].Private = json.RawMessage(`{"file":{"stage":"submit_pending"}}`)
			if earlySchema {
				createEarlyED2KShareSchema(t, store, batch)
				batch.Written, batch.NextRunAt = 0, batch.UpdatedAt
			} else if _, _, err := store.CreateED2KShareBatch(ctx, batch); err != nil {
				t.Fatal(err)
			}
			if _, err = store.db.Exec(`PRAGMA user_version=76`); err != nil {
				t.Fatal(err)
			}
			if err = store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = Open(ctx, filename)
			if err != nil {
				t.Fatal(err)
			}

			var version, dueIndex int
			if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
				t.Fatalf("数据库版本=%d, err=%v", version, err)
			}
			if err := store.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='idx_ed2k_share_due'`).Scan(&dueIndex); err != nil || dueIndex != 1 {
				t.Fatalf("调度索引数=%d, err=%v", dueIndex, err)
			}
			history, err := store.ListED2KShareBatches(ctx, 20, 0)
			if err != nil || !slices.Contains(ed2kShareStoreBatchIDs(history), batch.ID) {
				t.Fatalf("迁移后无法读取列表: %v, err=%v", ed2kShareStoreBatchIDs(history), err)
			}
			due, err := store.DueED2KShareBatches(ctx, batch.NextRunAt, 10)
			if got := ed2kShareStoreBatchIDs(due); err != nil || !slices.Equal(got, []string{batch.ID}) {
				t.Fatalf("迁移后待处理批次: %v, err=%v", got, err)
			}
			got, err := store.GetED2KShareBatchByRequest(ctx, batch.RequestID)
			if err != nil || got.OutputDir != batch.OutputDir || got.Written != batch.Written || !got.NextRunAt.Equal(batch.NextRunAt) ||
				got.AccountID != batch.AccountID || got.AccountRevision != batch.AccountRevision || string(got.Settings) != string(batch.Settings) ||
				string(got.Private) != string(batch.Private) || len(got.Items) != 1 || string(got.Items[0].Private) != string(batch.Items[0].Private) {
				t.Fatalf("迁移未保留批次快照: %+v, err=%v", got, err)
			}
			if earlySchema {
				for _, id := range []string{"malformed-settings", "empty-settings", "nonstring-output"} {
					got, err := store.GetED2KShareBatch(ctx, id)
					if err != nil || got.OutputDir != "" {
						t.Fatalf("无法迁移旧批次 %s: 输出目录=%q, err=%v", id, got.OutputDir, err)
					}
				}
			}
			got.Status = "publishing"
			if revision, err := store.SaveED2KShareBatch(ctx, got); err != nil || revision != got.Revision+1 {
				t.Fatalf("迁移后无法更新批次: revision=%d, err=%v", revision, err)
			}
			if _, created, err := store.CreateED2KShareBatch(ctx, newED2KShareStoreBatch("new", now)); err != nil || !created {
				t.Fatalf("迁移后无法创建批次: 新建=%v, err=%v", created, err)
			}
		})
	}
}

func createEarlyED2KShareSchema(t *testing.T, store *Store, batch model.ED2KShareBatch) {
	t.Helper()
	if _, err := store.db.Exec(`DROP TABLE ed2k_share_batches;
CREATE TABLE ed2k_share_batches (
  id TEXT PRIMARY KEY, request_id TEXT NOT NULL UNIQUE, fingerprint TEXT NOT NULL,
  account_id TEXT NOT NULL, uid TEXT NOT NULL, account_revision TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK(revision > 0), status TEXT NOT NULL, stage TEXT NOT NULL,
  message TEXT NOT NULL, share_url TEXT NOT NULL, finished INTEGER NOT NULL CHECK(finished IN (0, 1)),
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, items_json TEXT NOT NULL,
  settings_json TEXT NOT NULL, private_json TEXT NOT NULL
);
CREATE INDEX idx_ed2k_share_active ON ed2k_share_batches(updated_at, id) WHERE finished=0;
CREATE INDEX idx_ed2k_share_created ON ed2k_share_batches(created_at DESC, id DESC);`); err != nil {
		t.Fatal(err)
	}
	items, err := encodeED2KShareItems(batch.Items)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ id, status, settings string }{
		{batch.ID, batch.Status, string(batch.Settings)},
		{"malformed-settings", "attention", "{"},
		{"empty-settings", "attention", ""},
		{"nonstring-output", "attention", `{"generation":{"outputDir":3}}`},
	} {
		if _, err := store.db.Exec(`INSERT INTO ed2k_share_batches VALUES (?, ?, ?, ?, ?, ?, 1, ?, '', '', '', 0, ?, ?, ?, ?, ?)`,
			entry.id, "request-"+entry.id, batch.Fingerprint, batch.AccountID, batch.UID, batch.AccountRevision,
			entry.status, batch.CreatedAt.Format(databaseTime), batch.UpdatedAt.Format(databaseTime), items, entry.settings, string(batch.Private)); err != nil {
			t.Fatal(err)
		}
	}
}

func newED2KShareStoreBatch(id string, now time.Time) model.ED2KShareBatch {
	return model.ED2KShareBatch{
		ID: id, RequestID: "request-" + id, Fingerprint: "fingerprint-" + id, AccountID: "main", UID: "1000", AccountRevision: 5,
		Status: "queued", OutputDir: "/mnt/media", CreatedAt: now, UpdatedAt: now, Settings: json.RawMessage(`{"prefix":"目标"}`),
		Items: []model.ED2KShareItem{{ID: "ed2k-hash", Name: "视频.mkv", Size: 300, Link: "ed2k://|file|视频.mkv|300|hash|/", Status: "queued"}},
	}
}

func ed2kShareStoreBatchIDs(batches []model.ED2KShareBatch) []string {
	ids := make([]string, 0, len(batches))
	for _, batch := range batches {
		ids = append(ids, batch.ID)
	}
	return ids
}
