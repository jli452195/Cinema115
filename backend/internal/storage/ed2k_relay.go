package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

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
const relayColumns = relayIdentity + `,status,stage,message,attempts,next_run_at,revision,attempt_json,delivered_file_id,delivered_pick_code,delivered_sha1,delivered_name,delivered_parent_cid,cleanup_state,cleanup_message,cleanup_next_at,cleanup_json,created_at,updated_at`
const relaySelect = `SELECT ` + relayColumns + ` FROM ed2k_relay_jobs `

func scanRelay(row interface{ Scan(...any) error }) (j model.ED2KRelayJob, err error) {
	var attempt, cleanup string
	err = row.Scan(&j.ID, &j.SourceModule, &j.RequestKey, &j.ResourceKey, &j.ED2KHash, &j.Size, &j.Name, &j.RawURL, &j.PrimaryAccountID, &j.PrimaryUID, &j.PrimaryCredentialScope, &j.PrimaryTargetCID, &j.PrimaryTargetPath, &j.InitialPolicy, &j.ExpectedSHA1, &j.Status, &j.Stage, &j.Message, &j.Attempts, &j.NextRunAt, &j.Revision, &attempt, &j.DeliveredFileID, &j.DeliveredPickCode, &j.DeliveredSHA1, &j.DeliveredName, &j.DeliveredParentCID, &j.CleanupState, &j.CleanupMessage, &j.CleanupNextAt, &cleanup, &j.CreatedAt, &j.UpdatedAt)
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
func (s *Store) ListED2KRelayJobs(ctx context.Context, limit, offset int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, "ORDER BY rowid DESC LIMIT ? OFFSET ?", limit, offset)
}
func (s *Store) DueED2KRelayJobs(ctx context.Context, now time.Time, limit int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE status IN ('queued','running') AND next_run_at<=? ORDER BY next_run_at,rowid LIMIT ?`, now.UnixMilli(), limit)
}
func (s *Store) DueED2KRelayCleanups(ctx context.Context, now time.Time, limit int) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE cleanup_state IN ('pending','attention') AND cleanup_next_at<=? ORDER BY cleanup_next_at,rowid LIMIT ?`, now.UnixMilli(), limit)
}
func (s *Store) ListActiveRelayExclusions(ctx context.Context) ([]model.ED2KRelayJob, error) {
	return s.listRelay(ctx, `WHERE status IN ('running','attention') OR cleanup_state IN ('pending','attention')`)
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
	attempt, err := json.Marshal(j.Attempt)
	if err != nil {
		return 0, err
	}
	cleanup, err := json.Marshal(j.Cleanup)
	if err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET updated_at=?,status=?,stage=?,message=?,attempts=?,next_run_at=?,revision=revision+1,attempt_json=?,delivered_file_id=?,delivered_pick_code=?,delivered_sha1=?,delivered_name=?,delivered_parent_cid=?,cleanup_state=?,cleanup_message=?,cleanup_next_at=?,cleanup_json=? WHERE id=? AND revision=? AND (?!='completed' OR expected_sha1='' OR upper(expected_sha1)=upper(?))`, time.Now().UnixMilli(), j.Status, j.Stage, j.Message, j.Attempts, j.NextRunAt, string(attempt), j.DeliveredFileID, j.DeliveredPickCode, j.DeliveredSHA1, j.DeliveredName, j.DeliveredParentCID, j.CleanupState, j.CleanupMessage, j.CleanupNextAt, string(cleanup), j.ID, j.Revision, j.Status, j.DeliveredSHA1)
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
	return j.Revision + 1, nil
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
