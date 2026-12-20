package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/netproxy"
	"strm115/backend/internal/service"
)

type Telegram struct {
	shareKey                   []byte
	BotName                    string
	BotUsername                string
	NotificationChatID         string
	FollowQuery                botQuery
	AnimeQuery                 botQuery
	PoolQuery                  botQuery
	ED2KShareQuery             botQuery
	BotID                      string
	Token                      string
	AllowedChats               map[int64]bool
	HTTP                       *http.Client
	BaseURL                    string
	StatePath                  string
	Generator                  ShareGenerator
	Settings                   *service.AutomationStore
	OnStatus                   func(bool, string)
	Logs                       *service.GenerationLogs
	ShareEnabled               bool
	CloudDownloads             CloudDownloadPreparer
	ShareTransfers             ShareLinkTransferer
	ED2KSTRM                   ED2KSTRMImporter
	ED2KShare                  ED2KShareSubmitter
	ED2KShareTarget            func() (service.ED2KShareBotTarget, error)
	ED2KSTRMTargets            []model.ED2KSTRMTarget
	CurrentED2KSTRMTarget      func(string) (model.ED2KSTRMTarget, bool)
	CloudDownloadTargets       []TelegramTransferTarget
	CurrentCloudTarget         func(string) (TelegramTransferTarget, bool)
	ShareTransferTargets       []TelegramTransferTarget
	CurrentShareTransferTarget func(string) (TelegramTransferTarget, bool)
}

type TelegramTransferTarget struct {
	ID            string
	Name          string
	AccountID     string
	TargetCID     string
	TargetPath    string
	AssignedBotID string
	Ready         bool
	SetupHint     string
}

type ShareLinkTransferer interface {
	Transfer(context.Context, service.ShareTransferTarget, string, string) (service.ShareLinkTransferReceipt, error)
}

func NewTelegram(token, chats, dataDir string, generator ShareGenerator, settings *service.AutomationStore) (*Telegram, error) {
	if token == "" {
		return nil, nil
	}
	if !regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`).MatchString(token) {
		return nil, fmt.Errorf("Bot Token 格式无效，请在 Telegram 配置页面检查")
	}
	allowed, err := parseAllowedChats(chats)
	if err != nil {
		return nil, err
	}
	return &Telegram{Token: token, AllowedChats: allowed, BaseURL: "https://api.telegram.org", HTTP: &http.Client{Transport: netproxy.Transport("telegram_bot"), Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, StatePath: filepath.Join(dataDir, "telegram-state-"+strings.SplitN(token, ":", 2)[0]+".json"), Generator: generator, Settings: settings, ShareEnabled: true}, nil
}

type telegramMessage struct {
	ID              int64                 `json:"message_id"`
	ThreadID        int64                 `json:"message_thread_id"`
	Text            string                `json:"text"`
	Caption         string                `json:"caption"`
	Entities        []telegramEntity      `json:"entities"`
	CaptionEntities []telegramEntity      `json:"caption_entities"`
	Document        *telegramTextDocument `json:"document,omitempty"`
	From            struct {
		ID    int64 `json:"id"`
		IsBot bool  `json:"is_bot"`
	} `json:"from"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
}
type telegramUpdate struct {
	documentKeys  []string
	ID            int64                  `json:"update_id"`
	Message       *telegramMessage       `json:"message"`
	CallbackQuery *telegramCallbackQuery `json:"callback_query"`
}

type telegramCallbackQuery struct {
	ID   string `json:"id"`
	From struct {
		ID    int64 `json:"id"`
		IsBot bool  `json:"is_bot"`
	} `json:"from"`
	Message *telegramCallbackMessage `json:"message"`
	Data    string                   `json:"data"`
}

type telegramCallbackMessage struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
}

type pendingCallbackAnswer struct {
	ChatID int64  `json:"chatID,omitempty"`
	ID     string `json:"id"`
	Text   string `json:"text,omitempty"`
}

type pendingReply struct {
	CapturePanelMessage bool   `json:"capturePanelMessage,omitempty"`
	EditPanel           bool   `json:"editPanel,omitempty"`
	ModeGeneration      uint64 `json:"modeGeneration,omitempty"`
	Query               string `json:"query,omitempty"`
	UpdateID            int64  `json:"updateID"`
	ChatID              int64  `json:"chatID"`
	Text                string `json:"text"`
	ParseMode           string `json:"parseMode,omitempty"`
	MessageID           int64  `json:"messageID,omitempty"`
	ThreadID            int64  `json:"threadID,omitempty"`
	PreviewURL          string `json:"previewURL,omitempty"`
	EditMessageID       int64  `json:"editMessageID,omitempty"`
	OptionalEdit        bool   `json:"optionalEdit,omitempty"`
	ReplyMarkup         any    `json:"replyMarkup,omitempty"`
	CaptureMessageID    bool   `json:"captureMessageID,omitempty"`
}

// 富文本由各自的格式化器控制长度，直接截断会破坏标签。
func (p *pendingReply) limitPlainText() bool {
	if p == nil || p.ParseMode != "" {
		return false
	}
	text := shortReply(p.Text, 4096)
	if text == p.Text {
		return false
	}
	// 截断位置若在提取码中间，不保留半截密码或无效链接。
	if i := strings.LastIndex(text, "password="); i >= 0 && len(text)-i < len("password=****…") {
		start := strings.LastIndexAny(text[:i], " \t\r\n") + 1
		text = text[:start] + "…"
	}
	p.Text = text
	return true
}

// 引用当前聊天收到的原消息，转发来源的消息编号不能用于当前聊天的回复。
func (p pendingReply) request() map[string]any {
	p.removeMaskedLink()
	p.limitPlainText()
	input := map[string]any{"chat_id": p.ChatID, "text": p.Text, "link_preview_options": map[string]any{"is_disabled": true}}
	if p.ParseMode != "" {
		input["parse_mode"] = p.ParseMode
	}
	if p.MessageID > 0 {
		input["reply_parameters"] = map[string]any{"message_id": p.MessageID, "allow_sending_without_reply": true}
	}
	if p.ThreadID > 0 {
		input["message_thread_id"] = p.ThreadID
	}
	if p.PreviewURL != "" {
		input["link_preview_options"] = map[string]any{"is_disabled": false, "url": p.PreviewURL}
	}
	if p.ReplyMarkup != nil {
		input["reply_markup"] = p.ReplyMarkup
	}
	if p.EditMessageID > 0 {
		input["message_id"] = p.EditMessageID
		delete(input, "reply_parameters")
		delete(input, "message_thread_id")
	}
	return input
}

var errTelegramEditMessageMissing = errors.New("待更新的 Telegram 消息已删除")
var errTelegramBadRequest = errors.New("Telegram 返回 HTTP 400")

// 图片错误只返回固定分类，禁止将可能含凭据或图片地址的原始描述写入日志。
func telegramPhotoBadRequest(description string) error {
	description = strings.ToLower(description)
	category := "图片请求未被接受"
	switch {
	case strings.Contains(description, "caption is too long"), strings.Contains(description, "can't parse entities"), strings.Contains(description, "can't find end of"):
		category = "图片说明文字或格式无效"
	case strings.Contains(description, "file is too big"), strings.Contains(description, "photo is too big"), strings.Contains(description, "request entity too large"):
		category = "图片超过大小限制"
	case strings.Contains(description, "wrong type of the web page content"), strings.Contains(description, "image_process_failed"), strings.Contains(description, "photo_invalid_dimensions"), strings.Contains(description, "invalid file format"):
		category = "图片格式或尺寸不受支持"
	case strings.Contains(description, "failed to get http url content"), strings.Contains(description, "wrong file identifier/http url specified"), strings.Contains(description, "webpage_curl_failed"), strings.Contains(description, "webpage_media_empty"):
		category = "Telegram 无法读取图片地址"
	}
	return fmt.Errorf("%w（%s）", errTelegramBadRequest, category)
}

type telegramState struct {
	ActivePanels       []*activePanel              `json:"activePanels,omitempty"`
	PanelCleanups      []panelCleanup              `json:"panelCleanups,omitempty"`
	ShareReplyDigest   string                      `json:"shareReplyDigest,omitempty"`
	ModeGeneration     uint64                      `json:"modeGeneration,omitempty"`
	CommandMenuHash    string                      `json:"commandMenuHash,omitempty"`
	ChatModes          []*chatModeLock             `json:"chatModes,omitempty"`
	TextDocuments      []*pendingTextDocument      `json:"textDocuments,omitempty"`
	ResourceSelections []*pendingResourceSelection `json:"resourceSelections,omitempty"`
	CallbackAnswers    []*pendingCallbackAnswer    `json:"callbackAnswers,omitempty"`
	Replies            []*pendingReply             `json:"replies,omitempty"`
	Queue              []*messageBatch             `json:"queue,omitempty"`
	Offset             int64                       `json:"offset"`
	Pending            *pendingReply               `json:"pending,omitempty"`
	Batch              *messageBatch               `json:"batch,omitempty"`
}

func (b *Telegram) call(ctx context.Context, method string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("编码 Telegram 请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.BaseURL+"/bot"+b.Token+"/"+method, strings.NewReader(string(data)))
	if err != nil {
		return fmt.Errorf("创建 Telegram 请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.HTTP.Do(req)
	// 网络错误可能包含带令牌的请求 URL，不向日志或页面原样传播。
	if err != nil {
		return fmt.Errorf("Telegram 网络请求失败")
	}
	defer resp.Body.Close()
	// 编辑成功但本地尚未保存时，重试会返回内容未变化，应视为已经完成。
	if resp.StatusCode == http.StatusBadRequest && method == "editMessageText" {
		var failure struct {
			Description string `json:"description"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&failure) == nil {
			description := strings.ToLower(failure.Description)
			if strings.Contains(description, "message is not modified") {
				return nil
			}
			if strings.Contains(description, "message to edit not found") {
				return errTelegramEditMessageMissing
			}
		}
		return fmt.Errorf("Telegram 更新消息失败: %w", errTelegramBadRequest)
	}
	if resp.StatusCode != 200 {
		if resp.StatusCode == http.StatusBadRequest {
			if method == "sendPhoto" {
				var failure struct {
					Description string `json:"description"`
				}
				_ = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&failure)
				return telegramPhotoBadRequest(failure.Description)
			}
			return errTelegramBadRequest
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("Bot Token 无效或已被撤销")
		}
		if resp.StatusCode == http.StatusConflict {
			return fmt.Errorf("Bot 被其他接收器占用，或仍启用了 Webhook")
		}
		return fmt.Errorf("Telegram 返回 HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("Telegram 返回无效数据")
	}
	if !envelope.OK {
		if envelope.ErrorCode == http.StatusBadRequest {
			if method == "sendPhoto" {
				return telegramPhotoBadRequest(envelope.Description)
			}
			return errTelegramBadRequest
		}
		return fmt.Errorf("Telegram 拒绝请求")
	}
	if output != nil {
		if err := json.Unmarshal(envelope.Result, output); err != nil {
			return fmt.Errorf("解析 Telegram 消息失败")
		}
	}
	return nil
}

func (b *Telegram) save(state telegramState) error {
	b.sanitizeShareSnapshots(&state)
	b.maskShareResults(&state)
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.StatePath), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.StatePath), ".telegram-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), b.StatePath)
}

// Run 由主进程的退出上下文和 WaitGroup 管理，串行处理消息以限定云端并发。
func (b *Telegram) Run(ctx context.Context) error {
	state := telegramState{}
	data, err := os.ReadFile(b.StatePath)
	if err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("Telegram 处理进度文件损坏: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取 Telegram 处理进度: %w", err)
	}
	if batch := state.Batch; batch != nil && (len(batch.Items) == 0 || batch.Next < 0 || batch.Next > len(batch.Items)) {
		return fmt.Errorf("Telegram 批次进度无效")
	}
	for _, batch := range state.Queue {
		if batch == nil || len(batch.Items) == 0 || batch.Next != 0 {
			return fmt.Errorf("Telegram 等待队列无效")
		}
	}
	for _, document := range state.TextDocuments {
		if document == nil || !document.Message.Document.isText() || document.Message.Document.FileID == "" {
			return fmt.Errorf("Telegram TXT 附件队列无效")
		}
	}
	for _, reply := range state.Replies {
		if reply == nil {
			return fmt.Errorf("Telegram 批次回复队列无效")
		}
	}
	for _, answer := range state.CallbackAnswers {
		if answer == nil || answer.ID == "" {
			return fmt.Errorf("Telegram 按钮回复队列无效")
		}
	}
	now := time.Now()
	b.pruneModes(&state, now)
	changed := b.sanitizeShareSnapshots(&state)
	changed = b.recoverCloudRelay(ctx, &state) || changed
	changed = b.prunePanels(&state, now) || changed
	// 先核验完整回复，再处理旧版遗留的长文本，避免截断使原文摘要失效。
	changed = b.restoreShareResults(&state) || changed
	changed = b.restorePanels(ctx, &state, now) || changed
	changed = state.Pending.limitPlainText() || changed
	for _, reply := range state.Replies {
		changed = reply.limitPlainText() || changed
	}
	if changed {
		if err := b.save(state); err != nil {
			return fmt.Errorf("更新 Telegram 处理进度: %w", err)
		}
	}
	b.syncCommands(ctx, &state)
	cleanups, stopCleaner := b.panelCleaner(ctx)
	defer stopCleaner()
	replyFailed := false
	for ctx.Err() == nil {
		if b.prunePanels(&state, time.Now()) || len(state.PanelCleanups) > 0 {
			b.dispatchPanelCleanups(&state, cleanups)
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram 面板回收进度: %w", err)
			}
		}
		if len(state.CallbackAnswers) > 0 {
			answer := state.CallbackAnswers[0]
			var err error
			if b.AllowedChats[answer.ChatID] {
				err = b.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": answer.ID, "text": answer.Text}, nil)
			}
			if ctx.Err() != nil {
				break
			}
			state.CallbackAnswers = state.CallbackAnswers[1:]
			if err != nil {
				b.Logs.Append("Telegram", "", "云下载", "DEBUG", "转存目标按钮已处理，但未能返回 Telegram 瞬时提示")
			}
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram 按钮回复状态: %w", err)
			}
			continue
		}
		if state.Pending == nil && len(state.Replies) > 0 {
			state.Pending, state.Replies = state.Replies[0], state.Replies[1:]
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram 批次回复进度: %w", err)
			}
		}
		if state.Pending != nil {
			pending := state.Pending
			if !state.preparePanelReply(pending) {
				state.Pending = nil
				if err := b.save(state); err != nil {
					return fmt.Errorf("保存 Telegram 面板替换进度: %w", err)
				}
				continue
			}
			// 白名单变化后，不再向已移除的聊天补发旧回复。
			if !b.AllowedChats[pending.ChatID] || pending.Query != "" && b.query(pending.Query) == nil {
				state.Offset = max(state.Offset, pending.UpdateID+1)
				state.Pending = nil
				state.Batch = nil
				if err := b.save(state); err != nil {
					return fmt.Errorf("保存 Telegram 处理进度: %w", err)
				}
				continue
			}
			method := "sendMessage"
			var sent telegramMessage
			var output any
			starting := state.Batch != nil && state.Batch.Next == 0
			captureMessage := starting || pending.CaptureMessageID || pending.CapturePanelMessage
			if pending.EditMessageID > 0 {
				method = "editMessageText"
			} else if captureMessage {
				output = &sent
			}
			if err := b.call(ctx, method, pending.request(), output); err != nil {
				if pending.OptionalEdit && pending.EditMessageID > 0 {
					// 编辑结果不确定时，后续仅撤键盘，以免误删原本需要保留的正文。
					if p := state.activePanel(pending.ChatID); pending.EditPanel && p != nil && p.MessageID == pending.EditMessageID {
						p.KeepText = true
					}
					// 选择已和业务队列一起落盘，清理按钮失败不能阻塞已接收任务或重复执行选择。
					b.Logs.Append("Telegram", "", "Bot", "DEBUG", "选择提示未能更新，已保存的选择结果仍然有效")
					state.Pending = nil
					if err := b.save(state); err != nil {
						return fmt.Errorf("保存 Telegram 选择提示状态: %w", err)
					}
					continue
				}
				if pending.EditMessageID > 0 && (errors.Is(err, errTelegramEditMessageMissing) || errors.Is(err, errTelegramBadRequest)) {
					b.Logs.Append("Telegram", "", "Bot", "WARNING", "原状态消息已删除或无法编辑，将补发已保存结果")
					pending.EditMessageID = 0
					if state.Batch != nil {
						state.Batch.StatusMessageID = 0
					}
					if err := b.save(state); err != nil {
						return fmt.Errorf("保存 Telegram 补发状态: %w", err)
					}
					continue
				}
				log.Printf("Telegram 回复失败，稍后重试（不会重复转存）")
				if !replyFailed && ctx.Err() == nil {
					b.Logs.Append("Telegram", "", "Bot", "WARNING", "回复发送失败，稍后重试，不会重复转存")
					replyFailed = true
				}
				if !botDelay(ctx) {
					break
				}
				continue
			}
			b.Logs.Append("Telegram", "", "Bot", "DEBUG", "处理提示或结果回复已发送／更新")
			if replyFailed {
				b.Logs.Append("Telegram", "", "Bot", "INFO", "回复发送已恢复")
				replyFailed = false
			}
			if starting {
				if sent.ID <= 0 {
					return fmt.Errorf("Telegram 未返回开始提示的消息 ID，已停止生成")
				}
				state.Batch.StatusMessageID = sent.ID
			} else if state.Batch != nil {
				// 首条结果覆盖开始提示；后续链接仍逐条保留结果，避免覆盖已完成链接。
				state.Batch.StatusMessageID = 0
			}
			if pending.CaptureMessageID {
				if sent.ID <= 0 {
					return fmt.Errorf("Telegram 未返回用途选择消息 ID")
				}
				for _, selection := range state.ResourceSelections {
					if selection != nil && selection.UpdateID == pending.UpdateID {
						selection.PromptMessageID = sent.ID
						break
					}
				}
			}
			if pending.CapturePanelMessage {
				if p := state.activePanel(pending.ChatID); p != nil && p.UpdateID == pending.UpdateID {
					if sent.ID > 0 {
						p.MessageID = sent.ID
						p.Expires = time.Now().Add(panelLifetime)
					} else {
						state.retirePanel(pending.ChatID)
					}
				}
			}
			if state.Batch == nil {
				state.Offset = max(state.Offset, pending.UpdateID+1)
			}
			state.Pending = nil
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram 回复进度: %w", err)
			}
			continue
		}
		if batch := state.Batch; batch != nil {
			if !b.AllowedChats[batch.ChatID] || batch.Next >= len(batch.Items) {
				state.Offset = max(state.Offset, batch.UpdateID+1)
				state.Batch = nil
				if err := b.save(state); err != nil {
					return fmt.Errorf("保存 Telegram 批次进度: %w", err)
				}
				continue
			}
			if err := b.processBatchLink(ctx, &state); err != nil {
				return err
			}
			continue
		}
		now := time.Now()
		if b.processReadyTextDocument(ctx, &state, now) {
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram TXT 处理状态: %w", err)
			}
			continue
		}
		if b.startReadyBatch(&state, now) {
			if err := b.save(state); err != nil {
				return fmt.Errorf("保存 Telegram 批次开始状态: %w", err)
			}
			continue
		}
		if err := b.collectUpdates(ctx, &state); err != nil {
			if ctx.Err() != nil {
				break
			}
			return err
		}
	}
	return nil
}

func botDelay(ctx context.Context) bool {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
