package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/service"
)

func panelSend(b *Telegram, s *telegramState, now time.Time, text string) {
	b.enqueueUpdates(context.Background(), s, []telegramUpdate{cloudUpdate(s.Offset+1, 42, "private", text)}, now)
}

func panelClick(b *Telegram, s *telegramState, now time.Time, data string) {
	id := int64(505)
	if current := s.activePanel(42); current != nil && current.MessageID > 0 {
		id = current.MessageID
	}
	cb := resourceTestCallback(1, 7, id, "")
	cb.Data = data
	b.enqueueUpdates(context.Background(), s, []telegramUpdate{{ID: s.Offset + 1, CallbackQuery: cb}}, now)
}

func panelData(t *testing.T, r *pendingReply, row, column int) string {
	t.Helper()
	keys := r.ReplyMarkup.(map[string]any)["inline_keyboard"].(keyboard)
	data := keys[row][column]["callback_data"]
	if len(data) > 64 || len(data) == 0 {
		t.Fatal("按钮数据长度无效", data)
	}
	return data
}

func TestTelegramChatModeLockRenewalRestartAndExpiry(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	now := time.Now()
	var s telegramState
	panelSend(b, &s, now, "/磁力转存")
	if len(s.ChatModes) != 1 || s.ChatModes[0].Choice.Kind != "cloud" || !s.ChatModes[0].Expires.Equal(now.Add(10*time.Minute)) {
		t.Fatal(s)
	}
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	s = readED2KSTRMBotState(t, b.StatePath)
	panelSend(b, &s, now.Add(9*time.Minute), botED2KLink)
	panelSend(b, &s, now.Add(11*time.Minute), resourceMagnetLink)
	if len(s.Queue) != 2 || s.Queue[0].Mode != "cloud" || len(s.ResourceSelections) != 0 || !s.ChatModes[0].Expires.Equal(now.Add(21*time.Minute)) {
		t.Fatal("连续发送没有续期", s)
	}
	panelSend(b, &s, now.Add(12*time.Minute), "/ed2kstrm "+botED2KLink)
	if len(s.Queue) != 3 || s.Queue[2].Mode != "ed2k_strm" || s.ChatModes[0].Choice.Kind != "cloud" || !s.ChatModes[0].Expires.Equal(now.Add(21*time.Minute)) {
		t.Fatal("单次显式用途污染锁定", s)
	}
	panelSend(b, &s, now.Add(21*time.Minute), botED2KLink)
	if len(s.ChatModes) != 0 || len(s.Queue) != 3 || len(s.ResourceSelections) != 1 {
		t.Fatal("到期未恢复普通用途选择", s)
	}
}

func TestTelegramModePickerBindsOwnerAndDirectory(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.CloudDownloadTargets = append(b.CloudDownloadTargets, resourceCloudTarget(b, "cloud-b"))
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/cloud")
	if len(s.ChatModes) != 0 {
		t.Fatal("多目录自动锁定")
	}
	data := panelData(t, s.Replies[0], 1, 0)
	b.CloudDownloadTargets[0], b.CloudDownloadTargets[1] = b.CloudDownloadTargets[1], b.CloudDownloadTargets[0]
	cb := resourceTestCallback(1, 8, 505, "")
	cb.Data = data
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{{ID: 3, CallbackQuery: cb}}, now)
	if len(s.ChatModes) != 0 {
		t.Fatal("其他发送者复用了按钮")
	}
	panelClick(b, &s, now, data)
	edit := s.Replies[len(s.Replies)-1]
	if len(s.ChatModes) != 1 || s.ChatModes[0].Choice.CloudTarget.ID != "cloud-b" || !edit.OptionalEdit || edit.EditMessageID != 505 {
		t.Fatal("目录重排导致错投", s)
	}
	panelSend(b, &s, now, botED2KLink)
	if len(s.Queue) != 1 || s.Queue[0].CloudTargetID != "cloud-b" {
		t.Fatal("未使用所选目录")
	}
	b.CloudDownloadTargets[0].TargetCID = "999"
	panelSend(b, &s, now, botED2KLink)
	panelClick(b, &s, now, data)
	if len(s.Queue) != 1 || len(s.ResourceSelections) != 0 || len(s.ChatModes) != 0 {
		t.Fatal("失效配置降级或旧按钮重新生效")
	}
	panelSend(b, &s, now, "/start")
	s.activePanel(42).MessageID = 506
	panelClick(b, &s, now, "nav:modes")
	panelClick(b, &s, now, panelData(t, s.Replies[len(s.Replies)-1], 0, 0))
	if len(s.ChatModes) != 1 {
		t.Fatal("面板未能选择模式")
	}
	panelClick(b, &s, now, panelData(t, s.Replies[len(s.Replies)-1], 0, 0))
	if len(s.ChatModes) != 0 {
		t.Fatal("退出按钮失效")
	}
}

func TestTelegramModeConflictsLimitsAndDrift(t *testing.T) {
	for _, cmd := range []string{"cloud", "ed2kstrm", "ed2kshare", "share", "transfer"} {
		t.Run(cmd, func(t *testing.T) {
			b, _ := newResourceSelectionTestBot(t)
			b.ShareTransfers = &shareResourceTransfer{}
			b.ShareTransferTargets = []TelegramTransferTarget{testShareTransferTarget("movies", "电影", "/电影", b.BotID)}
			target := service.ED2KShareBotTarget{AccountID: "primary", OutputDir: "ed2k"}
			b.ED2KShareTarget = func() (service.ED2KShareBotTarget, error) { return target, nil }
			b.ED2KShare = ed2kShareSubmitterFunc(func(context.Context, service.ED2KShareInput) (service.ED2KShareTask, error) {
				t.Fatal("不应直接提交")
				return service.ED2KShareTask{}, nil
			})
			now := time.Now()
			var s telegramState
			panelSend(b, &s, now, "/"+cmd)
			if len(s.ChatModes) != 1 {
				t.Fatal("未能锁定", s)
			}
			const share = "https://115.com/s/share"
			valid, bad := botED2KLink, share
			if cmd == "share" || cmd == "transfer" {
				valid, bad = share, botED2KLink
			}
			panelSend(b, &s, now, bad)
			if cmd != "cloud" {
				panelSend(b, &s, now, resourceMagnetLink)
			}
			if len(s.Queue) != 0 || len(s.ResourceSelections) != 0 || len(s.ChatModes) != 1 || panelData(t, s.Replies[1], 0, 0) != s.ChatModes[0].clearData() {
				t.Fatal("冲突资源被提交或降级", s)
			}
			if cmd == "ed2kshare" || cmd == "cloud" {
				for _, tc := range []struct {
					n   int
					doc bool
				}{{101, false}, {1001, true}, {101, true}} {
					if cmd == "cloud" && tc.n == 101 && tc.doc {
						continue
					}
					r := telegramResources{CloudLinks: make([]string, tc.n)}
					b.enqueueResourceInput(context.Background(), &s, cloudUpdate(50, 42, "private", ""), r, tc.doc, now)
					if len(s.Queue) > 0 {
						t.Fatal("锁定绕过数量上限", tc)
					}
				}
			}
			panelSend(b, &s, now, valid)
			if len(s.Queue) != 1 {
				t.Fatal("兼容资源未入队", s)
			}
			switch cmd {
			case "cloud":
				b.CloudDownloadTargets[0].AccountID = "other"
			case "share":
				changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.Generation.OutputDir = "other" })
			case "transfer":
				b.ShareTransferTargets[0].AssignedBotID = "other"
			case "ed2kstrm":
				b.ED2KSTRMTargets = nil
			case "ed2kshare":
				target.SettingsDigest = "new"
			}
			panelSend(b, &s, now, valid)
			if len(s.Queue) != 1 || len(s.ChatModes) != 0 || len(s.ResourceSelections) != 0 || !strings.Contains(s.Replies[len(s.Replies)-1].Text, "已退出") {
				t.Fatal("配置变化后未安全退出", s)
			}
		})
	}
}

func TestTelegramModeTXTBoundAtReceipt(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			fmt.Fprint(w, `{"ok":true,"result":{"file_path":"documents/list.txt"}}`)
			return
		}
		fmt.Fprint(w, botED2KLink)
	}))
	defer srv.Close()
	b.BaseURL, b.HTTP = srv.URL, srv.Client()
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/cloud")
	for _, change := range []bool{false, true} {
		u := cloudUpdate(s.Offset+1, 42, "private", "")
		u.Message.Document = &telegramTextDocument{FileID: "file-id", FileName: "list.txt"}
		b.enqueueUpdates(context.Background(), &s, []telegramUpdate{u}, now)
		if change {
			panelSend(b, &s, now, "/ed2kstrm")
		}
		if !b.processReadyTextDocument(context.Background(), &s, now) || len(s.Queue) != 1 || !s.Queue[0].TextDocument || s.Queue[0].Mode != "cloud" || len(s.ResourceSelections) != 0 {
			t.Fatal("延迟附件未按原锁定安全处理", s)
		}
	}
}

func TestTelegramShareCommandsAndCancelOnlyCurrentChat(t *testing.T) {
	b, _, _ := newShareResourceTestBot(t)
	var s telegramState
	now := time.Now()
	const link = "https://115.com/s/movie"
	panelSend(b, &s, now, link)
	s.ResourceSelections[0].PromptMessageID = 201
	panelSend(b, &s, now, link)
	s.ResourceSelections = append(s.ResourceSelections, &pendingResourceSelection{ChatID: 43, Expires: now.Add(time.Minute)})
	panelSend(b, &s, now, "/transfer")
	panelSend(b, &s, now, "/share "+link)
	panelSend(b, &s, now, "/transfer "+link)
	if len(s.Queue) != 2 || s.Queue[0].Mode != "direct" || s.Queue[1].Mode != "share_transfer" || s.ChatModes[0].Choice.Kind != "share_transfer" {
		t.Fatal("单次分享指令未过滤候选", s)
	}
	panelSend(b, &s, now, "/cancel")
	if len(s.ChatModes) != 0 || len(s.ResourceSelections) != 1 || s.ResourceSelections[0].ChatID != 43 || len(s.Queue) != 2 {
		t.Fatal("取消范围错误", s)
	}
	edit := s.Replies[len(s.Replies)-2]
	if !edit.OptionalEdit || edit.EditMessageID != 201 || !strings.Contains(s.Replies[len(s.Replies)-1].Text, "2 条") {
		t.Fatal("旧键盘未清理")
	}
}

func TestTelegramModeBoundAndRedactedSnapshot(t *testing.T) {
	b, _, _ := newShareResourceTestBot(t)
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "a123" })
	var s telegramState
	now := time.Now()
	for id := int64(1); id <= 51; id++ {
		b.AllowedChats[id] = true
		b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(id, id, "private", "/share")}, now)
	}
	data, _ := json.Marshal(s.ChatModes)
	if len(s.ChatModes) != 50 || s.ChatModes[0].ChatID != 2 || strings.Contains(string(data), "a123") || strings.Contains(string(data), b.Token) || strings.Contains(string(data), "http://") {
		t.Fatal("锁定上限或脱敏失败")
	}
}

func TestTelegramStaleModePanelsBlockNextResource(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	now := time.Now()
	var s telegramState
	old := b.CloudDownloadTargets[0].Name
	panelSend(b, &s, now, "/cloud")
	b.CloudDownloadTargets = nil
	for _, cmd := range []string{"/start", "/status"} {
		panelSend(b, &s, now, cmd)
		reply := s.Replies[len(s.Replies)-1]
		if len(s.ChatModes) != 1 || strings.Contains(reply.Text, old) || !strings.Contains(reply.Text, "<code>原锁定已失效</code>") {
			t.Fatal("失效锁被提前清除或展示了旧目录")
		}
		keys, _ := json.Marshal(reply.ReplyMarkup)
		if !strings.Contains(string(keys), s.ChatModes[0].clearData()) {
			t.Fatal("无法退出失效模式")
		}
	}
	panelSend(b, &s, now, botED2KLink)
	if len(s.ChatModes)+len(s.Queue)+len(s.ResourceSelections) != 0 || !strings.Contains(s.Replies[len(s.Replies)-1].Text, "未提交") {
		t.Fatal("旧模式资源静默降级")
	}
	panelSend(b, &s, now, botED2KLink)
	if len(s.Queue) != 1 || s.Queue[0].Mode != "ed2k_strm" {
		t.Fatal("清锁后未恢复正常接收")
	}
}

func TestTelegramClearOnlyCurrentModeGeneration(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	now := time.Now()
	var s telegramState
	var exits []string
	for _, cmd := range []string{"/cloud", "/ed2kstrm", "/ed2kstrm"} {
		panelSend(b, &s, now, cmd)
		exits = append(exits, panelData(t, s.Replies[len(s.Replies)-1], 0, 0))
	}
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	s = readED2KSTRMBotState(t, b.StatePath)
	for _, data := range []string{"mode:clear", exits[0], exits[1]} {
		panelClick(b, &s, now, data)
		if len(s.ChatModes) != 1 || s.ChatModes[0].clearData() != exits[2] || !strings.Contains(s.CallbackAnswers[len(s.CallbackAnswers)-1].Text, "已过期") {
			t.Fatal("过期按钮误清后续锁")
		}
	}
	cb := resourceTestCallback(1, 99, 505, "")
	cb.Data = exits[2]
	b.enqueueResourceCallback(context.Background(), &s, cb, now)
	if len(s.ChatModes) != 1 {
		t.Fatal("其他用户误清当前锁")
	}
	panelClick(b, &s, now, exits[2])
	if len(s.ChatModes) != 0 {
		t.Fatal("当前代次退出失败")
	}
}

func TestTelegramRestartDiscardsOnlyStaleNavigation(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/cloud")
	panelSend(b, &s, now, "/start")
	s.Pending, s.Replies = s.Replies[0], s.Replies[1:]
	s.Replies = append(s.Replies, &pendingReply{ChatID: 42, Text: "业务结果"})
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	b.CloudDownloadTargets = nil
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var sent []string
	server := httptest.NewServer(withCommandMenus(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			cancel()
			return
		}
		var data struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
		}
		sent = append(sent, data.Text)
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	b.BaseURL = server.URL
	err := b.Run(ctx)
	server.Close()
	if err != nil || len(sent) != 1 || sent[0] != "业务结果" || len(readED2KSTRMBotState(t, b.StatePath).ChatModes) != 1 {
		t.Fatalf("重启后重发了旧面板或丢失业务回复、锁定保护：%v %v", err, sent)
	}
}

func TestTelegramPanelIdleExpiryAndResourceCleanup(t *testing.T) {
	now := time.Now()
	for _, cmd := range []string{"/start", "/follows", "/cloud"} {
		for _, trigger := range []string{"到期", "链接", "清单", "取消", "新命令", "关闭"} {
			t.Run(cmd+"/"+trigger, func(t *testing.T) {
				b, _ := newResourceSelectionTestBot(t)
				b.FollowQuery = func(context.Context) (string, error) { return "追更正常", nil }
				var s telegramState
				panelSend(b, &s, now, cmd)
				p := s.activePanel(42)
				if p == nil || p.CommandMessageID != 101 || len(s.PanelCleanups) != 0 || p.MessageID != 0 || p.UpdateID != s.Replies[0].UpdateID || p.KeepText != (cmd != "/start") || !p.Expires.Equal(now.Add(10*time.Minute)) {
					t.Fatal("面板归属或期限错误")
				}
				if cmd == "/cloud" && (panelData(t, s.Replies[0], 0, 0) != s.ChatModes[0].clearData() || panelData(t, s.Replies[0], 0, 1) != "nav:close") {
					t.Fatal("锁定确认按钮错误")
				}
				if cmd == "/follows" && (panelData(t, s.Replies[0], 0, 0) != "nav:follows" || panelData(t, s.Replies[0], 0, 1) != "nav:home" || panelData(t, s.Replies[0], 0, 2) != "nav:close") {
					t.Fatal("查询底行错误")
				}
				p.MessageID = 505
				s.Replies = nil
				switch trigger {
				case "到期":
					b.enqueueUpdates(context.Background(), &s, nil, now.Add(10*time.Minute))
				case "链接":
					panelSend(b, &s, now, botED2KLink)
				case "清单":
					u := cloudUpdate(s.Offset+1, 42, "private", "")
					u.Message.Document = &telegramTextDocument{FileName: "list.txt", FileID: "abc"}
					b.enqueueUpdates(context.Background(), &s, []telegramUpdate{u}, now)
				case "取消":
					panelSend(b, &s, now, "/cancel")
				case "新命令":
					panelSend(b, &s, now, "/help")
				case "关闭":
					panelClick(b, &s, now, "nav:close")
					if len(s.CallbackAnswers) != 1 || s.CallbackAnswers[0].Text != "已关闭" || cmd == "/cloud" && len(s.ChatModes) != 1 {
						t.Fatal("关闭未应答或误清锁")
					}
				}
				keep := cmd != "/start" && trigger != "关闭"
				want := []panelCleanup{{ChatID: 42, MessageID: 505, KeepText: keep}}
				if !keep {
					want = append(want, panelCleanup{ChatID: 42, MessageID: 101, UserMessage: true})
				}
				if !slices.Equal(s.PanelCleanups, want) {
					t.Fatal("面板清理方式有误", s.PanelCleanups)
				}
				if trigger == "新命令" {
					if len(s.ActivePanels) != 1 || s.ActivePanels[0].MessageID != 0 {
						t.Fatal("未替换为新面板")
					}
				} else if len(s.ActivePanels) != 0 {
					t.Fatal("旧面板仍活跃")
				}
			})
		}
	}
}

func TestTelegramPanelEditsRefreshViewAndBounds(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.FollowQuery = func(context.Context) (string, error) { return "进度", nil }
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/start")
	s.ActivePanels[0].MessageID = 505
	panelClick(b, &s, now.Add(8*time.Minute), "nav:follows")
	b.prunePanels(&s, now.Add(10*time.Minute))
	if len(s.ActivePanels) != 1 || s.ActivePanels[0].CommandMessageID != 101 || !s.ActivePanels[0].KeepText || !s.ActivePanels[0].Expires.Equal(now.Add(18*time.Minute)) {
		t.Fatal("查询未续期")
	}
	panelClick(b, &s, now.Add(12*time.Minute), "nav:home")
	if s.ActivePanels[0].CommandMessageID != 101 || s.ActivePanels[0].KeepText || len(s.PanelCleanups) != 0 {
		t.Fatal("原地编辑错误清理或沿用旧视图")
	}
	for i := int64(100); i < 260; i++ {
		b.AllowedChats[i] = true
		b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(i, i, "private", "/help")}, now.Add(13*time.Minute))
		s.activePanel(i).MessageID = i + 1000
	}
	if len(s.ActivePanels) != 50 || len(s.PanelCleanups) != 100 || s.activePanel(42) != nil {
		t.Fatal("面板或清理队列无界")
	}
}

func TestTelegramCloseIgnoresLateClicksAndLeavesNewerPanel(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/start")
	s.activePanel(42).MessageID = 505
	panelClick(b, &s, now, "nav:close")
	panelClick(b, &s, now, "nav:home")
	if len(s.ActivePanels) != 0 || len(s.PanelCleanups) != 2 || len(s.Replies) != 1 || !strings.Contains(s.CallbackAnswers[1].Text, "过期") {
		t.Fatal("关闭后迟到点击复活旧面板")
	}
	panelSend(b, &s, now, "/help")
	s.activePanel(42).MessageID = 506
	cb := resourceTestCallback(1, 7, 505, "")
	cb.Data = "nav:close"
	b.enqueueResourceCallback(context.Background(), &s, cb, now)
	if len(s.ActivePanels) != 1 || s.activePanel(42).MessageID != 506 || len(s.PanelCleanups) != 2 || s.PanelCleanups[1].MessageID != 101 {
		t.Fatal("旧卡片关闭误删新面板")
	}
}

func TestTelegramRepeatedStartCleansOnlyPreviousCommands(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.BotUsername = "CinemaBot"
	now := time.Now()
	var s telegramState
	start := cloudUpdate(1, 42, "private", "/start@CinemaBot")
	start.Message.Entities = []telegramEntity{{Type: "bot_command", Offset: 0, Length: 16}}
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{start}, now)
	if s.activePanel(42).CommandMessageID != 101 || len(s.PanelCleanups) != 0 {
		t.Fatal("纯指令未保留到卡片关闭")
	}
	s.activePanel(42).MessageID = 701
	s.Replies = nil
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	s = readED2KSTRMBotState(t, b.StatePath)
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{
		cloudUpdate(2, 42, "private", "/start"), cloudUpdate(3, 42, "private", "/start"), cloudUpdate(4, 42, "private", "/start"),
	}, now.Add(time.Minute))
	want := []panelCleanup{{ChatID: 42, MessageID: 701}, {ChatID: 42, MessageID: 101, UserMessage: true}, {ChatID: 42, MessageID: 102, UserMessage: true}, {ChatID: 42, MessageID: 103, UserMessage: true}}
	if len(s.ActivePanels) != 1 || s.activePanel(42).CommandMessageID != 104 || !slices.Equal(s.PanelCleanups, want) {
		t.Fatalf("连发时未仅清理被取代的卡片和纯指令：%+v", s.PanelCleanups)
	}
	if err := b.save(s); err != nil {
		t.Fatal(err)
	}
	s = readED2KSTRMBotState(t, b.StatePath)
	if !slices.Equal(s.PanelCleanups, want) {
		t.Fatal("重启后丢失清理任务类型")
	}
}

func TestTelegramPanelNeverDeletesResourceOrGroupMessages(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.AllowedChats[-10] = true
	b.BotUsername = "CinemaBot"
	now := time.Now()
	tests := []struct{ name, text string }{
		{"分享", "/share https://115.com/s/source"},
		{"磁力", "/cloud " + resourceMagnetLink},
		{"文件", "/ed2kstrm " + botED2KLink},
		{"隐藏链接", "/start"},
		{"清单", ""},
		{"混合说明", "/start 备注"},
		{"指令参数", "/start payload"},
		{"未知指令", "/unknown"},
		{"图注", ""},
		{"群聊", "/start@CinemaBot"},
		{"冲突链接", "https://115.com/s/source"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var s telegramState
			u := cloudUpdate(20, 42, "private", tc.text)
			switch tc.name {
			case "隐藏链接":
				u.Message.Entities = []telegramEntity{{Type: "text_link", Offset: 0, Length: 6, URL: "https://115.com/s/hidden"}}
			case "清单":
				u.Message.Caption = "/cloud"
				u.Message.Document = &telegramTextDocument{FileName: "links.txt", FileID: "txt"}
			case "图注":
				u.Message.Caption = "/start"
			case "群聊":
				u.Message.Chat.Type, u.Message.Chat.ID = "supergroup", -10
			case "冲突链接":
				panelSend(b, &s, now, "/cloud")
				s.activePanel(42).MessageID = 701
			}
			b.enqueueUpdates(context.Background(), &s, []telegramUpdate{u}, now)
			if p := s.activePanel(u.Message.Chat.ID); p != nil {
				if p.CommandMessageID != 0 {
					t.Fatal("业务或群聊消息登记为可删指令")
				}
				p.MessageID = 702
				panelClick(b, &s, now, "nav:close")
			}
			for _, task := range s.PanelCleanups {
				if task.UserMessage || task.ChatID <= 0 || task.MessageID == u.Message.ID {
					t.Fatal("误清理了业务或群聊消息", task)
				}
			}
		})
	}
}

func TestTelegramPanelLegacyStateAndEditedQueryClose(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.FollowQuery = func(context.Context) (string, error) { return "追更状态", nil }
	now := time.Now()
	var s telegramState
	if err := json.Unmarshal([]byte(`{"activePanels":[{"chatID":42,"messageID":600,"expires":"2099-01-01T00:00:00Z"}],"panelCleanups":[{"chatID":42,"messageID":599,"keepText":true}]}`), &s); err != nil {
		t.Fatal(err)
	}
	panelClick(b, &s, now, "nav:close")
	if !slices.Equal(s.PanelCleanups, []panelCleanup{{ChatID: 42, MessageID: 599, KeepText: true}, {ChatID: 42, MessageID: 600}}) {
		t.Fatal("旧版记录误推断了用户指令")
	}
	s = telegramState{}
	panelSend(b, &s, now, "/start")
	s.activePanel(42).MessageID = 705
	panelClick(b, &s, now, "nav:follows")
	panelClick(b, &s, now, "nav:close")
	if !slices.Equal(s.PanelCleanups, []panelCleanup{{ChatID: 42, MessageID: 705}, {ChatID: 42, MessageID: 101, UserMessage: true}}) {
		t.Fatal("主动关闭查询未使用原始指令归属")
	}
}
