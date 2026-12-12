package model

// P115Summary contains display metadata only, never credentials or playback state.
type P115Summary struct {
	VIP            string `json:"vip"` // vip, normal, or empty (unknown)
	RemainingBytes int64  `json:"remainingBytes"`
	SpaceKnown     bool   `json:"spaceKnown"`
	TotalBytes     int64  `json:"totalBytes,omitempty"`
	// 登录检查和资料刷新分别计时，失败时仍可展示上次成功读取的资料。
	LoginState     string `json:"loginState,omitempty"`
	LoginCheckedAt string `json:"loginCheckedAt,omitempty"`
	CheckedAt      string `json:"checkedAt"`
}
