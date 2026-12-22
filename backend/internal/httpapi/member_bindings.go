package httpapi

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

func sessionPlaybackView(c *gin.Context, v service.MemberPlaybackView) service.MemberPlaybackView {
	user := c.MustGet("portal_user").(model.PortalUser)
	v.LoggedInViaBinding = user.BoundEmbyID != ""
	v.CanManageBindings = v.CanManageBindings && !v.LoggedInViaBinding
	v.CanBindEmby = v.CanBindEmby && !v.LoggedInViaBinding
	return v
}

func registerMemberBindings(me, admin *gin.RouterGroup, s *service.MemberPlaybackService, fail func(*gin.Context, error)) {
	save := func(adminMode bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			id := c.Param("id")
			if !adminMode {
				u := c.MustGet("portal_user").(model.PortalUser)
				id = u.ID
			}
			ctx := c.Request.Context()
			var b model.MemberEmbyBinding
			var err error
			if c.Request.Method == http.MethodPost {
				if adminMode {
					var in struct {
						ServerID             string `json:"serverId"`
						EmbyUserID           string `json:"embyUserId"`
						LoginAllowed         bool   `json:"loginAllowed"`
						ConfirmPersonalShare bool   `json:"confirmPersonalShare"`
					}
					if c.ShouldBindJSON(&in) != nil || in.EmbyUserID == "" {
						c.JSON(400, gin.H{"error": "请选择要关联的 Emby 账号"})
						return
					}
					b, err = s.BindEmbyAccount(ctx, id, in.EmbyUserID, in.LoginAllowed, in.ConfirmPersonalShare, in.ServerID)
				} else {
					var in struct {
						ServerID     string `json:"serverId"`
						Username     string `json:"username"`
						Password     string `json:"password"`
						LoginAllowed bool   `json:"loginAllowed"`
					}
					if c.ShouldBindJSON(&in) != nil {
						c.JSON(400, gin.H{"error": "请输入 Emby 用户名和密码"})
						return
					}
					b, err = s.BindEmbyWithPassword(ctx, id, in.Username, in.Password, in.LoginAllowed, in.ServerID)
				}
			} else {
				var in struct {
					LoginAllowed *bool `json:"loginAllowed"`
				}
				if c.Request.Method == http.MethodPatch && (c.ShouldBindJSON(&in) != nil || in.LoginAllowed == nil) {
					c.JSON(400, gin.H{"error": "请指定是否允许登录个人中心"})
					return
				}
				change := s.ChangeEmbyBinding
				if !adminMode {
					change = s.ChangePersonalEmbyBinding
				}
				b, err = change(ctx, id, c.Param("serverId"), c.Param("embyUserId"), in.LoginAllowed)
			}
			if err != nil {
				fail(c, err)
				return
			}
			if !adminMode {
				c.JSON(200, sessionPlaybackView(c, s.View(id)))
				return
			}
			result := gin.H{"members": s.AdminMembers(), "settings": s.Settings()}
			if c.Request.Method != http.MethodDelete {
				result["binding"] = b
			}
			c.JSON(200, result)
		}
	}
	register := func(routes *gin.RouterGroup, handler gin.HandlerFunc) {
		routes.POST("", handler)
		routes.PATCH("/:serverId/:embyUserId", handler)
		routes.DELETE("/:serverId/:embyUserId", handler)
	}
	register(me.Group("/bindings"), save(false))
	register(admin.Group("/:id/bindings"), save(true))
}
