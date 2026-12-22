package storage

import (
	"context"
	"errors"
	"strm115/backend/internal/model"
	"testing"
	"time"
)

func TestMemberForeignServerArchivePreservesInterruptedRestrictions(t *testing.T) {
	ctx := context.Background()
	db, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := model.PortalUser{ID: "reader", ServerID: "old", EmbyID: "user"}
	child := model.PortalUser{ID: "child", ServerID: "old", EmbyID: "child"}
	plan := ForeignServerArchive{Settings: model.MemberPlaybackSettings{ServerID: "current", EmbyURL: "http://current"}, Blocked: map[string]bool{child.ID: true}}
	must(db.SaveEmbyProfile(ctx, owner))
	must(db.SaveEmbyProfile(ctx, child))
	must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: owner.ID, ServerID: owner.ServerID, EmbyID: owner.EmbyID, Source: "personal", ProxyPlaybackDisabled: true, Suspended: true}))
	must(db.ArchiveForeignServers(ctx, plan))
	// 再次发现身份后仅写入档案就中断，归档时不再有成员行可读。
	must(db.SaveEmbyProfile(ctx, owner))
	must(db.SaveEmbyProfile(ctx, child))
	plan.Blocked = nil
	must(db.ArchiveForeignServers(ctx, plan))
	var restored model.MemberPlayback
	restored.UserID = owner.ID
	must(db.RestoreMemberRestrictions(ctx, &restored))
	if restored.Source != "personal" || !restored.ProxyPlaybackDisabled || !restored.Suspended {
		t.Fatal("中断后丢失访问限制", restored)
	}
	blocks, err := db.ArchivedMemberBlocks(ctx)
	must(err)
	if !blocks[child.ID] {
		t.Fatal("子账号封锁标记丢失")
	}
	must(db.SaveEmbyProfile(ctx, owner))
	profile, err := db.PortalUser(ctx, owner.ID)
	must(err)
	if profile.TokenVersion != 3 {
		t.Fatal("再次归档未推进令牌代次", profile.TokenVersion)
	}
	// 真实成员行存在时，以最新的显式配置为准。
	must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: owner.ID, ServerID: owner.ServerID, EmbyID: owner.EmbyID, Source: "assigned"}))
	must(db.ArchiveForeignServers(ctx, plan))
	must(db.RestoreMemberRestrictions(ctx, &restored))
	if restored.Source != "assigned" || restored.ProxyPlaybackDisabled || restored.Suspended {
		t.Fatal("未采用最新配置", restored)
	}
}

func TestMemberAddressChangeAndForeignServerArchiveTransaction(t *testing.T) {
	ctx := context.Background()
	db, _ := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"old", "current"} {
		must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: id, ServerID: id, EmbyID: "same"}))
		must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: id, ServerID: id, EmbyID: "same", EmbyURL: "http://initial", ChildLimit: 1}))
		_, err := db.ReserveChild(ctx, model.ChildCreation{ID: id, OwnerID: id, ServerID: id, EmbyURL: "http://initial", Started: true})
		must(err)
		must(db.CreatePortalInvites(ctx, []model.PortalInvite{{ID: id, CodeHash: id, ExpiresAt: time.Now().Unix() + 3600}}))
		must(db.SaveRegistration(ctx, id, EmbyRegistration{ServerID: id, EmbyURL: "http://initial", Name: "reader"}))
		must(db.SaveMemberDeletion(ctx, model.MemberDeletion{ID: id, Targets: []model.MemberDeletionTarget{{Key: id, ServerID: id, EmbyURL: "http://initial", UserID: id}}}))
	}
	settings := model.MemberPlaybackSettings{ServerID: "current", EmbyURL: "http://moved", LibraryIDs: []string{"library"}}
	must(db.SaveMemberPlaybackSettings(ctx, settings))
	jobs, err := db.MemberDeletions(ctx)
	must(err)
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	for _, job := range jobs {
		want := "http://initial"
		if job.ID == "current" {
			want = settings.EmbyURL
		}
		children, err := db.ChildCreations(ctx, job.ID)
		must(err)
		reg, err := db.Registration(ctx, job.ID)
		must(err)
		if len(children) != 1 || children[0].EmbyURL != want || reg.EmbyURL != want || job.Targets[0].EmbyURL != want {
			t.Fatal("同服地址未同步或串服", job, children, reg)
		}
	}
	rows, err := db.ForeignServerRecords(ctx, "current")
	must(err)
	if len(rows) != 4 {
		t.Fatal(rows)
	}
	_, err = db.db.ExecContext(ctx, `CREATE TRIGGER abort_archive BEFORE INSERT ON playback_pool BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	must(err)
	settings.LibraryIDs = nil
	plan := ForeignServerArchive{Settings: settings}
	if err := db.ArchiveForeignServers(ctx, plan); err == nil {
		t.Fatal("归档事务应失败")
	}
	after, err := db.ForeignServerRecords(ctx, "current")
	must(err)
	stored, err := db.MemberPlaybackSettings(ctx)
	must(err)
	if len(after) != len(rows) || len(stored.LibraryIDs) != 1 {
		t.Fatal("事务未完整回滚", after, stored)
	}
	_, err = db.db.ExecContext(ctx, "DROP TRIGGER abort_archive")
	must(err)
	must(db.ArchiveForeignServers(ctx, plan))
	if _, err := db.Registration(ctx, "old"); !errors.Is(err, ErrPortalInviteInvalid) {
		t.Fatal(err)
	}
	if _, err := db.PortalUser(ctx, "old"); !errors.Is(err, ErrEmbyUserNotFound) {
		t.Fatal(err)
	}
	if _, err := db.Registration(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	jobs, err = db.MemberDeletions(ctx)
	must(err)
	if len(jobs) != 1 || jobs[0].ID != "current" {
		t.Fatal(jobs)
	}
	must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: "old", ServerID: "old", EmbyID: "same"}))
	u, err := db.PortalUser(ctx, "old")
	must(err)
	if u.TokenVersion <= 1 {
		t.Fatal("旧令牌代次复活")
	}
}
