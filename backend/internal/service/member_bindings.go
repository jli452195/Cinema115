package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

// 在管理列表和删除预览中展示未独立建档的关联账号，绝不把它作为主成员的子账号级联删除。
func (s *MemberPlaybackService) directoryRecords() []model.MemberPlayback {
	return s.directoryRecordsWithOrphans(false)
}

// 仅管理员目录显示失去主成员的副服绑定，避免其进入主服删除预览或静态播放配置。
func (s *MemberPlaybackService) directoryRecordsWithOrphans(includeOrphans bool) []model.MemberPlayback {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records := make([]model.MemberPlayback, 0, len(s.records)+len(s.bindings))
	for _, r := range s.records {
		records = append(records, r)
	}
	for id, b := range s.bindings {
		_, hasOwner := s.records[b.MemberID]
		if _, ok := s.records[id]; !ok && (includeOrphans && !hasOwner || s.emby.secondaries.Load().byServer(b.ServerID) == nil) {
			records = append(records, model.MemberPlayback{UserID: id, ServerID: b.ServerID, EmbyID: b.EmbyUserID, EmbyName: b.EmbyName, EmbyURL: b.EmbyURL, Provisioned: true})
		}
	}
	return records
}

// 静态快照沿用实际账号作为查找键。已关联账号的独立旧配置不能参与选源。
func (s *MemberPlaybackService) playbackRecords() []model.MemberPlayback {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records := make([]model.MemberPlayback, 0, len(s.records)+len(s.bindings))
	for id, r := range s.records {
		if _, bound := s.bindings[id]; !bound {
			records = append(records, r)
		}
	}
	for _, b := range s.bindings {
		r := s.records[b.MemberID]
		if b.ServerID != r.ServerID {
			continue
		}
		r.EmbyID, r.EmbyName = b.EmbyUserID, b.EmbyName
		records = append(records, r)
	}
	return records
}

var errAdminBindingLogin = memberError("关联账号默认不可登录网页个人中心，仅普通主成员本人可在个人中心显式开启")
var errBoundMember = memberError("该账号已关联至其他主成员，请先解绑或在主成员中管理")

func (s *MemberPlaybackService) binding(id string) model.MemberEmbyBinding {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bindings[id]
}

func (s *MemberPlaybackService) bindingList() []model.MemberEmbyBinding {
	s.mu.RLock()
	out := make([]model.MemberEmbyBinding, 0, len(s.bindings))
	for _, b := range s.bindings {
		out = append(out, s.bindingView(b))
	}
	s.mu.RUnlock()
	slices.SortFunc(out, func(a, b model.MemberEmbyBinding) int {
		if n := strings.Compare(a.EmbyName, b.EmbyName); n != 0 {
			return n
		}
		if n := strings.Compare(a.EmbyUserID, b.EmbyUserID); n != 0 {
			return n
		}
		return strings.Compare(a.ServerID, b.ServerID)
	})
	return out
}

func (s *MemberPlaybackService) bindingView(b model.MemberEmbyBinding) model.MemberEmbyBinding {
	if x := s.emby.secondaries.Load().byServer(b.ServerID); x != nil {
		b.ServerName, b.IsSecondary, b.LoginAllowed = x.Name, true, false
	}
	return b
}

var errSecondaryLogin = memberError("副 Emby 关联账号仅共享 115 播放来源，不可登录个人中心")

func (s *MemberPlaybackService) BindEmbyAccount(ctx context.Context, memberID, embyID string, login, confirm bool, servers ...string) (model.MemberEmbyBinding, error) {
	in := AdminBindingInput{EmbyUserID: embyID, LoginAllowed: login, ConfirmPersonalShare: confirm}
	if len(servers) > 0 {
		in.ServerID = servers[0]
	}
	return s.BindAdminEmbyAccount(ctx, memberID, in)
}

type AdminBindingInput struct {
	ServerID              string `json:"serverId"`
	EmbyUserID            string `json:"embyUserId"`
	LoginAllowed          bool   `json:"loginAllowed"`
	ConfirmPersonalShare  bool   `json:"confirmPersonalShare"`
	ConfirmOverrideSource bool   `json:"confirmOverrideSource"`
	Note                  string `json:"note"`
}

func (s *MemberPlaybackService) BindAdminEmbyAccount(ctx context.Context, memberID string, in AdminBindingInput) (model.MemberEmbyBinding, error) {
	if in.LoginAllowed {
		return model.MemberEmbyBinding{}, errAdminBindingLogin
	}
	return s.bindEmby(ctx, memberID, in, nil)
}

type embyAuthenticator interface {
	AuthenticateUser(context.Context, string, string) (emby.ManagedUser, string, error)
}

func (s *MemberPlaybackService) BindEmbyWithPassword(ctx context.Context, memberID, name, password string, login bool, servers ...string) (model.MemberEmbyBinding, error) {
	server := ""
	if len(servers) > 0 {
		server = servers[0]
	}
	return s.BindPersonalEmbyAccount(ctx, memberID, name, password, login, server, "")
}

func (s *MemberPlaybackService) BindPersonalEmbyAccount(ctx context.Context, memberID, name, password string, login bool, target, note string) (model.MemberEmbyBinding, error) {
	var empty model.MemberEmbyBinding
	primary := s.emby.snapshot()
	c := s.bindingEndpoint(primary, target)
	if c.ServerID != primary.ServerID && login {
		return empty, errSecondaryLogin
	}
	if c.ServerID == "" || c.APIKey == "" || strings.TrimSpace(name) == "" || len(name) > 128 || password == "" || len(password) > 128 {
		return empty, memberError("请输入有效的 Emby 用户名和密码")
	}
	client, ok := s.NewEmby(c.URL, c.APIKey).(embyAuthenticator)
	if !ok {
		return empty, memberError("无法验证 Emby 账号")
	}
	remote, server, err := client.AuthenticateUser(ctx, name, password)
	if err != nil || server != c.ServerID || remote.ID == "" || remote.Policy["IsDisabled"] == true || reservedEmbyName(remote.Name) {
		return empty, memberError("Emby 账号或密码不正确，或账号已停用")
	}
	if remote.Policy["IsAdministrator"] == true {
		return empty, memberError("不能自助关联 Emby 管理员")
	}
	return s.bindEmby(ctx, memberID, AdminBindingInput{ServerID: c.ServerID, EmbyUserID: remote.ID, LoginAllowed: login, ConfirmPersonalShare: true, Note: note}, &c)
}

func reservedEmbyName(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "c115_")
}

// 本地备注与关联操作共用身份核验，停用或暂停只限制关联操作。
func (s *MemberPlaybackService) mainMemberIdentity(ctx context.Context, c EmbyConfig, client memberEmbyClient, id string, discover bool) (emby.ManagedUser, error) {
	var empty emby.ManagedUser
	r := s.record(id)
	if s.binding(id).MemberID != "" {
		return empty, errBoundMember
	}
	if id == "" || s.deletionBlocked(id) || r.PlaybackOnly || r.OwnerUserID != "" || r.ChildRevoked {
		return empty, memberError("主成员正在删除或为播放子账号")
	}
	embyID := r.EmbyID
	if r.UserID == "" && discover {
		users, err := client.Users(ctx)
		if err != nil {
			return empty, memberError("无法获取 Emby 用户列表")
		}
		for _, u := range users {
			if embyProfileID(c.ServerID, u.ID) == id {
				embyID = u.ID
				break
			}
		}
	}
	if embyID == "" || embyProfileID(c.ServerID, embyID) != id || r.UserID != "" && (!r.Provisioned || r.ServerID != c.ServerID || r.EmbyURL != c.URL) {
		return empty, memberError("主成员尚未就绪或不属于当前 Emby 服务")
	}
	constraints, err := s.db.MemberBindingConstraints(ctx, c.ServerID)
	if err != nil {
		return empty, err
	}
	if constraints.Children[embyID] {
		return empty, memberError("播放子账号不能作为主成员")
	}
	remote, err := client.ManagedUser(ctx, embyID)
	if err != nil || remote.ID != embyID || reservedEmbyName(remote.Name) {
		return empty, memberError("主成员在 Emby 中不存在或为保留账号")
	}
	return remote, nil
}

func (s *MemberPlaybackService) bindingOwner(ctx context.Context, c EmbyConfig, client memberEmbyClient, id string, discover bool) (model.MemberPlayback, error) {
	r := s.record(id)
	if r.Suspended {
		return r, memberError("主成员已暂停")
	}
	remote, err := s.mainMemberIdentity(ctx, c, client, id, discover)
	if err != nil {
		return r, err
	}
	if remote.Policy["IsDisabled"] == true {
		return r, memberError("主成员在 Emby 中已停用")
	}
	if _, err := s.observeUser(ctx, c, remote); err != nil {
		return r, err
	}
	r = s.record(id)
	if r.Suspended {
		return r, memberError("主成员已暂停")
	}
	return r, nil
}

func (s *MemberPlaybackService) checkBindingCandidate(ctx context.Context, c EmbyConfig, remote emby.ManagedUser, adminSameServer, confirmOverride bool) error {
	id := embyProfileID(c.ServerID, remote.ID)
	if s.deletionBlocked(id) || reservedEmbyName(remote.Name) || remote.Policy["IsDisabled"] == true {
		return memberError("不能关联删除中、已停用或保留的 Emby 账号")
	}
	hasBindings := false
	for _, b := range s.bindingList() {
		if b.MemberID == id {
			hasBindings = true
			break
		}
	}
	r := s.record(id)
	if r.UserID == "" {
		r.UserID, r.EmbyID, r.ServerID, r.Provisioned = id, remote.ID, c.ServerID, true
		if err := s.db.RestoreMemberRestrictions(ctx, &r); err != nil {
			return err
		}
	} else if !r.Provisioned || r.ServerID != c.ServerID || r.EmbyID != remote.ID || r.EmbyURL != c.URL {
		return memberError("该账号尚未就绪")
	}
	constraints, err := s.db.MemberBindingConstraints(ctx, c.ServerID)
	if err != nil {
		return err
	}
	if reason := bindingBlockReason(r, constraints, s.binding(id).MemberID != "", hasBindings); reason != "" {
		return memberError(reason)
	}
	if r.Source == "assigned" {
		if !adminSameServer {
			return memberError("该账号独立使用动态共享池，不能直接关联")
		}
		if !confirmOverride {
			return memberError("该账号当前独立使用动态共享池，确认关联后将放弃独立池设置并改随主成员共享 115 播放来源")
		}
		// 仅有归档限制的同服账号先恢复原档案，来源仍在绑定事务内重置。
		if s.record(id).UserID == "" {
			_, err := s.observeUser(ctx, c, remote)
			return err
		}
	}
	return nil
}

func hasPersonalDrive(r model.MemberPlayback) bool {
	return r.Source == "personal" || r.AccountID != "" || r.PendingAccountID != ""
}

// 独立动态池另行核验管理端确认，其他阻止原因不能通过确认绕过。
func bindingBlockReason(r model.MemberPlayback, constraints storage.MemberBindingConstraints, bound, hasBindings bool) string {
	switch {
	case bound:
		return "已关联至其他主成员"
	case hasBindings:
		return "已拥有下属关联账号"
	case constraints.Children[r.EmbyID] || r.PlaybackOnly || r.ChildRevoked || r.OwnerUserID != "":
		return "播放子账号"
	case constraints.Owners[r.UserID]:
		return "已拥有播放子账号"
	case reservedEmbyName(r.EmbyName):
		return "Emby 保留账号"
	case !r.Provisioned:
		return "账号尚未就绪"
	case r.PendingAccountID != "":
		return "个人 115 网盘待绑定"
	case constraints.Personal[r.UserID] || r.AccountID != "":
		return "已绑定个人 115 网盘"
	case r.Source == "personal":
		return "已设置个人 115 网盘来源"
	case r.ProxyPlaybackDisabled:
		return "本地反代已暂停"
	case r.Suspended:
		return "成员已暂停"
	case r.Source != "" && r.Source != "primary" && r.Source != "assigned":
		return "已设置独立播放来源"
	}
	return ""
}

// 成员变更共用创建锁。提交时复核连接和在途请求，再一起发布绑定及登录代次。
func (s *MemberPlaybackService) bindEmby(ctx context.Context, memberID string, in AdminBindingInput, self *EmbyConfig) (model.MemberEmbyBinding, error) {
	var empty model.MemberEmbyBinding
	embyID, login := in.EmbyUserID, in.LoginAllowed
	note, err := normalizeMemberNote(in.Note)
	if err != nil {
		return empty, err
	}
	if err := s.lockCreation(ctx); err != nil {
		return empty, err
	}
	defer s.unlock()
	primary := s.emby.snapshot()
	c := s.bindingEndpoint(primary, in.ServerID)
	if c.ServerID != primary.ServerID && login {
		return empty, errSecondaryLogin
	}
	if primary.ServerID == "" || primary.APIKey == "" || c.ServerID == "" || c.APIKey == "" || self != nil && (self.ServerID != c.ServerID || self.URL != c.URL || self.APIKey != c.APIKey) {
		return empty, memberError("Emby 服务配置已变化，请重试")
	}
	id := embyProfileID(c.ServerID, embyID)
	if embyID == "" || memberID == id {
		return empty, memberError("请选择其他 Emby 账号，不能关联自身")
	}
	client := s.NewEmby(c.URL, c.APIKey)
	owner, err := s.bindingOwner(ctx, primary, s.NewEmby(primary.URL, primary.APIKey), memberID, self == nil)
	if err != nil {
		return empty, err
	}
	if owner.Administrator && (login || self != nil) {
		return empty, memberError("管理员主成员不支持开启个人中心登录")
	}
	if !in.ConfirmPersonalShare && hasPersonalDrive(owner) {
		return empty, memberError("该主成员已关联个人 115 网盘，共享给其他 Emby 账号需显式确认")
	}
	remote, err := client.ManagedUser(ctx, embyID)
	if err != nil || remote.ID != embyID {
		return empty, memberError("无法核验目标 Emby 用户")
	}
	if remote.Policy["IsAdministrator"] == true && (self != nil || login || !owner.Administrator) {
		return empty, memberError("Emby 管理员只能关联至管理员主成员，且不能登录个人中心")
	}
	adminSameServer := self == nil && c.ServerID == primary.ServerID
	if err := s.checkBindingCandidate(ctx, c, remote, adminSameServer, in.ConfirmOverrideSource); err != nil {
		return empty, err
	}
	// 登录许可代次使用微秒，快速关闭再开启也不会复活旧会话。
	now := time.Now().UnixMicro()
	b := model.MemberEmbyBinding{ServerID: c.ServerID, EmbyURL: c.URL, EmbyUserID: embyID, EmbyName: remote.Name, MemberID: memberID, Note: note, LoginAllowed: login, CreatedAt: now, UpdatedAt: now}
	if err := s.publishBinding(ctx, primary, id, b, false, adminSameServer && in.ConfirmOverrideSource); err != nil {
		return empty, err
	}
	delete(s.sessions, id)
	if s.ClearDirectLinks != nil {
		s.ClearDirectLinks()
	}
	return s.bindingView(b), nil
}

func (s *MemberPlaybackService) publishBinding(ctx context.Context, c EmbyConfig, id string, b model.MemberEmbyBinding, remove, override bool) error {
	// 与设备交接、删除统一按用户租约、池租约、成员、Emby 配置顺序持锁。
	u, p := s.UserPlayback, s.Pool
	u.mu.Lock()
	defer u.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emby.mu.RLock()
	defer s.emby.mu.RUnlock()
	current := s.emby.config
	if current.ServerID != c.ServerID || current.URL != c.URL || current.APIKey != c.APIKey {
		return ErrAccountChanged
	}
	if !remove && s.bindings[id].MemberID != "" {
		// 备注及登录开关不覆盖并发刷新的副服名称，也不中断播放。
		b.EmbyName = s.bindings[id].EmbyName
		if err := s.db.UpdateMemberEmbyBinding(ctx, b); err != nil {
			return err
		}
		s.bindings[id] = b
		return nil
	}
	if !remove && s.memberUses[id] > 0 {
		return memberError("该账号仍有取链请求，请稍后重试")
	}
	ud, pd := u.clone(), p.clone()
	retirePlaybackActor(&ud, &pd, b.ServerID, b.EmbyUserID, id)
	resetID := ""
	r := s.records[id]
	if !remove && r.Source == "assigned" {
		if !override || b.ServerID != current.ServerID {
			return ErrAccountChanged
		}
		resetID = id
	}
	if err := s.db.CommitMemberEmbyBinding(ctx, b, remove, &ud, &pd, resetID); err != nil {
		return err
	}
	u.doc, p.doc = ud, pd
	if resetID != "" {
		r.Source = "primary"
		r.Stage, r.CheckedAt, r.CheckError, r.Message = "pending", "", "", "网盘尚未检查"
		s.records[id] = r
	}
	if remove {
		delete(s.bindings, id)
	} else {
		s.bindings[id] = b
	}
	return nil
}

// 管理端可以编辑备注、关闭登录或解除绑定，登录许可只能由普通主成员本人授予。
func (s *MemberPlaybackService) ChangeEmbyBinding(ctx context.Context, memberID, server, embyID string, allowed *bool, notes ...*string) (model.MemberEmbyBinding, error) {
	if allowed != nil && *allowed {
		return model.MemberEmbyBinding{}, errAdminBindingLogin
	}
	return s.changeEmbyBinding(ctx, memberID, server, embyID, allowed, false, notes...)
}

func (s *MemberPlaybackService) ChangePersonalEmbyBinding(ctx context.Context, memberID, server, embyID string, allowed *bool, notes ...*string) (model.MemberEmbyBinding, error) {
	return s.changeEmbyBinding(ctx, memberID, server, embyID, allowed, true, notes...)
}

// 关闭登录和解除关联无需网盘就绪或目标账号仍可在 Emby 上访问。
func (s *MemberPlaybackService) changeEmbyBinding(ctx context.Context, memberID, server, embyID string, allowed *bool, personal bool, notes ...*string) (model.MemberEmbyBinding, error) {
	var empty model.MemberEmbyBinding
	if err := s.lockCreation(ctx); err != nil {
		return empty, err
	}
	defer s.unlock()
	c := s.emby.snapshot()
	id := embyProfileID(server, embyID)
	b := s.binding(id)
	if server == "" || s.bindingEndpoint(c, server).ServerID != server || c.APIKey == "" || memberID == "" || b.MemberID != memberID || s.deletionBlocked(id) || s.deletionBlocked(memberID) {
		return empty, memberError("关联不存在、归属不符或正在删除")
	}
	if personal {
		r := s.record(memberID)
		if !r.Provisioned || r.Administrator || r.PlaybackOnly || r.ServerID != c.ServerID || s.binding(memberID).MemberID != "" {
			return empty, memberError("仅普通主成员本人可管理关联账号")
		}
	}
	remove := allowed == nil && len(notes) == 0
	if len(notes) > 0 {
		if notes[0] != nil {
			note, err := normalizeMemberNote(*notes[0])
			if err != nil {
				return empty, err
			}
			b.Note = note
		} else if allowed == nil {
			return empty, memberError("请指定登录许可或备注")
		}
	}
	if allowed != nil {
		if *allowed {
			if server != c.ServerID {
				return empty, errSecondaryLogin
			}
			client := s.NewEmby(c.URL, c.APIKey)
			owner, err := s.bindingOwner(ctx, c, client, memberID, false)
			if err != nil {
				return empty, err
			}
			if owner.Administrator {
				return empty, memberError("管理员主成员不支持开启个人中心登录")
			}
			remote, err := client.ManagedUser(ctx, embyID)
			if err != nil || !validPortalAccount(remote, embyID) {
				return empty, memberError("仅限有效的普通 Emby 账号开启个人中心登录")
			}
		}
		// 备注不改变登录代次，单独修改备注不会使现有会话失效。
		if b.LoginAllowed != *allowed {
			b.LoginAllowed = *allowed
			b.UpdatedAt = max(b.UpdatedAt+1, time.Now().UnixMicro())
		}
	}
	if err := s.publishBinding(ctx, c, id, b, remove, false); err != nil {
		return empty, err
	}
	if !remove {
		return s.bindingView(s.binding(id)), nil
	}
	if s.ClearDirectLinks != nil {
		s.ClearDirectLinks()
	}
	return s.bindingView(b), nil
}
