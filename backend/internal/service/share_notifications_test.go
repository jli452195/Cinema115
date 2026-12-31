package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
)

type notificationFunc func(context.Context, string, string, GenerateInput, *GenerationResult, error) error

func (f notificationFunc) NotifyShareSuccess(ctx context.Context, botID, id string, in GenerateInput, r *GenerationResult, generationErr error) error {
	return f(ctx, botID, id, in, r, generationErr)
}

func TestShareSuccessNotificationOnlyAfterPersistedSuccess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  *GenerationResult
		err     error
		managed bool
		want    int
	}{
		{"网页成功", &GenerationResult{Written: 2}, nil, false, 1},
		{"Bot 已有回执", &GenerationResult{Written: 2}, nil, true, 0},
		{"已有成功文件后失败", &GenerationResult{Written: 1}, errors.New("清理失败"), false, 1},
		{"审核中", nil, p115.ErrShareUnderReview, false, 0},
		{"无新增", &GenerationResult{}, nil, false, 0},
		{"部分失败", &GenerationResult{Written: 1, Failed: 1}, nil, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) { return tc.result, tc.err }))
			settings := s.Settings.Value()
			settings.TelegramEnabled, settings.BotID = true, "test-bot"
			s.Settings.value = settings
			notified := 0
			s.Notifier = notificationFunc(func(ctx context.Context, botID, id string, in GenerateInput, r *GenerationResult, generationErr error) error {
				notified++
				history := taskHistory(t, db)
				wantStatus := "success"
				if tc.err != nil {
					wantStatus = "failed"
				}
				if botID != "test-bot" || len(history) != 1 || history[0].ID != id || history[0].Status != wantStatus || in.URL != input.URL || r != tc.result || !errors.Is(generationErr, tc.err) || ctx.Err() != nil {
					t.Error("通知早于成功落盘或丢失结果")
				}
				return errors.New("模拟通知队列写入失败")
			})
			ctx := context.Background()
			if tc.managed {
				ctx = WithShareReplyManaged(ctx)
			}
			_, err := s.Generate(ctx, input)
			if !errors.Is(err, tc.err) || notified != tc.want {
				t.Fatal("通知改变任务结果或发送次数错误", err, notified)
			}
		})
	}
}

func TestShareLegacyTelegramReviewRetrySendsIndependentSuccessNotification(t *testing.T) {
	calls, notified := 0, 0
	s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		calls++
		if calls == 1 {
			return nil, p115.ErrShareUnderReview
		}
		return &GenerationResult{Written: 1}, nil
	}))
	settings := s.Settings.Value()
	settings.TelegramEnabled, settings.BotID = true, "test-bot"
	s.Settings.value = settings
	s.Notifier = notificationFunc(func(context.Context, string, string, GenerateInput, *GenerationResult, error) error {
		notified++
		return nil
	})
	ctx := WithShareReplyManaged(WithGenerationSource(context.Background(), "Telegram"))
	if _, err := s.Generate(ctx, input); !errors.Is(err, p115.ErrShareUnderReview) {
		t.Fatal(err)
	}
	if notified != 0 {
		t.Fatal("初次审核失败不应发送成功通知")
	}
	if err := s.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if notified != 1 || calls != 2 || taskHistory(t, db)[0].Status != "success" {
		t.Fatal("后台重试成功未发送通知")
	}
}

func TestDirectSharePartialReviewNotifiesOnlyAfterRetry(t *testing.T) {
	s, db, input := setupShareTasks(t, nil)
	input.Mode = "direct"
	s.Settings.value.TelegramEnabled, s.Settings.value.BotID = true, "test-bot"
	review := true
	client := shareListFunc(func(_ context.Context, _ *p115.ShareInfo, _ string, offset int, _ string) (*p115.SharePage, error) {
		if review && offset == 1 {
			return nil, p115.ErrShareUnderReview
		}
		id := []string{"1", "2"}[offset]
		return &p115.SharePage{Count: 2, Offset: offset, Files: []p115.ShareFile{{ID: id, Name: id + ".mkv", Size: 2 << 20, SHA1: "0123456789ABCDEF0123456789ABCDEF01234567"}}}, nil
	})
	s.Generator = &STRMGenerator{Root: s.Settings.root, Cookie: s.Cookie, Client: client}
	var ids []string
	s.Notifier = notificationFunc(func(_ context.Context, _ string, id string, _ GenerateInput, r *GenerationResult, err error) error {
		ids = append(ids, id)
		if err != nil || r.Written != 2 {
			t.Error("审核期间误发成功通知", err)
		}
		return nil
	})
	ctx := context.Background()
	r, err := s.Generate(ctx, input)
	task := taskHistory(t, db)[0]
	if !errors.Is(err, p115.ErrShareUnderReview) || r.Written != 1 || task.Status != "waiting_review" || task.NextRetryAt == nil || len(ids) != 0 {
		t.Fatal("部分写入后等待审核时未保持静默", err, task.Status, ids)
	}
	review = false
	if err := s.retryDue(ctx, *task.NextRetryAt); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != task.ID || taskHistory(t, db)[0].Status != "success" {
		t.Fatal("审核重试成功未使用原任务键通知一次", ids)
	}
}

type shareReplyRecorder struct {
	notificationFunc
	replies []ShareTelegramReply
	manual  []int
	errs    []error
	results []*GenerationResult
}

func (n *shareReplyRecorder) NotifyShareReply(_ context.Context, reply ShareTelegramReply, _ string, manual int, _ GenerateInput, result *GenerationResult, err error) error {
	n.results = append(n.results, result)
	n.replies = append(n.replies, reply)
	n.manual = append(n.manual, manual)
	n.errs = append(n.errs, err)
	return nil
}

func TestShareReplyRetrySilentUntilTerminalAndManualRetry(t *testing.T) {
	calls := 0
	s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		calls++
		if calls < 4 {
			return &GenerationResult{Written: 1}, p115.ErrShareUnderReview
		}
		return &GenerationResult{Written: 2}, nil
	}))
	s.Settings.value.AccountID = "primary"
	s.AccountCookie = func(string) string { return "UID=42_A" }
	n := &shareReplyRecorder{notificationFunc: func(context.Context, string, string, GenerateInput, *GenerationResult, error) error {
		t.Fatal("原会话回执不应再触发独立成功通知")
		return nil
	}}
	s.Notifier = n
	reply := ShareTelegramReply{BotConfigID: "bot", ChatID: 42, SourceMessageID: 9, EditMessageID: 10}
	ctx := context.Background()
	if _, err := s.Generate(WithShareTelegramReply(WithShareReplyManaged(ctx), reply), input); !errors.Is(err, p115.ErrShareUnderReview) {
		t.Fatal(err)
	}
	restarted := &ShareTasks{Store: db, Generator: s.Generator, Settings: s.Settings, AccountCookie: s.AccountCookie, Notifier: n}
	retry := func() {
		t.Helper()
		if err := restarted.retryDue(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	retry()
	if calls != 2 || len(n.replies) != 0 {
		t.Fatal("首次或中间重试重复入队", n.replies)
	}
	retry()
	task := taskHistory(t, db)[0]
	if task.Status != "review" || len(n.replies) != 1 || !reflect.DeepEqual(n.replies[0], reply) || n.manual[0] != 0 || n.errs[0] == nil || n.errs[0].Error() != task.Error {
		t.Fatal(task.Status, n)
	}
	if results, err := restarted.RetryTasks(ctx, []string{task.ID}); err != nil || len(results) != 1 || !results[0].Accepted {
		t.Fatal(results, err)
	}
	restarted.AccountCookie = func(string) string { return "" }
	retry()
	if calls != 3 || len(n.replies) != 2 || n.manual[1] != 1 || n.errs[1] == nil || taskHistory(t, db)[0].Status != "cancelled" {
		t.Fatal("账号失效未取消手动重试或复用了上一轮通知编号", n)
	}
	restarted.AccountCookie = s.AccountCookie
	if results, err := restarted.RetryTasks(ctx, []string{task.ID}); err != nil || len(results) != 1 || !results[0].Accepted {
		t.Fatal(results, err)
	}
	retry()
	if len(n.replies) != 3 || !reflect.DeepEqual(n.replies[2], reply) || n.manual[2] != 2 || n.errs[2] != nil {
		t.Fatal("手动重试终态错误", n)
	}
}
