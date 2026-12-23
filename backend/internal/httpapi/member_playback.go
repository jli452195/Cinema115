package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

func RegisterMemberPlayback(member, admin *gin.RouterGroup, s *service.MemberPlaybackService) {
	fail := func(c *gin.Context, err error) {
		message := "个人播放操作失败，请稍后重试"
		code := 500
		if errors.Is(err, service.ErrMemberPlayback) {
			message = err.Error()
			code = 400
		}
		if errors.Is(err, service.ErrAccountChanged) {
			message, code = err.Error(), 409
		}
		c.JSON(code, gin.H{"error": message})
	}
	poolFail := func(c *gin.Context, err error) {
		switch {
		case errors.Is(err, service.ErrPoolBusy):
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "检测过于频繁或正在检测中，请 15 秒后重试"})
		case errors.Is(err, service.ErrPoolCooling):
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "账号或共享池正在限流冷却，请稍后再检"})
		case errors.Is(err, p115.ErrRateQueueFull):
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "115 请求队列繁忙，请稍后重试"})
		case errors.Is(err, service.ErrMemberPlayback), errors.Is(err, service.ErrAccountChanged):
			fail(c, err)
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "共享池操作失败，请稍后重试"})
		}
	}
	guard := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		limit := int64(4096)
		// 媒体库较多时，显式选择的 GUID 列表可能超过普通成员表单上限。
		if c.Request.Method == http.MethodPatch && c.FullPath() == admin.BasePath()+"/members/emby-libraries" {
			limit = 64 << 10
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
	group := member.Group("/playback", guard)
	group.Use(func(c *gin.Context) {
		if c.GetString("portal_role") != "user" {
			c.AbortWithStatusJSON(403, gin.H{"error": "此入口供普通网站用户开通个人播放；管理员请使用个人播放管理"})
			return
		}
		// 扫码状态查询可提交新凭据，关联会话只开放明确的只读入口。
		if user := c.MustGet("portal_user").(model.PortalUser); user.BoundEmbyID != "" {
			path := c.FullPath()
			base := group.BasePath()
			read := c.Request.Method == http.MethodGet && (path == base || path == base+"/children" || path == base+"/directories") || c.Request.Method == http.MethodPost && path == base+"/refresh"
			if !read {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "当前通过关联账号登录，仅主账号本人可修改个人网盘、子账号和关联设置"})
				return
			}
		}
		c.Next()
	})
	userID := func(c *gin.Context) string { value, _ := c.Get("portal_user"); return value.(model.PortalUser).ID }
	group.GET("/children", func(c *gin.Context) {
		v, err := s.Children(c.Request.Context(), userID(c))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, v)
	})
	group.POST("/children", func(c *gin.Context) {
		var input service.ChildCreateInput
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "子账号参数无效"})
			return
		}
		if err := s.CreateChild(c.Request.Context(), userID(c), input); err != nil {
			fail(c, err)
			return
		}
		v, err := s.Children(c.Request.Context(), userID(c))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, v)
	})
	group.POST("/children/:childID", func(c *gin.Context) {
		var input service.ChildActionInput
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "子账号操作无效"})
			return
		}
		if err := s.ChildAction(c.Request.Context(), userID(c), c.Param("childID"), input); err != nil {
			fail(c, err)
			return
		}
		v, err := s.Children(c.Request.Context(), userID(c))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, v)
	})
	group.GET("", func(c *gin.Context) {
		view, err := s.CurrentView(c.Request.Context(), userID(c))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, sessionPlaybackView(c, view))
	})
	group.POST("/refresh", func(c *gin.Context) {
		if err := s.SyncUser(c.Request.Context(), userID(c)); err != nil {
			fail(c, err)
			return
		}
		// 个人网盘诊断超时仍可返回本次播放状态和已有快照。
		_ = s.CheckPersonalDrive(c.Request.Context(), userID(c))
		c.JSON(200, sessionPlaybackView(c, s.View(userID(c))))
	})
	group.POST("/qrcode", func(c *gin.Context) {
		var input struct {
			Replace    bool   `json:"replace"`
			AccountID  string `json:"accountId"`
			Revision   uint64 `json:"revision"`
			ClientType string `json:"clientType"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "扫码参数无效"})
			return
		}
		qr, err := s.CreateQR(c.Request.Context(), userID(c), service.MemberQRInput{Replace: input.Replace, AccountID: input.AccountID, Revision: input.Revision, ClientType: input.ClientType})
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"qrId": qr.ID, "qrcode": qr.ImageURL, "expiresAt": qr.ExpiresAt})
	})
	group.GET("/qrcode/status", func(c *gin.Context) {
		accountID, present := c.GetQuery("accountId")
		// Empty is the explicit initial-login account reference.
		if !present {
			_, present = c.Request.URL.Query()["accountId"]
		}
		if !present || accountID != sessionPlaybackView(c, s.View(userID(c))).AccountID {
			fail(c, service.ErrAccountChanged)
			return
		}
		status, err := s.PollQR(c.Request.Context(), userID(c), c.Query("qrId"))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"status": status, "playback": sessionPlaybackView(c, s.View(userID(c)))})
	})
	group.POST("/drive-change", func(c *gin.Context) {
		var input struct {
			Cancel bool `json:"cancel"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "参数无效"})
			return
		}
		if err := s.FinishDriveChange(c.Request.Context(), userID(c), input.Cancel); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, sessionPlaybackView(c, s.View(userID(c))))
	})
	group.POST("/disconnect", func(c *gin.Context) {
		if err := s.Suspend(c.Request.Context(), userID(c)); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, sessionPlaybackView(c, s.View(userID(c))))
	})
	group.POST("/directory", func(c *gin.Context) {
		var input service.MemberDirectoryInput
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "目录参数无效"})
			return
		}
		if err := s.SetPersonalDirectory(c.Request.Context(), userID(c), input); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, sessionPlaybackView(c, s.View(userID(c))))
	})
	group.GET("/directories", func(c *gin.Context) {
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		revision, revisionErr := strconv.ParseUint(c.Query("revision"), 10, 64)
		if err != nil || revisionErr != nil {
			c.JSON(400, gin.H{"error": "目录参数无效"})
			return
		}
		page, err := s.PersonalDirectories(c.Request.Context(), userID(c), service.MemberDirectoryInput{AccountID: c.Query("accountId"), Revision: revision, DirectoryID: c.DefaultQuery("cid", "0")}, offset)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, page)
	})
	group.POST("/use-personal", func(c *gin.Context) {
		if err := s.UsePersonalDrive(c.Request.Context(), userID(c)); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, sessionPlaybackView(c, s.View(userID(c))))
	})
	foreign := admin.Group("/members/foreign-server", guard, PortalAdminOnly())
	foreign.GET("", func(c *gin.Context) {
		summary, err := s.ForeignServerSummary(c.Request.Context())
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(http.StatusOK, summary)
	})
	foreign.POST("/archive", func(c *gin.Context) {
		confirm := archiveServerConfirmation(c.Request.Body)
		if confirm == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请确认当前 Emby 服务编号"})
			return
		}
		result, err := s.ArchiveForeignServers(c.Request.Context(), confirm)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	manage := admin.Group("/member-playback", guard)
	members := admin.Group("/members", guard, PortalAdminOnly())
	registerMemberBindings(group, members, s, fail)
	registerMemberDetails(members, s, fail)
	registerMemberProxyPlayback(members, s, fail)
	registerMemberDeletion(manage, s, fail)
	registerMemberProxyPlayback(manage, s, fail)
	manage.GET("/device-policy", func(c *gin.Context) {
		c.JSON(200, s.UserPlayback.DevicePolicy())
	})
	manage.POST("/device-policy", func(c *gin.Context) {
		var input model.PlaybackDevicePolicy
		if c.ShouldBindJSON(&input) != nil || input.Mode == "" || input.SilenceSeconds == 0 {
			c.JSON(400, gin.H{"error": "播放设备策略参数无效"})
			return
		}
		if err := s.UserPlayback.ConfigureDevicePolicy(c.Request.Context(), input); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, s.UserPlayback.DevicePolicy())
	})
	manage.POST("/refresh", func(c *gin.Context) {
		s.RequestDriveRefresh()
		c.JSON(202, gin.H{"members": s.DriveStatuses()})
	})
	manage.GET("/drive-status", func(c *gin.Context) {
		c.JSON(200, gin.H{"members": s.DriveStatuses()})
	})
	manage.GET("/personal-drives", func(c *gin.Context) {
		c.JSON(200, gin.H{"drives": s.PersonalDriveStatuses()})
	})
	manage.POST("/personal-drives/:id/check", func(c *gin.Context) {
		if err := s.CheckPersonalDrive(c.Request.Context(), c.Param("id")); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"drives": s.PersonalDriveStatuses()})
	})
	manage.GET("/settings", func(c *gin.Context) {
		var proxy service.EmbyProxyStatus
		if s.ProxyStatus != nil {
			proxy = s.ProxyStatus()
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "proxy": proxy})
	})
	editMember := func(c *gin.Context) {
		var in service.MemberEditInput
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "用户设置无效"})
			return
		}
		if err := s.EditMember(c.Request.Context(), c.Param("id"), in); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()})
	}
	manage.POST("/:id/settings", editMember)
	members.POST("/:id/settings", editMember)
	manage.POST("/:id/child-limit", func(c *gin.Context) {
		var input struct {
			Limit *int `json:"limit"`
		}
		if c.ShouldBindJSON(&input) != nil || input.Limit == nil {
			c.JSON(400, gin.H{"error": "请填写子账号配额"})
			return
		}
		if err := s.SetChildLimit(c.Request.Context(), c.Param("id"), *input.Limit); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()})
	})
	listMembers := func(c *gin.Context) {
		members, err := s.AdminMemberDirectory(c.Request.Context())
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": members})
	}
	manage.GET("/users", listMembers)
	members.GET("/users", listMembers)
	poolAccounts := func(c *gin.Context, result gin.H) {
		views, err := s.PoolAccountOptions(c.Request.Context())
		if err != nil {
			poolFail(c, err)
			return
		}
		result["accounts"] = views
		c.JSON(http.StatusOK, result)
	}
	manage.GET("/accounts", func(c *gin.Context) { poolAccounts(c, gin.H{}) })
	manage.GET("/playback-sessions", func(c *gin.Context) {
		c.JSON(200, gin.H{"sessions": s.UserPlaybackSessions(), "devicePolicy": s.UserPlayback.DevicePolicy(), "serverTime": time.Now().UnixMilli()})
	})
	manage.POST("/playback-sessions/:key/release", func(c *gin.Context) {
		var input struct {
			Generation uint64 `json:"generation"`
		}
		if c.ShouldBindJSON(&input) != nil || input.Generation == 0 {
			c.JSON(400, gin.H{"error": "播放会话版本无效"})
			return
		}
		if err := s.ReleaseUserPlayback(c.Request.Context(), c.Param("key"), input.Generation); err != nil {
			if errors.Is(err, service.ErrAccountChanged) {
				c.JSON(409, gin.H{"error": "播放会话已变化，请刷新后重试"})
			} else {
				c.JSON(500, gin.H{"error": "播放占用释放未确认，请刷新检查后重试"})
			}
			return
		}
		c.JSON(200, gin.H{"sessions": s.UserPlaybackSessions(), "serverTime": time.Now().UnixMilli()})
	})
	manage.GET("/pool", func(c *gin.Context) {
		poolAccounts(c, gin.H{"settings": s.Pool.Settings()})
	})
	manage.POST("/pool", func(c *gin.Context) {
		var input struct {
			model.PlaybackPoolSettings
			RelayMode *string `json:"ed2kRelayMode"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "池设置无效"})
			return
		}
		if input.RelayMode != nil {
			input.ED2KRelayMode = *input.RelayMode
			if input.ED2KRelayMode == "" {
				input.ED2KRelayMode = "prefer_pool"
			}
		}
		if err := s.ConfigurePool(c.Request.Context(), input.PlaybackPoolSettings); err != nil {
			poolFail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Pool.Settings()})
	})
	manage.POST("/pool/:accountID", func(c *gin.Context) {
		var input struct {
			Mode string `json:"mode"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "池状态无效"})
			return
		}
		found := false
		for _, a := range s.AccountOptions() {
			if a.ID == c.Param("accountID") {
				found = true
				break
			}
		}
		if !found {
			c.JSON(404, gin.H{"error": "池账号不存在"})
			return
		}
		if err := s.Pool.SetMode(c.Request.Context(), c.Param("accountID"), input.Mode); err != nil {
			poolFail(c, err)
			return
		}
		poolAccounts(c, gin.H{})
	})
	manage.POST("/pool/:accountID/ed2k-relay", func(c *gin.Context) {
		var input struct {
			Enabled  *bool   `json:"enabled"`
			Revision *uint64 `json:"revision"`
		}
		if c.ShouldBindJSON(&input) != nil || input.Enabled == nil {
			c.JSON(400, gin.H{"error": "中转设置无效"})
			return
		}
		if err := s.SetED2KRelay(c.Request.Context(), c.Param("accountID"), *input.Enabled, input.Revision); err != nil {
			poolFail(c, err)
			return
		}
		poolAccounts(c, gin.H{})
	})
	manage.POST("/pool/:accountID/ed2k-relay/retry-cleanup", func(c *gin.Context) {
		var input struct {
			Revision *uint64 `json:"revision"`
		}
		if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(400, gin.H{"error": "清理重试参数无效"})
			return
		}
		retried, skipped, err := s.RetryPoolCleanup(c.Request.Context(), c.Param("accountID"), input.Revision)
		if err != nil {
			poolFail(c, err)
			return
		}
		poolAccounts(c, gin.H{"retried": retried, "skipped": skipped})
	})
	manage.POST("/pool/:accountID/check", func(c *gin.Context) {
		if err := s.CheckPoolAccount(c.Request.Context(), c.Param("accountID")); err != nil {
			poolFail(c, err)
			return
		}
		poolAccounts(c, gin.H{})
	})
	manage.POST("/:id/sync", func(c *gin.Context) {
		if err := s.CheckUserPlayback(c.Request.Context(), c.Param("id")); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()})
	})
	manage.POST("/:id/source", func(c *gin.Context) {
		var input struct {
			Source    string `json:"source"`
			AccountID string `json:"accountId"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "播放方式格式无效"})
			return
		}
		if err := s.SetSource(c.Request.Context(), c.Param("id"), input.Source, input.AccountID); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()})
	})
	manage.GET("", func(c *gin.Context) { c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()}) })
	manage.GET("/libraries", func(c *gin.Context) {
		libraries, err := s.Libraries(c.Request.Context())
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"libraries": libraries})
	})
	manage.POST("/registration-settings", func(c *gin.Context) {
		var input struct {
			LibraryIDs []string `json:"libraryIds"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "注册媒体库设置无效"})
			return
		}
		if err := s.SetRegistrationLibraries(c.Request.Context(), input.LibraryIDs); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings()})
	})
	manage.POST("", func(c *gin.Context) {
		var input struct {
			AllowDownload *bool   `json:"allowDownload"`
			PublicURL     *string `json:"publicUrl"`
		}
		if c.ShouldBindJSON(&input) != nil || input.AllowDownload == nil {
			c.JSON(400, gin.H{"error": "下载设置格式无效"})
			return
		}
		if err := s.SetPlaybackSettings(c.Request.Context(), *input.AllowDownload, input.PublicURL); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"settings": s.Settings(), "members": s.AdminMembers()})
	})

}

// 归档确认只接受一个精确命名的字段，拒绝重复键、大小写别名及尾随内容。
func archiveServerConfirmation(body io.Reader) string {
	d := json.NewDecoder(body)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	if tok, err := d.Token(); err != nil || tok != "confirmServerId" {
		return ""
	}
	var id string
	if err := d.Decode(&id); err != nil {
		return ""
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return ""
	}
	if _, err := d.Token(); err != io.EOF {
		return ""
	}
	return id
}
