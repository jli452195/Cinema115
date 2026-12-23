package service

import (
	"context"
	"slices"
	"strings"
	"testing"

	"strm115/backend/internal/model"
)

func TestMemberLibraryAccessAndReadback(t *testing.T) {
	libs := memberLibraryCatalog{{GUID: "a"}, {GUID: "b"}, {GUID: "b"}, {GUID: "c"}}
	a := libs.access(false, []string{"b", "missing", "b", "a"})
	if !a.Known || a.All || a.TotalCount != 4 || !slices.Equal(a.Libraries, libs[:2]) {
		t.Fatal("媒体库顺序或去重错误")
	}
	if a := libs.access(true, nil); !a.Known || !a.All || len(a.Libraries) != 0 || a.TotalCount != 4 {
		t.Fatal("全部媒体库摘要错误")
	}
	if memberLibraryCatalog(nil).access(true, nil).Known {
		t.Fatal("失败时不应声称已知")
	}
	s, f, _, alt := bindingFixture(t)
	ctx := context.Background()
	writes := f.policyWrites
	for _, server := range []string{"", "   ", "unknown"} {
		if _, err := s.MemberLibraries(ctx, server, alt, &MemberLibrarySelection{All: true}); err == nil || f.policyWrites != writes {
			t.Fatal("缺少有效服务编号时不能写入主服")
		}
	}
	f.ignoreFolders = true
	if _, err := s.MemberLibraries(ctx, "server", alt, &MemberLibrarySelection{EnabledGUIDs: []string{"guid-tv"}}); err == nil {
		t.Fatal("Emby 未保存权限却返回成功")
	}
	f.ignoreFolders = false
	f.ignoreRestrictions = true
	if _, err := s.MemberLibraries(ctx, "server", alt, &MemberLibrarySelection{All: true}); err == nil {
		t.Fatal("读回仍启用重封装却报告成功")
	}
	f.failLibraries = true
	views, err := s.AdminMemberDirectory(ctx)
	bindingMust(t, err)
	for _, v := range views {
		if v.LibraryAccess == nil || v.LibraryAccess.Known {
			t.Fatal("媒体库离线时未降级为未知")
		}
	}
	if _, err := s.MemberLibraries(ctx, "server", alt, &MemberLibrarySelection{All: true}); err == nil {
		t.Fatal("未读取媒体库却允许修改")
	}
}

func TestMemberNoteDiscoveryAndValidation(t *testing.T) {
	s, f, _, alt := bindingFixture(t)
	ctx := context.Background()
	target := embyProfileID("server", alt)
	want := strings.Repeat("影", 40)
	note, err := s.SetMemberNote(ctx, target, "　"+want+"  ")
	bindingMust(t, err)
	if note != want || s.record(target).Note != want {
		t.Fatal("发现账号或规范化备注失败")
	}
	for _, bad := range []string{want + "片", "\n", "a\rb", "a\tb", "\u0000", "\u2028", "\u2029"} {
		if _, err := s.SetMemberNote(ctx, target, bad); err == nil {
			t.Fatal("接受了非法备注")
		}
	}
	reloaded, err := NewMemberPlayback(ctx, s.db, s.accounts, s.emby, f, f, f)
	bindingMust(t, err)
	if reloaded.record(target).Note != want {
		t.Fatal("重启未保留备注")
	}
	_, err = s.SetMemberNote(ctx, target, " ")
	bindingMust(t, err)
	if s.record(target).Note != "" {
		t.Fatal("备注未清空")
	}
	r := s.record(target)
	r.PlaybackOnly = true
	bindingMust(t, s.save(ctx, r))
	if _, err := s.SetMemberNote(ctx, target, "覆盖"); err == nil {
		t.Fatal("接受子账号备注")
	}
}

func TestMemberBindingOverrideAssigned(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	memberTestPrimary(t, s)
	memberTestPool(t, s)
	target, err := s.ObserveUser(ctx, s.emby.snapshot(), f.users[alt])
	bindingMust(t, err)
	bindingMust(t, s.SetSource(ctx, target.ID, "assigned", ""))
	_, err = s.SetMemberNote(ctx, target.ID, "独立备注")
	bindingMust(t, err)
	req, holder := WithUserPlaybackRequest(WithPoolRequest(ctx, PoolRequest{Device: "device", Client: "client", Session: "old", PlaySession: "play", Item: "movie"}))
	auth, err := s.BeginMediaAuthorization(req, "http://emby", alt, false, nil)
	bindingMust(t, err)
	bindingMust(t, auth.Commit(req))
	bindingMust(t, auth.Close())
	holder.Close()
	view, err := permissionForTest(ctx, s, target.ID)
	bindingMust(t, err)
	if !view.BindableAsSecondary || !view.RequiresSourceOverride || view.BindBlockReason != "" {
		t.Fatal("未提示确认接管")
	}
	in := AdminBindingInput{EmbyUserID: alt, ConfirmPersonalShare: true, Note: "新备注"}
	if _, err = s.BindAdminEmbyAccount(ctx, id, in); err == nil || !strings.Contains(err.Error(), "独立使用动态共享池") {
		t.Fatal("未拦截未确认的独立来源")
	}
	if _, err = s.BindEmbyWithPassword(ctx, id, "second", "password123", false); err == nil {
		t.Fatal("普通用户覆盖独立来源")
	}
	if len(s.Pool.doc.Leases) != 1 || len(s.Pool.doc.Assignments) != 1 || len(s.UserPlayback.doc.Leases) != 1 || s.record(target.ID).Source != "assigned" {
		t.Fatal("未确认即清理了会话或来源")
	}
	stale := s.record(target.ID)
	stale.Stage, stale.CheckedAt, stale.CheckError, stale.Message = "failed", "2026-12-01T00:00:00Z", "池检查异常", "旧池异常"
	bindingMust(t, s.save(ctx, stale))
	in.ConfirmOverrideSource = true
	_, err = s.BindAdminEmbyAccount(ctx, id, in)
	bindingMust(t, err)
	reload, err := NewMemberPlayback(ctx, s.db, s.accounts, s.emby, f, f, f)
	bindingMust(t, err)
	for _, m := range []*MemberPlaybackService{s, reload} {
		r := m.record(target.ID)
		if r.Stage != "pending" || r.CheckedAt != "" || r.CheckError != "" || r.Message == "旧池异常" {
			t.Fatal("内存或持久化记录仍有原池检查结果")
		}
		if r.Source != "primary" || r.Note != "独立备注" || m.binding(target.ID).Note != "新备注" || len(m.Pool.doc.Leases) != 0 || len(m.Pool.doc.Assignments) != 0 || len(m.UserPlayback.doc.Leases) != 0 {
			t.Fatal("会话、分配、来源或备注未原子提交")
		}
	}
	_, err = s.ChangeEmbyBinding(ctx, id, "server", alt, nil)
	bindingMust(t, err)
	if s.record(target.ID).Source != "primary" {
		t.Fatal("解绑后复活旧来源")
	}
}

func TestMemberBindingOverrideRestrictions(t *testing.T) {
	s, f, id, alt := bindingFixture(t)
	ctx := context.Background()
	target, err := s.ObserveUser(ctx, s.emby.snapshot(), f.users[alt])
	bindingMust(t, err)
	base := s.record(target.ID)
	base.Source = "assigned"
	in := AdminBindingInput{EmbyUserID: alt, ConfirmPersonalShare: true, ConfirmOverrideSource: true}
	for _, change := range []func(*model.MemberPlayback){
		func(r *model.MemberPlayback) { r.AccountID = "personal" },
		func(r *model.MemberPlayback) { r.PendingAccountID = "pending" },
		func(r *model.MemberPlayback) { r.PlaybackOnly = true; r.ChildRevoked = true },
		func(r *model.MemberPlayback) { r.Suspended = true },
		func(r *model.MemberPlayback) { r.ProxyPlaybackDisabled = true },
	} {
		r := base
		change(&r)
		bindingMust(t, s.save(ctx, r))
		v, err := permissionForTest(ctx, s, target.ID)
		bindingMust(t, err)
		if v.BindableAsSecondary || v.RequiresSourceOverride || v.BindBlockReason == "" {
			t.Fatal("受限账号未标明不可选原因")
		}
		if _, err := s.BindAdminEmbyAccount(ctx, id, in); err == nil {
			t.Fatal("确认接管绕过独立限制")
		}
	}
	bindingMust(t, s.save(ctx, base))
	f.users[alt].Policy["IsAdministrator"] = true
	if _, err := s.BindAdminEmbyAccount(ctx, id, in); err == nil {
		t.Fatal("普通主成员关联了管理员")
	}
}

func TestMemberNoteInactiveOwner(t *testing.T) {
	ctx := context.Background()
	s, f, id, alt := bindingFixture(t)
	owner := s.record(id)
	writes := f.policyWrites
	for _, admin := range []bool{false, true} {
		for _, status := range []struct{ disabled, suspended bool }{{true, false}, {false, true}, {true, true}} {
			f.users[owner.EmbyID].Policy["IsDisabled"] = status.disabled
			f.users[owner.EmbyID].Policy["IsAdministrator"] = admin
			owner.Administrator, owner.Suspended = admin, status.suspended
			owner.Note = ""
			bindingMust(t, s.save(ctx, owner))
			_, err := s.SetMemberNote(ctx, id, " 本地备注 ")
			bindingMust(t, err)
			r := s.record(id)
			if r.Note != "本地备注" || r.Suspended != status.suspended || r.Administrator != admin || f.policyWrites != writes {
				t.Fatal("停用或暂停成员不能保存备注，或备注意外改变了授权")
			}
			if _, err := s.BindEmbyAccount(ctx, id, alt, false, true); err == nil {
				t.Fatal("备注权限放宽影响了绑定校验")
			}
		}
	}
	s.deleting[id] = true
	if _, err := s.SetMemberNote(ctx, id, "修改"); err == nil {
		t.Fatal("删除中仍可修改备注")
	}
}

func TestSecondaryOrphanBindingDirectory(t *testing.T) {
	ctx := context.Background()
	side, _, _, owner, x := secondaryFixture(t)
	s := side.members
	uid := s.record(owner).EmbyID
	b := model.MemberEmbyBinding{ServerID: x.ServerID, EmbyURL: x.URL, EmbyUserID: uid, MemberID: "missing-owner", EmbyName: "孤儿账号", Note: "待核实备注"}
	bindingMust(t, s.db.SaveMemberEmbyBinding(ctx, b))
	id := embyProfileID(x.ServerID, uid)
	s.mu.Lock()
	s.bindings[id] = b
	s.mu.Unlock()
	check := func(views []MemberPlaybackAdminView) {
		t.Helper()
		count := 0
		for _, v := range views {
			if v.UserID != id {
				continue
			}
			count++
			if v.BoundToMemberID != b.MemberID || v.EmbyName != b.EmbyName || v.Note != b.Note || v.EmbyState != MemberEmbyMissing || v.BindableAsSecondary || v.BindBlockReason == "" {
				t.Fatal("孤儿副服绑定未进入待核实状态")
			}
		}
		if count != 1 {
			t.Fatalf("待核实记录数量为 %d", count)
		}
	}
	check(s.AdminMembers())
	views, err := s.AdminMemberDirectory(ctx)
	bindingMust(t, err)
	check(views)
	targets, err := s.deletionTargets(ctx)
	bindingMust(t, err)
	if _, ok := targets[id]; ok || s.record(id).UserID != "" {
		t.Fatal("副服孤儿绑定进入了主服删除范围或被独立建档")
	}
}
