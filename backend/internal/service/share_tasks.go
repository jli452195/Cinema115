package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type automationContextKey struct{}
type generationAccountCheckKey struct{}

var errSourceShareReview = errors.New("原分享审核中，尚未执行转存")

// ShareReviewRetryError 表示已安排自动重试，保留原始审核原因供调用方判断。
type ShareReviewRetryError struct {
	Err        error
	Delay      time.Duration
	Minutes    int
	Retries    int
	MaxRetries int
}

func (e *ShareReviewRetryError) Unwrap() error { return e.Err }

func (e *ShareReviewRetryError) Error() string {
	reason := "分享正在审核中"
	if errors.Is(e.Err, p115.ErrShareSnapshotPending) && !errors.Is(e.Err, p115.ErrShareUnderReview) {
		reason = "分享目录尚未就绪"
	}
	delay := e.Delay
	if delay <= 0 && e.Minutes > 0 {
		delay = time.Duration(e.Minutes) * time.Minute
	}
	var wait string
	switch {
	case delay < time.Minute:
		wait = fmt.Sprintf("%d 秒", delay/time.Second)
	case delay%time.Minute == 0:
		wait = fmt.Sprintf("%d 分钟", delay/time.Minute)
	default:
		wait = fmt.Sprintf("%d 分 %d 秒", delay/time.Minute, delay%time.Minute/time.Second)
	}
	return fmt.Sprintf("%s，已安排 %s后自动重试（%d/%d），无需重复提交", reason, wait, e.Retries, e.MaxRetries)
}

func shareReviewRetryDelay(retries, retryMinutes int) time.Duration {
	if retryMinutes < 1 {
		retryMinutes = 30
	}
	capDelay := time.Duration(retryMinutes) * time.Minute
	steps := [...]time.Duration{45 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}
	if retries >= len(steps) {
		return capDelay
	}
	return min(steps[max(0, retries)], capDelay)
}

type ShareTaskStore interface {
	GetShareTask(context.Context, string) (model.ShareTask, error)
	CompareShareTask(context.Context, model.ShareTask, model.ShareTask) (bool, error)
	SaveShareTask(context.Context, model.ShareTask) error
	DueShareTasks(context.Context, time.Time) ([]model.ShareTask, error)
}

type shareTaskRequest struct {
	TelegramReply  *ShareTelegramReply   `json:"telegramReply,omitempty"`
	Download       *downloadShareRequest `json:"download,omitempty"`
	DirectoryLogID string                `json:"directoryLogId,omitempty"`
	DirectoryEnded bool                  `json:"directoryEnded,omitempty"`
	RetrySafe      bool                  `json:"retrySafe,omitempty"`
	BlockReason    string                `json:"blockReason,omitempty"`
	ReshareCleanup *reshareCleanup       `json:"reshareCleanup,omitempty"`
	ExpectedCounts *transferMediaCounts  `json:"expectedCounts,omitempty"`
	Merged         bool                  `json:"merged,omitempty"`
	OwnShareCID    string                `json:"ownShareCID,omitempty"`
	OwnRootIDs     []string              `json:"ownRootIDs,omitempty"`
	Input          GenerateInput         `json:"input"`
	Settings       AutomationSettings    `json:"settings"`
}

// ShareTasks 为网页和 Bot 保存任务结果，审核等待不占用原请求连接。
type ShareTasks struct {
	openFillLink  func(string, string) ([]byte, error)
	OwnClient     downloadShareClient
	enqueueMu     sync.Mutex
	RetryWake     chan struct{}
	Generator     MediaGenerator
	Store         ShareTaskStore
	Settings      *AutomationStore
	Cookie        func() string
	AccountCookie func(string) string
	Notifier      ShareSuccessNotifier
	Logs          *GenerationLogs
}

func (s *ShareTasks) Generate(ctx context.Context, input GenerateInput) (*GenerationResult, error) {
	ctx = s.pinAccount(ctx)
	task, req, err := s.prepareTask(ctx, input)
	if err != nil {
		return nil, err
	}
	return s.execute(ctx, task, req)
}

func (s *ShareTasks) prepareTask(ctx context.Context, input GenerateInput) (*model.ShareTask, shareTaskRequest, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, shareTaskRequest{}, fmt.Errorf("创建分享任务: %w", err)
	}
	return s.prepareTaskRecord(ctx, input, hex.EncodeToString(nonce[:]), "running")
}

func (s *ShareTasks) prepareTaskRecord(ctx context.Context, input GenerateInput, id, status string) (*model.ShareTask, shareTaskRequest, error) {
	settings, ok := ctx.Value(automationContextKey{}).(AutomationSettings)
	if !ok {
		settings = s.Settings.ShareValue()
	}
	mode := input.Mode
	if mode == "" {
		mode = "direct"
		if settings.ReshareEnabled {
			mode = "reshare"
		}
	}
	if mode != "direct" && mode != "reshare" {
		return nil, shareTaskRequest{}, generationInputError("分享模式无效")
	}
	input.Mode = mode
	link := ""
	if share, err := p115.ParseShareURL(input.URL); err == nil {
		if input.Password != "" {
			share.Password = strings.TrimSpace(input.Password)
		}
		link = "https://115cdn.com/s/" + url.PathEscape(share.Code)
		if share.Password != "" {
			link += "?password=" + url.QueryEscape(share.Password)
		}
	}
	source, _ := ctx.Value(generationSourceKey{}).(string)
	if source != "Telegram" && source != "订阅" && source != "追更" && source != "目录分享" {
		source = "网页"
	}
	now := time.Now().UTC()
	task := model.ShareTask{ID: id, Source: source, SourceURL: link, Mode: mode, Status: status, CreatedAt: now, UpdatedAt: now, MaxRetries: settings.ReviewRetryMax, RetryMinutes: settings.ReviewRetryMinutes}
	req := shareTaskRequest{Input: input, Settings: settings}
	if reply, ok := ctx.Value(shareTelegramReplyKey{}).(ShareTelegramReply); ok {
		req.TelegramReply = &reply
	}
	req.DirectoryLogID, _ = ctx.Value(directoryGenerationKey{}).(string)
	if err := s.save(ctx, &task, req); err != nil {
		return nil, shareTaskRequest{}, err
	}
	return &task, req, nil
}

// 生成设置和账号一次取快照，切换配置不会使同一任务的凭据与选项不一致。
func (s *ShareTasks) pinAccount(ctx context.Context) context.Context {
	settings, ok := ctx.Value(automationContextKey{}).(AutomationSettings)
	if !ok {
		settings = s.Settings.ShareValue()
	}
	current := s.Cookie
	if s.AccountCookie != nil {
		current = func() string { return s.AccountCookie(settings.AccountID) }
	}
	ctx = context.WithValue(ctx, automationContextKey{}, settings)
	ctx = context.WithValue(ctx, generationCookieKey{}, generationCookie(ctx, current))
	return s.withAccountCheck(ctx, settings.AccountID)
}

// The account ID owns the task. Login refreshes may change credentials while
// the current execution keeps its pinned cookie; removal still stops writes.
func (s *ShareTasks) withAccountCheck(ctx context.Context, accountID string) context.Context {
	if s.AccountCookie == nil {
		return ctx
	}
	return context.WithValue(ctx, generationAccountCheckKey{}, func() error {
		if accountID == "" || strings.TrimSpace(s.AccountCookie(accountID)) == "" {
			return generationInputError("原任务主账号已变化或未登录，请检查账号配置")
		}
		return nil
	})
}

func checkGenerationAccount(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, ok := ctx.Value(generationAccountCheckKey{}).(func() error); ok {
		return check()
	}
	return nil
}

func (s *ShareTasks) save(ctx context.Context, task *model.ShareTask, req shareTaskRequest) error {
	data, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("编码分享请求: %w", err)
	}
	task.Request, task.UpdatedAt = data, time.Now().UTC()
	return s.Store.SaveShareTask(ctx, *task)
}

func (s *ShareTasks) execute(ctx context.Context, task *model.ShareTask, req shareTaskRequest) (*GenerationResult, error) {
	started := time.Now()
	if req.Input.Mode == "reshare" && task.ShareURL == "" {
		req.Merged = false
	}
	ctx = context.WithValue(ctx, automationContextKey{}, req.Settings)
	ctx = s.withAccountCheck(ctx, req.Settings.AccountID)
	if err := checkGenerationAccount(ctx); err != nil {
		return s.finish(ctx, task, req, nil, err, time.Since(started))
	}
	if req.ReshareCleanup != nil {
		err := s.cleanupReshare(ctx, task, req)
		if err != nil {
			return s.finish(ctx, task, req, nil, err, time.Since(started))
		}
		task.Note = "STRM 已生成，临时目录已回收。"
		result := &GenerationResult{Written: task.Written, FileCount: task.Total, ReshareURL: task.ShareURL, TempDirectoryID: req.ReshareCleanup.TempDirectoryID, Cleaned: true}
		return s.finish(ctx, task, req, result, nil, time.Since(started))
	}
	if req.ExpectedCounts != nil {
		share, err := p115.ParseShareURL(req.Input.URL)
		if err != nil || s.OwnClient == nil || req.Input.Mode != "direct" || task.ShareURL != req.Input.URL {
			return s.finish(ctx, task, req, nil, generationInputError("无法核实原任务的新分享快照"), time.Since(started))
		}
		snapshot, err := verifiedShareSnapshot(ctx, s.OwnClient, share, generationCookie(ctx, s.Cookie), req.Input, *req.ExpectedCounts)
		if err != nil {
			if errors.Is(err, errTransferCountPending) {
				err = errors.Join(p115.ErrShareSnapshotPending, err)
			}
			return s.finish(ctx, task, req, nil, err, time.Since(started))
		}
		ctx = context.WithValue(ctx, generationSnapshotKey{}, snapshot)
	}
	if len(req.OwnRootIDs) > 0 {
		ctx = context.WithValue(ctx, generationRootIDsKey{}, req.OwnRootIDs)
	}
	if req.Download != nil && req.Download.Generated != nil {
		result := req.Download.Generated.generationResult()
		err := s.cleanupDownloadShare(ctx, task, &req, result)
		return s.finish(ctx, task, req, result, err, time.Since(started))
	}
	if req.Download != nil {
		var err error
		ctx, err = s.prepareDownloadShare(ctx, task, &req)
		if err != nil {
			var checkpoint *shareCheckpointError
			if errors.As(err, &checkpoint) {
				return nil, err
			}
			return s.finish(ctx, task, req, nil, err, time.Since(started))
		}
	}
	if req.DirectoryLogID != "" {
		ctx = context.WithValue(ctx, directoryGenerationKey{}, req.DirectoryLogID)
		cookie := generationCookie(ctx, s.Cookie)
		ctx = context.WithValue(ctx, generationLogKey{}, generationLogger{store: s.Logs, task: req.DirectoryLogID, source: "目录分享", redact: func(message string) string { return monitorLogDetail(message, cookie) }})
	}
	result, err := s.Generator.Generate(WithGenerationSource(ctx, task.Source), req.Input)
	managed := req.DirectoryLogID != "" || req.Download != nil
	reusing := task.ShareURL != "" && req.Input.Mode == "direct" && req.Input.URL == task.ShareURL
	if err == nil && (managed || reusing) && (incompleteShareGeneration(result) || managed && result.Written == 0) {
		err = errors.New("STRM 或元数据未全部生成成功，重试会复用当前分享")
	}
	if req.Download != nil && err == nil {
		err = s.cleanupDownloadShare(ctx, task, &req, result)
		var checkpoint *shareCheckpointError
		if errors.As(err, &checkpoint) {
			return result, err
		}
	}
	return s.finish(ctx, task, req, result, err, time.Since(started))
}

// 单条和合并执行共用审核重试判定及最终状态落盘。
func (s *ShareTasks) finish(ctx context.Context, task *model.ShareTask, req shareTaskRequest, result *GenerationResult, err error, elapsed time.Duration) (*GenerationResult, error) {
	if req.DirectoryLogID != "" && errors.Is(err, ErrNoMedia) {
		err = fmt.Errorf("%w；当前重试沿用任务设置：视频后缀=%s，最小=%d MB，递归=%t。如需调整设置，可使用当前分享链接重新生成", err, req.Input.VideoExtensions, req.Input.MinSizeMB, req.Input.Recursive)
	}
	if result != nil && result.Mode == "direct" && result.ReshareURL == "" && task.ShareURL == "" {
		task.Mode, req.Input.Mode, req.Merged = "direct", "direct", false
	}
	task.Elapsed += elapsed.Seconds()
	task.NextRetryAt = nil
	if result != nil {
		task.Written, task.Total = result.Written, result.TotalFiles()
		if result.ReshareURL != "" {
			task.ShareURL = result.ReshareURL
		}
	}
	task.Status, task.Error = "success", ""
	req.RetrySafe = false
	if err != nil {
		task.Status, task.Error = "failed", generationErrorDetail(err, req.Input)
		req.planRetry(task, result, err)
		creationUncertain := req.Download != nil && req.Download.Attempted && req.Input.URL == ""
		if !creationUncertain && req.ReshareCleanup == nil && req.BlockReason == "" && (errors.Is(err, p115.ErrShareUnderReview) || errors.Is(err, p115.ErrShareSnapshotPending)) {
			task.Status = "review"
			if req.RetrySafe && req.Settings.ReviewRetryEnabled && s.Settings.Value().ReviewRetryEnabled && task.Retries < task.MaxRetries {
				delay := shareReviewRetryDelay(task.Retries, task.RetryMinutes)
				next := time.Now().UTC().Add(delay)
				task.Status, task.NextRetryAt = "waiting_review", &next
				err = &ShareReviewRetryError{Err: err, Delay: delay, Retries: task.Retries, MaxRetries: task.MaxRetries}
				task.Error = err.Error()
			} else if task.Retries >= task.MaxRetries {
				err = fmt.Errorf("%w；审核重试次数已用尽", err)
				task.Error += "；审核重试次数已用尽"
			}
		}
	}
	// 请求取消后也保存最终状态，写入失败不会继续下一次云端操作。
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if saveErr := s.save(saveCtx, task, req); saveErr != nil {
		task.Status = "running"
		if retry, ok := err.(*ShareReviewRetryError); ok {
			err = retry.Err
		}
		return result, errors.Join(err, saveErr)
	}
	if req.TelegramReply != nil {
		s.notifyShareReply(saveCtx, task, req, result)
	} else if task.Status != "waiting_review" {
		// 流式生成可能在后续分页才遇到审核，保留通知键给重试终态。
		s.notifySuccess(saveCtx, task.ID, req.Input, result, err)
	}
	return result, err
}

// Run 由主进程管理生命周期，每次重试按处理阶段设置独立时限。
func (s *ShareTasks) Run(ctx context.Context) error {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.retryDue(ctx, time.Now().UTC()); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-s.RetryWake:
		}
	}
}

func (s *ShareTasks) retryDue(ctx context.Context, now time.Time) error {
	if !s.Settings.Value().ReviewRetryEnabled {
		now = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	tasks, err := s.Store.DueShareTasks(ctx, now)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		before := task
		manual := task.Status == "retry_queued"
		initial := task.Status == "queued"
		if err := ctx.Err(); err != nil {
			return err
		}
		var req shareTaskRequest
		if err := json.Unmarshal(task.Request, &req); err != nil {
			return fmt.Errorf("解析审核重试请求: %w", err)
		}
		if req.DirectoryEnded {
			continue
		}
		cookie := ""
		if s.AccountCookie != nil {
			cookie = s.AccountCookie(req.Settings.AccountID)
		} else if s.Cookie != nil {
			cookie = s.Cookie()
		}
		// 手动重试即使在执行前取消，也要与上一轮终态通知区分。
		if manual {
			task.ManualRetries++
		}
		if (!manual && !initial && !s.Settings.Value().ReviewRetryEnabled) || (s.AccountCookie != nil && req.Settings.AccountID == "") || strings.TrimSpace(cookie) == "" {
			task.Status, task.NextRetryAt = "cancelled", nil
			task.Error = "审核重试已关闭，或原任务的 115 账号及登录凭据不可用，本次重试已停止"
			task.UpdatedAt = time.Now().UTC()
			changed, err := s.Store.CompareShareTask(ctx, before, task)
			if err != nil {
				return err
			}
			if changed {
				s.notifyShareReply(ctx, &task, req, nil)
			}
			continue
		}
		task.Status, task.NextRetryAt = "running", nil
		if !manual && !initial {
			task.Retries++
		}
		req.RetrySafe = false
		task.Request, err = json.Marshal(req)
		if err != nil {
			return fmt.Errorf("编码重试请求: %w", err)
		}
		task.UpdatedAt = time.Now().UTC()
		claimed, err := s.Store.CompareShareTask(ctx, before, task)
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		timeout := DirectShareGenerationTimeout
		if req.Download != nil || req.DirectoryLogID != "" || len(req.OwnRootIDs) > 0 {
			timeout = ShareGenerationTimeout
		}
		retryCtx, cancel := context.WithTimeout(ctx, timeout)
		_, runErr := s.execute(context.WithValue(retryCtx, generationCookieKey{}, cookie), &task, req)
		cancel()
		// 业务失败已保存在任务中；若最终状态仍未落盘，结束工作循环防止丢失检查点。
		if runErr != nil && task.Status == "running" {
			return runErr
		}
	}
	return nil
}
