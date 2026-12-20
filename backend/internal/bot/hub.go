package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

// Hub 管理 Bot 配置库及运行实例。每个 Bot 最多启动一个 getUpdates 消费者。
type Hub struct {
	mu            sync.RWMutex
	moduleMu      sync.Mutex
	profiles      *BotProfiles
	shareKey      []byte
	avatarFlights singleflight.Group
	// AvatarClient 仅在装配时注入测试端点，默认使用 Telegram Bot 专用代理。
	AvatarClient          func() (string, *http.Client)
	dataDir               string
	generator             ShareGenerator
	settings              *service.AutomationStore
	CloudDownloadSettings *service.CloudDownloadSettings
	ShareTransferSettings *service.ShareTransferSettings
	runtimes              map[string]*Manager
	wake                  chan struct{}
	Logs                  *service.GenerationLogs
	Notifications         NotificationStore
	CloudDownloads        *service.CloudDownloadService
	ShareTransfers        *service.ShareLinkTransferService
	ED2KSTRM              ED2KSTRMModule
	ED2KShare             *service.ED2KShareService
	Follows               *service.FollowService
	Playback              *service.MemberPlaybackService
	Anime                 *service.AnimeAdminService
}

func NewHub(dataDir, secret string, generator ShareGenerator, settings *service.AutomationStore) (*Hub, error) {
	profiles, err := OpenBotProfiles(dataDir, secret)
	if err != nil {
		return nil, err
	}
	return &Hub{profiles: profiles, shareKey: deriveShareKey(secret), dataDir: dataDir, generator: generator, settings: settings, runtimes: make(map[string]*Manager), wake: make(chan struct{}, 1)}, nil
}

func (h *Hub) Profiles() *BotProfiles { return h.profiles }

func (h *Hub) Refresh() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *Hub) newManager(profile BotProfile, receiveShare bool) *Manager {
	cloudTargets := h.cloudTargets(profile.ID)
	shareTargets := h.shareTransferTargets(profile.ID)
	ed2kTargets := h.ed2kSTRMTargets(profile.ID)
	ed2kShareEnabled := h.ED2KShare != nil && h.profiles.ed2kShareBotID() == profile.ID
	cfg := BotConfig{Token: profile.Token, AllowedChatIDs: profile.AllowedChatIDs, NotificationChatID: profile.NotificationChatID, Enabled: pollsMessages(profile), Identity: profile.Identity}
	m := &Manager{config: cfg, source: "web", wake: make(chan struct{}, 1)}
	allowed, _ := parseAllowedChats(profile.AllowedChatIDs)
	chats := make([]int64, 0, len(allowed))
	for id := range allowed {
		chats = append(chats, id)
	}
	m.shareReplyChats = func() []int64 {
		current, err := h.profiles.Get(profile.ID)
		if err != nil || !current.Enabled || current.Revision != profile.Revision {
			return nil
		}
		return chats
	}
	if ed2kShareEnabled {
		privateChats := make([]int64, 0, len(allowed))
		for id := range allowed {
			if id > 0 {
				privateChats = append(privateChats, id)
			}
		}
		m.ed2kShareChats = func() []int64 {
			if h.profiles.ed2kShareActive(profile) {
				return privateChats
			}
			return nil
		}
	}
	m.newWorker = func(value BotConfig) (*Telegram, error) {
		worker, err := NewTelegram(value.Token, value.AllowedChatIDs, h.dataDir, h.generator, h.settings)
		if worker != nil {
			worker.BotID = profile.ID
			worker.shareKey = h.shareKey
			worker.BotName, worker.BotUsername, worker.NotificationChatID = profile.Name, profile.Identity.Username, profile.NotificationChatID
			h.bindQueries(worker, profile)
			worker.ShareEnabled = receiveShare
			if h.CloudDownloads != nil && len(cloudTargets) > 0 {
				worker.CloudDownloads = h.CloudDownloads
			}
			if h.ShareTransfers != nil && len(shareTargets) > 0 {
				worker.ShareTransfers = h.ShareTransfers
			}
			if h.ED2KSTRM != nil && len(ed2kTargets) > 0 {
				worker.ED2KSTRM = h.ED2KSTRM
			}
			if ed2kShareEnabled {
				worker.ED2KShareQuery = func(ctx context.Context) (string, error) {
					if !h.profiles.ed2kShareActive(profile) {
						return "", ErrModuleChanged
					}
					state, err := h.ED2KShare.State(ctx, 8, 0)
					if err != nil {
						return "", err
					}
					return taskSummary(state), nil
				}
				worker.ED2KShare = h.ED2KShare
				worker.ED2KShareTarget = func() (service.ED2KShareBotTarget, error) {
					if !h.profiles.ed2kShareActive(profile) {
						return service.ED2KShareBotTarget{}, ErrModuleChanged
					}
					return h.ED2KShare.BotTarget()
				}
			}
			worker.ED2KSTRMTargets = append([]model.ED2KSTRMTarget(nil), ed2kTargets...)
			worker.CurrentED2KSTRMTarget = func(id string) (model.ED2KSTRMTarget, bool) { return h.ed2kSTRMTarget(profile.ID, id) }
			worker.CloudDownloadTargets = append([]TelegramTransferTarget{}, cloudTargets...)
			worker.CurrentCloudTarget = func(id string) (TelegramTransferTarget, bool) { return h.cloudTarget(profile.ID, id) }
			worker.ShareTransferTargets = append([]TelegramTransferTarget{}, shareTargets...)
			worker.CurrentShareTransferTarget = func(id string) (TelegramTransferTarget, bool) { return h.shareTransferTarget(profile.ID, id) }
		}
		return worker, err
	}
	m.Logs, m.Notifications = h.Logs, h.Notifications
	return m
}

func (h *Hub) ed2kSTRMTargets(botID string) []model.ED2KSTRMTarget {
	if h.ED2KSTRM == nil || botID == "" {
		return nil
	}
	targets := h.ED2KSTRM.Targets()
	result := make([]model.ED2KSTRMTarget, 0, len(targets))
	for _, target := range targets {
		if target.AssignedBotID == botID {
			result = append(result, target)
		}
	}
	return result
}

func (h *Hub) ed2kSTRMTarget(botID, targetID string) (model.ED2KSTRMTarget, bool) {
	if h.ED2KSTRM == nil || botID == "" {
		return model.ED2KSTRMTarget{}, false
	}
	target, ok := h.ED2KSTRM.Target(targetID)
	return target, ok && target.AssignedBotID == botID
}

func (h *Hub) cloudTargets(botID string) []TelegramTransferTarget {
	if h.CloudDownloadSettings == nil {
		return nil
	}
	targets := h.CloudDownloadSettings.Targets()
	result := make([]TelegramTransferTarget, 0, len(targets))
	for _, target := range targets {
		if target.AssignedBotID != botID {
			continue
		}
		view := h.cloudTargetFromConfig(target)
		result = append(result, view)
	}
	return result
}

func (h *Hub) cloudTarget(botID, targetID string) (TelegramTransferTarget, bool) {
	if h.CloudDownloadSettings == nil {
		return TelegramTransferTarget{}, false
	}
	target, ok := h.CloudDownloadSettings.Target(targetID)
	if !ok || target.AssignedBotID != botID {
		return TelegramTransferTarget{}, false
	}
	return h.cloudTargetFromConfig(target), true
}

func (h *Hub) cloudTargetFromConfig(target service.CloudDownloadTarget) TelegramTransferTarget {
	view := TelegramTransferTarget{ID: target.ID, Name: target.Name, AccountID: target.AccountID, TargetCID: target.TargetCID, TargetPath: target.TargetPath, AssignedBotID: target.AssignedBotID, Ready: h.CloudDownloadSettings.TargetReady(target)}
	if !view.Ready {
		view.SetupHint = "主账号或下载目录已变化，请到磁力/ED2K 转存页面重新选择目录"
	}
	return view
}

func (h *Hub) shareTransferTargets(botID string) []TelegramTransferTarget {
	if h.ShareTransferSettings == nil {
		return nil
	}
	targets := h.ShareTransferSettings.Targets()
	result := make([]TelegramTransferTarget, 0, len(targets))
	for _, target := range targets {
		if target.AssignedBotID != botID {
			continue
		}
		result = append(result, h.shareTransferTargetFromConfig(target))
	}
	return result
}

func (h *Hub) shareTransferTarget(botID, targetID string) (TelegramTransferTarget, bool) {
	if h.ShareTransferSettings == nil {
		return TelegramTransferTarget{}, false
	}
	target, ok := h.ShareTransferSettings.Target(targetID)
	if !ok || target.AssignedBotID != botID {
		return TelegramTransferTarget{}, false
	}
	return h.shareTransferTargetFromConfig(target), true
}

func (h *Hub) shareTransferTargetFromConfig(target service.ShareTransferTarget) TelegramTransferTarget {
	view := TelegramTransferTarget{ID: target.ID, Name: target.Name, AccountID: target.AccountID, TargetCID: target.TargetCID, TargetPath: target.TargetPath, AssignedBotID: target.AssignedBotID, Ready: h.ShareTransferSettings.TargetReady(target)}
	if !view.Ready {
		view.SetupHint = "主账号或接收目录已变化，请重新选择目标目录"
	}
	return view
}

func (h *Hub) tester() *Manager {
	m := &Manager{wake: make(chan struct{}, 1)}
	m.newWorker = func(value BotConfig) (*Telegram, error) {
		return NewTelegram(value.Token, value.AllowedChatIDs, h.dataDir, h.generator, h.settings)
	}
	return m
}

func (h *Hub) Test(ctx context.Context, token string) (Identity, error) {
	return h.tester().Test(ctx, token)
}

func (h *Hub) List() []BotProfileView {
	profiles := h.profiles.List()
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]BotProfileView, 0, len(profiles))
	for _, profile := range profiles {
		view := BotProfileView{ID: profile.ID, Name: profile.Name, Configured: profile.Token != "", Enabled: profile.Enabled, AllowedChatIDs: profile.AllowedChatIDs, NotificationChatID: profile.NotificationChatID, Identity: profile.Identity, Revision: profile.Revision}
		if runtime := h.runtimes[profile.ID]; runtime != nil {
			state := runtime.View()
			view.Running, view.Connected, view.LastError = state.Running, state.Connected, state.LastError
		}
		result = append(result, view)
	}
	return result
}

func normalizeBotProfile(profile BotProfile) (BotProfile, error) {
	profile.Name = strings.TrimSpace(profile.Name)
	profile.Token = strings.TrimSpace(profile.Token)
	profile.AllowedChatIDs = normalizeChats(profile.AllowedChatIDs)
	profile.NotificationChatID = strings.TrimSpace(profile.NotificationChatID)
	if !validBotName(profile.Name) {
		return profile, fmt.Errorf("%w：名称应为 1～50 字", ErrConfig)
	}
	if profile.NotificationChatID != "" {
		id, err := strconv.ParseInt(profile.NotificationChatID, 10, 64)
		if err != nil || id == 0 {
			return profile, fmt.Errorf("%w：通知聊天 ID 必须是单个非零数字 ID", ErrConfig)
		}
		profile.NotificationChatID = strconv.FormatInt(id, 10)
	}
	if profile.Enabled && profile.Token == "" {
		return profile, fmt.Errorf("%w：启用前请填写 Bot Token", ErrConfig)
	}
	if profile.Enabled && profile.AllowedChatIDs == "" {
		return profile, fmt.Errorf("%w：启用前请填写允许的聊天 ID", ErrConfig)
	}
	if profile.Token != "" && (profile.Enabled || profile.AllowedChatIDs != "") {
		if _, err := NewTelegram(profile.Token, profile.AllowedChatIDs, "", nil, nil); err != nil {
			return profile, fmt.Errorf("%w：Token 格式或聊天 ID 不正确", ErrConfig)
		}
	}
	return profile, nil
}

func (h *Hub) Update(ctx context.Context, input BotProfile, revision uint64) error {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	current, err := h.profiles.Get(input.ID)
	if err != nil {
		return err
	}
	if input.Token == "" {
		input.Token = current.Token
	}
	input, err = normalizeBotProfile(input)
	if err != nil {
		return err
	}
	input.Identity = current.Identity
	for _, other := range h.profiles.List() {
		if other.ID != input.ID && input.Token != "" && other.Token == input.Token {
			return fmt.Errorf("%w：这个 Bot 已存在于配置库中", ErrConfig)
		}
	}
	if input.Token != "" && (input.Enabled || input.Token != current.Token) {
		identity, err := h.Test(ctx, input.Token)
		if err != nil {
			return err
		}
		if input.Enabled && identity.Webhook {
			return fmt.Errorf("%w：此 Bot 已配置 Webhook，请先在原服务中停用 Webhook，再启用", ErrConfig)
		}
		for _, other := range h.profiles.List() {
			if other.ID != input.ID && other.Identity.ID != "" && other.Identity.ID == identity.ID {
				return fmt.Errorf("%w：这个 Bot 已存在于配置库中", ErrConfig)
			}
		}
		input.Identity = identity
	}
	if err := h.profiles.Update(input, revision); err != nil {
		return err
	}
	h.Refresh()
	return nil
}

func (h *Hub) ValidateSelection(id string, requireNotification bool) error {
	if id == "" {
		return fmt.Errorf("%w：请先选择此功能使用的 Telegram Bot 配置", ErrConfig)
	}
	profile, err := h.profiles.Get(id)
	if err != nil {
		return fmt.Errorf("%w：所选 Bot 配置已删除，请重新选择", ErrConfig)
	}
	if profile.Token == "" {
		return fmt.Errorf("%w：所选 Bot 尚未配置 Token", ErrConfig)
	}
	if !profile.Enabled {
		return fmt.Errorf("%w：所选 Bot 已停用，请先启用", ErrConfig)
	}
	if requireNotification && profile.NotificationChatID == "" {
		return fmt.Errorf("%w：所选 Bot 尚未配置独立通知聊天 ID", ErrConfig)
	}
	return nil
}

func (h *Hub) runSnapshot(ctx context.Context) error {
	workerCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	profiles := h.profiles.List()
	receiverID := ""
	if h.settings != nil {
		settings := h.settings.Value()
		if settings.TelegramEnabled {
			receiverID = settings.BotID
		}
	}
	runtimes := make(map[string]*Manager, len(profiles))
	for _, profile := range profiles {
		if profile.Enabled && profile.Token != "" {
			runtimes[profile.ID] = h.newManager(profile, profile.ID == receiverID)
		}
	}
	h.mu.Lock()
	h.runtimes = runtimes
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.runtimes = make(map[string]*Manager)
		h.mu.Unlock()
	}()
	errCh := make(chan error, max(1, len(runtimes)))
	for _, runtime := range runtimes {
		wg.Add(1)
		go func(m *Manager) { defer wg.Done(); m.RunNotifications(workerCtx) }(runtime)
		if runtime.config.Enabled {
			wg.Add(1)
			go func(m *Manager) {
				defer wg.Done()
				if err := m.Run(workerCtx); err != nil && workerCtx.Err() == nil {
					select {
					case errCh <- err:
					default:
					}
				}
			}(runtime)
		}
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}

func pollsMessages(profile BotProfile) bool {
	_, err := parseAllowedChats(profile.AllowedChatIDs)
	return profile.Enabled && profile.Token != "" && !profile.Identity.Webhook && err == nil
}

func (h *Hub) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- h.runSnapshot(runCtx) }()
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return nil
		case <-h.wake:
			cancel()
			<-done
		case err := <-done:
			cancel()
			if err != nil && h.Logs != nil {
				h.Logs.Append("Telegram", "", "Bot", "ERROR", "Bot 运行失败，稍后重试："+err.Error())
			}
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-h.wake:
				if !timer.Stop() {
					<-timer.C
				}
			case <-timer.C:
			}
		}
	}
	return nil
}

func (h *Hub) NotifyShareReply(ctx context.Context, reply service.ShareTelegramReply, taskID string, manualRetries int, input service.GenerateInput, result *service.GenerationResult, finalErr error) error {
	if err := h.ValidateSelection(reply.BotConfigID, false); err != nil {
		return err
	}
	profile, err := h.profiles.Get(reply.BotConfigID)
	if err != nil {
		return err
	}
	currentBotID := strings.SplitN(profile.Token, ":", 2)[0]
	if reply.BotID != "" && reply.BotID != currentBotID {
		return fmt.Errorf("%w：原配置已换绑其他 Bot，无法发送分享回执", ErrConfig)
	}
	allowed, err := parseAllowedChats(profile.AllowedChatIDs)
	if err != nil || !allowed[reply.ChatID] {
		return fmt.Errorf("%w：原聊天已不在 Bot 允许列表中", ErrConfig)
	}
	if h.Notifications == nil {
		return fmt.Errorf("通知存储未初始化")
	}
	key := model.ShareReplyNotificationPrefix + taskID
	if manualRetries > 0 {
		key += ":" + strconv.Itoa(manualRetries)
	}
	text, _ := formatShareReply(input, service.AutomationSettings{}, result, finalErr, 1, 1)
	return h.Notifications.EnqueueTelegramNotification(ctx, model.TelegramNotification{
		TaskID: key, BotID: currentBotID, ChatID: reply.ChatID,
		MessageID: reply.SourceMessageID, ThreadID: reply.ThreadID, EditMessageID: reply.EditMessageID, Text: text,
	})
}

func (h *Hub) NotifyShareSuccess(ctx context.Context, botConfigID, taskID string, input service.GenerateInput, result *service.GenerationResult, generationErr error) error {
	if botConfigID == "" {
		return nil
	}
	if err := h.ValidateSelection(botConfigID, true); err != nil {
		return err
	}
	profile, _ := h.profiles.Get(botConfigID)
	m := h.newManager(profile, false)
	return m.NotifyShareSuccess(ctx, taskID, input, result, generationErr)
}

func (h *Hub) NotifyPoolHealth(ctx context.Context, botConfigID, eventID, text string) error {
	if err := h.ValidateSelection(botConfigID, true); err != nil {
		return err
	}
	profile, err := h.profiles.Get(botConfigID)
	if err != nil {
		return err
	}
	if profile.NotificationChatID == "" {
		return fmt.Errorf("请先配置通知聊天")
	}
	return h.newManager(profile, false).enqueueShareNotification(ctx, eventID, text, "")
}

func (h *Hub) NotifyShareBatchSuccess(ctx context.Context, botConfigID, taskID string, inputs []service.GenerateInput, outcomes []service.BatchOutcome) error {
	if botConfigID == "" {
		return nil
	}
	if err := h.ValidateSelection(botConfigID, true); err != nil {
		return err
	}
	profile, _ := h.profiles.Get(botConfigID)
	return h.newManager(profile, false).NotifyShareBatchSuccess(ctx, taskID, inputs, outcomes)
}

func (h *Hub) PrepareFollowNotification(f model.Follow, baseURL, botConfigID string) (*model.TelegramNotification, error) {
	if botConfigID == "" {
		return nil, nil
	}
	if err := h.ValidateSelection(botConfigID, true); err != nil {
		return nil, err
	}
	profile, _ := h.profiles.Get(botConfigID)
	return h.newManager(profile, false).PrepareFollowNotification(f, baseURL)
}

func (h *Hub) FollowNotificationsConfigured(botConfigID string) bool {
	return h.ValidateSelection(botConfigID, true) == nil
}

func (h *Hub) Add(name string) (string, error) {
	id, err := h.profiles.Add(name)
	if err == nil {
		h.Refresh()
	}
	return id, err
}

func (h *Hub) Delete(id string, revision uint64) error {
	return h.DeleteWithModules(context.Background(), id, revision, false)
}

func (h *Hub) ClearToken(id string, revision uint64) error {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	profile, err := h.profiles.Get(id)
	if err != nil {
		return err
	}
	profile.Token = ""
	profile.Enabled = false
	profile.Identity = Identity{}
	if err := h.profiles.Update(profile, revision); err != nil {
		return err
	}
	h.Refresh()
	return nil
}

var _ service.ShareSuccessNotifier = (*Hub)(nil)
var _ service.ShareReplyNotifier = (*Hub)(nil)
var _ service.ShareBatchSuccessNotifier = (*Hub)(nil)

func isBotConfigError(err error) bool {
	return errors.Is(err, ErrConfig) || errors.Is(err, ErrBotMissing) || errors.Is(err, ErrBotChanged)
}
