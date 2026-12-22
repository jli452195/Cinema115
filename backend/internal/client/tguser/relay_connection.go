package tguser

import (
	"context"
	"errors"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"strm115/backend/internal/model"
	"strm115/backend/internal/netproxy"
)

type RelayStateStore interface {
	LoadTelegramRelayState(context.Context, int64, string) (string, error)
	CommitTelegramRelayUpdate(context.Context, int64, string, string, []model.TelegramRelayJob) error
	ListTelegramRelayRules(context.Context) ([]model.TelegramRelayRule, error)
}

type RelayPayload struct {
	Text  string      `json:"text"`
	Photo *RelayPhoto `json:"photo,omitempty"`
}

type RelayPhoto struct {
	ID            int64  `json:"id"`
	AccessHash    int64  `json:"accessHash"`
	FileReference []byte `json:"fileReference"`
}

type relayConnection struct {
	client      *telegram.Client
	manager     *updates.Manager
	state       *relayState
	ctx         context.Context
	cancel      context.CancelFunc
	ready, done chan struct{}
	connected   bool // protected by Client.mu
	borrowers   int  // temporary connections only; protected by Client.mu
	writers     int  // account changes draining an unready relay; protected by Client.mu
	closing     bool
	err         error
}

func (c *Client) RelayConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relayConnection != nil && c.relayConnection.connected && !c.relayConnection.closing && c.relayConnection.ctx.Err() == nil
}

// The same MTProto client handles independent RPCs concurrently. Each borrowed
// operation inherits connection cancellation without taking the Bot queue lock.
func (c *Client) runShared(ctx context.Context, connection *relayConnection, operation func(context.Context, *telegram.Client) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-connection.done:
		c.mu.Lock()
		err, closing := connection.err, connection.closing
		c.mu.Unlock()
		if closing {
			return context.Canceled
		}
		if err != nil {
			return err
		}
		return ErrBusy
	case <-connection.ready:
	}
	c.mu.Lock()
	ready := connection.connected && !c.closed && connection.ctx.Err() == nil
	closing := connection.closing
	c.mu.Unlock()
	if closing {
		return context.Canceled
	}
	if !ready {
		return ErrBusy
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(connection.ctx, cancel)
	defer stop()
	return operation(operationCtx, connection.client)
}

func (c *Client) stopRelay() {
	c.mu.Lock()
	connection := c.relayConnection
	if connection != nil {
		connection.cancel()
	}
	c.mu.Unlock()
	if connection != nil {
		<-connection.done
	}
}

func (c *Client) RunRelay(ctx context.Context, store RelayStateStore, handle func(context.Context, int64, *tg.Message) error, report func(int64, string)) error {
	if store == nil || handle == nil {
		return ErrInput
	}
	release, err := c.read(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	// Never open a relay client beside a temporary client writing the same
	// session. Existing borrowers finish normally before ownership transfers.
	for {
		c.mu.Lock()
		connection := c.temporaryConnection
		if connection == nil {
			break // Keep mu until this relay has reserved the session.
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-connection.done:
		}
	}
	if c.closed {
		c.mu.Unlock()
		return context.Canceled
	}
	if c.relayConnection != nil {
		c.mu.Unlock()
		return ErrBusy
	}
	cfg := c.config
	if cfg.APIID <= 0 || cfg.APIHash == "" {
		c.mu.Unlock()
		return ErrConfig
	}
	if c.sessionStore.Value() == "" {
		c.mu.Unlock()
		return ErrLogin
	}
	runCtx, cancel := context.WithCancel(ctx)
	connection := &relayConnection{ctx: runCtx, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{})}
	c.relayConnection = connection
	c.mu.Unlock()
	// Account changes can now stop and join this reserved connection, including
	// a startup that has not reached ready yet. Do not hold a read lease while
	// waiting for network initialization, or logout could not reach stopRelay.
	release()
	release = nil
	defer func() {
		cancel()
		c.mu.Lock()
		connection.connected = false
		if c.relayConnection == connection && connection.writers == 0 {
			c.relayConnection = nil
		}
		close(connection.done)
		c.mu.Unlock()
	}()
	state := &relayState{store: store, cancel: cancel, channels: make(map[int64]relayPeer)}
	handler := telegram.UpdateHandlerFunc(func(ctx context.Context, u tg.UpdatesClass) error {
		return state.handle(ctx, u, handle)
	})
	manager := updates.New(updates.Config{Storage: state, AccessHasher: state, Handler: handler, OnChannelTooLong: func(int64) {
		// gotd 此时已经推进快照游标，历史缺口只需提示，不能再次断线重连。
		// 处理消息或保存进度失败仍由 state.fail 终止连接，禁止跳过未落盘消息。
		if report != nil && runCtx.Err() == nil && state.failure() == nil {
			state.mu.Lock()
			owner := state.owner
			state.mu.Unlock()
			report(owner, "频道积压超出可恢复窗口，已处理可获取的新消息；更早的消息可能缺失")
		}
	}})
	operation := func(ctx context.Context, client *telegram.Client) error {
		if err := c.status(ctx, client); err != nil {
			return err
		}
		c.mu.Lock()
		owner := c.userID
		authorized := c.authorized
		saved := c.relayPeers
		c.mu.Unlock()
		if !authorized || owner == 0 {
			return ErrLogin
		}
		// 空文本只同步已验证账号；即使频道资料校验失败，也不能残留旧账号警告。
		if report != nil {
			report(owner, "")
		}
		if saved.OwnerID != owner {
			return &OperationError{Code: "selection_required", Message: "转发频道资料缺失，请编辑规则重新选择来源和目标"}
		}
		rules, err := store.ListTelegramRelayRules(ctx)
		if err != nil {
			return err
		}
		selected := make(map[string]bool, len(rules))
		for _, rule := range rules {
			if rule.OwnerID == owner && rule.Enabled {
				selected[rule.SourceID] = true
			}
		}
		state.mu.Lock()
		state.owner = owner
		for _, entry := range saved.Peers {
			if selected[entry.ID] {
				input, err := entry.input()
				if err != nil {
					state.mu.Unlock()
					return err
				}
				channel, ok := input.(*tg.InputPeerChannel)
				if !ok {
					state.mu.Unlock()
					return ErrInput
				}
				state.channels[channel.ChannelID] = entry
			}
		}
		count := len(state.channels)
		state.mu.Unlock()
		if count != len(selected) {
			return &OperationError{Code: "selection_required", Message: "部分来源频道尚未确认，请编辑规则重新选择频道"}
		}
		c.mu.Lock()
		connection.client = client
		connection.manager = manager
		connection.state = state
		c.mu.Unlock()
		return manager.Run(ctx, relayUpdatesAPI{Client: client.API(), state: state, handle: handle}, owner, updates.AuthOptions{OnStart: func(ctx context.Context) {
			c.mu.Lock()
			if connection.closing || ctx.Err() != nil || c.relayConnection != connection {
				c.mu.Unlock()
				return
			}
			connection.connected = true
			c.mu.Unlock()
			if err := handle(ctx, owner, nil); err != nil {
				state.fail(err)
				return
			}
			c.mu.Lock()
			if !connection.closing && ctx.Err() == nil && c.relayConnection == connection {
				close(connection.ready)
			}
			c.mu.Unlock()
		}})
	}
	err = nil
	if c.runOperation != nil {
		err = c.runOperation(runCtx, operation)
	} else {
		client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{SessionStorage: encryptedSession{c.sessionStore}, Resolver: dcs.Plain(dcs.PlainOptions{Dial: netproxy.Default.Dialer("telegram_user")}), UpdateHandler: telegram.UpdateHandlerFunc(func(ctx context.Context, u tg.UpdatesClass) error {
			return manager.Handle(ctx, state.filter(u))
		})})
		err = client.Run(runCtx, func(ctx context.Context) error { return operation(ctx, client) })
	}
	if failed := state.failure(); failed != nil {
		return failed
	}
	return relayPublicError(err)
}

// 发送回执和实时推送走同一个频道同步器。短回执缺少正文和禁止转发标志，
// 只提示同步器补拉该频道的差异，不能用发送前的文本伪造一条可转发消息。
func (conn *relayConnection) handleSent(peer tg.InputPeerClass, result tg.UpdatesClass) {
	if conn == nil || conn.manager == nil || result == nil || conn.ctx.Err() != nil {
		return
	}
	if sent, ok := result.(*tg.UpdateShortSentMessage); ok {
		channel, ok := peer.(*tg.InputPeerChannel)
		if !ok {
			return
		}
		result = &tg.UpdateShort{Date: sent.Date, Update: &tg.UpdateChannelTooLong{ChannelID: channel.ChannelID}}
	}
	// 投递已经成功。同步队列阻塞或出错时由连接重启补差，不能重发卡片。
	ctx, cancel := context.WithTimeout(conn.ctx, 5*time.Second)
	defer cancel()
	if err := conn.manager.Handle(ctx, conn.state.filter(result)); err != nil && conn.ctx.Err() == nil {
		conn.state.fail(err)
	}
}

func (c *Client) RelaySend(ctx context.Context, ownerID int64, targetID string, payload RelayPayload, randomID int64) error {
	if randomID == 0 || payload.Text == "" || len(utf16.Encode([]rune(payload.Text))) > 4096 {
		return ErrInput
	}
	release, err := c.read(ctx)
	if err != nil {
		return err
	}
	defer release()
	c.mu.Lock()
	if !c.authorized || c.userID != ownerID || c.relayPeers.OwnerID != ownerID {
		c.mu.Unlock()
		return ErrLogin
	}
	var target relayPeer
	found := false
	for _, entry := range c.relayPeers.Peers {
		if entry.ID == targetID && entry.Target {
			target = entry
			found = true
			break
		}
	}
	connection, testOperation := c.relayConnection, c.runOperation
	c.mu.Unlock()
	if !found {
		return &OperationError{Code: "target_unavailable", Message: "转发目标未确认，请重新选择目标"}
	}
	if connection == nil && testOperation == nil {
		return ErrBusy
	}
	peer, err := target.input()
	if err != nil {
		return err
	}
	operation := func(ctx context.Context, client *telegram.Client) error {
		c.mu.Lock()
		valid := c.authorized && c.userID == ownerID && c.relayPeers.OwnerID == ownerID && c.relayConnection == connection
		c.mu.Unlock()
		if !valid {
			return ErrLogin
		}
		if photo := payload.Photo; photo != nil && photo.ID != 0 && len(utf16.Encode([]rune(payload.Text))) <= 1024 {
			result, err := client.API().MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{Peer: peer, Media: &tg.InputMediaPhoto{ID: &tg.InputPhoto{ID: photo.ID, AccessHash: photo.AccessHash, FileReference: photo.FileReference}}, Message: payload.Text, RandomID: randomID})
			if err == nil {
				connection.handleSent(peer, result)
				return nil
			}
			// Expired original thumbnails are optional. A rejected media send did
			// not publish a card, so text can reuse the same stable random ID.
			if !tgerr.Is(err, "FILE_REFERENCE_EXPIRED", "FILE_REFERENCE_INVALID", "PHOTO_INVALID", "CHAT_SEND_PHOTOS_FORBIDDEN", "CHAT_SEND_MEDIA_FORBIDDEN") {
				return err
			}
		}
		result, err := client.API().MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{Peer: peer, Message: payload.Text, RandomID: randomID, NoWebpage: true})
		if err == nil {
			connection.handleSent(peer, result)
		}
		return err
	}
	// A queued card must never borrow a replacement login's connection after
	// logout. Its owner, target credentials and transport snapshot stay fixed.
	if connection != nil {
		err = c.runShared(ctx, connection, operation)
	} else {
		err = testOperation(ctx, operation)
	}
	return relayPublicError(err)
}

func relayPublicError(err error) error {
	if err == nil {
		return nil
	}
	var operation *OperationError
	if errors.As(err, &operation) {
		return err
	}
	if wait, ok := tgerr.AsFloodWait(err); ok {
		retry := time.Now().Add(wait)
		return &OperationError{Code: "flood_wait", Message: "Telegram 限流，已延后重试", RetryAt: &retry}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &OperationError{Code: "timeout", Message: "Telegram 转发请求超时，将使用相同任务标识重试"}
	}
	if auth.IsUnauthorized(err) {
		return ErrLogin
	}
	if tgerr.Is(err, "CHAT_WRITE_FORBIDDEN", "USER_BANNED_IN_CHANNEL", "CHAT_ADMIN_REQUIRED", "PEER_ID_INVALID", "USER_IS_BLOCKED", "CHANNEL_PRIVATE") {
		return &OperationError{Code: "target_unavailable", Message: "Telegram 目标不可用或没有发送权限，请检查规则"}
	}
	return publicError(err)
}
