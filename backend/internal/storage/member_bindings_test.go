package storage

import (
	"context"
	"strm115/backend/internal/model"
	"testing"
)

func TestMemberEmbyBindingV86(t *testing.T) {
	ctx := context.Background()
	s, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	profile := model.PortalUser{ServerID: "server", EmbyID: "alt", ID: "local", Username: "alt"}
	must(s.SaveEmbyProfile(ctx, profile))
	must(s.SaveEmbyProfile(ctx, model.PortalUser{ID: "main", ServerID: "server", EmbyID: "owner"}))
	must(s.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: "main", ServerID: "server", EmbyID: "owner"}))
	_, err := s.db.ExecContext(ctx, "DROP TABLE member_emby_bindings; PRAGMA user_version=85")
	must(err)
	must(s.initialize(ctx))
	var version int
	must(s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal(version)
	}
	b := model.MemberEmbyBinding{ServerID: "server", MemberID: "main", EmbyUserID: "alt", EmbyName: "name", EmbyURL: "http://old", CreatedAt: 1, UpdatedAt: 1}
	must(s.SaveMemberEmbyBinding(ctx, b))
	other := b
	other.MemberID = "other"
	if s.SaveMemberEmbyBinding(ctx, other) == nil || s.UpdateMemberEmbyBindingLogin(ctx, "server", "alt", "other", true, 2) == nil || s.DeleteMemberEmbyBinding(ctx, "server", "alt", "other") == nil {
		t.Fatal("不能覆盖其他主成员的关联")
	}
	u, err := s.PortalUser(ctx, "local")
	must(err)
	if u.TokenVersion != 2 {
		t.Fatal(u)
	}
	other.ServerID = "old"
	must(s.SaveMemberEmbyBinding(ctx, other))
	must(s.UpdateMemberEmbyBindingLogin(ctx, "server", "alt", "main", true, 3))
	settings := model.MemberPlaybackSettings{ServerID: "server", EmbyURL: "http://new"}
	must(s.SaveMemberPlaybackSettings(ctx, settings))
	rows, err := s.ForeignServerRecords(ctx, "server")
	must(err)
	if len(rows) != 1 || rows[0].Kind != "binding" {
		t.Fatal(rows)
	}
	must(s.ArchiveForeignServers(ctx, ForeignServerArchive{Settings: settings}))
	list, err := s.MemberEmbyBindings(ctx)
	must(err)
	b.EmbyURL = settings.EmbyURL
	b.UpdatedAt = 3
	b.LoginAllowed = true
	if len(list) != 1 || list[0] != b {
		t.Fatal(list)
	}
	must(s.DeleteMemberEmbyBinding(ctx, "server", "alt", "main"))
	must(s.SaveMemberEmbyBinding(ctx, b))
	must(s.DeleteMemberEmbyBindingsByMember(ctx, "main"))
	list, err = s.MemberEmbyBindings(ctx)
	must(err)
	if len(list) != 0 {
		t.Fatal(list)
	}
}

func TestMemberBindingRetireRollbackAndReset(t *testing.T) {
	ctx := context.Background()
	s, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	b := model.MemberEmbyBinding{ServerID: "server", EmbyUserID: "second", MemberID: "owner", CreatedAt: 10}
	must(s.SaveMemberEmbyBinding(ctx, b))
	user := model.UserPlaybackDocument{DevicePolicy: model.PlaybackDevicePolicy{Mode: "parallel"}, Leases: map[string]model.UserPlaybackLease{"active": {ActorEmbyID: "second"}}, Stopped: map[string]int64{"stop": 1}, Generation: 7}
	pool := model.PlaybackPoolDocument{Settings: model.PlaybackPoolSettings{MaxSessions: 5}, Leases: map[string]model.PlaybackPoolLease{"active": {ActorEmbyID: "second"}}, Assignments: map[string]model.PlaybackPoolAssignment{"owner": {UID: "7"}}, Generation: 8}
	must(s.SavePlaybackState(ctx, user, pool))
	_, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_pool BEFORE UPDATE ON playback_pool BEGIN SELECT RAISE(ABORT,'pool'); END;`)
	must(err)
	if s.CommitMemberEmbyBinding(ctx, b, true, &model.UserPlaybackDocument{}, &model.PlaybackPoolDocument{}, "") == nil {
		t.Fatal("未回滚绑定")
	}
	bindings, err := s.MemberEmbyBindings(ctx)
	must(err)
	users, err := s.UserPlayback(ctx)
	must(err)
	if len(bindings) != 1 || len(users.Leases) != 1 {
		t.Fatal("删除事务未回滚")
	}
	_, err = s.db.ExecContext(ctx, `DROP TRIGGER fail_pool;INSERT INTO member_archive_guards(user_id,token_version,blocked) VALUES('retired',5,1)`)
	must(err)
	must(s.SaveEmbyProfile(ctx, model.PortalUser{ID: "child", ServerID: "server", EmbyID: "child"}))
	must(s.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: "child", PlaybackOnly: true, ChildRevoked: true}))
	must(s.ResetPortal(ctx))
	bindings, err = s.MemberEmbyBindings(ctx)
	must(err)
	users, err = s.UserPlayback(ctx)
	must(err)
	pd, err := s.PlaybackPool(ctx)
	must(err)
	blocks, err := s.ArchivedMemberBlocks(ctx)
	must(err)
	if len(bindings)+len(users.Leases)+len(users.Stopped)+len(pd.Leases)+len(pd.Assignments) != 0 || users.Generation != 7 || pd.Generation != 8 || pd.Settings.MaxSessions != 5 || users.DevicePolicy.Mode != "parallel" || !blocks["retired"] || !blocks["child"] {
		t.Fatal("重置后租约或全局设置不正确")
	}
}

func TestMigrateEarlyMemberArchiveGuardsToV88(t *testing.T) {
	ctx := context.Background()
	s, _ := testStore(t)
	// 模拟早期 v85/v87 数据库中 member_archive_guards 仅有 3 列的场景。
	_, err := s.db.ExecContext(ctx, `
DROP TABLE member_archive_guards;
CREATE TABLE member_archive_guards(user_id TEXT PRIMARY KEY, token_version INTEGER NOT NULL, blocked INTEGER NOT NULL);
INSERT INTO member_archive_guards(user_id, token_version, blocked) VALUES('old-user', 2, 0);
PRAGMA user_version=87;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.initialize(ctx); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("期望版本 %d，实际 %d (err=%v)", schemaVersion, version, err)
	}
	if _, err := s.MemberBindingConstraints(ctx, "server-a"); err != nil {
		t.Fatalf("迁移后查询绑定限制失败: %v", err)
	}
	r := model.MemberPlayback{UserID: "old-user"}
	if err := s.RestoreMemberRestrictions(ctx, &r); err != nil {
		t.Fatalf("迁移后恢复历史限制失败: %v", err)
	}
}

func TestMemberBindingNoteV89(t *testing.T) {
	ctx := context.Background()
	s, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	old := model.MemberEmbyBinding{ServerID: "main", MemberID: "owner", EmbyUserID: "old", LoginAllowed: true, UpdatedAt: 123}
	must(s.SaveMemberEmbyBinding(ctx, old))
	_, err := s.db.ExecContext(ctx, `ALTER TABLE member_emby_bindings DROP COLUMN note; PRAGMA user_version=88`)
	must(err)
	must(s.initialize(ctx))
	var version int
	must(s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version))
	if version != 89 {
		t.Fatal(version)
	}
	rows, err := s.MemberEmbyBindings(ctx)
	must(err)
	if len(rows) != 1 || rows[0] != old {
		t.Fatal("升级未保留旧关联和空备注")
	}
	old.Note = "原账号"
	must(s.UpdateMemberEmbyBinding(ctx, old))
	b := model.MemberEmbyBinding{ServerID: "side", MemberID: "owner", EmbyUserID: "side-user", Note: "副服备注"}
	must(s.SaveMemberEmbyBinding(ctx, b))
	_, err = s.db.ExecContext(ctx, "PRAGMA user_version=88")
	must(err)
	must(s.initialize(ctx))
	rows, err = s.MemberEmbyBindings(ctx)
	must(err)
	if len(rows) != 2 || rows[0] != old || rows[1] != b {
		t.Fatal("幂等迁移或备注读写错误")
	}
}

func TestMemberBindingSourceRollback(t *testing.T) {
	ctx := context.Background()
	s, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r := model.MemberPlayback{ServerID: "main", UserID: "candidate", EmbyID: "second", Source: "assigned", Note: "原备注", Stage: "ready", CheckedAt: "旧检查", CheckError: "旧错误", Message: "旧消息"}
	must(s.SaveEmbyProfile(ctx, model.PortalUser{ID: r.UserID, ServerID: r.ServerID, EmbyID: r.EmbyID}))
	must(s.SaveMemberPlayback(ctx, r))
	b := model.MemberEmbyBinding{ServerID: r.ServerID, EmbyUserID: r.EmbyID, MemberID: "owner"}
	_, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_bind BEFORE INSERT ON member_emby_bindings BEGIN SELECT RAISE(ABORT,'bind'); END;`)
	must(err)
	if s.CommitMemberEmbyBinding(ctx, b, false, &model.UserPlaybackDocument{}, &model.PlaybackPoolDocument{}, r.UserID) == nil {
		t.Fatal("应回滚来源变更")
	}
	records, err := s.MemberPlaybackRecords(ctx)
	must(err)
	if len(records) != 1 || records[0].Source != "assigned" || records[0].Note != r.Note || records[0].Stage != r.Stage || records[0].CheckedAt != r.CheckedAt || records[0].CheckError != r.CheckError || records[0].Message != r.Message {
		t.Fatal("绑定失败却改变了独立来源或备注")
	}
}
