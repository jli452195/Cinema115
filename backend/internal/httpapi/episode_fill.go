package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

// 仅省略字段代表全选，显式 null 不得扩大提交范围。
type fillSelection []model.EpisodeKey

func (v *fillSelection) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return errors.New("所选季集必须是数组")
	}
	return decodeStrictJSON(bytes.NewReader(data), (*[]model.EpisodeKey)(v))
}

func episodeFillError(c *gin.Context, err error) {
	var input *service.EpisodeFillError
	if errors.As(err, &input) {
		status := http.StatusBadRequest
		switch input.Code {
		case "plan_expired", "config_changed", "missing_changed", "numbering_changed", "already_in_flight", "request_conflict", "job_active":
			status = http.StatusConflict
		case "setup_not_ready", "empty_selection":
			status = http.StatusUnprocessableEntity
		}
		c.JSON(status, gin.H{"error": input.Message, "code": input.Code})
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(404, gin.H{"error": "补集任务不存在", "code": "job_not_found"})
		return
	}
	c.JSON(500, gin.H{"error": "补集请求暂时无法完成，请稍后核对任务", "code": "internal_error"})
}

func RegisterEpisodeFill(admin *gin.RouterGroup, s *service.EpisodeFillService) {
	g := admin.Group("", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	tv := g.Group("/library/tv/:id/episode-fill")
	request := func(c *gin.Context, out any, limit int64) (int, bool) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id < 1 || id >= 1<<31 || out != nil && decodeStrictJSON(http.MaxBytesReader(c.Writer, c.Request.Body, limit), out) != nil {
			c.JSON(400, gin.H{"error": "剧集编号、请求参数或内容长度无效", "code": "invalid_request"})
			return 0, false
		}
		return id, true
	}
	tv.POST("/plan", func(c *gin.Context) {
		var input service.EpisodeFillInput
		id, ok := request(c, &input, 8<<20)
		if !ok {
			return
		}
		plan, err := s.Plan(c.Request.Context(), id, input)
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(200, gin.H{"plan": plan})
	})
	tv.POST("/probe", func(c *gin.Context) {
		var in service.EpisodeFillProbeInput
		id, ok := request(c, &in, 8<<20)
		if !ok {
			return
		}
		p, err := s.Probe(c.Request.Context(), id, in)
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(200, gin.H{"plan": p})
	})
	tv.POST("/apply", func(c *gin.Context) {
		var input struct {
			service.EpisodeFillSelection
			SelectedEpisodes fillSelection `json:"selectedEpisodes"`
		}
		id, ok := request(c, &input, 512<<10)
		if !ok {
			return
		}
		input.EpisodeFillSelection.SelectedEpisodes = input.SelectedEpisodes
		job, err := s.Apply(c.Request.Context(), id, input.EpisodeFillSelection)
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(202, gin.H{"job": job})
	})
	tv.GET("/jobs", func(c *gin.Context) {
		id, ok := request(c, nil, 0)
		if !ok {
			return
		}
		limit, err := strconv.Atoi(c.DefaultQuery("limit", "5"))
		if err != nil || limit < 1 {
			c.JSON(400, gin.H{"error": "查询数量应为正整数", "code": "invalid_request"})
			return
		}
		jobs, err := s.List(c.Request.Context(), id, min(limit, 20))
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(200, gin.H{"jobs": jobs})
	})
	g.POST("/episode-fill/jobs/:id/dismiss", func(c *gin.Context) {
		job, err := s.Dismiss(c.Request.Context(), c.Param("id"))
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(200, gin.H{"job": job})
	})
	g.GET("/episode-fill/jobs/:id", func(c *gin.Context) {
		job, err := s.Get(c.Request.Context(), c.Param("id"))
		if err != nil {
			episodeFillError(c, err)
			return
		}
		c.JSON(200, gin.H{"job": job})
	})
}
