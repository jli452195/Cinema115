package service

import (
	"context"
	"maps"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

// nil 表示目录读取失败。成功读取的空目录仍是已知状态，且不暴露媒体路径。
type memberLibraryCatalog []model.EmbyLibrarySummary

func readMemberLibraries(ctx context.Context, client memberEmbyClient) memberLibraryCatalog {
	libraries, err := client.Libraries(ctx)
	if err != nil || libraries == nil {
		return nil
	}
	out := make(memberLibraryCatalog, 0, len(libraries))
	for _, l := range libraries {
		out = append(out, model.EmbyLibrarySummary{ID: l.ID, GUID: l.GUID, Name: l.Name})
	}
	return out
}

func (libs memberLibraryCatalog) access(all bool, enabled []string) *model.EmbyLibraryAccess {
	if libs == nil {
		return &model.EmbyLibraryAccess{}
	}
	a := &model.EmbyLibraryAccess{Known: true, All: all, TotalCount: len(libs)}
	if all || len(enabled) == 0 {
		return a
	}
	selected := make(map[string]bool, len(enabled))
	for _, id := range enabled {
		if id != "" {
			selected[id] = true
		}
	}
	a.Libraries = make([]model.EmbyLibrarySummary, 0, min(len(libs), len(enabled)))
	for _, l := range libs {
		if selected[l.GUID] {
			a.Libraries = append(a.Libraries, l)
			delete(selected, l.GUID)
		}
	}
	return a
}

func (libs memberLibraryCatalog) userAccess(u emby.User) *model.EmbyLibraryAccess {
	if u.ID == "" {
		return &model.EmbyLibraryAccess{}
	}
	return libs.access(u.Policy.IsAdministrator || u.Policy.EnableAllFolders, u.Policy.EnabledFolders)
}

// 在成员锁外补充展示字段，各服共用超时预算。副服只读取有绑定的账号所在服务器。
func (s *MemberPlaybackService) fillDirectoryLibraries(ctx context.Context, c EmbyConfig, client memberEmbyClient, users map[string]emby.User, out []MemberPlaybackAdminView) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	bindings := make(map[string][]*model.MemberEmbyBinding)
	for i := range out {
		out[i].LibraryAccess = &model.EmbyLibraryAccess{}
		for j := range out[i].Bindings {
			b := &out[i].Bindings[j]
			b.LibraryAccess = &model.EmbyLibraryAccess{}
			bindings[b.ServerID] = append(bindings[b.ServerID], b)
		}
	}
	var g errgroup.Group
	g.SetLimit(4)
	g.Go(func() error {
		libs := readMemberLibraries(ctx, client)
		for i := range out {
			if out[i].ServerID == c.ServerID && out[i].EmbyURL == c.URL {
				out[i].LibraryAccess = libs.userAccess(users[out[i].EmbyID])
			}
		}
		for _, b := range bindings[c.ServerID] {
			b.LibraryAccess = libs.userAccess(users[b.EmbyUserID])
		}
		return nil
	})
	for _, x := range s.secondaryDirectory().instances() {
		group := bindings[x.ServerID]
		if len(group) == 0 || x.ServerID == c.ServerID || x.apiKey == "" {
			continue
		}
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			secondary := s.NewEmby(x.URL, x.apiKey)
			list, err := secondary.Users(ctx)
			if err != nil {
				return nil
			}
			if s.secondaryDirectory().byServer(x.ServerID) != x {
				return nil
			}
			byID := make(map[string]emby.User, len(list))
			for _, u := range list {
				byID[u.ID] = u
			}
			for _, b := range group {
				if u, ok := byID[b.EmbyUserID]; ok && u.Name != "" && u.Name != b.EmbyName {
					b.EmbyName = s.rememberSecondaryName(ctx, x, *b, u.Name)
				}
			}
			libs := readMemberLibraries(ctx, secondary)
			if s.secondaryDirectory().byServer(x.ServerID) != x {
				return nil
			}
			for _, b := range group {
				b.LibraryAccess = libs.userAccess(byID[b.EmbyUserID])
			}
			return nil
		})
	}
	_ = g.Wait()
}

// 仅更新原绑定的展示名。并发解绑、改名或换服后，迟到的目录响应不能覆盖新状态。
func (s *MemberPlaybackService) rememberSecondaryName(ctx context.Context, x *secondaryInstance, snapshot model.MemberEmbyBinding, name string) string {
	id := embyProfileID(snapshot.ServerID, snapshot.EmbyUserID)
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.bindings[id]
	if !ok || current.MemberID != snapshot.MemberID || current.CreatedAt != snapshot.CreatedAt || s.secondaryDirectory().byServer(snapshot.ServerID) != x {
		return snapshot.EmbyName
	}
	if current.EmbyName != snapshot.EmbyName {
		return current.EmbyName
	}
	current.EmbyName = name
	// 缓存写入失败时，本次仍展示刚从副服读到的名称，下次刷新再尝试保存。
	if err := s.db.UpdateMemberEmbyBindingName(ctx, current); err == nil {
		s.bindings[id] = current
	}
	return name
}

type MemberLibrarySelection struct {
	All          bool     `json:"all"`
	EnabledGUIDs []string `json:"enabledGuids"`
}

type MemberLibraryView struct {
	ServerID      string `json:"serverId"`
	ServerName    string `json:"serverName"`
	IsSecondary   bool   `json:"isSecondary"`
	EmbyUserID    string `json:"embyUserId"`
	EmbyName      string `json:"embyName"`
	Administrator bool   `json:"administrator"`
	Disabled      bool   `json:"disabled"`
	MemberLibrarySelection
	Libraries     []model.EmbyLibrarySummary `json:"libraries"`
	LibraryAccess *model.EmbyLibraryAccess   `json:"libraryAccess"`
}

func (libs memberLibraryCatalog) validate(selection MemberLibrarySelection) ([]string, error) {
	if selection.All {
		return []string{}, nil
	}
	available := make(map[string]bool, len(libs))
	for _, l := range libs {
		if l.GUID != "" {
			available[l.GUID] = true
		}
	}
	out := make([]string, 0, min(len(libs), len(selection.EnabledGUIDs)))
	for _, id := range selection.EnabledGUIDs {
		unused, ok := available[id]
		if !ok {
			return nil, memberError("所选媒体库已变更，请刷新后重试")
		}
		if unused {
			out = append(out, id)
			available[id] = false
		}
	}
	return out, nil
}

// 只有显式提交选择时才写策略，绝不套用注册模板或主成员的权限。
func (s *MemberPlaybackService) MemberLibraries(ctx context.Context, server, id string, selection *MemberLibrarySelection) (MemberLibraryView, error) {
	var empty MemberLibraryView
	if selection != nil {
		if strings.TrimSpace(server) == "" {
			return empty, memberError("缺少目标 Emby 服务编号，请刷新后重试")
		}
		if err := s.lockCreation(ctx); err != nil {
			return empty, err
		}
		defer s.unlock()
	}
	c := playbackEndpoint{EmbyConfig: s.emby.snapshot()}
	if server != "" && server != c.ServerID {
		x := s.secondaryDirectory().byServer(server)
		if x == nil {
			return empty, memberError("未配置该 Emby 服务")
		}
		c = playbackEndpoint{x.config(), x}
		c.ServerName = x.Name
	}
	if c.ServerID == "" || c.URL == "" || c.APIKey == "" || id == "" || s.NewEmby == nil {
		return empty, memberError("请指定有效的 Emby 服务和账号")
	}
	client := s.NewEmby(c.URL, c.APIKey)
	libs := readMemberLibraries(ctx, client)
	if libs == nil {
		return empty, memberError("无法获取 Emby 媒体库，请稍后重试")
	}
	u, err := client.ManagedUser(ctx, id)
	if err != nil || u.ID != id || u.Policy == nil || reservedEmbyName(u.Name) {
		return empty, memberError("Emby 用户不存在、为保留账号或暂时无法核验")
	}
	if !s.endpointCurrent(c) {
		return empty, ErrAccountChanged
	}
	if selection != nil {
		if u.Policy["IsAdministrator"] == true {
			return empty, memberError("Emby 管理员默认可访问全部媒体库，无需在此修改")
		}
		enabled, err := libs.validate(*selection)
		if err != nil {
			return empty, err
		}
		changes := map[string]any{"EnableAllFolders": selection.All, "EnabledFolders": enabled}
		// 从最新策略复制，始终执行原文件播放限制，其余权限保持原值。
		policy := playbackRestrictions(u.Policy)
		maps.Copy(policy, changes)
		if err := client.SetManagedPolicy(ctx, id, policy); err != nil {
			return empty, memberError("保存 Emby 媒体库权限未确认，请刷新后检查")
		}
		verified, err := client.ManagedUser(ctx, id)
		if err != nil || verified.ID != id || reservedEmbyName(verified.Name) || verified.Policy["IsAdministrator"] == true ||
			verified.Policy["EnabledFolders"] == nil || !memberPolicyMatchesExpected(verified.Policy, changes) ||
			!memberPolicyMatchesExpected(verified.Policy, playbackRestrictions(verified.Policy)) {
			return empty, memberError("Emby 媒体库权限或原文件播放限制未确认，请刷新后检查")
		}
		u = verified
	}
	admin := u.Policy["IsAdministrator"] == true
	all := admin || u.Policy["EnableAllFolders"] == true
	enabled, ok := memberPolicyStrings(u.Policy["EnabledFolders"])
	if !ok {
		return empty, memberError("Emby 媒体库权限格式无效")
	}
	if enabled == nil {
		enabled = []string{}
	}
	return MemberLibraryView{
		ServerID: c.ServerID, ServerName: c.ServerName, IsSecondary: c.secondary != nil,
		EmbyUserID: u.ID, EmbyName: u.Name, Administrator: admin, Disabled: u.Policy["IsDisabled"] == true,
		MemberLibrarySelection: MemberLibrarySelection{All: all, EnabledGUIDs: enabled},
		Libraries:              libs, LibraryAccess: libs.access(all, enabled),
	}, nil
}
