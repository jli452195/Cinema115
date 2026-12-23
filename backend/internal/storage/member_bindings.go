package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strm115/backend/internal/model"
)

func (s *Store) MemberEmbyBindings(ctx context.Context) ([]model.MemberEmbyBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server_id,emby_user_id,member_id,emby_url,emby_name,login_allowed,created_at,updated_at,note FROM member_emby_bindings ORDER BY emby_name,emby_user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MemberEmbyBinding
	for rows.Next() {
		var b model.MemberEmbyBinding
		if err := rows.Scan(&b.ServerID, &b.EmbyUserID, &b.MemberID, &b.EmbyURL, &b.EmbyName, &b.LoginAllowed, &b.CreatedAt, &b.UpdatedAt, &b.Note); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// 只允许新建，不能通过重复提交改变归属。旧独立会话在解绑后也不能恢复。
func (s *Store) SaveMemberEmbyBinding(ctx context.Context, b model.MemberEmbyBinding) error {
	return s.CommitMemberEmbyBinding(ctx, b, false, nil, nil, "")
}

// 绑定归属与原播放主体的容量必须同时变更，失败时保留旧绑定和两份租约。
func (s *Store) CommitMemberEmbyBinding(ctx context.Context, b model.MemberEmbyBinding, remove bool, users *model.UserPlaybackDocument, pool *model.PlaybackPoolDocument, resetID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if remove {
		if err := bindingChanged(tx.ExecContext(ctx, `DELETE FROM member_emby_bindings WHERE server_id=? AND emby_user_id=? AND member_id=?`, b.ServerID, b.EmbyUserID, b.MemberID)); err != nil {
			return err
		}
	} else {
		if resetID != "" {
			// 仅接管已确认的同服动态池来源，其他字段保留原值。
			if err := bindingChanged(tx.ExecContext(ctx, `UPDATE member_playback SET record=json_set(record,
				'$.source','primary','$.stage','pending','$.checkedAt','','$.checkError','','$.message','网盘尚未检查')
				WHERE user_id=? AND record->>'serverId'=? AND record->>'embyId'=? AND record->>'source'='assigned'`, resetID, b.ServerID, b.EmbyUserID)); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO member_emby_bindings(server_id,emby_user_id,member_id,emby_url,emby_name,login_allowed,created_at,updated_at,note) VALUES(?,?,?,?,?,?,?,?,?)`, b.ServerID, b.EmbyUserID, b.MemberID, b.EmbyURL, b.EmbyName, b.LoginAllowed, b.CreatedAt, b.UpdatedAt, b.Note); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE emby_profiles SET token_version=token_version+1 WHERE server_id=? AND emby_id=?`, b.ServerID, b.EmbyUserID); err != nil {
			return err
		}
	}
	if users != nil && pool != nil {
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
	}
	return tx.Commit()
}

func bindingChanged(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return sql.ErrNoRows
	}
	return err
}
func (s *Store) UpdateMemberEmbyBindingLogin(ctx context.Context, serverID, embyUserID, memberID string, allowed bool, updatedAt int64) error {
	return bindingChanged(s.db.ExecContext(ctx, `UPDATE member_emby_bindings SET login_allowed=?,updated_at=? WHERE server_id=? AND emby_user_id=? AND member_id=?`, allowed, updatedAt, serverID, embyUserID, memberID))
}
func (s *Store) UpdateMemberEmbyBinding(ctx context.Context, b model.MemberEmbyBinding) error {
	return bindingChanged(s.db.ExecContext(ctx, `UPDATE member_emby_bindings SET login_allowed=?,note=?,updated_at=? WHERE server_id=? AND emby_user_id=? AND member_id=?`, b.LoginAllowed, b.Note, b.UpdatedAt, b.ServerID, b.EmbyUserID, b.MemberID))
}
func (s *Store) UpdateMemberEmbyBindingName(ctx context.Context, b model.MemberEmbyBinding) error {
	return bindingChanged(s.db.ExecContext(ctx, `UPDATE member_emby_bindings SET emby_name=? WHERE server_id=? AND emby_user_id=? AND member_id=?`, b.EmbyName, b.ServerID, b.EmbyUserID, b.MemberID))
}
func (s *Store) DeleteMemberEmbyBinding(ctx context.Context, serverID, embyUserID, memberID string) error {
	return s.CommitMemberEmbyBinding(ctx, model.MemberEmbyBinding{ServerID: serverID, EmbyUserID: embyUserID, MemberID: memberID}, true, nil, nil, "")
}
func (s *Store) DeleteMemberEmbyBindingsByMember(ctx context.Context, memberID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM member_emby_bindings WHERE member_id=?`, memberID)
	return err
}

// 一次读取未完成或已撤销的子账号和个人配置归属，避免管理列表逐行查询。
type MemberBindingConstraints struct {
	Children, Owners, Personal map[string]bool
	Archived                   map[string]model.MemberPlayback
}

func (s *Store) MemberBindingConstraints(ctx context.Context, server string) (MemberBindingConstraints, error) {
	return s.memberBindingConstraints(ctx, server, "[]")
}

// 副服用户没有主服成员行，用当前列表的本地身份编号批量读取归档限制。
func (s *Store) SecondaryBindingConstraints(ctx context.Context, server string, ids []string) (MemberBindingConstraints, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return MemberBindingConstraints{}, err
	}
	return s.memberBindingConstraints(ctx, server, string(raw))
}

func (s *Store) memberBindingConstraints(ctx context.Context, server, ids string) (MemberBindingConstraints, error) {
	var out MemberBindingConstraints
	rows, err := s.db.QueryContext(ctx, `
 SELECT kind,id,'',0,0 FROM (
 SELECT 'child' AS kind,record->>'embyId' AS id FROM playback_child_creations WHERE record->>'serverId'=? AND record->>'embyId'<>''
 UNION ALL SELECT 'owner',owner_id FROM playback_child_creations
 UNION ALL SELECT 'owner',record->>'ownerUserId' FROM member_playback WHERE record->>'ownerUserId'<>''
 UNION ALL SELECT 'personal',owner_user_id FROM p115_accounts WHERE ownership='member')
 UNION ALL SELECT 'archive',user_id,source,paused,suspended FROM member_archive_guards
 WHERE blocked=0 AND user_id IN (SELECT value FROM json_each(?))`, server, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Children = make(map[string]bool)
	out.Owners = make(map[string]bool)
	out.Personal = make(map[string]bool)
	out.Archived = make(map[string]model.MemberPlayback)
	for rows.Next() {
		var kind, id string
		var guard model.MemberPlayback
		if err := rows.Scan(&kind, &id, &guard.Source, &guard.ProxyPlaybackDisabled, &guard.Suspended); err != nil {
			return out, err
		}
		switch kind {
		case "archive":
			out.Archived[id] = guard
		case "child":
			out.Children[id] = true
		case "owner":
			out.Owners[id] = true
		case "personal":
			out.Personal[id] = true
		}
	}
	return out, rows.Err()
}
