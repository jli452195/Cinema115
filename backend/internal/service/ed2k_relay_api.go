package service

import (
	"context"
	"strings"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *ED2KRelayService) ShouldRelay() bool {
	_, enabled := s.relayPolicy()
	return enabled
}

// 同一份策略快照同时决定本批分流和子任务的策略上限。
func (s *ED2KRelayService) relayPolicy() (string, bool) {
	if s == nil {
		return "", false
	}
	switch s.members.Pool.Settings().ED2KRelayMode {
	case "primary_only":
		return "primary_only", false
	case "pool_only":
		return "pool_only", true
	}
	for _, a := range s.members.AccountOptions() {
		if a.ED2KRelayEnabled && a.ED2KRelayEligible {
			return "prefer_pool", true
		}
	}
	return "prefer_pool", false
}

// 普通云下载允许非视频文件；没有可靠文件声明的链接保留原有处理方式。
func CanRelayED2K(raw string) bool {
	c, err := parseED2KFile(raw)
	return err == nil && validRelayName(c.Name)
}

func validRelayName(name string) bool {
	return name != "." && name != ".." && !strings.Contains(name, "|") && !relaySensitive.MatchString(name)
}

func (s *ED2KRelayService) OnDone(fn func(model.ED2KRelayJob)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onDone = append(s.onDone, fn)
}

func (s *ED2KRelayService) notifyRelayDone(j model.ED2KRelayJob) {
	s.mu.RLock()
	callbacks := s.onDone
	s.mu.RUnlock()
	for _, fn := range callbacks {
		fn(j)
	}
}

// 终态唤醒只是提示；断电或父任务正在保存时仍有正常轮询兜底。
func (s *ED2KRelayService) Bind(share *ED2KShareService, strm *ED2KSTRMService, downloads *CloudDownloadService, fill *EpisodeFillService) {
	share.Relay, strm.Relay, downloads.Relay, fill.Relay = s, s, s, s
	s.OnDone(func(j model.ED2KRelayJob) {
		switch j.SourceModule {
		case "ed2k_strm":
			key := ed2kResourceKey(j.ED2KHash, j.Size)
			strm.mu.Lock()
			if v, ok := strm.resources[key]; ok && v.RelayJobID == j.ID && v.Stage == "relay_wait" {
				v.NextRunAt = time.Time{}
				strm.resources[key] = v
			}
			strm.mu.Unlock()
			strm.notify()
		default:
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = s.store.WakeRelayParent(ctx, j)
			if j.SourceModule == "ed2k_share" {
				share.notify()
			} else {
				fill.wakeFill()
			}
		}
	})
}

type ED2KRelayJobView struct {
	ID                  string `json:"id"`
	SourceModule        string `json:"sourceModule"`
	Name                string `json:"name"`
	Size                int64  `json:"size"`
	PrimaryTargetPath   string `json:"primaryTargetPath"`
	Status              string `json:"status"`
	Stage               string `json:"stage"`
	Message             string `json:"message"`
	ExecutorKind        string `json:"executorKind"`
	ExecutorAccountName string `json:"executorAccountName"`
	Attempts            int    `json:"attempts"`
	CleanupState        string `json:"cleanupState"`
	CleanupMessage      string `json:"cleanupMessage"`
	DeliveredFileID     string `json:"deliveredFileId"`
	CreatedAt           int64  `json:"createdAt"`
	UpdatedAt           int64  `json:"updatedAt"`
}

func relayPublic(v string) string {
	if relaySensitive.MatchString(v) || strings.Contains(strings.ToLower(v), "ed2k://") {
		return "已隐藏敏感内容"
	}
	return v
}
func (s *ED2KRelayService) View(j model.ED2KRelayJob) ED2KRelayJobView {
	var name string
	if a, err := s.members.accounts.Get(j.Attempt.ExecutorAccountID); err == nil && a.UID == j.Attempt.ExecutorUID && (relayAdmin(a) || relayPrimary(a)) {
		name = relayPublic(a.Name)
	}
	return ED2KRelayJobView{
		ID: j.ID, SourceModule: j.SourceModule, Name: relayPublic(j.Name), Size: j.Size, PrimaryTargetPath: relayPublic(j.PrimaryTargetPath),
		Status: j.Status, Stage: j.Stage, Message: relayPublic(j.Message), ExecutorKind: j.Attempt.ExecutorKind, ExecutorAccountName: name, Attempts: j.Attempts,
		CleanupState: j.CleanupState, CleanupMessage: relayPublic(j.CleanupMessage), DeliveredFileID: j.DeliveredFileID, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
}

func (s *ED2KRelayService) List(ctx context.Context, source, status string, limit, offset int) ([]ED2KRelayJobView, bool, error) {
	switch source {
	case "", "ed2k_share", "ed2k_strm", "cloud_download":
	default:
		return nil, false, generationInputError("中转来源无效")
	}
	switch status {
	case "", "queued", "running", "completed", "failed", "attention", "cancelled":
	default:
		return nil, false, generationInputError("中转状态无效")
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, false, generationInputError("中转分页参数无效")
	}
	jobs, err := s.store.FilterED2KRelayJobs(ctx, source, status, limit+1, offset)
	if err != nil {
		return nil, false, err
	}
	out := make([]ED2KRelayJobView, 0, min(len(jobs), limit))
	for _, j := range jobs[:min(len(jobs), limit)] {
		out = append(out, s.View(j))
	}
	return out, len(jobs) > limit, nil
}

// 仅无外部写入或明确失败的尝试可以重新选号。任何不明写入只重查原目标。
func relayCanRestart(j model.ED2KRelayJob) bool {
	return j.Status == "failed" && j.Stage == "instant_upload" && j.Attempt.TempDirCID == "" ||
		j.Status == "attention" && (j.Stage == "instant_check" || j.Stage == "select_account" || j.Stage == "primary_ready" || j.Stage == "relay_ready")
}

const missingRelayDirectoryMessage = "缺少原中转目录编号，无法核对提交结果，请人工核对原任务"

func missingRelayDirectory(j model.ED2KRelayJob) bool {
	return (j.Stage == "relay_submit" || j.Stage == "relay_wait" || j.Stage == "relay_failed") &&
		(!organizeID(j.Attempt.TempDirCID) || j.Attempt.TempDirCID == "0")
}

func (s *ED2KRelayService) Retry(ctx context.Context, id string) (model.ED2KRelayJob, error) {
	j, err := s.Get(ctx, id)
	if err != nil {
		return j, err
	}
	switch {
	case j.CleanupState == "attention" && j.Status != "attention" && j.Status != "failed":
		if j.TempDirGroupID != "" && len(j.Cleanup) == 0 {
			if err := s.store.ScheduleRelayDirCleanupByID(ctx, j.TempDirGroupID, "等待重新核对清理"); err != nil {
				return j, err
			}
			s.notify()
			return s.Get(ctx, id)
		}
		scheduleRelayCleanup(&j)
	case j.Status == "attention":
		if missingRelayDirectory(j) {
			if j.Message != missingRelayDirectoryMessage {
				if err := s.attention(ctx, &j, missingRelayDirectoryMessage); err != nil {
					return j, err
				}
			}
			return j, storage.ErrED2KRelayConflict
		}
		if j.SourceModule == "cloud_download" {
			released, err := s.store.RelayFillReleased(ctx, j.ID)
			if err != nil {
				return j, err
			}
			if released {
				return j, storage.ErrED2KRelayConflict
			}
		}
		if _, ok := s.primary(&j); !ok {
			return j, ErrAccountChanged
		}
		if relayCanRestart(j) {
			detachRelayDirectory(&j)
			j.Stage, j.Attempt = "instant_check", model.ED2KRelayAttempt{}
			j.Status = "queued"
		} else {
			// 保留原资源互斥和临时文件排除，重启也不能让新任务抢占。
			j.Status = "running"
			switch j.Stage {
			case "relay_submit", "relay_wait", "relay_failed":
				j.Stage = "relay_wait"
			case "primary_submit", "primary_wait", "primary_failed":
				j.Stage = "primary_wait"
			case "instant_upload", "primary_verify":
				j.Stage = "primary_verify"
				j.Attempt.VerifyChecks = 0
			case "relay_mkdir", "relay_verify":
			default:
				return j, storage.ErrED2KRelayConflict
			}
		}
		j.NextRunAt, j.Message = 0, "等待重新核对"
	default:
		return j, storage.ErrED2KRelayConflict
	}
	if err = s.save(ctx, &j); err != nil {
		return j, err
	}
	s.notify()
	return s.Get(ctx, id)
}

// Dismiss 允许管理员显式忽略停滞的待核对任务以解除同资源阻塞，绝不自动删除未核验的网盘文件。
func (s *ED2KRelayService) Dismiss(ctx context.Context, id string) (model.ED2KRelayJob, error) {
	j, err := s.Get(ctx, id)
	if err != nil {
		return j, err
	}
	if j.Status != "attention" {
		return j, storage.ErrED2KRelayConflict
	}
	j.Status = "cancelled"
	if j.Attempt.TempDirGroupID == "" && j.Attempt.ExecutorKind == "pool" && j.Attempt.TempDirCID != "" &&
		j.Attempt.TempFileID == "" && j.Attempt.FreshDirectory && j.Attempt.ResultID == "" {
		queueRelayCleanup(&j)
	}
	if err := s.advance(ctx, &j, j.Stage, "已手动忽略待核对任务", 0); err != nil {
		return j, err
	}
	return j, nil
}

func verifiedRelayDelivery(j model.ED2KRelayJob, source, hash string, size int64, accountID, uid, cid string) bool {
	// 云下载允许已精查的直接结果子目录。平铺分享和缓存仍要求文件直接位于指定目录。
	inTarget := j.DeliveredParentCID == cid || source == "cloud_download" && j.Attempt.ExecutorKind == "primary" &&
		j.Attempt.ResultID != "" && j.Attempt.ResultID == j.DeliveredParentCID && j.DeliveredParentCID != "0" && organizeID(j.DeliveredParentCID)
	expectedName := j.Name
	if j.Attempt.ExecutorKind == "primary" {
		expectedName = relayOfflineName(j.Name, j.Attempt)
	}
	return j.SourceModule == source && j.ED2KHash == hash && j.Size == size && j.PrimaryAccountID == accountID && j.PrimaryUID == uid && j.PrimaryTargetCID == cid &&
		j.Status == "completed" && inTarget && organizeID(j.DeliveredFileID) && j.DeliveredFileID != "0" && j.DeliveredPickCode != "" && validMaterialHash(j.DeliveredSHA1) && j.DeliveredName == expectedName && (j.ExpectedSHA1 == "" || strings.EqualFold(j.DeliveredSHA1, j.ExpectedSHA1))
}

func relayProgress(j model.ED2KRelayJob) string {
	if j.Message == "" {
		return "等待中转处理"
	}
	return "ED2K 中转：" + relayPublic(j.Message)
}
