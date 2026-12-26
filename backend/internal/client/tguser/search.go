package tguser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"strm115/backend/internal/client/p115"
)

type Action struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	TMDBID string `json:"tmdbId,omitempty"`
	Size   string `json:"size,omitempty"`
	Kind   string `json:"kind"`
}
type SearchResult struct {
	Versions    []BotResourceVersion `json:"versions,omitempty"`
	ED2KExport  *BotCallbackAction   `json:"ed2kExport,omitempty"`
	ED2KActions []BotCallbackAction  `json:"ed2kActions,omitempty"`
	ED2KFiles   []BotED2KFile        `json:"ed2kFiles,omitempty"`
	Text        string               `json:"text"`
	Items       []Action             `json:"items"`
	Links       []string             `json:"links"`
	Remaining   *int                 `json:"remaining,omitempty"`
	Page        *int                 `json:"page,omitempty"`
	Empty       bool                 `json:"empty"`
	AllLoaded   bool                 `json:"allLoaded,omitempty"`
	Cached      bool                 `json:"cached"`
	ExpiresAt   *time.Time           `json:"expiresAt,omitempty"`
	Partial     bool                 `json:"partial,omitempty"`
	Warning     string               `json:"warning,omitempty"`
	resolved    []BotED2KFile        // 仅在串行队列内传递本次解析的子集。
}
type storedAction struct {
	id          string
	owner, peer int64
	row, col    int
	fileIDs     []string

	expires   time.Time
	message   int
	command   string
	data      []byte
	direct    string
	kind      string
	searchKey string
}

var webURL = regexp.MustCompile(`https?://[^\s<>"\x{a0}\x{3000}]+`)
var startPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var passwordPattern = regexp.MustCompile(`(?:提取码|访问码|密码)\s*[:：]?\s*([A-Za-z0-9]{4})`)

const botSearchTitleLimit = 18

func limitBotSearchTitle(title string) string {
	runes := []rune(title)
	if len(runes) > botSearchTitleLimit {
		return string(runes[:botSearchTitleLimit])
	}
	return title
}

func botCommand(raw, botUsername string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "https" || (u.Host != "t.me" && u.Host != "telegram.me") || !strings.EqualFold(strings.Trim(u.Path, "/"), botUsername) {
		return ""
	}
	payload := u.Query().Get("start")
	if !startPattern.MatchString(payload) {
		return ""
	}
	return "/start " + payload
}
func shareLink(raw string) string {
	raw = strings.TrimRight(raw, "。，、；）)]}#&")
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	info, err := p115.ParseShareURL(raw)
	if err != nil {
		return ""
	}
	return info.URL
}
func randomID() (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[:])), nil
}
func history(ctx context.Context, api *tg.Client, peer *tg.InputPeerUser, sourceID int) ([]*tg.Message, error) {
	data, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer, Limit: 30})
	if err != nil {
		return nil, err
	}
	modified, ok := data.AsModified()
	if !ok {
		return nil, errors.New("没有可用消息")
	}
	messages := make([]*tg.Message, 0, len(modified.GetMessages()))
	for _, raw := range modified.GetMessages() {
		if m, ok := raw.(*tg.Message); ok {
			messages = append(messages, m)
			if m.ID == sourceID {
				sourceID = 0
			}
		}
	}
	if sourceID == 0 {
		return messages, nil
	}
	// 逐项取链后原键盘可能已落出历史窗口。快照与轮询都要包含它，才能识别原地编辑。
	data, err = api.MessagesGetMessages(ctx, []tg.InputMessageClass{&tg.InputMessageID{ID: sourceID}})
	if err != nil {
		return nil, err
	}
	if original, ok := data.AsModified(); ok {
		for _, raw := range original.GetMessages() {
			m, ok := raw.(*tg.Message)
			if !ok || m.ID != sourceID || m.Out {
				continue
			}
			// 按消息编号取回的结果不限定对话，须重新确认 Bot 归属。
			owner, ok := m.PeerID.(*tg.PeerUser)
			if ok && owner.UserID == peer.UserID {
				return append(messages, m), nil
			}
		}
	}
	return nil, expiredBotAction()
}
func fingerprint(m *tg.Message) [32]byte {
	raw, _ := json.Marshal(struct {
		Text     string
		Entities []tg.MessageEntityClass
		Markup   tg.ReplyMarkupClass
		Media    tg.MessageMediaClass
	}{m.Message, m.Entities, m.ReplyMarkup, m.Media})
	return sha256.Sum256(raw)
}
func resolveBot(ctx context.Context, api *tg.Client, botUsername string) (*tg.InputPeerUser, error) {
	resolved, err := api.ContactsResolveUsername(ctx, botUsername)
	if err != nil {
		return nil, err
	}
	target, ok := resolved.Peer.(*tg.PeerUser)
	if !ok {
		return nil, errors.New("目标不是 Bot")
	}
	for _, raw := range resolved.Users {
		if user, ok := raw.(*tg.User); ok && user.ID == target.UserID && user.Bot {
			return &tg.InputPeerUser{UserID: user.ID, AccessHash: user.AccessHash}, nil
		}
	}
	return nil, errors.New("无法读取目标 Bot")
}
func (c *Client) addAction(action storedAction, title, kind, tmdbID, size string) (Action, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return Action{}, err
	}
	id := hex.EncodeToString(bytes[:])
	now := time.Now()
	action.expires = now.Add(searchCacheTTL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.results) >= 2048 {
		// 优先淘汰之前搜索的动作，避免在解析一页中途清空整个缓存。
		var oldest, other string
		for key, value := range c.results {
			if !now.Before(value.expires) {
				delete(c.results, key)
				continue
			}
			if oldest == "" || value.expires.Before(c.results[oldest].expires) {
				oldest = key
			}
			if value.searchKey != action.searchKey && (other == "" || value.expires.Before(c.results[other].expires)) {
				other = key
			}
		}
		if len(c.results) >= 2048 {
			if other != "" {
				oldest = other
			}
			delete(c.results, oldest)
		}
	}
	action.kind = kind
	action.id = id
	action.owner = c.userID
	c.results[id] = action
	return Action{ID: id, Title: title, Kind: kind, TMDBID: tmdbID, Size: size}, nil
}
func shareWithPassword(link, text string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	if match := passwordPattern.FindStringSubmatch(text); len(match) > 1 && u.Query().Get("password") == "" {
		query := u.Query()
		query.Set("password", match[1])
		u.RawQuery = query.Encode()
	}
	return u.String()
}

// 搜索与取链接只向当前配置的 Bot 发送；每次先记住聊天快照，忽略历史回复。
func (c *Client) Search(ctx context.Context, title string, refresh bool) (SearchResult, error) {
	return c.SearchWithUpdates(ctx, title, refresh, nil)
}

// SearchWithUpdates 在 Bot 返回可识别内容时立即回调，最终返回值仍会收齐连续回复并写入缓存。
func (c *Client) SearchWithUpdates(ctx context.Context, title string, refresh bool, onUpdate func(SearchResult)) (SearchResult, error) {
	return c.SearchWithProgress(ctx, title, refresh, onUpdate, nil)
}

func (c *Client) SearchWithProgress(ctx context.Context, title string, refresh bool, onUpdate func(SearchResult), onProgress func(SearchProgress)) (SearchResult, error) {
	title = strings.TrimSpace(title)
	if title == "" || strings.HasPrefix(title, "/") {
		return SearchResult{}, ErrInput
	}
	query := limitBotSearchTitle(title)
	key := "search:" + query
	return c.exchange(ctx, storedAction{command: query, kind: "search", searchKey: key}, key, refresh, onUpdate, onProgress)
}
func (c *Client) Select(ctx context.Context, id string) (SearchResult, error) {
	if !validActionID(id) {
		return SearchResult{}, ErrInput
	}
	id = strings.ToLower(id)
	return c.exchange(ctx, storedAction{kind: "select", id: id}, "select:"+id, false, nil, nil)
}

// 同一个串行工作协程负责关联回复与控制操作时限。
func (c *Client) performExchange(ctx context.Context, action storedAction, key string, refresh bool, onUpdate func(SearchResult)) (SearchResult, error) {
	result := SearchResult{Items: []Action{}, Links: []string{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	c.mu.Lock()
	botUsername := c.config.Bot
	action, cached, ok, err := c.prepareExchangeLocked(action, key, refresh)
	cooldownErr := c.cooldownErrorLocked()
	c.mu.Unlock()
	if err != nil || ok {
		return cached, err
	}
	if cooldownErr != nil {
		return result, cooldownErr
	}
	resolving := action.isED2K()
	var batch botFileBatch
	dispatched := false
	received := false
	err = c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
		if err := c.status(ctx, client); err != nil {
			return err
		}
		if !c.View().Authorized {
			return ErrLogin
		}
		api := client.API()
		peer, err := resolveBot(ctx, api, botUsername)
		if err != nil {
			return err
		}
		if resolving || action.kind == "page" {
			c.mu.Lock()
			current, ok := c.results[action.id]
			valid := ok && current.owner == c.userID && current.peer == peer.UserID && time.Now().Before(current.expires)
			c.mu.Unlock()
			if !valid {
				return expiredBotAction()
			}
		}
		sourceID := 0
		if action.data != nil {
			sourceID = action.message
		}
		before, err := history(ctx, api, peer, sourceID)
		if err != nil {
			return err
		}
		snapshot := make(map[int][32]byte, len(before))
		maxID := 0
		for _, m := range before {
			if m.ID == action.message && action.data != nil && !action.matchesButton(m) {
				return expiredBotAction()
			}
			snapshot[m.ID] = fingerprint(m)
			if m.ID > maxID {
				maxID = m.ID
			}
		}
		requestID := 0
		recognized := false
		if action.data != nil {
			dispatched = true
			var answer *tg.MessagesBotCallbackAnswer
			answer, err = api.MessagesGetBotCallbackAnswer(ctx, &tg.MessagesGetBotCallbackAnswerRequest{Peer: peer, MsgID: action.message, Data: action.data})
			if resolving && tgerr.Is(err, "BOT_RESPONSE_TIMEOUT") {
				err = nil
			}
			if resolving && err == nil && answer != nil {
				recognized, err = batch.collect(ctx, client, &tg.Message{Message: answer.Message})
			}
		} else {
			id, e := randomID()
			if e != nil {
				return e
			}
			dispatched = true
			var updates tg.UpdatesClass
			updates, err = api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{Peer: peer, Message: action.command, RandomID: id, NoWebpage: true})
			requestID = sentMessageID(updates, id)
		}
		if err != nil {
			// A definitive RPC rejection did not start a query. Transport failures are ambiguous.
			if rpcErr, ok := tgerr.As(err); ok && rpcErr.Code >= 400 && rpcErr.Code < 500 && !tgerr.Is(err, "BOT_RESPONSE_TIMEOUT") {
				dispatched = false
			}
			return err
		}
		timer := time.NewTimer(c.searchTiming.firstPoll)
		defer timer.Stop()
		var lastChange time.Time
		if recognized {
			lastChange = time.Now()
		}
		seenMessages := make(map[int][32]byte)
		replies := make(map[int]SearchResult)
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
			messages, e := history(ctx, api, peer, sourceID)
			if e != nil {
				return e
			}
			sort.Slice(messages, func(i, j int) bool { return messages[i].ID < messages[j].ID })
			for _, m := range messages {
				if m.Out {
					continue
				}
				if from, ok := m.FromID.(*tg.PeerUser); ok && from.UserID != peer.UserID {
					continue
				}
				fp := fingerprint(m)
				old, exists := snapshot[m.ID]
				if m.ID <= maxID && (!exists || fp == old) {
					continue
				}
				if !belongsToExchange(m, action, requestID, maxID, replies) {
					continue
				}
				if previous, ok := seenMessages[m.ID]; ok && previous == fp {
					continue
				}

				seenMessages[m.ID] = fp
				received = true
				if resolving {
					found, e := batch.collect(ctx, client, m)
					if e != nil {
						return e
					}
					if !found {
						continue
					}
					recognized, lastChange = true, time.Now()
					continue
				}
				parsed, ok, e := c.parseBotReply(m, botUsername, action.searchKey, peer.UserID)
				if e != nil {
					return e
				}
				if !ok {
					continue
				}
				replies[m.ID] = parsed
				result = combineReplies(replies)
				if action.kind == "search" || action.kind == "page" {
					result.AllLoaded = !hasNextAction(result)
				}
				recognized = true
				lastChange = time.Now()
				if onUpdate != nil {
					onUpdate(c.previewAppendedResult(action.searchKey, result, time.Now()))
				}
			}
			// 明确的空结果是终态，可以立即返回；资源结果等待短暂静默，
			// 将 Bot 连续发出的多个分享链接一起收齐。
			if searchReplyComplete(result, recognized, lastChange, time.Now(), c.searchTiming.quiet) {
				return nil
			}
			timer.Reset(c.searchTiming.poll)
		}
	})
	var detail *OperationError
	if errors.As(err, &detail) {
		return SearchResult{}, detail
	}
	if dispatched && err != nil {
		c.mu.Lock()
		c.cooldown = time.Now().Add(c.searchTiming.quarantine)
		until := c.cooldown
		c.mu.Unlock()
		code, message := "interrupted", "Bot 操作未完整结束，正在隔离迟到回复"
		if errors.Is(err, context.DeadlineExceeded) {
			code, message = "reply_timeout", "等待 Bot 回复超时，正在隔离迟到回复"
			if received {
				code, message = "unrecognized_reply", "已收到 Bot 消息，但未能完成资源识别，正在隔离后续回复"
			}
		}
		if result.hasResources() || len(batch.files) > 0 {
			result.Partial, result.AllLoaded = true, false
			result.Warning = "已保留收到的资源，后续回复未收集完整；稍后可刷新补充"
			code, message = "partial_result", result.Warning
		}
		err = &OperationError{Code: code, Message: message, RetryAt: &until}
	} else if errors.Is(err, context.DeadlineExceeded) {
		err = &OperationError{Code: "connection_timeout", Message: "连接 Telegram 超时，本次 Bot 查询尚未发送"}
	}
	if resolving && (err == nil || result.Partial) {
		return c.saveBotFiles(action, result, batch)
	}
	if err == nil || result.Partial {
		now := time.Now()
		switch action.kind {
		case "search", "page":
			result = c.appendSearchResult(action.searchKey, result, now)
		default:
			result = c.cacheResult(key, result, now)
		}
	}
	return result, publicError(err)
}

func sentMessageID(updates tg.UpdatesClass, randomID int64) int {
	if sent, ok := updates.(*tg.UpdateShortSentMessage); ok {
		return sent.ID
	}
	var items []tg.UpdateClass
	switch value := updates.(type) {
	case *tg.Updates:
		items = value.Updates
	case *tg.UpdatesCombined:
		items = value.Updates
	case *tg.UpdateShort:
		items = []tg.UpdateClass{value.Update}
	}
	for _, item := range items {
		if id, ok := item.(*tg.UpdateMessageID); ok && id.RandomID == randomID {
			return id.ID
		}
	}
	return 0
}

func belongsToExchange(m *tg.Message, action storedAction, requestID, maxID int, replies map[int]SearchResult) bool {
	// Only a callback may edit its selected historical message.
	if m.ID <= maxID {
		return action.data != nil && m.ID == action.message
	}
	if requestID > 0 && m.ID <= requestID {
		return false
	}
	if reply, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && reply.ReplyToMsgID > 0 {
		if action.data != nil && reply.ReplyToMsgID == action.message {
			return true
		}
		if requestID > 0 && reply.ReplyToMsgID == requestID {
			return true
		}
		_, linked := replies[reply.ReplyToMsgID]
		return linked
	}
	// Some bots omit reply_to. Keep serial execution and quarantine for this fallback.
	return true
}

func hasNextAction(result SearchResult) bool {
	for _, item := range result.Items {
		if item.Kind == "page" && strings.Contains(item.Title, "下一页") {
			return true
		}
	}
	return false
}

func searchReplyComplete(result SearchResult, recognized bool, lastChange, now time.Time, quiet time.Duration) bool {
	if !recognized {
		return false
	}
	if result.Empty {
		return true
	}
	return !lastChange.IsZero() && now.Sub(lastChange) >= quiet
}

// 同一条消息的编辑覆盖旧内容，多条回复则合并，避免丢失后续分享或保留旧链接。
func combineReplies(replies map[int]SearchResult) SearchResult {
	ids := make([]int, 0, len(replies))
	for id := range replies {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	result := SearchResult{Items: []Action{}, Links: []string{}}
	seen := make(map[string]bool)
	for _, id := range ids {
		part := replies[id]
		if result.Text != "" {
			result.Text += "\n\n"
		}
		result.Text += part.Text
		result.Items = append(result.Items, part.Items...)
		result.Versions = append(result.Versions, part.Versions...)
		result.ED2KActions = append(result.ED2KActions, part.ED2KActions...)
		if part.ED2KExport != nil {
			result.ED2KExport = part.ED2KExport
		}
		for _, link := range part.Links {
			if !seen[link] {
				seen[link] = true
				result.Links = append(result.Links, link)
			}
		}
		if part.Remaining != nil {
			result.Remaining = part.Remaining
		}
		if part.Page != nil {
			result.Page = part.Page
		}
		result.Empty = part.Empty
	}
	if result.hasResources() {
		result.Empty = false
	}
	return result
}
