package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 89

// Store 由主进程持有，后台任务和 HTTP 请求退出后统一关闭。
type Store struct {
	db          *sql.DB
	embyChanges embyMissingChanges
}

func Open(ctx context.Context, path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("解析数据库路径: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}
	// 预先以仅所有者可读写的权限创建文件；不截断已有数据库。
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("打开数据库文件: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("关闭数据库文件句柄: %w", err)
	}
	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	q := url.Values{}
	// 每个新连接都应用配置，不能只在首个连接上设置 PRAGMA。
	for _, pragma := range []string{"busy_timeout(5000)", "foreign_keys(ON)", "synchronous(FULL)"} {
		q.Add("_pragma", pragma)
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("初始化 SQLite: %w", err)
	}
	// 当前任务写入串行化，单连接减少 NAS 内存占用和写锁竞争。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db}
	if err := s.initialize(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initialize(ctx context.Context) (resultErr error) {
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return fmt.Errorf("启用数据库 WAL: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("数据库未启用 WAL")
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema connection: %w", err)
	}
	defer conn.Close()
	var priorVersion int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&priorVersion); err != nil {
		return err
	}
	if priorVersion >= 39 && priorVersion < 56 {
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
			return err
		}
		defer func() {
			restoreCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.ExecContext(restoreCtx, "PRAGMA foreign_keys=ON"); err != nil && resultErr == nil {
				resultErr = fmt.Errorf("restore schema foreign keys: %w", err)
			}
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始数据库结构迁移: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("读取数据库版本: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("数据库版本 %d 高于程序支持的 %d，请使用较新程序", version, schemaVersion)
	}
	if version == 0 {
		_, err = tx.ExecContext(ctx, `
CREATE TABLE reshare_jobs (
 id TEXT PRIMARY KEY NOT NULL,
 source_url TEXT NOT NULL,
 source_cid TEXT NOT NULL,
 directory_name TEXT NOT NULL,
 directory_id TEXT NOT NULL,
 share_url TEXT NOT NULL,
 status TEXT NOT NULL,
 finished INTEGER NOT NULL CHECK (finished IN (0, 1)),
 last_error TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX reshare_jobs_updated ON reshare_jobs(updated_at DESC, id DESC);
CREATE INDEX reshare_jobs_status_updated ON reshare_jobs(status, updated_at DESC, id DESC);
CREATE TABLE data_migrations (
 name TEXT PRIMARY KEY NOT NULL,
 imported_count INTEGER NOT NULL,
 completed_at TEXT NOT NULL
);
PRAGMA user_version=1;`)
		if err != nil {
			return fmt.Errorf("创建数据库结构: %w", err)
		}
	}
	if version < 2 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE share_tasks (
id TEXT PRIMARY KEY NOT NULL, status TEXT NOT NULL, mode TEXT NOT NULL,
source_url TEXT NOT NULL, share_url TEXT NOT NULL, updated_at TEXT NOT NULL,
next_retry_at TEXT NOT NULL, record TEXT NOT NULL, request TEXT NOT NULL);
CREATE INDEX share_tasks_updated ON share_tasks(updated_at DESC, id DESC);
CREATE INDEX share_tasks_due ON share_tasks(status, next_retry_at);
PRAGMA user_version=2;`); err != nil {
			return fmt.Errorf("迁移分享任务表: %w", err)
		}
	}
	if version < 3 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE emby_state (scope TEXT PRIMARY KEY, active TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'idle', count INTEGER NOT NULL DEFAULT 0, scanned INTEGER NOT NULL DEFAULT 0, synced_at TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', webhook_at TEXT NOT NULL DEFAULT '', webhook_event TEXT NOT NULL DEFAULT '', webhook_error TEXT NOT NULL DEFAULT '');
CREATE TABLE emby_items (scope TEXT NOT NULL, generation TEXT NOT NULL, id TEXT NOT NULL, library_id TEXT NOT NULL, type TEXT NOT NULL, tmdb TEXT NOT NULL, series_id TEXT NOT NULL, parent_id TEXT NOT NULL, record TEXT NOT NULL, PRIMARY KEY(scope,generation,id));
CREATE INDEX emby_tmdb ON emby_items(scope,generation,type,tmdb);
CREATE INDEX emby_series ON emby_items(scope,generation,series_id);
CREATE TABLE emby_events (id INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, item_id TEXT NOT NULL, kind TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, due INTEGER NOT NULL, last_error TEXT NOT NULL DEFAULT '', UNIQUE(scope,item_id));
CREATE INDEX emby_due ON emby_events(scope,due);
PRAGMA user_version=3;`); err != nil {
			return fmt.Errorf("迁移 Emby 索引表: %w", err)
		}
	}
	if version < 4 {
		if err := migrateMediaCache(ctx, tx); err != nil {
			return err
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE p115_accounts (id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL, cookie_enc BLOB NOT NULL, revision INTEGER NOT NULL CHECK(revision > 0), position INTEGER NOT NULL);
CREATE TABLE p115_account_state (id INTEGER PRIMARY KEY CHECK(id=1), active_id TEXT REFERENCES p115_accounts(id) DEFERRABLE INITIALLY DEFERRED, revision INTEGER NOT NULL CHECK(revision > 0));
PRAGMA user_version=5;`); err != nil {
			return fmt.Errorf("迁移 115 账号表: %w", err)
		}
	}
	if version < 6 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE p115_feature_migration (feature TEXT PRIMARY KEY NOT NULL, account_id TEXT NOT NULL);
INSERT INTO p115_feature_migration(feature,account_id) SELECT 'share',active_id FROM p115_account_state WHERE active_id IS NOT NULL;
CREATE TABLE p115_account_state_v6 (id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL CHECK(revision > 0));
INSERT INTO p115_account_state_v6(id,revision) SELECT id,revision FROM p115_account_state;
DROP TABLE p115_account_state;
ALTER TABLE p115_account_state_v6 RENAME TO p115_account_state;
UPDATE p115_accounts SET name='账号 1',revision=revision+1 WHERE id='default' AND name='默认账号';
PRAGMA user_version=6;`); err != nil {
			return fmt.Errorf("迁移 115 功能独立账号选择: %w", err)
		}
	}
	if version < 7 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE telegram_notifications (
 id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL,
 bot_id TEXT NOT NULL, chat_id INTEGER NOT NULL, text TEXT NOT NULL,
 edit_message_id INTEGER NOT NULL DEFAULT 0,
 preview_url TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
 due INTEGER NOT NULL, created_at INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending',
 UNIQUE(task_id,bot_id,chat_id)
);
CREATE INDEX telegram_notifications_due ON telegram_notifications(status,bot_id,chat_id,due);
PRAGMA user_version=7;`); err != nil {
			return fmt.Errorf("迁移 Telegram 生成通知表: %w", err)
		}
	}
	if version < 9 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE follow_requests (
 kind TEXT NOT NULL CHECK(kind IN ('movie','tv')), tmdb_id INTEGER NOT NULL CHECK(tmdb_id>0),
 title TEXT NOT NULL, poster_url TEXT NOT NULL, release_date TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','processing','completed')),
 created_at TEXT NOT NULL, PRIMARY KEY(kind,tmdb_id)
);
CREATE TABLE user_follows (
 user_id TEXT NOT NULL, kind TEXT NOT NULL, tmdb_id INTEGER NOT NULL,
 active INTEGER NOT NULL CHECK(active IN (0,1)), subscribed_at TEXT NOT NULL,
 PRIMARY KEY(user_id,kind,tmdb_id),
 FOREIGN KEY(kind,tmdb_id) REFERENCES follow_requests(kind,tmdb_id)
);
CREATE INDEX user_follows_list ON user_follows(user_id,active,subscribed_at DESC,kind,tmdb_id);
CREATE INDEX user_follows_request ON user_follows(kind,tmdb_id,active);
PRAGMA user_version=9;`); err != nil {
			return fmt.Errorf("迁移追更订阅表: %w", err)
		}
	}
	if version < 10 {
		if _, err := tx.ExecContext(ctx, `
ALTER TABLE follow_requests ADD COLUMN note TEXT NOT NULL DEFAULT '';
ALTER TABLE follow_requests ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE follow_requests ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE follow_requests ADD COLUMN cycle INTEGER NOT NULL DEFAULT 0;
UPDATE follow_requests SET updated_at=created_at;
CREATE TABLE follow_settings(id INTEGER PRIMARY KEY CHECK(id=1),base_url TEXT NOT NULL DEFAULT '');
INSERT INTO follow_settings(id) VALUES(1);
PRAGMA user_version=10;`); err != nil {
			return fmt.Errorf("迁移追更管理与通知配置: %w", err)
		}
	}
	if version < 11 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE follow_checks (
 kind TEXT NOT NULL, tmdb_id INTEGER NOT NULL,
 state TEXT NOT NULL DEFAULT 'unknown', aired INTEGER NOT NULL DEFAULT 0, owned INTEGER NOT NULL DEFAULT 0,
 checked_at INTEGER NOT NULL DEFAULT 0, due INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 1,
 error TEXT NOT NULL DEFAULT '', PRIMARY KEY(kind,tmdb_id),
 FOREIGN KEY(kind,tmdb_id) REFERENCES follow_requests(kind,tmdb_id) ON DELETE CASCADE
);
INSERT INTO follow_checks(kind,tmdb_id) SELECT kind,tmdb_id FROM follow_requests;
UPDATE follow_checks SET due=9223372036854775807 WHERE NOT EXISTS(SELECT 1 FROM user_follows f WHERE f.kind=follow_checks.kind AND f.tmdb_id=follow_checks.tmdb_id AND f.active=1);
CREATE INDEX follow_checks_due ON follow_checks(due);
CREATE TABLE website_notifications (
 id INTEGER PRIMARY KEY AUTOINCREMENT, user_id TEXT NOT NULL, kind TEXT NOT NULL, tmdb_id INTEGER NOT NULL,
 title TEXT NOT NULL, message TEXT NOT NULL, created_at INTEGER NOT NULL, read_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX website_notifications_list ON website_notifications(user_id,id DESC);
CREATE INDEX website_notifications_unread ON website_notifications(user_id,id) WHERE read_at=0;
PRAGMA user_version=11;`); err != nil {
			return fmt.Errorf("迁移追更入库检查与站内通知: %w", err)
		}
	}
	if version < 12 {
		if _, err := tx.ExecContext(ctx, `
ALTER TABLE follow_settings ADD COLUMN auto_enabled INTEGER NOT NULL DEFAULT 0 CHECK(auto_enabled IN (0,1));
ALTER TABLE follow_settings ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
CREATE TABLE follow_bot_jobs (
 kind TEXT NOT NULL, tmdb_id INTEGER NOT NULL, cycle INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'queued', attempts INTEGER NOT NULL DEFAULT 0,
 due INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 PRIMARY KEY(kind,tmdb_id,cycle),
 FOREIGN KEY(kind,tmdb_id) REFERENCES follow_requests(kind,tmdb_id) ON DELETE CASCADE
);
CREATE INDEX follow_bot_jobs_due ON follow_bot_jobs(status,due,created_at);
PRAGMA user_version=12;`); err != nil {
			return fmt.Errorf("迁移追更自动搜索队列: %w", err)
		}
	}
	if version < 13 {
		if _, err := tx.ExecContext(ctx, `
UPDATE follow_bot_jobs SET status='checking',due=0,last_error='' WHERE status='queued' AND attempts=0;
PRAGMA user_version=13;`); err != nil {
			return fmt.Errorf("迁移追更搜索前入库检查: %w", err)
		}
	}
	if version < 14 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS share_run_cache (
 fingerprint TEXT PRIMARY KEY NOT NULL,
 record TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
PRAGMA user_version=14;`); err != nil {
			return fmt.Errorf("迁移分享快照复用缓存: %w", err)
		}
	}
	if version < 15 {
		rows, err := tx.QueryContext(ctx, "PRAGMA table_info(follow_requests)")
		if err != nil {
			return fmt.Errorf("读取追更表结构: %w", err)
		}
		hasSearchClosed := false
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取追更表字段: %w", err)
			}
			hasSearchClosed = hasSearchClosed || name == "search_closed"
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("遍历追更表字段: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("关闭追更表结构查询: %w", err)
		}
		if !hasSearchClosed {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE follow_requests ADD COLUMN search_closed INTEGER NOT NULL DEFAULT 0 CHECK(search_closed IN (0,1))`); err != nil {
				return fmt.Errorf("增加追更关闭状态: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=15`); err != nil {
			return fmt.Errorf("迁移追更关闭状态: %w", err)
		}
	}
	if version < 16 {
		rows, err := tx.QueryContext(ctx, "PRAGMA table_info(follow_settings)")
		if err != nil {
			return fmt.Errorf("读取追更设置表结构: %w", err)
		}
		columns := make(map[string]bool)
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取追更设置字段: %w", err)
			}
			columns[name] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("遍历追更设置字段: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("关闭追更设置表结构查询: %w", err)
		}
		if !columns["telegram_enabled"] {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE follow_settings ADD COLUMN telegram_enabled INTEGER NOT NULL DEFAULT 0 CHECK(telegram_enabled IN (0,1))"); err != nil {
				return fmt.Errorf("增加追更 Telegram 开关: %w", err)
			}
		}
		if !columns["telegram_bot_id"] {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE follow_settings ADD COLUMN telegram_bot_id TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("增加追更 Telegram Bot 绑定: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=16"); err != nil {
			return fmt.Errorf("保存追更 Telegram Bot 迁移版本: %w", err)
		}
	}
	if version < 17 {
		if err := migrateMediaUpdates(ctx, tx); err != nil {
			return err
		}
	}
	if version < 18 {
		if err := migrateEmbySyncCheckpoints(ctx, tx); err != nil {
			return err
		}
	}
	if version < 19 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS p115_folder_monitors (
 id TEXT PRIMARY KEY NOT NULL,
 account_id TEXT NOT NULL,
 status TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 record TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS p115_folder_monitors_status ON p115_folder_monitors(status,updated_at);
PRAGMA user_version=19;`); err != nil {
			return fmt.Errorf("迁移 115 目录监控: %w", err)
		}
	}
	if version < 20 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('p115_accounts') WHERE name='playback_parent_cid'`).Scan(&exists); err != nil {
			return fmt.Errorf("检查账号播放目录字段: %w", err)
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE p115_accounts ADD COLUMN playback_parent_cid TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("迁移账号播放目录: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=20;`); err != nil {
			return fmt.Errorf("迁移账号播放目录: %w", err)
		}
	}
	if version < 21 {
		for _, column := range []struct{ name, definition string }{
			{"is_primary", "INTEGER NOT NULL DEFAULT 0 CHECK(is_primary IN (0,1))"},
			{"uid", "TEXT NOT NULL DEFAULT ''"},
		} {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('p115_accounts') WHERE name=?`, column.name).Scan(&exists); err != nil {
				return fmt.Errorf("检查账号角色字段: %w", err)
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE p115_accounts ADD COLUMN "+column.name+" "+column.definition); err != nil {
					return fmt.Errorf("创建账号角色字段: %w", err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS p115_single_primary ON p115_accounts(is_primary) WHERE is_primary=1; PRAGMA user_version=21;`); err != nil {
			return fmt.Errorf("保存主账号结构: %w", err)
		}
	}
	if version < 22 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS playback_materials (id TEXT PRIMARY KEY, sha1 TEXT NOT NULL, size INTEGER NOT NULL CHECK(size>0), record TEXT NOT NULL, UNIQUE(sha1,size));
CREATE INDEX IF NOT EXISTS playback_material_sha1 ON playback_materials(sha1);
CREATE TABLE IF NOT EXISTS playback_origins (origin TEXT NOT NULL, material_id TEXT NOT NULL REFERENCES playback_materials(id) ON DELETE CASCADE, PRIMARY KEY(origin,material_id));
CREATE TABLE IF NOT EXISTS playback_ranges (material_id TEXT NOT NULL REFERENCES playback_materials(id) ON DELETE CASCADE, start INTEGER NOT NULL, end INTEGER NOT NULL, record TEXT NOT NULL, PRIMARY KEY(material_id,start,end));
CREATE TABLE IF NOT EXISTS playback_copies (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, sha1 TEXT NOT NULL, source_key TEXT NOT NULL, record TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS playback_copy_account_hash ON playback_copies(account_id,sha1);
CREATE INDEX IF NOT EXISTS playback_copy_hash ON playback_copies(sha1);
CREATE INDEX IF NOT EXISTS playback_copy_source ON playback_copies(source_key);
CREATE TABLE IF NOT EXISTS playback_settings (id INTEGER PRIMARY KEY CHECK(id=1), record TEXT NOT NULL);
PRAGMA user_version=22;`); err != nil {
			return fmt.Errorf("创建播放秒传资料库: %w", err)
		}
	}
	if version < 26 {
		for _, column := range []struct{ name, definition string }{{"ownership", "TEXT NOT NULL DEFAULT 'admin'"}, {"owner_user_id", "TEXT NOT NULL DEFAULT ''"}} {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('p115_accounts') WHERE name=?`, column.name).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE p115_accounts ADD COLUMN "+column.name+" "+column.definition); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=26;`); err != nil {
			return err
		}
	}
	// User identity schema is fresh: no website-account migration or linking.
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS emby_profiles(id TEXT PRIMARY KEY,server_id TEXT NOT NULL,emby_id TEXT NOT NULL,username TEXT NOT NULL,token_version INTEGER NOT NULL DEFAULT 1,created_at TEXT NOT NULL,UNIQUE(server_id,emby_id));
CREATE TABLE IF NOT EXISTS member_playback(user_id TEXT PRIMARY KEY REFERENCES emby_profiles(id),record TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS member_emby_identity ON member_playback(json_extract(record,'$.serverId'),json_extract(record,'$.embyId'));
DROP INDEX IF EXISTS member_pool_assignment;
CREATE TABLE IF NOT EXISTS member_playback_settings(id INTEGER PRIMARY KEY CHECK(id=1),record TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS playback_pool(id INTEGER PRIMARY KEY CHECK(id=1),record TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS playback_child_creations(id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES emby_profiles(id), record TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS playback_child_owner ON playback_child_creations(owner_id);
CREATE TABLE IF NOT EXISTS portal_invites(id TEXT PRIMARY KEY,code_hash TEXT NOT NULL UNIQUE,created_by TEXT NOT NULL,note TEXT NOT NULL,created_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,revoked_at INTEGER NOT NULL DEFAULT 0,used_at INTEGER NOT NULL DEFAULT 0,used_by TEXT NOT NULL DEFAULT '',playback_source TEXT NOT NULL CHECK(playback_source IN ('personal','assigned')),registration TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS portal_invites_created ON portal_invites(created_at DESC,id);
PRAGMA user_version=30;`); err != nil {
		return fmt.Errorf("创建 Emby 个人中心配置: %w", err)
	}
	if version < 31 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('p115_accounts') WHERE name='login_client'`).Scan(&exists); err != nil {
			return fmt.Errorf("检查登录客户端字段: %w", err)
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE p115_accounts ADD COLUMN login_client TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("创建登录客户端字段: %w", err)
			}
		}
	}
	if version < 32 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('p115_accounts') WHERE name='summary'`).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE p115_accounts ADD COLUMN summary TEXT NOT NULL DEFAULT '{}'`); err != nil {
				return fmt.Errorf("创建账号资料字段: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS user_playback_leases(id INTEGER PRIMARY KEY CHECK(id=1),record TEXT NOT NULL); CREATE TABLE IF NOT EXISTS member_deletions(id TEXT PRIMARY KEY, record TEXT NOT NULL); PRAGMA user_version=35;`); err != nil {
		return err
	}
	// Also repair the lookup index for databases created by an earlier v22 build.
	if version < 36 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('reshare_jobs') WHERE name='stats'`).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE reshare_jobs ADD COLUMN stats TEXT NOT NULL DEFAULT 'null'`); err != nil {
				return fmt.Errorf("创建转存任务统计字段: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS tv_numbering(tmdb_id INTEGER PRIMARY KEY CHECK(tmdb_id>0),revision INTEGER NOT NULL,group_id TEXT NOT NULL,name TEXT NOT NULL,type INTEGER NOT NULL,saved_at INTEGER NOT NULL,snapshot BLOB NOT NULL); PRAGMA user_version=37`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS playback_origin_material ON playback_origins(material_id)`); err != nil {
		return fmt.Errorf("创建播放来源反向索引: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS emby_missing_exclusions (
 id TEXT PRIMARY KEY, service TEXT NOT NULL, series_id TEXT NOT NULL, tmdb TEXT NOT NULL,
 title TEXT NOT NULL, library_id TEXT NOT NULL, episode_count INTEGER NOT NULL,
 excluded_at TEXT NOT NULL, UNIQUE(service,series_id,tmdb)
); PRAGMA user_version=38;`); err != nil {
		return fmt.Errorf("创建缺集检测排除记录: %w", err)
	}
	if version < 56 {
		if err := resetDevelopmentAnime(ctx, tx, version >= 51); err != nil {
			return fmt.Errorf("重建动漫订阅测试存储: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, animeLifecycleSchema); err != nil {
		return fmt.Errorf("create anime lifecycle storage: %w", err)
	}
	if _, err := tx.ExecContext(ctx, animeProgressSchema); err != nil {
		return fmt.Errorf("create anime source progress storage: %w", err)
	}
	if version < 59 {
		if _, err := tx.ExecContext(ctx, `UPDATE anime_source_progress SET generation=generation+1 WHERE generation=computed_generation`); err != nil {
			return fmt.Errorf("invalidate anime progress ranges: %w", err)
		}
	}
	if version < 60 {
		if err := removeAnimeFirstEpisode(ctx, tx); err != nil {
			return fmt.Errorf("remove anime first-episode configuration: %w", err)
		}
	}
	if version < 61 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS naming_templates (
 kind TEXT PRIMARY KEY CHECK(kind IN ('movie','tv')),
 revision INTEGER NOT NULL CHECK(revision>0),
 template_json TEXT NOT NULL
);`); err != nil {
			return fmt.Errorf("创建命名模板存储: %w", err)
		}
	}
	if err := initializeMediaOrganizeSchema(ctx, tx, version); err != nil {
		return fmt.Errorf("创建整理记录存储: %w", err)
	}
	if version < 66 {
		// 动漫计划使用严格解码，删除重复字段时同步精简已保存的计划，保留其余恢复证据。
		if _, err := tx.ExecContext(ctx, `UPDATE anime_drive_operations SET request_json=json_set(request_json,'$.files',json((SELECT json_group_array(json_remove(value,'$.originalName')) FROM json_each(request_json,'$.files')))) WHERE kind='organize' AND EXISTS(SELECT 1 FROM json_each(request_json,'$.files') WHERE json_type(value,'$.originalName') IS NOT NULL)`); err != nil {
			return fmt.Errorf("精简动漫整理计划字段: %w", err)
		}
	}
	if err := initializeDriveSTRMSchema(ctx, tx, version); err != nil {
		return fmt.Errorf("创建目录 STRM 存储: %w", err)
	}
	if version < 65 {
		if err := simplifyAnimeAccountBindings(ctx, tx); err != nil {
			return fmt.Errorf("simplify anime account ownership: %w", err)
		}
	}
	if err := initializeAnimeNotificationSchema(ctx, tx); err != nil {
		return err
	}
	if version < 67 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS detail_search_settings(id INTEGER PRIMARY KEY CHECK(id=1),order_json TEXT NOT NULL)`); err != nil {
			return fmt.Errorf("创建详情页搜索设置存储: %w", err)
		}
	}
	if version < 68 {
		if _, err := tx.ExecContext(ctx, embyDeepDeleteSchema); err != nil {
			return fmt.Errorf("创建 Emby 删除联动存储: %w", err)
		}
	}
	if version < 70 {
		if _, err := tx.ExecContext(ctx, embyDeletionIndexesSchema); err != nil {
			return fmt.Errorf("创建 Emby 层级删除索引: %w", err)
		}
	}
	if version < 71 {
		for _, column := range []struct{ name, definition string }{
			{"sync_retry_count", "INTEGER NOT NULL DEFAULT 0"},
			{"sync_retry_at", "TEXT NOT NULL DEFAULT ''"},
		} {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('emby_state') WHERE name=?`, column.name).Scan(&exists); err != nil {
				return fmt.Errorf("检查 Emby 同步重试字段 %s: %w", column.name, err)
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE emby_state ADD COLUMN "+column.name+" "+column.definition); err != nil {
					return fmt.Errorf("创建 Emby 同步重试字段 %s: %w", column.name, err)
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx, ed2kSTRMSchema); err != nil {
		return fmt.Errorf("创建 ED2K STRM 存储: %w", err)
	}
	if version < 73 {
		// 输出目录从资源资料拆为独立配置，既有 STRM 文件不移动、不重新生成。
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ed2k_strm_targets(id,record)
SELECT 'default',json_object('id','default','name','默认目录','outputDir',json_extract(record,'$.outputDir'))
FROM ed2k_strm_settings WHERE json_extract(record,'$.outputDir') IS NOT NULL AND json_extract(record,'$.outputDir')!='';
UPDATE ed2k_strm_settings SET record=json_remove(record,'$.outputDir');
UPDATE ed2k_strm_resources SET record=json_remove(record,'$.settings','$.resource.strmPath');`); err != nil {
			return fmt.Errorf("拆分 ED2K 输出目录: %w", err)
		}
	}
	if version < 74 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS emby_proxy_config(id INTEGER PRIMARY KEY CHECK(id=1),record TEXT NOT NULL)`); err != nil {
			return fmt.Errorf("创建 Emby 反代配置存储: %w", err)
		}
	}
	if version < 75 {
		if _, err := tx.ExecContext(ctx, mediaQualityPolicySchema); err != nil {
			return fmt.Errorf("创建媒体评分配置存储: %w", err)
		}
	}
	if version < 77 {
		if err := migrateED2KShareSchema(ctx, tx); err != nil {
			return fmt.Errorf("迁移 ED2K 分享批次存储: %w", err)
		}
	}
	if version < 79 {
		if _, err := tx.ExecContext(ctx, episodeFillSchema); err != nil {
			return fmt.Errorf("创建剧集补集存储: %w", err)
		}
	}
	if version < 80 {
		if _, err := tx.ExecContext(ctx, ed2kRelaySchema); err != nil {
			return fmt.Errorf("创建 ED2K 中转任务表: %w", err)
		}
	}
	if version < 81 {
		for _, column := range []string{"created_at", "updated_at"} {
			var exists int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('ed2k_relay_jobs') WHERE name=?", column).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE ed2k_relay_jobs ADD COLUMN "+column+" INTEGER NOT NULL DEFAULT 0"); err != nil {
					return fmt.Errorf("迁移中转时间戳: %w", err)
				}
			}
		}
	}
	if version < 82 {
		for _, column := range []string{"initial_policy", "expected_sha1"} {
			var exists int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('ed2k_relay_jobs') WHERE name=?", column).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE ed2k_relay_jobs ADD COLUMN "+column+" TEXT NOT NULL DEFAULT ''"); err != nil {
					return fmt.Errorf("迁移中转策略与内容约束: %w", err)
				}
			}
		}
	}
	if version < 83 {
		if _, err := tx.ExecContext(ctx, ed2kRelayDirsSchema); err != nil {
			return fmt.Errorf("创建 ED2K 中转共享目录表: %w", err)
		}
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('ed2k_relay_jobs') WHERE name='temp_dir_group_id'").Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE ed2k_relay_jobs ADD COLUMN temp_dir_group_id TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("迁移中转共享目录关联列: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS ed2k_relay_group ON ed2k_relay_jobs(temp_dir_group_id)"); err != nil {
			return fmt.Errorf("创建中转共享目录索引: %w", err)
		}
	}
	if version < 84 {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('telegram_notifications') WHERE name='edit_message_id'").Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE telegram_notifications ADD COLUMN edit_message_id INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("迁移 Telegram 回执消息编号: %w", err)
			}
		}
	}
	if version < 85 {
		// 仅保留归档身份摘要和失效代次，防止旧令牌复活及子账号被重新发现为普通用户。
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS member_archive_guards(
			user_id TEXT PRIMARY KEY, token_version INTEGER NOT NULL, blocked INTEGER NOT NULL,
			source TEXT NOT NULL DEFAULT '', paused INTEGER NOT NULL DEFAULT 0, suspended INTEGER NOT NULL DEFAULT 0)`); err != nil {
			return fmt.Errorf("创建 Emby 归档身份保护表: %w", err)
		}
	}
	if version < 86 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS member_emby_bindings (
 server_id TEXT NOT NULL,
 emby_user_id TEXT NOT NULL,
 member_id TEXT NOT NULL,
 emby_url TEXT NOT NULL DEFAULT '',
 emby_name TEXT NOT NULL DEFAULT '',
 login_allowed INTEGER NOT NULL DEFAULT 0 CHECK(login_allowed IN (0,1)),
 created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL,
 PRIMARY KEY(server_id,emby_user_id)
);
CREATE INDEX IF NOT EXISTS member_emby_bindings_member ON member_emby_bindings(member_id);`); err != nil {
			return err
		}
	}
	if version < 87 {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS emby_secondary_servers (
 id TEXT PRIMARY KEY, server_id TEXT NOT NULL UNIQUE, record TEXT NOT NULL, secret BLOB NOT NULL, updated_at INTEGER NOT NULL)`); err != nil {
			return err
		}
	}
	if version < 88 {
		// 兼容早期 v85 仅建了 3 列的 member_archive_guards 表，幂等补齐历史限制列。
		for _, column := range []struct{ name, definition string }{
			{"source", "TEXT NOT NULL DEFAULT ''"},
			{"paused", "INTEGER NOT NULL DEFAULT 0"},
			{"suspended", "INTEGER NOT NULL DEFAULT 0"},
		} {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('member_archive_guards') WHERE name=?`, column.name).Scan(&exists); err != nil {
				return fmt.Errorf("检查 Emby 归档保护表列 %s: %w", column.name, err)
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE member_archive_guards ADD COLUMN "+column.name+" "+column.definition); err != nil {
					return fmt.Errorf("补充 Emby 归档保护表列 %s: %w", column.name, err)
				}
			}
		}
	}
	if version < 89 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('member_emby_bindings') WHERE name='note'`).Scan(&exists); err != nil {
			return fmt.Errorf("检查关联账号备注列: %w", err)
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE member_emby_bindings ADD COLUMN note TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("补充关联账号备注列: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", schemaVersion)); err != nil {
		return fmt.Errorf("保存数据库结构版本: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交数据库结构迁移: %w", err)
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }
