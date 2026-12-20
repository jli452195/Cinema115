package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

// 让重建的调度器从数据库读取一次到期任务，不等待真实重试间隔。
type dueReviewStore struct {
	*storage.Store
	stop context.CancelFunc
	ran  bool
}

func (s *dueReviewStore) DueShareTasks(ctx context.Context, now time.Time) ([]model.ShareTask, error) {
	if s.ran {
		s.stop()
		return nil, nil
	}
	s.ran = true
	return s.Store.DueShareTasks(ctx, now.Add(time.Hour))
}

func TestShareReviewReplyAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name, editError, failure string
		multi, mixed, document   bool
	}{
		{name: "审核通过"},
		{name: "耗尽", failure: "审核重试次数已用尽"},
		{name: "关闭重试", failure: "本次重试已停止"},
		{name: "原回执删除", editError: "message to edit not found"},
		{name: "超期", editError: "message can't be edited"},
		{name: "重复编辑", editError: "message is not modified"},
		{name: "两条等待", multi: true},
		{name: "第二条等待", multi: true, mixed: true},
		{name: "附件汇总", document: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "review.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			b := newBatchTestBot(t, nil)
			profile := BotProfile{ID: b.BotID, Token: b.Token, Enabled: true, AllowedChatIDs: "42,-77", Revision: 1}
			h := &Hub{Notifications: db, profiles: &BotProfiles{value: botProfileDocument{Profiles: []BotProfile{profile}}}}
			settings := b.Settings.Value()
			settings.ReviewRetryEnabled, settings.ReviewRetryMax = true, 1
			settings.ReshareEnabled = tc.multi
			if err := b.Settings.Save(settings); err != nil {
				t.Fatal(err)
			}
			cookie := func() string { return "UID=42_A" }
			const first = "https://115cdn.com/s/first?password=abcd"
			const second = "https://115cdn.com/s/second?password=efgh"
			const own = "https://115.com/s/merged?password=ijkl"
			gen := mergedTestGenerator{
				single: func(context.Context, service.GenerateInput) (*service.GenerationResult, error) {
					return &service.GenerationResult{}, p115.ErrShareUnderReview
				},
				merged: func(_ context.Context, inputs []service.GenerateInput) ([]service.BatchOutcome, error) {
					if len(inputs) != 2 || inputs[0].URL != first || inputs[1].URL != second {
						t.Fatal("批次原链接有误", inputs)
					}
					out := []service.BatchOutcome{
						{Result: &service.GenerationResult{ReshareURL: own}, RetryCID: "11", Err: p115.ErrShareUnderReview},
						{Result: &service.GenerationResult{ReshareURL: own}, RetryCID: "22", Err: p115.ErrShareUnderReview},
					}
					if tc.mixed {
						out[0].Result.Written, out[0].Err = 1, nil
					}
					return out, nil
				},
			}
			b.Generator = &service.ShareTasks{Store: db, Cookie: cookie, Settings: b.Settings, Notifier: h, Generator: gen}
			batch := &messageBatch{Mode: "direct", ShareSettings: shareTestSnapshot(t, b), ChatID: -77, MessageID: 101, ThreadID: 7, StatusMessageID: 900, TextDocument: tc.document, Items: []messageShare{{URL: first}}}
			if tc.multi {
				batch.Mode = "reshare"
				batch.Items = append(batch.Items, messageShare{URL: second})
				batch.SourceMessageIDs = []int64{101, 102}
			} else if tc.document {
				batch.SourceMessageIDs = []int64{103}
			}
			state := telegramState{Batch: batch}
			if err := b.processBatchLink(ctx, &state); err != nil {
				t.Fatal(err)
			}
			tasks, err := db.ListShareTasks(ctx, "", "", "", 10, 0)
			if err != nil || len(tasks) != len(batch.Items) {
				t.Fatal("批次任务数量错误", err)
			}
			for _, task := range tasks {
				var req struct {
					Reply service.ShareTelegramReply `json:"telegramReply"`
				}
				if err := json.Unmarshal(task.Request, &req); err != nil || req.Reply.BotID != "123" || strings.Contains(string(task.Request), b.Token) {
					t.Fatal("任务应仅保存数字 Bot ID", err)
				}
			}
			if !tc.document && (!strings.HasPrefix(state.Pending.Text, "⏳") || !strings.Contains(state.Pending.Text, "等待审核重试") || strings.Contains(state.Pending.Text, "❌") || strings.Contains(state.Pending.Text, "重新提交") || state.Pending.request()["link_preview_options"].(map[string]any)["is_disabled"] != true) {
				t.Fatal(state.Pending.Text)
			}
			if tc.document && (!strings.Contains(state.Pending.Text, "等待审核重试 1 条") || !strings.Contains(state.Pending.Text, "失败 0 条")) {
				t.Fatal(state.Pending.Text)
			}
			if due, err := db.DueShareReplyNotifications(ctx, "123", []int64{-77}, time.Now().Add(time.Hour)); err != nil || len(due) != 0 {
				t.Fatal("前台重复入队", due, err)
			}
			settings.TelegramEnabled = false
			settings.ReviewRetryEnabled = tc.name != "关闭重试"
			if err := b.Settings.Save(settings); err != nil {
				t.Fatal(err)
			}
			runCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			restarted := &service.ShareTasks{Store: &dueReviewStore{Store: db, stop: stop}, Cookie: cookie, Settings: b.Settings, Notifier: h, RetryWake: make(chan struct{}, 1),
				Generator: batchGeneratorFunc(func(context.Context, service.GenerateInput) (*service.GenerationResult, error) {
					if tc.failure != "" {
						return nil, p115.ErrShareUnderReview
					}
					return &service.GenerationResult{Written: 1}, nil
				})}
			restarted.RetryWake <- struct{}{}
			if err := restarted.Run(runCtx); err != nil {
				t.Fatal(err)
			}
			m := h.newManager(profile, false)
			var methods []string
			factory := m.newWorker
			m.newWorker = func(cfg BotConfig) (*Telegram, error) {
				if cfg.AllowedChatIDs != profile.AllowedChatIDs {
					t.Fatal("原聊天白名单被覆盖")
				}
				worker, err := factory(cfg)
				if err != nil {
					return nil, err
				}
				worker.HTTP = &http.Client{Transport: resourceRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					var body struct {
						recoveredMessage
						ChatID    int64 `json:"chat_id"`
						MessageID int64 `json:"message_id"`
						ThreadID  int64 `json:"message_thread_id"`
						Reply     struct {
							ID    int64 `json:"message_id"`
							Allow bool  `json:"allow_sending_without_reply"`
						} `json:"reply_parameters"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ChatID != -77 || !body.Preview.Disabled || body.Preview.URL != "" {
						t.Fatal(body, err)
					}
					if tc.failure == "" && (!strings.HasPrefix(body.Text, "✅") || !strings.Contains(body.Text, "完成")) || tc.failure != "" && (!strings.HasPrefix(body.Text, "❌") || !strings.Contains(body.Text, tc.failure)) {
						t.Fatal(body.Text)
					}
					wantReply := int64(101)
					if tc.document {
						wantReply = 103
					}
					if tc.multi {
						if strings.Contains(body.Text, second) {
							wantReply = 102
						} else if tc.mixed || !strings.Contains(body.Text, first) {
							t.Fatal("重试回执原链接有误", body.Text)
						}
						if !strings.Contains(body.Text, "新链接："+own) {
							t.Fatal("重试回执丢失新链接", body.Text)
						}
					}
					method := filepath.Base(r.URL.Path)
					methods = append(methods, method)
					if method == "editMessageText" {
						if body.MessageID != 900 || body.Reply.ID != 0 || body.ThreadID != 0 {
							t.Fatal(body)
						}
						if tc.editError != "" {
							return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"description":"` + tc.editError + `"}`))}, nil
						}
					} else if body.MessageID != 0 || body.Reply.ID != wantReply || !body.Reply.Allow || body.ThreadID != 7 {
						t.Fatal(body)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
				})}
				return worker, nil
			}
			for i := 0; i <= len(batch.Items); i++ {
				if err := m.deliverNotification(ctx, time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			want := "editMessageText"
			switch {
			case tc.multi && !tc.mixed:
				want = "sendMessage,sendMessage"
			case tc.mixed || tc.document:
				want = "sendMessage"
			case tc.editError != "" && tc.editError != "message is not modified":
				want = "editMessageText,sendMessage"
			}
			if strings.Join(methods, ",") != want {
				t.Fatal(methods, want)
			}
		})
	}
}

func TestShareReplyNotificationChecksCurrentChatAndRetryCycle(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	profile := BotProfile{ID: "bot-a", Token: "123:test", Enabled: true, AllowedChatIDs: "42", Revision: 1}
	h := &Hub{Notifications: db, profiles: &BotProfiles{value: botProfileDocument{Profiles: []BotProfile{profile}}}}
	m := h.newManager(profile, false)
	reply := service.ShareTelegramReply{BotConfigID: profile.ID, BotID: "123", ChatID: 42, EditMessageID: 98}
	notify := func(manual int) error {
		return h.NotifyShareReply(ctx, reply, "task", manual, service.GenerateInput{}, &service.GenerationResult{Written: 1}, nil)
	}
	for _, manual := range []int{0, 0, 1, 1} {
		if err := db.SaveShareTask(ctx, model.ShareTask{ID: "task", Status: "success", ManualRetries: manual}); err != nil {
			t.Fatal(err)
		}
		if err := notify(manual); err != nil {
			t.Fatal(err)
		}
	}
	due, err := db.DueShareReplyNotifications(ctx, "123", []int64{42}, time.Now().Add(time.Minute))
	if err != nil || len(due) != 2 || due[0].TaskID != "share-reply:task" || due[1].TaskID != "share-reply:task:1" {
		t.Fatal(due, err)
	}
	h.profiles.value.Profiles[0].Token = "456:rebound"
	if err := notify(2); !errors.Is(err, ErrConfig) {
		t.Fatal("同一配置换绑了其他 Bot 仍获准入队", err)
	}
	if pending, err := db.DueShareReplyNotifications(ctx, "456", []int64{42}, time.Now().Add(time.Minute)); err != nil || len(pending) != 0 {
		t.Fatal("原回执误发给新 Bot", pending, err)
	}
	profile.Revision++
	profile.AllowedChatIDs = "43"
	h.profiles.value.Profiles[0] = profile
	if err := notify(2); !errors.Is(err, ErrConfig) {
		t.Fatal("已移除聊天仍获准入队", err)
	}
	m.newWorker = func(BotConfig) (*Telegram, error) {
		t.Fatal("旧配置仍向移除的聊天发送回执")
		return nil, nil
	}
	if err := m.deliverNotification(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestShareReplyBackoffCannotOverwriteManualSuccess(t *testing.T) {
	ctx := context.Background()
	var edits []string
	m, dir := configTestManager(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID   int64  `json:"message_id"`
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.HasSuffix(r.URL.Path, "/editMessageText") || body.ID != 98 {
			t.Error("编辑请求错误", err, body)
		}
		edits = append(edits, body.Text)
		if len(edits) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	})
	db, err := storage.Open(ctx, filepath.Join(dir, "backoff.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.config = BotConfig{Token: "123:test", AllowedChatIDs: "42"}
	m.Notifications = db
	m.shareReplyChats = func() []int64 { return []int64{42} }
	now := time.Now().Add(time.Minute)
	queueAndDeliver := func(status string, retries int, key, text string) {
		t.Helper()
		task := model.ShareTask{ID: "task", Status: status, ManualRetries: retries}
		if err := db.SaveShareTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		n := model.TelegramNotification{TaskID: key, BotID: "123", ChatID: 42, EditMessageID: 98, Text: text}
		if err := db.EnqueueTelegramNotification(ctx, n); err != nil {
			t.Fatal(err)
		}
		if err := m.deliverNotification(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	queueAndDeliver("failed", 0, "share-reply:task", "失败")
	queueAndDeliver("success", 1, "share-reply:task:1", "成功")
	later := now.Add(time.Hour)
	if err := m.deliverNotification(ctx, later); err != nil {
		t.Fatal(err)
	}
	if strings.Join(edits, ",") != "失败,成功" {
		t.Fatal("旧失败覆盖了手动重试的成功结果", edits)
	}
	if pending, err := db.DueShareReplyNotifications(ctx, "123", []int64{42}, later); err != nil || len(pending) != 0 {
		t.Fatal("过期回执未作废", pending, err)
	}
}

func TestED2KShareNotificationRepliesOnlyToAllowedSource(t *testing.T) {
	var sends int
	m, dir := configTestManager(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			identityHandler(t, w, r)
			return
		}
		sends++
		var body struct {
			ChatID   int64  `json:"chat_id"`
			ThreadID int64  `json:"message_thread_id"`
			Text     string `json:"text"`
			Reply    struct {
				MessageID int64 `json:"message_id"`
			} `json:"reply_parameters"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ChatID != 42 || body.ThreadID != 7 || body.Reply.MessageID != 5 || !strings.Contains(body.Text, "https://115.com/s/example") {
			t.Errorf("分享结果未在原会话回复: %+v, %v", body, err)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	})
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(dir, "ed2k-notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.config = BotConfig{Token: "123:valid-token", AllowedChatIDs: "42,43", NotificationChatID: "42"}
	m.Notifications = db
	now := time.Now().UTC()
	batch, _, err := db.CreateED2KShareBatch(ctx, model.ED2KShareBatch{
		ID: "batch", RequestID: "request", Fingerprint: "hash", AccountID: "main", UID: "100", AccountRevision: 1,
		Status: "queued", CreatedAt: now, UpdatedAt: now, Items: []model.ED2KShareItem{{ID: "file"}},
		Private: json.RawMessage(`{"telegram":{"botId":"123","chatId":42,"messageId":5,"threadId":7}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	batch.Status, batch.Stage, batch.ShareURL, batch.Written, batch.Finished = "completed", "completed", "https://115.com/s/example", 1, true
	if _, err := db.SaveED2KShareBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	m.ed2kShareChats = func() []int64 { return []int64{43} }
	if err := m.deliverNotification(ctx, now.Add(time.Minute)); err != nil || sends != 0 {
		t.Fatalf("分享结果经通知聊天绕过原会话限制：发送 %d 次，%v", sends, err)
	}
	m.config.NotificationChatID = ""
	m.ed2kShareChats = func() []int64 { return []int64{42} }
	for i := 0; i < 2; i++ {
		if err := m.deliverNotification(ctx, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 1 {
		t.Fatalf("分享结果应只发送一次，实际发送 %d 次", sends)
	}
}

func TestNotificationPersistsRetriesAndDoesNotBroadcast(t *testing.T) {
	sends := 0
	m, dir := configTestManager(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			identityHandler(t, w, r)
			return
		}
		sends++
		var body struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
			Reply  any    `json:"reply_parameters"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.ChatID != -10077 || body.Reply != nil || !strings.Contains(body.Text, "成功 2 个") || !strings.Contains(body.Text, "目录校验成功") || !strings.Contains(body.Text, "回收站") {
			t.Error("通知目标或消息内容错误")
		}
		if sends == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":123}}`))
	})
	ctx := context.Background()
	if err := m.Save(ctx, BotConfig{Token: "123:valid-token", AllowedChatIDs: "42,43", NotificationChatID: " -10077 ", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, filepath.Join(dir, "notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	m.Notifications = db
	input := service.GenerateInput{URL: "https://115.com/s/source", Password: "abcd", Mode: "reshare"}
	result := &service.GenerationResult{Written: 2, MetadataWritten: 1, ReshareURL: "https://115.com/s/own?password=fwgl", Cleaned: true}
	if err := m.NotifyShareSuccess(ctx, "task", input, result, nil); err != nil {
		t.Fatal(err)
	}
	if sends != 0 {
		t.Fatal("通知入队执行了网络请求")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open(ctx, filepath.Join(dir, "notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.Notifications = db
	now := time.Now()
	if err := m.deliverNotification(ctx, now); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("重启后未读取待发送通知")
	}
	if err := m.deliverNotification(ctx, now); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("没有遵守失败重试间隔")
	}
	// 更换目标不能把旧任务转发给新聊天，也不能发送到原白名单的所有聊天。
	m.config.NotificationChatID = "99"
	if err := m.deliverNotification(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("旧通知被改发到新目标")
	}
	m.config.NotificationChatID = "-10077"
	m.config.Token = "456:another-token"
	if err := m.deliverNotification(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("旧通知改用了其他 Bot")
	}
	m.config.Token = "123:valid-token"
	if err := m.deliverNotification(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sends != 2 {
		t.Fatal("失败后未恢复发送")
	}
	if err := m.NotifyShareSuccess(ctx, "task", input, result, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.deliverNotification(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sends != 2 {
		t.Fatal("同一任务重复通知")
	}
}

func TestNotificationChatConfigValidationAndPersistence(t *testing.T) {
	m, dir := configTestManager(t, func(w http.ResponseWriter, r *http.Request) { identityHandler(t, w, r) })
	ctx := context.Background()
	if err := m.Save(ctx, BotConfig{Token: "123:valid-token", NotificationChatID: "-10077"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"0", "42,43", "@someone", "999999999999999999999"} {
		if err := m.Save(ctx, BotConfig{NotificationChatID: bad}); !errors.Is(err, ErrConfig) {
			t.Fatal("未拒绝无效目标", bad, err)
		}
		if m.View().NotificationChatID != "-10077" {
			t.Fatal("无效保存改变了原目标")
		}
	}
	reloaded, err := NewManager(dir, "test-secret", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.View().NotificationChatID != "-10077" {
		t.Fatal("通知目标没有持久化")
	}
	if err := m.Save(ctx, BotConfig{}); err != nil {
		t.Fatal(err)
	}
	if m.View().NotificationChatID != "" {
		t.Fatal("无法关闭独立通知")
	}
	if err := m.NotifyShareSuccess(ctx, "disabled", service.GenerateInput{}, nil, nil); err != nil {
		t.Fatal("未配置时不应入队", err)
	}
}

func TestBatchNotificationQueuesOneMergedSummary(t *testing.T) {
	m, dir := configTestManager(t, func(w http.ResponseWriter, r *http.Request) { identityHandler(t, w, r) })
	ctx := context.Background()
	if err := m.Save(ctx, BotConfig{Token: "123:valid-token", NotificationChatID: "42"}); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, filepath.Join(dir, "batch-notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.Notifications = db
	inputs := []service.GenerateInput{{URL: "https://115.com/s/source-a"}, {URL: "https://115.com/s/source-b"}}
	outcomes := []service.BatchOutcome{
		{Result: &service.GenerationResult{Written: 1, ReshareURL: "https://115.com/s/merged", Cleaned: true}},
		{Result: &service.GenerationResult{Written: 2, ReshareURL: "https://115.com/s/merged", Cleaned: true}},
	}
	if err := m.NotifyShareBatchSuccess(ctx, "batch:task", inputs, outcomes); err != nil {
		t.Fatal(err)
	}
	pending, err := db.DueTelegramNotifications(ctx, "123", 42, time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("合并批次通知数量错误：%d", len(pending))
	}
	text := pending[0].Text
	for _, want := range []string{"成功 2 个，失败 0 个", inputs[0].URL, inputs[1].URL, "生成 STRM：成功 3 个"} {
		if !strings.Contains(text, want) {
			t.Fatalf("合并通知缺少 %q：%s", want, text)
		}
	}
	if strings.Count(text, "https://115.com/s/merged") != 1 {
		t.Fatal("共同新分享链接重复显示", text)
	}
}
