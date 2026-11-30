package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"strm115/backend/internal/mediaquality"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func RegisterMediaQuality(admin *gin.RouterGroup, quality service.MediaQuality) {
	group := admin.Group("/media-quality")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		out, err := quality.Settings(c.Request.Context())
		if err != nil {
			mediaQualityError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	group.PUT("", func(c *gin.Context) {
		var input struct {
			ExpectedRevision *int64              `json:"expectedRevision"`
			Policy           mediaquality.Policy `json:"policy"`
		}
		if err := decodeStrictJSON(c.Request.Body, &input); err != nil || input.ExpectedRevision == nil {
			mediaQualityError(c, service.ErrMediaQualityInput)
			return
		}
		out, err := quality.Save(c.Request.Context(), input.Policy, *input.ExpectedRevision)
		if err != nil {
			mediaQualityError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	group.POST("/preview", func(c *gin.Context) {
		var input service.MediaQualityPreviewInput
		if err := decodeStrictJSON(c.Request.Body, &input); err != nil {
			mediaQualityError(c, service.ErrMediaQualityInput)
			return
		}
		out, err := quality.Preview(c.Request.Context(), input)
		if err != nil {
			mediaQualityError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
}

func mediaQualityError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrMediaQualityInput):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, storage.ErrMediaQualityRevision):
		c.JSON(http.StatusConflict, gin.H{"error": "版本评分配置已更新，请重新读取"})
	case errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "版本评分请求超时，请重试"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "版本评分暂时不可用，请重试"})
	}
}
