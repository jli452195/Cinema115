package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type reshareCleanup struct {
	TempDirectoryID   string `json:"tempDirectoryId"`
	TempDirectoryName string `json:"tempDirectoryName"`
	ReshareJobID      string `json:"reshareJobId"`
}

// 重试入口由已有的生成模式和清理检查点决定，旧任务不推断失败阶段。
func (req *shareTaskRequest) planRetry(task *model.ShareTask, result *GenerationResult, err error) {
	if req.ReshareCleanup != nil {
		req.RetrySafe = true
		return
	}
	var failure *reshareFailure
	switch {
	case errors.Is(err, errReceiveCooldown), errors.Is(err, p115.ErrReceiveRestricted) && errors.As(err, &failure) && failure.job.Status == "deleted":
		req.RetrySafe = true
		return
	case errors.Is(err, p115.ErrShareExpired):
		req.BlockReason = "原分享已失效或已取消，无需重试"
		if task.ShareURL != "" {
			req.BlockReason = "新分享已失效或已取消，请核对转存记录"
		}
	case errors.Is(err, errShareRange):
		req.BlockReason = "分享范围超出处理限制，无需重试"
	case errors.Is(err, ErrNoMedia):
		req.BlockReason = "分享中没有符合条件的视频，无需重试"
	case errors.Is(err, p115.ErrSharePassword):
		req.BlockReason = "分享提取码无效，请更正后重新提交"
	case errors.Is(err, errTransferCountExceeded), errors.Is(err, errTransferListingInvalid):
		req.BlockReason = "转存目录或分享内容与预期不符，请核对转存记录"
	case errors.Is(err, p115.ErrReceiveRejected):
		req.BlockReason = "115 已拒绝转存，请核对本批转存记录后重新提交"
	}
	if req.BlockReason != "" {
		return
	}
	if req.Download != nil || req.DirectoryLogID != "" {
		req.RetrySafe = req.Input.Mode == "direct"
		return
	}
	if errors.As(err, &failure) {
		job := failure.job
		switch job.Status {
		case "deleting":
			req.ReshareCleanup = &reshareCleanup{job.DirectoryID, job.DirectoryName, job.ID}
			req.RetrySafe = true
			task.Note = "STRM 已生成，重试仅回收本次临时目录。"
			return
		case "waiting_snapshot":
			req.ExpectedCounts = &failure.expected
		case "generating":
			// 长期有效及提取码已确认，下面只允许复用新分享。
		default:
			return
		}
	}
	if result != nil && result.ReshareURL != "" && (failure != nil || errors.Is(err, p115.ErrShareUnderReview)) {
		if req.Merged && req.OwnShareCID == "" && len(req.OwnRootIDs) == 0 {
			req.BlockReason = "无法确定本来源在合并分享中的范围，请核对转存记录"
			return
		}
		req.Input.URL, req.Input.Password, req.Input.CID, req.Input.Mode = result.ReshareURL, "", "0", "direct"
		req.Input.SharePath = ""
		if req.OwnShareCID != "" {
			req.Input.CID = req.OwnShareCID
		}
		task.Note = "复用已创建的新分享重试；临时目录保留，请在转存任务记录中核对后处理。"
		req.RetrySafe = true
		return
	}
	if failure != nil {
		return
	}
	if errors.Is(err, ErrGenerationInput) {
		req.BlockReason = "分享参数或配置无效，请检查后重新提交"
	} else {
		req.RetrySafe = req.Input.Mode == "direct" || errors.Is(err, errSourceRead) || errors.Is(err, errSourceShareReview)
	}
}

// 同批任务串行消费，已完成的转存记录也是其他来源的清理回执。
func (s *ShareTasks) cleanupReshare(ctx context.Context, task *model.ShareTask, req shareTaskRequest) error {
	c := req.ReshareCleanup
	jobs, ok := s.Store.(interface {
		ReshareJobWriter
		GetReshareJob(context.Context, string) (model.ReshareJob, error)
	})
	if !ok || c.ReshareJobID == "" || !organizeID(c.TempDirectoryID) || c.TempDirectoryID == "0" || c.TempDirectoryName != "Cinema115-临时-"+c.ReshareJobID {
		return errors.New("临时目录清理检查点无效，未执行回收")
	}
	job, err := jobs.GetReshareJob(ctx, c.ReshareJobID)
	if err != nil {
		return err
	}
	if job.ID != c.ReshareJobID || job.DirectoryID != c.TempDirectoryID || job.DirectoryName != c.TempDirectoryName || job.ShareURL == "" || job.ShareURL != task.ShareURL {
		return errors.New("临时目录与原转存记录不匹配，未执行回收")
	}
	if job.Status == "completed" && job.Finished {
		return nil
	}
	client, ok := s.OwnClient.(interface {
		ReadDirectory(context.Context, string, string) (p115.DriveDirectory, error)
	})
	if !ok || job.Status != "deleting" || s.AccountCookie == nil || req.Settings.AccountID == "" {
		return errors.New("无法核对原账号及待清理目录，未执行回收")
	}
	cookie := generationCookie(ctx, s.Cookie)
	// 每次删除前核对目录归属，覆盖退避期间移走或更名的情况。
	verify := func() (bool, error) {
		dir, err := client.ReadDirectory(ctx, job.DirectoryID, cookie)
		if err == nil {
			if dir.CID != job.DirectoryID || dir.ParentCID != "0" || dir.Name != job.DirectoryName {
				return false, errors.New("临时目录已移动或更名，未执行回收")
			}
			return true, nil
		}
		checker, ok := s.OwnClient.(directoryMissingClient)
		if !ok {
			return false, err
		}
		if missing, checkErr := checker.DirectoryMissing(ctx, job.DirectoryID, cookie); checkErr != nil || !missing {
			return false, fmt.Errorf("核对临时目录失败: %w", errors.Join(err, checkErr))
		}
		return false, nil
	}
	if err := deleteShareDirectory(ctx, s.OwnClient, job.DirectoryID, job.DirectoryName, cookie, 0, verify); err != nil {
		return fmt.Errorf("回收临时目录失败: %w", err)
	}
	job.Status, job.Finished, job.LastError, job.UpdatedAt = "completed", true, "", time.Now().UTC()
	return jobs.SaveReshareJob(ctx, job)
}

type ShareRetryResult struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// RetryReason 旧版等待任务沿用已经通过安全检查的调度约定，不解析错误文案。
func (s *ShareTasks) RetryReason(task model.ShareTask) string {
	return s.retryReason(task, &shareTaskRequest{})
}

func (s *ShareTasks) retryReason(task model.ShareTask, req *shareTaskRequest) string {
	if task.Source == fillLogSource {
		return "补集仅处理选中的单集，请在补集入口重新预览"
	}
	switch task.Status {
	case "failed", "review", "waiting_review", "cancelled", "interrupted":
	default:
		return "任务正在执行、已经成功或执行进度不确定，不能重试"
	}
	if json.Unmarshal(task.Request, req) != nil || req.Input.URL == "" && req.Download == nil {
		return "缺少可恢复的请求信息"
	}
	if req.BlockReason != "" {
		return req.BlockReason
	}
	if req.Download != nil && req.Download.Attempted && req.Input.URL == "" {
		return "创建分享的结果未确认，请先核对 115 分享记录；不会重复创建分享"
	}
	if req.DirectoryEnded {
		return "目录批次已结束，请从目录分享发起新任务"
	}
	if task.Status == "interrupted" && req.ReshareCleanup == nil && ((req.DirectoryLogID == "" && req.Download == nil) || req.Input.Mode != "direct") {
		return "任务中断，请核对原任务记录"
	}
	if req.ReshareCleanup == nil && !req.RetrySafe && req.Input.Mode != "direct" && task.Status != "waiting_review" {
		return "无法确认转存进度，请先核对转存记录"
	}
	if req.Settings.AccountID == "" || s.AccountCookie == nil {
		return "原任务未绑定明确的 115 账号"
	}
	cookie := s.AccountCookie(req.Settings.AccountID)
	if strings.TrimSpace(cookie) == "" {
		return "原任务主账号已变化或未登录，请检查账号配置"
	}
	return ""
}

func (s *ShareTasks) RetryTasks(ctx context.Context, ids []string) ([]ShareRetryResult, error) {
	results := make([]ShareRetryResult, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	reshareAccounts := make(map[string]bool)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		result := ShareRetryResult{ID: id}
		task, err := s.Store.GetShareTask(ctx, id)
		if err != nil {
			result.Reason = "任务不存在或读取失败"
			results = append(results, result)
			continue
		}
		var req shareTaskRequest
		if reason := s.retryReason(task, &req); reason != "" {
			result.Reason = reason
			results = append(results, result)
			continue
		}
		before := task
		task.Status, task.NextRetryAt, task.UpdatedAt = "retry_queued", nil, time.Now().UTC()
		accepted, err := s.Store.CompareShareTask(ctx, before, task)
		if err != nil {
			return results, err
		}
		result.Accepted = accepted
		if !accepted {
			result.Reason = "任务状态已变化，请刷新后查看"
		} else if req.Input.Mode == "reshare" && req.ReshareCleanup == nil {
			reshareAccounts[req.Settings.AccountID] = true
		}
		results = append(results, result)
	}
	if client, ok := s.OwnClient.(interface{ ClearReceiveCooldown(string) }); ok {
		for accountID := range reshareAccounts {
			client.ClearReceiveCooldown(s.AccountCookie(accountID))
		}
	}
	select {
	case s.RetryWake <- struct{}{}:
	default:
	}
	return results, nil
}
