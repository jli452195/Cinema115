package storage

import (
	"context"
	"encoding/json"
	"errors"

	"strm115/backend/internal/model"
)

var ErrSecondaryUnarchived = errors.New("该 Emby 服务器仍存在未归档的旧主服本地记录，请先完成离线归档后再添加为副 Emby")

type SecondaryEmbyRecord struct {
	model.SecondaryEmby
	Secret []byte `json:"-"`
}

func (s *Store) SecondaryServers(ctx context.Context) ([]SecondaryEmbyRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,server_id,record,secret FROM emby_secondary_servers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecondaryEmbyRecord
	for rows.Next() {
		var v SecondaryEmbyRecord
		var id, server, raw string
		if err := rows.Scan(&id, &server, &raw, &v.Secret); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &v.SecondaryEmby); err != nil {
			return nil, err
		}
		if v.ID != id || v.ServerID != server {
			return nil, errors.New("副 Emby 配置不一致")
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) SaveSecondaryServer(ctx context.Context, v SecondaryEmbyRecord) error {
	raw, err := json.Marshal(v.SecondaryEmby)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 在写入同一事务内检查尚未归档的主服数据。编辑已有副服时允许保留它的关联。
	var conflict bool
	if err := tx.QueryRowContext(ctx, memberServerInventory+`
 SELECT NOT EXISTS(SELECT 1 FROM emby_secondary_servers WHERE id=?1 AND server_id=?2)
 AND EXISTS(SELECT 1 FROM inventory WHERE server=?2)`, v.ID, v.ServerID).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return ErrSecondaryUnarchived
	}
	if err := bindingChanged(tx.ExecContext(ctx, `INSERT INTO emby_secondary_servers(id,server_id,record,secret,updated_at) VALUES(?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET record=excluded.record, secret=excluded.secret, updated_at=excluded.updated_at
 WHERE server_id=excluded.server_id`, v.ID, v.ServerID, string(raw), v.Secret, v.UpdatedAt)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_emby_bindings SET emby_url=?,login_allowed=0 WHERE server_id=?`, v.URL, v.ServerID); err != nil {
		return err
	}
	return tx.Commit()
}

// 删除连接、解除本地关联与释放播放容量必须一起提交。
func (s *Store) DeleteSecondaryServer(ctx context.Context, id, server string, users model.UserPlaybackDocument, pool model.PlaybackPoolDocument) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := bindingChanged(tx.ExecContext(ctx, `DELETE FROM emby_secondary_servers WHERE id=? AND server_id=?`, id, server)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM member_emby_bindings WHERE server_id=?`, server); err != nil {
		return err
	}
	u, err := json.Marshal(users)
	if err != nil {
		return err
	}
	p, err := json.Marshal(pool)
	if err != nil {
		return err
	}
	if err = savePlaybackDocuments(ctx, tx, u, p); err != nil {
		return err
	}
	return tx.Commit()
}
