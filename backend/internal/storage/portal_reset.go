package storage

import (
	"context"
	"fmt"
)

// ResetPortal 仅用于停服备份后的测试环境重置。清除关联、播放租约和用户分配，
// 保留副 Emby 连接配置、设备策略、管理员池配置、健康状态与代次。归档拒绝记录不能随重置丢失，
// 否则已撤销的子账号重新出现时可能取得主网盘权限。
func (s *Store) ResetPortal(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		`DELETE FROM playback_copies WHERE account_id IN (SELECT id FROM p115_accounts WHERE ownership='member' OR owner_user_id<>'')`,
		`DELETE FROM p115_accounts WHERE ownership='member' OR owner_user_id<>''`,
		`UPDATE p115_account_state SET revision=revision+1`,
		`DELETE FROM playback_settings`,
		`DELETE FROM member_emby_bindings`,
		`UPDATE user_playback_leases SET record=json_set(record,'$.leases',json('{}'),'$.stopped',json('{}'))`,
		`UPDATE playback_pool SET record=json_set(record,'$.leases',json('{}'),'$.assignments',json('{}'))`,
		`INSERT INTO member_archive_guards(user_id,token_version,blocked)
 SELECT p.id,p.token_version+1,COALESCE(m.record->>'playbackOnly',0)
 FROM emby_profiles p LEFT JOIN member_playback m ON m.user_id=p.id WHERE true
 ON CONFLICT(user_id) DO UPDATE SET token_version=max(token_version,excluded.token_version),blocked=max(blocked,excluded.blocked)`,
		`DELETE FROM user_follows`,
		`DELETE FROM website_notifications`,
		`DROP TABLE IF EXISTS member_playback`,
		`DROP TABLE IF EXISTS member_deletions`,
		`DROP TABLE IF EXISTS playback_child_creations`,
		`DROP TABLE IF EXISTS website_user_cleanup`,
		`DROP TABLE IF EXISTS website_invites`,
		`DROP TABLE IF EXISTS website_users`,
		`DROP TABLE IF EXISTS portal_invites`,
		`DROP TABLE IF EXISTS emby_profiles`,
	} {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("重置个人中心测试数据: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.initialize(ctx)
}
