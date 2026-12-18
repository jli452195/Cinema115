package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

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
			sameTarget := v.PrimaryAccountID == j.PrimaryAccountID && v.PrimaryTargetCID == j.PrimaryTargetCID
			if sameTarget || v.Attempt.ExecutorKind == "pool" {
				shortID := v.ID
				if len(shortID) > 8 {
					shortID = shortID[:8]
				}
				return s.advance(ctx, j, j.Stage, fmt.Sprintf("被旧待核对任务 #%s 阻塞，可先重试或忽略旧任务", shortID), 10*time.Second)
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
		return s.mkdir(ctx, j, account, true)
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
	// 只有真正选中且没有新鲜缓存的小号才主动读配额，未知不等于耗尽。
	if refreshQuota && s.members.RelayQuotaClient != nil {
		q, err := s.members.refreshRelayQuota(ctx, account)
		if err == nil && q.Known && q.Surplus == 0 {
			return s.reject(ctx, j, p115.ErrCloudQuotaExhausted)
		}
		if cause := p115.CloudSubmissionCause(err); cause == p115.ErrCloudCredentials || cause == p115.ErrCloudDeferred || cause == p115.ErrCloudQuotaExhausted {
			return s.reject(ctx, j, err)
		}
	}
	return s.allocateSharedDir(ctx, j, account)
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
		return account, !v.ED2KRelayQuota.Known, nil
	}
	busyCount := map[string]int{}
	active, err := s.store.ListActiveRelayExclusions(ctx)
	if err != nil {
		return P115Account{}, false, err
	}
	for _, v := range active {
		if v.ID != j.ID && v.Status == "running" && v.Attempt.ExecutorUID != "" {
			busyCount[v.Attempt.ExecutorUID]++
		}
	}
	var candidates []PoolAccountView
	hasBusyPool, hasCoolingPool := false, false
	if mode != "primary_only" {
		for _, v := range s.members.AccountOptions() {
			if !v.ED2KRelayEnabled || !v.ED2KRelayEligible || v.UID == primary.UID || slices.Contains(j.Attempt.TriedUIDs, v.UID) {
				continue
			}
			switch v.Pool.State {
			case "invalid_credentials", "invalid_directory":
				continue
			}
			activeOnUID := busyCount[v.UID]
			if v.ED2KRelayQuota.Known && v.ED2KRelayQuota.Surplus <= int64(activeOnUID) {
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
			if activeOnUID >= relayMaxConcurrentPerUID {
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
	} else if mode == "pool_only" {
		return P115Account{}, false, s.attention(ctx, j, "没有可用的已授权小号，仅小号策略禁止回退")
	}
	if kind == "primary" && (busyCount[account.UID] > 0 || s.members.PoolRequests.CoolingUntil() > 0 || s.cloud.RequestCooldown(account.UID).After(time.Now())) {
		return P115Account{}, false, s.advance(ctx, j, j.Stage, "等待主账号空闲或请求冷却结束", 3*time.Second)
	}
	j.Attempts++
	a := model.ED2KRelayAttempt{AttemptSeq: j.Attempts, ExecutorKind: kind, ExecutorUID: account.UID, ExecutorAccountID: account.ID, ExecutorRevision: account.Revision, ExecutorCredentialScope: ed2kCredentialScope(account), TriedUIDs: j.Attempt.TriedUIDs, ExpectedSHA1: j.Attempt.ExpectedSHA1}
	j.Attempt = a
	if kind == "primary" {
		return P115Account{}, false, s.advance(ctx, j, "primary_ready", "等待主账号提交", 0)
	}
	return account, !candidates[0].ED2KRelayQuota.Known, s.save(ctx, j)
}

// 首次用随机任务号建专属目录。只有建目录结果不明时才能按原名找回，找回不视为新建。
func (s *ED2KRelayService) mkdir(ctx context.Context, j *model.ED2KRelayJob, account P115Account, recovering bool) error {
	a := &j.Attempt
	var cid string
	var err error
	if recovering {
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
	} else {
		if err := s.advance(ctx, j, "relay_mkdir", "正在创建专属中转目录", 0); err != nil {
			return err
		}
		if !s.authorized(j, account) {
			return s.notSubmitted(ctx, j, "中转授权已变化")
		}
		cid, err = s.drive.CreateDirectory(ctx, "0", a.TempDirName, account.Cookie)
		var deferred *p115.CloudRequestDeferredError
		if errors.Is(err, p115.ErrDriveRejected) || errors.As(err, &deferred) {
			if a.TempDirGroupID != "" {
				d, getErr := s.store.GetED2KRelayDir(ctx, a.TempDirGroupID)
				if getErr != nil {
					return getErr
				}
				if d.DirCID == "" {
					d.State, d.CleanupState, d.CleanupMessage = "closed", "done", "未创建目录"
					if saveErr := s.saveRelayDir(ctx, &d); saveErr != nil {
						return saveErr
					}
				}
			}
			if errors.Is(err, p115.ErrDriveRejected) {
				return s.notSubmitted(ctx, j, "创建中转目录被拒绝，请核对同名目录")
			}
			return s.reject(ctx, j, err)
		}
	}
	if err != nil || !organizeID(cid) || cid == "0" {
		return s.advance(ctx, j, "relay_mkdir", "建目录结果未确认，仅核对原目录", 10*time.Second)
	}
	a.TempDirCID = cid
	a.FreshDirectory = !recovering
	if a.TempDirGroupID != "" {
		if d, getErr := s.store.GetED2KRelayDir(ctx, a.TempDirGroupID); getErr == nil {
			d.DirCID = cid
			if !recovering {
				d.State = "open"
			} else if d.State == "creating" {
				d.State = "closing"
			}
			_ = s.saveRelayDir(ctx, &d)
		}
	}
	s.track(*j)
	if err := s.advance(ctx, j, "relay_ready", "等待核对中转目录", 0); err != nil || recovering {
		return err
	}
	// 同一轮确定新建的空目录才可免读，恢复检查点必须重新核对。
	return s.submitOffline(ctx, j, account, true)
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
		return mode != "pool_only" && primary.ID == a.ID && primary.Revision == a.Revision
	}
	if _, ok := s.executor(j.Attempt); !ok || mode == "primary_only" {
		return false
	}
	var v PoolAccountView
	s.members.relayView(&v, a, primary)
	return v.ED2KRelayEnabled && v.ED2KRelayEligible
}

// 仅用于确信未发送或明确未受理的离线请求。清理器只允许回收仍为空的自建目录。
func (s *ED2KRelayService) notSubmitted(ctx context.Context, j *model.ED2KRelayJob, message string) error {
	queueRelayCleanup(j)
	j.Attempt = model.ED2KRelayAttempt{ExpectedSHA1: j.Attempt.ExpectedSHA1}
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
		if dir.CID != cid || !account.Primary && (!relayDirectory(dir, *a) || a.TempDirGroupID == "" && len(files) != 0) || account.Primary && j.PrimaryTargetPath != "" && dir.Path != j.PrimaryTargetPath {
			return s.notSubmitted(ctx, j, "离线目录归属或内容已变化")
		}
		if !account.Primary && a.TempDirGroupID != "" {
			siblings, sibErr := s.store.ListED2KRelayJobsByDirGroup(ctx, a.TempDirGroupID)
			if sibErr != nil {
				return s.advance(ctx, j, j.Stage, "等待核对共享目录任务", 10*time.Second)
			}
			knownIDs := make(map[string]bool, len(siblings))
			knownNames := make(map[string]int64, len(siblings)*2)
			for _, other := range siblings {
				if other.ID == j.ID {
					continue
				}
				if other.Attempt.TempFileID != "" {
					knownIDs[other.Attempt.TempFileID] = true
				}
				if other.Attempt.ResultID != "" && other.Attempt.ResultID != cid {
					knownIDs[other.Attempt.ResultID] = true
				}
				knownNames[other.Name] = other.Size
				knownNames[relayNormalizedFileName(other.Name)] = other.Size
			}
			wantNorm := relayNormalizedFileName(j.Name)
			for _, f := range files {
				if !f.Directory && (f.Name == j.Name || relayNormalizedFileName(f.Name) == wantNorm) {
					return s.notSubmitted(ctx, j, "共享临时目录已存在同名文件，未提交离线")
				}
				if knownIDs[f.ID] {
					continue
				}
				if size, ok := knownNames[f.Name]; ok && !f.Directory && f.Size == size {
					continue
				}
				return s.notSubmitted(ctx, j, "离线目录归属或内容已变化")
			}
		}
		if account.Primary {
			a.TargetNameAbsent = true
			var existing *p115.ShareFile
			for _, f := range files {
				if f.Directory || f.Name != j.Name && f.Name != strings.ReplaceAll(j.Name, " ", "") {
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
	// 同哈希可能已属其他目录，提交前保留一次精查，小号侧优先复用短时全量列表快照。
	task, err := s.inspectTask(ctx, account, j.ED2KHash, !account.Primary)
	if err != nil {
		return s.advance(ctx, j, j.Stage, "等待核对原离线任务", 15*time.Second)
	}
	prefix := "relay"
	if account.Primary {
		prefix = "primary"
	}
	if task.Present {
		a.FreshDirectory = false
		if task.Hash != j.ED2KHash || task.TargetCID != cid {
			return s.notSubmitted(ctx, j, "相同离线任务属于其他目录，未重投")
		}
		return s.advance(ctx, j, prefix+"_wait", "核对已有任务", 0)
	}
	a.TargetWasEmpty = len(files) == 0
	if account.Primary {
		a.FreshDirectory = a.TargetWasEmpty && j.SourceModule == "ed2k_share" && s.exclusiveShareTarget(ctx, j, account, dir)
	}
	if err := s.advance(ctx, j, prefix+"_submit", "正在提交单条离线任务", 0); err != nil {
		return err
	}
	if !s.authorized(j, account) {
		return s.notSubmitted(ctx, j, "提交前账号或授权已变化")
	}
	err = s.cloud.SubmitURLWithCheck(ctx, account.Cookie, j.RawURL, cid, func() error {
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
	if err == nil && !account.Primary {
		s.members.Pool.consumeRelayQuota(account.UID)
	}
	s.invalidateTaskCache(account.UID)
	switch p115.CloudSubmissionCause(err) {
	case p115.ErrCloudDeferred, p115.ErrCloudCredentials, p115.ErrCloudQuotaExhausted, p115.ErrCloudListFull:
		return s.reject(ctx, j, err)
	}
	j.Attempt.WaitPolls = 0
	return s.advance(ctx, j, prefix+"_wait", "等待原账号离线结果", 2*time.Second)
}

func (s *ED2KRelayService) reject(ctx context.Context, j *model.ED2KRelayJob, err error) error {
	a := j.Attempt
	quota := p115.CloudOfflineQuota{Known: errors.Is(err, p115.ErrCloudQuotaExhausted)}
	until := p115.CloudRequestRetryAt(err)
	if until.IsZero() {
		until = time.Now().Add(time.Minute)
	}
	if a.ExecutorKind == "primary" {
		return s.notSubmitted(ctx, j, "主账号离线请求被拒绝，请检查额度或账号")
	}
	if account, ok := s.executor(a); ok {
		s.members.Pool.recordRelayQuota(account, quota, until)
		if p115.CloudSubmissionCause(err) == p115.ErrCloudCredentials {
			if err := s.members.Pool.reportChecked(ctx, account, p115.ErrShareLoginRequired, nil); err != nil {
				return err
			}
		}
	}
	if a.TempDirGroupID != "" {
		if d, getErr := s.store.GetED2KRelayDir(ctx, a.TempDirGroupID); getErr == nil && d.State == "open" {
			d.State = "closing"
			_ = s.saveRelayDir(ctx, &d)
		}
	}
	detachRelayDirectory(j)
	j.Attempt = model.ED2KRelayAttempt{TriedUIDs: append(a.TriedUIDs, a.ExecutorUID), ExpectedSHA1: a.ExpectedSHA1}
	return s.advance(ctx, j, "select_account", "本次未受理，重新选择可用账号", 0)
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
	}
	if err != nil || !task.Present {
		return s.advance(ctx, j, prefix+"_wait", "结果未确认，只核对原任务", 10*time.Second)
	}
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
	// 115 会从 ED2K 名称中移除半角空格。仅接受同一哈希任务明确返回的等长文件证据。
	j.Attempt.TaskStrippedSpaces = task.ResultID != "" && task.Size == j.Size && task.Name != j.Name &&
		task.Name != "" && task.Name == strings.ReplaceAll(j.Name, " ", "")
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
		j.Attempt = model.ED2KRelayAttempt{ExecutorKind: "instant", ExpectedSHA1: sha}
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
