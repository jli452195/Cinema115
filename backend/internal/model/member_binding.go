package model

type MemberEmbyBinding struct {
	ServerName   string `json:"serverName,omitempty"`
	IsSecondary  bool   `json:"isSecondary,omitempty"`
	ServerID     string `json:"serverId"`
	EmbyUserID   string `json:"embyUserId"`
	MemberID     string `json:"memberId"`
	EmbyURL      string `json:"embyUrl,omitempty"`
	EmbyName     string `json:"embyName"`
	LoginAllowed bool   `json:"loginAllowed"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
}
