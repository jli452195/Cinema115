package bot

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

// 按严格的 XML 子集检查标签配对及实体完整性，防止截断后 Telegram 拒收。
func checkPanelHTML(t *testing.T, r *pendingReply) {
	t.Helper()
	input := r.request()
	if r.ParseMode != "HTML" || input["parse_mode"] != "HTML" || input["text"] != r.Text || r.limitPlainText() {
		t.Fatal("面板出站格式被改写")
	}
	if !utf8.ValidString(r.Text) || len(r.Text) > 3600 || utf8.RuneCountInString(r.Text) > 3500 {
		t.Fatal("面板超限或包含无效字符", len(r.Text))
	}
	decoder := xml.NewDecoder(strings.NewReader("<root>" + r.Text + "</root>"))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal("面板标签或实体被截断", err)
		}
		if start, ok := token.(xml.StartElement); ok {
			switch start.Name.Local {
			case "root", "b", "code", "blockquote":
			default:
				t.Fatal("面板含意外标签", start.Name)
			}
			if len(start.Attr) != 0 {
				t.Fatal("面板含意外标签属性")
			}
		}
	}
}

func TestTelegramPanelHTMLAndEscaping(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	const special = `<script>&"'>`
	b.BotName = "机器人" + special
	b.CloudDownloadTargets[0].Name = "目录" + special
	b.NotificationChatID = "42"
	b.FollowQuery = func(context.Context) (string, error) {
		return followSummary(map[string]int{"processing": 5}, []storage.FollowAttention{{Title: "剧集" + special, Status: "processing", Kind: "tv", Aired: 4}}), nil
	}
	b.AnimeQuery = func(context.Context) (string, error) {
		return animeSummary(2, 1, []storage.AnimeAttention{{Title: "番剧" + special, Download: "completed", File: "verified", Episode: 3}}), nil
	}
	b.PoolQuery = func(context.Context) (string, error) {
		return poolSummary(service.PoolOverview{Total: 1, Accounts: []service.PoolOverviewAccount{{Name: "小号" + special, State: "健康"}}}), nil
	}
	b.ED2KShareQuery = func(context.Context) (string, error) {
		return taskSummary(service.ED2KShareState{DefaultOutputDir: "输出" + special, Tasks: []service.ED2KShareTask{{ID: "batch1", Status: "attention"}}}), nil
	}
	var s telegramState
	now := time.Now()
	for _, tc := range []struct{ action, title, value, fragment string }{
		{"/start", "🎬 <b>Cinema115 · ", "机器人", "🔓 接收模式：<code>未锁定</code>"},
		{"/help", "📖 <b>", "机器人", "<b>💡 连续转发技巧</b>"},
		{"/status", "📊 <b>", "机器人", "<b>📋 任务队列</b>"},
		{"nav:queries", "🔎 <b>", "机器人", "状态查询</b>"},
		{"nav:modes", "🎯 <b>", "机器人", "切换接收模式</b>"},
		{"/follows", "📌 <b>追更概况</b>", "剧集", "追更中 <code>5</code>"},
		{"/anime", "📺 <b>动漫订阅与任务</b>", "番剧", "<code>第 3 集"},
		{"/pool", "🫧 <b>动态播放池健康</b>", "小号", "<code>健康</code>"},
		{"/tasks", "📋 <b>ED2K 转 115 分享任务</b>", "输出", "🔴 <b>batch1</b>"},
		{"/cloud", "🔒 <b>已锁定接收模式</b>", "目录", "<code>10 分钟</code>"},
		{"/start", "🎬 <b>", "目录", "🔒 接收模式：<code>"},
		{"/status", "📊 <b>", "目录", "（剩 10 分钟）"},
		{"/cancel", "✅ <b>操作已更新</b>", "", "已退出锁定模式"},
	} {
		if strings.HasPrefix(tc.action, "nav:") {
			panelClick(b, &s, now, tc.action)
		} else {
			panelSend(b, &s, now, tc.action)
		}
		r := s.Replies[len(s.Replies)-1]
		checkPanelHTML(t, r)
		if !strings.HasPrefix(r.Text, tc.title) || !strings.Contains(r.Text, "<blockquote>") || !strings.Contains(r.Text, tc.fragment) || tc.value != "" && !strings.Contains(r.Text, html.EscapeString(tc.value+special)) {
			t.Fatal(tc.action, r.Text)
		}
		if tc.action == "/start" {
			rows := resourceKeyboard(t, r.ReplyMarkup)
			if len(rows) != 2 || rows[0][0]["text"] != "🎯 切换接收模式" || rows[1][0]["text"] != "🔎 状态查询" || rows[1][2]["text"] != "✖️ 关闭" || !strings.Contains(r.Text, "🟢 追更通知 · 🟢 动漫订阅 · 🟢 播放池") {
				t.Fatal("首页按钮或推送状态错误")
			}
		}
	}
}

func TestTelegramPanelCommandsStayClickable(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.ShareEnabled = true
	b.ShareTransferTargets = []TelegramTransferTarget{testShareTransferTarget("film", "电影", "/电影", b.BotID)}
	b.ED2KShareTarget = func() (service.ED2KShareBotTarget, error) { return service.ED2KShareBotTarget{}, nil }
	read := func(context.Context) (string, error) { t.Fatal("帮助页不应发起查询"); return "", nil }
	b.PoolQuery, b.AnimeQuery, b.FollowQuery, b.ED2KShareQuery = read, read, read, read
	var s telegramState
	now := time.Now()
	panelSend(b, &s, now, "/help")
	panelSend(b, &s, now, "/cloud")
	help, lock := s.Replies[0], s.Replies[1]
	checkPanelHTML(t, help)
	checkPanelHTML(t, lock)
	for _, cmd := range []string{"start", "help", "status", "cancel", "share", "transfer", "cloud", "ed2kstrm", "ed2kshare", "follows", "anime", "pool", "tasks"} {
		if !strings.Contains(help.Text, "\n/"+cmd+" ") {
			t.Fatal("指令未以可点击的纯文本列出", cmd)
		}
	}
	for _, r := range []*pendingReply{help, lock} {
		if strings.Contains(r.Text, "<code>/") || !strings.Contains(r.Text, " /cancel ") || !strings.Contains(r.Text, "<code>10 分钟</code>") {
			t.Fatal("退出指令或时限格式错误", r.Text)
		}
	}
	for _, want := range []string{"单独发送 /share ", "<code>100</code>", "<code>512 KiB</code>"} {
		if !strings.Contains(help.Text, want) {
			t.Fatal("帮助页示例或限额格式错误", want)
		}
	}
}

func TestTelegramPanelHTMLFitsWholeRows(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	long := strings.Repeat("长目录𠮷&<", 1000)
	b.BotName, b.CloudDownloadTargets[0].Name = long, long
	b.PoolQuery = func(context.Context) (string, error) {
		v := service.PoolOverview{Accounts: make([]service.PoolOverviewAccount, 10)}
		for i := range v.Accounts {
			v.Accounts[i] = service.PoolOverviewAccount{Name: long, State: "冷却", Remaining: time.Minute}
		}
		return poolSummary(v), nil
	}
	var s telegramState
	for _, cmd := range []string{"/cloud", "/start", "/status", "/help", "/pool"} {
		panelSend(b, &s, time.Now(), cmd)
		r := s.Replies[len(s.Replies)-1]
		checkPanelHTML(t, r)
		if !strings.Contains(r.Text, "…") || cmd == "/pool" && !strings.HasSuffix(r.Text, "</blockquote>…") {
			t.Fatal(cmd, "未在整行边界省略长内容")
		}
	}
	var h panelHTML
	h.line(strings.Repeat("a", 3499))
	h.quote("<b>尾部</b>")
	if h.String() != strings.Repeat("a", 3499)+"…" {
		t.Fatal("字符预算未独立生效")
	}
}

func TestTelegramHubBotMenusPanelsAndQueryIsolation(t *testing.T) {
	ctx := context.Background()
	h, id := animeNotificationHub(t)
	h.Follows = &service.FollowService{Store: h.Anime.Store}
	second, err := h.Add("追更 Bot")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := h.Profiles().Get(second)
	other.Token, other.AllowedChatIDs, other.Enabled = "456:second", "42", true
	other.Identity.Username = "SecondBot"
	if err = h.Profiles().Update(other, other.Revision); err != nil {
		t.Fatal(err)
	}
	makeWorker := func(id string) *Telegram {
		p, _ := h.Profiles().Get(id)
		manager := h.newManager(p, false)
		b, err := manager.newWorker(manager.config)
		if err != nil || !manager.config.Enabled || b.receivesResources() {
			t.Fatal("轻量轮询配置有误", err)
		}
		return b
	}
	empty := makeWorker(second)
	if len(empty.commands()) != 4 || empty.BotUsername != "SecondBot" {
		t.Fatal("空模块菜单或身份错误")
	}
	if err = h.SetModule(ctx, "anime_notifications", "", id); err != nil {
		t.Fatal(err)
	}
	if err = h.SetModule(ctx, "follow_notifications", "", second); err != nil {
		t.Fatal(err)
	}
	if err = h.Follows.Store.Subscribe(ctx, "internal-user", model.Follow{Kind: "tv", TMDBID: 1, Title: "剧集样本"}); err != nil {
		t.Fatal(err)
	}
	first, next := makeWorker(id), makeWorker(second)
	now := time.Now()
	for _, tc := range []struct {
		b                         *Telegram
		own, other, label, hidden string
	}{
		{first, "anime", "follows", "动漫", "追更"},
		{next, "follows", "anime", "追更", "动漫"},
		{empty, "", "pool", "Telegram 配置", "播放池"},
	} {
		var s telegramState
		for _, cmd := range []string{"start", "help", "status", "cancel"} {
			panelSend(tc.b, &s, now, "/"+cmd)
		}
		if len(s.Replies) != 4 || !strings.Contains(s.Replies[0].Text, tc.label) {
			t.Fatal("基础命令未响应")
		}
		data, _ := json.Marshal(s.Replies)
		if strings.Contains(string(data), tc.hidden) || strings.Contains(string(data), tc.b.Token) {
			t.Fatal("面板泄露其他模块或凭据")
		}
		panelSend(tc.b, &s, now, botED2KLink)
		panelSend(tc.b, &s, now, "https://115.com/s/code")
		doc := cloudUpdate(s.Offset+1, 42, "private", "")
		doc.Message.Document = &telegramTextDocument{FileName: "list.txt", FileID: "id"}
		tc.b.enqueueUpdates(ctx, &s, []telegramUpdate{doc}, now)
		if len(s.Replies) != 4 || len(s.TextDocuments)+len(s.Queue)+len(s.ResourceSelections) > 0 {
			t.Fatal("无资源权限仍接收链接或附件")
		}
		panelSend(tc.b, &s, now, "/"+tc.other)
		if !strings.Contains(s.Replies[4].Text, "尚未分配") {
			t.Fatal("查询越权")
		}
		if tc.own != "" {
			cmds := tc.b.commands()
			if len(cmds) != 5 || cmds[4].Command != tc.own {
				t.Fatal(cmds)
			}
			panelSend(tc.b, &s, now, "/"+tc.own)
			reply := s.Replies[5]
			if !strings.Contains(reply.Text, tc.label) || strings.Contains(reply.Text, "无法查询") || strings.Contains(reply.Text, "internal-user") || tc.own == "follows" && !strings.Contains(reply.Text, "剧集样本") {
				t.Fatal(reply.Text)
			}
		}
	}
	if err = h.SetModule(ctx, "follow_notifications", second, id); err != nil {
		t.Fatal(err)
	}
	if _, err = next.FollowQuery(ctx); err == nil {
		t.Fatal("旧实例仍可查询已转移模块")
	}
}

func TestTelegramGroupAddressAndPrivatePanelCallbacks(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.BotUsername = "CinemaBot"
	b.BotName = "私聊配置名"
	b.AllowedChats[-10] = true
	b.PoolQuery = func(context.Context) (string, error) { t.Fatal("群聊不应访问播放池"); return "", nil }
	var s telegramState
	now := time.Now()
	for _, cmd := range []string{"/help", "/status@other", "/pool", "/cloud", "/start@", "/cloud@other " + botED2KLink} {
		b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(s.Offset+1, -10, "supergroup", cmd)}, now)
	}
	panelSend(b, &s, now, "/start@other")
	cb := resourceTestCallback(1, 7, 505, "")
	cb.Data = "nav:pool"
	cb.From.IsBot = true
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{{ID: s.Offset + 1, CallbackQuery: cb}}, now)
	cb.From.IsBot = false
	cb.Message.Chat.ID = 999
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{{ID: s.Offset + 1, CallbackQuery: cb}}, now)
	if len(s.CallbackAnswers)+len(s.Replies)+len(s.ChatModes)+len(s.Queue) != 0 {
		t.Fatal("未定向或未授权消息未静默")
	}
	for _, cmd := range []string{"help", "status", "start", "cancel", "cloud", "follows", "pool", "tasks", "anime"} {
		before := len(s.Replies)
		b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(s.Offset+1, -10, "group", "/"+cmd+"@cinemabot")}, now)
		if len(s.Replies) != before+1 {
			t.Fatal("指令未响应", cmd)
		}
		text := s.Replies[before].Text
		if strings.Contains(text, b.BotName) || strings.Contains(text, "任务队列") || strings.Contains(text, "播放池") || len(s.ChatModes) != 0 {
			t.Fatal(text)
		}
		if (cmd == "help" || cmd == "status") != strings.Contains(text, "115 分享") {
			t.Fatal(cmd, text)
		}
	}
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(s.Offset+1, -10, "group", "https://115.com/s/ok")}, now)
	if len(s.Queue) != 1 {
		t.Fatal("群聊分享被误拦截")
	}
	panelSend(b, &s, now, "/start@CINEMABOT")
	for _, name := range []string{"help", "status", "home", "modes"} {
		panelClick(b, &s, now, "nav:"+name)
		r := s.Replies[len(s.Replies)-1]
		if !r.OptionalEdit || r.EditMessageID != 505 || r.ReplyMarkup == nil {
			t.Fatal("未原地刷新", name)
		}
	}
}

func TestTelegramReadQueriesFailClosedAndLimited(t *testing.T) {
	for _, q := range queryCommands {
		t.Run(q.name, func(t *testing.T) {
			b := newBatchTestBot(t, nil)
			b.Logs = &service.GenerationLogs{}
			now := time.Now()
			var s telegramState
			panelClick(b, &s, now, "nav:"+q.name)
			checkPanelHTML(t, s.Replies[0])
			if !strings.Contains(s.Replies[0].Text, "尚未分配") {
				t.Fatal("未授权按钮可读取数据")
			}
			n := 0
			read := func(ctx context.Context) (string, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 5*time.Second {
					t.Fatal("查询未限时")
				}
				n++
				switch n {
				case 1:
					return "", nil
				case 2:
					return strings.Repeat("长", 6000), nil
				default:
					return "", errors.New("Cookie=private UID=123; " + b.Token)
				}
			}
			switch q.name {
			case "anime":
				b.AnimeQuery = read
			case "follows":
				b.FollowQuery = read
			case "pool":
				b.PoolQuery = read
			case "tasks":
				b.ED2KShareQuery = read
			}
			panelSend(b, &s, now, "/"+q.name)
			if !strings.Contains(s.Replies[1].Text, "暂无") || panelData(t, s.Replies[1], 0, 0) != "nav:"+q.name {
				t.Fatal("空数据缺少刷新")
			}
			s.activePanel(42).MessageID = 506
			panelClick(b, &s, now, "nav:"+q.name)
			if text := s.Replies[2].Text; !utf8.ValidString(text) || len(text) > 4096 || utf8.RuneCountInString(text) > 3500 || !strings.HasSuffix(text, "…</blockquote>") || !s.Replies[2].OptionalEdit {
				t.Fatal("刷新或长度上限错误")
			}
			panelSend(b, &s, now, "/"+q.name)
			checkPanelHTML(t, s.Replies[3])
			if n != 3 || !strings.Contains(s.Replies[3].Text, "暂时无法") {
				t.Fatal("查询未安全降级")
			}
			data, _ := json.Marshal([]any{s, b.Logs.Snapshot("WARNING")})
			for _, bad := range []string{"Cookie", "UID=123", b.Token} {
				if strings.Contains(string(data), bad) {
					t.Fatal("上游错误泄露")
				}
			}
		})
	}
}

func TestTelegramPanelReadinessQueueAndUnavailableModes(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	now := time.Now()
	b.CloudDownloadTargets[0].Ready = false
	s := telegramState{
		Batch:              &messageBatch{Mode: "cloud", Items: make([]messageShare, 3), Next: 1},
		Queue:              []*messageBatch{{Mode: "ed2k_strm"}},
		ResourceSelections: []*pendingResourceSelection{{ChatID: 42, Expires: now.Add(time.Minute)}, {ChatID: 42, Expires: now}},
		TextDocuments:      []*pendingTextDocument{{}},
	}
	panelSend(b, &s, now, "/cloud")
	panelSend(b, &s, now, "/transfer")
	panelSend(b, &s, now, "/status")
	if len(s.ChatModes) != 0 || !strings.Contains(s.Replies[0].Text, "暂不可用") || !strings.Contains(s.Replies[1].Text, "尚未分配") {
		t.Fatal("不可用或缺失的模块被锁定")
	}
	for _, want := range []string{"🔴 磁力/ED2K 离线转存 · <code>0/1 需检查</code>", "<code>1/3</code>", "排队 <code>1</code> 批", "待解析 TXT <code>1</code> 份", "待选择 <code>1</code> 条"} {
		if !strings.Contains(s.Replies[2].Text, want) {
			t.Fatal(s.Replies[2].Text)
		}
	}
	b.CloudDownloadTargets[0].Ready = true
	panelSend(b, &s, now, "/cloud")
	s.Queue = make([]*messageBatch, maxQueuedResourceBatches)
	panelSend(b, &s, now.Add(time.Minute), botED2KLink)
	if len(s.Queue) != maxQueuedResourceBatches || !s.ChatModes[0].Expires.Equal(now.Add(selectionLifetime)) {
		t.Fatal("满队列仍入队或续期")
	}
}

func TestTelegramSummariesDoNotSerializePrivateFields(t *testing.T) {
	tasks := make([]service.ED2KShareTask, 9)
	for i := range tasks {
		tasks[i] = service.ED2KShareTask{ID: "batch123456789", Message: "Cookie=secret", ShareURL: "https://private", Status: "completed", Total: 3, ReadyCount: 3, Written: 3}
	}
	text := taskSummary(service.ED2KShareState{Ready: true, DefaultOutputDir: "output", Tasks: tasks})
	if strings.Count(text, "batch12345") != 8 || !strings.Contains(text, "3/3") {
		t.Fatal(text)
	}
	text += animeSummary(1, 1, []storage.AnimeAttention{{Title: "动画", Episode: 7, Download: "completed", File: "needs_review", Block: "Cookie=secret"}})
	text += poolSummary(service.PoolOverview{Accounts: []service.PoolOverviewAccount{{Name: "UID=secret", State: "冷却", Remaining: 5 * time.Second}}})
	text += followSummary(nil, []storage.FollowAttention{{Title: "https://private", Kind: "tv", Aired: 5, Owned: 2}})
	for _, bad := range []string{"secret", "private", "Cookie", "UID=", "CDN"} {
		if strings.Contains(text, bad) {
			t.Fatal(text)
		}
	}
	for _, want := range []string{"逻辑名额", "第 7 集", "待人工处理", "缺 3 集", "剩余 5 秒"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}

func TestShortReplyHonorsRuneAndByteLimits(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		limit       int
	}{
		{strings.Repeat("a", 3501), strings.Repeat("a", 3499) + "…", 3500},
		{strings.Repeat("长", 6000), strings.Repeat("长", 1364) + "…", 3500},
		{strings.Repeat("a", 4093) + "汉", strings.Repeat("a", 4093) + "汉", 5000},
		{strings.Repeat("a", 4093) + "𠮷", strings.Repeat("a", 4093) + "…", 5000},
		{"a\xffb", "a�b", 3}, {"字字", "…", 1}, {"字", "", 0},
	} {
		got := shortReply(tc.input, tc.limit)
		if got != tc.want || !utf8.ValidString(got) || utf8.RuneCountInString(got) > tc.limit || len(got) > 4096 {
			t.Fatalf("回复截断异常，字符 %d，字节 %d", utf8.RuneCountInString(got), len(got))
		}
	}
}

func TestTelegramCompactMenuLayoutsAndSubmenus(t *testing.T) {
	read := func(context.Context) (string, error) { t.Fatal("打开查询菜单不应执行查询"); return "", nil }
	for _, receive := range []bool{true, false} {
		for _, count := range []int{0, 1, 4} {
			b := newBatchTestBot(t, nil)
			b.ShareEnabled = receive
			if count > 0 {
				b.ED2KShareQuery = read
			}
			if count == 4 {
				b.FollowQuery, b.AnimeQuery, b.PoolQuery = read, read, read
			}
			var s telegramState
			now := time.Now()
			u := cloudUpdate(1, 42, "private", "/start")
			u.Message.ThreadID = 85
			b.enqueueUpdates(context.Background(), &s, []telegramUpdate{u}, now)
			r := s.Replies[0]
			req := r.request()
			if _, ok := req["reply_parameters"]; ok || req["message_thread_id"] != int64(85) || !r.CapturePanelMessage || strings.Contains(r.Text, "\n\n") {
				t.Fatal("首页引用或话题处理不正确")
			}
			keys := resourceKeyboard(t, r.ReplyMarkup)
			if len(keys) != 2 || keys[1][len(keys[1])-1]["callback_data"] != "nav:close" || keys[1][len(keys[1])-2]["callback_data"] != "nav:help" {
				t.Fatal("首页底行错误", keys)
			}
			if receive && (panelData(t, r, 0, 0) != "nav:modes" || panelData(t, r, 0, 1) != "nav:status") || !receive && panelData(t, r, 0, 0) != "nav:status" {
				t.Fatal("首页主操作错误", keys)
			}
			want := map[int]string{0: "", 1: "nav:tasks", 4: "nav:queries"}[count]
			row, col := 0, 1
			if receive {
				row, col = 1, 0
			}
			if want != "" && panelData(t, r, row, col) != want {
				t.Fatal("未按查询数量收敛入口", keys)
			}
			if count == 4 {
				panelClick(b, &s, now, "nav:queries")
				sub := s.Replies[len(s.Replies)-1]
				if len(resourceKeyboard(t, sub.ReplyMarkup)) != 3 || sub.EditMessageID != 505 || panelData(t, sub, 2, 0) != "nav:home" || panelData(t, sub, 2, 1) != "nav:close" {
					t.Fatal("二级查询菜单未原地展开")
				}
				for i, q := range queryCommands {
					if panelData(t, sub, i/2, i%2) != "nav:"+q.name {
						t.Fatal("查询入口缺失")
					}
				}
			}
			for _, page := range []string{"help", "status", "modes"} {
				panelClick(b, &s, now, "nav:"+page)
				sub := s.Replies[len(s.Replies)-1]
				rows := resourceKeyboard(t, sub.ReplyMarkup)
				last := rows[len(rows)-1]
				if last[len(last)-2]["callback_data"] != "nav:home" || last[len(last)-1]["callback_data"] != "nav:close" || page == "status" && (len(last) != 3 || last[0]["callback_data"] != "nav:status") {
					t.Fatal("子菜单底行错误", page, last)
				}
			}
		}
	}
}

func TestTelegramModePickerKeeps99TargetsAndCloseButton(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.CloudDownloadTargets = nil
	for i := 0; i < 99; i++ {
		b.CloudDownloadTargets = append(b.CloudDownloadTargets, resourceCloudTarget(b, string(rune('一'+i))))
	}
	now := time.Now()
	var s telegramState
	panelSend(b, &s, now, "/cloud")
	seen := map[string]bool{}
	for page := 0; page < 2; page++ {
		keys := resourceKeyboard(t, s.Replies[len(s.Replies)-1].ReplyMarkup)
		if len(keys) > 99 || len(keys) < 3 || keys[len(keys)-1][1]["callback_data"] != "nav:close" {
			t.Fatal("目录分页未保留底行或按钮过多")
		}
		for _, row := range keys[:len(keys)-2] {
			seen[row[0]["callback_data"]] = true
		}
		if page == 0 {
			panelClick(b, &s, now, keys[len(keys)-2][0]["callback_data"])
		}
	}
	if len(seen) != 99 || len(s.ChatModes) != 0 {
		t.Fatal("目录分页丢失候选或自动锁定")
	}
}

func TestTelegramSamePollOnlyNewestMenuAndNoBusinessReplyLoss(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	now := time.Now()
	var s telegramState
	b.enqueueUpdates(context.Background(), &s, []telegramUpdate{cloudUpdate(1, 42, "private", "/start"), cloudUpdate(2, 42, "private", "/help")}, now)
	if len(s.ActivePanels) != 1 || s.ActivePanels[0].UpdateID != 2 || s.preparePanelReply(s.Replies[0]) || !s.preparePanelReply(s.Replies[1]) {
		t.Fatal("同轮多个命令保留了旧菜单")
	}
	panelSend(b, &s, now, "/cloud")
	panelSend(b, &s, now, "https://115.com/s/source")
	r := s.Replies[len(s.Replies)-1]
	if _, ok := r.request()["reply_parameters"]; !ok || !strings.Contains(r.Text, "本条未提交") {
		t.Fatal("锁定冲突错误丢失业务原引用")
	}
}
