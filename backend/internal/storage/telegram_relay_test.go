package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func relayTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	s, path := testStore(t)
	if err := s.InitTelegramRelay(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func relayTestRule(id, source string, owner int64) model.TelegramRelayRule {
	if !strings.Contains(source, ":") {
		source = "channel:" + source
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	return model.TelegramRelayRule{ID: id, Name: "频道 " + id, OwnerID: owner, SourceID: source, SourceTitle: "来源 " + source, TargetID: "user:200", TargetTitle: "目标 Bot", Enabled: true, LinkTypes: []string{"115", "ed2k"}, StartedAt: now, UpdatedAt: now}
}

func relayTestJob(rule, fingerprint string, messageID int) model.TelegramRelayJob {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return model.TelegramRelayJob{RuleID: rule, MessageID: messageID, Fingerprint: fingerprint, RandomID: 9000 + int64(messageID), Payload: `{"text":"test card"}`, Due: now, CreatedAt: now}
}

func relayJobCount(t *testing.T, s *Store, rule string) int {
	t.Helper()
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM telegram_relay_jobs WHERE rule_id=?`, rule).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestTelegramRelayPendingRestartsDeduplicatesAndClearsAfterSend(t *testing.T) {
	s, path := relayTestStore(t)
	ctx := context.Background()
	rule, job := relayTestRule("first", "100", 42), relayTestJob("first", "link-a", 1)
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "message:first:1", "seen-1", []model.TelegramRelayJob{job}); err != nil {
		t.Fatal(err)
	}
	duplicate := job
	duplicate.RandomID = 999999
	duplicate.Payload = "must not replace original card"
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "message:first:1", "seen-2", []model.TelegramRelayJob{duplicate}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s = reopened
	if err := s.InitTelegramRelay(ctx); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetTelegramRelayRule(ctx, rule.ID)
	if err != nil || !reflect.DeepEqual(stored, rule) {
		t.Fatal("rule changed after restart", stored, err)
	}
	state, err := s.LoadTelegramRelayState(ctx, 42, "message:first:1")
	if err != nil || state != "seen-2" {
		t.Fatal("dedup checkpoint lost", state, err)
	}
	jobs, err := s.DueTelegramRelayJobs(ctx, 42, job.Due.Add(time.Second), 20)
	if err != nil || len(jobs) != 1 || jobs[0].RandomID != job.RandomID || jobs[0].Payload != job.Payload {
		t.Fatal("pending identity changed on restart/replay", jobs, err)
	}
	id, due := jobs[0].ID, job.Due.Add(time.Minute)
	if err := s.DeferTelegramRelayJob(ctx, id, due); err != nil {
		t.Fatal(err)
	}
	if jobs, err := s.DueTelegramRelayJobs(ctx, 42, due.Add(-time.Second), 20); err != nil || len(jobs) != 0 {
		t.Fatal("retry ignored deadline", jobs, err)
	}
	jobs, err = s.DueTelegramRelayJobs(ctx, 42, due.Add(time.Second), 20)
	if err != nil || len(jobs) != 1 || jobs[0].RandomID != job.RandomID || jobs[0].Attempts != 1 || jobs[0].Payload != job.Payload {
		t.Fatal("retry changed task identity", jobs, err)
	}
	if err := s.RemoveTelegramRelayJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeferTelegramRelayJob(ctx, id, due.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count := relayJobCount(t, s, rule.ID); count != 0 {
		t.Fatal("successful send retained history or payload", count)
	}
	state, err = s.LoadTelegramRelayState(ctx, 42, "message:first:1")
	if err != nil || state != "seen-2" {
		t.Fatal("queue cleanup removed replay checkpoint", state, err)
	}
}

func TestTelegramRelayScopePauseAndIdentityReset(t *testing.T) {
	s, _ := relayTestStore(t)
	ctx := context.Background()
	first, other := relayTestRule("first", "100", 42), relayTestRule("other", "200", 43)
	for _, rule := range []model.TelegramRelayRule{first, other} {
		if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	one, two := relayTestJob(first.ID, "one", 1), relayTestJob(other.ID, "two", 2)
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "channel:100", "first-state", []model.TelegramRelayJob{one, two}); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitTelegramRelayUpdate(ctx, 43, "channel:200", "other-state", []model.TelegramRelayJob{two}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []struct {
		owner int64
		key   string
	}{{42, "message:first:1"}, {43, "message:other:2"}, {43, "message:other-extra:2"}} {
		if err := s.CommitTelegramRelayUpdate(ctx, value.owner, value.key, "seen", nil); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.DueTelegramRelayJobs(ctx, 42, time.Now().Add(time.Hour), 20)
	if err != nil || len(jobs) != 1 || jobs[0].RuleID != first.ID {
		t.Fatal("another owner queued or visible", jobs, err)
	}
	first.Enabled = false
	if err := s.SaveTelegramRelayRule(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "channel:100", "paused-state", []model.TelegramRelayJob{relayTestJob(first.ID, "paused", 3)}); err != nil {
		t.Fatal(err)
	}
	if state, err := s.LoadTelegramRelayState(ctx, 42, "channel:100"); err != nil || state != "first-state" {
		t.Fatal("paused callback advanced pts", state, err)
	}
	if jobs, err := s.DueTelegramRelayJobs(ctx, 42, time.Now().Add(time.Hour), 20); err != nil || len(jobs) != 0 {
		t.Fatal("paused rule runnable", jobs, err)
	}
	if count := relayJobCount(t, s, first.ID); count != 1 {
		t.Fatal("pause removed pending job or added new job", count)
	}
	first.Enabled = true
	if err := s.SaveTelegramRelayRule(ctx, first); err != nil {
		t.Fatal(err)
	}
	if jobs, err := s.DueTelegramRelayJobs(ctx, 42, time.Now().Add(time.Hour), 20); err != nil || len(jobs) != 1 {
		t.Fatal("resume lost original pending job", jobs, err)
	}
	first.TargetID = "channel:300"
	if err := s.SaveTelegramRelayRule(ctx, first); err != nil {
		t.Fatal(err)
	}
	if count := relayJobCount(t, s, first.ID); count != 0 {
		t.Fatal("old card was retargeted", count)
	}
	if value, err := s.LoadTelegramRelayState(ctx, 42, "channel:100"); err != nil || value != "first-state" {
		t.Fatal("更换目标丢失频道进度", value, err)
	}
	if value, err := s.LoadTelegramRelayState(ctx, 42, "message:first:1"); err != nil || value != "" {
		t.Fatal("更换目标未清理旧消息去重", value, err)
	}
	if err := s.DeleteTelegramRelayRule(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if count := relayJobCount(t, s, other.ID); count != 0 {
		t.Fatal("delete left pending cards", count)
	}
	for _, key := range []string{"channel:200", "message:other:2"} {
		if value, err := s.LoadTelegramRelayState(ctx, 43, key); err != nil || value != "" {
			t.Fatal("delete left checkpoint", key, value, err)
		}
	}
	if value, err := s.LoadTelegramRelayState(ctx, 43, "message:other-extra:2"); err != nil || value != "seen" {
		t.Fatal("delete touched another rule", value, err)
	}
	if _, err := s.GetTelegramRelayRule(ctx, other.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted rule still exists", err)
	}
}

func TestTelegramRelayTransactionRollbackValidationAndCancellation(t *testing.T) {
	s, _ := relayTestStore(t)
	ctx := context.Background()
	rule, duplicate := relayTestRule("first", "100", 42), relayTestRule("duplicate", "100", 42)
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTelegramRelayRule(ctx, duplicate); err == nil {
		t.Fatal("重复来源与目标未被拦截")
	}
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "global", "original", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER telegram_relay_test_abort BEFORE INSERT ON telegram_relay_jobs WHEN NEW.fingerprint='reject' BEGIN SELECT RAISE(ABORT,'fixture rejection'); END;`); err != nil {
		t.Fatal(err)
	}
	jobs := []model.TelegramRelayJob{relayTestJob(rule.ID, "first", 1), relayTestJob(rule.ID, "reject", 2)}
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "global", "must rollback", jobs); err == nil {
		t.Fatal("failed batch accepted")
	}
	if state, err := s.LoadTelegramRelayState(ctx, 42, "global"); err != nil || state != "original" {
		t.Fatal("checkpoint advanced beyond rejected card", state, err)
	}
	if count := relayJobCount(t, s, rule.ID); count != 0 {
		t.Fatal("partial card survived failed transaction", count)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.CommitTelegramRelayUpdate(canceled, 42, "global", "canceled", []model.TelegramRelayJob{relayTestJob(rule.ID, "canceled", 3)}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled write continued", err)
	}
	invalid := rule
	invalid.LinkTypes = []string{"115", "115"}
	if err := s.SaveTelegramRelayRule(ctx, invalid); err == nil {
		t.Fatal("duplicate link type accepted")
	}
	for _, delay := range []int{-1, 301} {
		rule.DelaySeconds = delay
		if err := s.SaveTelegramRelayRule(ctx, rule); err == nil || !strings.Contains(err.Error(), "0 到 300 秒") {
			t.Fatalf("未正确拒绝转发延迟 %d 秒：%v", delay, err)
		}
	}
}

func TestTelegramRelayTargetHeadsAreFairAndOrdered(t *testing.T) {
	s, _ := relayTestStore(t)
	ctx := context.Background()
	first, shared, other := relayTestRule("one", "100", 42), relayTestRule("shared", "101", 42), relayTestRule("two", "102", 42)
	other.TargetID = "chat:300"
	for _, rule := range []model.TelegramRelayRule{first, shared, other} {
		if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	jobs := make([]model.TelegramRelayJob, 0, 152)
	for i := 1; i <= 150; i++ {
		jobs = append(jobs, relayTestJob(first.ID, "card", i))
	}
	jobs = append(jobs, relayTestJob(shared.ID, "shared", 151), relayTestJob(other.ID, "other", 152))
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "global", "position", jobs); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Minute)
	heads, err := s.DueTelegramRelayJobs(ctx, 42, now, 100)
	if err != nil || len(heads) != 2 || heads[0].MessageID != 1 || heads[1].MessageID != 152 {
		t.Fatal("large backlog starved another target", heads, err)
	}
	if err := s.DeferTelegramRelayJob(ctx, heads[0].ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	delayed, err := s.DueTelegramRelayJobs(ctx, 42, now, 100)
	if err != nil || len(delayed) != 1 || delayed[0].MessageID != 152 {
		t.Fatal("new message overtook delayed target head", delayed, err)
	}
	for _, head := range heads {
		if err := s.RemoveTelegramRelayJob(ctx, head.ID); err != nil {
			t.Fatal(err)
		}
	}
	next, err := s.DueTelegramRelayJobs(ctx, 42, now, 100)
	if err != nil || len(next) != 1 || next[0].MessageID != 2 {
		t.Fatal("next pending job blocked after success", next, err)
	}
	first.Enabled = false
	if err := s.SaveTelegramRelayRule(ctx, first); err != nil {
		t.Fatal(err)
	}
	next, err = s.DueTelegramRelayJobs(ctx, 42, now, 100)
	if err != nil || len(next) != 1 || next[0].RuleID != shared.ID {
		t.Fatal("paused source blocked another rule targeting same peer", next, err)
	}
}

func TestTelegramRelayInitialCheckpointSurvivesPauseBeforeFirstConnection(t *testing.T) {
	s, _ := relayTestStore(t)
	ctx := context.Background()
	rule := relayTestRule("first", "100", 42)
	rule.SourcePts = 20
	rule.Enabled = false
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if state, err := s.LoadTelegramRelayState(ctx, 42, rule.SourceID); err != nil || state != "20" {
		t.Fatal("initial pts was not atomic with rule", state, err)
	}
	rule.Enabled = true
	rule.SourcePts = 90
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if state, err := s.LoadTelegramRelayState(ctx, 42, rule.SourceID); err != nil || state != "20" {
		t.Fatal("early pause/resume skipped messages", state, err)
	}
	encoded, err := json.Marshal(rule)
	if err != nil || strings.Contains(strings.ToLower(string(encoded)), "sourcepts") {
		t.Fatal("internal baseline became setting", string(encoded), err)
	}
	rule.TargetID = "chat:999"
	rule.SourcePts = 100
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if state, err := s.LoadTelegramRelayState(ctx, 42, rule.SourceID); err != nil || state != "20" {
		t.Fatal("更换目标覆盖了原频道进度", state, err)
	}
}

func TestTelegramRelayMigrateRulesPreservesJobs(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE telegram_relay_rules (
 id TEXT PRIMARY KEY, owner_id INTEGER NOT NULL, source_id TEXT NOT NULL,
 target_id TEXT NOT NULL, enabled INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 record TEXT NOT NULL, UNIQUE (owner_id, source_id));
CREATE TABLE telegram_relay_jobs (
 id INTEGER PRIMARY KEY AUTOINCREMENT, rule_id TEXT NOT NULL REFERENCES telegram_relay_rules(id) ON DELETE CASCADE,
 message_id INTEGER NOT NULL, fingerprint TEXT NOT NULL, payload TEXT NOT NULL, random_id INTEGER NOT NULL,
 title TEXT NOT NULL, source_url TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
 attempts INTEGER NOT NULL DEFAULT 0, due INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, UNIQUE(rule_id,message_id,fingerprint));
CREATE TABLE telegram_relay_state (owner_id INTEGER, key TEXT, value TEXT, PRIMARY KEY(owner_id,key));`); err != nil {
		t.Fatal(err)
	}
	rule := relayTestRule("first", "100", 42)
	if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	jobs := []model.TelegramRelayJob{relayTestJob(rule.ID, "pending", 1), relayTestJob(rule.ID, "sent", 2), relayTestJob(rule.ID, "failed", 3)}
	if err := s.CommitTelegramRelayUpdate(ctx, 42, "global", "seen", jobs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE telegram_relay_jobs SET status=CASE WHEN message_id=2 THEN 'sent' ELSE 'failed' END WHERE message_id>1`); err != nil {
		t.Fatal(err)
	}
	// 模拟历史库存在孤立任务，外键检查失败后旧约束及所有记录必须仍在。
	if _, err := s.db.ExecContext(ctx, `PRAGMA foreign_keys=OFF;
UPDATE telegram_relay_jobs SET rule_id='orphan' WHERE message_id=3;
PRAGMA foreign_keys=ON;`); err != nil {
		t.Fatal(err)
	}
	if err := s.InitTelegramRelay(ctx); err == nil || !strings.Contains(err.Error(), "外键检查失败") {
		t.Fatal("未检查迁移后的外键", err)
	}
	var enabled int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil || enabled != 1 {
		t.Fatal("回滚后未恢复外键", err)
	}
	second := relayTestRule("second", "100", 42)
	second.TargetID = "user:201"
	if err := s.SaveTelegramRelayRule(ctx, second); err == nil {
		t.Fatal("迁移失败后旧约束未恢复")
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE telegram_relay_jobs SET rule_id='first' WHERE message_id=3`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.InitTelegramRelay(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count := relayJobCount(t, s, rule.ID); count != 3 {
		t.Fatal("迁移丢失投递记录", count)
	}
	if got, err := s.GetTelegramRelayRule(ctx, rule.ID); err != nil || !reflect.DeepEqual(got, rule) {
		t.Fatal("迁移更改了原规则", got, err)
	}
	if value, err := s.LoadTelegramRelayState(ctx, 42, "global"); err != nil || value != "seen" {
		t.Fatal("迁移丢失同步进度", value, err)
	}
	due, err := s.DueTelegramRelayJobs(ctx, 42, time.Now().Add(time.Hour), 10)
	jobs[0].ID = 1
	if err != nil || len(due) != 1 || !reflect.DeepEqual(due[0], jobs[0]) {
		t.Fatal("迁移更改了待投递任务", due, err)
	}
	if err := s.SaveTelegramRelayRule(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTelegramRelayRule(ctx, rule.ID); err != nil || relayJobCount(t, s, rule.ID) != 0 {
		t.Fatal("迁移后外键级联未恢复", err)
	}
}

func TestTelegramRelaySharedCheckpoint(t *testing.T) {
	s, _ := relayTestStore(t)
	ctx := context.Background()
	a, b := relayTestRule("a", "100", 42), relayTestRule("b", "100", 42)
	a.SourcePts, b.SourcePts, b.TargetID = 20, 80, "user:300"
	save := func(rule model.TelegramRelayRule) {
		t.Helper()
		if err := s.SaveTelegramRelayRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	check := func(key, want string) {
		t.Helper()
		if got, err := s.LoadTelegramRelayState(ctx, 42, key); err != nil || got != want {
			t.Fatalf("%s 进度为 %q，预期 %q，错误 %v", key, got, want, err)
		}
	}
	save(a)
	save(b)
	check("channel:100", "20")
	for _, id := range []string{"a", "b"} {
		if err := s.CommitTelegramRelayUpdate(ctx, 42, "message:"+id+":1", "seen", []model.TelegramRelayJob{relayTestJob(id, id, 1)}); err != nil {
			t.Fatal(err)
		}
	}
	a.TargetID, a.SourcePts = "user:400", 90
	save(a)
	check("channel:100", "20")
	check("message:a:1", "")
	check("message:b:1", "seen")
	if relayJobCount(t, s, "a") != 0 || relayJobCount(t, s, "b") != 1 {
		t.Fatal("目标变更清理了错误的队列")
	}
	b.Enabled = false
	save(b)
	a.SourceID = "channel:101"
	save(a)
	check("channel:100", "20")
	check("channel:101", "90")
	a.SourceID = "channel:100"
	save(a)
	check("channel:101", "")
	if err := s.DeleteTelegramRelayRule(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	check("channel:100", "20")
	b.OwnerID = 43
	save(b)
	check("channel:100", "")
	if err := s.DeleteTelegramRelayRule(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadTelegramRelayState(ctx, 43, b.SourceID); err != nil || got != "" {
		t.Fatal("删除最后一条规则后仍残留进度", got, err)
	}
}
