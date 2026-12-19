package tguser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/semaphore"

	"strm115/backend/internal/netproxy"
)

var ErrBusy = errors.New("Telegram 正在处理另一项操作，请稍后再试")
var ErrConfig = errors.New("请先配置 Telegram API ID 和 API Hash")
var ErrBotConfig = errors.New("请先在 Telegram 搜索配置中填写资源 Bot")
var ErrLogin = errors.New("请先在 Telegram 用户账号页面登录并检查连接")
var ErrLoginExpired = errors.New("登录流程已过期，请重新获取验证码")
var ErrInput = errors.New("输入格式无效")

type Store interface {
	Value() string
	Save(string) error
}
type Config struct {
	APIID   int    `json:"apiId"`
	APIHash string `json:"apiHash"`
	Bot     string `json:"bot"`
}
type View struct {
	APIID          int    `json:"apiId"`
	Configured     bool   `json:"configured"`
	BotConfigured  bool   `json:"botConfigured"`
	HasSession     bool   `json:"hasSession"`
	Authorized     bool   `json:"authorized"`
	Name           string `json:"name"`
	Username       string `json:"username"`
	AvatarID       string `json:"avatarId,omitempty"`
	Stage          string `json:"stage"`
	Bot            string `json:"bot"`
	MaskedPhone    string `json:"maskedPhone,omitempty"`
	CodeLength     int    `json:"codeLength,omitempty"`
	CodeDelivery   string `json:"codeDelivery,omitempty"`
	ResendAfterSec int    `json:"resendAfterSec,omitempty"`
	PasswordHint   string `json:"passwordHint,omitempty"`
}
type Client struct {
	configStore, sessionStore       Store
	lifecycle                       *semaphore.Weighted
	channelPicker, relayPicker      *semaphore.Weighted
	channelSearchGate               *semaphore.Weighted
	telegraphGate                   *semaphore.Weighted
	mu                              sync.Mutex
	qrStartMu                       sync.Mutex
	config                          Config
	channels                        channelSettings
	channelCatalog                  *channelCatalog
	relayPeers                      relaySettings
	relayCatalog                    *relayCatalog
	relayConnection                 *relayConnection
	temporaryConnection             *relayConnection
	channelSearches                 map[string]*channelSearch
	channelHints                    map[string]channelIDHistory
	channelRetryAt                  time.Time
	telegraphHTTP                   *http.Client
	telegraphCache                  map[string]telegraphCacheEntry
	telegraphFlights                map[string]*telegraphFlight
	userID                          int64 // Last verified identity; authorized gates online operations.
	authorized                      bool
	name, username, phone, codeHash string
	codeLength                      int
	codeDelivery                    string
	resendAt                        time.Time
	passwordHint                    string
	avatar                          avatarPhoto
	avatarCache                     map[avatarKey]avatarEntry
	avatarFlights                   map[avatarKey]*avatarFlight
	avatarGate                      chan struct{}
	avatarDC                        func(context.Context, *telegram.Client, int) (telegram.CloseInvoker, error)
	expires                         time.Time
	passwordNeeded                  bool
	results                         map[string]storedAction
	searchCache                     map[string]cachedSearch
	cooldown                        time.Time
	searches                        map[string]*searchJob
	queue                           []*searchJob
	workerRunning                   bool
	closed                          bool
	workerContext                   context.Context
	stopWorker                      context.CancelFunc
	workers                         sync.WaitGroup
	qrID, qrStatus, qrURL, qrError  string
	qrExpires                       int64
	qrCancel                        context.CancelFunc
	qrDone                          chan struct{}
	qrRunner                        func(context.Context, Config, func(string, time.Time)) error
	searchTiming                    searchTiming
	runOperation                    func(context.Context, func(context.Context, *telegram.Client) error) error
	// ObserveSearch receives summaries only; never credentials or raw Bot messages.
	ObserveSearch func(SearchDiagnostic)
}
type encryptedSession struct{ Store }

func (s encryptedSession) LoadSession(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value := s.Value()
	if value == "" {
		return nil, session.ErrNotFound
	}
	return base64.StdEncoding.DecodeString(value)
}
func (s encryptedSession) StoreSession(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Save(base64.StdEncoding.EncodeToString(data))
}
func New(configStore, sessionStore Store) (*Client, error) {
	c := &Client{configStore: configStore, sessionStore: sessionStore, lifecycle: semaphore.NewWeighted(lifecycleCapacity), channelPicker: semaphore.NewWeighted(1), relayPicker: semaphore.NewWeighted(1), channelSearchGate: semaphore.NewWeighted(1), telegraphGate: semaphore.NewWeighted(2), results: make(map[string]storedAction)}
	c.workerContext, c.stopWorker = context.WithCancel(context.Background())
	c.searches = make(map[string]*searchJob)
	c.searchTiming = defaultSearchTiming
	if value := configStore.Value(); value != "" {
		var saved accountSettings
		if err := json.Unmarshal([]byte(value), &saved); err != nil {
			return nil, errors.New("Telegram 用户配置无法读取")
		}
		c.config, c.channels = saved.Config, saved.Channels
		c.relayPeers = saved.Relay
	}
	return c, nil
}
func (c *Client) View() View {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked()
}

// Display metadata remains available while the saved account is offline. This
// owner is never sufficient to authorize Telegram operations.
func (c *Client) displayOwnerLocked() int64 {
	if c.userID != 0 {
		return c.userID
	}
	if c.channels.OwnerID != 0 {
		return c.channels.OwnerID
	}
	return c.relayPeers.OwnerID
}

func (c *Client) viewLocked() View {
	stage := "idle"
	if time.Now().Before(c.expires) {
		if c.passwordNeeded {
			stage = "password"
		} else if c.codeHash != "" {
			stage = "code"
		}
	}
	configured := c.config.APIID > 0 && c.config.APIHash != ""
	view := View{APIID: c.config.APIID, Configured: configured, BotConfigured: configured && validBotUsername(c.config.Bot), HasSession: c.sessionStore.Value() != "", Authorized: c.authorized, Name: c.name, Username: c.username, AvatarID: c.avatar.id(), Stage: stage, Bot: c.config.Bot}
	if (stage == "code" || stage == "password") && c.phone != "" {
		view.MaskedPhone = maskPhone(c.phone)
	}
	if stage == "code" {
		view.CodeLength = c.codeLength
		view.CodeDelivery = c.codeDelivery
		if seconds := int(time.Until(c.resendAt).Seconds() + 0.999); seconds > 0 {
			view.ResendAfterSec = seconds
		}
	}
	if stage == "password" {
		view.PasswordHint = c.passwordHint
	}
	return view
}

func maskPhone(phone string) string {
	if len(phone) <= 6 {
		return phone[:min(2, len(phone))] + "****" + phone[max(0, len(phone)-2):]
	}
	return phone[:3] + "****" + phone[len(phone)-4:]
}

func codeMetadata(code tg.AuthSentCodeTypeClass) (int, string) {
	length, delivery := 0, "other"
	switch value := code.(type) {
	case *tg.AuthSentCodeTypeApp:
		length, delivery = value.Length, "app"
	case *tg.AuthSentCodeTypeSMS:
		length, delivery = value.Length, "sms"
	case *tg.AuthSentCodeTypeCall:
		length, delivery = value.Length, "call"
	case *tg.AuthSentCodeTypeEmailCode:
		length, delivery = value.Length, "email"
	case *tg.AuthSentCodeTypeFragmentSMS:
		length, delivery = value.Length, "sms"
	case *tg.AuthSentCodeTypeFirebaseSMS:
		length, delivery = value.Length, "sms"
	}
	if length <= 0 || length > 32 {
		length = 5
	}
	return length, delivery
}

func resendTimeout(code *tg.AuthSentCode) time.Duration {
	seconds, ok := code.GetTimeout()
	if !ok || seconds <= 0 {
		seconds = 60
	}
	if seconds > 300 {
		seconds = 300
	}
	return time.Duration(seconds) * time.Second
}

func cleanPhone(phone string) string {
	return strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", "\t", "", "\n", "", "\r", "").Replace(phone)
}

func passwordHint(ctx context.Context, client *telegram.Client) string {
	info, err := client.API().AccountGetPassword(ctx)
	if err != nil || info == nil {
		return ""
	}
	runes := []rune(info.Hint)
	if len(runes) > 120 {
		runes = runes[:120]
	}
	return string(runes)
}

var hashPattern = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)
var phonePattern = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
var botPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,28}(?i:bot)$`)

func normalizeBotUsername(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "@")
}

func validBotUsername(value string) bool {
	return botPattern.MatchString(value)
}

func (c *Client) Save(ctx context.Context, input Config) error {
	c.stopQRLogin()
	release, err := c.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if input.APIHash == "" {
		input.APIHash = c.config.APIHash
	}
	input.Bot = normalizeBotUsername(input.Bot)
	if input.APIID < 1 || !hashPattern.MatchString(input.APIHash) || (input.Bot != "" && !validBotUsername(input.Bot)) {
		return ErrInput
	}
	if c.sessionStore.Value() != "" && (input.APIID != c.config.APIID || input.APIHash != c.config.APIHash) {
		return errors.New("更换 API 凭据前，请先退出当前 Telegram 用户账号")
	}
	if err := c.saveSettingsLocked(input, c.channels); err != nil {
		return err
	}
	// 已登录时只能修改 Bot 配置，不影响当前账号的频道进度。
	c.clearBotSearchLocked()
	return nil
}

func (c *Client) connect(ctx context.Context, cfg Config, operation func(context.Context, *telegram.Client) error) error {
	if c.runOperation != nil {
		return c.runOperation(ctx, operation)
	}
	if cfg.APIID < 1 || cfg.APIHash == "" {
		return ErrConfig
	}
	client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		SessionStorage: encryptedSession{c.sessionStore},
		NoUpdates:      true,
		// One operation keeps its proxy snapshot for every DC connection and retry.
		Resolver: dcs.Plain(dcs.PlainOptions{Dial: netproxy.Default.Dialer("telegram_user")}),
	})
	return client.Run(ctx, func(ctx context.Context) error { return operation(ctx, client) })
}
func (c *Client) status(ctx context.Context, client *telegram.Client) error {
	state, err := client.Auth().Status(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	previousOwner := c.displayOwnerLocked()
	c.authorized = state.Authorized && state.User != nil && state.User.ID != 0
	if !c.authorized {
		if c.relayConnection != nil {
			c.relayConnection.cancel()
		}
		c.clearSearchLocked()
		return nil
	}
	c.userID = state.User.ID
	if previousOwner != c.userID {
		c.avatarCache = nil
		c.clearSearchLocked()
	}
	if c.relayConnection != nil && previousOwner != 0 && previousOwner != c.userID {
		c.relayConnection.cancel()
	}
	if c.channels.OwnerID != 0 && c.channels.OwnerID != c.userID {
		c.channelSearches = nil
		c.channelHints = nil
		c.channelRetryAt = time.Time{}
		if err := c.saveSettingsLocked(c.config, channelSettings{}); err != nil {
			c.channelCatalog = nil
			return err
		}
	}
	if c.channelCatalog != nil && c.channelCatalog.ownerID != c.userID {
		c.channelCatalog = nil
	}
	if c.relayPeers.OwnerID != 0 && c.relayPeers.OwnerID != c.userID {
		previous := c.relayPeers
		c.relayPeers = relaySettings{}
		c.relayCatalog = nil
		if err := c.saveSettingsLocked(c.config, c.channels); err != nil {
			c.relayPeers = previous
			return err
		}
	}
	if c.relayCatalog != nil && c.relayCatalog.ownerID != c.userID {
		c.relayCatalog = nil
	}
	c.name = state.User.FirstName
	c.username = state.User.Username
	c.avatar = telegramAvatarPhoto(state.User.Photo)
	c.codeHash = ""
	c.phone = ""
	c.passwordNeeded = false
	c.codeLength = 0
	c.codeDelivery = ""
	c.resendAt = time.Time{}
	c.passwordHint = ""
	c.expires = time.Time{}
	return nil
}
func (c *Client) Check(ctx context.Context) error {
	c.stopQRLogin()
	release, err := c.read(ctx)
	if err != nil {
		return err
	}
	defer release()
	return publicError(c.run(ctx, c.status))
}
func (c *Client) SendCode(ctx context.Context, phone string) error {
	c.stopQRLogin()
	phone = cleanPhone(phone)
	if !phonePattern.MatchString(phone) {
		return ErrInput
	}
	release, err := c.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.stopRelay()
	return publicError(c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
		if err := c.status(ctx, client); err != nil {
			return err
		}
		if c.View().Authorized {
			return errors.New("当前已有登录账号，请先退出再更换账号")
		}
		sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return err
		}
		switch code := sent.(type) {
		case *tg.AuthSentCode:
			length, delivery := codeMetadata(code.Type)
			c.mu.Lock()
			c.phone = phone
			c.codeHash = code.PhoneCodeHash
			c.expires = time.Now().Add(10 * time.Minute)
			c.passwordNeeded = false
			c.passwordHint = ""
			c.codeLength = length
			c.codeDelivery = delivery
			c.resendAt = time.Now().Add(resendTimeout(code))
			c.mu.Unlock()
			return nil
		case *tg.AuthSentCodeSuccess:
			return c.status(ctx, client)
		default:
			return errors.New("Telegram 要求使用其他登录方式，请在官方客户端确认账号状态")
		}
	}))
}
func (c *Client) ResendCode(ctx context.Context) error {
	c.stopQRLogin()
	release, err := c.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.stopRelay()
	c.mu.Lock()
	phone, hash, expires, resendAt := c.phone, c.codeHash, c.expires, c.resendAt
	c.mu.Unlock()
	if phone == "" || hash == "" || time.Now().After(expires) {
		return ErrLoginExpired
	}
	if time.Now().Before(resendAt) {
		seconds := int(time.Until(resendAt).Seconds()) + 1
		return errors.New("请 " + strconv.Itoa(seconds) + " 秒后再重新发送验证码")
	}
	return publicError(c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
		result, err := client.API().AuthResendCode(ctx, &tg.AuthResendCodeRequest{PhoneNumber: phone, PhoneCodeHash: hash})
		if err != nil {
			return err
		}
		switch code := result.(type) {
		case *tg.AuthSentCode:
			length, delivery := codeMetadata(code.Type)
			c.mu.Lock()
			c.codeHash = code.PhoneCodeHash
			c.codeLength, c.codeDelivery = length, delivery
			c.resendAt = time.Now().Add(resendTimeout(code))
			c.expires = time.Now().Add(10 * time.Minute)
			c.mu.Unlock()
			return nil
		case *tg.AuthSentCodeSuccess:
			return c.status(ctx, client)
		default:
			return errors.New("Telegram 要求使用其他登录方式，请在官方客户端确认账号状态")
		}
	}))
}
func (c *Client) SignIn(ctx context.Context, code, password string) error {
	c.stopQRLogin()
	release, err := c.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.stopRelay()
	c.mu.Lock()
	phone, hash, need, expires := c.phone, c.codeHash, c.passwordNeeded, c.expires
	c.mu.Unlock()
	if time.Now().After(expires) || (!need && phone == "") {
		return ErrLoginExpired
	}
	return publicError(c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
		var err error
		if need {
			if password == "" {
				return ErrInput
			}
			_, err = client.Auth().Password(ctx, password)
		} else {
			if code == "" {
				return ErrInput
			}
			_, err = client.Auth().SignIn(ctx, phone, code, hash)
		}
		if errors.Is(err, auth.ErrPasswordAuthNeeded) || tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
			hint := passwordHint(ctx, client)
			c.mu.Lock()
			c.passwordNeeded = true
			c.passwordHint = hint
			c.expires = time.Now().Add(10 * time.Minute)
			c.mu.Unlock()
			return nil
		}
		if err != nil {
			return err
		}
		return c.status(ctx, client)
	}))
}
func (c *Client) Disconnect(ctx context.Context) error {
	c.stopQRLogin()
	release, err := c.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.stopRelay()
	if c.sessionStore.Value() != "" {
		if err := c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
			_, err := client.API().AuthLogOut(ctx)
			if auth.IsUnauthorized(err) {
				return nil
			}
			return err
		}); err != nil {
			return publicError(err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authorized = false
	c.userID = 0
	c.channelCatalog = nil
	c.relayCatalog = nil
	c.channelRetryAt = time.Time{}
	c.name = ""
	c.username = ""
	c.avatar = avatarPhoto{}
	c.phone = ""
	c.codeHash = ""
	c.passwordNeeded = false
	c.codeLength = 0
	c.codeDelivery = ""
	c.resendAt = time.Time{}
	c.passwordHint = ""
	c.expires = time.Time{}
	c.clearSearchLocked()
	sessionErr := c.sessionStore.Save("")
	configErr := c.saveSettingsLocked(c.config, c.channels)
	if sessionErr != nil {
		return errors.New("清除 Telegram 登录会话失败")
	}
	return configErr
}
func publicError(err error) error {
	if err == nil {
		return nil
	}
	var searchErr *OperationError
	if errors.As(err, &searchErr) {
		return err
	}
	if errors.Is(err, ErrConfig) || errors.Is(err, ErrBotConfig) || errors.Is(err, ErrLogin) || errors.Is(err, ErrInput) || errors.Is(err, ErrBusy) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("Telegram 请求超时，请检查网络后重试；搜索请勿立即重复发送")
	}
	if wait, ok := tgerr.AsFloodWait(err); ok && wait > 0 {
		return fmt.Errorf("Telegram 请求频率受限，请 %d 秒后再试", int(wait.Seconds()+0.999))
	}
	for code, message := range map[string]string{"PHONE_CODE_INVALID": "验证码不正确", "PHONE_CODE_EXPIRED": "验证码已过期，请重新发送", "PHONE_NUMBER_INVALID": "手机号无效，请使用带国家区号的号码", "API_ID_INVALID": "API ID 或 API Hash 无效", "PHONE_NUMBER_BANNED": "该 Telegram 号码当前不可用", "SESSION_REVOKED": "Telegram 会话已撤销，请重新登录", "AUTH_KEY_UNREGISTERED": "Telegram 会话失效，请重新登录"} {
		if tgerr.Is(err, code) {
			return errors.New(message)
		}
	}
	if errors.Is(err, auth.ErrPasswordInvalid) {
		return errors.New("二步验证密码不正确")
	}
	// 不回传底层错误，避免认证参数、会话和网络地址进入日志或响应。
	return errors.New("Telegram 操作未完成，请检查账号状态与网络后重试")
}
