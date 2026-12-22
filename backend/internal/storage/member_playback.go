package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"strm115/backend/internal/model"
)

func (s *Store) MemberPlaybackRecords(ctx context.Context) ([]model.MemberPlayback, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM member_playback`)
	if err != nil {
		return nil, fmt.Errorf("读取个人播放绑定: %w", err)
	}
	defer rows.Close()
	result := make([]model.MemberPlayback, 0)
	for rows.Next() {
		var raw string
		var record model.MemberPlayback
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, rows.Err()
}
func (s *Store) SaveMemberPlayback(ctx context.Context, record model.MemberPlayback) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO member_playback(user_id,record) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET record=excluded.record`, record.UserID, string(raw))
	if err != nil {
		return fmt.Errorf("保存个人播放绑定: %w", err)
	}
	return nil
}
func (s *Store) MemberPlaybackSettings(ctx context.Context) (model.MemberPlaybackSettings, error) {
	var settings model.MemberPlaybackSettings
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT record FROM member_playback_settings WHERE id=1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	err = json.Unmarshal([]byte(raw), &settings)
	return settings, err
}
func (s *Store) SaveMemberPlaybackSettings(ctx context.Context, settings model.MemberPlaybackSettings) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveMemberPlaybackSettings(ctx, tx, settings); err != nil {
		return err
	}
	return tx.Commit()
}

func saveMemberPlaybackSettings(ctx context.Context, db *sql.Tx, settings model.MemberPlaybackSettings) error {
	// 用户档案用服务和用户编号定位。仅同步同服的连接地址，保留注册及删除进度。
	if settings.ServerID != "" && settings.EmbyURL != "" {
		for _, query := range []string{
			// 旧静态绑定只记录地址。仅在它与旧设置相符时迁址，禁止将原服务的裸用户编号带到新服务。
			`UPDATE playback_settings SET record=CASE
			 WHEN (SELECT record->>'serverId' FROM member_playback_settings WHERE id=1)=?2
			 THEN json_set(record,'$.config.embyUrl',?1) ELSE json_set(record,'$.config.embyUrl',?1,'$.config.bindings',json('[]')) END
			 WHERE id=1 AND record->>'$.config.embyUrl'=(SELECT record->>'embyUrl' FROM member_playback_settings WHERE id=1 AND record->>'serverId'<>''
			 AND (record->>'serverId'<>?2 OR record->>'embyUrl'<>?1))`,
			`UPDATE member_emby_bindings SET emby_url=?1 WHERE server_id=?2 AND emby_url<>?1`,
			`UPDATE member_playback SET record=json_set(record,'$.embyUrl',?1)
			  WHERE json_extract(record,'$.serverId')=?2 AND json_extract(record,'$.embyUrl') IS NOT ?1`,
			`UPDATE playback_child_creations SET record=json_set(record,'$.embyUrl',?1)
			  WHERE json_extract(record,'$.serverId')=?2 AND json_extract(record,'$.embyUrl') IS NOT ?1`,
			`UPDATE portal_invites SET registration=json_set(registration,'$.embyUrl',?1)
			  WHERE json_extract(NULLIF(registration,''),'$.serverId')=?2 AND json_extract(NULLIF(registration,''),'$.embyUrl') IS NOT ?1`,
			`UPDATE member_deletions SET record=json_set(record,'$.targets',(
				SELECT json_group_array(json(CASE WHEN value->>'serverId'=?2 THEN json_set(value,'$.embyUrl',?1) ELSE value END) ORDER BY key)
				FROM json_each(record,'$.targets')))
			  WHERE EXISTS (SELECT 1 FROM json_each(record,'$.targets') WHERE value->>'serverId'=?2 AND value->>'embyUrl' IS NOT ?1)`,
		} {
			if _, err := db.ExecContext(ctx, query, settings.EmbyURL, settings.ServerID); err != nil {
				return fmt.Errorf("同步 Emby 连接地址: %w", err)
			}
		}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO member_playback_settings(id,record) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record`, string(raw))
	return err
}

// Conservative reference audit before removing an empty personal account.
func (s *Store) MemberAccountReferenced(ctx context.Context, userID, accountID string) (bool, error) {
	var used bool
	err := s.db.QueryRowContext(ctx, `SELECT
EXISTS(SELECT 1 FROM member_playback WHERE user_id<>? AND instr(record,?)>0)
OR EXISTS(SELECT 1 FROM playback_copies WHERE account_id=? OR instr(record,?)>0)
OR EXISTS(SELECT 1 FROM playback_settings WHERE instr(record,?)>0)
OR EXISTS(SELECT 1 FROM share_tasks WHERE instr(record,?)>0 OR instr(request,?)>0)
OR EXISTS(SELECT 1 FROM share_run_cache WHERE instr(record,?)>0)
OR EXISTS(SELECT 1 FROM p115_folder_monitors WHERE account_id=? OR instr(record,?)>0)
OR EXISTS(SELECT 1 FROM follow_settings WHERE account_id=?)
OR EXISTS(SELECT 1 FROM p115_feature_migration WHERE account_id=?)`, userID, accountID, accountID, accountID, accountID, accountID, accountID, accountID, accountID, accountID, accountID, accountID).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("检查个人网盘引用: %w", err)
	}
	return used, nil
}
