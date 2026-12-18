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
type relayCloud interface {
	SubmitURLWithCheck(context.Context, string, string, string, func() error) error
	InspectED2KTask(context.Context, string, string) (p115.ED2KTaskObservation, error)
	DeleteTaskKeepFiles(context.Context, string, string) error
	WithRequestGate(context.Context) context.Context
	RequestCooldown(string) time.Time
}

type ED2KRelayService struct {
	onDone            []func(model.ED2KRelayJob)
	store             *storage.Store
	members           *MemberPlaybackService
	cache             *PlaybackCache
	drive             relayDrive
	cloud             relayCloud
	coordinator       *CloudDownloadCoordinator
	wake              chan struct{}
	mu                sync.RWMutex
	exclusions        map[string][]model.ED2KRelayAttempt
	dirExclusions     map[string]model.ED2KRelayDir
	selectionMu       sync.Mutex
	cacheMu           sync.Mutex
	uidLocks          map[string]*sync.Mutex
	taskCache         map[string]relayTaskSnapshot
	taskGen           map[string]uint64
	sharedDirCache    map[string]relayDirListingCache
	primaryDirCache   map[string]relayDirListingCache
	primaryLightCache map[string]relayDirListingCache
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
	if err != nil || !relayPrimary(a) || in.PrimaryRevision != 0 && a.Revision != in.PrimaryRevision {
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
	return v, err == nil && relayAdmin(v) && v.UID != primary.UID && v.UID != "" && v.UID == a.ExecutorUID && v.Revision == a.ExecutorRevision && p115.CookieUserID(v.Cookie) == v.UID && ed2kCredentialScope(v) == a.ExecutorCredentialScope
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
		jobs, err := s.store.DueED2KRelayJobs(ctx, time.Now(), 16)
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
			if err := s.cleanup(ctx, &cleanups[i]); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, storage.ErrED2KRelayConflict) {
				return err
			}
		}
		dirs, err := s.store.DueED2KRelayDirCleanups(ctx, time.Now(), 8)
		if err != nil {
			return err
		}
		for i := range dirs {
			if err := s.cleanupSharedDir(ctx, &dirs[i]); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, storage.ErrED2KRelayConflict) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
		case <-ticker.C:
		}
	}
	return nil
}

func (s *ED2KRelayService) runJobBatch(ctx context.Context, jobs []model.ED2KRelayJob) error {
	if len(jobs) == 1 {
		if err := s.step(ctx, &jobs[0]); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, storage.ErrED2KRelayConflict) {
			return err
		}
		return nil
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
			if err := s.step(ctx, &j); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, storage.ErrED2KRelayConflict) {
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
