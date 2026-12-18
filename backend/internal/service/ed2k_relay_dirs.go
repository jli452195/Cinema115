package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

const (
	relayShortDirPrefix      = "Cinema115-r-"
	relayPrimaryCacheTTL     = 10 * time.Second
	relayMaxConcurrentPerUID = 4
	relayMaxJobsPerSharedDir = 50
	relayWorkerConcurrency   = 4
)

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
			tasks, complete, err := batch.ListED2KTasks(ctx, account.Cookie, 100)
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

// allocateSharedDir 为共享小号分配或复用一个打开的短名专属临时目录。
// 同目录内禁止出现原名或去空格后同名冲突，单目录上限 50 个任务且存在 attention 任务时不接收新任务。
func (s *ED2KRelayService) allocateSharedDir(ctx context.Context, j *model.ED2KRelayJob, account P115Account) error {
	mu := s.uidLock("alloc:" + account.UID)
	mu.Lock()
	defer mu.Unlock()

	scope := ed2kCredentialScope(account)
	openDirs, err := s.store.ListOpenED2KRelayDirs(ctx, account.ID, account.UID, account.Revision, scope)
	if err != nil {
		return err
	}
	wantNorm := relayNormalizedFileName(j.Name)
	for _, d := range openDirs {
		attached, err := s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
		if err != nil {
			return err
		}
		if len(attached) >= relayMaxJobsPerSharedDir {
			continue
		}
		conflict := false
		for _, other := range attached {
			if other.Status == "attention" || other.ED2KHash == j.ED2KHash ||
				other.Name == j.Name || relayNormalizedFileName(other.Name) == wantNorm {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		// 复用已有打开的共享临时目录，0 次建目录请求，直接进入提交。
		j.TempDirGroupID = d.ID
		j.Attempt.TempDirGroupID = d.ID
		j.Attempt.TempDirCID = d.DirCID
		j.Attempt.TempDirName = d.DirName
		j.Attempt.FreshDirectory = true
		j.Attempt.TargetWasEmpty = true
		s.trackDir(d)
		if err := s.advance(ctx, j, "relay_ready", "复用共享中转目录", 0); err != nil {
			return err
		}
		return s.submitOffline(ctx, j, account, true)
	}

	// 没有可复用的打开目录，创建新的短名专属临时目录。
	dirID, err := organizeToken()
	if err != nil {
		return err
	}
	dirName, err := newShortRelayDirName()
	if err != nil {
		return err
	}
	dirRec, err := s.store.CreateED2KRelayDir(ctx, model.ED2KRelayDir{
		ID:              dirID,
		AccountID:       account.ID,
		UID:             account.UID,
		Revision:        account.Revision,
		CredentialScope: scope,
		DirName:         dirName,
		State:           "creating",
		CleanupState:    "none",
	})
	if err != nil {
		return err
	}
	s.trackDir(dirRec)
	j.TempDirGroupID = dirRec.ID
	j.Attempt.TempDirGroupID = dirRec.ID
	j.Attempt.TempDirName = dirName
	return s.mkdir(ctx, j, account, false)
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
		v.UID == d.UID && v.Revision == d.Revision && p115.CookieUserID(v.Cookie) == v.UID &&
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

// cleanupSharedDir 在同目录任务结束后统一校验、批量删任务记录并一次删目录。
func (s *ED2KRelayService) cleanupSharedDir(parent context.Context, d *model.ED2KRelayDir) error {
	ctx, cancel := context.WithTimeout(s.cloud.WithRequestGate(s.members.RelayBackground(parent)), 45*time.Second)
	defer cancel()
	defer s.members.PersistPoolCooling()

	jobs, err := s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
	if err != nil {
		return err
	}
	hasAttention := false
	for _, j := range jobs {
		if !holdsRelayDirectory(j, d.ID) {
			continue
		}
		if j.Status != "attention" {
			return nil
		}
		hasAttention = true
	}
	if hasAttention {
		if d.State == "open" {
			d.State = "closing"
		}
		d.CleanupNextAt = time.Now().Add(30 * time.Second).UnixMilli()
		return s.saveRelayDir(parent, d)
	}
	// 短暂等待下一波待选号任务，不让其他长时间下载的任务阻塞清理。
	if d.State == "open" && len(jobs) < relayMaxJobsPerSharedDir && time.Since(time.UnixMilli(d.UpdatedAt)) < 5*time.Second {
		pending, err := s.store.HasRelayJobsAwaitingAccount(ctx)
		if err != nil || pending {
			return err
		}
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

	// 进入关闭清理流程，阻止并发分配再复用该目录。
	mu := s.uidLock("alloc:" + d.UID)
	mu.Lock()
	// 加锁后复查一次是否有新任务刚刚接入。
	jobs, err = s.store.ListED2KRelayJobsByDirGroup(ctx, d.ID)
	if err != nil {
		mu.Unlock()
		return err
	}
	for _, j := range jobs {
		if holdsRelayDirectory(j, d.ID) {
			mu.Unlock()
			return nil
		}
	}
	if d.State != "closing" {
		d.State = "closing"
		if d.CleanupState == "none" {
			d.CleanupState = "pending"
			d.CleanupMessage = "等待清理共享临时目录"
		}
		if err := s.saveRelayDir(parent, d); err != nil {
			mu.Unlock()
			return err
		}
	}
	mu.Unlock()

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

	// 核验目录内每一个文件都属于本目录关联任务。
	expectedIDs := make(map[string]model.ED2KRelayJob, len(jobs))
	expectedResultDirs := make(map[string]model.ED2KRelayJob)
	expectedNames := make(map[string]int64, len(jobs)*2)
	hashesToDelete := make([]string, 0, len(jobs))
	seenHash := make(map[string]struct{}, len(jobs))

	for _, j := range jobs {
		// 忽略只解除阻塞，不能据此认领未知文件或删除同哈希任务。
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
				expectedNames[j.Name] = j.Size
				expectedNames[relayNormalizedFileName(j.Name)] = j.Size
			}
			if _, ok := seenHash[j.ED2KHash]; !ok {
				seenHash[j.ED2KHash] = struct{}{}
				hashesToDelete = append(hashesToDelete, j.ED2KHash)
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
			// 目录级结果编号且无先验哈希时，仍要求文件名与原始/去空格规范名一致，防止替换文件被误删。
			if owner.Attempt.ResultID != f.ID && !hasPriorRelaySHA(&owner, owner.Attempt) && f.Name != relayOfflineName(owner.Name, owner.Attempt) {
				return markAttention("临时目录文件名称已变化，未自动删除")
			}
			continue
		}
		if expectedSize, ok := expectedNames[f.Name]; ok && f.Size == expectedSize {
			continue
		}
		return markAttention("临时目录存在未知文件，未自动删除")
	}

	if !d.TasksRemoved && len(hashesToDelete) > 0 {
		if _, ok := s.sharedDirExecutor(*d); !ok {
			return markAttention("删除任务前小号凭据已变化")
		}
		if err := s.deleteTasksBatch(ctx, account.Cookie, hashesToDelete); err != nil {
			return markAttention("批量删除小号离线任务记录未确认，将重试")
		}
		s.invalidateTaskCache(d.UID)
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
	if err := s.drive.DeleteDirectory(ctx, d.DirCID, account.Cookie); err != nil {
		return markAttention("删除共享临时目录未确认，将重新核对")
	}
	s.invalidateSharedDirCache(d.UID, d.DirCID)
	return markDone()
}
