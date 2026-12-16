package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/service"
)

type fixedShareGenerator struct {
	prepared []service.AutomationSettings
}

func (g *fixedShareGenerator) PrepareTelegramGeneration(settings service.AutomationSettings) (func(context.Context) context.Context, error) {
	g.prepared = append(g.prepared, settings)
	return func(ctx context.Context) context.Context { return ctx }, nil
}

func (g *fixedShareGenerator) Generate(context.Context, service.GenerateInput) (*service.GenerationResult, error) {
	return &service.GenerationResult{Written: 1, ReshareURL: "https://115cdn.com/s/new?password=" + g.prepared[0].FixedSharePassword}, nil
}

func readRedactedState(t *testing.T, b *Telegram) telegramState {
	t.Helper()
	data, err := os.ReadFile(b.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Z9Qk") || strings.Contains(string(data), "W7Xj") {
		t.Fatal("固定分享提取码明文落盘")
	}
	return readED2KSTRMBotState(t, b.StatePath)
}

func TestTelegramShareSnapshotPersistenceAndDrift(t *testing.T) {
	b, _, _ := newShareResourceTestBot(t)
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "Z9Qk" })
	gen := &fixedShareGenerator{}
	b.Generator = gen
	now := time.Now()
	const link = "https://115.com/s/original"
	state := enqueueShareResourceSelection(t, b, now, link)
	panelSend(b, &state, now, "/share")
	panelSend(b, &state, now, link)
	if err := b.save(state); err != nil {
		t.Fatal(err)
	}
	state = readRedactedState(t, b)
	choice := state.ResourceSelections[0].Choices[0]
	if choice.ShareSettingsDigest == "" || state.ChatModes[0].Choice.ShareSettingsDigest != choice.ShareSettingsDigest || state.Queue[0].ShareSettingsDigest != choice.ShareSettingsDigest {
		t.Fatal("待选、锁定或入队缺少完整配置摘要")
	}
	ctx := context.Background()
	for _, txt := range []bool{false, true} {
		s := readRedactedState(t, b)
		s.Queue[0].TextDocument = txt
		if !b.startReadyBatch(&s, now) {
			t.Fatal("未启动批次")
		}
		if err := b.processBatchLink(ctx, &s); err != nil {
			t.Fatal(err)
		}
		if len(gen.prepared) == 0 || gen.prepared[0].FixedSharePassword != "Z9Qk" || !strings.Contains(s.Pending.Text, "password=Z9Qk") {
			t.Fatal("未使用实时完整设置或发送内容被修改")
		}
		saved := readRedactedState(t, b)
		if saved.ShareReplyDigest == "" {
			t.Fatal("未保护带提取码的结果")
		}
		b.restoreShareResults(&saved)
		if s.Pending.Text != saved.Pending.Text || s.Pending.PreviewURL != saved.Pending.PreviewURL || txt && s.Batch.TextResult.Shares[0] != saved.Batch.TextResult.Shares[0] {
			t.Fatal("同配置重启未能还原结果")
		}
		if !txt {
			if err := b.save(state); err != nil {
				t.Fatal(err)
			}
		}
	}
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "W7Xj" })
	stale := readRedactedState(t, b)
	b.restoreShareResults(&stale)
	if strings.Contains(stale.Pending.Text, "W7Xj") || strings.Contains(stale.Pending.Text, "Z9Qk") {
		t.Fatal("旧结果带出了其他配置的提取码")
	}
	b.enqueueResourceCallback(ctx, &state, resourceTestCallback(10, 7, 500, "0"), now)
	if len(state.Queue) != 1 || !strings.Contains(state.CallbackAnswers[0].Text, "重新发送") {
		t.Fatal("仅提取码变化时旧待选仍然生效")
	}
	if !b.startReadyBatch(&state, now) {
		t.Fatal("未取出旧队列")
	}
	if err := b.processBatchLink(ctx, &state); err != nil {
		t.Fatal(err)
	}
	if len(gen.prepared) != 2 || !strings.Contains(state.Pending.Text, "重新发送") {
		t.Fatal("仅提取码变化时旧队列仍然执行")
	}
	readRedactedState(t, b)
}

func TestTelegramShareLegacySnapshotMigration(t *testing.T) {
	b, _, _ := newShareResourceTestBot(t)
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "Z9Qk" })
	old := shareTestSnapshot(t, b)
	state := telegramState{
		Queue:              []*messageBatch{{Mode: "direct", ShareSettings: old, ChatID: 42, Items: resourceTestItems("https://115.com/s/a")}},
		ResourceSelections: []*pendingResourceSelection{{Choices: []resourceChoice{{Kind: "share_strm", ShareSettings: old}}, Expires: time.Now().Add(time.Minute)}},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.StatePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "W7Xj" })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.Run(ctx); err != nil {
		t.Fatal(err)
	}
	saved := readRedactedState(t, b)
	_, expected := b.shareSnapshot(*old)
	if saved.Queue[0].ShareSettingsDigest != expected || saved.ResourceSelections[0].Choices[0].ShareSettingsDigest != expected {
		t.Fatal("旧状态未使用自身设置迁移")
	}
	if _, err := b.shareGenerationContext(saved.Queue[0]); err == nil {
		t.Fatal("旧队列沿用新配置")
	}
}

func TestTelegramShareWindowSeparatesPasswordChanges(t *testing.T) {
	b := newBatchTestBot(t, nil)
	var s telegramState
	now := time.Now()
	for _, code := range []string{"Z9Qk", "W7Xj"} {
		changeShareTestSettings(t, b, func(c *service.AutomationSettings) {
			c.FixedSharePassword = code
			c.ReshareEnabled = true
			c.TGBatchWaitSeconds = 5
		})
		panelSend(b, &s, now, "https://115.com/s/source")
	}
	if len(s.Queue) != 2 || s.Queue[0].ShareSettingsDigest == s.Queue[1].ShareSettingsDigest {
		t.Fatal("配置不同的批次被合并")
	}
}

func TestTelegramHubShareMACAndLegacyUpgrade(t *testing.T) {
	base := newBatchTestBot(t, nil)
	changeShareTestSettings(t, base, func(s *service.AutomationSettings) { s.FixedSharePassword = "Z9Qk" })
	cfg := *shareTestSnapshot(t, base)
	newBot := func(secret, token string) *Telegram {
		t.Helper()
		h, err := NewHub(t.TempDir(), secret, base.Generator, base.Settings)
		if err != nil {
			t.Fatal(err)
		}
		m := h.newManager(BotProfile{ID: base.BotID, Token: token, AllowedChatIDs: "42", Enabled: true}, true)
		b, err := m.newWorker(m.config)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := newBot("server-secret-a", "123:test")
	restarted := newBot("server-secret-a", "123:rotated")
	other := newBot("server-secret-b", "123:test")
	safe, digest := b.shareSnapshot(cfg)
	_, same := restarted.shareSnapshot(cfg)
	_, different := other.shareSnapshot(cfg)
	raw, _ := json.Marshal(cfg)
	legacy := service.DirectLinkKey(string(raw))
	if !strings.HasPrefix(digest, "h1:") || digest == legacy || digest == different || digest != same || safe.FixedSharePassword != "" {
		t.Fatal("分享摘要未绑定服务端密钥或错误依赖 Bot 令牌")
	}
	const url = "https://115cdn.com/s/new?password=Z9Qk"
	state := telegramState{
		Batch:   &messageBatch{ChatID: 42, Next: 1, Items: resourceTestItems("https://115.com/s/original"), ShareSettings: safe, ShareSettingsDigest: legacy},
		Pending: &pendingReply{ChatID: 42, Text: "结果：" + url, PreviewURL: url},
	}
	oldReply := service.DirectLinkKey(state.Pending.Text, url)
	signedReply := b.shareResultDigest(&state)
	if signedReply == oldReply || signedReply == other.shareResultDigest(&state) || signedReply != restarted.shareResultDigest(&state) {
		t.Fatal("回复摘要未绑定服务端密钥")
	}
	state.ShareReplyDigest = oldReply
	state.mapShareResults(func(s string) string { return strings.ReplaceAll(s, "Z9Qk", "****") })
	if !b.sanitizeShareSnapshots(&state) || state.Batch.ShareSettingsDigest != digest || state.ShareReplyDigest != signedReply || b.sanitizeShareSnapshots(&state) {
		t.Fatal("旧摘要未能一次性迁移")
	}
	if err := b.save(state); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{legacy, oldReply, "server-secret-a", "Z9Qk"} {
		if strings.Contains(string(data), bad) {
			t.Fatal("持久化状态残留旧摘要、密钥或提取码")
		}
	}
	valid := readRedactedState(t, b)
	restarted.restoreShareResults(&valid)
	if valid.Pending.PreviewURL != url || valid.Pending.Text != "结果："+url {
		t.Fatal("同服务端密钥未恢复旧回复")
	}
	invalid := readRedactedState(t, b)
	other.restoreShareResults(&invalid)
	if invalid.Pending.PreviewURL != "" || !strings.Contains(invalid.Pending.Text, "管理页核对") {
		t.Fatal("服务端密钥变化后未安全降级")
	}
}

func TestTelegramShareLegacyModeAndTXTKeepBinding(t *testing.T) {
	b := newBatchTestBot(t, nil)
	b.shareKey = deriveShareKey("server-secret")
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "Z9Qk" })
	now := time.Now()
	var state telegramState
	panelSend(b, &state, now, "/share")
	m := cloudUpdate(2, 42, "private", "").Message
	lock := state.mode(m)
	want := lock.Key
	if !strings.HasPrefix(want, "share_strm.h1-") || len("mode:"+want) > 64 {
		t.Fatal("模式标识未签名或超过按钮长度")
	}
	// 模拟上版用配置原指纹、聊天和发送者共同计算标识的进度文件。
	safe, hash := shareFingerprint(*shareTestSnapshot(t, b))
	choice := resourceChoice{Kind: "share_strm", ShareSettings: safe, ShareSettingsDigest: hash}
	data, _ := json.Marshal([]any{b.BotID, m.Chat.ID, m.From.ID, choice, "", ""})
	sum := sha256.Sum256(data)
	lock.Key = "share_strm." + hex.EncodeToString(sum[:16])
	lock.Choice.ShareSettingsDigest = hash
	state.TextDocuments = []*pendingTextDocument{{ModeKey: state.documentMode(m)}, {TargetKeys: []string{lock.Key, "cloud.unchanged"}}}
	if !b.sanitizeShareSnapshots(&state) || b.sanitizeShareSnapshots(&state) {
		t.Fatal("旧分享标识迁移不幂等")
	}
	if lock.Key != want || state.TextDocuments[0].ModeKey != state.documentMode(m) || state.TextDocuments[1].TargetKeys[0] != want || state.TextDocuments[1].TargetKeys[1] != "cloud.unchanged" {
		t.Fatal("分享标识迁移改变了模式或附件归属")
	}
	b.restorePanels(context.Background(), &state, now)
	if len(state.Replies) != 1 || !strings.Contains(state.Replies[0].Text, "<b>已锁定接收模式</b>") {
		t.Fatal("升级时丢失有效确认")
	}
	changeShareTestSettings(t, b, func(s *service.AutomationSettings) { s.FixedSharePassword = "W7Xj" })
	b.restorePanels(context.Background(), &state, now)
	if len(state.Replies) != 0 || len(state.ChatModes) != 1 {
		t.Fatal("配置变化后错误补发确认或丢失拦截保护")
	}
}
