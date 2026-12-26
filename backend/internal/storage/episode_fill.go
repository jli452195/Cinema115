package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"strm115/backend/internal/model"
)

const episodeFillSchema = `
CREATE TABLE IF NOT EXISTS episode_fill_jobs (
 id TEXT PRIMARY KEY NOT NULL, request_id TEXT NOT NULL UNIQUE,
 tmdb_id INTEGER NOT NULL, created INTEGER NOT NULL, due INTEGER,
 revision INTEGER NOT NULL DEFAULT 1, record TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS episode_fill_history ON episode_fill_jobs(tmdb_id,created DESC,id DESC);
CREATE INDEX IF NOT EXISTS episode_fill_due ON episode_fill_jobs(due) WHERE due IS NOT NULL;
CREATE TABLE IF NOT EXISTS episode_fill_active (
 tmdb_id INTEGER NOT NULL, season INTEGER NOT NULL, episode INTEGER NOT NULL,
 job_id TEXT NOT NULL REFERENCES episode_fill_jobs(id) ON DELETE CASCADE,
 PRIMARY KEY(tmdb_id,season,episode)
);
CREATE INDEX IF NOT EXISTS episode_fill_owner ON episode_fill_active(job_id);`

var ErrEpisodeInFlight = errors.New("选中的剧集已有补集任务")
var ErrEpisodeFillRevision = errors.New("补集任务已更新")

func (s *Store) DeferEpisodeFill(ctx context.Context, r model.EpisodeFillRecord, next time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE episode_fill_jobs SET due=? WHERE id=? AND revision=?", next.Unix(), r.Job.ID, r.Revision)
	return err
}

func scanEpisodeFill(row *sql.Row) (model.EpisodeFillRecord, error) {
	var r model.EpisodeFillRecord
	var data string
	if err := row.Scan(&data, &r.Revision); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		return r, fmt.Errorf("读取补集任务: %w", err)
	}
	if r.Job.Delivery == "" {
		r.Job.Delivery = "share_strm"
	}
	if err := validateEpisodeFillRecord(r); err != nil {
		return r, err
	}
	return r, nil
}

// 恢复前核实分片与成员关系，不允许残缺的记录改变已计划的投递范围。
func validateEpisodeFillRecord(r model.EpisodeFillRecord) error {
	j := r.Job
	if j.ID == "" || j.TMDBID < 1 || j.Total < 1 || len(j.Items) != j.Total || len(j.Batches) != len(r.Dispatches) {
		return errors.New("补集任务记录不完整")
	}
	pos := 0
	for n, b := range j.Batches {
		d := r.Dispatches[n]
		if b.Index != n || b.Total <= 0 || b.Total != len(d.Links) || b.Total > j.Total-pos || d.RequestID == "" {
			return errors.New("补集分片记录不完整")
		}
		for _, item := range j.Items[pos : pos+b.Total] {
			if item.BatchIndex != n || item.Season < 1 || item.Episode < 1 {
				return errors.New("补集分片季集不一致")
			}
		}
		pos += b.Total
	}
	if pos != j.Total {
		return errors.New("补集分片数量不一致")
	}
	return nil
}

func (s *Store) EpisodeFillByRequest(ctx context.Context, requestID string) (model.EpisodeFillRecord, error) {
	return scanEpisodeFill(s.db.QueryRowContext(ctx, "SELECT record,revision FROM episode_fill_jobs WHERE request_id=?", requestID))
}
func (s *Store) EpisodeFill(ctx context.Context, id string) (model.EpisodeFillRecord, error) {
	return scanEpisodeFill(s.db.QueryRowContext(ctx, "SELECT record,revision FROM episode_fill_jobs WHERE id=?", id))
}

func (s *Store) EpisodeFillActive(ctx context.Context, id int) (map[model.EpisodeKey]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT season,episode FROM episode_fill_active WHERE tmdb_id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := make(map[model.EpisodeKey]bool)
	for rows.Next() {
		var k model.EpisodeKey
		if err := rows.Scan(&k.Season, &k.Episode); err != nil {
			return nil, err
		}
		active[k] = true
	}
	return active, rows.Err()
}

// 利用已有的 due 部分索引决定下一次唤醒时间，空闲时不读取任务正文。
func (s *Store) NextEpisodeFill(ctx context.Context) (time.Time, error) {
	var due sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT MIN(due) FROM episode_fill_jobs WHERE due IS NOT NULL").Scan(&due); err != nil {
		return time.Time{}, err
	}
	if !due.Valid {
		return time.Time{}, nil
	}
	return time.Unix(due.Int64, 0), nil
}

func (s *Store) EpisodeFillIDs(ctx context.Context, tmdbID, limit int) ([]string, error) {
	query := "SELECT id FROM episode_fill_jobs WHERE tmdb_id=? ORDER BY created DESC,id DESC LIMIT ?"
	value := int64(tmdbID)
	if tmdbID == 0 {
		query = "SELECT id FROM episode_fill_jobs WHERE due<=? ORDER BY due,id LIMIT ?"
		value = time.Now().Unix()
	}
	rows, err := s.db.QueryContext(ctx, query, value, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// 分片意图与全部占位同一事务提交，发生冲突时不留下部分占位。
func (s *Store) CreateEpisodeFill(ctx context.Context, requestID string, r model.EpisodeFillRecord) (model.EpisodeFillRecord, error) {
	if err := validateEpisodeFillRecord(r); err != nil {
		return r, err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	j := r.Job
	result, err := tx.ExecContext(ctx, `INSERT INTO episode_fill_jobs(id,request_id,tmdb_id,created,due,record)
 VALUES(?,?,?,?,0,?) ON CONFLICT(request_id) DO NOTHING`, j.ID, requestID, j.TMDBID, j.CreatedAt.UnixNano(), string(data))
	if err != nil {
		return r, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return r, err
	}
	if n == 0 {
		return scanEpisodeFill(tx.QueryRowContext(ctx, "SELECT record,revision FROM episode_fill_jobs WHERE request_id=?", requestID))
	}
	for _, item := range j.Items {
		res, err := tx.ExecContext(ctx, `INSERT INTO episode_fill_active(tmdb_id,season,episode,job_id) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, j.TMDBID, item.Season, item.Episode, j.ID)
		if err != nil {
			return r, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return r, err
		} else if n == 0 {
			return r, ErrEpisodeInFlight
		}
	}
	r.Revision = 1
	return r, tx.Commit()
}

// 关闭横幅仅修改展示标记，保留原来的调度时间和季集占位。
func (s *Store) DismissEpisodeFill(ctx context.Context, r model.EpisodeFillRecord) error {
	result, err := s.db.ExecContext(ctx, `UPDATE episode_fill_jobs SET record=json_set(record,'$.Job.dismissed',json('true')),revision=revision+1 WHERE id=? AND revision=?`, r.Job.ID, r.Revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrEpisodeFillRevision
	}
	return err
}

// 按父任务版本保存对账结果，旧读者不得释放新一轮占位。
func (s *Store) SaveEpisodeFill(ctx context.Context, r model.EpisodeFillRecord, next time.Time, history ...model.ShareTask) error {
	if err := validateEpisodeFillRecord(r); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var due any
	if !next.IsZero() {
		due = next.Unix()
	}
	res, err := tx.ExecContext(ctx, "UPDATE episode_fill_jobs SET record=?,revision=revision+1,due=? WHERE id=? AND revision=?", string(data), due, r.Job.ID, r.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrEpisodeFillRevision
	}
	// 历史与写盘回执原子提交，旧版本对账不能覆盖新结果或重新插入已经清理的历史。
	for _, task := range history {
		if err := saveShareTask(ctx, tx, task); err != nil {
			return err
		}
	}
	// 全部入库后一次释放本任务的全部占位，长剧无需逐集发出数千次 DELETE。
	if r.Job.Status == "in_library" && r.Job.InLibraryCount == r.Job.Total {
		if _, err := tx.ExecContext(ctx, "DELETE FROM episode_fill_active WHERE job_id=?", r.Job.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	for _, i := range r.Job.Items {
		if i.Status == "in_library" || i.Status == "excluded" || i.Status == "failed" && (r.Job.Delivery != "share_strm" || r.Job.Source == "share115") || r.Job.Batches[i.BatchIndex].Status == "failed" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM episode_fill_active WHERE job_id=? AND season=? AND episode=?", r.Job.ID, i.Season, i.Episode); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
