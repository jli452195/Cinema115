package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

type botCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type commandScope struct {
	Type string `json:"type"`
}
type commandMenu struct {
	Scope    commandScope `json:"scope"`
	Commands []botCommand `json:"commands,omitempty"`
}

func (b *Telegram) groupShare() bool { return b.ShareEnabled && len(b.ShareTransferTargets) == 0 }
func (b *Telegram) receivesResources() bool {
	return b.ShareEnabled || len(b.ShareTransferTargets)+len(b.CloudDownloadTargets)+len(b.ED2KSTRMTargets) > 0 || b.ED2KShareTarget != nil
}

func (b *Telegram) commands() []botCommand {
	list := []botCommand{
		{"start", "查看本 Bot 功能与快捷菜单"},
		{"help", "查看使用说明与支持格式"},
		{"status", "查看模块就绪与任务队列"},
		{"cancel", "取消待选操作或退出锁定模式"},
	}
	add := func(enabled bool, name, desc string) {
		if enabled {
			list = append(list, botCommand{name, desc})
		}
	}
	add(b.ShareEnabled, "share", "115 分享生成 STRM")
	add(len(b.ShareTransferTargets) > 0, "transfer", "115 分享链接转存到网盘")
	add(len(b.CloudDownloadTargets) > 0, "cloud", "磁力/ED2K 离线转存")
	add(len(b.ED2KSTRMTargets) > 0, "ed2kstrm", "ED2K 生成 STRM")
	add(b.ED2KShareTarget != nil, "ed2kshare", "ED2K 转 115 分享并生成 STRM")
	for _, q := range queryCommands {
		add(b.query(q.name) != nil, q.name, q.description)
	}
	return list
}

func (b *Telegram) syncCommands(ctx context.Context, state *telegramState) {
	menus := []commandMenu{
		{Scope: commandScope{"all_private_chats"}, Commands: b.commands()},
		{Scope: commandScope{"all_group_chats"}},
		{Scope: commandScope{"default"}},
	}
	if b.groupShare() {
		menus[1].Commands = []botCommand{{"help", "查看群聊使用说明"}, {"status", "查看群聊接收状态"}}
	}
	data, _ := json.Marshal(menus)
	digest := sha256.Sum256(data)
	hash := hex.EncodeToString(digest[:])
	if state.CommandMenuHash == hash {
		return
	}
	// 远端分作用域更新，部分成功后即使配置回退也必须重新同步全部菜单。
	state.CommandMenuHash = ""
	if err := b.save(*state); err != nil {
		b.Logs.Append("Telegram", "", "Bot", "WARNING", "未能保存菜单待同步状态，下次启动时重试")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, menu := range menus {
		method := "setMyCommands"
		if len(menu.Commands) == 0 {
			method = "deleteMyCommands"
		}
		var ok bool
		if err := b.call(ctx, method, menu, &ok); err != nil || !ok {
			b.Logs.Append("Telegram", "", "Bot", "WARNING", "命令菜单同步失败，将在下次启动时重试，消息接收不受影响")
			return
		}
	}
	state.CommandMenuHash = hash
	if err := b.save(*state); err != nil {
		state.CommandMenuHash = ""
		b.Logs.Append("Telegram", "", "Bot", "WARNING", "未能保存命令菜单同步进度，下次启动时重试")
	}
}

// 只识别首词命令，群聊必须明确指定本 Bot。
func (b *Telegram) addressedCommand(m *telegramMessage) (string, bool) {
	words := strings.Fields(telegramMessageText(m))
	if len(words) == 0 || !strings.HasPrefix(words[0], "/") {
		return "", true
	}
	cmd, target, tagged := strings.Cut(words[0][1:], "@")
	if m.Chat.Type != "private" && (!tagged || b.BotUsername == "") {
		return "", false
	}
	if tagged && (target == "" || b.BotUsername != "" && !strings.EqualFold(target, b.BotUsername)) {
		return "", false
	}
	return strings.ToLower(cmd), true
}
