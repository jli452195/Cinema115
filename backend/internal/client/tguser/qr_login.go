package tguser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"strm115/backend/internal/netproxy"
)

type QRLoginView struct {
	ID        string `json:"qrId"`
	Status    string `json:"status"`
	URL       string `json:"url,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Error     string `json:"error,omitempty"`
	Account   View   `json:"account"`
}

func (c *Client) StartQRLogin(ctx context.Context) (QRLoginView, error) {
	c.qrStartMu.Lock()
	defer c.qrStartMu.Unlock()
	c.stopQRLogin()
	release, err := c.exclusive(ctx)
	if err != nil {
		return QRLoginView{}, err
	}
	c.mu.Lock()
	cfg := c.config
	c.mu.Unlock()
	if cfg.APIID < 1 || cfg.APIHash == "" {
		release()
		return QRLoginView{}, ErrConfig
	}
	if c.sessionStore.Value() != "" {
		if err := c.run(ctx, c.status); err != nil {
			release()
			return QRLoginView{}, publicError(err)
		}
	}
	if c.View().Authorized {
		release()
		return QRLoginView{}, errors.New("当前已有登录账号，请先退出再更换账号")
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		release()
		return QRLoginView{}, errors.New("无法生成扫码登录编号")
	}
	qrID := hex.EncodeToString(idBytes)
	qrCtx, cancelTimeout := context.WithTimeout(c.workerContext, 5*time.Minute)
	qrCtx, cancel := context.WithCancel(qrCtx)
	cancelTimeoutBase := cancelTimeout
	c.mu.Lock()
	c.qrID, c.qrStatus, c.qrURL, c.qrExpires, c.qrError = qrID, "pending", "", 0, ""
	c.qrCancel = func() { cancel(); cancelTimeoutBase() }
	c.qrDone = make(chan struct{})
	done := c.qrDone
	runner := c.qrRunner
	c.mu.Unlock()
	firstShow := make(chan struct{}, 1)
	show := func(url string, expires time.Time) {
		c.mu.Lock()
		if c.qrID == qrID && c.qrStatus == "pending" {
			c.qrURL, c.qrExpires = url, expires.UnixMilli()
		}
		c.mu.Unlock()
		select {
		case firstShow <- struct{}{}:
		default:
		}
	}
	go func() {
		defer close(done)
		defer release()
		defer cancel()
		defer cancelTimeoutBase()
		var runErr error
		if runner != nil {
			runErr = runner(qrCtx, cfg, show)
		} else {
			runErr = c.runQRClient(qrCtx, cfg, show)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.qrID != qrID || c.qrStatus != "pending" {
			return
		}
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			c.qrStatus = "cancelled"
			return
		}
		if errors.Is(runErr, errQRPasswordNeeded) {
			c.qrStatus = "password"
			return
		}
		if runErr == nil {
			c.qrStatus = "authorized"
			c.qrURL, c.qrExpires = "", 0
			return
		}
		if runErr != nil {
			c.qrStatus = "failed"
			c.qrError = publicError(runErr).Error()
		}
	}()
	select {
	case <-firstShow:
		return c.QRLoginStatus(qrID), nil
	case <-done:
		return c.QRLoginStatus(qrID), nil
	case <-ctx.Done():
		cancel()
		<-done
		return QRLoginView{}, ctx.Err()
	}
}

func (c *Client) runQRClient(ctx context.Context, cfg Config, show func(string, time.Time)) error {
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		SessionStorage: encryptedSession{c.sessionStore},
		UpdateHandler:  dispatcher,
		Resolver:       dcs.Plain(dcs.PlainOptions{Dial: netproxy.Default.Dialer("telegram_user")}),
	})
	return client.Run(ctx, func(ctx context.Context) error {
		_, err := qrlogin.NewQR(client.API(), cfg.APIID, cfg.APIHash, qrlogin.Options{Migrate: client.MigrateTo}).Auth(ctx, loggedIn, func(_ context.Context, token qrlogin.Token) error {
			show(token.URL(), token.Expires())
			return nil
		})
		if errors.Is(err, auth.ErrPasswordAuthNeeded) || tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
			hint := passwordHint(ctx, client)
			c.mu.Lock()
			c.phone, c.codeHash = "", ""
			c.codeLength, c.codeDelivery, c.resendAt = 0, "", time.Time{}
			c.passwordNeeded, c.passwordHint = true, hint
			c.expires = time.Now().Add(10 * time.Minute)
			c.mu.Unlock()
			return errQRPasswordNeeded
		}
		if err != nil {
			return err
		}
		return c.status(ctx, client)
	})
}

var errQRPasswordNeeded = errors.New("需要二步验证")

func (c *Client) QRLoginStatus(qrID string) QRLoginView {
	c.mu.Lock()
	view := QRLoginView{ID: qrID, Status: "cancelled", Account: c.viewLocked()}
	if qrID != "" && qrID == c.qrID {
		view.Status, view.URL, view.ExpiresAt, view.Error = c.qrStatus, c.qrURL, c.qrExpires, c.qrError
	}
	c.mu.Unlock()
	return view
}

func (c *Client) CancelQRLogin(qrID string) {
	c.mu.Lock()
	if c.qrID != "" && (qrID == "" || qrID == c.qrID) && c.qrCancel != nil && c.qrStatus == "pending" {
		cancel, done := c.qrCancel, c.qrDone
		c.qrStatus, c.qrURL, c.qrExpires = "cancelled", "", 0
		c.qrCancel = nil
		c.mu.Unlock()
		cancel()
		<-done
		return
	}
	c.mu.Unlock()
}

func (c *Client) stopQRLogin() { c.CancelQRLogin("") }
