package model

type EmbyLibrarySummary struct {
	ID   string `json:"id"`
	GUID string `json:"guid"`
	Name string `json:"name"`
}

type EmbyLibraryAccess struct {
	Known      bool                 `json:"known"`
	All        bool                 `json:"all"`
	Libraries  []EmbyLibrarySummary `json:"libraries,omitempty"`
	TotalCount int                  `json:"totalCount,omitempty"`
}

type MemberEmbyBinding struct {
	LibraryAccess *EmbyLibraryAccess `json:"libraryAccess,omitempty"`
	Note          string             `json:"note,omitempty"`
	ServerName    string             `json:"serverName,omitempty"`
	IsSecondary   bool               `json:"isSecondary,omitempty"`
	ServerID      string             `json:"serverId"`
	EmbyUserID    string             `json:"embyUserId"`
	MemberID      string             `json:"memberId"`
	EmbyURL       string             `json:"embyUrl,omitempty"`
	EmbyName      string             `json:"embyName"`
	LoginAllowed  bool               `json:"loginAllowed"`
	CreatedAt     int64              `json:"createdAt"`
	UpdatedAt     int64              `json:"updatedAt"`
}
