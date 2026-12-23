package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

// PersonalDriveView exposes ownership and credential presence, never credentials.
type PersonalDriveView struct {
	UID         string `json:"uid"`
	Connected   bool   `json:"connected"`
	DirectoryID string `json:"directoryId"`
}

type MemberPlaybackAdminView struct {
	LibraryAccess          *model.EmbyLibraryAccess  `json:"libraryAccess,omitempty"`
	RequiresSourceOverride bool                      `json:"requiresSourceOverride,omitempty"`
	BindBlockReason        string                    `json:"bindBlockReason,omitempty"`
	HasPersonalDrive       bool                      `json:"hasPersonalDrive,omitempty"`
	BindableAsSecondary    bool                      `json:"bindableAsSecondary"`
	Bindings               []model.MemberEmbyBinding `json:"bindings,omitempty"`
	BoundToMemberID        string                    `json:"boundToMemberId,omitempty"`
	BoundToMemberName      string                    `json:"boundToMemberName,omitempty"`
	BindingLoginAllowed    bool                      `json:"bindingLoginAllowed,omitempty"`
	EmbyState              MemberEmbyState           `json:"embyState,omitempty"`
	EmbyCheckedAt          string                    `json:"embyCheckedAt,omitempty"`
	DriveStatus            DriveHealthView           `json:"driveStatus"`
	ChildUsed              *int                      `json:"childUsed,omitempty"`
	OwnerName              string                    `json:"ownerName,omitempty"`
	ImageTag               string                    `json:"imageTag,omitempty"`
	model.MemberPlayback
	PersonalDrive   PersonalDriveView `json:"personalDrive"`
	Username        string            `json:"username"`
	Disabled        bool              `json:"disabled"`
	PlaybackAllowed *bool             `json:"playbackAllowed,omitempty"`
	DownloadAllowed *bool             `json:"downloadAllowed,omitempty"`
}

func (s *MemberPlaybackService) AdminMemberDirectory(ctx context.Context) ([]MemberPlaybackAdminView, error) {
	c := s.emby.snapshot()
	if c.ServerID == "" || c.APIKey == "" {
		return nil, memberError("请先配置 Emby")
	}
	client := s.NewEmby(c.URL, c.APIKey)
	byID := make(map[string]emby.User)
	out, err := s.memberDirectorySnapshot(ctx, c, client, byID)
	if err != nil {
		return nil, err
	}
	s.fillDirectoryLibraries(ctx, c, client, byID, out)
	return out, nil
}

func (s *MemberPlaybackService) memberDirectorySnapshot(ctx context.Context, c EmbyConfig, client memberEmbyClient, byID map[string]emby.User) ([]MemberPlaybackAdminView, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	users, err := client.Users(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if s.deletionBlocked(embyProfileID(c.ServerID, u.ID)) {
			continue
		}
		if u.ID == "" || reservedEmbyName(u.Name) {
			continue
		}
		key := embyProfileID(c.ServerID, u.ID)
		if b := s.binding(key); b.MemberID != "" {
			if b.EmbyName != u.Name {
				b.EmbyName = u.Name
				if err := s.db.UpdateMemberEmbyBindingName(ctx, b); err != nil {
					return nil, err
				}
				s.mu.Lock()
				s.bindings[key] = b
				s.mu.Unlock()
			}
			continue
		}
		if _, err := s.observeUser(ctx, c, emby.ManagedUser{ID: u.ID, Name: u.Name, Policy: map[string]any{"IsAdministrator": u.Policy.IsAdministrator}}); err != nil {
			return nil, err
		}
	}
	out := s.adminMembers(ctx)
	counts, err := s.db.ChildUsage(ctx)
	if err != nil {
		return nil, err
	}
	// Missing IDs share a bounded verification budget; an incomplete check is
	// never interpreted as deletion. These observations do not mutate identity.
	verifyCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, u := range users {
		byID[u.ID] = u
	}
	for i := range out {
		count := counts[out[i].UserID]
		out[i].ChildUsed = &count
		out[i].EmbyCheckedAt = time.Now().UTC().Format(time.RFC3339)
		if out[i].EmbyState == MemberEmbyMissing && out[i].BoundToMemberID != "" {
			// 远端账号仍在也无法证明本地归属有效，保留待核实标记。
			continue
		}
		out[i].EmbyState = MemberEmbyOtherServer
		if out[i].ServerID == c.ServerID && out[i].EmbyURL == c.URL {
			out[i].EmbyState = missingMemberEmbyState(verifyCtx, client, out[i].EmbyID, byID)
			if u, ok := byID[out[i].EmbyID]; ok {
				out[i].Administrator = u.Policy.IsAdministrator
				out[i].Disabled = u.Policy.IsDisabled
				out[i].PlaybackAllowed = u.Policy.EnableMediaPlayback
				out[i].DownloadAllowed = u.Policy.EnableContentDownloading
				out[i].EmbyName = u.Name
				out[i].ImageTag = u.PrimaryImageTag
			}
		}
		if out[i].EmbyState != MemberEmbyActive || reservedEmbyName(out[i].EmbyName) {
			out[i].BindableAsSecondary = false
			out[i].RequiresSourceOverride = false
			switch out[i].EmbyState {
			case MemberEmbyActive:
				out[i].BindBlockReason = "Emby 保留账号"
			case MemberEmbyDisabled:
				out[i].BindBlockReason = "Emby 账号已停用"
			case MemberEmbyDeleted:
				out[i].BindBlockReason = "Emby 账号已删除"
			case MemberEmbyMissing:
				out[i].BindBlockReason = "无法核验 Emby 账号"
			}
		}
	}
	return out, nil
}

func (s *MemberPlaybackService) personalAccount(r model.MemberPlayback) P115Account {
	if s.accounts == nil || r.UserID == "" || r.PlaybackOnly || r.AccountID == "" || s.deletionBlocked(r.UserID) {
		return P115Account{}
	}
	a, err := s.accounts.Get(r.AccountID)
	if err != nil || a.Primary || a.OwnerUserID != r.UserID || a.Ownership != "member" {
		return P115Account{}
	}
	return a
}

type PersonalDriveStatus struct {
	UserID      string          `json:"userId"`
	Username    string          `json:"username"`
	DriveStatus DriveHealthView `json:"driveStatus"`
	DriveMembershipView
}

func (s *MemberPlaybackService) PersonalDriveStatuses() []PersonalDriveStatus {
	records := s.Records()
	out := make([]PersonalDriveStatus, 0, len(records))
	for _, r := range records {
		a := s.personalAccount(r)
		if a.ID == "" {
			continue
		}
		snapshot := driveHealthEntry{view: DriveHealthView{State: "unavailable", Message: "未保存凭据"}}
		if a.Cookie != "" {
			snapshot = s.driveHealthSnapshot(a)
		}
		out = append(out, PersonalDriveStatus{
			UserID: r.UserID, Username: r.EmbyName,
			DriveStatus: snapshot.view, DriveMembershipView: snapshot.membership,
		})
	}
	slices.SortFunc(out, func(a, b PersonalDriveStatus) int {
		if byName := strings.Compare(a.Username, b.Username); byName != 0 {
			return byName
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	return out
}

func (s *MemberPlaybackService) AdminMembers() []MemberPlaybackAdminView {
	return s.adminMembers(context.Background())
}

func (s *MemberPlaybackService) adminMembers(ctx context.Context) []MemberPlaybackAdminView {
	records := s.directoryRecordsWithOrphans(true)
	c := s.emby.snapshot()
	constraints, err := s.db.MemberBindingConstraints(ctx, c.ServerID)
	byMember := make(map[string][]model.MemberEmbyBinding)
	for _, b := range s.bindingList() {
		byMember[b.MemberID] = append(byMember[b.MemberID], b)
	}
	out := make([]MemberPlaybackAdminView, 0, len(records))
	for _, r := range records {
		if s.deletionBlocked(r.UserID) {
			continue
		}
		ownerName := ""
		if r.PlaybackOnly {
			ownerName = s.record(r.OwnerUserID).EmbyName
		}
		b := s.binding(r.UserID)
		if b.MemberID != "" {
			r.EmbyName = b.EmbyName
		}
		var reason string
		var state MemberEmbyState
		owner := s.record(b.MemberID)
		switch {
		case b.MemberID != "" && owner.UserID == "":
			state = MemberEmbyMissing
			reason = "关联的主成员不存在，请核实归属"
			r.Note = b.Note
		case err != nil:
			reason = "无法核验关联条件"
		case r.EmbyID == "" || r.ServerID != c.ServerID || r.EmbyURL != c.URL || r.UserID != embyProfileID(c.ServerID, r.EmbyID):
			reason = "不属于当前 Emby 服务"
		default:
			reason = bindingBlockReason(r, constraints, b.MemberID != "", len(byMember[r.UserID]) > 0)
		}
		out = append(out, MemberPlaybackAdminView{
			EmbyState: state, Bindings: byMember[r.UserID], BoundToMemberID: b.MemberID, BoundToMemberName: owner.EmbyName, BindingLoginAllowed: b.LoginAllowed,
			BindableAsSecondary: reason == "", RequiresSourceOverride: reason == "" && r.Source == "assigned", BindBlockReason: reason, HasPersonalDrive: hasPersonalDrive(r),
			DriveStatus: s.DriveHealth(r), OwnerName: ownerName, MemberPlayback: adminPlaybackRecord(r),
			PersonalDrive: PersonalDriveView{Connected: s.personalAccount(r).Cookie != ""}, Username: r.EmbyName,
		})
	}
	return out
}

// Administrative views expose personal-drive status, never identifiers or credentials.
func adminPlaybackRecord(r model.MemberPlayback) model.MemberPlayback {
	r.AccountID = ""
	r.PendingAccountID = ""
	r.DirectoryID = ""
	r.DirectoryStarted = false
	r.PendingDirectoryStarted = false
	r.UncertainDirectories = nil
	return r
}
