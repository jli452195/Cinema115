package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/service"
)

type chatModeLock struct {
	Generation uint64         `json:"generation"`
	ChatID     int64          `json:"chatID"`
	UserID     int64          `json:"userID"`
	Expires    time.Time      `json:"expires"`
	Choice     resourceChoice `json:"choice"`
	Key        string         `json:"key"`
}

func (l *chatModeLock) clearData() string {
	return fmt.Sprintf("mode:clear:%d", l.Generation)
}

func (b *Telegram) pruneModes(state *telegramState, now time.Time) {
	state.ChatModes = slices.DeleteFunc(state.ChatModes, func(m *chatModeLock) bool {
		return m == nil || !now.Before(m.Expires) || !b.AllowedChats[m.ChatID]
	})
	for _, lock := range state.ChatModes {
		if lock.Generation == 0 {
			state.ModeGeneration++
			lock.Generation = state.ModeGeneration
		}
	}
	if len(state.ChatModes) > maxPendingSelections {
		state.ChatModes = state.ChatModes[len(state.ChatModes)-maxPendingSelections:]
	}
}

func (s *telegramState) mode(m *telegramMessage) *chatModeLock {
	if m.Chat.Type == "private" {
		for _, l := range s.ChatModes {
			if l.ChatID == m.Chat.ID && l.UserID == m.From.ID {
				return l
			}
		}
	}
	return nil
}

func (s *telegramState) documentMode(m *telegramMessage) string {
	if lock := s.mode(m); lock != nil && resourceCommand(telegramMessageText(m)) == "" {
		return fmt.Sprintf("%s:%d", lock.Key, lock.Generation)
	}
	return ""
}

func (s *telegramState) clearMode(chatID int64) {
	s.ChatModes = slices.DeleteFunc(s.ChatModes, func(l *chatModeLock) bool { return l.ChatID == chatID })
}

type modeOption struct {
	choice    resourceChoice
	key, hint string
}

// 按钮绑定 Bot、私聊、发送者和完整配置，列表重排后仍指向同一目标。
func (b *Telegram) modeOptions(ctx context.Context, m *telegramMessage, kind string) []modeOption {
	var choices []resourceChoice
	if kind == "" {
		choices = append(b.resourceChoices("share"), b.resourceChoices("")...)
	} else {
		choices = b.resourceChoices(kind)
	}
	return b.resolveOptions(ctx, m, choices)
}

// 直投、待选、锁定和附件使用同一份目标快照，每组目录只读取一次导入归属。
func (b *Telegram) resolveOptions(ctx context.Context, m *telegramMessage, choices []resourceChoice) []modeOption {
	options := make([]modeOption, 0, len(choices))
	var scope string
	if slices.ContainsFunc(choices, func(c resourceChoice) bool { return c.Kind == "ed2k_strm" }) {
		scope = b.importScope(ctx)
	}
	for _, choice := range choices {
		option := modeOption{}
		var shareHash string
		if choice.Kind == "share_strm" {
			settings, _ := b.Settings.TelegramShareSettings(b.BotID)
			// 热更新交接期间，旧实例也不能展示已转交其他 Bot 的输出目录。
			if settings.BotID != b.BotID {
				settings = service.AutomationSettings{}
			}
			choice.ShareSettings, shareHash = shareFingerprint(settings)
			choice.ShareSettingsDigest = b.shareMAC("settings", shareHash)
		}
		if choice.Kind == ed2kShareMode {
			target, hint := b.resolveED2KShareTarget(nil)
			choice.ED2KShareTarget = &target
			if hint != "" {
				option.hint = "请检查 ED2K 转分享的账号、目录和分享设置"
			}
		} else {
			if choice.Kind == "ed2k_strm" {
				choice.ImportScope = scope
			}
			option.hint = b.resourceChoiceHint(choice, scope)
		}
		option.choice = choice
		// 仅在计算旧格式标识的局部副本中使用原指纹，对外和落盘均使用带密钥的标识。
		choice.ShareSettingsDigest = shareHash
		data, _ := json.Marshal([]any{b.BotID, m.Chat.ID, m.From.ID, choice, choice.ImportScope, option.hint})
		digest := sha256.Sum256(data)
		option.key = b.protectShareModeKey(choice.Kind + "." + hex.EncodeToString(digest[:16]))
		options = append(options, option)
	}
	return options
}

func (b *Telegram) findMode(ctx context.Context, m *telegramMessage, key string) (modeOption, bool) {
	kind, _, ok := strings.Cut(key, ".")
	if !ok || kind == "" {
		return modeOption{}, false
	}
	for _, option := range b.modeOptions(ctx, m, kind) {
		if option.key == key && option.hint == "" {
			return option, true
		}
	}
	return modeOption{}, false
}

func supportedLinks(kind string) string {
	switch kind {
	case "share_strm", "share_transfer":
		return "115 分享链接及提取码"
	case "cloud":
		return "magnet 磁力或 ED2K 文件链接"
	default:
		return "ED2K 文件链接"
	}
}

func (b *Telegram) lockMode(state *telegramState, m *telegramMessage, option modeOption, now time.Time) panel {
	state.clearMode(m.Chat.ID)
	choice := option.choice
	// 只保存展示和核验所需字段，分享密码及服务地址不进入锁定记录。
	if cfg := choice.ShareSettings; cfg != nil {
		choice.ShareSettings = &service.AutomationSettings{AccountID: cfg.AccountID, BotID: cfg.BotID, Generation: service.GenerateInput{OutputDir: safeLabel(cfg.Generation.OutputDir)}}
	}
	if choice.CloudTarget != nil {
		choice.CloudTarget = lockedTransferTarget(choice.CloudTarget)
	}
	if choice.ShareTarget != nil {
		choice.ShareTarget = lockedTransferTarget(choice.ShareTarget)
	}
	if choice.STRMTarget != nil {
		target := *choice.STRMTarget
		target.Name = safeLabel(target.Name)
		target.OutputDir = safeLabel(target.OutputDir)
		choice.STRMTarget = &target
	}
	if choice.ED2KShareTarget != nil {
		target := *choice.ED2KShareTarget
		target.StagingPath = ""
		target.OutputDir = safeLabel(target.OutputDir)
		choice.ED2KShareTarget = &target
	}
	state.ModeGeneration++
	lock := &chatModeLock{Generation: state.ModeGeneration, ChatID: m.Chat.ID, UserID: m.From.ID, Expires: now.Add(selectionLifetime), Choice: choice, Key: option.key}
	state.ChatModes = append(state.ChatModes, lock)
	b.pruneModes(state, now)
	return modeConfirmation(lock, choice, now)
}

func modeConfirmation(lock *chatModeLock, choice resourceChoice, now time.Time) panel {
	var h panelHTML
	h.line("🔒 <b>已锁定接收模式</b>")
	h.quote("🎯 目标：<b>"+panelLabel(choice.label())+"</b>", fmt.Sprintf("⏳ 有效期：<code>%d 分钟</code>（连续发送自动续期）", (lock.Expires.Sub(now)+time.Minute-1)/time.Minute))
	h.line("直接发送 " + supportedLinks(choice.Kind) + " 或 TXT 清单即可自动入队，发送 /cancel 随时退出。")
	return panel{
		modeGeneration: lock.Generation,
		text:           h.String(),
		rows:           keyboard{{button("🔓 退出模式", lock.clearData()), closeButton()}},
	}
}

func lockedTransferTarget(t *TelegramTransferTarget) *TelegramTransferTarget {
	return &TelegramTransferTarget{ID: t.ID, Name: safeLabel(t.Name), AccountID: t.AccountID, TargetCID: t.TargetCID, AssignedBotID: t.AssignedBotID}
}

func (b *Telegram) modePanel(ctx context.Context, state *telegramState, m *telegramMessage, kind string, now time.Time) panel {
	options := b.modeOptions(ctx, m, kind)
	if kind != "" && len(options) == 1 && options[0].hint == "" {
		return b.lockMode(state, m, options[0], now)
	}
	return b.modePicker(options, kind, false)
}

func (b *Telegram) modePicker(options []modeOption, kind string, second bool) panel {
	var h panelHTML
	h.line("🎯 <b>" + b.panelName() + " · 切换接收模式</b>")
	if len(options) == 0 {
		h.quote("此 Bot 尚未分配对应的接收模块，请在 Telegram 配置页分配。")
		return backPanel(h.String())
	}
	if len(options) > 99 {
		h.quote("接收目标超过 99 个，请使用具体模块命令或减少目录。")
		return backPanel(h.String())
	}
	var p panel
	var hints []string
	unavailable := 0
	for _, option := range options {
		label := safeLabel(option.choice.label())
		if option.hint != "" {
			unavailable++
			if unavailable <= 3 {
				hints = append(hints, "🔴 "+panelLabel(label)+" 暂不可用："+panelLabel(option.hint))
			}
			label = "🔴 暂不可用 · " + label
		} else {
			label = "🎯 " + label
		}
		p.rows = append(p.rows, []map[string]string{button(label, "mode:"+option.key)})
	}
	if unavailable == len(options) {
		h.quote(append([]string{"当前没有可用目标。"}, hints...)...)
		return backPanel(h.String())
	}
	h.quote(append([]string{"请选择接收模式，选定后 <code>10 分钟</code> 内可连续发送链接或 TXT 清单。"}, hints...)...)
	p.text = h.String()
	// 仍支持原来的 99 个目标，同时为返回和关闭保留两个按钮。
	if len(p.rows) > 98 {
		if second {
			p.rows = append(p.rows[50:], []map[string]string{button("◀️ 上一页", "nav:first."+kind)})
		} else {
			p.rows = append(p.rows[:50], []map[string]string{button("下一页 ▶️", "nav:next."+kind)})
		}
	}
	p.rows = append(p.rows, backRow())
	return p
}

func (b *Telegram) enqueueLocked(ctx context.Context, state *telegramState, update telegramUpdate, r telegramResources, document bool, now time.Time) bool {
	m := update.Message
	lock := state.mode(m)
	if lock == nil {
		return false
	}
	if !now.Before(lock.Expires) {
		state.clearMode(m.Chat.ID)
		return false
	}
	option, ok := b.findMode(ctx, m, lock.Key)
	if !ok {
		state.clearMode(m.Chat.ID)
		b.queueTextReply(state, update, m, "主账号、Bot 分配、目录或服务配置已变化或不可用，已退出锁定模式。本条未提交，请重新选择。")
		return true
	}
	kind := option.choice.Kind
	items := r.Shares
	compatible := len(r.CloudLinks) == 0
	if kind != "share_strm" && kind != "share_transfer" {
		compatible = len(r.Shares) == 0 && (kind == "cloud" || !r.HasMagnet)
		items = make([]messageShare, len(r.CloudLinks))
		for i, link := range r.CloudLinks {
			items[i].URL = link
		}
	}
	if !compatible || len(items) == 0 {
		b.sendPanel(state, update, panel{replyToSource: true, text: "当前模式仅支持 " + supportedLinks(kind) + "。本条未提交。", rows: keyboard{{button("🔓 退出模式", lock.clearData()), closeButton()}}}, 0, now)
		return true
	}
	hint := ed2kShareLinkLimitHint(kind, len(items))
	if hint == "" && len(items) > resourceLinkLimit(document) {
		hint = fmt.Sprintf("本次最多接收 %d 个链接，请拆分后重新发送", resourceLinkLimit(document))
	}
	if len(state.Queue) >= maxQueuedResourceBatches {
		hint = "Bot 任务队列已满，请稍后重新发送"
	}
	if hint != "" {
		b.queueTextReply(state, update, m, hint+"。本条未提交。")
		return true
	}
	b.enqueueResourceBatch(state, update.ID, m, items, option.choice, document, now)
	lock.Expires = now.Add(selectionLifetime)
	return true
}
