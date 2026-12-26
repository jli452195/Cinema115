package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

const MaxED2KShareLinks = 100

var ErrED2KShareConflict = errors.New("ED2K 分享任务状态已变化")
var ErrED2KShareNotReady = errors.New("ED2K 分享配置未就绪")

type ed2kShareSetupError string

func (e ed2kShareSetupError) Error() string { return string(e) }
func (e ed2kShareSetupError) Unwrap() error { return ErrED2KShareNotReady }

type ED2KShareStore interface {
	ResolveED2KShareBatch(context.Context, model.ED2KShareBatch, []*model.ED2KRelayJob, bool) (int64, error)
	CreateED2KShareBatch(context.Context, model.ED2KShareBatch) (model.ED2KShareBatch, bool, error)
	SaveED2KShareBatch(context.Context, model.ED2KShareBatch) (int64, error)
	GetED2KShareBatch(context.Context, string) (model.ED2KShareBatch, error)
	GetED2KShareBatchByRequest(context.Context, string) (model.ED2KShareBatch, error)
	ListED2KShareBatches(context.Context, int, int) ([]model.ED2KShareBatch, error)
	DueED2KShareBatches(context.Context, time.Time, int) ([]model.ED2KShareBatch, error)
}

type ED2KShareInput struct {
	RequestID string                   `json:"requestId"`
	Links     []string                 `json:"links"`
	OutputDir string                   `json:"outputDir,omitempty"`
	BotTarget *ED2KShareBotTarget      `json:"-"`
	Telegram  *model.ED2KShareTelegram `json:"-"`
}

type ED2KShareBotTarget struct {
	SettingsDigest string
	AccountID      string
	OutputDir      string
	StagingCID     string
	StagingPath    string
}

type ED2KShareTask struct {
	CanDelete       bool                  `json:"canDelete"`
	ID              string                `json:"id"`
	Revision        int64                 `json:"revision"`
	Status          string                `json:"status"`
	Message         string                `json:"message,omitempty"`
	ShareURL        string                `json:"shareUrl,omitempty"`
	OutputDir       string                `json:"outputDir"`
	CreatedAt       time.Time             `json:"createdAt"`
	UpdatedAt       time.Time             `json:"updatedAt"`
	Total           int                   `json:"total"`
	ReadyCount      int                   `json:"readyCount"`
	FailedCount     int                   `json:"failedCount"`
	ExcludedCount   int                   `json:"excludedCount"`
	Written         int                   `json:"written"`
	CanRetry        bool                  `json:"canRetry"`
	CanPublishReady bool                  `json:"canPublishReady"`
	Items           []model.ED2KShareItem `json:"items,omitempty"`
}

type ED2KShareState struct {
	Ready            bool            `json:"ready"`
	SetupMessage     string          `json:"setupMessage,omitempty"`
	DefaultOutputDir string          `json:"defaultOutputDir"`
	MaxLinks         int             `json:"maxLinks"`
	Tasks            []ED2KShareTask `json:"tasks"`
	HasMore          bool            `json:"hasMore"`
}

type ED2KShareService struct {
	Relay            *ED2KRelayService
	DownloadSettings *CloudDownloadSettings
	store            ED2KShareStore
	accounts         *P115Accounts
	drive            ed2kShareFileDrive
	cloud            ED2KTaskReader
	downloads        *CloudDownloadService
	shares           *ShareTasks
	logs             *GenerationLogs
	wake             chan struct{}
	mu               sync.Mutex
	busy             map[string]bool
}

func NewED2KShareService(store ED2KShareStore, accounts *P115Accounts, drive *p115.ShareClient, cloud *p115.CloudClient, downloads *CloudDownloadService, shares *ShareTasks, logs *GenerationLogs) *ED2KShareService {
	return &ED2KShareService{store: store, accounts: accounts, drive: drive, cloud: cloud, downloads: downloads, shares: shares, logs: logs, wake: make(chan struct{}, 1), busy: make(map[string]bool)}
}

func (s *ED2KShareService) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *ED2KShareService) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] {
		return false
	}
	s.busy[id] = true
	return true
}

func (s *ED2KShareService) release(id string) {
	s.mu.Lock()
	delete(s.busy, id)
	s.mu.Unlock()
}

func (s *ED2KShareService) settings(outputDir string) (P115Account, AutomationSettings, error) {
	account, err := s.accounts.CloudDownloadPrimary("")
	settings := s.shares.Settings.ShareValue()
	if err != nil {
		return account, settings, ed2kShareSetupError("请先登录 115 主账号")
	}
	if settings.AccountID != account.ID {
		return account, settings, ed2kShareSetupError("请先为当前主账号保存 115 分享 STRM 设置")
	}
	if outputDir != "" {
		settings.Generation.OutputDir = outputDir
	}
	if _, err := ResolveOutputDirectory(s.shares.Settings.root, settings.Generation.OutputDir); err != nil && outputDir != "" {
		return account, settings, generationInputError("STRM 输出目录无效，请填写应用 STRM 根目录下的相对路径")
	}
	if err := ValidateGenerationOptions(s.shares.Settings.root, settings.Generation); err != nil {
		return account, settings, ed2kShareSetupError("请完善 115 分享 STRM 的生成设置：" + err.Error())
	}
	return account, settings, nil
}

func (s *ED2KShareService) State(ctx context.Context, limit, offset int) (ED2KShareState, error) {
	if s == nil || s.store == nil || s.accounts == nil || s.shares == nil || s.shares.Settings == nil {
		return ED2KShareState{}, ed2kShareSetupError("请先完成 ED2K 分享设置")
	}
	_, settings, readiness := s.settings("")
	state := ED2KShareState{Ready: readiness == nil, DefaultOutputDir: settings.Generation.OutputDir, MaxLinks: MaxED2KShareLinks, Tasks: make([]ED2KShareTask, 0, limit)}
	if readiness != nil {
		state.SetupMessage = readiness.Error()
	}
	batches, err := s.store.ListED2KShareBatches(ctx, limit+1, offset)
	if err != nil {
		return state, err
	}
	state.HasMore = len(batches) > limit
	for _, batch := range batches[:min(limit, len(batches))] {
		state.Tasks = append(state.Tasks, ed2kShareTaskView(batch, false))
	}
	return state, nil
}

func (s *ED2KShareService) Task(ctx context.Context, id string) (ED2KShareTask, error) {
	batch, err := s.store.GetED2KShareBatch(ctx, id)
	return s.taskDetail(ctx, batch), err
}

// BotTarget 读取提交确认所需的可见设置，未配置暂存目录仍可提交单文件。
func (s *ED2KShareService) BotTarget() (ED2KShareBotTarget, error) {
	if s == nil || s.accounts == nil || s.shares == nil || s.shares.Settings == nil {
		return ED2KShareBotTarget{}, ed2kShareSetupError("请先完成 ED2K 分享设置")
	}
	_, _, prepared, err := s.prepareTarget("")
	if err != nil {
		return ED2KShareBotTarget{}, err
	}
	return shareBotSnapshot(prepared), nil
}

func shareBotSnapshot(prepared model.EpisodeFillTarget) ED2KShareBotTarget {
	return ED2KShareBotTarget{AccountID: prepared.AccountID, OutputDir: prepared.OutputDir, StagingCID: prepared.StagingCID, StagingPath: prepared.StagingPath,
		SettingsDigest: DirectLinkKey(prepared.SettingsDigest, prepared.CredentialScope)}
}

func (s *ED2KShareService) ed2kShareBotTarget(accountID, outputDir string) ED2KShareBotTarget {
	target := ED2KShareBotTarget{AccountID: accountID, OutputDir: cleanED2KShareOutputDir(outputDir)}
	if s.DownloadSettings != nil {
		cfg := s.DownloadSettings.View()
		if cfg.AccountID == accountID && validateP115TargetDirectory(cfg.TargetCID, cfg.TargetPath) == nil {
			target.StagingCID, target.StagingPath = cfg.TargetCID, cfg.TargetPath
		}
	}
	return target
}

func cleanED2KShareOutputDir(value string) string {
	return path.Clean(strings.ReplaceAll(value, "\\", "/"))
}

func validED2KShareTelegram(origin model.ED2KShareTelegram) bool {
	botID, err := strconv.ParseInt(origin.BotID, 10, 64)
	return err == nil && botID > 0 && strconv.FormatInt(botID, 10) == origin.BotID &&
		origin.ChatID > 0 && origin.MessageID > 0 && origin.ThreadID >= 0
}

func (s *ED2KShareService) Submit(ctx context.Context, input ED2KShareInput) (ED2KShareTask, error) {
	return s.submit(ctx, input, nil)
}

// 仅持久化目标身份与摘要。实际写入使用这次取得并校验过的同一份账号与设置。
func (s *ED2KShareService) prepareTarget(outputDir string) (P115Account, AutomationSettings, model.EpisodeFillTarget, error) {
	account, settings, err := s.settings(outputDir)
	target := s.ed2kShareBotTarget(account.ID, settings.Generation.OutputDir)
	if settings.Generation.OutputDir == "" {
		target.OutputDir = ""
	}
	snapshot := model.EpisodeFillTarget{AccountID: account.ID, UID: account.UID, CredentialScope: ed2kShareCredentialScope(account),
		OutputDir: target.OutputDir, StagingCID: target.StagingCID, StagingPath: target.StagingPath}
	data, encodeErr := json.Marshal(settings)
	if encodeErr != nil {
		return account, settings, snapshot, encodeErr
	}
	snapshot.SettingsDigest = DirectLinkKey(s.shares.Settings.root, string(data))
	return account, settings, snapshot, err
}

func (s *ED2KShareService) SubmitPrepared(ctx context.Context, input ED2KShareInput, expected model.EpisodeFillTarget) (ED2KShareTask, error) {
	return s.submit(ctx, input, &expected)
}

func (s *ED2KShareService) submit(ctx context.Context, input ED2KShareInput, expected *model.EpisodeFillTarget) (ED2KShareTask, error) {
	if !validED2KShareRequestID(input.RequestID) || len(input.Links) == 0 || len(input.Links) > MaxED2KShareLinks {
		return ED2KShareTask{}, generationInputError(fmt.Sprintf("请提交 1 至 %d 条完整 ED2K 链接及有效请求编号", MaxED2KShareLinks))
	}
	input.OutputDir = strings.TrimSpace(input.OutputDir)
	if (input.BotTarget == nil) != (input.Telegram == nil) ||
		(input.Telegram != nil && (!validED2KShareTelegram(*input.Telegram) || input.OutputDir != "")) {
		return ED2KShareTask{}, generationInputError("Telegram 提交的确认设置或原消息无效")
	}
	items := make([]model.ED2KShareItem, 0, len(input.Links))
	sizes := make(map[string]int64, len(input.Links))
	fingerprint := sha256.New()
	fmt.Fprintf(fingerprint, "%q\n", input.OutputDir)
	if origin := input.Telegram; origin != nil {
		// 同编号重试仅复用来自同 Bot、同话题、同消息的批次。
		fmt.Fprintf(fingerprint, "telegram:%s:%d:%d:%d\n", origin.BotID, origin.ChatID, origin.MessageID, origin.ThreadID)
	}
	for i, raw := range input.Links {
		raw = strings.TrimSpace(raw)
		if len(raw) > 4096 {
			return ED2KShareTask{}, generationInputError(fmt.Sprintf("第 %d 条 ED2K 链接过长", i+1))
		}
		link, err := parseED2KImport(raw)
		if err != nil {
			return ED2KShareTask{}, generationInputError(fmt.Sprintf("第 %d 条：%s", i+1, err))
		}
		fmt.Fprintf(fingerprint, "%q\n", raw)
		if size, ok := sizes[link.Hash]; ok {
			if size != link.Size {
				return ED2KShareTask{}, generationInputError("相同 ED2K 哈希的文件大小不一致")
			}
			continue
		}
		sizes[link.Hash] = link.Size
		items = append(items, model.ED2KShareItem{ID: link.Hash, Name: link.Name, Link: raw, Size: link.Size, Status: "queued"})
	}
	digest := hex.EncodeToString(fingerprint.Sum(nil))
	existing, err := s.store.GetED2KShareBatchByRequest(ctx, input.RequestID)
	if err == nil {
		if existing.Fingerprint != digest {
			return ED2KShareTask{}, storage.ErrED2KShareRequestConflict
		}
		return s.taskDetail(ctx, existing), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ED2KShareTask{}, err
	}
	account, settings, prepared, err := s.prepareTarget(input.OutputDir)
	if expected != nil && prepared != *expected {
		return ED2KShareTask{}, ed2kShareSetupError("原主账号、目录或分享生成设置已变化，请重新预览")
	}
	if err != nil {
		return ED2KShareTask{}, err
	}
	target := shareBotSnapshot(prepared)
	if input.BotTarget != nil && *input.BotTarget != target {
		return ED2KShareTask{}, ed2kShareSetupError("ED2K 分享设置已变化，请重新确认提交")
	}
	parentCID, err := ed2kShareStagingParent(target.StagingCID, items)
	if err != nil {
		return ED2KShareTask{}, err
	}
	settings.Generation.OutputDir = target.OutputDir
	settings.Generation.URL, settings.Generation.Password, settings.Generation.SharePath = "", "", ""
	settings.Generation.Mode, settings.Generation.CID = "direct", "0"
	for i, item := range items {
		if !ed2kShareVideoAllowed(settings.Generation, item.Name, item.Size) {
			return ED2KShareTask{}, generationInputError(fmt.Sprintf("第 %d 个不同视频不满足当前分享 STRM 的视频后缀或最小大小设置", i+1))
		}
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return ED2KShareTask{}, fmt.Errorf("保存 ED2K 分享输出设置: %w", err)
	}
	// 新批次明确保存分流结果，旧记录缺省时继续走原来的直提恢复路径。
	delivery := "direct"
	if s.Relay.ShouldRelay() {
		delivery = "relay"
	}
	for i := range items {
		if err := writeED2KSharePrivate(&items[i].Private, ed2kShareItemState{File: ed2kShareFileState{DeliveryPath: delivery}}); err != nil {
			return ED2KShareTask{}, err
		}
	}
	var private json.RawMessage
	if err := writeED2KSharePrivate(&private, ed2kShareBatchState{
		CredentialScope: ed2kShareCredentialScope(account), Layout: ed2kShareFlatLayout, StagingParentCID: parentCID,
		Telegram: input.Telegram,
	}); err != nil {
		return ED2KShareTask{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ED2KShareTask{}, fmt.Errorf("生成 ED2K 分享任务号: %w", err)
	}
	now := time.Now().UTC()
	batch, created, err := s.store.CreateED2KShareBatch(ctx, model.ED2KShareBatch{
		ID: hex.EncodeToString(nonce[:]), RequestID: input.RequestID, Fingerprint: digest,
		AccountID: account.ID, UID: account.UID, AccountRevision: account.Revision,
		Status: "queued", OutputDir: settings.Generation.OutputDir, CreatedAt: now, UpdatedAt: now,
		NextRunAt: now, Items: items, Settings: data, Private: private,
	})
	if created {
		s.notify()
	}
	return s.taskDetail(ctx, batch), err
}

func ed2kShareStagingParent(stagingCID string, items []model.ED2KShareItem) (string, error) {
	if len(items) == 1 {
		return "", nil
	}
	names := make(map[string]bool, len(items))
	for _, item := range items {
		name := strings.ToLower(item.Name)
		if names[name] {
			return "", generationInputError("同一批次包含同名的不同 ED2K 文件，请分批提交")
		}
		names[name] = true
	}
	if stagingCID != "" {
		return stagingCID, nil
	}
	return "", ed2kShareSetupError("批量 ED2K 分享需要配置当前主账号的整理下载暂存目录")
}

func validED2KShareRequestID(id string) bool {
	if len(id) < 8 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.:", c) {
			return false
		}
	}
	return true
}

func (s *ED2KShareService) Retry(ctx context.Context, id string, revision int64) (ED2KShareTask, error) {
	return s.change(ctx, id, revision, false)
}

func (s *ED2KShareService) PublishReady(ctx context.Context, id string, revision int64) (ED2KShareTask, error) {
	return s.change(ctx, id, revision, true)
}

func (s *ED2KShareService) change(ctx context.Context, id string, revision int64, publishReady bool) (ED2KShareTask, error) {
	if !s.claim(id) {
		return ED2KShareTask{}, ErrED2KShareConflict
	}
	defer s.release(id)
	batch, err := s.store.GetED2KShareBatch(ctx, id)
	if err != nil {
		return ED2KShareTask{}, err
	}
	view := ed2kShareTaskView(batch, true)
	if batch.Revision != revision || publishReady && !view.CanPublishReady || !publishReady && !view.CanRetry {
		return ED2KShareTask{}, ErrED2KShareConflict
	}
	var private ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &private); err != nil {
		return ED2KShareTask{}, err
	}
	if _, err := s.batchAccount(batch, private.CredentialScope); err != nil {
		return ED2KShareTask{}, fmt.Errorf("%w：%s", ErrED2KShareConflict, err)
	}
	if publishReady {
		for i := range batch.Items {
			if batch.Items[i].Status != "ready" {
				batch.Items[i].Status = "excluded"
				batch.Items[i].Message = "本次分享已排除此文件"
			}
		}
		batch.Stage, batch.Status = "publish", "publishing"
	} else if batch.Stage == "publish" || batch.Stage == "cleanup" {
		batch.Status = "publishing"
	} else if batch.Stage == "upgrade-uncertain" {
		batch.Stage, batch.Status = "upgrade", "preparing"
	} else {
		batch.Status = "preparing"
		for i := range batch.Items {
			item := &batch.Items[i]
			if item.Status != "failed" && item.Status != "attention" {
				continue
			}
			var state ed2kShareItemState
			if err := readED2KSharePrivate(item.Private, &state); err != nil {
				return ED2KShareTask{}, err
			}
			state.Next, state.Deadline = time.Time{}, time.Time{}
			if state.File.DeliveryPath == "relay" && state.File.RelayJobID != "" {
				if s.Relay == nil {
					return ED2KShareTask{}, ErrED2KShareNotReady
				}
				job, err := s.Relay.Get(ctx, state.File.RelayJobID)
				if err != nil {
					return ED2KShareTask{}, err
				}
				if job.Status == "cancelled" || relayCanReplaceJob(job) {
					state.File = ed2kShareFileState{DeliveryPath: "relay", RelayAttempt: state.File.RelayAttempt + 1}
				} else if job.Status == "attention" {
					if _, err := s.Relay.Retry(ctx, job.ID); err != nil {
						return ED2KShareTask{}, err
					}
				}
			} else if state.File.Stage == ed2kShareFileFailed {
				state.File.Stage = ed2kShareFileRetry
			}
			if err := writeED2KSharePrivate(&item.Private, state); err != nil {
				return ED2KShareTask{}, err
			}
			item.Status, item.Message = "queued", ""
		}
		if batch.Stage == "prepare" && canUpgradeED2KShareWorkspace(batch, private) {
			target := s.ed2kShareBotTarget(batch.AccountID, batch.OutputDir)
			parentCID, err := ed2kShareStagingParent(target.StagingCID, batch.Items)
			if err != nil {
				return ED2KShareTask{}, err
			}
			private.Layout, private.StagingParentCID = ed2kShareFlatLayout, parentCID
			batch.Stage = "upgrade"
		}
	}
	private.Deadline = time.Time{}
	batch.NextRunAt, batch.Finished, batch.Message = time.Now().UTC(), false, ""
	if publishReady {
		if err := writeED2KSharePrivate(&batch.Private, private); err != nil {
			return ED2KShareTask{}, err
		}
		batch.UpdatedAt = time.Now().UTC()
		err = s.resolveShareRelays(ctx, &batch, false)
	} else {
		err = s.saveED2KShareBatch(ctx, &batch, private)
	}
	if err != nil {
		return ED2KShareTask{}, err
	}
	s.notify()
	return s.taskDetail(ctx, batch), nil
}

func ed2kShareTaskView(batch model.ED2KShareBatch, detail bool) ED2KShareTask {
	view := ED2KShareTask{ID: batch.ID, Revision: batch.Revision, Status: batch.Status, Message: batch.Message, ShareURL: batch.ShareURL,
		OutputDir: batch.OutputDir, CreatedAt: batch.CreatedAt, UpdatedAt: batch.UpdatedAt, Total: len(batch.Items), Written: batch.Written}
	for _, item := range batch.Items {
		switch item.Status {
		case "ready":
			view.ReadyCount++
		case "failed", "attention":
			view.FailedCount++
		case "excluded":
			view.ExcludedCount++
		}
	}
	view.CanDelete = batch.Status == "completed" || batch.Status == "attention" || batch.Status == "failed"
	view.CanRetry = batch.Status == "attention" && batch.Stage != "share-uncertain" && batch.Stage != "cleanup-uncertain" && batch.Stage != "account-changed"
	view.CanPublishReady = batch.Stage == "prepare" && (batch.Status == "attention" || batch.Status == "preparing") && view.ReadyCount > 0 && view.ReadyCount < view.Total
	if detail {
		view.Items = batch.Items
	}
	return view
}
