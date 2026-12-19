package tguser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const testBotUsername = "example_bot"

type memoryStore struct{ value string }

func (s *memoryStore) Value() string           { return s.value }
func (s *memoryStore) Save(value string) error { s.value = value; return nil }
func testClient(t *testing.T) *Client {
	t.Helper()
	c, err := New(&memoryStore{}, &memoryStore{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func TestAccountConfigAndSession(t *testing.T) {
	legacyConfig := `{"apiId":123,"apiHash":"` + strings.Repeat("b", 32) + `"}`
	legacy, err := New(&memoryStore{value: legacyConfig}, &memoryStore{})
	if err != nil || legacy.View().Bot != "" || !legacy.View().Configured || legacy.View().BotConfigured {
		t.Fatal("API 配置不应依赖资源 Bot", err)
	}
	c := testClient(t)
	if c.View().Bot != "" || c.View().Configured {
		t.Fatal("新配置不应预填 Bot")
	}
	secret := strings.Repeat("a", 32)
	if err := c.Save(context.Background(), Config{APIID: 123, APIHash: secret, Bot: testBotUsername}); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(context.Background(), Config{APIID: 123, Bot: testBotUsername}); err != nil {
		t.Fatal("留空应保留 hash", err)
	}
	data, _ := json.Marshal(c.View())
	if strings.Contains(string(data), secret) {
		t.Fatal("配置回显 API Hash")
	}
	restored, err := New(c.configStore, c.sessionStore)
	if err != nil || !restored.View().Configured || restored.View().Bot != testBotUsername {
		t.Fatal("配置不能恢复")
	}
	if err := c.Save(context.Background(), Config{APIID: 123, Bot: "@replacement_bot"}); err != nil || c.View().Bot != "replacement_bot" {
		t.Fatal("Bot 用户名不能独立修改", err)
	}
	if err := c.Save(context.Background(), Config{APIID: 123, Bot: "not-a-bot"}); !errors.Is(err, ErrInput) {
		t.Fatal("无效 Bot 用户名未被拒绝")
	}
	if err := c.Save(context.Background(), Config{APIID: 123, Bot: "  "}); err != nil || !c.View().Configured || c.View().BotConfigured {
		t.Fatal("清空 Bot 不应影响 API 配置", err)
	}
	store := encryptedSession{c.sessionStore}
	if err := store.StoreSession(context.Background(), []byte("session-bytes")); err != nil {
		t.Fatal(err)
	}
	value, err := store.LoadSession(context.Background())
	if err != nil || string(value) != "session-bytes" {
		t.Fatal("会话不能恢复")
	}
	if err := c.Save(context.Background(), Config{APIID: 456, APIHash: secret, Bot: "replacement_bot"}); err == nil {
		t.Fatal("带会话不能更换 API 身份")
	}
	release, err := c.exclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := c.Check(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("账号变更期间的读取未按调用方期限等待", err)
	}
	release()
	if !errors.Is(publicError(context.Canceled), context.Canceled) {
		t.Fatal("取消错误丢失")
	}
	if strings.Contains(publicError(errors.New("private "+secret)).Error(), secret) {
		t.Fatal("底层错误泄密")
	}
	if publicError(&tgerr.Error{Type: "PHONE_CODE_INVALID"}).Error() != "验证码不正确" {
		t.Fatal("验证码错误映射失败")
	}
}

func TestTelegramLoginMetadataAndResendGuards(t *testing.T) {
	c := testClient(t)
	if got := cleanPhone(" +86 (138)-0013 8000 "); got != "+8613800138000" || !phonePattern.MatchString(got) {
		t.Fatalf("手机号清洗错误：%q", got)
	}
	c.phone, c.codeHash, c.expires = "+8613800138000", "secret-hash", time.Now().Add(time.Minute)
	c.codeLength, c.codeDelivery = 6, "sms"
	c.resendAt = time.Now().Add(2 * time.Second)
	c.passwordHint = "家庭宠物名字"
	c.passwordNeeded = true
	view := c.View()
	if view.Stage != "password" || view.MaskedPhone != "+86****8000" || view.PasswordHint != "家庭宠物名字" {
		t.Fatalf("登录视图元数据缺失：%+v", view)
	}
	data, _ := json.Marshal(view)
	if strings.Contains(string(data), c.phone) || strings.Contains(string(data), c.codeHash) {
		t.Fatal("登录响应泄漏了明文手机号或验证码哈希")
	}
	c.passwordNeeded = false
	view = c.View()
	if view.Stage != "code" || view.CodeLength != 6 || view.CodeDelivery != "sms" || view.ResendAfterSec <= 0 {
		t.Fatalf("验证码元数据缺失：%+v", view)
	}
	if err := c.ResendCode(context.Background()); err == nil || !strings.Contains(err.Error(), "秒后") {
		t.Fatal("未拦截验证码重发冷却", err)
	}
	c.resendAt = time.Time{}
	c.expires = time.Now().Add(-time.Second)
	if err := c.ResendCode(context.Background()); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Fatal("未拒绝过期验证码流程", err)
	}
	if _, delivery := codeMetadata(&tg.AuthSentCodeTypeFragmentSMS{Length: 7}); delivery != "sms" {
		t.Fatal("Fragment SMS 渠道未识别")
	}
}

func TestQRLoginLifecycleAndFloodWait(t *testing.T) {
	c := testClient(t)
	c.config = Config{APIID: 123, APIHash: strings.Repeat("a", 32)}
	shown := make(chan string, 2)
	continueQR := make(chan struct{})
	c.qrRunner = func(ctx context.Context, _ Config, show func(string, time.Time)) error {
		show("tg://login?token=first", time.Now().Add(time.Minute))
		shown <- "first"
		select {
		case <-continueQR:
		case <-ctx.Done():
			return ctx.Err()
		}
		show("tg://login?token=refreshed", time.Now().Add(time.Minute))
		shown <- "refreshed"
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-continueQR:
			c.mu.Lock()
			c.authorized = true
			c.mu.Unlock()
			return nil
		}
	}
	started, err := c.StartQRLogin(context.Background())
	if err != nil || started.Status != "pending" || !strings.Contains(started.URL, "first") {
		t.Fatalf("扫码未返回首个二维码：%+v %v", started, err)
	}
	<-shown
	close(continueQR)
	<-shown
	deadline := time.Now().Add(time.Second)
	for c.QRLoginStatus(started.ID).Status == "pending" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := c.QRLoginStatus(started.ID); got.Status != "authorized" || got.URL != "" {
		t.Fatalf("扫码登录没有完成：%+v", got)
	}
	if got := c.QRLoginStatus("unknown"); got.Status != "cancelled" {
		t.Fatalf("未知扫码编号状态错误：%+v", got)
	}
	c.passwordNeeded, c.phone, c.expires = true, "", time.Now().Add(time.Minute)
	c.runOperation = func(context.Context, func(context.Context, *telegram.Client) error) error {
		return errors.New("simulated password attempt")
	}
	if err := c.SignIn(context.Background(), "", "password"); errors.Is(err, ErrLoginExpired) {
		t.Fatal("扫码触发的二步验证被手机号检查拒绝")
	}
	if got := publicError(tgerr.New(420, "FLOOD_WAIT_17")).Error(); got != "Telegram 请求频率受限，请 17 秒后再试" {
		t.Fatalf("FLOOD_WAIT 秒数提示错误：%s", got)
	}
}

func TestQRLoginCancel(t *testing.T) {
	c := testClient(t)
	c.config = Config{APIID: 123, APIHash: strings.Repeat("a", 32)}
	c.qrRunner = func(ctx context.Context, _ Config, show func(string, time.Time)) error {
		show("tg://login?token=temporary", time.Now().Add(time.Minute))
		<-ctx.Done()
		return ctx.Err()
	}
	started, err := c.StartQRLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.CancelQRLogin(started.ID)
	if got := c.QRLoginStatus(started.ID); got.Status != "cancelled" || got.URL != "" {
		t.Fatalf("扫码取消未清理 token：%+v", got)
	}
}

func TestQRLoginPasswordStageCarriesHint(t *testing.T) {
	c := testClient(t)
	c.config = Config{APIID: 123, APIHash: strings.Repeat("a", 32)}
	c.qrRunner = func(context.Context, Config, func(string, time.Time)) error {
		c.mu.Lock()
		c.passwordNeeded, c.passwordHint = true, "hint from Telegram"
		c.expires = time.Now().Add(10 * time.Minute)
		c.mu.Unlock()
		return errQRPasswordNeeded
	}
	started, err := c.StartQRLogin(context.Background())
	if err != nil || started.Status != "password" || started.Account.Stage != "password" || started.Account.PasswordHint != "hint from Telegram" {
		t.Fatalf("扫码二步验证阶段缺少官方 Hint：%+v %v", started, err)
	}
}

func TestAccountOfflineSelectionsSurviveLogoutAndSameOwnerLogin(t *testing.T) {
	c, f := relayClient(t)
	ctx := context.Background()
	f.photo = &tg.UserProfilePhoto{PhotoID: 888, DCID: 2}
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}
	seedRelay(c)
	c.relayPeers.Peers[0].AvatarID = "123"
	c.relayPeers.Peers[0].PhotoID, c.relayPeers.Peers[0].DCID = 123, 2
	c.channels = channelSettings{OwnerID: 42, Peers: []channelPeer{{Channel: Channel{ID: "100", Title: "saved search", AvatarID: "123"}, AccessHash: 456, PhotoID: 123, DCID: 2}}}
	if err := c.saveSettingsLocked(c.config, c.channels); err != nil {
		t.Fatal(err)
	}
	key := avatarKey{owner: 42, peer: "channel:100", photo: 123}
	c.avatarCache = map[avatarKey]avatarEntry{key: {data: []byte("cached-image"), mime: "image/png", expires: time.Now().Add(time.Hour)}}
	saved := c.configStore.Value()
	f.user.Store(0)
	if err := c.Check(ctx); err != nil || c.View().Authorized || c.View().AvatarID != "888" || c.View().Name != "account" {
		t.Fatal("offline state lost known account display metadata", err)
	}
	if c.configStore.Value() != saved || len(c.SavedRelayPeers()) != 3 || len(c.ChannelConfig().Channels) != 1 {
		t.Fatal("offline status modified saved selections")
	}
	starts := f.starts.Load()
	if data, _, err := c.RelayAvatar(ctx, "100", "123"); err != nil || string(data) != "cached-image" || f.starts.Load() != starts {
		t.Fatal("offline cache read attempted a Telegram connection", err)
	}
	if err := c.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	view := c.View()
	if view.HasSession || view.Authorized || view.Name != "" || view.AvatarID != "" || c.userID != 0 {
		t.Fatal("logout retained private current-account identity")
	}
	if len(c.SavedRelayPeers()) != 3 || len(c.ChannelConfig().Channels) != 1 {
		t.Fatal("logout erased owner-scoped selections")
	}
	starts = f.starts.Load()
	if data, _, err := c.RelayAvatar(ctx, "channel:100", "123"); err != nil || string(data) != "cached-image" || f.starts.Load() != starts {
		t.Fatal("saved channel cache became unavailable after logout", err)
	}
	if _, err := c.ListRelayPeers(ctx, ""); !errors.Is(err, ErrLogin) {
		t.Fatal("logout still allowed remote dialogs", err)
	}
	if _, err := c.PrepareRelay(ctx, "channel:100", "user:300", "", ""); !errors.Is(err, ErrLogin) {
		t.Fatal("saved metadata authorized a remote forwarding operation", err)
	}
	restored, err := New(c.configStore, c.sessionStore)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.Close)
	if len(restored.SavedRelayPeers()) != 3 || len(restored.ChannelConfig().Channels) != 1 || restored.View().Authorized {
		t.Fatal("restart could not show offline saved selections")
	}
	if err := c.sessionStore.Save("new-session"); err != nil {
		t.Fatal(err)
	}
	f.user.Store(42)
	if err := c.Check(ctx); err != nil || !c.View().Authorized || len(c.SavedRelayPeers()) != 3 || len(c.avatarCache) != 1 {
		t.Fatal("same-owner authentication erased selections or cached image", err)
	}
	f.dialogs = func([]tg.InputDialogPeerClass) (*tg.MessagesPeerDialogs, error) { return relayDialogs(), nil }
	if _, err := c.PrepareRelay(ctx, "channel:100", "user:300", "", ""); err != nil {
		t.Fatal("same-owner login could not reuse saved source and target", err)
	}
	f.user.Store(43)
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if len(c.SavedRelayPeers()) != 0 || len(c.ChannelConfig().Channels) != 0 || len(c.avatarCache) != 0 || c.relayPeers.OwnerID != 0 {
		t.Fatal("another owner inherited saved access hashes or image cache")
	}
	if _, _, err := c.RelayAvatar(ctx, "100", "123"); !errors.Is(err, ErrAvatarUnavailable) {
		t.Fatal("another account could read the previous owner's cached image", err)
	}
}
func TestBotLinksAndMultipleReplies(t *testing.T) {
	c := testClient(t)
	title := "[动画电影] 天气之子 (2019) {tmdb-568160} 4K 48.43G"
	text := "📁 本月剩余次数：734\n资源列表\n🔗 " + title + "\n第 1 页"
	offset := len(utf16.Encode([]rune(text[:strings.Index(text, title)])))
	message := &tg.Message{ID: 10, Message: text, Entities: []tg.MessageEntityClass{&tg.MessageEntityTextURL{Offset: offset, Length: len(utf16.Encode([]rune(title))), URL: "https://t.me/example_bot?start=resource_1"}}, ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButtonClass{&tg.KeyboardButtonCallback{Text: "下一页", Data: []byte("page2")}, &tg.KeyboardButtonCallback{Text: "悬赏资源", Data: []byte("pay")}}}}}}
	result, ok, err := c.parse(message, testBotUsername, "search:天气之子")
	if err != nil || !ok || len(result.Items) != 2 {
		t.Fatal("资源/分页识别失败", err)
	}
	action := c.results[result.Items[0].ID]
	if action.command != "/start resource_1" || result.Items[0].TMDBID != "568160" {
		t.Fatal("Bot 命令或 TMDB ID 错误")
	}
	if result.Items[1].Kind != "page" || result.Items[1].Title != "下一页" {
		t.Fatal("未过滤悬赏按钮")
	}
	reply, ok, err := c.parse(&tg.Message{ID: 11, Message: "https://115cdn.com/s/one?password=abcd\nhttps://115.com/s/two?password=efgh"}, testBotUsername, "")
	if err != nil || !ok || len(reply.Links) != 2 {
		t.Fatal("多分享解析失败")
	}
	single, _, _ := c.parse(&tg.Message{ID: 12, Message: "https://115.com/s/one\n提取码：abcd"}, testBotUsername, "")
	if len(single.Links) != 1 || !strings.Contains(single.Links[0], "password=abcd") {
		t.Fatal("独立提取码没有补齐")
	}
	denied, ok, _ := c.parse(&tg.Message{ID: 13, Message: "请先完成认证"}, testBotUsername, "")
	if !ok || len(denied.Links) != 0 {
		t.Fatal("认证失败回复不应变成资源")
	}
	for _, u := range []string{"https://t.me/other_bot?start=x", "https://evil.example/example_bot?start=x", "https://t.me/example_bot?start=%2Fpay", "https://t.me/example_bot?start="} {
		if botCommand(u, testBotUsername) != "" {
			t.Fatal("允许了非授权命令")
		}
	}
	if botCommand("https://t.me/replacement_bot?start=resource_1", "replacement_bot") != "/start resource_1" {
		t.Fatal("自定义 Bot 深链接未被接受")
	}
	for _, u := range []string{"javascript:alert(1)", "https://115.com.evil.example/s/x", "https://user@115.com/s/x"} {
		if shareLink(u) != "" {
			t.Fatal("非法分享链接未过滤")
		}
	}
	c.results["expired"] = storedAction{expires: time.Now().Add(-time.Minute)}
	if _, err := c.Select(context.Background(), "expired"); err == nil {
		t.Fatal("过期动作未拦截")
	}
}

func TestEditedAndMultipleReplies(t *testing.T) {
	replies := map[int]SearchResult{1: {Text: "第一条", Links: []string{"https://115.com/s/one"}}, 2: {Text: "第二条", Links: []string{"https://115.com/s/two"}}}
	if result := combineReplies(replies); len(result.Links) != 2 || result.Text != "第一条\n\n第二条" {
		t.Fatal("多条 Bot 回复未完整合并")
	}
	replies[1] = SearchResult{Text: "编辑后", Links: []string{"https://115.com/s/two"}}
	if result := combineReplies(replies); len(result.Links) != 1 || strings.Contains(result.Text, "第一条") {
		t.Fatal("消息编辑后残留旧内容")
	}
}

func TestParseOnlyExposesNextPage(t *testing.T) {
	c := testClient(t)
	message := &tg.Message{ID: 20, Message: "资源列表", ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButtonClass{
		&tg.KeyboardButtonCallback{Text: "上一页", Data: []byte("previous")},
		&tg.KeyboardButtonCallback{Text: "下一页", Data: []byte("next")},
	}}}}}
	result, _, err := c.parse(message, testBotUsername, "search:测试")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Title != "下一页" {
		t.Fatalf("应只暴露下一页操作：%+v", result.Items)
	}
	stored := c.results[result.Items[0].ID]
	if stored.kind != "page" || stored.searchKey != "search:测试" {
		t.Fatalf("分页动作没有关联原搜索：%+v", stored)
	}
}

func TestSearchReplyComplete(t *testing.T) {
	now := time.Now()
	if searchReplyComplete(SearchResult{}, false, time.Time{}, now, 2*time.Second) {
		t.Fatal("未识别的回复不能结束搜索")
	}
	if !searchReplyComplete(SearchResult{Empty: true}, true, now, now, 2*time.Second) {
		t.Fatal("明确的空结果应立即结束搜索")
	}
	result := SearchResult{Links: []string{"https://115.com/s/demo"}}
	if searchReplyComplete(result, true, now.Add(-time.Second), now, 2*time.Second) {
		t.Fatal("资源回复仍应等待连续消息")
	}
	if !searchReplyComplete(result, true, now.Add(-2*time.Second), now, 2*time.Second) {
		t.Fatal("资源回复静默两秒后应结束搜索")
	}
}
