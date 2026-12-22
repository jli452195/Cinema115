package model

// 展示配置不包含密钥，密文单独存储。
type SecondaryEmby struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	URL                    string `json:"url"`
	ServerID               string `json:"serverId"`
	ServerName             string `json:"serverName"`
	ProxyEnabled           bool   `json:"proxyEnabled"`
	ProxyPort              int    `json:"proxyPort"`
	AllowDownload          bool   `json:"allowDownload"`
	Debug                  bool   `json:"debug"`
	DirectLinkCacheMinutes int    `json:"directLinkCacheMinutes"`
	DefaultSource          string `json:"defaultSource"`
	RefreshAfterOrganize   bool   `json:"refreshAfterOrganize"`
	RefreshPathMappings    string `json:"refreshPathMappings"`
	CreatedAt              int64  `json:"createdAt"`
	UpdatedAt              int64  `json:"updatedAt"`
}
