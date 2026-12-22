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
	if s.CommitMemberEmbyBinding(ctx, b, true, &model.UserPlaybackDocument{}, &model.PlaybackPoolDocument{}) == nil {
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
