package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

type cloudDownloadSelection struct {
	ProfileID string `json:"profileId"`
	AccountID string `json:"accountId"`
	TargetCID string `json:"targetCID"`
}

// RegisterCloudDownload exposes the administrator-only cloud-download card.
// Task endpoints use the primary account; secondary directory browsing is isolated.
func RegisterCloudDownload(admin *gin.RouterGroup, accounts *service.P115Accounts, settings *service.CloudDownloadSettings, downloads *service.CloudDownloadService, cloud *p115.CloudClient, drive *p115.ShareClient) {
	group := admin.Group("/p115/cloud-download")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		limit := int64(16 << 10)
		if c.Request.URL.Path == "/api/admin/p115/cloud-download/tasks/batch" {
			limit = 256 << 10
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	})
	account := func(c *gin.Context) (service.P115Account, bool) {
		value, err := accounts.Primary(strings.TrimSpace(c.Query("accountId")))
		if err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return service.P115Account{}, false
		}
		return value, true
	}
	fail := func(c *gin.Context, err error) {
		status := http.StatusBadGateway
		if errors.Is(err, p115.ErrCloudInput) {
			status = http.StatusBadRequest
		} else if errors.Is(err, service.ErrGenerationInput) {
			status = http.StatusBadRequest
		} else {
			var upstream *p115.HTTPError
			if errors.As(err, &upstream) {
				status = http.StatusBadGateway
				if upstream.Status == http.StatusUnauthorized || upstream.Status == http.StatusForbidden {
					status = http.StatusConflict
				}
			}
		}
		c.JSON(status, gin.H{"error": err.Error()})
	}
	group.GET("/config", func(c *gin.Context) {
		c.JSON(http.StatusOK, settings.View())
	})
	group.GET("/profiles", func(c *gin.Context) {
		primary, _ := accounts.CloudDownloadPrimary("")
		profiles := settings.Targets()
		views := make([]gin.H, 0, len(profiles))
		for _, profile := range profiles {
			view := cloudDownloadTargetView(profile)
			view["ready"] = primary.ID != "" && profile.AccountID == primary.ID
			views = append(views, view)
		}
		c.JSON(http.StatusOK, gin.H{"accountId": primary.ID, "profiles": views})
	})
	group.POST("/profiles", func(c *gin.Context) {
		var input service.CloudDownloadTarget
		if err := c.ShouldBindJSON(&input); err != nil || input.ID != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "转存配置参数无效"})
			return
		}
		profile, err := settings.SaveTarget(input)
		if err != nil {
			cloudDownloadProfileError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"profile": cloudDownloadTargetView(profile)})
	})
	group.PUT("/profiles/:profileID", func(c *gin.Context) {
		var input service.CloudDownloadTarget
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "转存配置参数无效"})
			return
		}
		input.ID = c.Param("profileID")
		profile, err := settings.SaveTarget(input)
		if err != nil {
			cloudDownloadProfileError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"profile": cloudDownloadTargetView(profile)})
	})
	group.DELETE("/profiles/:profileID", func(c *gin.Context) {
		if err := settings.DeleteTarget(c.Param("profileID")); err != nil {
			cloudDownloadProfileError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.PUT("/config", func(c *gin.Context) {
		var input service.CloudDownloadConfig
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "云下载配置参数无效"})
			return
		}
		value, err := settings.Save(input)
		if err != nil {
			if errors.Is(err, service.ErrAccountInput) {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if errors.Is(err, service.ErrAccountMissing) {
				c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, value)
	})

	paths := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var value service.P115Account
		var ok bool
		if id := c.Param("accountID"); id != "" {
			if err := accounts.ValidateSecondary(id); err != nil {
				c.JSON(400, gin.H{"error": err.Error()})
				return
			}
			var err error
			value, err = accounts.Get(id)
			ok = err == nil && value.Cookie != ""
			if !ok {
				c.JSON(409, gin.H{"error": "小号已删除或未登录"})
			}
		} else {
			value, ok = account(c)
		}
		if !ok {
			return
		}
		cid := strings.TrimSpace(c.DefaultQuery("cid", "0"))
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if err != nil || offset < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "目录分页参数无效"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
		defer cancel()
		page, err := drive.DriveFiles(ctx, cid, offset, value.Cookie)
		if err != nil {
			fail(c, err)
			return
		}
		directories := make([]gin.H, 0, len(page.Files))
		for _, file := range page.Files {
			if file.Directory {
				directories = append(directories, gin.H{"id": file.ID, "name": file.Name})
			}
		}
		c.JSON(http.StatusOK, gin.H{"cid": cid, "directories": directories, "count": page.Count, "offset": page.Offset, "hasMore": offset+len(page.Files) < page.Count})
	}
	group.GET("/paths", paths)
	admin.GET("/p115/accounts/:accountID/paths", paths)

	group.POST("/tasks", func(c *gin.Context) {
		var input struct {
			cloudDownloadSelection
			URL       string `json:"url"`
			RequestID string `json:"requestId"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "云下载链接参数无效"})
			return
		}
		config, ok := resolveCloudDownloadTarget(c, settings, input.cloudDownloadSelection)
		if !ok {
			return
		}
		job, err := downloads.SubmitWithKey(c.Request.Context(), config, input.URL, input.RequestID)
		if err != nil {
			status := http.StatusBadGateway
			var upstream *p115.HTTPError
			var accountErr *service.CloudDownloadAccountError
			switch {
			case errors.As(err, &accountErr):
				cloudDownloadTargetConflict(c, accountErr)
				return
			case errors.Is(err, service.ErrCloudTaskBusy), errors.Is(err, storage.ErrED2KRelayConflict), errors.Is(err, service.ErrAccountChanged):
				status = http.StatusConflict
			case errors.Is(err, p115.ErrCloudInput), errors.Is(err, service.ErrGenerationInput), errors.Is(err, service.ErrAccountInput):
				status = http.StatusBadRequest
			case errors.Is(err, context.DeadlineExceeded):
				status = http.StatusGatewayTimeout
			case errors.Is(err, service.ErrAccountMissing):
				status = http.StatusNotFound
			case errors.As(err, &upstream) && (upstream.Status == http.StatusUnauthorized || upstream.Status == http.StatusForbidden):
				status = http.StatusConflict
			}
			c.JSON(status, gin.H{"accepted": false, "error": service.CloudDownloadErrorMessage(err), "outcomeUncertain": service.CloudDownloadUncertain(err)})
			return
		}
		if job != nil {
			c.JSON(http.StatusAccepted, gin.H{"accepted": true, "queued": true, "relayed": true, "relayJobId": job.ID, "job": job})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"accepted": true})
	})

	group.POST("/tasks/batch", func(c *gin.Context) {
		var input struct {
			cloudDownloadSelection
			URLs      []string `json:"urls"`
			RequestID string   `json:"requestId"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			var oversized *http.MaxBytesError
			if errors.As(err, &oversized) {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "云下载链接内容超过 256 KiB，本次未提交，请减少链接后重试"})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "批量云下载参数无效"})
			return
		}
		config, ok := resolveCloudDownloadTarget(c, settings, input.cloudDownloadSelection)
		if !ok {
			return
		}
		key := ""
		if input.RequestID != "" {
			key = "web-batch:" + input.RequestID
		}
		batch, err := downloads.PrepareBatchWithKey(config, input.URLs, key)
		if err != nil {
			var accountErr *service.CloudDownloadAccountError
			if errors.As(err, &accountErr) {
				cloudDownloadTargetConflict(c, accountErr)
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": service.CloudDownloadErrorMessage(err)})
			return
		}
		c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
		c.Header("X-Accel-Buffering", "no")
		encoder := json.NewEncoder(c.Writer)
		// 批量提交随请求执行，断开连接后不再开始下一组。
		if err := batch.Run(c.Request.Context(), func(event service.CloudDownloadBatchEvent) error {
			if err := encoder.Encode(event); err != nil {
				return err
			}
			c.Writer.Flush()
			return c.Request.Context().Err()
		}); err != nil {
			// 客户端将未完整结束的流视为结果待核对，不追加 JSON 错误或重试写入。
			return
		}
	})

	group.GET("/tasks", func(c *gin.Context) {
		value, ok := account(c)
		if !ok {
			return
		}
		page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
		if err != nil {
			page = 1
		}
		pageSize, err := strconv.Atoi(c.DefaultQuery("pageSize", "30"))
		if err != nil {
			pageSize = 30
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
		defer cancel()
		result, err := cloud.ListTasks(ctx, value.Cookie, page, pageSize, c.Query("stat"))
		if err != nil {
			fail(c, err)
			return
		}
		tasks := make([]gin.H, 0, len(result.Tasks))
		for _, task := range result.Tasks {
			tasks = append(tasks, taskView(task))
		}
		c.JSON(http.StatusOK, gin.H{"tasks": tasks, "total": result.Total, "page": page})
	})
}

func resolveCloudDownloadTarget(c *gin.Context, settings *service.CloudDownloadSettings, selection cloudDownloadSelection) (service.CloudDownloadConfig, bool) {
	profileID := strings.TrimSpace(selection.ProfileID)
	accountID := strings.TrimSpace(selection.AccountID)
	targetCID := strings.TrimSpace(selection.TargetCID)
	if profileID == "" || accountID == "" || targetCID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先选择主账号的下载目录"})
		return service.CloudDownloadConfig{}, false
	}
	cfg, err := settings.ResolveTarget(service.CloudTargetSelection{ProfileID: profileID, AccountID: accountID, TargetCID: targetCID})
	if err != nil {
		cloudDownloadTargetConflict(c, err)
		return service.CloudDownloadConfig{}, false
	}
	return cfg, true
}

func cloudDownloadTargetConflict(c *gin.Context, err error) {
	c.JSON(http.StatusConflict, gin.H{"code": "cloud_target_changed", "error": service.CloudDownloadErrorMessage(err), "accepted": false, "outcomeUncertain": false})
}

func cloudDownloadTargetView(profile service.CloudDownloadTarget) gin.H {
	return gin.H{"id": profile.ID, "name": profile.Name, "accountId": profile.AccountID, "targetCID": profile.TargetCID, "targetPath": profile.TargetPath}
}

func cloudDownloadProfileError(c *gin.Context, err error) {
	status := http.StatusConflict
	if errors.Is(err, service.ErrAccountInput) || errors.Is(err, service.ErrGenerationInput) {
		status = http.StatusBadRequest
	} else if errors.Is(err, service.ErrAccountMissing) {
		status = http.StatusConflict
	}
	c.JSON(status, gin.H{"error": err.Error()})
}

func taskView(task p115.CloudTask) gin.H {
	return gin.H{"infoHash": task.InfoHash, "name": task.Name, "status": task.Status, "progress": task.Progress, "doneBytes": task.DoneBytes, "totalBytes": task.TotalBytes, "error": task.Error}
}
