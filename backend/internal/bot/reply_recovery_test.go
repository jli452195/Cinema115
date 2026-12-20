package bot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"strm115/backend/internal/service"
)

type recoveredMessage struct {
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
	Preview   struct {
		Disabled bool   `json:"is_disabled"`
		URL      string `json:"url"`
	} `json:"link_preview_options"`
	Markup struct {
		Rows keyboard `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

// 使用本地传输检查实际发出的请求，必须处理完待发回复并重新进入轮询。
func runRecoveredMessages(t *testing.T, b *Telegram) []recoveredMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var sent []recoveredMessage
	polled := false
	b.HTTP = &http.Client{Transport: resourceRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		body := `{"ok":true,"result":true}`
		switch {
		case isMenuRequest(r):
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			polled = true
			cancel()
			body = `{"ok":true,"result":[]}`
		case strings.HasSuffix(r.URL.Path, "/sendMessage"), strings.HasSuffix(r.URL.Path, "/editMessageText"):
			var message recoveredMessage
			if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
				t.Fatal(err)
			}
			if message.ParseMode == "" && (len(message.Text) > 4096 || utf8.RuneCountInString(message.Text) > 4096 || !utf8.ValidString(message.Text)) {
				t.Fatal("发送了会被 Telegram 拒绝的超长普通文本")
			}
			sent = append(sent, message)
			body = `{"ok":true,"result":{"message_id":900}}`
		default:
			t.Fatal("恢复待发回复时发起了额外请求")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := b.Run(ctx); err != nil || !polled {
		t.Fatalf("回复未能恢复轮询：%v", err)
	}
	return sent
}

func TestTelegramLongPendingAndFreshED2KReply(t *testing.T) {
	b := newED2KSTRMTestBot(t)
	long := strings.Repeat("超长目录𠮷/", 500)
	html := "<b>" + strings.Repeat("目录", 900) + "</b>"
	state := telegramState{Pending: &pendingReply{ChatID: 42, Text: long}, Replies: []*pendingReply{{ChatID: 42, Text: strings.Repeat("a", 5000), EditMessageID: 9}, {ChatID: 42, Text: html, ParseMode: "HTML"}}}
	b.ED2KSTRMTargets[0].OutputDir = long
	panelSend(b, &state, time.Now(), "/ed2kstrm "+botED2KLink)
	if err := b.save(state); err != nil {
		t.Fatal(err)
	}
	sent := runRecoveredMessages(t, b)
	if len(sent) != 4 || sent[0].Text != shortReply(long, 4096) || sent[1].Text != strings.Repeat("a", 4093)+"…" || sent[2].Text != html || sent[2].ParseMode != "HTML" || !strings.HasPrefix(sent[3].Text, "ED2K STRM 输出任务已接收") || !strings.HasSuffix(sent[3].Text, "…") {
		t.Fatal("重启回复或新建任务的截断规则有误，或破坏了富文本")
	}
	if s := readED2KSTRMBotState(t, b.StatePath); s.Pending != nil || len(s.Replies) != 0 || s.Batch != nil {
		t.Fatal("回复队列没有清空")
	}
}

func TestTelegramRestartKeepsCurrentLockConfirmation(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		b, _ := newResourceSelectionTestBot(t)
		var s telegramState
		now := time.Now().Add(-2 * time.Minute)
		panelSend(b, &s, now, "/ed2kstrm")
		panelSend(b, &s, now, "/cloud")
		panelSend(b, &s, now, "/start")
		lock := s.ChatModes[0]
		if legacy {
			s.Replies[1].ModeGeneration = 0
			s.Replies[1].ParseMode = ""
			s.Replies[1].Text = "已锁定模式：过时内容"
			s.Pending, s.Replies = s.Replies[1], s.Replies[2:]
		} else {
			s.Pending, s.Replies = s.Replies[0], s.Replies[1:]
		}
		if err := b.save(s); err != nil {
			t.Fatal(err)
		}
		sent := runRecoveredMessages(t, b)
		if len(sent) != 1 || sent[0].ParseMode != "HTML" || !strings.Contains(sent[0].Text, "<code>8 分钟</code>") || !strings.Contains(sent[0].Text, b.CloudDownloadTargets[0].Name) || strings.Contains(sent[0].Text, "过时内容") || sent[0].Markup.Rows[0][0]["callback_data"] != lock.clearData() {
			t.Fatal("未按当前有效代次恢复锁定确认")
		}
		saved := readED2KSTRMBotState(t, b.StatePath)
		if len(saved.ChatModes) != 1 || saved.ChatModes[0].Generation != lock.Generation || !saved.ChatModes[0].Expires.Equal(lock.Expires) {
			t.Fatal("恢复确认意外续期或重锁")
		}
	}
}

func TestTelegramUnrecoverableResultNeverSendsPlaceholder(t *testing.T) {
	for _, cause := range []string{"配置变更", "摘要错误", "旧记录缺摘要"} {
		t.Run(cause, func(t *testing.T) {
			b := newBatchTestBot(t, &fixedShareGenerator{})
			changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "Z9Qk" })
			var state telegramState
			panelSend(b, &state, time.Now(), "https://115.com/s/source")
			if !b.startReadyBatch(&state, time.Now()) {
				t.Fatal("未启动批次")
			}
			if err := b.processBatchLink(context.Background(), &state); err != nil {
				t.Fatal(err)
			}
			saved := readRedactedState(t, b)
			if saved.ShareReplyDigest == "" || !strings.Contains(saved.Pending.Text, "password=****") || saved.Pending.PreviewURL != "" {
				t.Fatal("待发结果未脱敏")
			}
			switch cause {
			case "配置变更":
				changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "W7Xj" })
			case "摘要错误":
				saved.ShareReplyDigest = "h1:invalid"
			default:
				saved.ShareReplyDigest = ""
			}
			if err := b.save(saved); err != nil {
				t.Fatal(err)
			}
			sent := runRecoveredMessages(t, b)
			if len(sent) != 1 || sent[0].Preview.URL != "" || !sent[0].Preview.Disabled || strings.Contains(sent[0].Text, "password=") || !strings.Contains(sent[0].Text, "管理页核对原任务链接与提取码") {
				t.Fatal("恢复失败后未清理失效链接或预览")
			}
		})
	}
}

func TestTelegramPanelCleanupDoesNotHoldPolling(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.Logs = &service.GenerationLogs{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	helpSent, cleared, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	answered := make(chan struct{})
	var polls, sent, answers, deletes, edits int
	b.HTTP = &http.Client{Transport: resourceRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		status := http.StatusOK
		body := `{"ok":true,"result":true}`
		var args struct {
			MessageID int64  `json:"message_id"`
			ChatID    int64  `json:"chat_id"`
			Text      string `json:"text"`
			Reference any    `json:"reply_parameters"`
			Markup    struct {
				Rows keyboard `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			t.Error(err)
		}
		switch {
		case isMenuRequest(r):
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			polls++
			switch polls {
			case 1, 2, 3:
				u := cloudUpdate(int64(polls), 42, "private", "/start")
				if polls == 2 {
					u.Message.Text = "/help"
				}
				if polls == 3 {
					select {
					case <-cleared:
					case <-ctx.Done():
						t.Error("删除失败后未及时降级")
					}
					cb := resourceTestCallback(1, 7, 902, "")
					cb.Data = "nav:close"
					u = telegramUpdate{ID: 3, CallbackQuery: cb}
				}
				data, _ := json.Marshal([]telegramUpdate{u})
				body = `{"ok":true,"result":` + string(data) + "}"
			case 4:
				select {
				case <-closed:
				case <-ctx.Done():
					t.Error("关闭未执行")
				}
				cancel()
				body = `{"ok":true,"result":[]}`
			default:
				t.Error("重复轮询")
				cancel()
			}
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			sent++
			if args.Reference != nil || args.ChatID != 42 {
				t.Error("菜单引用了原消息或发往错误聊天")
			}
			if sent == 1 {
				body = `{"ok":true,"result":{"message_id":901}}`
			} else if sent == 2 {
				body = `{"ok":true,"result":{"message_id":902}}`
				close(helpSent)
			} else {
				t.Error("关闭额外产生新消息")
			}
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			deletes++
			if args.ChatID != 42 {
				t.Error("清理聊天错误")
			}
			if args.MessageID == 901 && deletes == 1 {
				select {
				case <-helpSent:
				case <-r.Context().Done():
					t.Error("清理阻塞了新回复")
				}
				status = http.StatusBadRequest
				body = `{"ok":false,"description":"message can't be deleted after 48 hours"}`
			} else if args.MessageID == 101 && deletes == 2 {
				// 用户指令超时不可删时不能阻塞关闭回调，也不能尝试编辑用户消息。
				select {
				case <-answered:
				case <-r.Context().Done():
					t.Error("删除用户指令阻塞了回调")
				}
				status = http.StatusBadRequest
				body = `{"ok":false,"description":"message can't be deleted after 48 hours"}`
			} else if args.MessageID == 902 && deletes == 3 {
				// 等待对应指令也处理完再停止轮询。
			} else if args.MessageID == 102 && deletes == 4 {
				close(closed)
			} else {
				t.Error("删除错误消息或重复尝试")
			}
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			edits++
			if args.MessageID != 901 || args.ChatID != 42 || args.Markup.Rows == nil || len(args.Markup.Rows) != 0 {
				t.Error("降级未清空旧消息键盘")
			}
			if edits == 1 {
				close(cleared)
			}
			status = http.StatusBadRequest
			body = `{"ok":false,"description":"message not found"}`
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			answers++
			if answers == 1 {
				close(answered)
			}
			if args.Text != "已关闭" {
				t.Error("关闭应答错误")
			}
		default:
			t.Error("额外请求")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := b.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if polls != 4 || sent != 2 || answers != 1 || deletes != 4 || edits != 1 {
		t.Fatalf("轮询或清理次数错误 %d %d %d %d %d", polls, sent, answers, deletes, edits)
	}
	s := readED2KSTRMBotState(t, b.StatePath)
	if len(s.ActivePanels)+len(s.PanelCleanups) != 0 || s.Pending != nil {
		t.Fatal("关闭后的面板仍持久化")
	}
}

func TestTelegramIdlePanelCleanupOnRestart(t *testing.T) {
	b := newBatchTestBot(t, nil)
	b.AllowedChats[43] = true
	now := time.Now()
	s := telegramState{ActivePanels: []*activePanel{
		{ChatID: 42, MessageID: 201, Expires: now.Add(-time.Minute)},
		{ChatID: 43, MessageID: 202, KeepText: true, Expires: now.Add(-time.Minute)},
		{ChatID: 44, MessageID: 203, Expires: now.Add(-time.Minute)},
	}, PanelCleanups: []panelCleanup{{ChatID: 44, MessageID: 204}}}
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cleaned := make(chan string, 4)
	b.HTTP = &http.Client{Transport: resourceRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		body := `{"ok":true,"result":true}`
		switch {
		case isMenuRequest(r):
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			for i := 0; i < 2; i++ {
				select {
				case <-cleaned:
				case <-ctx.Done():
					t.Error("未清理过期卡片")
				}
			}
			cancel()
			body = `{"ok":true,"result":[]}`
		default:
			var arg struct {
				ChatID    int64 `json:"chat_id"`
				MessageID int64 `json:"message_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&arg); err != nil {
				t.Error(err)
			}
			if !(arg.ChatID == 42 && arg.MessageID == 201 && strings.HasSuffix(r.URL.Path, "/deleteMessage") || arg.ChatID == 43 && arg.MessageID == 202 && strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup")) {
				t.Error("过期清理方式错误或越过白名单")
			}
			cleaned <- r.URL.Path
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := b.Run(ctx); err != nil {
		t.Fatal(err)
	}
	saved := readED2KSTRMBotState(t, b.StatePath)
	if len(cleaned) != 0 || len(saved.ActivePanels)+len(saved.PanelCleanups) != 0 {
		t.Fatal("面板回收次数或持久状态错误")
	}
}
