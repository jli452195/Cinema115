package bot

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

// 依赖只返回可展示的概况，绝不把业务对象或上游错误直接序列化给 Telegram。
type botQuery func(context.Context) (string, error)

type queryCommand struct{ name, module, label, description, icon, title, short string }

var queryCommands = []queryCommand{
	{"follows", "追更通知", "追更概况", "查看追更与缺集概况", "📌", "追更概况", "追更通知"},
	{"anime", "动漫订阅通知", "动漫任务", "查看动漫订阅与任务状态", "📺", "动漫订阅与任务", "动漫订阅"},
	{"pool", "播放池通知", "播放池健康", "查看动态播放池健康状态", "🫧", "动态播放池健康", "播放池"},
	{"tasks", "ED2K 转 115 分享", "ED2K 任务", "查看 ED2K 转分享任务进度", "📋", "ED2K 转 115 分享任务", ""},
}

// 查询依赖只提供纯文本。先拆分汇总和明细，再对每个字段脱敏、转义，不信任返回的标签。
var metricNumber = regexp.MustCompile(`^[0-9]+(/[0-9]+)?$`)

func queryHTML(q queryCommand, text string) string {
	var h panelHTML
	h.line(q.icon + " <b>" + q.title + "</b>")
	summary, details, ok := strings.Cut(text, "\n")
	if !ok {
		h.quote(panelLabel(summary))
		return h.String()
	}
	metrics := strings.Fields(safeLabel(summary))
	for i, word := range metrics {
		metrics[i] = html.EscapeString(word)
		if metricNumber.MatchString(word) {
			metrics[i] = "<code>" + metrics[i] + "</code>"
		}
	}
	h.line(strings.Join(metrics, " "))
	var rows []string
	for _, line := range strings.SplitN(details, "\n", 11) {
		if len(rows) == 10 {
			break
		}
		dot, label, _ := strings.Cut(line, " ")
		switch dot {
		case "🔴", "🟡", "⚪", "🟢":
		default:
			dot, label = "⚪", line
		}
		name, state, hasState := strings.Cut(label, " · ")
		row := dot + " <b>" + panelLabel(name) + "</b>"
		if hasState {
			row += " · <code>" + panelLabel(state) + "</code>"
		}
		rows = append(rows, row)
	}
	h.quote(rows...)
	return h.String()
}

func (b *Telegram) query(name string) botQuery {
	switch name {
	case "follows":
		return b.FollowQuery
	case "anime":
		return b.AnimeQuery
	case "pool":
		return b.PoolQuery
	case "tasks":
		return b.ED2KShareQuery
	}
	return nil
}

func (b *Telegram) queryPanel(ctx context.Context, name string) panel {
	for _, q := range queryCommands {
		if q.name != name {
			continue
		}
		read := b.query(name)
		if read == nil {
			return backPanel(queryHTML(q, "此 Bot 尚未分配【"+q.module+"】模块，无法查询。"))
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		text, err := read(check)
		if err != nil || check.Err() != nil {
			text = q.label + "暂时无法查询，请稍后刷新或检查模块分配。"
			b.Logs.Append("Telegram", "", "Bot", "WARNING", q.label+"查询失败")
		} else if text == "" {
			text = q.label + "暂无数据。"
		} else if privateText.MatchString(text) {
			text = q.label + "包含无法安全展示的内容，请在管理页查看。"
		}
		return panel{text: queryHTML(q, text), query: name, rows: keyboard{refreshRow(name)}}
	}
	return backPanel("未识别该指令，发送 /help 查看本 Bot 支持的指令。")
}

func (h *Hub) bindQueries(b *Telegram, p BotProfile) {
	if p.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if h.Follows != nil && h.Follows.Store != nil {
		store := h.Follows.Store
		if cfg, err := store.FollowSettings(ctx); err == nil && cfg.BotID == p.ID {
			b.FollowQuery = func(ctx context.Context) (string, error) {
				current, err := store.FollowSettings(ctx)
				if err != nil || current.BotID != p.ID {
					return "", ErrModuleChanged
				}
				counts, err := store.FollowCounts(ctx, "", "", "")
				if err != nil {
					return "", err
				}
				list, err := store.FollowAttention(ctx)
				if err != nil {
					return "", err
				}
				return followSummary(counts, list), nil
			}
		}
	}
	if h.Anime != nil && h.Anime.Store != nil {
		store := h.Anime.Store
		if cfg, err := store.GetAnimeNotificationSettings(ctx); err == nil && cfg.BotID == p.ID {
			b.AnimeQuery = func(ctx context.Context) (string, error) {
				current, err := store.GetAnimeNotificationSettings(ctx)
				if err != nil || current.BotID != p.ID {
					return "", ErrModuleChanged
				}
				all, enabled, items, err := store.AnimeAttention(ctx)
				if err != nil {
					return "", err
				}
				return animeSummary(all, enabled, items), nil
			}
		}
	}
	if h.Playback != nil && h.Playback.Pool != nil && h.Playback.Pool.Settings().NotificationBotID == p.ID {
		b.PoolQuery = func(ctx context.Context) (string, error) {
			v, err := h.Playback.PoolOverview(ctx, p.ID)
			if err != nil {
				return "", err
			}
			return poolSummary(v), nil
		}
	}
}

func followSummary(counts map[string]int, items []storage.FollowAttention) string {
	var out strings.Builder
	fmt.Fprintf(&out, "追更中 %d · 已追平 %d · 待处理 %d · 已完结 %d · 已关闭 %d", counts["processing"], counts["caught_up"], counts["pending"], counts["completed"], counts["closed"])
	if len(items) == 0 {
		out.WriteString("\n暂无需要关注的作品。")
	}
	for _, item := range items[:min(8, len(items))] {
		kind := "剧集"
		if item.Kind == "movie" {
			kind = "电影"
		}
		label := map[string]string{"pending": "待处理", "processing": "追更中", "caught_up": "已追平"}[item.Status]
		dot := "🟢"
		if item.Failed {
			dot = "🔴"
		} else if item.Status == "pending" || item.Aired > item.Owned {
			dot = "🟡"
		}
		fmt.Fprintf(&out, "\n%s %s · %s · %s", dot, safeLabel(item.Title), kind, label)
		if item.CheckedAt > 0 {
			out.WriteString(" · " + time.Unix(item.CheckedAt, 0).Format("01-02 15:04"))
		}
		if item.Failed {
			out.WriteString(" · 检查失败")
		} else if item.Kind == "tv" && item.Aired > 0 {
			fmt.Fprintf(&out, " · 缺 %d 集", max(0, item.Aired-item.Owned))
		}
	}
	return out.String()
}

var blockCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,47}$`)

func animeSummary(total, enabled int, items []storage.AnimeAttention) string {
	var out strings.Builder
	fmt.Fprintf(&out, "订阅 %d · 已启用 %d", total, enabled)
	if len(items) == 0 {
		out.WriteString("\n暂无进行中或异常任务。")
	}
	states := map[string]string{"queued": "排队中", "submitting": "提交中", "unknown": "待核对", "accepted": "已接收", "downloading": "下载中", "completed": "下载完成", "failed": "下载失败", "blocked": "已阻塞", "pending": "待检查", "checking": "检查中", "verified": "已核验", "needs_review": "待人工处理"}
	for _, item := range items[:min(8, len(items))] {
		dot := "⚪"
		switch {
		case item.Download == "failed" || item.Download == "blocked" || item.File == "needs_review" || item.Organization == "needs_review" || item.Block != "":
			dot = "🔴"
		case item.Download == "unknown" || item.Organization == "unknown":
			dot = "🟡"
		case item.File == "verified" || item.Organization == "done":
			dot = "🟢"
		}
		out.WriteString("\n" + dot + " " + safeLabel(item.Title))
		if item.Episode > 0 {
			fmt.Fprintf(&out, " · 第 %d 集", item.Episode)
		}
		fmt.Fprintf(&out, " · %s · %s", states[item.Download], states[item.File])
		if label := map[string]string{"pending": "待整理", "working": "整理中", "unknown": "整理待核对", "needs_review": "整理需人工处理", "done": "已整理"}[item.Organization]; label != "" {
			out.WriteString(" · " + label)
		}
		if item.Block != "" {
			if blockCode.MatchString(item.Block) && !privateText.MatchString(item.Block) {
				out.WriteString(" · " + item.Block)
			} else {
				out.WriteString(" · 请在管理页核对")
			}
		}
	}
	return out.String()
}

func poolSummary(v service.PoolOverview) string {
	var out strings.Builder
	enabled := "未启用"
	if v.Enabled {
		enabled = "已启用"
	}
	policy := "多设备并行"
	if v.Policy.Mode == service.DevicePolicyHeartbeat {
		policy = fmt.Sprintf("单设备心跳熔断（%d 秒）", v.Policy.SilenceSeconds)
	}
	fmt.Fprintf(&out, "小号 %d · 健康 %d · 冷却 %d · 不可用 %d · 逻辑名额占用 %d/%d · 播放反代%s · %s", v.Total, v.Healthy, v.Cooling, v.Unavailable, v.Occupied, v.Capacity, enabled, policy)
	if len(v.Accounts) == 0 {
		out.WriteString("\n暂无小号。")
	}
	for _, a := range v.Accounts[:min(len(v.Accounts), 10)] {
		dot := "🔴"
		if a.State == "健康" {
			dot = "🟢"
		} else if a.State == "冷却" {
			dot = "🟡"
		}
		fmt.Fprintf(&out, "\n%s %s · %s", dot, safeLabel(a.Name), safeLabel(a.State))
		if a.Remaining > 0 {
			fmt.Fprintf(&out, " · 剩余 %d 秒", (a.Remaining+time.Second-1)/time.Second)
		}
	}
	return out.String()
}

var batchID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func taskSummary(s service.ED2KShareState) string {
	var out strings.Builder
	ready := "需检查配置"
	if s.Ready {
		ready = "就绪"
	}
	fmt.Fprintf(&out, "%s · 最近 %d 批 · 默认输出目录 %s", ready, min(len(s.Tasks), 8), safeLabel(s.DefaultOutputDir))
	if len(s.Tasks) == 0 {
		out.WriteString("\n暂无批次。")
	}
	for _, task := range s.Tasks[:min(8, len(s.Tasks))] {
		id := "批次"
		if batchID.MatchString(task.ID) {
			id = safeLabel(task.ID[:min(10, len(task.ID))])
		}
		status := map[string]string{"queued": "等待处理", "preparing": "准备文件", "publishing": "发布或回收中", "attention": "需在管理页核对", "completed": "生成完成"}[task.Status]
		if status == "" {
			status = "请在管理页核对"
		}
		dot := "🟡"
		switch task.Status {
		case "completed":
			dot = "🟢"
		case "queued":
			dot = "⚪"
		case "attention":
			dot = "🔴"
		}
		fmt.Fprintf(&out, "\n%s %s · %s · 就绪 %d/%d · 已写入 %d", dot, id, status, task.ReadyCount, task.Total, task.Written)
	}
	return out.String()
}
