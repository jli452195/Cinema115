package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

type keyboard [][]map[string]string
type panel struct {
	commandMessageID int64
	replyToSource    bool
	modeGeneration   uint64
	text, query      string
	rows             keyboard
}

func button(label, data string) map[string]string {
	return map[string]string{"text": safeLabel(label), "callback_data": data}
}
func homeButton() map[string]string  { return button("↩️ 返回菜单", "nav:home") }
func closeButton() map[string]string { return button("✖️ 关闭", "nav:close") }
func backRow() []map[string]string   { return []map[string]string{homeButton(), closeButton()} }
func refreshRow(page string) []map[string]string {
	return []map[string]string{button("🔄 刷新", "nav:"+page), homeButton(), closeButton()}
}
func backPanel(text string) panel { return panel{text: text, rows: keyboard{backRow()}} }

// 标题和目录均来自可编辑数据，不允许链接、凭据或换行伪装成管理提示。
var privateText = regexp.MustCompile(`(?i)(?:[a-z]+://|cookie|token|password|authorization|bearer\s|(?:uid|cid|seid|k_o|password|密钥|密码)\s*[:=：]|[0-9]+:[a-z0-9_-]{4,}|[a-z0-9_-]{36,})`)

func safeLabel(s string) string {
	if privateText.MatchString(s) {
		return "（已隐藏）"
	}
	return shortReply(strings.Join(strings.Fields(s), " "), 120)
}

func (b *Telegram) sendPanel(s *telegramState, u telegramUpdate, p panel, edit int64, now time.Time) {
	m := u.Message
	text := p.text
	if b.Token != "" && strings.Contains(text, b.Token) {
		text = "（已隐藏）"
	}
	r := &pendingReply{UpdateID: u.ID, ChatID: m.Chat.ID, ThreadID: m.ThreadID, Text: text, ParseMode: "HTML", Query: p.query, EditMessageID: edit, OptionalEdit: edit > 0, ModeGeneration: p.modeGeneration}
	if p.replyToSource {
		r.MessageID = m.ID
	}
	if len(p.rows) > 0 {
		r.ReplyMarkup = map[string]any{"inline_keyboard": p.rows}
		s.trackPanel(r, p.commandMessageID, now)
	}
	s.Replies = append(s.Replies, r)
}

func (b *Telegram) restoreModeConfirmation(ctx context.Context, s *telegramState, r *pendingReply, data string, now time.Time) bool {
	for _, lock := range s.ChatModes {
		if lock.ChatID != r.ChatID || !now.Before(lock.Expires) || data != lock.clearData() {
			continue
		}
		if r.ModeGeneration != 0 && r.ModeGeneration != lock.Generation {
			return false
		}
		m := &telegramMessage{}
		m.Chat.ID, m.Chat.Type, m.From.ID = lock.ChatID, "private", lock.UserID
		option, ok := b.findMode(ctx, m, lock.Key)
		if !ok {
			return false
		}
		p := modeConfirmation(lock, option.choice, now)
		r.ModeGeneration, r.Text, r.ParseMode = p.modeGeneration, p.text, "HTML"
		r.ReplyMarkup = map[string]any{"inline_keyboard": p.rows}
		return true
	}
	return false
}

// 重启后丢弃过时导航，锁定确认只按原代次与实时目标重建，不延长有效期。
func (b *Telegram) restorePanels(ctx context.Context, s *telegramState, now time.Time) bool {
	changed := false
	navigation := func(r *pendingReply) bool {
		if r == nil || r.ReplyMarkup == nil || r.Query != "" || r.CaptureMessageID {
			return false
		}
		var markup struct {
			Rows keyboard `json:"inline_keyboard"`
		}
		data, _ := json.Marshal(r.ReplyMarkup)
		if json.Unmarshal(data, &markup) != nil {
			return false
		}
		browsing := false
		for _, row := range markup.Rows {
			for _, key := range row {
				data := key["callback_data"]
				// 旧版确认没有单独的代次字段，仍可核验按钮中携带的代次。
				if strings.HasPrefix(data, "mode:clear:") && (r.ModeGeneration != 0 || strings.HasPrefix(r.Text, "已锁定模式：")) {
					changed = true
					return !b.restoreModeConfirmation(ctx, s, r, data, now)
				}
				if strings.HasPrefix(data, "nav:") || strings.HasPrefix(data, "mode:") {
					browsing = true
				}
			}
		}
		return browsing
	}
	count := len(s.Replies)
	s.Replies = slices.DeleteFunc(s.Replies, navigation)
	if navigation(s.Pending) {
		s.Pending = nil
		changed = true
	}
	// 清除重启时已丢弃的待发送菜单占位，兼容没有面板记录的旧版确认。
	n := len(s.ActivePanels)
	s.ActivePanels = slices.DeleteFunc(s.ActivePanels, func(p *activePanel) bool {
		if p.MessageID != 0 {
			return false
		}
		match := func(r *pendingReply) bool {
			return r != nil && r.CapturePanelMessage && r.ChatID == p.ChatID && r.UpdateID == p.UpdateID
		}
		return !match(s.Pending) && !slices.ContainsFunc(s.Replies, match)
	})
	restore := func(r *pendingReply) {
		if r == nil || r.ReplyMarkup == nil || r.ModeGeneration == 0 && r.Query == "" || !b.AllowedChats[r.ChatID] || s.activePanel(r.ChatID) != nil {
			return
		}
		r.MessageID = 0
		s.trackPanel(r, 0, now)
		changed = true
	}
	restore(s.Pending)
	for _, r := range s.Replies {
		restore(r)
	}
	return changed || len(s.Replies) != count || n != len(s.ActivePanels)
}

// 只允许回收独立的私聊控制指令。带参数、附件、图注或隐藏链接的消息一律保留。
func (b *Telegram) purePanelCommand(m *telegramMessage, cmd string) bool {
	if m.Chat.Type != "private" || m.Chat.ID <= 0 || m.ID <= 0 || m.From.IsBot || m.Document != nil || m.Caption != "" || len(m.CaptionEntities) > 0 {
		return false
	}
	if cmd != "start" && cmd != "help" && cmd != "status" && resourceCommand("/"+cmd) == "" && !slices.ContainsFunc(queryCommands, func(q queryCommand) bool { return q.name == cmd }) {
		return false
	}
	if slices.ContainsFunc(m.Entities, func(e telegramEntity) bool { return e.URL != "" || e.Type == "text_link" || e.Type == "url" }) {
		return false
	}
	text := strings.TrimSpace(m.Text)
	return strings.EqualFold(text, "/"+cmd) || b.BotUsername != "" && strings.EqualFold(text, "/"+cmd+"@"+b.BotUsername)
}

func (b *Telegram) command(ctx context.Context, s *telegramState, u telegramUpdate, cmd string, now time.Time) {
	m := u.Message
	if m.Chat.Type != "private" {
		text := "为保护管理信息，请私聊本 Bot 使用此指令。"
		if cmd == "help" || cmd == "status" {
			text = "此 Bot 不在群聊接收资源。"
			if b.groupShare() {
				text = "本群可直接发送 115 分享链接及提取码，生成 STRM。"
			}
			text += "\n群聊命令请带上 @" + b.BotUsername + "。"
		}
		b.queueTextReply(s, u, m, text)
		return
	}
	var p panel
	switch {
	case cmd == "cancel":
		s.retirePanel(m.Chat.ID)
		p = cancelPanel(s, m, now)
		p.rows = nil
	case resourceCommand("/"+cmd) != "":
		p = b.modePanel(ctx, s, m, resourceCommand("/"+cmd), now)
	case cmd == "start":
		p = b.navigate(ctx, s, m, "home", now)
	case cmd == "help" || cmd == "status":
		p = b.navigate(ctx, s, m, cmd, now)
	default:
		p = b.queryPanel(ctx, cmd)
	}
	if len(p.rows) > 0 && b.purePanelCommand(m, cmd) {
		p.commandMessageID = m.ID
	}
	b.sendPanel(s, u, p, 0, now)
}

func (b *Telegram) panelCallback(ctx context.Context, s *telegramState, cb *telegramCallbackQuery, now time.Time) {
	if cb.Message.ID <= 0 || cb.From.ID <= 0 || len(cb.Data) > 64 {
		return
	}
	m := &telegramMessage{}
	m.Chat = cb.Message.Chat
	m.From.ID = cb.From.ID
	family, action, _ := strings.Cut(cb.Data, ":")
	answer := &pendingCallbackAnswer{ID: cb.ID, ChatID: m.Chat.ID}
	s.CallbackAnswers = append(s.CallbackAnswers, answer)
	active := s.activePanel(m.Chat.ID)
	if cb.Data == "nav:close" {
		if active != nil && active.MessageID == cb.Message.ID {
			active.KeepText = false
			s.retirePanel(m.Chat.ID)
		} else {
			// 旧卡片没有可靠的指令归属，不能清除当前卡片的指令。
			s.queuePanelCleanup(panelCleanup{ChatID: m.Chat.ID, MessageID: cb.Message.ID})
		}
		answer.Text = "已关闭"
		return
	}
	// 同一轮更新可能包含关闭或超时后的迟到点击，不能给待清理的卡片重新挂按钮。
	retired := slices.ContainsFunc(s.PanelCleanups, func(task panelCleanup) bool {
		return task.ChatID == m.Chat.ID && task.MessageID == cb.Message.ID
	})
	if retired || active != nil && active.MessageID > 0 && active.MessageID != cb.Message.ID {
		answer.Text = "此面板已过期，请使用最新菜单"
		if strings.HasPrefix(cb.Data, "mode:clear") {
			answer.Text = "此按钮已过期，当前模式未变更"
		}
		return
	}
	var p panel
	switch {
	case family == "nav":
		p = b.navigate(ctx, s, m, action, now)
	case action == "clear" || strings.HasPrefix(action, "clear:"):
		if lock := s.mode(m); lock == nil || !now.Before(lock.Expires) || cb.Data != lock.clearData() {
			answer.Text = "此按钮已过期，当前模式未变更"
			return
		}
		s.clearMode(m.Chat.ID)
		p = updatedPanel("已退出锁定模式。")
	default:
		option, ok := b.findMode(ctx, m, action)
		if !ok {
			p = backPanel("目标配置已变化或不可用，请返回菜单重新选择。")
		} else {
			p = b.lockMode(s, m, option, now)
		}
	}
	b.sendPanel(s, telegramUpdate{Message: m}, p, cb.Message.ID, now)
}

func updatedPanel(text string) panel {
	return backPanel("✅ <b>操作已更新</b>\n<blockquote>" + panelLabel(text) + "</blockquote>")
}

func cancelPanel(s *telegramState, m *telegramMessage, now time.Time) panel {
	locked := s.mode(m) != nil
	s.clearMode(m.Chat.ID)
	count := 0
	s.ResourceSelections = slices.DeleteFunc(s.ResourceSelections, func(sel *pendingResourceSelection) bool {
		if sel == nil || !now.Before(sel.Expires) {
			return true
		}
		if sel.ChatID != m.Chat.ID {
			return false
		}
		count++
		if sel.PromptMessageID > 0 {
			s.Replies = append(s.Replies, &pendingReply{ChatID: m.Chat.ID, UpdateID: sel.UpdateID, EditMessageID: sel.PromptMessageID, OptionalEdit: true, Text: "已取消，本条消息未提交任务。", ReplyMarkup: map[string]any{"inline_keyboard": keyboard{}}})
		} else {
			// 同一轮更新内可能尚未发送原提示，直接移除。
			s.Replies = slices.DeleteFunc(s.Replies, func(r *pendingReply) bool {
				return r.CaptureMessageID && r.UpdateID == sel.UpdateID && r.ChatID == m.Chat.ID
			})
		}
		return true
	})
	if !locked && count == 0 {
		return updatedPanel("当前没有进行中的选择或锁定模式。")
	}
	text := ""
	if locked {
		text = "已退出锁定模式。"
	}
	if count > 0 {
		text += fmt.Sprintf("已取消 %d 条待选择提示。", count)
	}
	return updatedPanel(text)
}

func (b *Telegram) navigate(ctx context.Context, s *telegramState, m *telegramMessage, page string, now time.Time) panel {
	if direction, kind, ok := strings.Cut(page, "."); ok && (direction == "first" || direction == "next") {
		switch kind {
		case "", "share_strm", "share_transfer", "ed2k_strm", ed2kShareMode, "cloud":
			return b.modePicker(b.modeOptions(ctx, m, kind), kind, direction == "next")
		}
	}
	switch page {
	case "modes":
		return b.modePanel(ctx, s, m, "", now)
	case "queries":
		title := "🔎 <b>" + b.panelName() + " · 状态查询</b>\n"
		keys := b.queryButtons()
		if len(keys) == 0 {
			return backPanel(title + "<blockquote>此 Bot 尚未分配查询模块。</blockquote>")
		}
		p := panel{text: title + "<blockquote>请选择要查看的状态。</blockquote>"}
		for len(keys) > 0 {
			n := min(2, len(keys))
			p.rows = append(p.rows, keys[:n])
			keys = keys[n:]
		}
		p.rows = append(p.rows, backRow())
		return p
	case "help":
		return b.helpPanel()
	case "home", "status":
		return b.overview(ctx, s, m, page == "status", now)
	default:
		return b.queryPanel(ctx, page)
	}
}

func (b *Telegram) queryButtons() []map[string]string {
	var keys []map[string]string
	for _, q := range queryCommands {
		if b.query(q.name) != nil {
			keys = append(keys, button(q.icon+" "+q.label, "nav:"+q.name))
		}
	}
	return keys
}

func (b *Telegram) overview(ctx context.Context, s *telegramState, m *telegramMessage, status bool, now time.Time) panel {
	var out panelHTML
	options := b.modeOptions(ctx, m, "")
	lock := s.mode(m)
	mode := "🔓 接收模式：<code>未锁定</code>"
	if lock != nil {
		i := slices.IndexFunc(options, func(o modeOption) bool { return o.key == lock.Key && o.hint == "" })
		if i < 0 {
			mode = "⚠️ 接收模式：<code>原锁定已失效</code>（配置或分配已变化）"
		} else {
			mode = fmt.Sprintf("🔒 接收模式：<code>%s</code>（剩 %d 分钟）", panelLabel(options[i].choice.label()), (lock.Expires.Sub(now)+time.Minute-1)/time.Minute)
		}
	}
	if status {
		out.line("📊 <b>" + b.panelName() + " · 运行状态</b>")
	} else {
		out.line("🎬 <b>Cinema115 · " + b.panelName() + "</b>")
		out.line(mode)
	}
	var modules, notices []string
	for _, kind := range []string{"share_strm", "share_transfer", "cloud", "ed2k_strm", ed2kShareMode} {
		total, ready := 0, 0
		var hint string
		for _, o := range options {
			if o.choice.Kind != kind {
				continue
			}
			total++
			if o.hint == "" {
				ready++
			} else {
				hint = o.hint
			}
		}
		if total == 0 {
			continue
		}
		icon, state := "🟢", "就绪"
		if ready == 0 {
			icon, state = "🔴", "需检查"
		} else if ready < total {
			icon, state = "🟡", "部分就绪"
		}
		line := fmt.Sprintf("%s %s · <code>%d/%d %s</code>", icon, modeName(kind), ready, total, state)
		if status && hint != "" {
			line += "，" + panelLabel(hint)
		}
		modules = append(modules, line)
	}
	for _, q := range queryCommands {
		if q.name == "tasks" || b.query(q.name) == nil {
			continue
		}
		icon, desc := "🟢", "就绪"
		if b.NotificationChatID == "" {
			icon, desc = "🟡", "需配置通知聊天"
		}
		if status {
			modules = append(modules, icon+" "+q.module+" · "+desc)
		} else {
			notices = append(notices, icon+" "+q.short)
		}
	}
	if len(modules) > 0 {
		title := "<b>📥 接收与处理</b>"
		if status {
			title = "<b>📡 模块状态</b>"
		}
		out.quote(append([]string{title}, modules...)...)
	}
	if len(notices) > 0 {
		out.quote("<b>🔔 推送通知</b>", strings.Join(notices, " · "))
	}
	if len(modules)+len(notices) == 0 && b.ED2KShareQuery == nil {
		out.quote("ℹ️ 暂未分配功能模块", "请前往 Web 端「Telegram 配置」页面，将模块拖拽到此 Bot 后自动生效。")
	}
	if status {
		batchText := "当前无执行中的批次"
		if batch := s.Batch; batch != nil {
			batchText = fmt.Sprintf("执行中 · %s <code>%d/%d</code>", modeName(batch.Mode), batch.Next, len(batch.Items))
		}
		pending := 0
		for _, sel := range s.ResourceSelections {
			if sel != nil && now.Before(sel.Expires) {
				pending++
			}
		}
		out.quote("<b>📋 任务队列</b>", batchText, fmt.Sprintf("排队 <code>%d</code> 批 · 待解析 TXT <code>%d</code> 份 · 待选择 <code>%d</code> 条", len(s.Queue), len(s.TextDocuments), pending))
		var rows keyboard
		if lock != nil {
			out.quote(mode)
			rows = append(rows, []map[string]string{button("🔓 退出模式", lock.clearData())})
		}
		rows = append(rows, refreshRow("status"))
		return panel{text: out.String(), rows: rows}
	}
	var top, bottom []map[string]string
	if len(options) > 0 {
		top = append(top, button("🎯 切换接收模式", "nav:modes"))
	}
	top = append(top, button("📊 运行状态", "nav:status"))
	if lock != nil {
		top = append(top, button("🔓 退出模式", lock.clearData()))
	}
	keys := b.queryButtons()
	if len(keys) > 1 {
		keys = []map[string]string{button("🔎 状态查询", "nav:queries")}
	}
	if len(options) > 0 {
		bottom = append(bottom, keys...)
	} else {
		top = append(top, keys...)
	}
	bottom = append(bottom, button("📖 帮助", "nav:help"), closeButton())
	return panel{text: out.String(), rows: keyboard{top, bottom}}
}

func modeName(kind string) string {
	switch kind {
	case "direct", "share_strm":
		return "115 分享 STRM"
	case "reshare":
		return "转存再分享"
	case "share_transfer":
		return "115 分享转存"
	case "cloud":
		return "磁力/ED2K 离线转存"
	case "ed2k_strm":
		return "ED2K STRM"
	case ed2kShareMode:
		return "ED2K 转 115 分享"
	}
	return "其他任务"
}
