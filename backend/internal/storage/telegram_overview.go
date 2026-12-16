package storage

import "context"

// 只读本地最近检查结果，不查询 Emby、TMDB 或订阅用户资料。
type FollowAttention struct {
	Title, Kind, Status string
	Aired, Owned        int
	CheckedAt           int64
	Failed              bool
}

func (s *Store) FollowAttention(ctx context.Context) ([]FollowAttention, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.title,r.kind,`+effectiveFollowStatus+` AS effective,
 COALESCE(c.aired,0),COALESCE(c.owned,0),COALESCE(c.checked_at,0),COALESCE(c.error,'')<>''
 FROM follow_requests r`+followCheckJoin+`
 WHERE EXISTS (SELECT 1 FROM user_follows f WHERE f.active=1 AND f.kind=r.kind AND f.tmdb_id=r.tmdb_id)
 AND r.search_closed=0 AND r.status<>'completed'
 ORDER BY (COALESCE(c.error,'')<>'') DESC,(c.aired>c.owned) DESC,(effective='pending') DESC,r.updated_at DESC,r.tmdb_id LIMIT 8`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]FollowAttention, 0, 8)
	for rows.Next() {
		var item FollowAttention
		if err := rows.Scan(&item.Title, &item.Kind, &item.Status, &item.Aired, &item.Owned, &item.CheckedAt, &item.Failed); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type AnimeAttention struct {
	Title, Download, File, Organization, Block string
	Episode                                    int
}

// 不加载下载源、账号、文件路径或完整任务快照，只取最近仍需关注的最新尝试。
func (s *Store) AnimeAttention(ctx context.Context) (total, enabled int, items []AnimeAttention, err error) {
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE status='enabled') FROM anime_subscriptions WHERE status<>'removed'`).Scan(&total, &enabled); err != nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.title,j.download_state,j.file_state,
 COALESCE(json_extract(op.result_json,'$.state'),CASE WHEN json_extract(j.snapshot_json,'$.organization') IS NOT NULL THEN 'pending' ELSE '' END),
 COALESCE(NULLIF(j.block_code,''),json_extract(op.result_json,'$.code'),''),
 COALESCE(json_extract(j.snapshot_json,'$.release.parse.episode'),0)
 FROM anime_download_jobs j
 JOIN anime_subscriptions sub ON sub.id=json_extract(j.snapshot_json,'$.source.subscriptionId') AND sub.status<>'removed'
 JOIN anime_entries e ON e.id=sub.entry_id
 LEFT JOIN anime_drive_operations op ON op.download_job_id=j.id AND op.kind='organize'
 WHERE j.workflow_state='active' AND j.download_state<>'cancelled'
 AND NOT EXISTS(SELECT 1 FROM anime_download_jobs newer WHERE newer.claim_id=j.claim_id AND newer.attempt>j.attempt)
 ORDER BY j.updated_at DESC,j.id LIMIT 8`)
	if err != nil {
		return
	}
	defer rows.Close()
	items = make([]AnimeAttention, 0, 8)
	for rows.Next() {
		var item AnimeAttention
		if err = rows.Scan(&item.Title, &item.Download, &item.File, &item.Organization, &item.Block, &item.Episode); err != nil {
			return
		}
		items = append(items, item)
	}
	return total, enabled, items, rows.Err()
}
