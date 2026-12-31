package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

// 转移临时目录所有权，不改变主交付状态。共享批次目录由目录级统一清理接管；历史单任务目录沿用原清理队列。
func queueRelayCleanup(j *model.ED2KRelayJob) {
	a := j.Attempt
	if a.ExecutorKind != "pool" || a.TempDirCID == "" {
		return
	}
	if a.TempDirGroupID != "" {
		j.TempDirGroupID = a.TempDirGroupID
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待共享临时目录统一清理", 0
		return
	}
	a.TriedUIDs = nil
	j.Cleanup = append(j.Cleanup, a)
	j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
	j.Attempt.TempDirCID, j.Attempt.TempFileID, j.Attempt.TempPickCode = "", "", ""
}

// 脱组后共享目录自行清理，任务只保留历史单目录队列的调度状态。
func detachRelayDirectory(j *model.ED2KRelayJob) {
	if j.TempDirGroupID == "" && j.Attempt.TempDirGroupID == "" {
		queueRelayCleanup(j)
		return
	}
	j.TempDirGroupID = ""
	if len(j.Cleanup) == 0 {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "none", "", 0
	}
}

func (s *ED2KRelayService) cleanupAccount(j *model.ED2KRelayJob) (P115Account, bool) {
	if len(j.Cleanup) == 0 {
		return P115Account{}, false
	}
	a := j.Cleanup[0]
	account, ok := s.executor(a)
	validName := a.TempDirName == fmt.Sprintf("Cinema115-ed2k-relay-%s-%d", j.ID, a.AttemptSeq) || validShortRelayDirName(a.TempDirName)
	return account, ok && a.ExecutorKind == "pool" && a.ExecutorUID != j.PrimaryUID && a.AttemptSeq > 0 && validName && organizeID(a.TempDirCID) && a.TempDirCID != "0"
}

func scheduleRelayCleanup(j *model.ED2KRelayJob) {
	j.CleanupState, j.CleanupNextAt, j.CleanupMessage = "pending", 0, "等待重新核对清理"
}

// 只唤醒清理队列，绝不按交付状态调用业务重试。账号停用后也只能清理原凭据下已确认的目录。
func (m *MemberPlaybackService) RetryPoolCleanup(ctx context.Context, id string, revision *uint64) (retried, skipped int, err error) {
	s := m.relay
	if s == nil {
		return 0, 0, memberError("中转服务未就绪")
	}
	account, e := m.accounts.Get(id)
	if e != nil || !relayAdmin(account) {
		return 0, 0, memberError("仅管理员共享小号可重试清理")
	}
	if revision != nil && account.Revision != *revision {
		return 0, 0, ErrAccountChanged
	}
	primary, _ := m.accounts.Primary("")
	if account.UID == "" || account.Cookie == "" || accountUID(account.Cookie) != account.UID || primary.UID == account.UID {
		return 0, 0, memberError("共享小号身份无效")
	}
	jobs, skipped, e := s.store.RelayCleanupAttention(ctx, account.ID, account.UID)
	if e != nil {
		return 0, 0, e
	}
	for i := range jobs {
		j := &jobs[i]
		current, ok := s.cleanupAccount(j)
		if !ok || current.ID != account.ID || current.UID != account.UID || current.Revision != account.Revision || j.CleanupState != "attention" {
			skipped++
			continue
		}
		scheduleRelayCleanup(j)
		scheduled, err := s.store.ScheduleRelayCleanup(ctx, *j)
		if err != nil {
			return retried, skipped, err
		}
		if scheduled {
			retried++
		} else {
			skipped++
		}
	}
	dirRetried, dirErr := s.store.ScheduleRelayDirCleanup(ctx, account.ID, account.UID, "等待重新核对清理")
	if dirErr != nil {
		return retried, skipped, dirErr
	}
	retried += dirRetried
	if retried > 0 {
		s.notify()
	}
	return retried, skipped, nil
}

func (s *ED2KRelayService) cleanup(parent context.Context, j *model.ED2KRelayJob) error {
	if len(j.Cleanup) == 0 && j.TempDirGroupID != "" {
		d, err := s.store.GetED2KRelayDir(parent, j.TempDirGroupID)
		if err != nil {
			return err
		}
		if err := s.cleanupSharedDir(parent, &d); err != nil {
			return err
		}
		if updated, err := s.Get(parent, j.ID); err == nil {
			*j = updated
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()
	retry := func() error {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "attention", "清理未确认，将重新核对原账号和目录", time.Now().Add(time.Minute).UnixMilli()
		return s.saveCleanup(parent, j)
	}
	done := func() error {
		j.Cleanup = j.Cleanup[1:]
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "pending", "等待清理中转目录", 0
		if len(j.Cleanup) == 0 {
			j.CleanupState, j.CleanupMessage = "done", "临时目录清理完成"
		}
		return s.saveCleanup(parent, j)
	}
	account, ok := s.cleanupAccount(j)
	if !ok {
		return retry()
	}
	a := &j.Cleanup[0]
	release, err := s.coordinator.Acquire(ctx, account.UID, "ed2k", j.ED2KHash)
	if err != nil {
		return retry()
	}
	defer release()
	if a.DeletePending {
		// 移出根目录不能证明已删除，必须按原 CID 精查。
		missing, err := s.drive.DirectoryMissing(ctx, a.TempDirCID, account.Cookie)
		if err != nil {
			return retry()
		}
		if missing {
			return done()
		}
	}
	if a.AbandonCleanup {
		if !s.removeAbandonedTask(ctx, j, a, account) {
			return retry()
		}
	} else if a.TempFileID == "" {
		// 只有明确未受理且本次新建的空目录才能免去文件核验。
		if a.ResultID != "" || !a.FreshDirectory {
			return retry()
		}
		dir, files, err := s.drive.ReadDirectoryFiles(ctx, a.TempDirCID, account.Cookie)
		if err != nil || !relayDirectory(dir, *a) || len(files) != 0 {
			return retry()
		}
	} else if !validMaterialHash(a.ExpectedSHA1) {
		return retry()
	}
	if !a.AbandonCleanup && a.TempFileID != "" && !a.TaskRemoved {
		if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok {
			return retry()
		}
		task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, j.ED2KHash)
		if err != nil {
			return retry()
		}
		if task.Present {
			if task.Hash != j.ED2KHash || task.TargetCID != a.TempDirCID && !(task.TargetCID == "" && task.ResultID != "") || task.State != "completed" || task.ResultID != a.ResultID {
				return retry()
			}
			if _, ok := s.executor(*a); !ok {
				return retry()
			}
			if err := s.cloud.DeleteTaskKeepFiles(ctx, account.Cookie, j.ED2KHash); err != nil {
				return retry()
			}
		}
		a.TaskRemoved = true
	}
	a.DeletePending = true
	if err := s.saveCleanup(ctx, j); err != nil {
		return err
	}
	// 本地锁不能阻止外部客户端在删除任务期间移动目录或新增文件。
	if a.AbandonCleanup {
		if !s.ownsRelayDirectory(ctx, account, *a) {
			return retry()
		}
	} else if a.TempFileID != "" {
		if _, ok, err := s.relayFile(ctx, j, *a, account.Cookie); err != nil || !ok {
			return retry()
		}
	}
	if _, ok := s.executor(*a); !ok {
		return retry()
	}
	if err := s.drive.DeleteDirectory(ctx, a.TempDirCID, account.Cookie); err != nil {
		return retry()
	}
	return done()
}

func (s *ED2KRelayService) ownsRelayDirectory(ctx context.Context, account P115Account, a model.ED2KRelayAttempt) bool {
	if !organizeID(a.TempDirCID) || a.TempDirCID == "0" {
		return false
	}
	dir, err := s.drive.ReadDirectory(ctx, a.TempDirCID, account.Cookie)
	return err == nil && relayDirectory(dir, a)
}

// 删除接口只有哈希参数。持有资源锁时重新精查，防止迟到的清理误删新目录的任务。
func (s *ED2KRelayService) removeAbandonedTask(ctx context.Context, j *model.ED2KRelayJob, a *model.ED2KRelayAttempt, account P115Account) bool {
	if j.Status != "cancelled" || !a.AbandonCleanup || a.ExecutorKind != "pool" || a.ExecutorUID == j.PrimaryUID ||
		a.ExecutorAccountID != account.ID || a.ExecutorUID != account.UID || !s.ownsRelayDirectory(ctx, account, *a) {
		return false
	}
	if a.TaskRemoved {
		return true
	}
	task, err := s.cloud.InspectED2KTask(ctx, account.Cookie, j.ED2KHash)
	if err != nil {
		return false
	}
	// 目标目录缺失时必须有相同的非空结果编号，否则不能确认旧任务已经消失。
	if task.Present && (task.Hash != j.ED2KHash || task.TargetCID == "" && (a.ResultID == "" || task.ResultID != a.ResultID)) {
		return false
	}
	if task.Present && (task.TargetCID == a.TempDirCID || task.TargetCID == "") {
		if _, ok := s.executor(*a); !ok {
			return false
		}
		if err := s.deleteTasksBatch(ctx, account.Cookie, []string{j.ED2KHash}); err != nil {
			return false
		}
		s.invalidateTaskCache(account.UID)
	}
	a.TaskRemoved = true
	return true
}

func (s *ED2KRelayService) deleteTasksBatch(ctx context.Context, cookie string, hashes []string) error {
	if len(hashes) == 0 {
		return nil
	}
	if batch, ok := s.cloud.(relayBatchCloud); ok {
		return batch.DeleteTasksKeepFiles(ctx, cookie, hashes)
	}
	for _, h := range hashes {
		if err := s.cloud.DeleteTaskKeepFiles(ctx, cookie, h); err != nil {
			return err
		}
	}
	return nil
}

func (s *ED2KRelayService) sharedDirExecutor(d model.ED2KRelayDir) (P115Account, bool) {
	v, err := s.members.accounts.Get(d.AccountID)
	primary, _ := s.members.accounts.Get(s.members.accounts.PrimaryID())
	return v, err == nil && relayAdmin(v) && v.UID != primary.UID && v.UID != "" &&
		v.UID == d.UID && v.credentialRevision() == d.Revision && p115.CookieUserID(v.Cookie) == v.UID &&
		ed2kCredentialScope(v) == d.CredentialScope && validShortRelayDirName(d.DirName)
}

func (s *ED2KRelayService) saveRelayDir(ctx context.Context, d *model.ED2KRelayDir) error {
	ver, err := s.store.SaveED2KRelayDir(ctx, *d)
	if err == nil {
		d.Version = ver
		s.trackDir(*d)
	}
	return err
}

// 仅已确认未提交且准备重新选号的待核对任务可以释放目录。
func holdsRelayDirectory(j model.ED2KRelayJob, id string) bool {
	switch j.Status {
	case "queued", "running":
		return j.Attempt.TempDirGroupID == id
	case "attention":
		return j.Stage != "select_account"
	}
	return false
}

// 与分配共用同一把锁，先封口并确定本轮范围，再释放锁访问网盘。
func (s *ED2KRelayService) planSharedCleanup(ctx context.Context, d *model.ED2KRelayDir) ([]model.ED2KRelayJob, bool, error) {
	mu := s.uidLock("alloc:" + d.UID)
	mu.Lock()
	defer mu.Unlock()
	jobs, err := s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
	if err != nil {
		return nil, false, err
	}
	heldIDs, heldHashes := make(map[string]bool), make(map[string]bool)
	attention := false
	abandon := slices.ContainsFunc(jobs, func(j model.ED2KRelayJob) bool { return j.Attempt.AbandonCleanup })
	if abandon {
		d.State = "closing"
	}
	for _, j := range jobs {
		if !holdsRelayDirectory(j, d.ID) && !(abandon && (j.Status == "queued" || j.Status == "running" || j.Status == "attention")) {
			continue
		}
		attention = attention || j.Status == "attention"
		heldHashes[j.ED2KHash] = true
		if id := j.Attempt.TempFileID; id != "" {
			heldIDs[id] = true
		}
		if id := j.Attempt.ResultID; id != "" && id != d.DirCID {
			heldIDs[id] = true
		}
	}
	if len(heldHashes) > 0 {
		now := time.Now()
		d.CleanupNextAt = now.Add(time.Minute).UnixMilli()
		if d.State == "open" && (attention || !s.canReuseSharedDir(*d)) {
			d.State = "closing"
		}
		if d.State == "open" {
			d.CleanupNextAt = time.UnixMilli(d.CreatedAt).Add(s.sharedDirReuseWindow()).UnixMilli()
		}
		var early []model.ED2KRelayJob
		for _, j := range jobs {
			a := j.Attempt
			if a.AbandonCleanup && !a.TaskRemoved && !heldHashes[j.ED2KHash] {
				early = append(early, j)
				continue
			}
			if j.Status != "completed" || j.CleanupState != "pending" || len(j.Cleanup) != 0 ||
				a.ExecutorKind != "pool" || a.ExecutorUID != d.UID || a.TempFileID == "" ||
				heldIDs[a.TempFileID] || heldIDs[a.ResultID] || heldHashes[j.ED2KHash] {
				continue
			}
			due := time.UnixMilli(j.UpdatedAt).Add(s.earlyCleanupDelay())
			if due.After(now) {
				d.CleanupNextAt = min(d.CleanupNextAt, due.UnixMilli())
			} else if d.DirCID != "" {
				early = append(early, j)
			}
		}
		return early, false, s.saveRelayDir(ctx, d)
	}
	// 短暂等待下一波待选号任务，不让其他长时间下载的任务阻塞清理。
	if s.canReuseSharedDir(*d) && len(jobs) < relayMaxJobsPerSharedDir && time.Since(time.UnixMilli(d.UpdatedAt)) < 5*time.Second {
		pending, err := s.store.HasRelayJobsAwaitingAccount(ctx)
		if err != nil || pending {
			return nil, false, err
		}
	}
	if d.State != "closing" {
		d.State = "closing"
		if d.CleanupState == "none" {
			d.CleanupState = "pending"
			d.CleanupMessage = "等待清理共享临时目录"
		}
		err = s.saveRelayDir(ctx, d)
	}
	return jobs, true, err
}

// 已在规划时保存下次检查时间，网盘临时失败只留待下轮复核，不改变交付状态。
func (s *ED2KRelayService) cleanupEarlyEntries(ctx context.Context, d model.ED2KRelayDir, jobs []model.ED2KRelayJob) error {
	account, ok := s.sharedDirExecutor(d)
	if !ok || !organizeID(d.DirCID) || d.DirCID == "0" {
		return nil
	}
	dir, files, err := s.drive.ReadDirectoryFiles(ctx, d.DirCID, account.Cookie)
	if err != nil || dir.CID != d.DirCID || dir.ParentCID != "0" || dir.Name != d.DirName {
		return nil
	}
	entries := make(map[string]p115.ShareFile, len(files))
	for _, f := range files {
		entries[f.ID] = f
	}
	var selected []*model.ED2KRelayJob
	var ids []string
	for i := range jobs {
		j := &jobs[i]
		a := j.Attempt
		var id string
		if f, found := entries[a.TempFileID]; found {
			if f.Directory || f.Size != j.Size {
				continue
			}
			id = f.ID
		} else if f, found := entries[a.ResultID]; found && a.ResultID != "" && a.ResultID != d.DirCID {
			child, matched, err := s.resultChild(ctx, d.DirCID, f, account.Cookie)
			if err != nil || !matched || child.ID != a.TempFileID || child.Size != j.Size {
				continue
			}
			id = f.ID
		}
		// 条目已消失时只需收尾任务记录，不再按文件名寻找替代项。
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
		selected = append(selected, j)
	}
	if len(selected) == 0 {
		return nil
	}
	defer s.invalidateSharedDirCache(d.UID, d.DirCID)
	if ok, err := s.removeSharedTasks(ctx, d, selected); !ok {
		return err
	}
	if len(ids) > 0 {
		batch, canBatch := s.drive.(relayBatchDeleteDrive)
		for len(ids) > 0 {
			if _, ok := s.sharedDirExecutor(d); !ok {
				return nil
			}
			n := min(len(ids), p115.DriveMutationBatchLimit)
			if canBatch {
				err = batch.DeleteEntriesBatch(ctx, d.DirCID, ids[:n], account.Cookie)
			} else {
				n = 1
				err = s.drive.DeleteDirectory(ctx, ids[0], account.Cookie)
			}
			if err != nil {
				return nil
			}
			ids = ids[n:]
		}
	}
	for _, j := range selected {
		j.CleanupState, j.CleanupMessage, j.CleanupNextAt = "done", "临时文件已提前清理", 0
	}
	return s.saveRelayBatch(ctx, selected)
}

// 每次上游删除成功后立即记录对应哈希，后续失败重试不再触碰已释放的任务。
func (s *ED2KRelayService) removeSharedTasks(ctx context.Context, d model.ED2KRelayDir, jobs []*model.ED2KRelayJob) (bool, error) {
	var resources []p115.CloudResource
	for _, j := range jobs {
		if !j.Attempt.TaskRemoved {
			resources = append(resources, p115.CloudResource{Protocol: "ed2k", Hash: j.ED2KHash})
		}
	}
	if len(resources) == 0 {
		return true, nil
	}
	release, err := s.coordinator.acquireResources(ctx, d.UID, resources)
	if err != nil {
		return false, nil
	}
	defer release()
	// 规划后可能已有新任务预检并释放旧记录，锁内重读本地清理权。
	current, err := s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
	if err != nil {
		return false, err
	}
	revisions := make(map[string]int64, len(current))
	for _, j := range current {
		revisions[j.ID] = j.Revision
	}
	var hashes []string
	for _, j := range jobs {
		if revisions[j.ID] != j.Revision {
			return false, nil
		}
		if !j.Attempt.TaskRemoved && !slices.Contains(hashes, j.ED2KHash) {
			hashes = append(hashes, j.ED2KHash)
		}
	}
	limit := 40
	if _, ok := s.cloud.(relayBatchCloud); !ok {
		limit = 1
	}
	for len(hashes) > 0 {
		n := min(len(hashes), limit)
		chunk := hashes[:n]
		hashes = hashes[n:]
		account, ok := s.sharedDirExecutor(d)
		if !ok {
			return false, nil
		}
		err := s.deleteTasksBatch(ctx, account.Cookie, chunk)
		s.invalidateTaskCache(d.UID)
		if err != nil {
			return false, nil
		}
		updated := make([]*model.ED2KRelayJob, 0, len(chunk))
		for _, j := range jobs {
			if !j.Attempt.TaskRemoved && slices.Contains(chunk, j.ED2KHash) {
				j.Attempt.TaskRemoved = true
				updated = append(updated, j)
			}
		}
		if err := s.saveRelayBatch(ctx, updated); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *ED2KRelayService) cleanupAbandonedEntry(ctx context.Context, d model.ED2KRelayDir, j *model.ED2KRelayJob) (bool, error) {
	a := &j.Attempt
	account, ok := s.sharedDirExecutor(d)
	if !ok || a.TempDirGroupID != d.ID || a.TempDirCID != d.DirCID || a.TempDirName != d.DirName ||
		a.ExecutorUID != d.UID || a.ExecutorAccountID != d.AccountID || a.ExecutorCredentialScope != d.CredentialScope ||
		a.ExecutorRevision != d.Revision || j.PrimaryUID == d.UID || j.Status != "cancelled" {
		return false, nil
	}
	if a.TaskRemoved {
		return true, nil
	}
	release, err := s.coordinator.Acquire(ctx, d.UID, "ed2k", j.ED2KHash)
	if err != nil {
		return false, nil
	}
	defer release()
	if !s.removeAbandonedTask(ctx, j, a, account) {
		return false, nil
	}
	if len(j.Cleanup) == 0 {
		j.CleanupState, j.CleanupMessage = "pending", "等待共享临时目录统一清理"
	}
	return true, s.save(ctx, j)
}

// 同组仍有慢任务时只回收已核验的完成项和明确放弃的离线记录，全部结束后再统一删目录。
func (s *ED2KRelayService) cleanupSharedDir(parent context.Context, d *model.ED2KRelayDir) error {
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()

	jobs, final, err := s.planSharedCleanup(ctx, d)
	if err != nil {
		return err
	}
	if !final {
		if len(jobs) == 0 {
			return nil
		}
		early := jobs[:0]
		for i := range jobs {
			if jobs[i].Attempt.AbandonCleanup {
				j := &jobs[i]
				removed, err := s.cleanupAbandonedEntry(ctx, *d, j)
				if err != nil {
					return err
				}
				// 只标记本项，不能让同组在途任务一起进入清理异常。
				if !removed && len(j.Cleanup) == 0 && j.CleanupState != "attention" {
					j.CleanupState, j.CleanupMessage = "attention", "离线记录归属未确认，保留共享临时目录"
					if err := s.saveCleanup(parent, j); err != nil {
						return err
					}
				}
			} else {
				early = append(early, jobs[i])
			}
		}
		if len(early) == 0 {
			return nil
		}
		return s.cleanupEarlyEntries(ctx, *d, early)
	}

	markAttention := func(msg string) error {
		d.State = "closing"
		d.CleanupState = "attention"
		d.CleanupMessage = msg
		d.CleanupNextAt = time.Now().Add(time.Minute).UnixMilli()
		return s.saveRelayDir(parent, d)
	}
	markDone := func() error {
		d.State = "closed"
		d.CleanupState = "done"
		d.CleanupMessage = "临时目录清理完成"
		d.CleanupNextAt = 0
		if err := s.saveRelayDir(parent, d); err != nil {
			return err
		}
		s.mu.Lock()
		for _, j := range jobs {
			if len(j.Cleanup) == 0 {
				delete(s.exclusions, j.ID)
			}
		}
		s.mu.Unlock()
		return nil
	}

	account, ok := s.sharedDirExecutor(*d)
	if !ok {
		return markAttention("清理未确认，原共享小号凭据或身份已变化")
	}

	// 若建目录结果不明而无 CID，先核对根目录是否实际创建。
	if d.DirCID == "" {
		root, rows, readErr := s.drive.ReadDirectoryFiles(ctx, "0", account.Cookie)
		if readErr != nil || root.CID != "0" {
			return markAttention("清理未确认，暂时无法核对小号根目录")
		}
		foundCID := ""
		for _, v := range rows {
			if v.Name != d.DirName {
				continue
			}
			if !v.Directory || foundCID != "" {
				return markAttention("小号根目录存在同名冲突，未自动删除")
			}
			foundCID = v.ID
		}
		if foundCID == "" {
			return markDone()
		}
		d.DirCID = foundCID
		if err := s.saveRelayDir(parent, d); err != nil {
			return err
		}
	}

	if !organizeID(d.DirCID) || d.DirCID == "0" {
		return markAttention("共享临时目录编号无效")
	}

	if d.DeletePending {
		missing, err := s.drive.DirectoryMissing(ctx, d.DirCID, account.Cookie)
		if err != nil {
			return markAttention("清理未确认，将重新核对原账号和目录")
		}
		if missing {
			return markDone()
		}
	}

	// 终审目录身份和内部全部条目，严禁误删外部新增文件或被移出根目录的目录。
	dir, files, err := s.drive.ReadDirectoryFiles(ctx, d.DirCID, account.Cookie)
	if err != nil {
		missing, missErr := s.drive.DirectoryMissing(ctx, d.DirCID, account.Cookie)
		if missErr == nil && missing {
			return markDone()
		}
		return markAttention("清理未确认，暂时无法读取临时目录")
	}
	if dir.CID != d.DirCID || dir.ParentCID != "0" || dir.Name != d.DirName {
		return markAttention("共享临时目录归属已变化，未自动删除")
	}

	// 只有显式放弃且其余任务均已交付，才允许按整个专属目录回收。
	abandoned, othersDelivered := false, true
	for i := range jobs {
		j := &jobs[i]
		if j.Attempt.AbandonCleanup {
			removed, err := s.cleanupAbandonedEntry(ctx, *d, j)
			if err != nil {
				return err
			}
			if !removed {
				return markAttention("放弃清理未确认，请核对原小号和专属目录")
			}
			abandoned = true
		} else if j.Status != "completed" || j.DeliveredFileID == "" {
			othersDelivered = false
		}
	}
	if abandoned && othersDelivered {
		files = nil
	}

	// 常规清理必须核验目录内每一个文件都属于本目录关联任务。
	expectedIDs := make(map[string]model.ED2KRelayJob, len(jobs))
	expectedResultDirs := make(map[string]model.ED2KRelayJob)
	expectedNames := make(map[string]int64, len(jobs)*2)
	submitted := make([]*model.ED2KRelayJob, 0, len(jobs))

	for i := range jobs {
		j := jobs[i]
		// 放弃项独立精查过离线记录，历史取消记录不能据此认领未知文件。
		if j.Attempt.AbandonCleanup {
			continue
		}
		if j.Status == "cancelled" && j.Attempt.TempFileID == "" && j.DeliveredFileID == "" {
			continue
		}
		if j.Attempt.TempFileID != "" {
			expectedIDs[j.Attempt.TempFileID] = j
		}
		if j.Attempt.ResultID != "" && j.Attempt.ResultID != d.DirCID {
			expectedResultDirs[j.Attempt.ResultID] = j
		}
		submittedOnPool := j.Attempt.ExecutorKind == "pool" && j.Attempt.ExecutorUID == d.UID &&
			(j.Attempt.TempFileID != "" || j.DeliveredFileID != "" ||
				j.Stage == "relay_submit" || j.Stage == "relay_wait" || j.Stage == "relay_verify" ||
				j.Stage == "instant_upload" || j.Stage == "primary_verify" || j.Stage == "completed" || j.Stage == "relay_failed")
		if submittedOnPool {
			if j.Attempt.TempFileID == "" {
				addRelayFileNames(expectedNames, j)
			}
			if !j.Attempt.TaskRemoved {
				submitted = append(submitted, &jobs[i])
			}
		}
	}

	for _, f := range files {
		if f.Directory {
			owner, ok := expectedResultDirs[f.ID]
			if !ok {
				return markAttention("临时目录存在未知子目录，未自动删除")
			}
			child, ok, err := s.resultChild(ctx, d.DirCID, f, account.Cookie)
			if err != nil || !ok || child.Size != owner.Size {
				return markAttention("临时结果子目录核验失败，未自动删除")
			}
			if owner.Attempt.TempFileID != "" && child.ID != owner.Attempt.TempFileID {
				return markAttention("临时结果子目录文件已变化，未自动删除")
			}
			continue
		}
		if owner, ok := expectedIDs[f.ID]; ok {
			if f.Size != owner.Size {
				return markAttention("临时目录文件大小已变化，未自动删除")
			}
			continue
		}
		if expectedSize, ok := expectedNames[f.Name]; ok && f.Size == expectedSize {
			continue
		}
		return markAttention("临时目录存在未知文件，未自动删除")
	}

	if !d.TasksRemoved && len(submitted) > 0 {
		if ok, err := s.removeSharedTasks(ctx, *d, submitted); err != nil {
			return err
		} else if !ok {
			return markAttention("批量删除小号离线任务记录未确认，将重试")
		}
		d.TasksRemoved = true
		if err := s.saveRelayDir(parent, d); err != nil {
			return err
		}
	}

	d.DeletePending = true
	if err := s.saveRelayDir(parent, d); err != nil {
		return err
	}
	if _, ok := s.sharedDirExecutor(*d); !ok {
		return markAttention("删除目录前小号凭据已变化")
	}
	if abandoned && !s.ownsRelayDirectory(ctx, account, model.ED2KRelayAttempt{TempDirCID: d.DirCID, TempDirName: d.DirName}) {
		return markAttention("删除前共享临时目录归属已变化")
	}
	if err := s.drive.DeleteDirectory(ctx, d.DirCID, account.Cookie); err != nil {
		return markAttention("删除共享临时目录未确认，将重新核对")
	}
	s.invalidateSharedDirCache(d.UID, d.DirCID)
	return markDone()
}
