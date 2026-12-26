package httpapi

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

// 只注册在管理员路由下。返回显式视图，避免透传私有检查点或上游错误。
func RegisterED2KRelay(admin *gin.RouterGroup, s *service.ED2KRelayService) {
	g := admin.Group("/p115/ed2k-relay/jobs")
	g.GET("", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		limit, e1 := strconv.Atoi(c.DefaultQuery("limit", "20"))
		offset, e2 := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if e1 != nil || e2 != nil {
			c.JSON(400, gin.H{"error": "分页参数无效"})
			return
		}
		jobs, more, err := s.List(c.Request.Context(), c.Query("sourceModule"), c.Query("status"), limit, offset)
		if errors.Is(err, service.ErrGenerationInput) {
			c.JSON(400, gin.H{"error": "中转筛选或分页参数无效"})
			return
		}
		if err != nil {
			c.JSON(500, gin.H{"error": "读取中转任务失败"})
			return
		}
		c.JSON(200, gin.H{"jobs": jobs, "hasMore": more})
	})
	g.POST("/:id/retry", func(c *gin.Context) {
		j, err := s.Retry(c.Request.Context(), c.Param("id"))
		switch {
		case errors.Is(err, storage.ErrNotFound):
			c.JSON(404, gin.H{"error": "中转任务不存在"})
		case errors.Is(err, storage.ErrED2KRelayConflict), errors.Is(err, service.ErrAccountChanged):
			c.JSON(409, gin.H{"error": "任务状态或账号不允许重试，请核对原任务"})
		case err != nil:
			c.JSON(500, gin.H{"error": "重新安排中转核对失败"})
		default:
			c.JSON(200, gin.H{"job": s.View(j)})
		}
	})
	g.DELETE("/:id", func(c *gin.Context) {
		err := s.Delete(c.Request.Context(), c.Param("id"))
		switch {
		case errors.Is(err, storage.ErrNotFound):
			c.JSON(404, gin.H{"error": "中转任务不存在"})
		case errors.Is(err, storage.ErrED2KRelayConflict):
			c.JSON(409, gin.H{"error": "请等待任务结束、临时目录清理完成并关闭，且补集、分享或 STRM 任务已处理回执后再删除"})
		case err != nil:
			c.JSON(500, gin.H{"error": "删除中转任务失败"})
		default:
			c.Status(204)
		}
	})
	g.POST("/:id/dismiss", func(c *gin.Context) {
		j, err := s.Dismiss(c.Request.Context(), c.Param("id"))
		switch {
		case errors.Is(err, storage.ErrNotFound):
			c.JSON(404, gin.H{"error": "中转任务不存在"})
		case errors.Is(err, storage.ErrED2KRelayConflict):
			c.JSON(409, gin.H{"error": "仅待核对状态的中转任务支持放弃并清理"})
		case err != nil:
			c.JSON(500, gin.H{"error": "放弃中转任务失败"})
		default:
			c.JSON(200, gin.H{"job": s.View(j)})
		}
	})
}
