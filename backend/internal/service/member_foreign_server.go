package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type ForeignServerCounts struct {
	Bindings       int `json:"bindings"`
	Members        int `json:"members"`
	Children       int `json:"children"`
	PersonalDrives int `json:"personalDrives"`
	Incomplete     int `json:"incomplete"`
	Invites        int `json:"invites"`
}

type ForeignServerItem struct {
	ServerID string `json:"serverId"`
	EmbyURL  string `json:"embyUrl"`
	ForeignServerCounts
}

type ForeignServerSummary struct {
	TotalBindings       int                 `json:"totalBindings"`
	CurrentServerID     string              `json:"currentServerId"`
	CurrentURL          string              `json:"currentUrl"`
	HasForeign          bool                `json:"hasForeign"`
	TotalMembers        int                 `json:"totalMembers"`
	TotalChildren       int                 `json:"totalChildren"`
	TotalPersonalDrives int                 `json:"totalPersonalDrives"`
	TotalIncomplete     int                 `json:"totalIncomplete"`
	TotalInvites        int                 `json:"totalInvites"`
	Servers             []ForeignServerItem `json:"servers"`
}

type ForeignServerResult struct {
	Archived      ForeignServerCounts          `json:"archived"`
	Settings      model.MemberPlaybackSettings `json:"settings"`
	ForeignServer ForeignServerSummary         `json:"foreignServer"`
}

func summarizeForeignServers(c EmbyConfig, rows []storage.ForeignServerRecord) ForeignServerSummary {
	out := ForeignServerSummary{Servers: []ForeignServerItem{}}
	if c.ServerID == "" {
		return out
	}
	out.CurrentServerID = c.ServerID
	out.CurrentURL, _ = emby.NormalizeURL(c.URL)
	// 存储层按服务编号排序，已完成的创建记录不重复计入子账号数。
	for _, v := range rows {
		if len(out.Servers) == 0 || out.Servers[len(out.Servers)-1].ServerID != v.ServerID {
			out.Servers = append(out.Servers, ForeignServerItem{ServerID: v.ServerID})
		}
		b := &out.Servers[len(out.Servers)-1]
		if b.EmbyURL == "" && v.URL != "" {
			b.EmbyURL, _ = emby.NormalizeURL(v.URL)
		}
		switch v.Kind {
		case "binding":
			b.Bindings++
			out.TotalBindings++
		case "member":
			b.Members++
			out.TotalMembers++
			if v.Child {
				b.Children++
				out.TotalChildren++
			}
		case "drive":
			b.PersonalDrives++
			out.TotalPersonalDrives++
		case "invite":
			b.Invites++
			out.TotalInvites++
		}
		if v.Incomplete {
			b.Incomplete++
			out.TotalIncomplete++
		}
	}
	out.HasForeign = len(out.Servers) > 0
	return out
}

func (s *MemberPlaybackService) ForeignServerSummary(ctx context.Context) (ForeignServerSummary, error) {
	if s.emby == nil || s.db == nil {
		return ForeignServerSummary{}, memberError("请先配置 Emby")
	}
	s.emby.mu.RLock()
	defer s.emby.mu.RUnlock()
	c := s.emby.config
	rows, err := s.db.ForeignServerRecords(ctx, c.ServerID)
	if err != nil {
		return ForeignServerSummary{}, err
	}
	return summarizeForeignServers(c, rows), nil
}

func (s *MemberPlaybackService) ArchiveForeignServers(ctx context.Context, confirm string) (ForeignServerResult, error) {
	var result ForeignServerResult
	if s.emby == nil || s.db == nil || s.UserPlayback == nil || s.Pool == nil {
		return result, memberError("请先配置 Emby")
	}
	if err := s.lockCreation(ctx); err != nil {
		return result, err
	}
	defer s.unlock()
	before, err := s.archiveForeignServers(ctx, confirm)
	if err != nil {
		return result, err
	}
	if before.HasForeign {
		if s.ClearDirectLinks != nil {
			s.ClearDirectLinks()
		}
		logs := s.emby.Logs
		logs.Append("Emby", logs.NewTaskID("OP"), "用户与邀请", "INFO", fmt.Sprintf("离线清理旧 Emby 本地记录完成，服务 %d，成员 %d，子账号 %d，解除关联 %d，个人网盘 %d，未完成创建 %d，邀请 %d", len(before.Servers), before.TotalMembers, before.TotalChildren, before.TotalBindings, before.TotalPersonalDrives, before.TotalIncomplete, before.TotalInvites))
	}
	result.Archived = ForeignServerCounts{Bindings: before.TotalBindings, Members: before.TotalMembers, Children: before.TotalChildren, PersonalDrives: before.TotalPersonalDrives, Incomplete: before.TotalIncomplete, Invites: before.TotalInvites}
	result.Settings = s.Settings()
	result.ForeignServer, err = s.ForeignServerSummary(ctx)
	return result, err
}

func (s *MemberPlaybackService) archiveForeignServers(ctx context.Context, confirm string) (ForeignServerSummary, error) {
	var empty ForeignServerSummary
	// 沿用播放容量交接和成员删除的锁顺序，在核对当前服务后持锁到本地事务及内存发布完成。
	u, p := s.UserPlayback, s.Pool
	u.mu.Lock()
	defer u.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	s.lockSettings()
	defer s.unlockSettings()
	s.emby.mu.RLock()
	defer s.emby.mu.RUnlock()
	c := s.emby.config
	if c.ServerID == "" || c.APIKey == "" || c.URL == "" || c.ServerID != confirm {
		return empty, memberError("当前 Emby 服务未验证或确认编号不匹配，请刷新后重试")
	}
	rows, err := s.db.ForeignServerRecords(ctx, c.ServerID)
	if err != nil {
		return empty, err
	}
	before := summarizeForeignServers(c, rows)
	if !before.HasForeign {
		return before, nil
	}
	archive := storage.ForeignServerArchive{Settings: s.settings, Users: u.clone(), Pool: p.clone(), Blocked: make(map[string]bool), Drives: before.TotalPersonalDrives}
	archive.Settings.Enabled = false
	if archive.Settings.ServerID != c.ServerID {
		archive.Settings.LibraryIDs = nil
	}
	archive.Settings.ServerID, archive.Settings.EmbyURL = c.ServerID, c.URL
	users := make(map[string]bool)
	drives := make(map[string]bool)
	type actorID struct{ server, user string }
	invalidBindings := make(map[actorID]bool)
	for _, row := range rows {
		switch row.Kind {
		case "binding":
			// 按实际账号清理失效关联，避免连带退休仍在当前主服播放的其他账号。
			if s.memberUses[embyProfileID(row.ServerID, row.EmbyID)] > 0 {
				return empty, memberError("失效关联仍有取链请求，请等待结束后重试")
			}
			invalidBindings[actorID{row.ServerID, row.EmbyID}] = true
		case "member":
			users[row.ID] = true
			// 子账号的拒绝身份不能随所属服务离线而丢失。
			if row.Child {
				archive.Blocked[row.ID] = true
			}
		case "drive":
			drives[row.ID] = true
		case "creation", "deletion", "invite":
			if row.EmbyID != "" {
				id := embyProfileID(row.ServerID, row.EmbyID)
				users[id] = true
				archive.Blocked[id] = true
			}
		}
	}
	for k, l := range archive.Users.Leases {
		if l.ServerID != "" && l.ServerID != c.ServerID && s.secondaryDirectory().byServer(l.ServerID) == nil {
			users[l.UserID] = true
		}
		if users[l.UserID] || invalidBindings[actorID{actorServer(l), l.ActorEmbyID}] {
			delete(archive.Users.Leases, k)
			delete(archive.Users.Stopped, l.EventKey)
		}
	}
	for id := range users {
		if s.memberUses[id] > 0 {
			return empty, memberError("旧服务仍有取链或秒传请求，请等待结束后重试")
		}
		delete(archive.Pool.Assignments, id)
	}
	for k, l := range archive.Pool.Leases {
		if users[l.UserID] || invalidBindings[actorID{l.ServerID, l.ActorEmbyID}] {
			delete(archive.Pool.Leases, k)
		}
	}
	jobs, err := s.db.MemberDeletions(ctx)
	if err != nil {
		return empty, err
	}
	for _, job := range jobs {
		var old, current bool
		for _, t := range job.Targets {
			if t.ServerID == c.ServerID || t.ServerID == "" || s.secondaryDirectory().byServer(t.ServerID) != nil {
				current = true
			} else {
				old = true
			}
		}
		if old && current {
			return empty, memberError("删除任务包含不同服务，请先核查任务")
		}
	}
	var directories []PlaybackCacheDirectory
	if s.Cache != nil {
		doc := s.Cache.doc
		directories = slices.DeleteFunc(slices.Clone(doc.Directories), func(d PlaybackCacheDirectory) bool { return drives[d.AccountID] })
		if len(directories) != len(doc.Directories) {
			raw, err := json.Marshal(struct {
				Config      PlaybackCacheConfig      `json:"config"`
				Directories []PlaybackCacheDirectory `json:"directories,omitempty"`
			}{doc.Config, directories})
			if err != nil {
				return empty, err
			}
			archive.CacheSettings = string(raw)
		}
	}
	if err := s.accounts.archiveMemberDrives(ctx, s.db, users, drives, archive); err != nil {
		return empty, err
	}
	u.doc, p.doc = archive.Users, archive.Pool
	for actor := range invalidBindings {
		delete(s.bindings, embyProfileID(actor.server, actor.user))
	}
	for id := range users {
		delete(s.records, id)
		delete(s.sessions, id)
	}
	for _, job := range jobs {
		for _, t := range job.Targets {
			if t.ServerID == c.ServerID || t.ServerID == "" || s.secondaryDirectory().byServer(t.ServerID) != nil {
				continue
			}
			delete(s.deleting, t.Key)
			delete(s.deleting, t.UserID)
			delete(s.deleting, "child:"+t.ChildID)
			delete(s.deleting, "invite:"+t.InviteID)
		}
	}
	for id := range archive.Blocked {
		s.deleting[id] = true
	}
	if cache := s.Cache; cache != nil {
		adapter, _ := cache.store.(*playbackSQLiteStore)
		cache.doc.Directories = directories
		if adapter != nil && archive.CacheSettings != "" {
			adapter.settings = archive.CacheSettings
		}
		cache.doc.Entries = slices.DeleteFunc(cache.doc.Entries, func(e PlaybackCacheEntry) bool {
			if !drives[e.AccountID] {
				return false
			}
			if adapter != nil {
				delete(adapter.copies, e.Key)
			}
			return true
		})
		cache.rebuildPlaybackIndexLocked()
	}
	s.publishSettingsLocked(archive.Settings)
	s.driveHealthMu.Lock()
	s.driveHealthEpoch++
	for id := range drives {
		delete(s.driveHealth, id)
	}
	s.driveHealthMu.Unlock()
	return before, nil
}

// 账号服务持有配置写锁。只删除旧身份的个人配置，不重写管理员账号密文或访问云端。
func (s *P115Accounts) archiveMemberDrives(ctx context.Context, db *storage.Store, users, drives map[string]bool, archive storage.ForeignServerArchive) error {
	if len(drives) == 0 {
		return db.ArchiveForeignServers(ctx, archive)
	}
	if s == nil {
		return ErrAccountChanged
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	store, ok := s.store.(*sqliteAccountStore)
	if !ok || store.db != db {
		return ErrAccountChanged
	}
	doc := s.copy()
	doc.Accounts = slices.DeleteFunc(doc.Accounts, func(a P115Account) bool {
		return !a.Primary && a.Ownership == "member" && users[a.OwnerUserID] && drives[a.ID]
	})
	if len(s.value.Accounts)-len(doc.Accounts) != len(drives) {
		return ErrAccountChanged
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	archive.AccountRevision = store.revision
	if err := db.ArchiveForeignServers(ctx, archive); err != nil {
		return err
	}
	s.value = doc
	store.value, store.revision = string(raw), store.revision+1
	s.notifyPlayback()
	return nil
}
