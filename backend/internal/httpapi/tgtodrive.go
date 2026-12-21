package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/tgtodrive"
	"strm115/backend/internal/service"
)

func RegisterTgtoDrive(admin *gin.RouterGroup, s *service.TgtoDriveService, logs *service.GenerationLogs) {
	group := admin.Group("/tgtodrive")
	group.Use(operationLogs(logs, "搜索", "TgtoDrive", map[string]string{
		group.BasePath() + "/search":      "资源搜索",
		group.BasePath() + "/search-test": "搜索测试",
		group.BasePath() + "/unlock":      "获取分享链接",
	}))
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
		c.Next()
	})
	respond := func(c *gin.Context, result any, err error) {
		if err == nil {
			c.JSON(http.StatusOK, result)
			return
		}
		status, message := http.StatusBadGateway, tgtodrive.ErrUpstream.Error()
		var conflict service.TgtoDriveConflict
		switch {
		case errors.Is(err, tgtodrive.ErrInput):
			status, message = http.StatusBadRequest, err.Error()
		case errors.Is(err, tgtodrive.ErrUnauthorized), errors.Is(err, tgtodrive.ErrAuth), errors.As(err, &conflict):
			status, message = http.StatusConflict, err.Error()
		case errors.Is(err, context.DeadlineExceeded):
			status, message = http.StatusGatewayTimeout, "TgtoDrive 请求超时"
		}
		c.JSON(status, gin.H{"error": message})
	}
	bind := func(c *gin.Context, in any) bool {
		if decodeStrictJSON(c.Request.Body, in) != nil {
			respond(c, nil, tgtodrive.ErrInput)
			return false
		}
		return true
	}
	group.GET("/config", func(c *gin.Context) { c.JSON(http.StatusOK, s.View()) })
	group.POST("/config", func(c *gin.Context) {
		var in service.TgtoDriveConfigInput
		if bind(c, &in) {
			view, err := s.Configure(c.Request.Context(), in)
			respond(c, view, err)
		}
	})
	group.DELETE("/config", func(c *gin.Context) {
		view, err := s.Clear()
		respond(c, view, err)
	})
	group.POST("/verify", func(c *gin.Context) {
		view, err := s.Verify(c.Request.Context())
		respond(c, view, err)
	})
	group.POST("/search-test", func(c *gin.Context) {
		var in tgtodrive.SearchInput
		if bind(c, &in) {
			items, err := s.SearchTest(c.Request.Context(), in)
			respond(c, gin.H{"count": len(items), "items": items}, err)
		}
	})
	group.POST("/search", func(c *gin.Context) {
		var in tgtodrive.SearchInput
		if bind(c, &in) {
			view, err := s.Search(c.Request.Context(), in)
			c.Set("operationLogSummary", fmt.Sprintf("找到 %d 条资源", len(view.Items)))
			respond(c, view, err)
		}
	})
	group.POST("/unlock", func(c *gin.Context) {
		var in service.TgtoDriveUnlockInput
		if bind(c, &in) {
			view, err := s.Unlock(c.Request.Context(), in)
			c.Set("operationLogCached", view.Cached)
			respond(c, view, err)
		}
	})
}
