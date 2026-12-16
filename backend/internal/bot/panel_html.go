package bot

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"strm115/backend/internal/service"
)

// 先脱敏并限制原文，再转义。按钮是纯文本，不使用 HTML 实体。
func panelLabel(text string) string {
	return html.EscapeString(safeLabel(text))
}

// 每行只接收标签已闭合的片段，按完整行写入，始终为引用块结尾和省略号留出预算。
type panelHTML struct {
	out   strings.Builder
	runes int
	full  bool
}

func (h *panelHTML) line(line string)      { h.appendLines("", "", []string{line}) }
func (h *panelHTML) quote(lines ...string) { h.appendLines("<blockquote>", "</blockquote>", lines) }

func (h *panelHTML) appendLines(open, close string, lines []string) {
	if h.full || len(lines) == 0 {
		return
	}
	for i, line := range lines {
		if i == 0 {
			line = open + line
		}
		if h.out.Len() > 0 {
			line = "\n" + line
		}
		n := utf8.RuneCountInString(line)
		if h.out.Len()+len(line)+len(close)+len("…") > 3600 || h.runes+n+len(close)+1 > 3500 {
			if i == 0 {
				close = ""
			}
			h.full = true
			break
		}
		h.out.WriteString(line)
		h.runes += n
	}
	h.out.WriteString(close)
	h.runes += len(close)
	if h.full {
		h.out.WriteString("…")
	}
}

func (h *panelHTML) String() string { return h.out.String() }

func (b *Telegram) panelName() string {
	if name := panelLabel(b.BotName); name != "" {
		return name
	}
	return "Telegram Bot"
}

func (b *Telegram) helpPanel() panel {
	var h panelHTML
	h.line("📖 <b>" + b.panelName() + " · 使用帮助</b>")
	inputs := []string{"<b>📎 支持的输入与上限</b>"}
	if b.ShareEnabled || len(b.ShareTransferTargets) > 0 {
		inputs = append(inputs, supportedLinks("share_strm"))
	}
	if len(b.CloudDownloadTargets) > 0 {
		inputs = append(inputs, supportedLinks("cloud"))
	} else if len(b.ED2KSTRMTargets) > 0 || b.ED2KShareTarget != nil {
		inputs = append(inputs, supportedLinks("ed2k_strm"))
	}
	if b.receivesResources() {
		limit := maxDocumentResourceLinks
		if !b.ShareEnabled && len(b.ShareTransferTargets)+len(b.CloudDownloadTargets)+len(b.ED2KSTRMTargets) == 0 {
			limit = min(limit, service.MaxED2KShareLinks)
		}
		inputs = append(inputs, fmt.Sprintf("每条消息最多 <code>%d</code> 个链接，TXT 最多 <code>%d</code> 个、<code>%d KiB</code>。", maxMessageResourceLinks, limit, maxTelegramTextDocumentBytes>>10))
		if b.ED2KShareTarget != nil {
			inputs = append(inputs, fmt.Sprintf("ED2K 转分享每批最多 <code>%d</code> 个链接。", service.MaxED2KShareLinks))
		}
	} else {
		inputs = append(inputs, "仅支持下列指令，不接收链接或附件。")
	}
	h.quote(inputs...)
	commands := []string{"<b>⌨️ 本 Bot 可用指令</b>"}
	example := ""
	for _, cmd := range b.commands() {
		// Telegram 会把代码样式的指令变成复制按钮，保留纯文本才能直接点击发送。
		commands = append(commands, "/"+panelLabel(cmd.Command)+" "+panelLabel(cmd.Description))
		if example == "" && resourceCommand("/"+cmd.Command) != "" {
			example = panelLabel(cmd.Command)
		}
	}
	h.quote(commands...)
	if example != "" {
		h.quote("<b>💡 连续转发技巧</b>", "点击「切换接收模式」或单独发送 /"+example+" 锁定目标 <code>10 分钟</code>。连续转发链接自动入队，发 /cancel 随时退出。")
	}
	return backPanel(h.String())
}
