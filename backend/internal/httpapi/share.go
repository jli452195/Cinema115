package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
	"strm115/backend/internal/strm"
)

type ShareAPI struct {
	Runs            *service.ShareRuns
	Workflow        service.MediaGenerator
	OutputRoot      string
	Client          *p115.ShareClient
	Cookie          func() string
	PlaybackAccount func() (service.P115Account, error)
	BaseURL         func() string
	MediaHTTP       *http.Client
	Logs            *service.GenerationLogs
	ED2K            ED2KSourceResolver
	playbackLinks   service.DirectLinkCache
}

const sharePlaybackLinkTTL = time.Minute

func NewShareAPI(cookie func() string) *ShareAPI {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 25 * time.Second
	return &ShareAPI{OutputRoot: "../data/media", Client: p115.NewShareClient(), Cookie: cookie, MediaHTTP: &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !p115.AllowedMediaURL(req.URL.String()) {
			return errMediaRedirect
		}
		return nil
	}}}
}

func (a *ShareAPI) Register(r *gin.Engine, admin *gin.RouterGroup) {
	a.registerShareRuns(admin)
	admin.POST("/p115/share/files", a.files)
	admin.POST("/p115/share/strm", a.strm)
	admin.GET("/p115/share/generation-config", a.generationConfig)
	admin.GET("/p115/share/output-directories", a.outputDirectories)
	admin.POST("/p115/share/generate", a.generate)
	admin.POST("/p115/share/generate-stream", a.generateStream)
	r.GET("/api/share115/:code/:sha1/:password/:fileID", a.streamShare)
	r.HEAD("/api/share115/:code/:sha1/:password/:fileID", a.streamShare)
	r.GET("/api/", a.streamQuery)
	r.HEAD("/api/", a.streamQuery)
}

type shareInput struct {
	SHA1     string `json:"sha1"`
	URL      string `json:"url" binding:"required"`
	Password string `json:"password"`
	CID      string `json:"cid"`
	Offset   int    `json:"offset"`
	FileID   string `json:"fileId"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`
}

func (a *ShareAPI) files(c *gin.Context) {
	var input shareInput
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(400, gin.H{"error": "请输入分享链接"})
		return
	}
	share, err := p115.ParseShareURL(input.URL)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if input.Password != "" {
		share.Password = input.Password
	}
	cookie := a.Cookie()
	if cookie == "" {
		c.JSON(400, gin.H{"error": "请在分享基础设置中选择已登录的 115 账号配置"})
		return
	}
	page, err := a.Client.List(c.Request.Context(), share, input.CID, input.Offset, cookie)
	if err != nil {
		c.JSON(502, gin.H{"error": err.Error()})
		return
	}
	// 网页预览仍按每页 100 条切换，扫描接口的大页不能使相邻预览重复。
	if len(page.Files) > 100 {
		page.Files = page.Files[:100]
	}
	c.JSON(200, page)
}

// 分享播放参数；不包含身份凭证或有效期。
// Complete play115 fields are accepted as upload declarations. Cloud identity
// and accepted ranges are persisted only after the corresponding verification.
type sharePlaybackParams struct {
	Code     string `json:"code"`
	Password string `json:"password"`
	FileID   string `json:"fileId"`
	Name     string `json:"name"`
	PickCode string `json:"pickCode,omitempty"`
	SHA1     string `json:"sha1,omitempty"`
	Size     int64  `json:"size,omitempty"`
	ED2KHash string `json:"ed2kHash,omitempty"`
}

func (a *ShareAPI) strm(c *gin.Context) {
	if a.Cookie() == "" {
		c.JSON(400, gin.H{"error": "请在分享基础设置中选择已登录的 115 账号配置"})
		return
	}
	var input shareInput
	if c.ShouldBindJSON(&input) != nil || input.FileID == "" || input.Name == "" {
		c.JSON(400, gin.H{"error": "请选择分享中的文件"})
		return
	}
	share, err := p115.ParseShareURL(input.URL)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if input.Password != "" {
		share.Password = input.Password
	}
	name := path.Base(strings.ReplaceAll(input.Name, "\\", "/"))
	relative, err := strm.SharePath(strm.Share{Code: share.Code, SHA1: input.SHA1, Password: share.Password, FileID: input.FileID})
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	base := a.generationBaseURL(c)
	if input.BaseURL != "" {
		base, err = service.ValidateBaseURL(input.BaseURL)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	public, err := url.Parse(base)
	if err != nil || public.Host == "" || (public.Scheme != "http" && public.Scheme != "https") {
		c.JSON(500, gin.H{"error": "STRM 播放地址无效，请在生成页面重新保存"})
		return
	}
	c.JSON(200, gin.H{"name": strings.TrimSuffix(name, path.Ext(name)) + ".strm", "content": base + relative + "\n", "playUrl": relative})
}

// streamShare uses the same strict path parser as Emby and local STRM playback.
func (a *ShareAPI) streamShare(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	u := c.Request.URL
	if u.RawPath != "" || u.RawQuery != "" || u.ForceQuery {
		c.JSON(400, gin.H{"error": "STRM 分享地址不允许编码分隔符或查询参数"})
		return
	}
	value, err := strm.ParseSharePath(u.Path)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	a.play(c, value)
}

// streamQuery preserves existing STRM URLs without generating new legacy URLs.
func (a *ShareAPI) streamQuery(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.Request.URL.RawPath != "" || len(c.Request.URL.RawQuery) > 16384 {
		c.JSON(400, gin.H{"error": "STRM 分享地址无效"})
		return
	}
	value, err := strm.ParseShareQuery(c.Request.URL.RawQuery)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	a.play(c, value)
}

func (a *ShareAPI) play(c *gin.Context, claim strm.Share) {
	entry := strmPlaybackLog{started: time.Now(), phase: "分享账号检查"}
	defer entry.write(c, a.Logs, "分享播放")
	ctx := c.Request.Context()
	var account service.P115Account
	var accountErr error
	if a.PlaybackAccount != nil {
		account, accountErr = a.PlaybackAccount()
	} else {
		account.Cookie = a.Cookie()
	}
	if accountErr != nil || account.Cookie == "" {
		entry.failure = "分享使用的 115 账号未配置或未登录"
		c.JSON(503, gin.H{"error": "分享使用的 115 账号未选择、已删除或未登录，请管理员检查分享基础设置"})
		return
	}
	key := service.DirectLinkKey(account.ID, strconv.FormatUint(account.Revision, 10), account.Cookie,
		claim.Code, claim.Password, claim.FileID, p115.PlaybackUserAgent)
	fetch := func(ctx context.Context) (service.DirectLinkValue, error) {
		info, err := a.Client.DownloadInfoWithUA(ctx, &p115.ShareInfo{Code: claim.Code, Password: claim.Password}, claim.FileID, account.Cookie, p115.PlaybackUserAgent)
		if err != nil {
			return service.DirectLinkValue{}, err
		}
		name := info.Name
		if strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
			name = claim.FileID
		}
		return service.DirectLinkValue{URL: info.URL, Name: name}, nil
	}
	for attempt := 0; ; attempt++ {
		entry.phase = "分享取链"
		value, hit, expires, err := a.playbackLinks.Get(ctx, key, sharePlaybackLinkTTL, service.DirectLinkCacheEntry{}, fetch)
		entry.cacheHit = &hit
		if ctx.Err() != nil {
			entry.phase = "客户端结束读取"
			return
		}
		if err != nil {
			// 合并取链的发起者可能先断开，仍在等待的播放器可继续取链。
			if attempt == 0 && hit && errors.Is(err, context.Canceled) {
				continue
			}
			entry.failure = p115.SharePlaybackFailureReason(err)
			c.JSON(502, gin.H{"error": err.Error()})
			return
		}
		entry.phase = "原文件传输"
		err = streamMedia(c, a.MediaHTTP, value.URL, value.Name, func() { entry.write(c, a.Logs, "分享播放") })
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			entry.phase = "客户端结束读取"
			return
		}
		var status mediaStreamStatusError
		if errors.As(err, &status) {
			switch int(status) {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
				a.playbackLinks.RemoveIfCurrent(key, expires)
				if attempt == 0 && hit {
					continue
				}
			}
		}
		entry.failure = "读取 115 原文件失败：" + mediaStreamFailureReason(err)
		if !c.Writer.Written() {
			c.JSON(502, gin.H{"error": entry.failure})
		}
		return
	}
}
