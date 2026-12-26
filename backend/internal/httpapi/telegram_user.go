package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/tguser"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/service"
)

// 只在帖子没有版本依据时查询一次同类型片名，不能把同一条无年份分享归给多个重拍版本。
func channelTitleAmbiguous(ctx context.Context, reader TMDBReader, target tguser.ChannelSearchTarget) (bool, error) {
	page, err := reader.Browse(ctx, tmdb.Options{Kind: target.Kind, Query: target.Title, Page: 1})
	if err != nil || page == nil {
		return false, err
	}
	title := mediafacts.NameKey(target.Title)
	for _, item := range page.Items {
		if item.Kind != target.Kind || item.ID <= 0 || strconv.Itoa(item.ID) == target.TMDBID {
			continue
		}
		if title != "" && (mediafacts.NameKey(item.Title) == title || mediafacts.NameKey(item.OriginalTitle) == title) {
			return true, nil
		}
	}
	return false, nil
}

// 只裁剪本次响应。缓存、重新打开及未声明增量能力的客户端仍使用完整结果。
func channelSearchPage(result tguser.ChannelSearchResult, incremental bool) tguser.ChannelSearchResult {
	if incremental && result.PreviousItems > 0 && result.PreviousItems <= len(result.Items) {
		result.BaseCount = result.PreviousItems
		result.Items = result.Items[result.BaseCount:]
	}
	return result
}

func telegramStreamError(c *gin.Context, err error) {
	c.Set("operationLogFailed", true)
	var detail *tguser.OperationError
	if errors.As(err, &detail) {
		c.Set("operationLogSummary", "未完成（"+detail.Code+"）："+detail.Message)
		c.SSEvent("error", detail)
	} else {
		c.SSEvent("error", gin.H{"error": err.Error()})
	}
	c.Writer.Flush()
}

func RegisterTelegramUser(admin *gin.RouterGroup, account *tguser.Client, tmdbReader TMDBReader, sinks ...*service.GenerationLogs) {
	group := admin.Group("/telegram-user")
	if len(sinks) > 0 {
		actions := make(map[string]string)
		for path, label := range map[string]string{"config": "保存用户与资源 Bot 配置", "check": "检查用户账号连接", "send-code": "请求登录验证码", "resend-code": "重新发送登录验证码", "sign-in": "验证用户登录", "disconnect": "退出用户账号", "qr-start": "生成扫码登录二维码"} {
			actions[group.BasePath()+"/"+path] = label
		}
		group.Use(operationLogs(sinks[0], "Telegram", "用户账号", actions))
		group.Use(operationLogs(sinks[0], "搜索", "Bot", map[string]string{
			group.BasePath() + "/search":        "资源搜索",
			group.BasePath() + "/search-stream": "流式资源搜索",
			group.BasePath() + "/resolve":       "获取 Bot ED2K 资源",
			group.BasePath() + "/select":        "获取资源或翻页",
		}))
		group.Use(operationLogs(sinks[0], "Telegram", "频道配置", map[string]string{
			group.BasePath() + "/channels": "保存搜索频道",
		}))
		group.Use(operationLogs(sinks[0], "搜索", "TG 频道", map[string]string{
			group.BasePath() + "/channels/search":  "频道资源搜索",
			group.BasePath() + "/channels/resolve": "解析频道资源清单",
		}))
	}
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		c.Next()
	})
	fail := func(c *gin.Context, err error) {
		status := 502
		if errors.Is(err, tguser.ErrChannelSelection) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "channel_selection_expired"})
			return
		}
		var detail *tguser.OperationError
		if errors.As(err, &detail) {
			if detail.RetryAt != nil {
				c.Header("Retry-After", strconv.Itoa(max(1, int(time.Until(*detail.RetryAt).Seconds())+1)))
			}
			c.JSON(http.StatusConflict, detail)
			return
		}
		if errors.Is(err, tguser.ErrBusy) {
			status = 409
		}
		if errors.Is(err, tguser.ErrInput) || errors.Is(err, tguser.ErrBotActionKind) {
			status = 400
		}
		if errors.Is(err, tguser.ErrLogin) || errors.Is(err, tguser.ErrLoginExpired) || errors.Is(err, tguser.ErrConfig) || errors.Is(err, tguser.ErrBotConfig) {
			status = 409
		}
		c.JSON(status, gin.H{"error": err.Error()})
	}
	group.GET("/config", func(c *gin.Context) { c.JSON(200, account.View()) })
	group.GET("/qr-status", func(c *gin.Context) { c.JSON(http.StatusOK, account.QRLoginStatus(c.Query("qrId"))) })
	group.POST("/qr-start", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
		defer cancel()
		view, err := account.StartQRLogin(ctx)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(http.StatusOK, view)
	})
	group.POST("/qr-cancel", func(c *gin.Context) {
		var input struct {
			ID string `json:"qrId"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.ID) > 64 {
			fail(c, tguser.ErrInput)
			return
		}
		account.CancelQRLogin(input.ID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	group.POST("/resend-code", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
		defer cancel()
		if err := account.ResendCode(ctx); err != nil {
			fail(c, err)
			return
		}
		c.JSON(http.StatusOK, account.View())
	})
	group.GET("/channels", func(c *gin.Context) { c.JSON(200, account.ChannelConfig()) })
	group.POST("/channels/list", func(c *gin.Context) {
		var input struct {
			Cursor string `json:"cursor"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.Cursor) > 64 {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
		defer cancel()
		result, err := account.ListChannels(ctx, input.Cursor)
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, result)
	})
	group.POST("/channels", func(c *gin.Context) {
		var input struct {
			SelectionToken string   `json:"selectionToken"`
			ChannelIDs     []string `json:"channelIds"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.SelectionToken) > 64 {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
		defer cancel()
		if err := account.SaveChannels(ctx, input.SelectionToken, input.ChannelIDs); err != nil {
			fail(c, err)
			return
		}
		c.Set("operationLogSummary", fmt.Sprintf("已保存 %d 个频道", len(input.ChannelIDs)))
		c.JSON(200, account.ChannelConfig())
	})
	group.POST("/config", func(c *gin.Context) {
		var input tguser.Config
		if c.ShouldBindJSON(&input) != nil {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
		defer cancel()
		if err := account.Save(ctx, input); err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, account.View())
	})
	for _, path := range []string{"check", "send-code", "sign-in", "disconnect"} {
		group.POST("/"+path, func(c *gin.Context) {
			var input struct {
				Phone    string `json:"phone"`
				Code     string `json:"code"`
				Password string `json:"password"`
			}
			if c.ShouldBindJSON(&input) != nil {
				fail(c, tguser.ErrInput)
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
			defer cancel()
			var err error
			switch path {
			case "check":
				err = account.Check(ctx)
			case "send-code":
				err = account.SendCode(ctx, input.Phone)
			case "sign-in":
				err = account.SignIn(ctx, input.Code, input.Password)
			case "disconnect":
				err = account.Disconnect(ctx)
			}
			if err != nil {
				fail(c, err)
				return
			}
			view := account.View()
			if path == "sign-in" && view.Stage == "password" {
				c.Set("operationLogSummary", "等待二步验证密码")
			}
			if path == "check" && !view.Authorized {
				c.Set("operationLogSummary", "当前账号未登录")
			}
			c.JSON(200, account.View())
		})
	}
	type searchInput struct {
		Kind    string `json:"kind"`
		TMDBID  string `json:"tmdbId"`
		Refresh bool   `json:"refresh"`
	}
	loadSearchDetails := func(c *gin.Context, input searchInput) *tmdb.Detail {
		if input.Kind != "movie" && input.Kind != "tv" {
			fail(c, tguser.ErrInput)
			return nil
		}
		id, err := strconv.Atoi(input.TMDBID)
		if err != nil || id < 1 {
			fail(c, tguser.ErrInput)
			return nil
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		detail, err := tmdbReader.Details(ctx, input.Kind, id)
		if err != nil {
			tmdbError(c, err)
			return nil
		}
		return detail
	}
	setSearchSummary := func(c *gin.Context, input searchInput, result tguser.SearchResult) {
		summary := fmt.Sprintf("%s/%s，资源 %d 项、链接 %d 条", input.Kind, input.TMDBID, len(result.Items), len(result.Links))
		if result.Empty {
			summary = fmt.Sprintf("%s/%s，未找到资源", input.Kind, input.TMDBID)
		}
		if result.Cached {
			summary += "，复用缓存，未发送 Bot 查询"
			c.Set("operationLogCached", true)
		}
		c.Set("operationLogSummary", summary)
	}
	var alternativeNames tguser.ChannelAlternativeNames
	if reader, ok := tmdbReader.(interface {
		CurrentAlternativeNames(context.Context, string, int) ([]string, error)
	}); ok {
		alternativeNames = reader.CurrentAlternativeNames
	}
	group.POST("/channels/search", func(c *gin.Context) {
		var input struct {
			searchInput
			Cursor      string `json:"cursor"`
			Incremental bool   `json:"incremental"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.Cursor) > 64 || (input.Cursor != "" && input.Refresh) {
			fail(c, tguser.ErrInput)
			return
		}
		detail := loadSearchDetails(c, input.searchInput)
		if detail == nil {
			return
		}
		year := 0
		if date, err := time.Parse(time.DateOnly, detail.Date); err == nil {
			year = date.Year()
		}
		target := tguser.ChannelSearchTarget{Title: detail.Title, OriginalTitle: detail.OriginalTitle, Year: year, Kind: input.Kind, TMDBID: input.TMDBID}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 35*time.Second)
		defer cancel()
		// 只有实际进入自动补查时才开启流，缓存、首批命中和手动翻页直接返回 JSON。
		streaming := false
		var progress func(string)
		if c.GetHeader("Accept") == "text/event-stream" {
			progress = func(stage string) {
				if ctx.Err() != nil {
					return
				}
				if !streaming {
					c.Header("Content-Type", "text/event-stream; charset=utf-8")
					c.Header("X-Accel-Buffering", "no")
					streaming = true
				}
				c.SSEvent("status", gin.H{"stage": stage})
				c.Writer.Flush()
			}
		}
		result, err := account.SearchChannelsWithLookup(ctx, target, input.Cursor, input.Refresh, tguser.ChannelMediaLookup{
			Names: alternativeNames, Progress: progress,
			Ambiguous: func(ctx context.Context, target tguser.ChannelSearchTarget) (bool, error) {
				return channelTitleAmbiguous(ctx, tmdbReader, target)
			},
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				c.Set("operationLogSummary", "已取消频道搜索")
				return
			}
			if streaming {
				telegramStreamError(c, err)
			} else {
				fail(c, err)
			}
			return
		}
		c.Set("operationLogCached", result.Cached)
		if result.Cached {
			c.Set("operationLogSummary", fmt.Sprintf("%s/%s，复用频道缓存 %d 项，未发送频道查询", input.Kind, input.TMDBID, len(result.Items)))
		} else {
			c.Set("operationLogSummary", fmt.Sprintf("%s/%s，本次频道查询 %d 次，编号新增 %d 项、延后 %d 个频道；累计检查消息 %d 条，过滤 %d 条，保留资源 %d 项，编号查询 %d 次，频道异常 %d 项；帖子冲突 %d 条、归属未确认 %d 条、无有效链接 %d 条", input.Kind, input.TMDBID, result.Queries, result.IDHits, result.Deferred, result.Scanned, result.Filtered, len(result.Items), result.IDQueries, len(result.Warnings), result.Conflicts, result.Unverified, result.Filtered-result.Conflicts-result.Unverified))
		}
		page := channelSearchPage(result, input.Cursor != "" && input.Incremental)
		if streaming {
			c.SSEvent("result", gin.H{"complete": true, "result": page})
			c.Writer.Flush()
			return
		}
		c.JSON(200, page)
	})
	group.POST("/channels/resolve", func(c *gin.Context) {
		var input struct {
			ResourceID string `json:"resourceId" binding:"required"`
			SourceID   string `json:"sourceId" binding:"required"`
			Kind       string `json:"kind" binding:"required"`
			TMDBID     string `json:"tmdbId" binding:"required"`
		}
		if c.ShouldBindJSON(&input) != nil || (input.Kind != "movie" && input.Kind != "tv") {
			fail(c, tguser.ErrInput)
			return
		}
		id, err := strconv.ParseUint(input.TMDBID, 10, 63)
		if err != nil || id == 0 {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
		defer cancel()
		result, err := account.ResolveChannelSource(ctx, input.ResourceID, input.SourceID, tguser.ChannelSearchTarget{Kind: input.Kind, TMDBID: strconv.FormatUint(id, 10)}, alternativeNames)
		if err != nil {
			fail(c, err)
			return
		}
		c.Set("operationLogCached", result.Cached)
		files, shares := 0, 0
		for _, group := range result.Groups {
			files += len(group.Links)
		}
		for _, group := range result.ShareGroups {
			shares += len(group.Links)
		}
		c.Set("operationLogSummary", fmt.Sprintf("已解析 ED2K 文件 %d 项、115 分享 %d 条", files, shares))
		c.JSON(200, result)
	})
	group.POST("/search", func(c *gin.Context) {
		var input searchInput
		if c.ShouldBindJSON(&input) != nil || (input.Kind != "movie" && input.Kind != "tv") {
			fail(c, tguser.ErrInput)
			return
		}
		// 只发送服务端 TMDB 条目的中文标题，前端不能传任意 Bot 命令。
		detail := loadSearchDetails(c, input)
		if detail == nil {
			return
		}
		searchCtx, stop := context.WithTimeout(c.Request.Context(), 110*time.Second)
		defer stop()
		result, err := account.Search(searchCtx, detail.Title, input.Refresh)
		if err != nil {
			fail(c, err)
			return
		}
		setSearchSummary(c, input, result)
		c.JSON(200, result)
	})
	group.POST("/search-stream", func(c *gin.Context) {
		var input searchInput
		if c.ShouldBindJSON(&input) != nil {
			fail(c, tguser.ErrInput)
			return
		}
		detail := loadSearchDetails(c, input)
		if detail == nil {
			return
		}
		flusher, ok := c.Writer.(http.Flusher)
		if !ok {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "当前服务不支持流式响应"})
			return
		}
		c.Header("Content-Type", "text/event-stream; charset=utf-8")
		c.Header("Cache-Control", "no-cache, no-store")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)
		flusher.Flush()
		searchCtx, stop := context.WithTimeout(c.Request.Context(), 110*time.Second)
		defer stop()
		push := func(result tguser.SearchResult, complete bool) {
			c.SSEvent("result", gin.H{"complete": complete, "result": result})
			flusher.Flush()
		}
		result, err := account.SearchWithProgress(searchCtx, detail.Title, input.Refresh, func(update tguser.SearchResult) {
			push(update, false)
		}, func(progress tguser.SearchProgress) {
			c.SSEvent("status", progress)
			flusher.Flush()
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				c.Set("operationLogSummary", "页面停止等待；已开始的 Bot 查询继续限时收尾，未开始的查询退出排队")
				return
			}
			if result.Partial {
				push(result, false)
			}
			telegramStreamError(c, err)
			return
		}
		setSearchSummary(c, input, result)
		push(result, true)
	})
	group.POST("/resolve", func(c *gin.Context) {
		var input struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		}
		if c.ShouldBindJSON(&input) != nil {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 110*time.Second)
		defer cancel()
		result, err := account.Resolve(ctx, input.ID, input.Kind)
		if err != nil {
			fail(c, err)
			return
		}
		c.Set("operationLogCached", result.Cached)
		c.Set("operationLogSummary", fmt.Sprintf("本次获取 %d 个文件，累计 %d 个", len(result.Files), len(result.ED2KFiles)))
		c.JSON(http.StatusOK, result)
	})
	group.POST("/select", func(c *gin.Context) {
		var input struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.ID) != 32 {
			fail(c, tguser.ErrInput)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 110*time.Second)
		defer cancel()
		if input.Kind == "ed2k_item" || input.Kind == "ed2k_export" {
			fail(c, tguser.ErrBotActionKind)
			return
		}
		result, err := account.Select(ctx, input.ID)
		if err != nil {
			fail(c, err)
			return
		}
		c.Set("operationLogSummary", fmt.Sprintf("返回资源 %d 项、链接 %d 条", len(result.Items), len(result.Links)))
		if result.Cached {
			c.Set("operationLogSummary", "复用资源缓存，未发送 Bot 查询")
			c.Set("operationLogCached", true)
		}
		c.JSON(200, result)
	})
}
