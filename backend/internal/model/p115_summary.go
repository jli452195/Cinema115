package model

// P115Summary 仅保存账号资料与离线余量，不含凭据或播放状态。
type P115Summary struct {
	VIP            string `json:"vip"` // vip、normal 或空（未知）
	RemainingBytes int64  `json:"remainingBytes"`
	SpaceKnown     bool   `json:"spaceKnown"`
	TotalBytes     int64  `json:"totalBytes,omitempty"`
	// 登录检查和资料刷新分别计时，失败时仍可展示上次成功读取的资料。
	LoginState            string `json:"loginState,omitempty"`
	LoginCheckedAt        string `json:"loginCheckedAt,omitempty"`
	CheckedAt             string `json:"checkedAt"`
	OfflineQuotaKnown     bool   `json:"offlineQuotaKnown,omitempty"`
	OfflineQuotaSurplus   int64  `json:"offlineQuotaSurplus,omitempty"`
	OfflineQuotaTotal     int64  `json:"offlineQuotaTotal,omitempty"`
	OfflineQuotaCheckedAt int64  `json:"offlineQuotaCheckedAt,omitempty"`
}
