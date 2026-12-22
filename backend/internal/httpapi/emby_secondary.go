package httpapi

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"strm115/backend/internal/service"
)

func RegisterSecondaryEmby(admin *gin.RouterGroup, s *service.SecondaryEmbyService) {
	g := admin.Group("/emby/secondaries")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		c.Next()
	})
	list := func(c *gin.Context) { c.JSON(200, gin.H{"secondaries": s.List()}) }
	g.GET("", list)
	g.POST("/test", func(c *gin.Context) {
		var in struct {
			ID     string `json:"id"`
			URL    string `json:"url"`
			APIKey string `json:"apiKey"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "副 Emby 连接参数无效"})
			return
		}
		v, err := s.Test(c.Request.Context(), in.ID, in.URL, in.APIKey)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"serverId": v.ID, "serverName": v.Name, "version": v.Version})
	})
	save := func(c *gin.Context) {
		var in service.SecondaryEmbyInput
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "副 Emby 设置格式无效"})
			return
		}
		id, err := s.Save(c.Request.Context(), c.Param("id"), in)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		items := s.List()
		for _, v := range items {
			if v.ID == id {
				c.JSON(200, gin.H{"secondary": v, "secondaries": items})
				return
			}
		}
		c.JSON(409, gin.H{"error": "副 Emby 配置已变化"})
	}
	g.POST("", save)
	g.PATCH("/:id", save)
	g.DELETE("/:id", func(c *gin.Context) {
		if err := s.Delete(c.Request.Context(), c.Param("id")); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		list(c)
	})
	g.GET("/:id/users", func(c *gin.Context) {
		v, users, err := s.Users(c.Request.Context(), c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"serverId": v.ServerID, "serverName": v.ServerName, "users": users})
	})
	g.DELETE("/:id/direct-links", func(c *gin.Context) {
		if err := s.ClearDirectLinks(c.Param("id")); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		list(c)
	})
}
