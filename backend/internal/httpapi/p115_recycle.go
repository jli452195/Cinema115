package httpapi

import (
	"errors"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
)

func (a *p115AccountsAPI) saveRecycleClean(c *gin.Context) {
	var in struct {
		Revision        uint64  `json:"revision"`
		RecycleRevision *uint64 `json:"recycleRevision"`
		Enabled         *bool   `json:"enabled"`
		Cron            *string `json:"cron"`
		Password        string  `json:"password"`
		ClearPassword   bool    `json:"clearPassword"`
	}
	if decodeStrictJSON(c.Request.Body, &in) != nil || in.Revision == 0 || in.RecycleRevision == nil || in.Enabled == nil || in.Cron == nil {
		a.fail(c, service.ErrAccountInput)
		return
	}
	view, err := a.store.UpdateRecycleClean(c.Param("accountID"), service.RecycleCleanSettings{
		Revision: in.Revision, RecycleRevision: in.RecycleRevision, Enabled: *in.Enabled, Cron: *in.Cron, Password: in.Password, ClearPassword: in.ClearPassword,
	})
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(200, gin.H{"recycleClean": view, "accounts": a.store.ManagedList()})
}

func (a *p115AccountsAPI) runRecycleClean(c *gin.Context) {
	var in struct {
		Revision uint64 `json:"revision"`
	}
	if decodeStrictJSON(c.Request.Body, &in) != nil || in.Revision == 0 {
		a.fail(c, service.ErrAccountInput)
		return
	}
	if a.Recycle == nil {
		c.JSON(503, gin.H{"error": "回收站清理服务未启动"})
		return
	}
	view, err := a.Recycle.RunNow(c.Request.Context(), c.Param("accountID"), in.Revision)
	var code int
	switch {
	case err == nil:
		c.JSON(200, gin.H{"recycleClean": view})
		return
	case errors.Is(err, service.ErrRecycleBusy):
		c.JSON(409, gin.H{"error": service.ErrRecycleBusy.Error(), "code": "recycle_clean_busy"})
		return
	case errors.Is(err, p115.ErrRecyclePasswordRequired), errors.Is(err, p115.ErrShareLoginRequired):
		code = 422
	case errors.Is(err, p115.ErrShareThrottled):
		code = 429
	case errors.Is(err, p115.ErrRateQueueFull):
		code = 503
	case errors.Is(err, p115.ErrRecycleCleanFailed):
		code = 502
	default:
		a.fail(c, err)
		return
	}
	c.JSON(code, gin.H{"error": view.LastMessage, "recycleClean": view})
}
