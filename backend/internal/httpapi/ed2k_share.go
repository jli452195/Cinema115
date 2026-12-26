package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func RegisterED2KShare(admin *gin.RouterGroup, share *service.ED2KShareService) {
	group := admin.Group("/p115/ed2k-share")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10)
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "20"))
		offset, offsetErr := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if limitErr != nil || offsetErr != nil || limit < 1 || limit > 50 || offset < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "分页参数无效"})
			return
		}
		state, err := share.State(c.Request.Context(), limit, offset)
		if err != nil {
			ed2kShareError(c, err)
			return
		}
		c.JSON(http.StatusOK, state)
	})
	group.POST("/tasks", func(c *gin.Context) {
		var input service.ED2KShareInput
		if err := decodeStrictJSON(c.Request.Body, &input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "ED2K 输入无效或请求体过大"})
			return
		}
		task, err := share.Submit(c.Request.Context(), input)
		if err != nil {
			ed2kShareError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"task": task})
	})
	group.DELETE("/tasks/:id", func(c *gin.Context) {
		var revision *int64
		if raw, ok := c.GetQuery("revision"); ok {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "任务修订号无效，请刷新后再试"})
				return
			}
			revision = &v
		}
		if err := share.Delete(c.Request.Context(), c.Param("id"), revision); err != nil {
			ed2kShareError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/tasks/:id", func(c *gin.Context) {
		task, err := share.Task(c.Request.Context(), c.Param("id"))
		if err != nil {
			ed2kShareError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"task": task})
	})
	for _, action := range []string{"retry", "publish-ready"} {
		group.POST("/tasks/:id/"+action, func(c *gin.Context) {
			var input struct {
				Revision int64 `json:"revision"`
			}
			if err := decodeStrictJSON(c.Request.Body, &input); err != nil || input.Revision < 1 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "任务修订号无效，请刷新后再试"})
				return
			}
			change := share.Retry
			if action == "publish-ready" {
				change = share.PublishReady
			}
			task, err := change(c.Request.Context(), c.Param("id"), input.Revision)
			if err != nil {
				ed2kShareError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, gin.H{"task": task})
		})
	}
}

func ed2kShareError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": "ED2K 分享任务不存在"})
	case errors.Is(err, storage.ErrED2KShareRequestConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "request_conflict"})
	case errors.Is(err, service.ErrED2KShareNotReady):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "setup_not_ready"})
	case errors.Is(err, service.ErrED2KShareActive):
		c.JSON(http.StatusConflict, gin.H{"error": "任务正在执行中，请等待当前步骤结束后再删除", "code": "task_conflict"})
	case errors.Is(err, service.ErrED2KShareConflict), errors.Is(err, storage.ErrED2KShareRevision):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "task_conflict"})
	case errors.Is(err, service.ErrGenerationInput):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "暂时无法处理 ED2K 分享任务，请稍后重试"})
	}
}
