package httpapi

import (
	"strings"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
)

func registerMemberDetails(members *gin.RouterGroup, s *service.MemberPlaybackService, fail func(*gin.Context, error)) {
	members.PATCH("/:id/note", func(c *gin.Context) {
		var in struct {
			Note *string `json:"note"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Note == nil {
			c.JSON(400, gin.H{"error": "请填写备注或传入空字符串清除备注"})
			return
		}
		id := c.Param("id")
		note, err := s.SetMemberNote(c.Request.Context(), id, *in.Note)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"userId": id, "note": note, "members": s.AdminMembers(), "settings": s.Settings()})
	})
	members.GET("/emby-libraries", func(c *gin.Context) {
		view, err := s.MemberLibraries(c.Request.Context(), c.Query("serverId"), c.Query("embyUserId"), nil)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, view)
	})
	members.PATCH("/emby-libraries", func(c *gin.Context) {
		var in struct {
			ServerID     string   `json:"serverId"`
			EmbyUserID   string   `json:"embyUserId"`
			All          *bool    `json:"all"`
			EnabledGUIDs []string `json:"enabledGuids"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "媒体库设置格式无效"})
			return
		}
		if strings.TrimSpace(in.ServerID) == "" {
			c.JSON(400, gin.H{"error": "缺少目标 Emby 服务编号，请刷新后重试"})
			return
		}
		if in.All == nil || !*in.All && in.EnabledGUIDs == nil {
			c.JSON(400, gin.H{"error": "请明确指定可见媒体库"})
			return
		}
		view, err := s.MemberLibraries(c.Request.Context(), in.ServerID, in.EmbyUserID, &service.MemberLibrarySelection{All: *in.All, EnabledGUIDs: in.EnabledGUIDs})
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, view)
	})
}
