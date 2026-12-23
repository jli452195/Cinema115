package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestSecondaryMigrationAndArchive(t *testing.T) {
	ctx := context.Background()
	db, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.db.ExecContext(ctx, "DROP TABLE emby_secondary_servers; PRAGMA user_version=86")
	must(err)
	must(db.initialize(ctx))
	var version int
	must(db.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal(version)
	}
	row := SecondaryEmbyRecord{SecondaryEmby: model.SecondaryEmby{ID: "one", ServerID: "side", URL: "http://old"}, Secret: []byte("sealed")}
	must(db.SaveSecondaryServer(ctx, row))
	must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: "member", ServerID: "main", EmbyID: "owner"}))
	must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: "member", ServerID: "main", EmbyID: "owner"}))
	for _, server := range []string{"side", "old", "main"} {
		must(db.SaveMemberEmbyBinding(ctx, model.MemberEmbyBinding{ServerID: server, EmbyUserID: "a", MemberID: "member", EmbyURL: "http://old"}))
	}
	row.URL = "http://new"
	must(db.SaveSecondaryServer(ctx, row))
	row.ID = "two"
	if db.SaveSecondaryServer(ctx, row) == nil {
		t.Fatal("允许重复服务")
	}
	records, err := db.ForeignServerRecords(ctx, "main")
	must(err)
	if len(records) != 1 || records[0].ServerID != "old" {
		t.Fatal(records)
	}
	must(db.ArchiveForeignServers(ctx, ForeignServerArchive{Settings: model.MemberPlaybackSettings{ServerID: "main", EmbyURL: "http://main"}}))
	bindings, err := db.MemberEmbyBindings(ctx)
	must(err)
	if len(bindings) != 2 {
		t.Fatal(bindings)
	}
	for _, b := range bindings {
		if b.ServerID == "old" || b.ServerID == "side" && b.EmbyURL != row.URL {
			t.Fatal(b)
		}
	}
	must(db.ResetPortal(ctx))
	saved, err := db.SecondaryServers(ctx)
	must(err)
	if len(saved) != 1 || saved[0].URL != row.URL {
		t.Fatal("重置丢失副服")
	}
	must(db.DeleteSecondaryServer(ctx, "one", "side", model.UserPlaybackDocument{}, model.PlaybackPoolDocument{}))
	saved, err = db.SecondaryServers(ctx)
	must(err)
	if len(saved) != 0 {
		t.Fatal("副服删除失败")
	}
}

func TestSecondaryArchiveOrphansAndCandidateInventory(t *testing.T) {
	ctx := context.Background()
	db, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	side := SecondaryEmbyRecord{SecondaryEmby: model.SecondaryEmby{ID: "side", ServerID: "side", URL: "http://side"}, Secret: []byte("sealed")}
	must(db.SaveSecondaryServer(ctx, side))
	for _, id := range []string{"old", "main"} {
		must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: id, ServerID: id, EmbyID: "owner"}))
		must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: id, ServerID: id, EmbyID: "owner", ChildLimit: 1}))
	}
	for _, server := range []string{"side", "main"} {
		for _, owner := range []string{"old", "gone", "main"} {
			must(db.SaveMemberEmbyBinding(ctx, model.MemberEmbyBinding{ServerID: server, MemberID: owner, EmbyUserID: owner}))
		}
	}
	rows, err := db.ForeignServerRecords(ctx, "main")
	must(err)
	if len(rows) != 5 {
		t.Fatal("未盘点失效的同服及跨服关联", rows)
	}
	for _, row := range rows {
		if row.Kind == "binding" && row.ID == "main" {
			t.Fatal("有效关联进入预览")
		}
	}
	// 各类历史数据分别属于不同服务，任一种都足以阻止新增。
	must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: "partial", ServerID: "profile", EmbyID: "reader"}))
	_, err = db.ReserveChild(ctx, model.ChildCreation{ID: "child", OwnerID: "main", ServerID: "creation", Started: true})
	must(err)
	must(db.CreatePortalInvites(ctx, []model.PortalInvite{{ID: "invite", CodeHash: "invite", ExpiresAt: time.Now().Unix() + 3600}}))
	must(db.SaveRegistration(ctx, "invite", EmbyRegistration{ServerID: "registration", Name: "reader", Started: true}))
	must(db.SaveMemberDeletion(ctx, model.MemberDeletion{ID: "delete", Targets: []model.MemberDeletionTarget{{ServerID: "deletion", Key: "key"}}}))
	must(db.SaveMemberEmbyBinding(ctx, model.MemberEmbyBinding{ServerID: "binding", EmbyUserID: "reader", MemberID: "main"}))
	for _, server := range []string{"profile", "creation", "registration", "deletion", "binding"} {
		candidate := side
		candidate.ID, candidate.ServerID = server, server
		if err = db.SaveSecondaryServer(ctx, candidate); !errors.Is(err, ErrSecondaryUnarchived) {
			t.Fatal(server, err)
		}
	}
	list, err := db.SecondaryServers(ctx)
	must(err)
	if len(list) != 1 {
		t.Fatal("未回滚冲突副服")
	}
	must(db.ArchiveForeignServers(ctx, ForeignServerArchive{Settings: model.MemberPlaybackSettings{ServerID: "main", EmbyURL: "http://main"}}))
	saved, err := db.MemberEmbyBindings(ctx)
	must(err)
	if len(saved) != 2 {
		t.Fatal("归档后绑定数量错误", saved)
	}
	for _, b := range saved {
		if b.MemberID != "main" || b.ServerID != "side" && b.ServerID != "main" {
			t.Fatal(b)
		}
	}
	side.ID, side.ServerID = "profile", "profile"
	must(db.SaveSecondaryServer(ctx, side))
}

func TestSecondaryBindingConstraintsBatch(t *testing.T) {
	ctx := context.Background()
	db, _ := testStore(t)
	_, err := db.db.ExecContext(ctx, `INSERT INTO member_archive_guards(user_id,token_version,blocked,source,paused,suspended) VALUES
 ('paused',1,0,'primary',1,0),('personal',2,0,'personal',0,1),('elsewhere',1,0,'assigned',0,0)`)
	if err != nil {
		t.Fatal(err)
	}
	limits, err := db.SecondaryBindingConstraints(ctx, "side", []string{"paused", "personal", "new"})
	if err != nil {
		t.Fatal(err)
	}
	if len(limits.Archived) != 2 || !limits.Archived["paused"].ProxyPlaybackDisabled || limits.Archived["personal"].Source != "personal" || !limits.Archived["personal"].Suspended {
		t.Fatal("未精确匹配归档限制")
	}
}
