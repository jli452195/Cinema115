package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

const (
	relayShortDirPrefix      = "Cinema115-r-"
	relayPrimaryCacheTTL     = 10 * time.Second
	relayMaxJobsPerSharedDir = CloudDownloadBatchSize
	relayWorkerConcurrency   = 2
	// 每十秒复核一次，约两分钟持续查无记录后交由管理员处理。
	relayMissingTaskLimit     = 12
	relaySharedDirReuseWindow = 15 * time.Second
	relayEarlyCleanupDelay    = 60 * time.Second
)

func (s *ED2KRelayService) sharedDirReuseWindow() time.Duration {
	if s.dirReuseWindow > 0 {
		return s.dirReuseWindow
	}
	return relaySharedDirReuseWindow
}

func (s *ED2KRelayService) earlyCleanupDelay() time.Duration {
	if s.cleanupDelay > 0 {
		return s.cleanupDelay
	}
	return relayEarlyCleanupDelay
}

func (s *ED2KRelayService) canReuseSharedDir(d model.ED2KRelayDir) bool {
	return d.State == "open" && d.CreatedAt > 0 && time.Since(time.UnixMilli(d.CreatedAt)) <= s.sharedDirReuseWindow()
}

func (s *ED2KRelayService) uidConcurrencyLimit() int {
	if s.maxConcurrentPerUID > 0 {
		return s.maxConcurrentPerUID
	}
	return CloudDownloadBatchSize
}

type relayBatchSubmitCloud interface {
	AddURLsWithCheck(context.Context, string, []string, string, func() error) ([]p115.CloudURLAddResult, error)
}

type relayBatchCloud interface {
	ListED2KTasks(context.Context, string, int) (map[string]p115.ED2KTaskObservation, bool, error)
	DeleteTasksKeepFiles(context.Context, string, []string) error
}

type relayTaskSnapshot struct {
	tasks    map[string]p115.ED2KTaskObservation
	complete bool
	expires  time.Time
}

type relayDirListingCache struct {
	dir     p115.DriveDirectory
	files   []p115.ShareFile
	expires time.Time
}

func (s *ED2KRelayService) advance(ctx context.Context, j *model.ED2KRelayJob, stage, message string, delay time.Duration) error {
	j.Stage, j.Message, j.NextRunAt = stage, message, time.Now().Add(delay).UnixMilli()
	if err := s.save(ctx, j); err != nil {
		return err
	}
	if j.Status == "completed" || j.Status == "failed" || j.Status == "attention" || j.Status == "cancelled" {
		s.notifyRelayDone(*j)
		s.notify()
	}
	return nil
}
func (s *ED2KRelayService) attention(ctx context.Context, j *model.ED2KRelayJob, message string) error {
	j.Status = "attention"
	return s.advance(ctx, j, j.Stage, message, 0)
}

// 旧版在途任务可能已越过首次检查。恢复、秒传、交付均需重新核对父资源。
func (s *ED2KRelayService) checkRelayHash(ctx context.Context, j *model.ED2KRelayJob) (bool, error) {
	if err := s.store.BindSTRMRelaySHA1(ctx, j); err != nil {
		if !errors.Is(err, storage.ErrED2KRelayConflict) {
			return false, err
		}
		return false, s.attention(ctx, j, "无法绑定原缓存内容标识，请核对原任务")
	}
	if j.ExpectedSHA1 != "" && j.Attempt.ExpectedSHA1 != "" && !strings.EqualFold(j.ExpectedSHA1, j.Attempt.ExpectedSHA1) {
		return false, s.attention(ctx, j, "中转文件与原缓存内容标识不一致")
	}
	return true, nil
}

func (s *ED2KRelayService) step(parent context.Context, j *model.ED2KRelayJob) error {
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()
	if j.Attempt.AbandonRequested && j.SourceModule == "ed2k_share" && j.Status == "running" {
		abandonRelay(j)
		return s.advance(ctx, j, j.Stage, j.Message, 0)
	}
	primary, ok := s.primary(j)
	if !ok {
		return s.attention(ctx, j, "主账号或凭据已变化，请核对原任务")
	}
	if j.Status == "queued" {
		active, err := s.store.ListActiveRelayExclusions(ctx)
		if err != nil {
			return err
		}
		for _, v := range active {
			// 带旧清理记录的排队任务也会出现在排除集中，不能让它们互相等待。
			if v.ID == j.ID || v.ResourceKey != j.ResourceKey || v.Status == "queued" || !v.PendingWrite() {
				continue
			}
			if v.Status == "running" {
				return s.advance(ctx, j, j.Stage, "相同资源正在处理中", 3*time.Second)
			}
			// 旧主账号不同目标目录的停滞待核对任务（如历史失败批次）不得锁死新批次。
			if blocksRelay(v, *j) {
				shortID := v.ID
				if len(shortID) > 8 {
					shortID = shortID[:8]
				}
				return s.advance(ctx, j, j.Stage, fmt.Sprintf("被旧待核对任务 #%s 阻塞，可先重试或放弃旧任务", shortID), 10*time.Second)
			}
		}
		j.Status = "running"
		if err := s.save(ctx, j); err != nil {
			return err
		}
	}
	if j.Status != "running" {
		return nil
	}
	if ok, err := s.checkRelayHash(ctx, j); !ok {
		return err
	}
	if missingRelayDirectory(*j) {
		return s.attention(ctx, j, missingRelayDirectoryMessage)
	}
	account := primary
	if j.Attempt.ExecutorKind == "pool" && j.Stage != "primary_verify" && j.Stage != "instant_upload" {
		account, ok = s.executor(j.Attempt)
		if !ok {
			if j.Stage == "relay_ready" || j.Stage == "select_account" {
				return s.notSubmitted(ctx, j, "提交前中转凭据已变化")
			}
			return s.attention(ctx, j, "原中转账号或凭据已变化，请核对原任务")
		}
	}
	switch j.Stage {
	case "instant_check":
		return s.instantCheck(ctx, j, primary)
	case "select_account":
		return s.selectAccount(ctx, j, primary)
	case "relay_mkdir":
		return s.recoverRelayDirectory(ctx, j, account)
	case "relay_ready", "primary_ready":
		return s.submitOffline(ctx, j, account, false)
	case "relay_submit", "relay_wait", "primary_submit", "primary_wait":
		return s.waitOffline(ctx, j, account)
	case "relay_verify":
		return s.verifyRelay(ctx, j, account, primary)
	case "instant_upload", "primary_verify":
		return s.verifyPrimary(ctx, j, primary, nil)
	default:
		return s.attention(ctx, j, "未知中转阶段，请检查")
	}
}

// 旧记录及空配置按优先小号处理。已入队任务只能收紧可用账号范围。
func (s *ED2KRelayService) effectivePolicy(j *model.ED2KRelayJob) string {
	current := s.members.Pool.Settings().ED2KRelayMode
	initial := j.InitialPolicy
	if initial == "" || initial == "prefer_pool" {
		return current
	}
	if current == "" || current == "prefer_pool" || initial == current {
		return initial
	}
	return "conflict"
}

func (s *ED2KRelayService) selectAccount(ctx context.Context, j *model.ED2KRelayJob, primary P115Account) error {
	account, refreshQuota, err := s.reserveRelayAccount(ctx, j, primary)
	if err != nil || account.UID == "" {
		return err
	}
	// 仅查询实际选中的未知或到期零余额小号。
	if refreshQuota && s.members.RelayQuotaClient != nil {
		q, err := s.members.ensureRelayQuota(ctx, account)
		if err == nil && q.Known && q.Surplus == 0 {
			return s.reject(ctx, j, p115.ErrCloudQuotaExhausted)
		}
		if cause := p115.CloudSubmissionCause(err); cause == p115.ErrCloudCredentials || cause == p115.ErrCloudDeferred || cause == p115.ErrCloudQuotaExhausted {
			return s.reject(ctx, j, err)
		}
	}
	return s.allocateSharedDir(ctx, []*model.ED2KRelayJob{j}, account, nil)
}

// 只串行化本地选号和占位落盘。主号在此进入待提交阶段，小号在锁外查询额度、建目录。
func (s *ED2KRelayService) reserveRelayAccount(ctx context.Context, j *model.ED2KRelayJob, primary P115Account) (P115Account, bool, error) {
	s.selectionMu.Lock()
	defer s.selectionMu.Unlock()
	mode := s.effectivePolicy(j)
	if mode == "conflict" {
		return P115Account{}, false, s.notSubmitted(ctx, j, "入队策略与当前策略冲突，未提交离线任务")
	}
	if s.members.PoolRequests.CoolingUntil() > 0 || s.members.Pool.CoolingUntil().After(time.Now()) {
		return P115Account{}, false, s.advance(ctx, j, j.Stage, "等待播放池全局冷却结束", 10*time.Second)
	}
	// 选号落盘后若进程退出，恢复时沿用已经占位的凭据，不重复选号。
	if j.Attempt.ExecutorKind == "pool" {
		account, ok := s.executor(j.Attempt)
		if !ok || !s.authorized(j, account) {
			return P115Account{}, false, s.notSubmitted(ctx, j, "提交前中转凭据或授权已变化")
		}
		var v PoolAccountView
		s.members.relayView(&v, account, primary)
		recheck := relayQuotaNeedsRecheck(v.ED2KRelayQuota, s.members.Pool.now())
		if !recheck && v.ED2KRelayQuota.Surplus <= 0 {
			return P115Account{}, false, s.reject(ctx, j, p115.ErrCloudQuotaExhausted)
		}
		return account, recheck, nil
	}
	busyCount, candidates, hasBusyPool, hasCoolingPool, err := s.relayAccountChoices(ctx, j, primary, mode)
	if err != nil {
		return P115Account{}, false, err
	}
	account, kind := primary, "primary"
	if len(candidates) > 0 {
		v := candidates[0]
		account, err = s.members.accounts.Get(v.ID)
		if err != nil || account.Revision != v.Revision || account.UID != v.UID {
			return P115Account{}, false, s.attention(ctx, j, "中转账号已变化")
		}
		kind = "pool"
	} else if hasBusyPool || hasCoolingPool {
		delay := 10 * time.Second
		if hasBusyPool && !hasCoolingPool {
			delay = 3 * time.Second
		}
		return P115Account{}, false, s.advance(ctx, j, j.Stage, "等待可用小号空闲或冷却结束", delay)
	} else if j.Attempt.NoPrimaryFallback {
		return P115Account{}, false, s.attention(ctx, j, "小号离线列表存在同资源异目录冲突，暂无其他可用小号，未回退主账号")
	} else if mode == "pool_only" {
		return P115Account{}, false, s.attention(ctx, j, "没有可用的已授权小号，仅小号策略禁止回退")
	}
	if kind == "primary" && (busyCount[account.UID] > 0 || s.members.PoolRequests.CoolingUntil() > 0 || s.cloud.RequestCooldown(account.UID).After(time.Now())) {
		return P115Account{}, false, s.advance(ctx, j, j.Stage, "等待主账号空闲或请求冷却结束", 3*time.Second)
	}
	setRelayExecutor(j, account, kind)
	if kind == "primary" {
		return P115Account{}, false, s.advance(ctx, j, "primary_ready", "等待主账号提交", 0)
	}
	j.Attempt.RelayGrant = candidates[0].relayGrant
	return account, relayQuotaNeedsRecheck(candidates[0].ED2KRelayQuota, s.members.Pool.now()), s.save(ctx, j)
}

func setRelayExecutor(j *model.ED2KRelayJob, account P115Account, kind string) {
	j.Attempts++
	a := model.ED2KRelayAttempt{AttemptSeq: j.Attempts, ExecutorKind: kind, ExecutorUID: account.UID, ExecutorAccountID: account.ID, ExecutorRevision: account.credentialRevision(), ExecutorCredentialScope: ed2kCredentialScope(account), TriedUIDs: j.Attempt.TriedUIDs, ExpectedSHA1: j.Attempt.ExpectedSHA1}
	a.NoPrimaryFallback = j.Attempt.NoPrimaryFallback
	j.Attempt = a
}

// 单条和批量在同一选号锁内按真实 UID 汇总占位、余量和冷却，并共用排序规则。
func (s *ED2KRelayService) relayAccountChoices(ctx context.Context, j *model.ED2KRelayJob, primary P115Account, mode string) (map[string]int, []PoolAccountView, bool, bool, error) {
	busyCount, reserved := map[string]int{}, map[string]int{}
	active, err := s.store.ListActiveRelayExclusions(ctx)
	if err != nil {
		return nil, nil, false, false, err
	}
	for _, v := range active {
		if v.ID != j.ID && v.Status == "running" && v.Attempt.ExecutorUID != "" {
			busyCount[v.Attempt.ExecutorUID]++
			if !v.Attempt.QuotaDebited {
				reserved[v.Attempt.ExecutorUID]++
			}
		}
	}
	var candidates []PoolAccountView
	hasBusyPool, hasCoolingPool := false, false
	if mode != "primary_only" {
		now := s.members.Pool.now()
		for _, v := range s.members.AccountOptions() {
			if !v.ED2KRelayEnabled || !v.ED2KRelayEligible || v.UID == primary.UID || slices.Contains(j.Attempt.TriedUIDs, v.UID) {
				continue
			}
			switch v.Pool.State {
			case "invalid_credentials", "invalid_directory":
				continue
			}
			activeOnUID := busyCount[v.UID]
			recheck := relayQuotaNeedsRecheck(v.ED2KRelayQuota, now)
			// 余额待复核时只允许一个任务先占位，避免多条任务共用同一次复核的最后一个名额。
			if recheck && reserved[v.UID] > 0 {
				hasBusyPool = true
				continue
			}
			// 已受理的任务仍占并发，只有未确认扣款的任务需要预留额度。
			v.ED2KRelayQuota.Surplus -= int64(reserved[v.UID])
			if !recheck && v.ED2KRelayQuota.Surplus <= 0 {
				if activeOnUID > 0 {
					// 仍有在途任务占用该小号余量，等待其完成确认是否真正耗尽，不提前回退主号。
					hasBusyPool = true
				}
				continue
			}
			cooling := v.ED2KRelayQuota.CoolingUntil > 0 || s.cloud.RequestCooldown(v.UID).After(time.Now())
			if v.Pool.State == "throttled" || v.Pool.State == "cooldown" {
				cooling = true
			}
			if activeOnUID >= s.uidConcurrencyLimit() {
				hasBusyPool = true
				continue
			}
			if cooling {
				hasCoolingPool = true
				continue
			}
			candidates = append(candidates, v)
		}
		slices.SortFunc(candidates, func(a, b PoolAccountView) int {
			if busyCount[a.UID] != busyCount[b.UID] {
				return busyCount[a.UID] - busyCount[b.UID]
			}
			if (a.Pool.Sessions == 0) != (b.Pool.Sessions == 0) {
				if a.Pool.Sessions == 0 {
					return -1
				}
				return 1
			}
			if a.ED2KRelayQuota.Known != b.ED2KRelayQuota.Known {
				if a.ED2KRelayQuota.Known {
					return -1
				}
				return 1
			}
			if a.ED2KRelayQuota.Known && a.ED2KRelayQuota.Surplus != b.ED2KRelayQuota.Surplus {
				if a.ED2KRelayQuota.Surplus > b.ED2KRelayQuota.Surplus {
					return -1
				}
				return 1
			}
			if a.Summary.RemainingBytes != b.Summary.RemainingBytes {
				if a.Summary.RemainingBytes > b.Summary.RemainingBytes {
					return -1
				}
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return busyCount, candidates, hasBusyPool, hasCoolingPool, nil
}

// 目录创建结果不明时只按原名找回。恢复路径不能免去提交前的目录核对。
func (s *ED2KRelayService) recoverRelayDirectory(ctx context.Context, j *model.ED2KRelayJob, account P115Account) error {
	a := &j.Attempt
	var cid string
	root, rows, readErr := s.drive.ReadDirectoryFiles(ctx, "0", account.Cookie)
	if readErr != nil || root.CID != "0" {
		return s.advance(ctx, j, j.Stage, "等待核对小号根目录", 15*time.Second)
	}
	for _, v := range rows {
		if v.Name != a.TempDirName {
			continue
		}
		if !v.Directory || cid != "" {
			return s.attention(ctx, j, "中转目录同名冲突")
		}
		cid = v.ID
	}

	if !organizeID(cid) || cid == "0" {
		return s.advance(ctx, j, "relay_mkdir", "建目录结果未确认，仅核对原目录", 10*time.Second)
	}
	a.TempDirCID, a.FreshDirectory = cid, false
	if a.TempDirGroupID != "" {
		d, err := s.store.GetED2KRelayDir(ctx, a.TempDirGroupID)
		if err != nil {
			return err
		}
		if d.DirCID != "" && d.DirCID != cid || d.State == "closed" {
			return s.attention(ctx, j, "共享目录身份已变化")
		}
		if d.DirCID == "" || d.State == "creating" {
			d.DirCID, d.State = cid, "closing"
			if err := s.saveRelayDir(ctx, &d); err != nil {
				return err
			}
		}
	}
	return s.advance(ctx, j, "relay_ready", "等待核对中转目录", 0)
}

func (s *ED2KRelayService) authorized(j *model.ED2KRelayJob, a P115Account) bool {
	primary, ok := s.primary(j)
	if !ok {
		return false
	}
	mode := s.effectivePolicy(j)
	if mode == "conflict" {
		return false
	}
	if a.Primary {
		return !j.Attempt.NoPrimaryFallback && mode != "pool_only" && primary.ID == a.ID && primary.credentialRevision() == a.credentialRevision()
	}
	if _, ok := s.executor(j.Attempt); !ok || mode == "primary_only" {
		return false
	}
	var v PoolAccountView
	s.members.relayView(&v, a, primary)
	return v.ED2KRelayEnabled && v.ED2KRelayEligible && v.relayGrant == j.Attempt.RelayGrant
}

// 仅用于确信未发送或明确未受理的离线请求。清理器只允许回收仍为空的自建目录。
func (s *ED2KRelayService) notSubmitted(ctx context.Context, j *model.ED2KRelayJob, message string) error {
	queueRelayCleanup(j)
	j.Attempt = model.ED2KRelayAttempt{ExpectedSHA1: j.Attempt.ExpectedSHA1, NoPrimaryFallback: j.Attempt.NoPrimaryFallback}
	j.Stage = "select_account"
	return s.attention(ctx, j, message)
}

func (s *ED2KRelayService) submitOffline(ctx context.Context, j *model.ED2KRelayJob, account P115Account, justCreated bool) error {
	a := &j.Attempt
	cid := a.TempDirCID
	if account.Primary {
		cid = j.PrimaryTargetCID
	}
	release, err := s.coordinator.Acquire(ctx, account.UID, "ed2k", j.ED2KHash)
	if err != nil {
		return s.advance(ctx, j, j.Stage, "等待资源空闲", 10*time.Second)
	}
	defer func() {
		release()
		s.notify()
	}()
	var dir p115.DriveDirectory
	var files []p115.ShareFile
	if account.Primary || !justCreated || !a.FreshDirectory {
		dir, files, err = s.drive.ReadDirectoryFiles(ctx, cid, account.Cookie)
		if err != nil {
			return s.advance(ctx, j, j.Stage, "等待核对离线目录", 15*time.Second)
		}
		if account.Primary && !relayTarget(dir, j) || !account.Primary && a.TempDirGroupID == "" && (!relayDirectory(dir, *a) || len(files) != 0) {
			return s.notSubmitted(ctx, j, "离线目录归属或内容已变化")
		}
		if !account.Primary && a.TempDirGroupID != "" {
			if len(files) != 0 {
				a.FreshDirectory, a.TargetWasEmpty = false, false
			}
			if ok, err := s.checkSharedEntries(ctx, []*model.ED2KRelayJob{j}, dir, files); !ok {
				return err
			}
		}
		if account.Primary {
			a.TargetNameAbsent = true
			var existing *p115.ShareFile
			for _, f := range files {
				if f.Directory || !relayLinkNameMatches(j.Name, f.Name) {
					continue
				}
				if !hasPriorRelaySHA(j, *a) || f.Size != j.Size || !organizeID(f.ID) || f.ID == "0" || f.ID == dir.CID || !relaySHAAllowed(j, *a, f.SHA1) {
					return s.notSubmitted(ctx, j, "目标目录已存在同名文件，未提交主账号离线")
				}
				a.TargetNameAbsent = false
				if existing != nil {
					return s.notSubmitted(ctx, j, "目标目录存在多个同名文件，未提交主账号离线")
				}
				copy := f
				existing = &copy
			}
			if existing != nil {
				a.ResultID = existing.ID
				return s.advance(ctx, j, "primary_verify", "核对主目录中已存在的同名文件", 0)
			}
		}
	}
	prefix := "relay"
	if account.Primary {
		prefix = "primary"
	}
	ready, err := s.precheckRelayTask(ctx, j, account, cid, prefix)
	if err != nil || !ready {
		return err
	}
	if account.Primary {
		a.TargetWasEmpty = len(files) == 0
		a.FreshDirectory = a.TargetWasEmpty && j.SourceModule == "ed2k_share" && s.exclusiveShareTarget(ctx, j, account, dir)
	}
	return s.submitOfflineChecked(ctx, j, account, cid, prefix)
}

func (s *ED2KRelayService) precheckRelayTask(ctx context.Context, j *model.ED2KRelayJob, account P115Account, cid, prefix string) (bool, error) {
	task, err := s.inspectTask(ctx, account, j.ED2KHash, !account.Primary)
	if err != nil {
		return false, s.advance(ctx, j, j.Stage, "等待核对原离线任务", 15*time.Second)
	}
	if !task.Present {
		if !account.Primary {
			return true, s.store.ReleaseMissingRelayTask(ctx, account.UID, j.ED2KHash)
		}
		return true, nil
	}
	if task.Hash == j.ED2KHash && task.TargetCID != cid && !account.Primary {
		if s.clearOldRelayTask(ctx, j, account, task.TargetCID) {
			return true, nil
		}
		// 此次尚未发包，允许另起一次小号尝试，绝不因异目录冲突转投主账号。
		j.Attempt.NoPrimaryFallback = true
		primary, ok := s.primary(j)
		mode := s.effectivePolicy(j)
		if ok && mode != "primary_only" && mode != "conflict" {
			a := j.Attempt
			j.Attempt.TriedUIDs = append(a.TriedUIDs, account.UID)
			_, candidates, busy, cooling, err := s.relayAccountChoices(ctx, j, primary, mode)
			if err != nil {
				return false, err
			}
			if len(candidates) > 0 || busy || cooling {
				tried := j.Attempt.TriedUIDs
				detachRelayDirectory(j)
				j.Attempt = model.ED2KRelayAttempt{TriedUIDs: tried, ExpectedSHA1: a.ExpectedSHA1, NoPrimaryFallback: true}
				return false, s.advance(ctx, j, "select_account", "离线列表存在同资源其他目录任务，重新选择小号", 0)
			}
		}
		name := strings.TrimSpace(account.Name)
		if name == "" || relayPublic(name) != name {
			name = "当前共享小号"
		}
		return false, s.notSubmitted(ctx, j, name+" 的离线列表存在同资源其他目录任务，未重投")
	}
	if task.Hash != j.ED2KHash || task.TargetCID != cid {
		return false, s.notSubmitted(ctx, j, "相同离线任务属于其他目录，未重投")
	}
	j.Attempt.FreshDirectory = false
	return false, s.advance(ctx, j, prefix+"_wait", "核对已有任务", 0)
}

// 调用方已持有小号和哈希的资源锁。仅允许清除本系统旧目录的离线记录，不触碰网盘文件。
func (s *ED2KRelayService) clearOldRelayTask(ctx context.Context, j *model.ED2KRelayJob, account P115Account, cid string) bool {
	if account.Primary || account.UID == j.PrimaryUID || !organizeID(cid) || cid == "0" || !s.authorized(j, account) {
		return false
	}
	jobs, err := s.store.RelayDirectoryJobs(ctx, account.UID, cid)
	if err != nil || len(jobs) == 0 {
		return false
	}
	var owner model.ED2KRelayAttempt
	var updated []*model.ED2KRelayJob
	for i := range jobs {
		old := &jobs[i]
		if old.PrimaryUID == account.UID || old.Status != "completed" && old.Status != "failed" && old.Status != "cancelled" {
			return false
		}
		for _, a := range append(old.Cleanup, old.Attempt) {
			if a.ExecutorKind != "pool" || a.ExecutorUID != account.UID || a.TempDirCID != cid {
				continue
			}
			if !validShortRelayDirName(a.TempDirName) && !strings.HasPrefix(a.TempDirName, "Cinema115-ed2k-relay-") {
				return false
			}
			if owner.TempDirName != "" && a.TempDirName != owner.TempDirName {
				return false
			}
			owner = a
		}
		if old.ED2KHash == j.ED2KHash && old.Attempt.TempDirCID == cid && !old.Attempt.TaskRemoved {
			old.Attempt.TaskRemoved = true
			updated = append(updated, old)
		}
	}
	if owner.TempDirName == "" {
		return false
	}
	if !s.ownsRelayDirectory(ctx, account, owner) {
		// 已回收目录仍可能残留离线记录，只有明确不存在时才能依赖本地归属。
		missing, err := s.drive.DirectoryMissing(ctx, cid, account.Cookie)
		if err != nil || !missing {
			return false
		}
	}
	current, err := s.cloud.InspectED2KTask(ctx, account.Cookie, j.ED2KHash)
	if err != nil || !s.authorized(j, account) {
		return false
	}
	if current.Present {
		if current.Hash != j.ED2KHash || current.TargetCID != cid {
			return false
		}
		if err := s.deleteTasksBatch(ctx, account.Cookie, []string{j.ED2KHash}); err != nil {
			return false
		}
	}
	s.invalidateTaskCache(account.UID)
	// 旧目录后续收尾不能再按哈希删除本次新投递的记录。
	return len(updated) == 0 || s.saveRelayBatch(ctx, updated) == nil
}

func (s *ED2KRelayService) submitOfflineChecked(ctx context.Context, j *model.ED2KRelayJob, account P115Account, cid, prefix string) error {
	if err := s.advance(ctx, j, prefix+"_submit", "正在提交单条离线任务", 0); err != nil {
		return err
	}
	if !s.authorized(j, account) {
		return s.notSubmitted(ctx, j, "提交前账号或授权已变化")
	}
	err := s.cloud.SubmitURLWithCheck(ctx, account.Cookie, j.RawURL, cid, func() error {
		if !s.authorized(j, account) {
			return ErrAccountChanged
		}
		return nil
	})
	if ctx.Err() != nil {
		// 将已知的拒绝或待核对结果落盘，独立期限内不再发起网盘请求。
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	}
	if errors.Is(err, ErrAccountChanged) {
		return s.notSubmitted(ctx, j, "排队期间账号或中转授权已变化，未提交")
	}
	if account.Primary {
		s.members.accounts.recordPrimarySubmission(account, 1, err)
	} else {
		s.members.recordRelaySubmission(account, 1, err)
		j.Attempt.QuotaDebited = err == nil
	}
	s.invalidateTaskCache(account.UID)
	if relayCanReject(err) {
		return s.reject(ctx, j, err)
	}
	j.Attempt.QuotaPending = !account.Primary && err != nil
	j.Attempt.WaitPolls = 0
	return s.advance(ctx, j, prefix+"_wait", "等待原账号离线结果", 2*time.Second)
}

func (s *ED2KRelayService) reject(ctx context.Context, j *model.ED2KRelayJob, err error) error {
	if j.Attempt.ExecutorKind == "primary" {
		if until := p115.CloudRequestRetryAt(err); !until.IsZero() {
			return s.advance(ctx, j, "primary_ready", "等待主账号冷却结束", time.Until(until))
		}
		return s.notSubmitted(ctx, j, "主账号离线请求被拒绝，请检查额度或账号")
	}
	return s.rejectPoolGroup(ctx, []*model.ED2KRelayJob{j}, err)
}

func (s *ED2KRelayService) rejectPoolGroup(ctx context.Context, group []*model.ED2KRelayJob, err error) error {
	a := group[0].Attempt
	until := p115.CloudRequestRetryAt(err)
	if until.IsZero() {
		until = s.members.Pool.now().Add(time.Minute)
	}
	if account, ok := s.executor(a); ok {
		s.members.Pool.recordRelayQuota(account, p115.CloudOfflineQuota{}, until)
		if p115.CloudSubmissionCause(err) == p115.ErrCloudCredentials {
			if err := s.members.Pool.reportChecked(ctx, account, p115.ErrShareLoginRequired, nil); err != nil {
				return err
			}
		}
	}
	deferred := p115.CloudSubmissionCause(err) == p115.ErrCloudDeferred
	if deferred && a.TempDirCID != "" {
		return s.advanceRelayBatch(ctx, group, "relay_ready", "等待小号冷却结束", time.Until(until))
	}
	if a.TempDirGroupID != "" {
		d, getErr := s.store.GetED2KRelayDir(ctx, a.TempDirGroupID)
		if getErr != nil {
			return getErr
		}
		if d.State == "open" || d.State == "closing" && d.CleanupNextAt != 0 {
			d.State, d.CleanupNextAt = "closing", 0
			if saveErr := s.saveRelayDir(ctx, &d); saveErr != nil {
				return saveErr
			}
		}
	}
	for _, j := range group {
		a := j.Attempt
		detachRelayDirectory(j)
		if !deferred {
			a.TriedUIDs = append(a.TriedUIDs, a.ExecutorUID)
		}
		j.Attempt = model.ED2KRelayAttempt{TriedUIDs: a.TriedUIDs, ExpectedSHA1: a.ExpectedSHA1, NoPrimaryFallback: a.NoPrimaryFallback}
	}
	if deferred {
		return s.advanceRelayBatch(ctx, group, "select_account", "等待小号冷却结束", time.Until(until))
	}
	return s.advanceRelayBatch(ctx, group, "select_account", "本次未受理，重新选择可用账号", 0)
}

// 仅在轮询或文件核验确认原目录归属后补扣，先按版本落盘避免重复结算。
func (s *ED2KRelayService) settleRelayQuota(ctx context.Context, j *model.ED2KRelayJob, account P115Account) error {
	if !j.Attempt.QuotaPending {
		return nil
	}
	j.Attempt.QuotaPending, j.Attempt.QuotaDebited = false, true
	if err := s.save(ctx, j); err != nil {
		return err
	}
	s.members.recordRelaySubmission(account, 1, nil)
	return nil
}

func (s *ED2KRelayService) waitOffline(ctx context.Context, j *model.ED2KRelayJob, account P115Account) error {
	prefix, cid := "relay", j.Attempt.TempDirCID
	if account.Primary {
		prefix, cid = "primary", j.PrimaryTargetCID
	}
	task, err := s.inspectTask(ctx, account, j.ED2KHash, !account.Primary)
	if err == nil && !task.Present {
		// 查无任务不代表未提交。主目录只接受已知内容的精确命中；
		// 小号目录没有任务归属证据时不使用、不回收其中的文件。
		dir, files, readErr := s.drive.ReadDirectoryFiles(ctx, cid, account.Cookie)
		if readErr == nil {
			if account.Primary {
				if !relayTarget(dir, j) {
					return s.attention(ctx, j, "主账号目标目录已变化")
				}
				for _, f := range files {
					if !f.Directory && f.Name == j.Name && f.Size == j.Size && validMaterialHash(j.Attempt.ExpectedSHA1) && strings.EqualFold(f.SHA1, j.Attempt.ExpectedSHA1) {
						j.Attempt.ResultID = f.ID
						return s.advance(ctx, j, "primary_verify", "正在核对主账号已有文件", 0)
					}
				}
			} else if !relayDirectory(dir, j.Attempt) || j.Attempt.TempDirGroupID == "" && (len(files) > 1 || len(files) == 1 && (files[0].Directory || files[0].Size != j.Size)) {
				return s.attention(ctx, j, "原中转目录或文件不匹配，未重新提交")
			}
		}
		j.Attempt.MissingTaskChecks++
		if j.Attempt.MissingTaskChecks >= relayMissingTaskLimit {
			j.Stage = prefix + "_wait"
			return s.attention(ctx, j, "多次查无原离线记录，未重投，请核对原任务或放弃并清理")
		}
	}
	if err != nil || !task.Present {
		return s.advance(ctx, j, prefix+"_wait", "结果未确认，只核对原任务", 10*time.Second)
	}
	j.Attempt.MissingTaskChecks = 0
	nextWaitDelay := func() time.Duration {
		j.Attempt.WaitPolls++
		switch {
		case j.Attempt.WaitPolls <= 1:
			return 3 * time.Second
		case j.Attempt.WaitPolls == 2:
			return 5 * time.Second
		default:
			return 10 * time.Second
		}
	}
	// 精确查询可能全程不返回目标目录。未完成时只继续轮询原哈希，不认领任何文件。
	if task.Hash == j.ED2KHash && task.TargetCID == "" && task.State == "downloading" {
		return s.advance(ctx, j, prefix+"_wait", "等待离线完成", nextWaitDelay())
	}
	// 部分已完成任务只返回结果编号，下一步仍须从固定目录逐层核实归属。
	resultOnly := task.TargetCID == "" && task.ResultID != "" && task.State == "completed"
	if task.Hash != j.ED2KHash || task.TargetCID != cid && !resultOnly {
		return s.attention(ctx, j, "原离线任务失败或目录不匹配，未重新提交")
	}
	if task.TargetCID == cid {
		if err := s.settleRelayQuota(ctx, j, account); err != nil {
			return err
		}
	}
	if task.State == "failed" {
		j.Stage = prefix + "_failed"
		return s.attention(ctx, j, "原离线任务已失败，请核对原账号任务")
	}
	if task.State != "completed" {
		return s.advance(ctx, j, prefix+"_wait", "等待离线完成", nextWaitDelay())
	}
	if task.ResultID == "" && !hasPriorRelaySHA(j, j.Attempt) {
		return s.attention(ctx, j, "缺少离线结果编号和先验内容标识，请人工核对原任务")
	}
	j.Attempt.ResultID = task.ResultID
	// 同一哈希的离线任务可能按缓存原名落盘，交付主账号时仍用链接名。
	if task.ResultID != "" && task.Size == j.Size && strings.TrimSpace(task.Name) != "" &&
		!strings.ContainsAny(task.Name, "/\\") && !strings.ContainsFunc(task.Name, unicode.IsControl) {
		j.Attempt.OfflineName = task.Name
	}
	return s.advance(ctx, j, prefix+"_verify", "正在核对落盘文件", 0)
}

func (s *ED2KRelayService) instantCheck(ctx context.Context, j *model.ED2KRelayJob, primary P115Account) error {
	if s.effectivePolicy(j) == "conflict" {
		return s.notSubmitted(ctx, j, "入队策略与当前策略冲突，未提交离线任务")
	}
	sha, err := s.store.RelayVerifiedSHA1(ctx, j.ResourceKey)
	if errors.Is(err, storage.ErrED2KRelayConflict) {
		return s.attention(ctx, j, "已核验的内容标识冲突")
	}
	if err != nil {
		return err
	}
	resource, err := s.store.GetED2KSTRMResource(ctx, j.ED2KHash, j.Size)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if j.ExpectedSHA1 != "" {
		if !validMaterialHash(j.ExpectedSHA1) || sha != "" && !strings.EqualFold(j.ExpectedSHA1, sha) {
			return s.attention(ctx, j, "原资源与已核验内容标识冲突")
		}
		sha = strings.ToUpper(j.ExpectedSHA1)
	}
	if resource.Hash == j.ED2KHash && resource.Size == j.Size && validMaterialHash(resource.SHA1) && resource.Status == "ready" &&
		(j.SourceModule != "ed2k_strm" || resource.AccountID == j.PrimaryAccountID && resource.UID == j.PrimaryUID) {
		if sha != "" && !strings.EqualFold(resource.SHA1, sha) {
			return s.attention(ctx, j, "已核验的内容标识冲突")
		}
		sha = strings.ToUpper(resource.SHA1)
	}
	if validMaterialHash(sha) {
		j.Attempt = model.ED2KRelayAttempt{ExecutorKind: "instant", ExpectedSHA1: sha, NoPrimaryFallback: j.Attempt.NoPrimaryFallback}
		// 进入主账号写锁后只读一次完整目录，同时核对目标、冲突和已有文件。
		return s.upload(ctx, j, primary, nil)
	}
	// 无已知内容时短时复用主目标目录轻查，首条即可拦截漂移目标、同批后续任务零重复请求。
	dir, err := s.readPrimaryTargetLight(ctx, primary, j.PrimaryTargetCID)
	if err != nil {
		return s.advance(ctx, j, j.Stage, "等待核对主目录", 10*time.Second)
	}
	if !relayTarget(dir, j) {
		s.invalidatePrimaryTargetCache(primary, j.PrimaryTargetCID)
		return s.attention(ctx, j, "主账号目标目录已变化")
	}
	return s.advance(ctx, j, "select_account", "等待选择中转账号", 0)
}

func newShortRelayDirName() (string, error) {
	token, err := organizeToken()
	if err != nil {
		return "", err
	}
	if len(token) > 8 {
		token = token[:8]
	}
	return relayShortDirPrefix + token, nil
}

func validShortRelayDirName(name string) bool {
	suffix, ok := strings.CutPrefix(name, relayShortDirPrefix)
	if !ok || len(suffix) != 8 {
		return false
	}
	return strings.Trim(strings.ToLower(suffix), "0123456789abcdef") == ""
}

func relayNormalizedFileName(name string) string {
	return strings.ReplaceAll(name, " ", "")
}

func relayLinkNameMatches(name, actual string) bool {
	return actual == name || actual == relayNormalizedFileName(name)
}

func addRelayFileNames(names map[string]int64, j model.ED2KRelayJob) {
	for _, name := range []string{j.Name, j.Attempt.OfflineName} {
		if name != "" {
			names[name] = j.Size
			names[relayNormalizedFileName(name)] = j.Size
		}
	}
}

func (s *ED2KRelayService) uidLock(uid string) *sync.Mutex {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.uidLocks == nil {
		s.uidLocks = make(map[string]*sync.Mutex)
	}
	m, ok := s.uidLocks[uid]
	if !ok {
		m = &sync.Mutex{}
		s.uidLocks[uid] = m
	}
	return m
}

func (s *ED2KRelayService) trackDir(d model.ED2KRelayDir) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirExclusions == nil {
		s.dirExclusions = make(map[string]model.ED2KRelayDir)
	}
	if d.State == "closed" {
		delete(s.dirExclusions, d.ID)
		return
	}
	s.dirExclusions[d.ID] = d
}

// inspectTask 优先通过单页 ListED2KTasks 短时快照合并查询，非完整页或状态不明时回退单条精查。
func (s *ED2KRelayService) inspectTask(ctx context.Context, account P115Account, hash string, allowCache bool) (p115.ED2KTaskObservation, error) {
	batch, ok := s.cloud.(relayBatchCloud)
	if !allowCache || !ok {
		return s.cloud.InspectED2KTask(ctx, account.Cookie, hash)
	}
	snap, _, hit := s.cachedTaskSnapshot(account.UID)
	if !hit {
		mu := s.uidLock("task:" + account.UID)
		mu.Lock()
		var generation uint64
		snap, generation, hit = s.cachedTaskSnapshot(account.UID)
		if !hit {
			tasks, complete, err := batch.ListED2KTasks(ctx, account.Cookie, CloudDownloadBatchSize)
			if err == nil {
				s.cacheMu.Lock()
				// 提交或删除可能与列表请求交错，旧代次既不能回填也不能用于本次判断。
				if generation == s.taskGen[account.UID] {
					if s.taskCache == nil {
						s.taskCache = make(map[string]relayTaskSnapshot)
					}
					snap = relayTaskSnapshot{tasks: tasks, complete: complete, expires: time.Now().Add(2 * time.Second)}
					s.taskCache[account.UID] = snap
					hit = true
				}
				s.cacheMu.Unlock()
			}
		}
		mu.Unlock()
	}
	if hit {
		if obs, exists := snap.tasks[hash]; exists {
			if obs.State != "" && obs.State != "unknown" {
				return obs, nil
			}
		} else if snap.complete {
			return p115.ED2KTaskObservation{Present: false}, nil
		}
	}
	return s.cloud.InspectED2KTask(ctx, account.Cookie, hash)
}

func (s *ED2KRelayService) cachedTaskSnapshot(uid string) (relayTaskSnapshot, uint64, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	snap := s.taskCache[uid]
	return snap, s.taskGen[uid], time.Now().Before(snap.expires)
}

func (s *ED2KRelayService) invalidateTaskCache(uid string) {
	s.cacheMu.Lock()
	if s.taskGen == nil {
		s.taskGen = make(map[string]uint64)
	}
	s.taskGen[uid]++
	delete(s.taskCache, uid)
	s.cacheMu.Unlock()
}

func (s *ED2KRelayService) cachedSharedDir(key string) (relayDirListingCache, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	entry := s.sharedDirCache[key]
	return entry, time.Now().Before(entry.expires)
}

// readSharedDirFiles 对共享临时目录的只读列目录提供极短时快照复用，未命中目标文件时穿透强刷。
func (s *ED2KRelayService) readSharedDirFiles(ctx context.Context, uid, cid, cookie string, force bool) (p115.DriveDirectory, []p115.ShareFile, error) {
	key := uid + ":" + cid
	if !force {
		if entry, ok := s.cachedSharedDir(key); ok {
			return entry.dir, entry.files, nil
		}
	}
	mu := s.uidLock("sdir:" + key)
	mu.Lock()
	defer mu.Unlock()
	if !force {
		if entry, ok := s.cachedSharedDir(key); ok {
			return entry.dir, entry.files, nil
		}
	}
	dir, files, err := s.drive.ReadDirectoryFiles(ctx, cid, cookie)
	if err != nil {
		return p115.DriveDirectory{}, nil, err
	}
	s.cacheMu.Lock()
	if s.sharedDirCache == nil {
		s.sharedDirCache = make(map[string]relayDirListingCache)
	}
	s.sharedDirCache[key] = relayDirListingCache{dir: dir, files: files, expires: time.Now().Add(2 * time.Second)}
	s.cacheMu.Unlock()
	return dir, files, nil
}

func (s *ED2KRelayService) invalidateSharedDirCache(uid, cid string) {
	s.cacheMu.Lock()
	delete(s.sharedDirCache, uid+":"+cid)
	s.cacheMu.Unlock()
}

func relayPrimaryDirKey(primary P115Account, cid string) string {
	return primary.UID + ":" + cid + ":" + primary.ID
}

// readPrimaryTargetFiles 仅在持有主账号写锁期间调用，同目标目录短时复用列表并在写入后更新或失效。
func (s *ED2KRelayService) readPrimaryTargetFiles(ctx context.Context, primary P115Account, cid string, force bool) (p115.DriveDirectory, []p115.ShareFile, error) {
	key := relayPrimaryDirKey(primary, cid)
	if !force {
		s.cacheMu.Lock()
		entry, ok := s.primaryDirCache[key]
		s.cacheMu.Unlock()
		if ok && time.Now().Before(entry.expires) {
			return entry.dir, slices.Clone(entry.files), nil
		}
	}
	dir, files, err := s.drive.ReadDirectoryFiles(ctx, cid, primary.Cookie)
	if err != nil {
		return p115.DriveDirectory{}, nil, err
	}
	if dir.CID == cid {
		s.cachePrimaryTargetFiles(primary, dir, files)
	}
	return dir, files, nil
}

func (s *ED2KRelayService) cachePrimaryTargetFiles(primary P115Account, dir p115.DriveDirectory, files []p115.ShareFile) {
	if dir.CID == "" {
		return
	}
	key := relayPrimaryDirKey(primary, dir.CID)
	copied := slices.Clone(files)
	s.cacheMu.Lock()
	if s.primaryDirCache == nil {
		s.primaryDirCache = make(map[string]relayDirListingCache)
	}
	s.primaryDirCache[key] = relayDirListingCache{dir: dir, files: copied, expires: time.Now().Add(relayPrimaryCacheTTL)}
	s.cacheMu.Unlock()
}

func (s *ED2KRelayService) recordPrimaryTargetFile(primary P115Account, cid string, file p115.ShareFile) {
	key := relayPrimaryDirKey(primary, cid)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	entry, ok := s.primaryDirCache[key]
	if !ok || !time.Now().Before(entry.expires) {
		return
	}
	// 已发布列表不可修改，增量更新也不延长最初的有效期。
	entry.files = slices.Clone(entry.files)
	replaced := false
	for i := range entry.files {
		if entry.files[i].ID == file.ID {
			entry.files[i] = file
			replaced = true
			break
		}
	}
	if !replaced {
		entry.files = append(entry.files, file)
	}
	s.primaryDirCache[key] = entry
}

// readPrimaryTargetLight 对主账号目标目录的身份预检提供 10 秒短时复用。
func (s *ED2KRelayService) readPrimaryTargetLight(ctx context.Context, primary P115Account, cid string) (p115.DriveDirectory, error) {
	key := relayPrimaryDirKey(primary, cid)
	s.cacheMu.Lock()
	if entry, ok := s.primaryDirCache[key]; ok && time.Now().Before(entry.expires) {
		s.cacheMu.Unlock()
		return entry.dir, nil
	}
	if entry, ok := s.primaryLightCache[key]; ok && time.Now().Before(entry.expires) {
		s.cacheMu.Unlock()
		return entry.dir, nil
	}
	s.cacheMu.Unlock()
	dir, err := s.drive.ReadDirectory(ctx, cid, primary.Cookie)
	if err != nil {
		return p115.DriveDirectory{}, err
	}
	s.cacheMu.Lock()
	if s.primaryLightCache == nil {
		s.primaryLightCache = make(map[string]relayDirListingCache)
	}
	s.primaryLightCache[key] = relayDirListingCache{dir: dir, expires: time.Now().Add(relayPrimaryCacheTTL)}
	s.cacheMu.Unlock()
	return dir, nil
}

func (s *ED2KRelayService) invalidatePrimaryTargetCache(primary P115Account, cid string) {
	key := relayPrimaryDirKey(primary, cid)
	s.cacheMu.Lock()
	delete(s.primaryDirCache, key)
	delete(s.primaryLightCache, key)
	s.cacheMu.Unlock()
}

// 先完成原有的资源互斥、内容核验及目标预检，再只合并确实需要离线的任务。
func (s *ED2KRelayService) prepareRelayBatch(parent context.Context, jobs []model.ED2KRelayJob, batch relayBatchSubmitCloud) ([]model.ED2KRelayJob, error) {
	rest := make([]model.ED2KRelayJob, 0, len(jobs))
	pending := make([]*model.ED2KRelayJob, 0, len(jobs))
	type readyKey struct {
		account, uid, scope, group, cid, name string
		revision, grant                       uint64
	}
	ready := make(map[readyKey][]*model.ED2KRelayJob)
	for i := range jobs {
		j := &jobs[i]
		a := j.Attempt
		resume := j.Stage == "relay_ready" && a.ExecutorKind == "pool" && a.TempDirGroupID != "" && a.TempDirCID != ""
		selecting := (j.Stage == "instant_check" || j.Stage == "select_account") && a.ExecutorKind == ""
		if a.AbandonRequested || !resume && !selecting ||
			(j.Status != "running" && j.Status != "queued") {
			rest = append(rest, *j)
			continue
		}
		if mode := s.effectivePolicy(j); mode != "" && mode != "prefer_pool" && mode != "pool_only" {
			rest = append(rest, *j)
			continue
		}
		if j.Stage == "instant_check" {
			if err := s.step(parent, j); err != nil {
				if relayRetryLater(err) {
					continue
				}
				return nil, err
			}
			if j.Status != "running" || j.Stage != "select_account" {
				continue
			}
		} else {
			// 从选号检查点恢复时也要核对原凭据和父任务，刚完成前置检查的任务无需重复读取。
			if _, ok := s.primary(j); !ok || j.Status != "running" {
				rest = append(rest, *j)
				continue
			}
			if ok, err := s.checkRelayHash(parent, j); !ok {
				if err != nil && !relayRetryLater(err) {
					return nil, err
				}
				continue
			}
		}
		if resume {
			key := readyKey{a.ExecutorAccountID, a.ExecutorUID, a.ExecutorCredentialScope, a.TempDirGroupID, a.TempDirCID, a.TempDirName, a.ExecutorRevision, a.RelayGrant}
			ready[key] = append(ready[key], j)
		} else {
			pending = append(pending, j)
		}
	}
	for _, group := range ready {
		if len(group) == 1 {
			rest = append(rest, *group[0])
			continue
		}
		if _, err := s.batchSelectAndSubmitPool(parent, group, batch); err != nil && !relayRetryLater(err) {
			return nil, err
		}
	}
	if len(pending) >= 2 {
		selected, err := s.batchSelectAndSubmitPool(parent, pending, batch)
		if err != nil && !relayRetryLater(err) {
			return nil, err
		}
		// 已交给批量路径的任务即使发生版本冲突，也只能从下轮持久化检查点继续。
		for _, j := range pending {
			if !slices.Contains(selected, j) {
				rest = append(rest, *j)
			}
		}
	} else if len(pending) == 1 {
		rest = append(rest, *pending[0])
	}
	return rest, nil
}

func (s *ED2KRelayService) batchSelectAndSubmitPool(parent context.Context, jobs []*model.ED2KRelayJob, batch relayBatchSubmitCloud) ([]*model.ED2KRelayJob, error) {
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()
	if jobs[0].Stage == "relay_ready" {
		account, ok := s.executor(jobs[0].Attempt)
		if !ok || s.authorizeRelayGroup(jobs, account) != nil {
			return jobs, s.notSubmittedGroup(ctx, jobs, "提交前中转凭据或授权已变化")
		}
		// 冷却或重启后只能沿用原账号和目录，重新核对一次整个目录。
		for _, j := range jobs {
			j.Attempt.FreshDirectory, j.Attempt.TargetWasEmpty = false, false
		}
		return jobs, s.submitPoolBatch(ctx, jobs, account, batch)
	}
	group, account, err := s.reservePoolBatch(ctx, jobs)
	if err != nil || account.UID == "" {
		return group, err
	}
	return group, s.allocateSharedDir(ctx, group, account, batch)
}

// 先检查整组的去空格文件名和哈希，避免重复任务或名称冲突混入同一目录。
func relayGroupForUID(jobs []*model.ED2KRelayJob, uid string, limit int) []*model.ED2KRelayJob {
	names, hashes := make(map[string]bool), make(map[string]bool)
	var group []*model.ED2KRelayJob
	for _, j := range jobs {
		if len(group) >= limit {
			break
		}
		name := relayNormalizedFileName(j.Name)
		if names[name] || hashes[j.ED2KHash] || slices.Contains(j.Attempt.TriedUIDs, uid) {
			continue
		}
		group = append(group, j)
		names[name], hashes[j.ED2KHash] = true, true
	}
	return group
}

func (s *ED2KRelayService) reservePoolBatch(ctx context.Context, jobs []*model.ED2KRelayJob) ([]*model.ED2KRelayJob, P115Account, error) {
	var zero P115Account
	s.selectionMu.Lock()
	defer s.selectionMu.Unlock()
	primary, ok := s.primary(jobs[0])
	if !ok || s.members.PoolRequests.CoolingUntil() > 0 || s.members.Pool.CoolingUntil().After(time.Now()) {
		return nil, zero, nil
	}
	busy, options, _, _, err := s.relayAccountChoices(ctx, jobs[0], primary, s.effectivePolicy(jobs[0]))
	if err != nil || len(options) == 0 {
		return nil, zero, err
	}
	v := options[0]
	account, err := s.members.accounts.Get(v.ID)
	if err != nil || account.UID != v.UID || account.Revision != v.Revision {
		return nil, zero, nil
	}
	limit := min(CloudDownloadBatchSize, s.uidConcurrencyLimit()-busy[v.UID])
	group := relayGroupForUID(jobs, v.UID, limit)
	if len(group) < 2 {
		return nil, zero, nil
	}
	if relayQuotaNeedsRecheck(v.ED2KRelayQuota, s.members.Pool.now()) && s.members.RelayQuotaClient != nil {
		// 网络请求期间不占用选号锁，重新加锁后必须按最新占位及冷却重新计算容量。
		s.selectionMu.Unlock()
		q, readErr := s.members.ensureRelayQuota(ctx, account)
		s.selectionMu.Lock()
		if readErr == nil && q.Known && q.Surplus == 0 {
			readErr = p115.ErrCloudQuotaExhausted
		}
		if relayCanReject(readErr) {
			for _, j := range group {
				setRelayExecutor(j, account, "pool")
			}
			return group, zero, s.rejectPoolGroup(ctx, group, readErr)
		}
		busy, options, _, _, err = s.relayAccountChoices(ctx, jobs[0], primary, s.effectivePolicy(jobs[0]))
		if err != nil {
			return nil, zero, err
		}
		pos := slices.IndexFunc(options, func(o PoolAccountView) bool { return o.ID == v.ID && o.Revision == v.Revision && o.UID == v.UID })
		if pos < 0 {
			return nil, zero, nil
		}
		v = options[pos]
	}
	active := busy[v.UID]
	limit = min(len(group), s.uidConcurrencyLimit()-active)
	if v.ED2KRelayQuota.Known {
		limit = int(min(int64(limit), v.ED2KRelayQuota.Surplus))
	}
	if limit < 2 {
		return nil, zero, nil
	}
	group = group[:limit]
	for _, j := range group {
		setRelayExecutor(j, account, "pool")
		j.Attempt.RelayGrant = v.relayGrant
	}
	return group, account, s.saveRelayBatch(ctx, group)
}

func (s *ED2KRelayService) saveRelayBatch(ctx context.Context, group []*model.ED2KRelayJob) error {
	if len(group) == 1 {
		return s.save(ctx, group[0])
	}
	if err := s.store.SaveED2KRelayBatch(ctx, group); err != nil {
		return err
	}
	for _, j := range group {
		j.Revision++
		s.track(*j)
	}
	return nil
}

func (s *ED2KRelayService) advanceRelayBatch(ctx context.Context, group []*model.ED2KRelayJob, stage, message string, delay time.Duration) error {
	next := time.Now().Add(delay).UnixMilli()
	for _, j := range group {
		j.Stage, j.Message, j.NextRunAt = stage, message, next
	}
	return s.saveRelayBatch(ctx, group)
}

// 单条和批量都在同一 UID 锁内完成容量检查、目录创建和绑定，避免跨批超额或同名。
func (s *ED2KRelayService) allocateSharedDir(ctx context.Context, group []*model.ED2KRelayJob, account P115Account, batch relayBatchSubmitCloud) error {
	mu := s.uidLock("alloc:" + account.UID)
	mu.Lock()
	defer mu.Unlock()
	d, err := s.findRelayDirectory(ctx, group, account)
	if err != nil {
		return err
	}
	s.trackDir(d)
	for _, j := range group {
		j.TempDirGroupID, j.Attempt.TempDirGroupID, j.Attempt.TempDirName = d.ID, d.ID, d.DirName
	}
	fresh := d.DirCID == ""
	if fresh {
		if err := s.advanceRelayBatch(ctx, group, "relay_mkdir", "正在创建专属中转目录", 0); err != nil {
			return err
		}
		var cid string
		err = s.authorizeRelayGroup(group, account)
		if err == nil {
			cid, err = s.drive.CreateDirectory(ctx, "0", d.DirName, account.Cookie)
		}
		deferred := p115.CloudSubmissionCause(err) == p115.ErrCloudDeferred
		if errors.Is(err, ErrAccountChanged) || errors.Is(err, p115.ErrDriveRejected) || deferred {
			d.State, d.CleanupState, d.CleanupMessage = "closed", "done", "未创建目录"
			if saveErr := s.saveRelayDir(ctx, &d); saveErr != nil {
				return saveErr
			}
			if errors.Is(err, ErrAccountChanged) {
				return s.notSubmittedGroup(ctx, group, "中转授权已变化")
			}
			if deferred {
				return s.rejectPoolGroup(ctx, group, err)
			}
			return s.notSubmittedGroup(ctx, group, "创建中转目录被拒绝，请核对同名目录")
		}
		if err != nil || !organizeID(cid) || cid == "0" {
			return s.advanceRelayBatch(ctx, group, "relay_mkdir", "建目录结果未确认，仅核对原目录", 10*time.Second)
		}
		d.DirCID, d.State = cid, "open"
		if err := s.saveRelayDir(ctx, &d); err != nil {
			return err
		}
	}
	for _, j := range group {
		j.Attempt.TempDirCID = d.DirCID
		j.Attempt.FreshDirectory, j.Attempt.TargetWasEmpty = fresh, fresh
	}
	if err := s.advanceRelayBatch(ctx, group, "relay_ready", "等待核对中转目录", 0); err != nil {
		return err
	}
	if len(group) == 1 {
		return s.submitOffline(ctx, group[0], account, fresh)
	}
	return s.submitPoolBatch(ctx, group, account, batch)
}

func (s *ED2KRelayService) findRelayDirectory(ctx context.Context, group []*model.ED2KRelayJob, account P115Account) (model.ED2KRelayDir, error) {
	var zero model.ED2KRelayDir
	scope := ed2kCredentialScope(account)
	dirs, err := s.store.ListOpenED2KRelayDirs(ctx, account.ID, account.UID, account.credentialRevision(), scope)
	if err != nil {
		return zero, err
	}
	for _, d := range dirs {
		if !s.canReuseSharedDir(d) {
			continue
		}
		attached, err := s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
		if err != nil {
			return zero, err
		}
		if len(attached)+len(group) > relayMaxJobsPerSharedDir {
			continue
		}
		conflict := slices.ContainsFunc(attached, func(other model.ED2KRelayJob) bool {
			return other.Status == "attention" || other.Attempt.AbandonCleanup || slices.ContainsFunc(group, func(j *model.ED2KRelayJob) bool {
				name := relayNormalizedFileName(j.Name)
				return other.ED2KHash == j.ED2KHash || relayNormalizedFileName(other.Name) == name || relayNormalizedFileName(other.Attempt.OfflineName) == name
			})
		})
		if !conflict {
			return d, nil
		}
	}
	id, err := organizeToken()
	if err != nil {
		return zero, err
	}
	name, err := newShortRelayDirName()
	if err != nil {
		return zero, err
	}
	return s.store.CreateED2KRelayDir(ctx, model.ED2KRelayDir{
		ID: id, AccountID: account.ID, UID: account.UID, Revision: account.credentialRevision(), CredentialScope: scope,
		DirName: name, State: "creating", CleanupState: "none",
	})
}

func (s *ED2KRelayService) authorizeRelayGroup(group []*model.ED2KRelayJob, account P115Account) error {
	for _, j := range group {
		if !s.authorized(j, account) {
			return ErrAccountChanged
		}
	}
	return nil
}

func (s *ED2KRelayService) notSubmittedGroup(ctx context.Context, group []*model.ED2KRelayJob, message string) error {
	for _, j := range group {
		if err := s.notSubmitted(ctx, j, message); err != nil {
			return err
		}
	}
	return nil
}

// 复用目录只读取一次，排除本批同名项和无法归属到旧任务的条目。
func (s *ED2KRelayService) checkSharedEntries(ctx context.Context, group []*model.ED2KRelayJob, dir p115.DriveDirectory, files []p115.ShareFile) (bool, error) {
	a := group[0].Attempt
	if !relayDirectory(dir, a) {
		return false, s.notSubmittedGroup(ctx, group, "共享临时目录归属已变化")
	}
	siblings, err := s.store.ListED2KRelayJobsByDirGroup(ctx, a.TempDirGroupID)
	if err != nil {
		return false, err
	}
	wanted := make(map[string]bool, len(group))
	for _, j := range group {
		wanted[relayNormalizedFileName(j.Name)] = true
	}
	knownIDs := make(map[string]bool, len(siblings))
	knownNames := make(map[string]int64, len(siblings)*2)
	for _, other := range siblings {
		if wanted[relayNormalizedFileName(other.Name)] {
			continue
		}
		if id := other.Attempt.TempFileID; id != "" {
			knownIDs[id] = true
		}
		if id := other.Attempt.ResultID; id != "" && id != dir.CID {
			knownIDs[id] = true
		}
		addRelayFileNames(knownNames, other)
	}
	for _, f := range files {
		if wanted[relayNormalizedFileName(f.Name)] {
			return false, s.notSubmittedGroup(ctx, group, "共享临时目录已存在同名文件，未提交离线")
		}
		if size, ok := knownNames[f.Name]; !knownIDs[f.ID] && (!ok || f.Directory || f.Size != size) {
			return false, s.notSubmittedGroup(ctx, group, "共享临时目录存在未知条目，未提交离线")
		}
	}
	for _, j := range group {
		j.Attempt.TargetNameAbsent = true
	}
	return true, nil
}

// 先对整组预留资源，精查与发包共用同一把协调锁，不能在锁内再次申请单条资源。
func (s *ED2KRelayService) submitPoolBatch(ctx context.Context, group []*model.ED2KRelayJob, account P115Account, batch relayBatchSubmitCloud) error {
	resources := make([]p115.CloudResource, len(group))
	for i, j := range group {
		resources[i] = p115.CloudResource{Protocol: "ed2k", Hash: j.ED2KHash}
	}
	release, err := s.coordinator.acquireResources(ctx, account.UID, resources)
	if err != nil {
		return s.advanceRelayBatch(ctx, group, "relay_ready", "等待资源空闲", 10*time.Second)
	}
	defer func() { release(); s.notify() }()
	if a := group[0].Attempt; !a.FreshDirectory {
		dir, files, err := s.drive.ReadDirectoryFiles(ctx, a.TempDirCID, account.Cookie)
		if err != nil {
			return s.advanceRelayBatch(ctx, group, "relay_ready", "等待核对中转目录", 15*time.Second)
		}
		if ok, err := s.checkSharedEntries(ctx, group, dir, files); !ok {
			return err
		}
	}
	toSend := make([]*model.ED2KRelayJob, 0, len(group))
	urls := make([]string, 0, len(group))
	for _, j := range group {
		ready, err := s.precheckRelayTask(ctx, j, account, j.Attempt.TempDirCID, "relay")
		if err != nil {
			return err
		}
		if ready {
			resources[len(toSend)] = p115.CloudResource{Protocol: "ed2k", Hash: j.ED2KHash}
			toSend = append(toSend, j)
			urls = append(urls, j.RawURL)
		}
	}
	if len(toSend) == 0 {
		return nil
	}
	cid := toSend[0].Attempt.TempDirCID
	if len(toSend) == 1 {
		return s.submitOfflineChecked(ctx, toSend[0], account, cid, "relay")
	}
	if err := s.advanceRelayBatch(ctx, toSend, "relay_submit", "正在批量提交离线任务", 0); err != nil {
		return err
	}
	results, err := batch.AddURLsWithCheck(ctx, account.Cookie, urls, cid, func() error {
		return s.authorizeRelayGroup(toSend, account)
	})
	s.invalidateTaskCache(account.UID)
	// 无论发包是否超时，都只保存回执或等待核对，禁止从未发包状态恢复。
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if errors.Is(err, ErrAccountChanged) {
		return s.notSubmittedGroup(saveCtx, toSend, "排队期间账号或中转授权已变化，未提交")
	}
	if relayCanReject(err) {
		s.members.recordRelaySubmission(account, 0, err)
		return s.rejectPoolGroup(saveCtx, toSend, err)
	}
	if err == nil {
		matched := relayBatchReceipts(resources[:len(toSend)], results)
		var accepted int64
		var quotaErr error
		for _, r := range matched {
			if r.Confirmed && !r.Rejected {
				accepted++
			} else if r.Rejected && !r.Confirmed && errors.Is(r.RejectionCause, p115.ErrCloudQuotaExhausted) {
				quotaErr = p115.ErrCloudQuotaExhausted
			}
		}
		s.members.recordRelaySubmission(account, accepted, quotaErr)
		wait := toSend[:0]
		for i, j := range toSend {
			r := matched[i]
			if r.Rejected && !r.Confirmed && relayCanReject(r.RejectionCause) {
				if err := s.reject(saveCtx, j, r.RejectionCause); err != nil {
					return err
				}
				continue
			}
			j.Attempt.QuotaDebited = r.Confirmed && !r.Rejected
			wait = append(wait, j)
		}
		toSend = wait
	}
	if len(toSend) == 0 {
		return nil
	}
	for _, j := range toSend {
		j.Attempt.QuotaPending = !j.Attempt.QuotaDebited
		j.Attempt.WaitPolls = 0
	}
	return s.advanceRelayBatch(saveCtx, toSend, "relay_wait", "等待原账号离线结果", 2*time.Second)
}

// 只接受唯一且一致的哈希或链接，匿名和重复回执留在原尝试核对。
func relayBatchReceipts(resources []p115.CloudResource, results []p115.CloudURLAddResult) []p115.CloudURLAddResult {
	matched := make([]p115.CloudURLAddResult, len(resources))
	seen := make([]bool, len(resources))
	for _, r := range results {
		index := cloudChunkReceiptIndex(resources, r)
		if index < 0 {
			continue
		}
		if seen[index] {
			matched[index] = p115.CloudURLAddResult{}
			continue
		}
		seen[index] = true
		matched[index] = r
	}
	return matched
}

func relayCanReject(err error) bool {
	switch p115.CloudSubmissionCause(err) {
	case p115.ErrCloudDeferred, p115.ErrCloudCredentials, p115.ErrCloudQuotaExhausted, p115.ErrCloudListFull:
		return true
	}
	return false
}
