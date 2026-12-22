package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"strm115/backend/internal/model"
)

// 盘点只读取归属、连接地址和状态，不读取账号密文、邀请码或注册策略。
type ForeignServerRecord struct {
	ServerID, URL, Kind, ID, EmbyID string
	Child, Incomplete               bool
}

// 新增副服与跨服归档共用原始盘点，新增时不能先按副服名单过滤。
const memberServerInventory = `
WITH inventory(server,url,kind,id,emby,child,incomplete) AS (
 SELECT server_id,emby_url,'binding',member_id,emby_user_id,0,0 FROM member_emby_bindings
 UNION ALL
 SELECT p.server_id,m.record->>'embyUrl','member',p.id,p.emby_id,m.record->>'playbackOnly',0
 FROM emby_profiles p LEFT JOIN member_playback m ON m.user_id=p.id
 UNION ALL
 SELECT p.server_id,NULL,'drive',a.id,'',0,0 FROM p115_accounts a JOIN emby_profiles p ON p.id=a.owner_user_id
 WHERE a.ownership='member' AND a.is_primary=0
 UNION ALL
 SELECT record->>'serverId',record->>'embyUrl','creation',id,record->>'embyId',0,NOT COALESCE(record->>'completed',0)
 FROM playback_child_creations
 UNION ALL
 SELECT COALESCE(NULLIF(i.registration,'')->>'serverId',p.server_id),NULLIF(i.registration,'')->>'embyUrl',
 'invite',i.id,NULLIF(i.registration,'')->>'embyId',0,i.used_at=0
 FROM portal_invites i LEFT JOIN emby_profiles p ON p.id=i.used_by
 UNION ALL
 SELECT t.value->>'serverId',t.value->>'embyUrl','deletion',d.id,t.value->>'embyId',0,0
 FROM member_deletions d,json_each(d.record,'$.targets') t
)`

// 关联账号必须属于仍在使用的服务，且提供播放来源的成员必须仍在当前主服。
// 同一条件同时用于预览和删除，也能清理旧版本遗留的无主关联。
const foreignBindings = `SELECT server_id,emby_user_id FROM member_emby_bindings b
 WHERE (b.server_id<>?1 AND b.server_id NOT IN (SELECT server_id FROM emby_secondary_servers))
 OR NOT EXISTS (SELECT 1 FROM emby_profiles p JOIN member_playback m ON m.user_id=p.id
                WHERE p.id=b.member_id AND p.server_id=?1)`

func (s *Store) ForeignServerRecords(ctx context.Context, current string) ([]ForeignServerRecord, error) {
	if current == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, memberServerInventory+`
SELECT server,COALESCE(url,''),kind,id,COALESCE(emby,''),COALESCE(child,0),incomplete
FROM inventory
 WHERE (kind='binding' AND (server,emby) IN (`+foreignBindings+`))
 OR (kind<>'binding' AND server<>'' AND server<>?1 AND server NOT IN (SELECT server_id FROM emby_secondary_servers))
 ORDER BY server,kind,id`, current)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ForeignServerRecord
	for rows.Next() {
		var v ForeignServerRecord
		if err := rows.Scan(&v.ServerID, &v.URL, &v.Kind, &v.ID, &v.EmbyID, &v.Child, &v.Incomplete); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ArchivedMemberBlocks(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id FROM member_archive_guards WHERE blocked=1`)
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

// 旧服务重新接入时，普通用户仍能登录浏览，但不能因清理凭据而获得默认主网盘权限。
func (s *Store) RestoreMemberRestrictions(ctx context.Context, r *model.MemberPlayback) error {
	err := s.db.QueryRowContext(ctx, `SELECT source,paused,suspended FROM member_archive_guards WHERE user_id=? AND blocked=0`, r.UserID).Scan(&r.Source, &r.ProxyPlaybackDisabled, &r.Suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err == nil {
		r.AllowPersonalSwitch = true
	}
	return err
}

type ForeignServerArchive struct {
	Settings        model.MemberPlaybackSettings
	Users           model.UserPlaybackDocument
	Pool            model.PlaybackPoolDocument
	Blocked         map[string]bool
	AccountRevision uint64
	Drives          int
	CacheSettings   string
}

// 归档只操作本地行。先按旧档案确定归属，最后才删除档案，所有关联和账号代次一起提交。
func (s *Store) ArchiveForeignServers(ctx context.Context, a ForeignServerArchive) error {
	current := a.Settings.ServerID
	if current == "" || a.Settings.EmbyURL == "" {
		return errors.New("当前 Emby 服务未验证")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const profiles = `SELECT id FROM emby_profiles WHERE server_id<>'' AND server_id<>?1 AND server_id NOT IN (SELECT server_id FROM emby_secondary_servers)`
	const drives = `ownership='member' AND is_primary=0 AND owner_user_id IN (` + profiles + `)`
	if _, err = tx.ExecContext(ctx, `DELETE FROM playback_copies WHERE account_id IN (SELECT id FROM p115_accounts WHERE `+drives+`)`, current); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM p115_accounts WHERE `+drives, current)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(a.Drives) {
		return ErrAccountRevision
	}
	if a.Drives > 0 {
		result, err = tx.ExecContext(ctx, `UPDATE p115_account_state SET revision=revision+1 WHERE id=1 AND revision=?`, a.AccountRevision)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrAccountRevision
		}
	}
	if a.CacheSettings != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE playback_settings SET record=? WHERE id=1`, a.CacheSettings); err != nil {
			return err
		}
	}
	for _, query := range []string{
		// 发现用户时先保存档案。若在保存成员前中断，再次归档只能推进令牌代次，不能抹除旧限制。
		`INSERT INTO member_archive_guards(user_id,token_version,blocked,source,paused,suspended)
		 SELECT p.id,p.token_version+1,0,COALESCE(m.record->>'source',g.source,''),
		        COALESCE(m.record->>'proxyPlaybackDisabled',g.paused,0),COALESCE(m.record->>'suspended',g.suspended,0)
		 FROM emby_profiles p LEFT JOIN member_playback m ON p.id=m.user_id
		 LEFT JOIN member_archive_guards g ON g.user_id=p.id AND m.user_id IS NULL
		 WHERE p.id IN (` + profiles + `)
		 ON CONFLICT(user_id) DO UPDATE SET token_version=max(token_version,excluded.token_version),
		   source=excluded.source,paused=excluded.paused,suspended=excluded.suspended`,
		`UPDATE portal_invites SET registration='',used_by='',revoked_at=CASE WHEN revoked_at=0 THEN unixepoch() ELSE revoked_at END
		 WHERE used_by IN (` + profiles + `) OR NULLIF(registration,'')->>'serverId' NOT IN (SELECT '' UNION SELECT ?1 UNION SELECT server_id FROM emby_secondary_servers)`,
		`DELETE FROM playback_child_creations WHERE owner_id IN (` + profiles + `) OR record->>'serverId' NOT IN (SELECT '' UNION SELECT ?1 UNION SELECT server_id FROM emby_secondary_servers)`,
		`DELETE FROM member_deletions WHERE EXISTS (SELECT 1 FROM json_each(record,'$.targets') WHERE value->>'serverId' NOT IN (SELECT '' UNION SELECT ?1 UNION SELECT server_id FROM emby_secondary_servers))
		 AND NOT EXISTS (SELECT 1 FROM json_each(record,'$.targets') WHERE value->>'serverId' IN (SELECT ?1 UNION SELECT server_id FROM emby_secondary_servers))`,
		`DELETE FROM member_emby_bindings WHERE (server_id,emby_user_id) IN (` + foreignBindings + `)`,
		`DELETE FROM member_playback WHERE user_id IN (` + profiles + `)`,
		`DELETE FROM user_follows WHERE user_id IN (` + profiles + `)`,
		`DELETE FROM website_notifications WHERE user_id IN (` + profiles + `)`,
		`DELETE FROM emby_profiles WHERE id IN (` + profiles + `)`,
	} {
		if _, err := tx.ExecContext(ctx, query, current); err != nil {
			return fmt.Errorf("归档旧 Emby 关联: %w", err)
		}
	}
	for id := range a.Blocked {
		if _, err := tx.ExecContext(ctx, `INSERT INTO member_archive_guards(user_id,token_version,blocked) VALUES(?,1,1)
		 ON CONFLICT(user_id) DO UPDATE SET blocked=1`, id); err != nil {
			return err
		}
	}
	users, err := json.Marshal(a.Users)
	if err != nil {
		return err
	}
	pool, err := json.Marshal(a.Pool)
	if err != nil {
		return err
	}
	if err := savePlaybackDocuments(ctx, tx, users, pool); err != nil {
		return err
	}
	if err := saveMemberPlaybackSettings(ctx, tx, a.Settings); err != nil {
		return err
	}
	return tx.Commit()
}
