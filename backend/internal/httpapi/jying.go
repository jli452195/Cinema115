package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/jying"
	"strm115/backend/internal/service"
)

type JyingSearcher interface {
	View() service.JyingConfigView
	Configure(context.Context, service.JyingConfigInput) (service.JyingConfigView, error)
	Clear(context.Context) (service.JyingConfigView, error)
	Stats(context.Context) (service.JyingCheckinStats, error)
	Checkin(context.Context) (service.JyingCheckinResult, error)
	Search(context.Context, service.JyingSearchInput) (service.JyingSearchResult, error)
}

func RegisterJying(admin *gin.RouterGroup, s JyingSearcher, tmdb TMDBReader) {
	group := admin.Group("/jying")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		timeout := 25 * time.Second
		if c.FullPath() == group.BasePath()+"/search" {
			timeout = time.Minute
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	group.GET("/config", func(c *gin.Context) { c.JSON(http.StatusOK, s.View()) })
	group.POST("/config", func(c *gin.Context) {
		var input service.JyingConfigInput
		if decodeStrictJSON(c.Request.Body, &input) != nil {
			jyingError(c, jying.ErrInput)
			return
		}
		view, err := s.Configure(c.Request.Context(), input)
		jyingResponse(c, view, err)
	})
	group.DELETE("/config", func(c *gin.Context) {
		view, err := s.Clear(c.Request.Context())
		jyingResponse(c, view, err)
	})
	group.GET("/checkin", func(c *gin.Context) {
		stats, err := s.Stats(c.Request.Context())
		jyingResponse(c, stats, err)
	})
	group.POST("/checkin", func(c *gin.Context) {
		result, err := s.Checkin(c.Request.Context())
		jyingResponse(c, result, err)
	})
	group.POST("/search", func(c *gin.Context) {
		var input service.JyingSearchInput
		if decodeStrictJSON(c.Request.Body, &input) != nil {
			jyingError(c, jying.ErrInput)
			return
		}
		input.Details = tmdb.Details
		result, err := s.Search(c.Request.Context(), input)
		jyingResponse(c, result, err)
	})
}

func jyingResponse(c *gin.Context, result any, err error) {
	if err != nil {
		jyingError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// 客户端、存储和 TMDB 错误都以固定文案对外返回，避免泄露上游响应、路径和凭据。
func jyingError(c *gin.Context, err error) {
	status, code, message := http.StatusBadGateway, "UPSTREAM_ERROR", jying.ErrUpstream.Error()
	var limit *jying.LimitError
	retry, until := 0, ""
	switch {
	case errors.Is(err, jying.ErrInput):
		status, code, message = http.StatusBadRequest, "INVALID_INPUT", jying.ErrInput.Error()
	case errors.Is(err, jying.ErrNotConfigured):
		status, code, message = http.StatusConflict, "NOT_CONFIGURED", jying.ErrNotConfigured.Error()
	case errors.Is(err, jying.ErrUnauthorized):
		status, code, message = http.StatusConflict, "UNAUTHORIZED", jying.ErrUnauthorized.Error()
	case errors.Is(err, jying.ErrDisabled):
		status, code, message = http.StatusConflict, "KEY_DISABLED", jying.ErrDisabled.Error()
	case errors.As(err, &limit):
		status, code, message = http.StatusTooManyRequests, "RATE_LIMITED", limit.Error()
		if limit.Cooldown {
			code = "COOLDOWN"
		}
		retry = max(1, int(math.Ceil(time.Until(limit.Until).Seconds())))
		until = limit.Until.UTC().Format(time.RFC3339Nano)
		c.Header("Retry-After", strconv.Itoa(retry))
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = http.StatusGatewayTimeout, "TIMEOUT", "聚影请求超时，请稍后重试"
		var timeout *jying.TimeoutError
		switch {
		case errors.As(err, &timeout):
			message = timeout.Error()
		case errors.Is(err, service.ErrJyingWaitTimeout):
			message = "聚影请求排队超时，请稍后重试"
		case errors.Is(err, service.ErrJyingMetadataTimeout):
			message = "读取 TMDB 详情超时，请检查 TMDB 网络设置后重试"
		}
	}
	c.JSON(status, gin.H{"error": message, "code": code, "retryAfterSeconds": retry, "cooldownUntil": until})
}
