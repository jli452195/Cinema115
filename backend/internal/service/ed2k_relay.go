package service

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type ED2KRelayInput struct {
	InitialPolicy                                         string
	SourceModule, RequestKey, RawURL, ExpectedSHA1        string
	PrimaryAccountID, PrimaryTargetCID, PrimaryTargetPath string
	PrimaryRevision                                       uint64
}

type relayDrive interface {
	ReadDirectory(context.Context, string, string) (p115.DriveDirectory, error)
	PlaybackRangeSHA1(context.Context, *p115.DownloadInfo, int64, int64) (string, error)
	ReadDirectoryFiles(context.Context, string, string) (p115.DriveDirectory, []p115.ShareFile, error)
	CreateDirectory(context.Context, string, string, string) (string, error)
	PickCodeInstantInfo(context.Context, string, string) (*p115.DownloadInfo, error)
	UploadRelay(context.Context, *p115.DownloadInfo, string, string, string) (*p115.InstantUploadResult, error)
	RelayFileInfo(context.Context, string, string) (p115.DrivePlaybackFile, error)
	DeleteDirectory(context.Context, string, string) error
	DirectoryMissing(context.Context, string, string) (bool, error)
}
type relayBatchDeleteDrive interface {
	DeleteEntriesBatch(context.Context, string, []string, string) error
}
type relayCloud interface {
	SubmitURLWithCheck(context.Context, string, string, string, func() error) error
	InspectED2KTask(context.Context, string, string) (p115.ED2KTaskObservation, error)
	DeleteTaskKeepFiles(context.Context, string, string) error
	WithRequestGate(context.Context) context.Context
	RequestCooldown(string) time.Time
}

type ED2KRelayService struct {
	onDone              []func(model.ED2KRelayJob)
	store               *storage.Store
	members             *MemberPlaybackService
	cache               *PlaybackCache
	drive               relayDrive
	cloud               relayCloud
	coordinator         *CloudDownloadCoordinator
	wake                chan struct{}
	mu                  sync.RWMutex
	exclusions          map[string][]model.ED2KRelayAttempt
	dirExclusions       map[string]model.ED2KRelayDir
	selectionMu         sync.Mutex
	maxConcurrentPerUID int
	dirReuseWindow      time.Duration
	cleanupDelay        time.Duration
	cacheMu             sync.Mutex
	uidLocks            map[string]*sync.Mutex
	taskCache           map[string]relayTaskSnapshot
	taskGen             map[string]uint64
	sharedDirCache      map[string]relayDirListingCache
	primaryDirCache     map[string]relayDirListingCache
	primaryLightCache   map[string]relayDirListingCache
}

func NewED2KRelayService(ctx context.Context, db *storage.Store, members *MemberPlaybackService, cache *PlaybackCache, drive *p115.ShareClient, cloud *p115.CloudClient, coord *CloudDownloadCoordinator) (*ED2KRelayService, error) {
	if db == nil || members == nil || members.Pool == nil || members.accounts == nil || cache == nil || drive == nil || cloud == nil || coord == nil {
		return nil, errors.New("中转依赖不完整")
	}
	s := &ED2KRelayService{
		store: db, members: members, cache: cache, drive: drive, cloud: cloud, coordinator: coord,
		wake: make(chan struct{}, 1), exclusions: make(map[string][]model.ED2KRelayAttempt), dirExclusions: make(map[string]model.ED2KRelayDir),
	}
	jobs, err := db.ListActiveRelayExclusions(ctx)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		s.track(j)
	}
	dirs, err := db.ListActiveED2KRelayDirs(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		s.trackDir(d)
	}
	drive.ExcludeRelayFile = s.Excluded
	cache.excludeRelay = s.Excluded
	members.RelayQuotaClient = cloud
	members.relay = s
	return s, nil
}

// 排除集按真实 UID 隔离。复制快照，避免后台修改清理队列时与播放读并发。
func (s *ED2KRelayService) track(j model.ED2KRelayJob) {
	entries := append([]model.ED2KRelayAttempt(nil), j.Cleanup...)
	if j.Attempt.TempDirCID != "" && !(j.CleanupState == "done" && len(j.Cleanup) == 0) {
		entries = append(entries, j.Attempt)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(entries) > 0 {
		s.exclusions[j.ID] = entries
	} else {
		delete(s.exclusions, j.ID)
	}
}
func (s *ED2KRelayService) Excluded(uid, id, cid string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.dirExclusions {
		if d.UID == uid && d.DirCID != "" && (cid == d.DirCID || id == d.DirCID) {
			return true
		}
	}
	for _, group := range s.exclusions {
		for _, a := range group {
			if a.ExecutorUID == uid && (cid != "" && (cid == a.TempDirCID || cid == a.ResultID) || id != "" && id == a.TempFileID) {
				return true
			}
		}
	}
	return false
}

var relaySensitive = regexp.MustCompile(`(?i)(?:https?://|cookie|(?:authorization|token|uid|seid|cid|sign|signature|password)\s*[:=]|[0-9]+:[a-z0-9_-]{20,})`)

// 只保留标准 ED2K 文件声明，丢弃可夹带地址、签名的附加来源字段。
func (s *ED2KRelayService) Submit(ctx context.Context, in ED2KRelayInput) (model.ED2KRelayJob, error) {
	var zero model.ED2KRelayJob
	switch in.SourceModule {
	case "ed2k_share", "ed2k_strm", "cloud_download":
	default:
		return zero, generationInputError("未知 ED2K 中转来源")
	}
	claim, err := parseED2KFile(in.RawURL)
	if in.ExpectedSHA1 != "" && !validMaterialHash(in.ExpectedSHA1) || err != nil || !validRelayName(claim.Name) || strings.TrimSpace(in.RequestKey) == "" || len(in.RequestKey) > 512 || in.PrimaryAccountID == "" || !organizeID(in.PrimaryTargetCID) || in.PrimaryTargetPath != "" && (!organizePath(in.PrimaryTargetPath) || relaySensitive.MatchString(in.PrimaryTargetPath)) {
		return zero, generationInputError("中转文件或目标参数无效")
	}
	a, err := s.members.accounts.Primary(in.PrimaryAccountID)
	if err != nil || !relayPrimary(a) || in.PrimaryRevision != 0 && (in.PrimaryRevision < a.credentialRevision() || in.PrimaryRevision > a.Revision) {
		return zero, ErrAccountChanged
	}
	id, err := organizeToken()
	if err != nil {
		return zero, err
	}
	raw := "ed2k://|file|" + url.PathEscape(claim.Name) + "|" + strconv.FormatInt(claim.Size, 10) + "|" + claim.Hash + "|/"
	if in.SourceModule == "cloud_download" {
		release, err := s.coordinator.Acquire(ctx, a.UID, "ed2k", claim.Hash)
		if err != nil {
			return zero, err
		}
		defer release()
	}
	if in.InitialPolicy == "" {
		in.InitialPolicy = s.members.Pool.Settings().ED2KRelayMode
	}
	switch in.InitialPolicy {
	case "", "prefer_pool", "primary_only", "pool_only":
	default:
		return zero, generationInputError("中转策略无效")
	}
	request := model.ED2KRelayJob{ID: id, InitialPolicy: in.InitialPolicy, ExpectedSHA1: strings.ToUpper(in.ExpectedSHA1), SourceModule: in.SourceModule, RequestKey: DirectLinkKey("ed2k-relay", in.RequestKey), ResourceKey: ed2kResourceKey(claim.Hash, claim.Size), ED2KHash: claim.Hash, Size: claim.Size, Name: claim.Name, RawURL: raw, PrimaryAccountID: a.ID, PrimaryUID: a.UID, PrimaryCredentialScope: ed2kCredentialScope(a), PrimaryTargetCID: in.PrimaryTargetCID, PrimaryTargetPath: in.PrimaryTargetPath}
	j, _, err := s.store.SubmitOrGetED2KRelayJob(ctx, request)
	if err != nil && !errors.Is(err, storage.ErrED2KRelayConflict) {
		// 提交响应丢失或请求被取消时，使用独立期限按原键找回，严禁再次写入。
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		prev, e := s.store.ED2KRelayByRequest(check, request.RequestKey)
		if e != nil {
			return zero, errors.Join(p115.ErrCloudSubmissionUncertain, err)
		}
		if !storage.SameRelayRequest(prev, request) {
			return zero, storage.ErrED2KRelayConflict
		}
		j, err = prev, nil
	}
	if err == nil {
		s.notify()
	}
	return j, err
}
func (s *ED2KRelayService) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *ED2KRelayService) Get(ctx context.Context, id string) (model.ED2KRelayJob, error) {
	return s.store.GetED2KRelayJob(ctx, id)
}
func relayPrimary(a P115Account) bool {
	return a.Primary && a.UID != "" && p115.CookieUserID(a.Cookie) == a.UID && a.OwnerUserID == "" && a.Ownership != "member" && !IsMemberAccount(a.ID)
}
func (s *ED2KRelayService) primary(j *model.ED2KRelayJob) (P115Account, bool) {
	a, err := s.members.accounts.Primary(j.PrimaryAccountID)
	return a, err == nil && relayPrimary(a) && a.UID == j.PrimaryUID && ed2kCredentialScope(a) == j.PrimaryCredentialScope
}
func (s *ED2KRelayService) executor(a model.ED2KRelayAttempt) (P115Account, bool) {
	v, err := s.members.accounts.Get(a.ExecutorAccountID)
	primary, _ := s.members.accounts.Get(s.members.accounts.PrimaryID())
	return v, err == nil && relayAdmin(v) && v.UID != primary.UID && v.UID != "" && v.UID == a.ExecutorUID && v.credentialRevision() == a.ExecutorRevision && p115.CookieUserID(v.Cookie) == v.UID && ed2kCredentialScope(v) == a.ExecutorCredentialScope
}

func (s *ED2KRelayService) save(ctx context.Context, j *model.ED2KRelayJob) error {
	revision, err := s.store.SaveED2KRelayJob(ctx, *j)
	return s.savedRelay(j, revision, err)
}

func (s *ED2KRelayService) saveCleanup(ctx context.Context, j *model.ED2KRelayJob) error {
	revision, err := s.store.SaveED2KRelayCleanup(ctx, *j)
	return s.savedRelay(j, revision, err)
}

func (s *ED2KRelayService) savedRelay(j *model.ED2KRelayJob, revision int64, err error) error {
	if err == nil {
		j.Revision = revision
		s.track(*j)
	}
	return err
}

// 有界并发推进交付与清理，单个慢请求有期限，退出由主进程等待。
func (s *ED2KRelayService) Run(ctx context.Context) error {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		jobs, err := s.store.DueED2KRelayJobs(ctx, time.Now(), CloudDownloadBatchSize)
		if err != nil {
			return err
		}
		if len(jobs) > 0 {
			if err := s.runJobBatch(ctx, jobs); err != nil {
				return err
			}
		}
		cleanups, err := s.store.DueED2KRelayCleanups(ctx, time.Now(), 8)
		if err != nil {
			return err
		}
		for i := range cleanups {
			if len(cleanups[i].Cleanup) == 0 {
				continue
			}
			if err := s.cleanup(ctx, &cleanups[i]); err != nil && !relayRetryLater(err) {
				return err
			}
		}
		dirs, err := s.store.DueED2KRelayDirCleanups(ctx, time.Now(), 8)
		if err != nil {
			return err
		}
		for i := range dirs {
			if err := s.cleanupSharedDir(ctx, &dirs[i]); err != nil && !relayRetryLater(err) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
			// 批次连续入队（例如 40 集分享约耗时 120ms）时做 200ms 聚批缓冲，避免第 1 条抢跑拆包。
			coalesce := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				coalesce.Stop()
				return nil
			case <-coalesce.C:
			}
		case <-ticker.C:
		}
	}
	return nil
}

func (s *ED2KRelayService) runJobBatch(ctx context.Context, jobs []model.ED2KRelayJob) error {
	batch, supported := s.cloud.(relayBatchSubmitCloud)
	if supported && len(jobs) >= 2 {
		var err error
		jobs, err = s.prepareRelayBatch(ctx, jobs, batch)
		if err != nil && !relayRetryLater(err) {
			return err
		}
	}
	return s.runRelaySteps(ctx, jobs)
}

func relayRetryLater(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, storage.ErrED2KRelayConflict)
}

func (s *ED2KRelayService) runRelaySteps(ctx context.Context, jobs []model.ED2KRelayJob) error {
	if len(jobs) == 1 {
		err := s.step(ctx, &jobs[0])
		if relayRetryLater(err) {
			return nil
		}
		return err
	}
	sem := make(chan struct{}, relayWorkerConcurrency)
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	for i := range jobs {
		if ctx.Err() != nil {
			break
		}
		job := jobs[i]
		sem <- struct{}{}
		wg.Add(1)
		go func(j model.ED2KRelayJob) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.step(ctx, &j); err != nil && !relayRetryLater(err) {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}(job)
	}
	wg.Wait()
	return firstErr
}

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

type ED2KRelayBlocker = model.ED2KRelayBlocker

type ED2KRelayJobView struct {
	Blocker             *ED2KRelayBlocker `json:"blocker,omitempty"`
	CanRetryCleanup     bool              `json:"canRetryCleanup,omitempty"`
	CanDelete           bool              `json:"canDelete"`
	ID                  string            `json:"id"`
	SourceModule        string            `json:"sourceModule"`
	Name                string            `json:"name"`
	Size                int64             `json:"size"`
	PrimaryTargetPath   string            `json:"primaryTargetPath"`
	Status              string            `json:"status"`
	Stage               string            `json:"stage"`
	Message             string            `json:"message"`
	ExecutorKind        string            `json:"executorKind"`
	ExecutorAccountName string            `json:"executorAccountName"`
	Attempts            int               `json:"attempts"`
	CleanupState        string            `json:"cleanupState"`
	CleanupMessage      string            `json:"cleanupMessage"`
	DeliveredFileID     string            `json:"deliveredFileId"`
	CreatedAt           int64             `json:"createdAt"`
	UpdatedAt           int64             `json:"updatedAt"`
}

func relayPublic(v string) string {
	if relaySensitive.MatchString(v) || strings.Contains(strings.ToLower(v), "ed2k://") {
		return "已隐藏敏感内容"
	}
	return v
}
func (s *ED2KRelayService) View(j model.ED2KRelayJob) ED2KRelayJobView {
	ctx := context.Background()
	deletable, _ := s.store.DeletableED2KRelayJobs(ctx, []string{j.ID})
	return s.jobView(ctx, j, deletable[j.ID])
}

func blocksRelay(old, j model.ED2KRelayJob) bool {
	return old.Status == "attention" && old.PendingWrite() && old.ID != j.ID && old.ResourceKey == j.ResourceKey &&
		(old.Attempt.ExecutorKind == "pool" || old.PrimaryAccountID == j.PrimaryAccountID && old.PrimaryTargetCID == j.PrimaryTargetCID)
}

func (s *ED2KRelayService) Blocker(ctx context.Context, j model.ED2KRelayJob) *ED2KRelayBlocker {
	if j.Status != "queued" {
		return nil
	}
	jobs, err := s.store.RelayResourceAttention(ctx, j.ResourceKey, j.ID)
	if err != nil {
		return nil
	}
	for _, v := range jobs {
		if blocksRelay(v, j) {
			return s.blockerView(v)
		}
	}
	return nil
}

func (s *ED2KRelayService) blockerView(j model.ED2KRelayJob) *ED2KRelayBlocker {
	return &ED2KRelayBlocker{JobID: j.ID, SourceModule: j.SourceModule, Name: relayPublic(j.Name), PrimaryTargetPath: relayPublic(j.PrimaryTargetPath),
		ExecutorAccountName: s.executorName(j), Message: relayPublic(j.Message), CanDismiss: j.Status == "attention"}
}

func (s *ED2KRelayService) executorName(j model.ED2KRelayJob) string {
	var name string
	if a, err := s.members.accounts.Get(j.Attempt.ExecutorAccountID); err == nil && a.UID == j.Attempt.ExecutorUID && (relayAdmin(a) || relayPrimary(a)) {
		name = relayPublic(a.Name)
	}
	return name
}

func canRetryRelayCleanup(j model.ED2KRelayJob) bool {
	return j.Status == "cancelled" && j.HasRelayCleanup()
}

func (s *ED2KRelayService) jobView(ctx context.Context, j model.ED2KRelayJob, canDelete bool) ED2KRelayJobView {
	name := s.executorName(j)
	return ED2KRelayJobView{
		Blocker: s.Blocker(ctx, j), CanRetryCleanup: canRetryRelayCleanup(j), CanDelete: canDelete,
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
	page := jobs[:min(len(jobs), limit)]
	ids := make([]string, len(page))
	for i := range page {
		ids[i] = page[i].ID
	}
	deletable, err := s.store.DeletableED2KRelayJobs(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	out := make([]ED2KRelayJobView, 0, len(page))
	for _, j := range page {
		out = append(out, s.jobView(ctx, j, deletable[j.ID]))
	}
	return out, len(jobs) > limit, nil
}

// 仅无外部写入或明确失败的尝试可以重新选号。任何不明写入只重查原目标。
func relayCanRestart(j model.ED2KRelayJob) bool {
	return j.Status == "failed" && j.Stage == "instant_upload" && j.Attempt.TempDirCID == "" ||
		j.Status == "attention" && (j.Stage == "instant_check" || j.Stage == "select_account" || j.Stage == "primary_ready" || j.Stage == "relay_ready")
}

// 异目录冲突后只能在原中转任务内重新选号，父任务换绑会丢失禁止回退主账号的约束。
func relayCanReplaceJob(j model.ED2KRelayJob) bool {
	return relayCanRestart(j) && !(j.Status == "attention" && j.Attempt.NoPrimaryFallback)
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
	case canRetryRelayCleanup(j):
		if j.CleanupState == "pending" && j.Attempt.AbandonCleanup {
			s.notify()
			return j, nil
		}
		// 旧版忽略操作只解除了资源锁，显式重试只补排清理，不能重新投递。
		abandonRelay(&j)
	case j.CleanupState == "attention" && j.Status != "attention" && j.Status != "failed":
		if j.TempDirGroupID != "" && len(j.Cleanup) == 0 && !(j.Attempt.AbandonCleanup && !j.Attempt.TaskRemoved) {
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
			j.Stage, j.Attempt = "instant_check", model.ED2KRelayAttempt{NoPrimaryFallback: j.Attempt.NoPrimaryFallback}
			j.Status = "queued"
		} else {
			// 保留原资源互斥和临时文件排除，重启也不能让新任务抢占。
			j.Status = "running"
			j.Attempt.MissingTaskChecks = 0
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

func (s *ED2KRelayService) Delete(ctx context.Context, id string) error {
	if err := s.store.DeleteED2KRelayJob(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.exclusions, id)
	s.mu.Unlock()
	return nil
}

// 仅管理员明确放弃的任务允许按专属目录清理，原账号与目录校验仍由清理器执行。
func abandonRelay(j *model.ED2KRelayJob) {
	j.Status, j.Message, j.NextRunAt = "cancelled", "已手动放弃中转任务", 0
	j.Attempt.AbandonRequested = false
	if j.Attempt.ExecutorKind == "pool" && j.Attempt.TempDirCID != "" && j.CleanupState != "done" {
		j.Attempt.AbandonCleanup = true
		queueRelayCleanup(j)
	}
	for i := range j.Cleanup {
		if j.Cleanup[i].ExecutorKind == "pool" && j.Cleanup[i].TempDirCID != "" {
			j.Cleanup[i].AbandonCleanup = true
			scheduleRelayCleanup(j)
		}
	}
}
func (s *ED2KRelayService) Dismiss(ctx context.Context, id string) (model.ED2KRelayJob, error) {
	j, err := s.Get(ctx, id)
	if err != nil {
		return j, err
	}
	if j.Status != "attention" {
		return j, storage.ErrED2KRelayConflict
	}
	abandonRelay(&j)
	if err := s.advance(ctx, &j, j.Stage, j.Message, 0); err != nil {
		return j, err
	}
	return j, nil
}

func verifiedRelayDelivery(j model.ED2KRelayJob, source, hash string, size int64, accountID, uid, cid string) bool {
	// 云下载允许已精查的直接结果子目录。平铺分享和缓存仍要求文件直接位于指定目录。
	inTarget := j.DeliveredParentCID == cid || source == "cloud_download" && j.Attempt.ExecutorKind == "primary" &&
		j.Attempt.ResultID != "" && j.Attempt.ResultID == j.DeliveredParentCID && j.DeliveredParentCID != "0" && organizeID(j.DeliveredParentCID)
	nameMatches := j.DeliveredName == j.Name || j.Attempt.ExecutorKind == "primary" && relayOfflineNameMatches(j.Name, j.Attempt, j.DeliveredName)
	return j.SourceModule == source && j.ED2KHash == hash && j.Size == size && j.PrimaryAccountID == accountID && j.PrimaryUID == uid && j.PrimaryTargetCID == cid &&
		j.Status == "completed" && inTarget && organizeID(j.DeliveredFileID) && j.DeliveredFileID != "0" && j.DeliveredPickCode != "" && validMaterialHash(j.DeliveredSHA1) && nameMatches && (j.ExpectedSHA1 == "" || strings.EqualFold(j.DeliveredSHA1, j.ExpectedSHA1))
}

func relayProgress(j model.ED2KRelayJob) string {
	if j.Message == "" {
		return "等待中转处理"
	}
	return "ED2K 中转：" + relayPublic(j.Message)
}

const relayQuotaZeroRecheckInterval = 6 * time.Hour

func relayQuotaNeedsRecheck(q ED2KRelayQuota, now time.Time) bool {
	if !q.Known {
		return true
	}
	if q.Surplus > 0 {
		return false
	}
	checked := time.UnixMilli(q.CheckedAt).In(time.Local)
	if q.CheckedAt <= 0 || now.Sub(checked) >= relayQuotaZeroRecheckInterval {
		return true
	}
	y, m, d := now.In(time.Local).Date()
	cy, cm, cd := checked.Date()
	return y != cy || m != cm || d != cd
}

func summaryQuota(a P115Account) ED2KRelayQuota {
	return ED2KRelayQuota{
		accountID: a.ID, epoch: a.RelayEpoch,
		Known: a.Summary.OfflineQuotaKnown, Surplus: a.Summary.OfflineQuotaSurplus,
		Total: a.Summary.OfflineQuotaTotal, CheckedAt: a.Summary.OfflineQuotaCheckedAt,
	}
}

// 调用方持有池锁。扣减不改变校准时间，同一时刻以内存中已扣减的余额为准。
func (p *DynamicPool) relayQuotaLocked(a P115Account) ED2KRelayQuota {
	q := p.relayQuota[a.UID]
	if a.Cookie == "" {
		return ED2KRelayQuota{CoolingUntil: q.CoolingUntil}
	}
	if q.accountID == a.ID && q.epoch != a.RelayEpoch || !q.Known || a.Summary.OfflineQuotaCheckedAt > q.CheckedAt {
		saved := summaryQuota(a)
		saved.CoolingUntil = q.CoolingUntil
		return saved
	}
	return q
}

type ED2KRelayQuota struct {
	accountID    string
	epoch        uint64
	Known        bool  `json:"known"`
	Surplus      int64 `json:"surplus"`
	Total        int64 `json:"total"`
	CheckedAt    int64 `json:"checkedAt"`
	CoolingUntil int64 `json:"coolingUntil"`
}

func relayAdmin(a P115Account) bool {
	return !a.Primary && a.ID != "" && !IsMemberAccount(a.ID) && a.OwnerUserID == "" && (a.Ownership == "" || a.Ownership == "admin")
}
func relayEligible(a, primary P115Account, mode string) string {
	switch {
	case !relayAdmin(a):
		return "仅管理员共享小号可参与中转"
	case primary.UID == "" || !primary.Primary || p115.CookieUserID(primary.Cookie) != primary.UID:
		return "请先登录主账号"
	case a.UID == "" || p115.CookieUserID(a.Cookie) != a.UID:
		return "请先登录小号"
	case a.UID == primary.UID:
		return "与主账号为同一 UID"
	case mode != "" && mode != "enabled":
		return "小号已停用或正在排空"
	}
	return ""
}

// 与池健康检查保持相同的锁顺序，保存授权时账号和主账号均不可被替换。
func (s *MemberPlaybackService) SetED2KRelay(ctx context.Context, id string, enabled bool, revision *uint64) error {
	p := s.Pool
	p.mu.Lock()
	defer p.mu.Unlock()
	s.accounts.mu.RLock()
	defer s.accounts.mu.RUnlock()
	var a, primary P115Account
	for _, v := range s.accounts.value.Accounts {
		if v.Primary {
			primary = v
		}
		if v.ID == id {
			a = v
		}
	}
	if !relayAdmin(a) {
		return memberError("仅管理员共享小号可配置中转")
	}
	if revision != nil && *revision != a.Revision {
		return ErrAccountChanged
	}
	d := p.clone()
	if enabled {
		if hint := relayEligible(a, primary, d.Modes[id]); hint != "" {
			return memberError(hint)
		}
		if h := d.Health[id]; h.Revision == a.Revision && h.State == "invalid_credentials" {
			return memberError("小号登录已失效")
		}
		if d.Accounts == nil {
			d.Accounts = make(map[string]model.PlaybackPoolAccount)
		}
		binding := d.Accounts[id]
		if !binding.ED2KRelayEnabled || binding.ED2KRelayUID != a.UID || binding.ED2KRelayEpoch != a.RelayEpoch {
			// 撤权后重新开启不能让旧尝试恢复写入权，原凭据仍可用于收尾。
			d.Generation++
			d.Accounts[id] = model.PlaybackPoolAccount{ED2KRelayEnabled: true, ED2KRelayUID: a.UID, ED2KRelayEpoch: a.RelayEpoch, ED2KRelayGrant: d.Generation}
		}
	} else {
		delete(d.Accounts, id)
	}
	return p.save(ctx, d)
}
func (s *MemberPlaybackService) relayView(v *PoolAccountView, a, primary P115Account) {
	p := s.Pool
	p.mu.Lock()
	defer p.mu.Unlock()
	v.ED2KRelayHint = relayEligible(a, primary, p.doc.Modes[a.ID])
	v.ED2KRelayEligible = v.ED2KRelayHint == ""
	binding := p.doc.Accounts[a.ID]
	v.relayGrant = binding.ED2KRelayGrant
	// 仅正常分配中的小号可保留授权，临时登录失效时也允许主动关闭。
	v.ED2KRelayEnabled = relayAdmin(a) && a.UID != "" && a.Cookie != "" && (p.doc.Modes[a.ID] == "" || p.doc.Modes[a.ID] == "enabled") && binding.ED2KRelayEnabled && binding.ED2KRelayUID == a.UID && binding.ED2KRelayEpoch == a.RelayEpoch
	if h := p.doc.Health[a.ID]; h.Revision == a.Revision && h.State == "invalid_credentials" {
		v.ED2KRelayEligible = false
		v.ED2KRelayHint = "小号登录已失效"
	}
	q := p.relayQuotaLocked(a)
	now := p.now().UnixMilli()
	q.CoolingUntil = max(q.CoolingUntil, p.doc.GlobalUntil, s.PoolRequests.CoolingUntil(), v.Pool.RetryAt)
	if q.CoolingUntil <= now {
		q.CoolingUntil = 0
	}
	v.ED2KRelayQuota = q
}

func (p *DynamicPool) RelayActiveLeases(uid string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return poolUIDOccupancy(p.doc, uid, p.now().UnixMilli()).total
}

func (s *MemberPlaybackService) RelayBackground(ctx context.Context) context.Context {
	return p115.WithBackgroundBudget(p115.WithRequestBudget(ctx, &s.PoolRequests))
}

func (p *DynamicPool) recordRelayQuota(a P115Account, value p115.CloudOfflineQuota, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recordRelayQuotaLocked(a, value, until)
}

func (p *DynamicPool) recordRelayQuotaLocked(a P115Account, value p115.CloudOfflineQuota, until time.Time) ED2KRelayQuota {
	q := p.relayQuotaLocked(a)
	if value.Known {
		q.accountID, q.epoch = a.ID, a.RelayEpoch
		q.Known = true
		q.Surplus, q.Total = max(0, value.Surplus), max(0, value.Total)
		q.CheckedAt = p.now().UnixMilli()
	}
	q.CoolingUntil = max(q.CoolingUntil, until.UnixMilli())
	p.setRelayQuotaLocked(a.UID, q)
	return q
}

func (p *DynamicPool) setRelayQuotaLocked(uid string, q ED2KRelayQuota) {
	if p.relayQuota == nil {
		p.relayQuota = make(map[string]ED2KRelayQuota)
	}
	p.relayQuota[uid] = q
}

// 整批只记一次，明确耗尽优先于同包中的受理回执。必须按原配置记账，不能用 UID 反查凭据。
func (s *MemberPlaybackService) recordRelaySubmission(a P115Account, accepted int64, err error) {
	p := s.Pool
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p115.CloudSubmissionCause(err) == p115.ErrCloudQuotaExhausted:
		quota := p115.CloudOfflineQuota{Known: true, Total: p.relayQuotaLocked(a).Total}
		q := p.recordRelayQuotaLocked(a, quota, time.Time{})
		_ = s.accounts.MarkOfflineQuotaExhausted(a, q.CheckedAt)
	case err == nil && accepted > 0:
		p.consumeRelayQuota(a, accepted)
		_ = s.accounts.ConsumeOfflineQuota(a, accepted)
	}
}

// 调用方持有池锁，首次扣减也可直接使用重启后恢复的余额。
func (p *DynamicPool) consumeRelayQuota(a P115Account, count int64) {
	q := p.relayQuotaLocked(a)
	if q.Known && q.Surplus > 0 {
		q.Surplus = max(0, q.Surplus-count)
		p.setRelayQuotaLocked(a.UID, q)
	}
}

// 选号锁外合并同一 UID 的并发探测。进入探测前再次检查，避免前一个请求刚完成又重复查询。
func (s *MemberPlaybackService) ensureRelayQuota(ctx context.Context, a P115Account) (p115.CloudOfflineQuota, error) {
	result, err, _ := s.accounts.quotaReads.Do("pool:"+a.UID, func() (any, error) {
		p := s.Pool
		p.mu.Lock()
		q := p.relayQuotaLocked(a)
		p.mu.Unlock()
		if !relayQuotaNeedsRecheck(q, p.now()) {
			return p115.CloudOfflineQuota{Known: true, Surplus: q.Surplus, Total: q.Total}, nil
		}
		value, err := s.refreshRelayQuota(ctx, a)
		if q.Known && !value.Known && !relayCanReject(err) {
			// 复核失败不能把已知的零余额当作可用，也不推进上次校准时间。
			return p115.CloudOfflineQuota{Known: true, Total: q.Total}, nil
		}
		return value, err
	})
	return result.(p115.CloudOfflineQuota), err
}

func (s *MemberPlaybackService) refreshRelayQuota(ctx context.Context, a P115Account) (p115.CloudOfflineQuota, error) {
	ctx, cancel := context.WithTimeout(s.RelayBackground(ctx), 4*time.Second)
	defer cancel()
	value, err := s.RelayQuotaClient.OfflineQuota(ctx, a.Cookie)
	if err != nil {
		value = p115.CloudOfflineQuota{}
	}
	p := s.Pool
	p.mu.Lock()
	q := p.recordRelayQuotaLocked(a, value, p115.CloudRequestRetryAt(err))
	if value.Known {
		_ = s.accounts.SaveOfflineQuota(a, value, q.CheckedAt)
	}
	p.mu.Unlock()
	_ = s.PersistPoolCooling()
	return value, err
}
