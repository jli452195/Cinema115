package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
	"strm115/backend/internal/strm"
)

type ED2KSTRMStore interface {
	GetED2KSTRMSettings(context.Context) (model.ED2KSTRMSettings, error)
	SaveED2KSTRMSettings(context.Context, model.ED2KSTRMSettings) error
	GetED2KSTRMCache(context.Context, string) (model.ED2KSTRMCache, error)
	SaveED2KSTRMCache(context.Context, model.ED2KSTRMCache) error
	SaveED2KSTRMResource(context.Context, model.ED2KSTRMResource) error
	ListED2KSTRMResources(context.Context) ([]model.ED2KSTRMResource, error)
	ListED2KSTRMTargets(context.Context) ([]model.ED2KSTRMTarget, error)
	SaveED2KSTRMTarget(context.Context, model.ED2KSTRMTarget) error
	DeleteED2KSTRMTarget(context.Context, string) error
	ListED2KSTRMTasks(context.Context) ([]model.ED2KSTRMTask, error)
	SaveED2KSTRMTask(context.Context, model.ED2KSTRMTask) error
	DeleteED2KSTRMTask(context.Context, string) error
	SaveED2KSTRMImport(context.Context, []model.ED2KSTRMResource, []model.ED2KSTRMTask) error
	SaveED2KSTRMResume(context.Context, []model.ED2KSTRMResource, []model.ED2KSTRMTask) error
}

type ED2KSTRMClient interface {
	CreateDirectory(context.Context, string, string, string) (string, error)
	ReadDirectory(context.Context, string, string) (p115.DriveDirectory, error)
	ReadDirectoryFiles(context.Context, string, string) (p115.DriveDirectory, []p115.ShareFile, error)
	DirectoryMissing(context.Context, string, string) (bool, error)
	FindPlaybackFileBySHA1Quick(context.Context, string, string) (*p115.DrivePlaybackFile, error)
	PickCodeInstantInfo(context.Context, string, string) (*p115.DownloadInfo, error)
	PickCodeInstantInfoForFile(context.Context, p115.DrivePlaybackFile, string) (*p115.DownloadInfo, error)
	VerifiedPlaybackURL(context.Context, p115.DrivePlaybackFile, string, string) (string, error)
	InstantUpload(context.Context, *p115.DownloadInfo, string, string, func(p115.InstantProgress)) (*p115.InstantUploadResult, error)
	CompletePlaybackUpload(context.Context, *p115.DownloadInfo, string, *p115.InstantUploadResult, string, string) (p115.DrivePlaybackFile, string, error)
}

type ED2KTaskReader interface {
	InspectED2KTask(context.Context, string, string) (p115.ED2KTaskObservation, error)
}

type ed2kRequestGate interface {
	WithRequestGate(context.Context) context.Context
	RequestCooldown(string) time.Time
}

// ED2KSTRMService 独立管理资源与可恢复缓存；读接口不提交离线任务。
type ED2KSTRMService struct {
	Relay     *ED2KRelayService
	Store     ED2KSTRMStore
	Accounts  *P115Accounts
	Client    ED2KSTRMClient
	Cloud     ED2KTaskReader
	Downloads *CloudDownloadService
	Playback  *PlaybackCache
	Root      string
	Logs      *GenerationLogs
	mu        sync.Mutex
	resources map[string]model.ED2KSTRMResource
	targets   map[string]model.ED2KSTRMTarget
	tasks     map[string]model.ED2KSTRMTask
	pinned    map[string]P115Account
	active    string
	wake      chan struct{}
	links     DirectLinkCache
}

func NewED2KSTRMService(ctx context.Context, store ED2KSTRMStore, accounts *P115Accounts, client ED2KSTRMClient, cloud ED2KTaskReader, downloads *CloudDownloadService, root string) (*ED2KSTRMService, error) {
	rows, err := store.ListED2KSTRMResources(ctx)
	if err != nil {
		return nil, err
	}
	targets, err := store.ListED2KSTRMTargets(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := store.ListED2KSTRMTasks(ctx)
	if err != nil {
		return nil, err
	}
	s := &ED2KSTRMService{Store: store, Accounts: accounts, Client: client, Cloud: cloud, Downloads: downloads, Root: root, resources: make(map[string]model.ED2KSTRMResource, len(rows)), pinned: make(map[string]P115Account), wake: make(chan struct{}, 1)}
	for _, v := range rows {
		s.resources[ed2kResourceKey(v.Hash, v.Size)] = v
	}
	s.targets = make(map[string]model.ED2KSTRMTarget, len(targets))
	for _, v := range targets {
		s.targets[v.ID] = v
	}
	s.tasks = make(map[string]model.ED2KSTRMTask, len(tasks))
	for _, v := range tasks {
		s.tasks[v.ID] = v
	}
	return s, nil
}

func ed2kResourceKey(hash string, size int64) string {
	return strings.ToLower(hash) + ":" + strconv.FormatInt(size, 10)
}
func ed2kCredentialScope(a P115Account) string {
	return DirectLinkKey("ed2k-strm", a.ID, a.UID, strconv.FormatUint(a.credentialRevision(), 10), a.Cookie)
}

func parseED2KImport(raw string) (strm.ED2K, error) {
	link, err := parseED2KFile(raw)
	if err != nil {
		return strm.ED2K{}, err
	}
	for _, ext := range strings.Split(DefaultVideoExtensions, ",") {
		if strings.EqualFold(path.Ext(link.Name), "."+strings.TrimSpace(strings.TrimPrefix(ext, "."))) {
			return link, nil
		}
	}
	return strm.ED2K{}, generationInputError("ED2K STRM 仅接收支持的视频文件")
}

func parseED2KFile(raw string) (strm.ED2K, error) {
	r, err := p115.ParseCloudResource(raw)
	if err != nil || r.Protocol != "ed2k" {
		return strm.ED2K{}, generationInputError("请填写完整 ED2K 文件链接")
	}
	p := strings.Split(strings.TrimSpace(raw), "|")
	size, err := strconv.ParseInt(p[3], 10, 64)
	if err != nil || size <= 0 {
		return strm.ED2K{}, generationInputError("ED2K 文件大小必须是正整数字节数")
	}
	name, err := url.PathUnescape(p[2])
	if err != nil || !utf8.ValidString(name) || strings.TrimSpace(name) == "" || len([]rune(name)) > 255 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return strm.ED2K{}, generationInputError("ED2K 文件名无效")
	}
	return strm.ED2K{Hash: r.Hash, Size: size, Name: name}, nil
}

func (s *ED2KSTRMService) SaveSettings(ctx context.Context, v model.ED2KSTRMSettings) (model.ED2KSTRMSettings, error) {
	base, err := ValidateBaseURL(v.BaseURL)
	if err != nil {
		return v, err
	}
	v.BaseURL = base
	v.CacheCID = strings.TrimSpace(v.CacheCID)
	if v.CacheCID == "" {
		v.CacheAccountID, v.CachePath = "", ""
	} else {
		a, err := s.account()
		if err != nil {
			return v, err
		}
		if err := validateED2KCacheSettings(v, a); err != nil {
			return v, err
		}
		if s.Client == nil {
			return v, generationInputError("主网盘目录服务尚未就绪")
		}
		checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		dir, err := s.Client.ReadDirectory(checkCtx, v.CacheCID, a.Cookie)
		cancel()
		if err != nil {
			return v, fmt.Errorf("核验主网盘缓存目录: %w", err)
		}
		if dir.CID != v.CacheCID || validateP115TargetDirectory(dir.CID, dir.Path) != nil {
			return v, generationInputError("无法确认所选缓存目录，请刷新目录后重新选择")
		}
		v.CachePath = dir.Path
		current, err := s.account()
		if err != nil {
			return v, err
		}
		if ed2kCredentialScope(current) != ed2kCredentialScope(a) {
			return v, generationInputError("主账号或登录凭据已变化，请重新选择缓存目录")
		}
	}
	return v, s.Store.SaveED2KSTRMSettings(ctx, v)
}

// CheckCacheReady 只检查本地配置，不因刷新管理页面访问网盘。
func (s *ED2KSTRMService) CheckCacheReady(settings model.ED2KSTRMSettings) error {
	a, err := s.account()
	if err != nil {
		return err
	}
	return validateED2KCacheSettings(settings, a)
}

func validateED2KCacheSettings(settings model.ED2KSTRMSettings, a P115Account) error {
	if settings.CacheCID == "" {
		return nil
	}
	if settings.CacheAccountID != a.ID {
		return generationInputError("主账号已变化，请重新选择 ED2K 缓存目录")
	}
	if err := validateP115TargetDirectory(settings.CacheCID, settings.CachePath); err != nil {
		return generationInputError("ED2K 缓存目录无效，请重新选择")
	}
	return nil
}
func (s *ED2KSTRMService) List() []model.ED2KSTRMResource {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.ED2KSTRMResource, 0, len(s.resources))
	for _, v := range s.resources {
		v.Aliases = slices.Clone(v.Aliases)
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (s *ED2KSTRMService) account() (P115Account, error) {
	a, err := s.Accounts.Primary("")
	if err != nil {
		return a, err
	}
	if a.Cookie == "" || a.UID == "" || p115.CookieUserID(a.Cookie) != a.UID {
		return a, generationInputError("请先登录明确配置的主账号")
	}
	return a, nil
}

func (s *ED2KSTRMService) sourceAccount(ctx context.Context) (P115Account, error) {
	if a, ok := ed2kSourceAccount(ctx); ok {
		if a.ID == "" || a.Cookie == "" || a.UID == "" || p115.CookieUserID(a.Cookie) != a.UID {
			return a, generationInputError("本次请求固定的主来源凭据不可用")
		}
		return a, nil
	}
	return s.account()
}

func (s *ED2KSTRMService) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *ED2KSTRMService) Request(ctx context.Context, hash string, size int64, check bool) (model.ED2KSTRMResource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requestLocked(ctx, hash, size, check)
}

func (s *ED2KSTRMService) requestLocked(ctx context.Context, hash string, size int64, check bool) (model.ED2KSTRMResource, error) {
	key := ed2kResourceKey(hash, size)
	v, ok := s.resources[key]
	if !ok {
		return v, storage.ErrNotFound
	}
	if s.active == key || v.Status == "queued" || v.Status == "recovering" || v.Status == "downloading" {
		return v, nil
	}
	a, err := s.account()
	if err != nil {
		return v, err
	}
	if a.ID != v.AccountID || a.UID != v.UID {
		return v, generationInputError("主账号已变化，原资源不能自动转移到新账号")
	}
	mode := strmManualRestore
	if check {
		mode = strmCheckOnly
	}
	return s.requestResourceLocked(ctx, key, v, a, mode)
}

type strmRequestMode int

const (
	strmCheckOnly strmRequestMode = iota
	strmManualRestore
	strmPlaybackRestore
)

func (s *ED2KSTRMService) requestResourceLocked(ctx context.Context, key string, v model.ED2KSTRMResource, a P115Account, mode strmRequestMode) (model.ED2KSTRMResource, error) {
	check := mode == strmCheckOnly
	if err := s.reconcileRelayIntent(ctx, &v); err != nil {
		return v, err
	}
	// 仅显式操作允许接受同一账号的新凭据；已经执行的未知写入仍只核对原结果。
	v.AccountRevision, v.CredentialScope = a.Revision, ed2kCredentialScope(a)
	if v.Stage == "relay_submit" && check {
		return v, nil
	}
	if v.RelayJobID != "" && !check {
		if s.Relay == nil {
			return v, generationInputError("中转服务尚未就绪")
		}
		j, err := s.Relay.Get(ctx, v.RelayJobID)
		// 仅已消费的历史回执可在清理记录后解绑，仍在等回执的资源不能据此重投。
		deleted := errors.Is(err, storage.ErrNotFound) && v.Status == "ready" && v.Stage != "relay_submit" && v.Stage != "relay_wait"
		if err != nil && !deleted {
			return v, err
		}
		// 已放弃的回执只在显式恢复失败资源时解绑，播放触发的就绪资源恢复不重投该尝试。
		abandoned := j.Status == "cancelled" && mode == strmManualRestore
		if deleted || abandoned || relayCanReplaceJob(j) || j.Status == "completed" && v.Stage != "relay_wait" {
			v.RelayAttempt++
			v.RelayJobID, v.Stage = "", "locate"
		} else if j.Status == "attention" {
			if _, err := s.Relay.Retry(ctx, j.ID); err != nil {
				return v, err
			}
		}
	}
	if v.Stage != "relay_submit" && v.Stage != "relay_wait" && v.Stage != "submit_pending" && v.Stage != "upload_pending" && v.Stage != "waiting" {
		if check {
			v.Stage = "check"
		} else {
			pending, err := s.cacheDirectoryPending(ctx, v)
			if err != nil {
				return v, err
			}
			if !pending {
				settings, err := s.Store.GetED2KSTRMSettings(ctx)
				if err != nil {
					return v, err
				}
				if err := validateED2KCacheSettings(settings, a); err != nil {
					return v, err
				}
				v.CacheTargetCID, v.CacheTargetPath, v.CacheParentCID = settings.CacheCID, settings.CachePath, ""
			}
			v.Stage = "locate"
		}
	}
	v.Status, v.Message, v.Attempts = "queued", "已安排检查缓存", 0
	v.NextRunAt = time.Time{}
	v.UpdatedAt = time.Now().UTC()
	var resume []model.ED2KSTRMTask
	if !check && v.SHA1 == "" && (v.RelayAttempt > 0 || v.Stage == "relay_wait") {
		for _, task := range s.tasks {
			if task.Hash == v.Hash && task.Size == v.Size && task.Status == "failed" && task.Message == ed2kExportMissingMaterial {
				task.Status, task.Message, task.UpdatedAt = "waiting", "等待首次文件资料核验", v.UpdatedAt
				resume = append(resume, task)
			}
		}
	}
	if len(resume) > 0 {
		if err := s.Store.SaveED2KSTRMResume(ctx, []model.ED2KSTRMResource{v}, resume); err != nil {
			return v, err
		}
		for _, task := range resume {
			s.tasks[task.ID] = task
		}
	} else if err := s.Store.SaveED2KSTRMResource(ctx, v); err != nil {
		return v, err
	}
	s.resources[key] = v
	s.pinned[key] = a
	s.notify()
	return v, nil
}

func (s *ED2KSTRMService) save(ctx context.Context, v model.ED2KSTRMResource) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ed2kResourceKey(v.Hash, v.Size)
	if old, ok := s.resources[key]; ok {
		v.Aliases = slices.Clone(old.Aliases)
	}
	v.UpdatedAt = time.Now().UTC()
	if err := s.Store.SaveED2KSTRMResource(ctx, v); err != nil {
		return err
	}
	s.resources[key] = v
	return nil
}

func (s *ED2KSTRMService) Run(ctx context.Context) error {
	timer := time.NewTicker(3 * time.Second)
	defer timer.Stop()
	gate, _ := s.Cloud.(ed2kRequestGate)
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		if progress, err := s.advanceExport(ctx); err != nil {
			return err
		} else if progress {
			continue
		}
		var until time.Time
		if gate != nil {
			if a, err := s.account(); err == nil {
				until = gate.RequestCooldown(a.UID)
			}
		}
		v, ok := s.pickBeforeCooldown(until)
		if ok {
			stepCtx, cancel := context.WithTimeout(ctx, 100*time.Second)
			if gate != nil {
				stepCtx = gate.WithRequestGate(stepCtx)
			}
			err := s.advance(stepCtx, &v)
			cancel()
			var deferred *p115.CloudRequestDeferredError
			if err != nil && (ctx.Err() == nil || errors.As(err, &deferred)) {
				s.scheduleCacheError(&v, err)
				saveCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				saveErr := s.save(saveCtx, v)
				finish()
				if saveErr != nil {
					return saveErr
				}
				s.logCacheProblem(v, err)
			}
			s.mu.Lock()
			s.active = ""
			if v.Status == "ready" || v.Status == "failed" || v.Status == "blocked" {
				delete(s.pinned, ed2kResourceKey(v.Hash, v.Size))
			}
			s.mu.Unlock()
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
		case <-timer.C:
		}
	}
}

func (s *ED2KSTRMService) pickBeforeCooldown(until time.Time) (model.ED2KSTRMResource, bool) {
	if time.Now().Before(until) {
		return model.ED2KSTRMResource{}, false
	}
	return s.pick()
}

func (s *ED2KSTRMService) pick() (model.ED2KSTRMResource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var chosen model.ED2KSTRMResource
	key := ""
	now := time.Now()
	for k, v := range s.resources {
		if v.Status != "queued" && v.Status != "recovering" && v.Status != "downloading" && v.Status != "uncertain" {
			continue
		}
		if now.Before(v.NextRunAt) {
			continue
		}
		if key == "" || v.NextRunAt.Before(chosen.NextRunAt) {
			key, chosen = k, v
		}
	}
	s.active = key
	return chosen, key != ""
}

func ed2kPublicError(err error) string {
	var deferred *p115.CloudRequestDeferredError
	if errors.As(err, &deferred) {
		return "115 请求已延后，等待同账号的请求冷却或排队"
	}
	var h *p115.HTTPError
	if errors.As(err, &h) {
		return fmt.Sprintf("115 请求暂不可用（HTTP %d）", h.Status)
	}
	if errors.Is(err, errED2KDirectoryPending) {
		return errED2KDirectoryPending.Error()
	}
	for _, known := range []error{errED2KNoMaterial, errED2KCloudPending, errED2KUploadPending, errED2KCloudFailed, errED2KResultMissing, errED2KSubmitAfterRemoval} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, p115.ErrInstantUncertain) || CloudDownloadUncertain(err) {
		return "115 处理结果尚未确认，将先核对原操作，请勿重复提交"
	}
	if errors.Is(err, p115.ErrDriveFileMissing) {
		return "缓存文件已不存在"
	}
	if errors.Is(err, ErrGenerationInput) {
		return err.Error()
	}
	// 上游错误文本可能包含签名，管理列表仅记录本地安全说明。
	return "缓存处理暂未完成，请稍后重试或检查账号连接"
}

func (s *ED2KSTRMService) taskAccount(v *model.ED2KSTRMResource) (P115Account, error) {
	key := ed2kResourceKey(v.Hash, v.Size)
	s.mu.Lock()
	a, ok := s.pinned[key]
	s.mu.Unlock()
	current, err := s.account()
	if err != nil {
		v.Status = "blocked"
		if s.Accounts.PrimaryID() == v.AccountID {
			return current, errED2KCredentialPaused
		}
		return current, err
	}
	if current.ID != v.AccountID || current.UID != v.UID {
		v.Status = "blocked"
		return current, generationInputError("主账号已变化，原资源不能自动转移到新账号")
	}
	if !sameED2KCredential(*v, current) {
		v.Status = "blocked"
		return current, errED2KCredentialPaused
	}
	if !ok {
		a = current
		s.mu.Lock()
		s.pinned[key] = a
		s.mu.Unlock()
	}
	return a, nil
}

func (s *ED2KSTRMService) advance(ctx context.Context, v *model.ED2KSTRMResource) error {
	a, err := s.taskAccount(v)
	if err != nil {
		return ed2kStepFailure("校验主账号", err)
	}
	if v.Stage == "relay_submit" || v.Stage == "relay_wait" {
		return s.advanceSTRMRelay(ctx, v, a)
	}
	if v.Stage == "waiting" || v.Stage == "submit_pending" {
		return s.observe(ctx, v, a)
	}
	if v.Stage == "check" && v.SHA1 == "" {
		task, err := s.Cloud.InspectED2KTask(ctx, a.Cookie, v.Hash)
		if err != nil {
			return ed2kStepFailure("查询原离线任务", err)
		}
		if task.Present && v.CacheCID != "" {
			return s.observeTask(ctx, v, a, task)
		}
		v.Status, v.Message = "failed", "尚无可核验的落盘资料，检查不会重新提交云下载；需要时请手动恢复"
		v.NextRunAt = time.Time{}
		return s.saveCacheProblem(ctx, *v, ed2kStepFailure("核验缓存", errED2KNoMaterial))
	}
	if v.SHA1 != "" {
		file, _, err := s.findCurrent(ctx, *v, a)
		if err != nil {
			if errors.Is(err, ErrGenerationInput) {
				v.Status = "blocked"
			}
			return ed2kStepFailure("查询已有缓存", err)
		}
		if file != nil {
			return s.ready(ctx, v, a, *file)
		}
		v.CacheState = "missing"
		v.FileID, v.PickCode = "", ""
		if v.Stage == "check" {
			v.Status, v.Message = "ready", "已确认缓存缺失，可手动恢复或播放时按需恢复"
			v.NextRunAt = time.Time{}
			return s.save(ctx, *v)
		}
		if v.Stage == "upload_pending" {
			v.Status = "uncertain"
			err := ed2kStepFailure("核对秒传结果", errED2KUploadPending)
			s.scheduleCacheError(v, err)
			return s.saveCacheProblem(ctx, *v, err)
		}
	}
	if err := s.ensureDirectory(ctx, v, a); err != nil {
		if errors.Is(err, ErrGenerationInput) {
			v.Status = "blocked"
		}
		return ed2kStepFailure("准备缓存目录", err)
	}
	if v.SHA1 != "" && s.Playback != nil {
		if handled, err := s.restoreInstant(ctx, v, a); handled || err != nil {
			if err != nil {
				return ed2kStepFailure("秒传恢复缓存", err)
			}
			return nil
		}
	}
	if s.Relay.ShouldRelay() {
		v.Stage, v.Status, v.Message = "relay_submit", "downloading", "等待提交中转"
		if err := s.save(ctx, *v); err != nil {
			return err
		}
		return s.advanceSTRMRelay(ctx, v, a)
	}
	// 提交意图先落盘，重启或回执丢失后只查询原任务，不再次调用手动重提入口。
	v.Stage, v.Status, v.Message = "submit_pending", "downloading", "正在提交 ED2K 云下载"
	if err := s.save(ctx, *v); err != nil {
		return err
	}
	targetPath := "/ED2K缓存"
	if v.CacheTargetPath != "" {
		targetPath = path.Join(v.CacheTargetPath, "ed2k-"+v.Hash+"-"+strconv.FormatInt(v.Size, 10))
	}
	receipt, err := s.Downloads.submitSnapshot(ctx, CloudDownloadConfig{AccountID: a.ID, TargetCID: v.CacheCID, TargetPath: targetPath}, a, ed2kLink(*v))
	if err != nil {
		var deferred *p115.CloudRequestDeferredError
		var upstream *p115.HTTPError
		stepErr := ed2kStepFailure("提交云下载", err)
		if errors.As(err, &deferred) || errors.As(err, &upstream) && upstream.Method == http.MethodGet && !p115.CloudRequestRetryAt(err).IsZero() {
			// 本次尚未提交。已删除旧任务时由管理员决定是否重开流程。
			v.Stage = "locate"
			if receipt.RemovedOldTask {
				v.Status, v.Message, v.NextRunAt = "failed", errED2KSubmitAfterRemoval.Error(), time.Time{}
				saveCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer finish()
				return s.saveCacheProblem(saveCtx, *v, ed2kStepFailure("提交云下载", errED2KSubmitAfterRemoval))
			}
			return stepErr
		}
		if CloudDownloadUncertain(err) {
			v.Status = "uncertain"
			return stepErr
		}
		v.Status = "failed"
		v.Stage = "locate"
		v.Message = ed2kPublicError(err)
		return s.saveCacheProblem(ctx, *v, stepErr)
	}
	v.Stage = "waiting"
	v.Message = "115 云下载中，等待核验文件资料"
	v.NextRunAt = time.Now().UTC().Add(15 * time.Second)
	return s.save(ctx, *v)
}

// restoreInstant 将主账号写入锁限定在秒传与结果核验期间，回退离线前释放名额。
func (s *ED2KSTRMService) restoreInstant(ctx context.Context, v *model.ED2KSTRMResource, a P115Account) (bool, error) {
	info, commit, err := s.Playback.PrepareED2KRestore(ctx, strm.ED2K{Hash: v.Hash, SHA1: v.SHA1, Size: v.Size, Name: v.Name})
	if err != nil {
		return false, err
	}
	release, err := s.Playback.acquirePlayback(ctx, a.UID)
	if err != nil {
		return false, err
	}
	defer release()
	if err := s.Accounts.ValidatePrimary(a.ID); err != nil {
		return false, err
	}
	v.Stage, v.Status, v.Message = "upload_pending", "recovering", "正在使用已保存资料恢复主缓存"
	if err := s.save(ctx, *v); err != nil {
		return false, err
	}
	result, uploadErr := s.Client.InstantUpload(ctx, info, v.CacheCID, a.Cookie, nil)
	if uploadErr == nil {
		file, _, err := s.Client.CompletePlaybackUpload(ctx, info, v.CacheCID, result, a.Cookie, p115.PlaybackUserAgent)
		if err != nil {
			v.Status = "uncertain"
			return true, err
		}
		if err := commit(); err != nil {
			return true, err
		}
		return true, s.ready(ctx, v, a, file)
	}
	var deferred *p115.CloudRequestDeferredError
	if errors.As(uploadErr, &deferred) {
		v.Stage = "locate"
		return true, uploadErr
	}
	if errors.Is(uploadErr, p115.ErrInstantUncertain) || CloudDownloadUncertain(uploadErr) {
		v.Status = "uncertain"
		return true, uploadErr
	}
	if errors.Is(uploadErr, p115.ErrInstantUnsupported) || errors.Is(uploadErr, p115.ErrPlaybackRangeUnavailable) {
		return false, nil
	}
	v.Status, v.Stage = "failed", "locate"
	v.Message = "秒传未完成，未自动提交离线，请检查后重新恢复"
	return true, s.saveCacheProblem(ctx, *v, ed2kStepFailure("秒传恢复缓存", uploadErr))
}

func ed2kLink(v model.ED2KSTRMResource) string {
	return "ed2k://|file|" + url.PathEscape(v.Name) + "|" + strconv.FormatInt(v.Size, 10) + "|" + v.Hash + "|/"
}

func (s *ED2KSTRMService) findCurrent(ctx context.Context, v model.ED2KSTRMResource, a P115Account) (*p115.DrivePlaybackFile, *p115.DownloadInfo, error) {
	if v.FileID != "" && v.PickCode != "" {
		info, err := s.Client.PickCodeInstantInfoForFile(ctx, p115.DrivePlaybackFile{ID: v.FileID, PickCode: v.PickCode, SHA1: v.SHA1, Size: v.Size, Name: v.Name}, a.Cookie)
		if err == nil {
			if info.FileID != v.FileID || info.Size != v.Size || !strings.EqualFold(info.SHA1, v.SHA1) {
				return nil, nil, generationInputError("缓存身份与首次记录冲突")
			}
			return &p115.DrivePlaybackFile{ID: v.FileID, PickCode: v.PickCode, SHA1: info.SHA1, Size: info.Size, Name: info.Name, CID: v.CacheCID}, info, nil
		}
		if !errors.Is(err, p115.ErrDriveFileMissing) {
			return nil, nil, err
		}
	}
	f, err := s.Client.FindPlaybackFileBySHA1Quick(ctx, v.SHA1, a.Cookie)
	if err != nil {
		return nil, nil, err
	}
	if f != nil && (f.Size != v.Size || !strings.EqualFold(f.SHA1, v.SHA1)) {
		return nil, nil, generationInputError("查询文件与首次内容身份冲突")
	}
	return f, nil, nil
}

func (s *ED2KSTRMService) ready(ctx context.Context, v *model.ED2KSTRMResource, a P115Account, f p115.DrivePlaybackFile) error {
	if f.ID == "" || f.PickCode == "" || f.Size != v.Size || !validMaterialHash(f.SHA1) {
		v.Status = "blocked"
		return generationInputError("落盘文件缺少完整身份")
	}
	if v.SHA1 != "" && !strings.EqualFold(v.SHA1, f.SHA1) {
		v.Status = "blocked"
		return generationInputError("恢复文件 SHA1 与首次记录冲突，已停止")
	}
	v.SHA1, v.FileID, v.PickCode = strings.ToUpper(f.SHA1), f.ID, f.PickCode
	v.CacheState = "ready"
	if s.Playback != nil {
		m, ok := s.Playback.materialByID(playbackMaterialID(v.SHA1, v.Size))
		if !ok {
			m = PlaybackMaterial{ID: playbackMaterialID(v.SHA1, v.Size), Name: v.Name, SHA1: v.SHA1, Size: v.Size, CreatedAt: time.Now().UTC()}
		}
		m.VerifiedAt = time.Now().UTC()
		if err := s.Playback.putMaterial(m); err != nil {
			return err
		}
	}
	v.Status, v.Stage, v.Message = "ready", "ready", "上次核验缓存可用"
	v.Attempts = 0
	v.NextRunAt = time.Time{}
	if err := s.save(ctx, *v); err != nil {
		return err
	}
	if s.Logs != nil {
		s.Logs.Append("STRM", "ED2K "+v.Hash[:8], "ED2K STRM", "INFO", "资源已就绪："+safeSTRMName(v.Name))
	}
	return nil
}
