package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"strm115/backend/internal/model"
)

const ed2kRelaySchema = `
CREATE TABLE IF NOT EXISTS ed2k_relay_jobs(
 id TEXT PRIMARY KEY,source_module TEXT NOT NULL,request_key TEXT NOT NULL UNIQUE,resource_key TEXT NOT NULL,ed2k_hash TEXT NOT NULL,size INTEGER NOT NULL,name TEXT NOT NULL,raw_url TEXT NOT NULL,
 primary_account_id TEXT NOT NULL,primary_uid TEXT NOT NULL,primary_credential_scope TEXT NOT NULL,primary_target_cid TEXT NOT NULL,primary_target_path TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'queued',stage TEXT NOT NULL DEFAULT 'instant_check',message TEXT NOT NULL DEFAULT '',attempts INTEGER NOT NULL DEFAULT 0,next_run_at INTEGER NOT NULL DEFAULT 0,revision INTEGER NOT NULL DEFAULT 1,attempt_json TEXT NOT NULL DEFAULT '{}',
 delivered_file_id TEXT NOT NULL DEFAULT '',delivered_pick_code TEXT NOT NULL DEFAULT '',delivered_sha1 TEXT NOT NULL DEFAULT '',delivered_name TEXT NOT NULL DEFAULT '',delivered_parent_cid TEXT NOT NULL DEFAULT '',
 cleanup_state TEXT NOT NULL DEFAULT 'none', cleanup_message TEXT NOT NULL DEFAULT '',cleanup_next_at INTEGER NOT NULL DEFAULT 0,cleanup_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS ed2k_relay_due ON ed2k_relay_jobs(status,next_run_at);
CREATE INDEX IF NOT EXISTS ed2k_relay_resource ON ed2k_relay_jobs(resource_key);
CREATE INDEX IF NOT EXISTS ed2k_relay_cleanup ON ed2k_relay_jobs(cleanup_state,cleanup_next_at);
CREATE UNIQUE INDEX IF NOT EXISTS ed2k_relay_running ON ed2k_relay_jobs(resource_key) WHERE status='running';`

var ErrED2KRelayConflict = errors.New("中转任务内容或版本冲突")

func validRelaySHA1(value string) bool {
	return len(value) == 40 && strings.Trim(strings.ToUpper(value), "0123456789ABCDEF") == ""
}

// 只补齐旧任务的空值。版本递增令旧工作器快照失效，已有约束不能覆盖。
func bindRelaySHA1(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, j *model.ED2KRelayJob, sha string) error {
	if !validRelaySHA1(sha) || j.SourceModule != "ed2k_strm" || j.ExpectedSHA1 != "" ||
		j.Status == "completed" && !strings.EqualFold(j.DeliveredSHA1, sha) {
		return ErrED2KRelayConflict
	}
	res, err := db.ExecContext(ctx, "UPDATE ed2k_relay_jobs SET expected_sha1=?,revision=revision+1 WHERE id=? AND revision=? AND source_module='ed2k_strm' AND expected_sha1=''", strings.ToUpper(sha), j.ID, j.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrED2KRelayConflict
	}
	j.ExpectedSHA1, j.Revision = strings.ToUpper(sha), j.Revision+1
	return nil
}

// 旧版父记录在下载中仍可能保有已核验的哈希，只认本主账号及原资源。
func (s *Store) BindSTRMRelaySHA1(ctx context.Context, j *model.ED2KRelayJob) error {
	if j.SourceModule != "ed2k_strm" || j.ExpectedSHA1 != "" {
		return nil
	}
	v, err := s.GetED2KSTRMResource(ctx, j.ED2KHash, j.Size)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if v.AccountID != j.PrimaryAccountID || v.UID != j.PrimaryUID || v.Hash != j.ED2KHash || v.Size != j.Size || v.SHA1 == "" {
		return nil
	}
	return bindRelaySHA1(ctx, s.db, j, v.SHA1)
}

const relayIdentity = `id,source_module,request_key,resource_key,ed2k_hash,size,name,raw_url,primary_account_id,primary_uid,primary_credential_scope,primary_target_cid,primary_target_path,initial_policy,expected_sha1`
const relayColumns = relayIdentity + `,status,stage,message,attempts,next_run_at,revision,attempt_json,delivered_file_id,delivered_pick_code,delivered_sha1,delivered_name,delivered_parent_cid,cleanup_state,cleanup_message,cleanup_next_at,cleanup_json,created_at,updated_at,temp_dir_group_id`
const relaySelect = `SELECT ` + relayColumns + ` FROM ed2k_relay_jobs `

func scanRelay(row interface{ Scan(...any) error }) (j model.ED2KRelayJob, err error) {
	var attempt, cleanup string
	err = row.Scan(&j.ID, &j.SourceModule, &j.RequestKey, &j.ResourceKey, &j.ED2KHash, &j.Size, &j.Name, &j.RawURL, &j.PrimaryAccountID, &j.PrimaryUID, &j.PrimaryCredentialScope, &j.PrimaryTargetCID, &j.PrimaryTargetPath, &j.InitialPolicy, &j.ExpectedSHA1, &j.Status, &j.Stage, &j.Message, &j.Attempts, &j.NextRunAt, &j.Revision, &attempt, &j.DeliveredFileID, &j.DeliveredPickCode, &j.DeliveredSHA1, &j.DeliveredName, &j.DeliveredParentCID, &j.CleanupState, &j.CleanupMessage, &j.CleanupNextAt, &cleanup, &j.CreatedAt, &j.UpdatedAt, &j.TempDirGroupID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal([]byte(attempt), &j.Attempt)
	}
	if err == nil {
		err = json.Unmarshal([]byte(cleanup), &j.Cleanup)
	}
	return
}

func (s *Store) SubmitOrGetED2KRelayJob(ctx context.Context, j model.ED2KRelayJob) (model.ED2KRelayJob, bool, error) {
	var zero model.ED2KRelayJob
	if j.ExpectedSHA1 != "" && !validRelaySHA1(j.ExpectedSHA1) {
		return zero, false, ErrED2KRelayConflict
	}
	if j.ID == "" || j.RequestKey == "" || j.ResourceKey == "" || j.PrimaryUID == "" || j.PrimaryTargetCID == "" || j.PrimaryCredentialScope == "" || j.PrimaryAccountID == "" || j.Size <= 0 {
		return zero, false, ErrED2KRelayConflict
	}
	now := time.Now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	prev, err := scanRelay(tx.QueryRowContext(ctx, `INSERT INTO ed2k_relay_jobs(`+relayIdentity+`,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(request_key) DO NOTHING RETURNING `+relayColumns, j.ID, j.SourceModule, j.RequestKey, j.ResourceKey, j.ED2KHash, j.Size, j.Name, j.RawURL, j.PrimaryAccountID, j.PrimaryUID, j.PrimaryCredentialScope, j.PrimaryTargetCID, j.PrimaryTargetPath, j.InitialPolicy, j.ExpectedSHA1, now, now))
	created := err == nil
	if errors.Is(err, ErrNotFound) {
		prev, err = scanRelay(tx.QueryRowContext(ctx, relaySelect+"WHERE request_key=?", j.RequestKey))
	}
	if err != nil {
		return zero, false, err
	}
	if !created && prev.ExpectedSHA1 == "" && j.ExpectedSHA1 != "" && prev.SourceModule == "ed2k_strm" {
		original := j
		original.ExpectedSHA1 = ""
		if !SameRelayRequest(prev, original) {
			return zero, false, ErrED2KRelayConflict
		}
		if err := bindRelaySHA1(ctx, tx, &prev, j.ExpectedSHA1); err != nil {
			return zero, false, err
		}
	}
	if !SameRelayRequest(prev, j) {
		return zero, false, ErrED2KRelayConflict
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	return prev, created, nil
}

// 策略和当前凭据版本变更不能改变已入队的请求身份，原任务仍使用原凭据指纹。
func SameRelayRequest(prev, j model.ED2KRelayJob) bool {
	return prev.RequestKey == j.RequestKey && prev.SourceModule == j.SourceModule && prev.ResourceKey == j.ResourceKey && prev.Name == j.Name && prev.RawURL == j.RawURL && prev.Size == j.Size && prev.ED2KHash == j.ED2KHash && prev.PrimaryAccountID == j.PrimaryAccountID && prev.PrimaryUID == j.PrimaryUID && prev.PrimaryTargetCID == j.PrimaryTargetCID && prev.PrimaryTargetPath == j.PrimaryTargetPath && prev.PrimaryCredentialScope == j.PrimaryCredentialScope && strings.EqualFold(prev.ExpectedSHA1, j.ExpectedSHA1)
}

// 老任务只在补集条目中记录了关联。按条目核实原任务仍持有同一集的占位。
func (s *Store) RelayFillReleased(ctx context.Context, id string) (bool, error) {
	var released bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM episode_fill_jobs j, json_each(j.record,'$.Job.items') i
		WHERE instr(j.record,?)>0 AND json_extract(i.value,'$.relayJobId')=?
		AND (json_extract(j.record,'$.Job.status') IN ('failed','in_library')
		  OR json_extract(i.value,'$.status') NOT IN ('relay_wait','attention')
		  OR NOT EXISTS (SELECT 1 FROM episode_fill_active a WHERE a.job_id=j.id
		    AND a.season=json_extract(i.value,'$.season') AND a.episode=json_extract(i.value,'$.episode')))
	)`, id, id).Scan(&released)
	return released, err
}

func (s *Store) PendingRelay(ctx context.Context, account, cid, key string) (bool, error) {
	jobs, err := s.listRelay(ctx, `WHERE primary_account_id=? AND primary_target_cid=? AND resource_key=? AND status IN ('queued','running','attention')`, account, cid, key)
	if err != nil {
		return false, err
	}
	for _, j := range jobs {
		if j.PendingWrite() {
			return true, nil
		}
	}
	return false, nil
}
func (s *Store) GetED2KRelayJob(ctx context.Context, id string) (model.ED2KRelayJob, error) {
	return scanRelay(s.db.QueryRowContext(ctx, relaySelect+"WHERE id=?", id))
}

// 与启动时恢复排除集共用同一判定。已完成清理的共享目录仍可保留尝试快照。
const relayUncleanedPoolDir = `(
	(cleanup_state!='done' AND json_extract(attempt_json,'$.executorKind')='pool' AND json_extract(attempt_json,'$.tempDirCid')!='')
	OR (cleanup_json NOT IN ('[]','null') AND EXISTS(SELECT 1 FROM json_each(cleanup_json) c
		WHERE json_extract(c.value,'$.executorKind')='pool' AND json_extract(c.value,'$.tempDirCid')!=''))
)`

// 列表与删除共用条件。一次汇总仍需消费的回执，缺失的编号不能让整页都不可删除。
const relayDeletable = `status IN ('completed','failed','cancelled') AND cleanup_state IN ('none','done')
	AND NOT COALESCE(` + relayUncleanedPoolDir + `,0)
	AND (temp_dir_group_id='' OR EXISTS(SELECT 1 FROM ed2k_relay_dirs WHERE id=ed2k_relay_jobs.temp_dir_group_id AND state='closed'))
	AND id NOT IN (
		SELECT COALESCE(json_extract(i.value,'$.relayJobId'),'') FROM episode_fill_jobs f, json_each(f.record,'$.Job.items') i
		WHERE instr(f.record,'"relayJobId"')>0
		AND json_extract(i.value,'$.status') IN ('relay_wait','attention'))
	AND id NOT IN (
		SELECT COALESCE(json_extract(i.value,'$.private.file.relayJobId'),'') FROM ed2k_share_batches b, json_each(b.items_json) i
		WHERE (b.finished=0 OR b.status IN ('queued','preparing','publishing','attention'))
		AND instr(b.items_json,'"relayJobId"')>0)
	AND id NOT IN (
		SELECT COALESCE(json_extract(r.record,'$.relayJobId'),'') FROM ed2k_strm_resources r WHERE instr(r.record,'"relayJobId"')>0
		AND (r.status!='ready' OR json_extract(r.record,'$.stage') IN ('relay_submit','relay_wait')))`

func (s *Store) DeletableED2KRelayJobs(ctx context.Context, ids []string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM ed2k_relay_jobs WHERE id IN (SELECT value FROM json_each(?)) AND `+relayDeletable, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// 删除时在同一条写语句内重新检查，避免展示按钮后父任务又绑定了回执。
func (s *Store) DeleteED2KRelayJob(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM ed2k_relay_jobs WHERE id=? AND `+relayDeletable, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 0 {
		return err
	}
	if _, err = s.GetED2KRelayJob(ctx, id); err != nil {
		return err
	}
	return ErrED2KRelayConflict
}

func (s *Store) RelayResourceAttention(ctx context.Context, key, except string) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE resource_key=? AND id!=? AND status='attention' ORDER BY rowid`, key, except)
}

// 预检在同一 UID 和哈希锁内确认已无记录，旧目录不能再按哈希删除新任务。
func (s *Store) ReleaseMissingRelayTask(ctx context.Context, uid, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ed2k_relay_jobs
		SET attempt_json=json_set(attempt_json,'$.taskRemoved',json('true')),revision=revision+1
		WHERE ed2k_hash=? AND status IN ('completed','failed','cancelled')
		AND temp_dir_group_id IN (SELECT id FROM ed2k_relay_dirs WHERE uid=? AND state!='closed')
		AND json_extract(attempt_json,'$.executorUid')=? AND NOT coalesce(json_extract(attempt_json,'$.taskRemoved'),0)`, hash, uid, uid)
	return err
}

// 同时检查历史单任务目录、清理队列以及共享目录，不能只查同一个哈希。
func (s *Store) RelayDirectoryJobs(ctx context.Context, uid, cid string) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE (json_extract(attempt_json,'$.executorUid')=? AND json_extract(attempt_json,'$.tempDirCid')=?)
	OR temp_dir_group_id IN (SELECT id FROM ed2k_relay_dirs WHERE uid=? AND dir_cid=?)
	OR (cleanup_json NOT IN ('[]','null') AND EXISTS(SELECT 1 FROM json_each(cleanup_json)
	WHERE json_extract(value,'$.executorUid')=? AND json_extract(value,'$.tempDirCid')=?))`, uid, cid, uid, cid, uid, cid)
}

func (s *Store) ED2KRelayByRequest(ctx context.Context, key string) (model.ED2KRelayJob, error) {
	return scanRelay(s.db.QueryRowContext(ctx, relaySelect+"WHERE request_key=?", key))
}
func (s *Store) listRelay(ctx context.Context, clause string, args ...any) ([]model.ED2KRelayJob, error) {
	rows, err := s.db.QueryContext(ctx, relaySelect+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []model.ED2KRelayJob
	for rows.Next() {
		j, err := scanRelay(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// 只检查异常队列首项。历史任务的当前执行账号可能已切换，不能用于判断清理归属。
type RelayCleanupOwner struct{ AccountID, UID string }

// CASE 保证损坏的 JSON 不会进入提取函数，数字型标识不能被 SQLite 隐式转成账号文本。
const relayCleanupHead = `WHERE cleanup_state='attention' AND CASE
	WHEN NOT json_valid(cleanup_json) THEN 0
	WHEN json_type(cleanup_json) != 'array' THEN 0
	ELSE json_extract(cleanup_json,'$[0].executorKind')='pool'
	 AND typeof(json_extract(cleanup_json,'$[0].executorAccountId'))='text'
	 AND typeof(json_extract(cleanup_json,'$[0].executorUid'))='text'
	END`

func (s *Store) RelayCleanupCounts(ctx context.Context) (map[RelayCleanupOwner]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT json_extract(cleanup_json,'$[0].executorAccountId'),json_extract(cleanup_json,'$[0].executorUid'),COUNT(*) FROM ed2k_relay_jobs `+relayCleanupHead+` GROUP BY 1,2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[RelayCleanupOwner]int)
	for rows.Next() {
		var owner RelayCleanupOwner
		var n int
		if err := rows.Scan(&owner.AccountID, &owner.UID, &n); err != nil {
			return nil, err
		}
		if owner.AccountID != "" && owner.UID != "" {
			counts[owner] = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 合并统计共享临时目录的清理异常计数。
	dirRows, err := s.db.QueryContext(ctx, `SELECT account_id,uid,COUNT(*) FROM ed2k_relay_dirs WHERE state!='closed' AND cleanup_state='attention' GROUP BY 1,2`)
	if err != nil {
		return nil, err
	}
	defer dirRows.Close()
	for dirRows.Next() {
		var owner RelayCleanupOwner
		var n int
		if err := dirRows.Scan(&owner.AccountID, &owner.UID, &n); err != nil {
			return nil, err
		}
		if owner.AccountID != "" && owner.UID != "" {
			counts[owner] += n
		}
	}
	return counts, dirRows.Err()
}

// 仅加载重排所需的归属和版本。整条队列解码成功后才允许重排，不能使用部分解码的队首。
func (s *Store) RelayCleanupAttention(ctx context.Context, id, uid string) ([]model.ED2KRelayJob, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,revision,primary_uid,cleanup_state,cleanup_json FROM ed2k_relay_jobs `+relayCleanupHead+`
		AND json_extract(cleanup_json,'$[0].executorAccountId')=? AND json_extract(cleanup_json,'$[0].executorUid')=?`, id, uid)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var jobs []model.ED2KRelayJob
	skipped := 0
	for rows.Next() {
		var j model.ED2KRelayJob
		var raw []byte
		if err := rows.Scan(&j.ID, &j.Revision, &j.PrimaryUID, &j.CleanupState, &raw); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(raw, &j.Cleanup); err != nil {
			skipped++
			continue
		}
		jobs = append(jobs, j)
	}
	return jobs, skipped, rows.Err()
}

// 仅提前清理调度，不能修改交付列或使正在提交的业务快照失效。队首变化或重复点击时跳过。
func (s *Store) ScheduleRelayCleanup(ctx context.Context, j model.ED2KRelayJob) (bool, error) {
	if len(j.Cleanup) == 0 || j.CleanupState != "pending" {
		return false, nil
	}
	head := j.Cleanup[0]
	result, err := s.db.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET cleanup_state='pending',cleanup_next_at=0,cleanup_message=? `+relayCleanupHead+`
	AND id=? AND revision=? AND json_extract(cleanup_json,'$[0].executorAccountId')=? AND json_extract(cleanup_json,'$[0].executorUid')=?`,
		j.CleanupMessage, j.ID, j.Revision, head.ExecutorAccountID, head.ExecutorUID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) DueED2KRelayJobs(ctx context.Context, now time.Time, limit int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE status IN ('queued','running') AND next_run_at<=? ORDER BY next_run_at,rowid LIMIT ?`, now.UnixMilli(), limit)
}
func (s *Store) DueED2KRelayCleanups(ctx context.Context, now time.Time, limit int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE cleanup_state IN ('pending','attention') AND cleanup_json!='[]' AND cleanup_json!='null' AND cleanup_next_at<=? ORDER BY cleanup_next_at,rowid LIMIT ?`, now.UnixMilli(), limit)
}
func (s *Store) ListActiveRelayExclusions(ctx context.Context) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE status IN ('running','attention') OR cleanup_state IN ('pending','attention')
		OR `+relayUncleanedPoolDir)
}

// 只复用经落盘核验的资源映射；同一内容键出现不同 SHA1 时不猜测。
func (s *Store) RelayVerifiedSHA1(ctx context.Context, key string) (string, error) {
	var sha string
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT upper(delivered_sha1)),COALESCE(MAX(upper(delivered_sha1)),'') FROM ed2k_relay_jobs WHERE resource_key=? AND status='completed'`, key).Scan(&count, &sha)
	if err == nil && count > 1 {
		return "", ErrED2KRelayConflict
	}
	return sha, err
}

func (s *Store) SaveED2KRelayJob(ctx context.Context, j model.ED2KRelayJob) (int64, error) {
	if wakeRelayDir(j) || j.Status == "cancelled" {
		if err := s.SaveED2KRelayBatch(ctx, []*model.ED2KRelayJob{&j}); err != nil {
			return 0, err
		}
		return j.Revision + 1, nil
	}
	return saveRelayJob(ctx, s.db, j)
}

// 任务结束或转入待核对时立即唤醒目录，提前清理自身的检查点不重复唤醒。
func wakeRelayDir(j model.ED2KRelayJob) bool {
	return j.TempDirGroupID != "" && !j.Attempt.TaskRemoved &&
		(j.Status == "completed" || j.Status == "failed" || j.Status == "cancelled" || j.Status == "attention")
}

// 同一批的占位、目录绑定和发包意图分别原子提交，任一版本冲突都不会留下部分检查点。
func (s *Store) SaveED2KRelayBatch(ctx context.Context, jobs []*model.ED2KRelayJob) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveRelayJobs(ctx, tx, jobs); err != nil {
		return err
	}
	return tx.Commit()
}

func saveRelayJobs(ctx context.Context, tx *sql.Tx, jobs []*model.ED2KRelayJob) error {
	for _, j := range jobs {
		if _, err := saveRelayJob(ctx, tx, *j); err != nil {
			return err
		}
		if j.Status == "cancelled" {
			if _, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET next_run_at=0 WHERE resource_key=? AND status='queued'`, j.ResourceKey); err != nil {
				return err
			}
		}
		// 显式补清理和放弃标记一起落盘，离线记录已移除时也要唤醒仍待回收的目录。
		if j.Status == "cancelled" && j.Attempt.AbandonCleanup && j.TempDirGroupID != "" && j.CleanupState == "pending" {
			if _, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_dirs SET cleanup_state='pending',cleanup_next_at=0,cleanup_message=?
				WHERE id=? AND state!='closed' AND cleanup_state='attention'`, j.CleanupMessage, j.TempDirGroupID); err != nil {
				return err
			}
		}
		if wakeRelayDir(*j) {
			if _, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_dirs SET cleanup_next_at=0 WHERE id=? AND state!='closed' AND cleanup_next_at!=0`, j.TempDirGroupID); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveRelayJob(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, j model.ED2KRelayJob) (int64, error) {
	attempt, err := json.Marshal(j.Attempt)
	if err != nil {
		return 0, err
	}
	cleanup, err := json.Marshal(j.Cleanup)
	if err != nil {
		return 0, err
	}
	// 管理员重排不改变交付版本。旧交付快照带回的异常状态不能覆盖已唤醒的队列；
	// 新入队时状态必为 pending，和交付一起原子提交。清理器另走专用保存入口。
	const keep = `cleanup_state='pending' AND cleanup_next_at=0 AND :incoming='attention'`
	groupID := j.TempDirGroupID
	if groupID == "" {
		groupID = j.Attempt.TempDirGroupID
	}
	result, err := db.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET updated_at=?,status=?,stage=?,message=?,attempts=?,next_run_at=?,revision=revision+1,
		attempt_json=?,delivered_file_id=?,delivered_pick_code=?,delivered_sha1=?,delivered_name=?,delivered_parent_cid=?,
		cleanup_state=CASE WHEN `+keep+` THEN cleanup_state ELSE :incoming END,
		cleanup_message=CASE WHEN `+keep+` THEN cleanup_message ELSE ? END,
		cleanup_next_at=CASE WHEN `+keep+` THEN cleanup_next_at ELSE ? END,cleanup_json=?,temp_dir_group_id=?
		WHERE id=? AND revision=? AND (?!='completed' OR expected_sha1='' OR upper(expected_sha1)=upper(?))`,
		time.Now().UnixMilli(), j.Status, j.Stage, j.Message, j.Attempts, j.NextRunAt, string(attempt), j.DeliveredFileID, j.DeliveredPickCode,
		j.DeliveredSHA1, j.DeliveredName, j.DeliveredParentCID, sql.Named("incoming", j.CleanupState), j.CleanupMessage, j.CleanupNextAt,
		string(cleanup), groupID, j.ID, j.Revision, j.Status, j.DeliveredSHA1)
	// 本更新不写请求键，唯一键冲突仅可能来自同资源的运行占位。
	var dbErr *sqlite.Error
	if j.Status == "running" && errors.As(err, &dbErr) && dbErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return 0, ErrED2KRelayConflict
	}
	return relaySaveRevision(result, err, j.Revision)
}

// 清理检查点只推进清理列，重排后实际核验失败仍须允许写回异常。
func (s *Store) SaveED2KRelayCleanup(ctx context.Context, j model.ED2KRelayJob) (int64, error) {
	cleanup, err := json.Marshal(j.Cleanup)
	if err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET updated_at=?, revision=revision+1,
		cleanup_state=?,cleanup_message=?,cleanup_next_at=?,cleanup_json=? WHERE id=? AND revision=?`,
		time.Now().UnixMilli(), j.CleanupState, j.CleanupMessage, j.CleanupNextAt, string(cleanup), j.ID, j.Revision)
	return relaySaveRevision(result, err, j.Revision)
}

func relaySaveRevision(result sql.Result, err error, revision int64) (int64, error) {
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, ErrED2KRelayConflict
	}
	return revision + 1, nil
}

func (s *Store) FilterED2KRelayJobs(ctx context.Context, source, status string, limit, offset int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE (?='' OR source_module=?) AND (?='' OR status=?) ORDER BY rowid DESC LIMIT ? OFFSET ?`, source, source, status, status, limit, offset)
}

// 仅提前相关父任务的检查时间，不修改其业务状态或版本。
func (s *Store) WakeRelayParent(ctx context.Context, j model.ED2KRelayJob) error {
	switch j.SourceModule {
	case "ed2k_share":
		_, err := s.db.ExecContext(ctx, `UPDATE ed2k_share_batches SET next_run_at=? WHERE finished=0 AND status='preparing' AND instr(items_json,?)>0`, time.Now().UTC().Format(databaseTime), j.ID)
		return err
	case "cloud_download":
		_, err := s.db.ExecContext(ctx, `UPDATE episode_fill_jobs SET due=? WHERE due IS NOT NULL AND instr(record,?)>0`, time.Now().Unix(), j.ID)
		return err
	}
	return nil
}

const ed2kRelayDirsSchema = `
CREATE TABLE IF NOT EXISTS ed2k_relay_dirs(
 id TEXT PRIMARY KEY,
 account_id TEXT NOT NULL,
 uid TEXT NOT NULL,
 revision INTEGER NOT NULL,
 credential_scope TEXT NOT NULL,
 dir_cid TEXT NOT NULL DEFAULT '',
 dir_name TEXT NOT NULL,
 state TEXT NOT NULL DEFAULT 'open',
 cleanup_state TEXT NOT NULL DEFAULT 'none',
 cleanup_message TEXT NOT NULL DEFAULT '',
 cleanup_next_at INTEGER NOT NULL DEFAULT 0,
 tasks_removed INTEGER NOT NULL DEFAULT 0,
 delete_pending INTEGER NOT NULL DEFAULT 0,
 version INTEGER NOT NULL DEFAULT 1,
 created_at INTEGER NOT NULL DEFAULT 0,
 updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS ed2k_relay_dirs_account ON ed2k_relay_dirs(account_id,uid,state);
CREATE INDEX IF NOT EXISTS ed2k_relay_dirs_cleanup ON ed2k_relay_dirs(state,cleanup_state,cleanup_next_at);`

const relayDirColumns = `id,account_id,uid,revision,credential_scope,dir_cid,dir_name,state,cleanup_state,cleanup_message,cleanup_next_at,tasks_removed,delete_pending,version,created_at,updated_at`

func scanRelayDir(row interface{ Scan(...any) error }) (d model.ED2KRelayDir, err error) {
	var tasksRemoved, deletePending int
	err = row.Scan(&d.ID, &d.AccountID, &d.UID, &d.Revision, &d.CredentialScope, &d.DirCID, &d.DirName, &d.State, &d.CleanupState, &d.CleanupMessage, &d.CleanupNextAt, &tasksRemoved, &deletePending, &d.Version, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	d.TasksRemoved = tasksRemoved != 0
	d.DeletePending = deletePending != 0
	return
}

func (s *Store) CreateED2KRelayDir(ctx context.Context, d model.ED2KRelayDir) (model.ED2KRelayDir, error) {
	now := time.Now().UnixMilli()
	d.CreatedAt, d.UpdatedAt, d.Version = now, now, 1
	if d.State == "" {
		d.State = "open"
	}
	if d.CleanupState == "" {
		d.CleanupState = "none"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ed2k_relay_dirs(`+relayDirColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.AccountID, d.UID, d.Revision, d.CredentialScope, d.DirCID, d.DirName, d.State, d.CleanupState, d.CleanupMessage, d.CleanupNextAt,
		boolInt(d.TasksRemoved), boolInt(d.DeletePending), d.Version, d.CreatedAt, d.UpdatedAt)
	return d, err
}

func (s *Store) GetED2KRelayDir(ctx context.Context, id string) (model.ED2KRelayDir, error) {
	return scanRelayDir(s.db.QueryRowContext(ctx, `SELECT `+relayDirColumns+` FROM ed2k_relay_dirs WHERE id=?`, id))
}

func (s *Store) ListOpenED2KRelayDirs(ctx context.Context, accountID, uid string, revision uint64, credScope string) ([]model.ED2KRelayDir, error) {
	return s.listRelayDirs(ctx, `WHERE account_id=? AND uid=? AND revision=? AND credential_scope=? AND state='open' AND dir_cid!='' ORDER BY created_at DESC`, accountID, uid, revision, credScope)
}

func (s *Store) ListActiveED2KRelayDirs(ctx context.Context) ([]model.ED2KRelayDir, error) {
	return s.listRelayDirs(ctx, `WHERE state!='closed' ORDER BY created_at`)
}

func (s *Store) DueED2KRelayDirCleanups(ctx context.Context, now time.Time, limit int) ([]model.ED2KRelayDir, error) {
	return s.listRelayDirs(ctx, `WHERE state!='closed' AND cleanup_next_at<=? ORDER BY cleanup_next_at,created_at LIMIT ?`, now.UnixMilli(), limit)
}

func (s *Store) listRelayDirs(ctx context.Context, clause string, args ...any) ([]model.ED2KRelayDir, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+relayDirColumns+` FROM ed2k_relay_dirs `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []model.ED2KRelayDir
	for rows.Next() {
		d, err := scanRelayDir(rows)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, d)
	}
	return dirs, rows.Err()
}

func (s *Store) SaveED2KRelayDir(ctx context.Context, d model.ED2KRelayDir) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_dirs SET updated_at=?,dir_cid=?,state=?,cleanup_state=?,cleanup_message=?,cleanup_next_at=?,tasks_removed=?,delete_pending=?,version=version+1 WHERE id=? AND version=?`,
		now, d.DirCID, d.State, d.CleanupState, d.CleanupMessage, d.CleanupNextAt, boolInt(d.TasksRemoved), boolInt(d.DeletePending), d.ID, d.Version)
	version, err := relaySaveRevision(result, err, d.Version)
	if err != nil {
		return 0, err
	}
	if d.CleanupState == "done" || d.CleanupState == "attention" {
		if err := syncRelayDirJobs(ctx, tx, now, d.ID, d.CleanupState, d.CleanupMessage); err != nil {
			return 0, err
		}
	}
	return version, tx.Commit()
}

func (s *Store) ListED2KRelayJobsByDirGroup(ctx context.Context, groupID string) ([]model.ED2KRelayJob, error) {
	if groupID == "" {
		return nil, nil
	}
	return s.listRelay(ctx, `WHERE temp_dir_group_id=? ORDER BY rowid`, groupID)
}

// 旧清理队列独立调度，已提前清理的任务也不再跟随目录变更状态。
func syncRelayDirJobs(ctx context.Context, tx *sql.Tx, now int64, groupID, state, message string) error {
	_, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET updated_at=?,cleanup_state=?,cleanup_message=?,cleanup_next_at=0
		WHERE temp_dir_group_id=? AND cleanup_state!='done' AND cleanup_json IN ('[]','null')`, now, state, message, groupID)
	return err
}

// 单条任务重试只唤醒原目录，同目录的任务一起展示待清理。
func (s *Store) ScheduleRelayDirCleanupByID(ctx context.Context, id, message string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_dirs SET updated_at=?,cleanup_state='pending',cleanup_next_at=0,cleanup_message=?
		WHERE id=? AND state!='closed' AND cleanup_state='attention'`, now, message, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrED2KRelayConflict
	}
	if err := syncRelayDirJobs(ctx, tx, now, id, "pending", message); err != nil {
		return err
	}
	return tx.Commit()
}

// ScheduleRelayDirCleanup 重排指定共享小号下处于清理异常状态的共享临时目录。
func (s *Store) ScheduleRelayDirCleanup(ctx context.Context, accountID, uid, message string) (int, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE ed2k_relay_dirs SET updated_at=?,cleanup_state='pending',cleanup_next_at=0,cleanup_message=? WHERE state!='closed' AND cleanup_state='attention' AND account_id=? AND uid=?`,
		time.Now().UnixMilli(), message, accountID, uid)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

func (s *Store) HasRelayJobsAwaitingAccount(ctx context.Context) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ed2k_relay_jobs WHERE status='queued' OR (status='running' AND stage IN ('instant_check','select_account')))`).Scan(&exists)
	return exists != 0, err
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
