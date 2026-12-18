package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"strm115/backend/internal/model"
)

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

// 旧清理队列有独立的状态和调度期限，目录同步不能将它提前结束。
func syncRelayDirJobs(ctx context.Context, tx *sql.Tx, now int64, groupID, state, message string) error {
	_, err := tx.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET updated_at=?,cleanup_state=?,cleanup_message=?,cleanup_next_at=0
		WHERE temp_dir_group_id=? AND cleanup_json IN ('[]','null')`, now, state, message, groupID)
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
