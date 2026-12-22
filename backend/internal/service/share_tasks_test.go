package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func TestDirectShareRetryTimeout(t *testing.T) {
	attempts := 0
	s, db, input := setupShareTasks(t, generateFunc(func(ctx context.Context, _ GenerateInput) (*GenerationResult, error) {
		attempts++
		if attempts == 1 {
			return nil, p115.ErrShareUnderReview
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < DirectShareGenerationTimeout-time.Minute {
			t.Error("普通分享重试仍使用短超时")
		}
		return &GenerationResult{Written: 6000, FileCount: 6000}, nil
	}))
	input.Mode = "direct"
	ctx := context.Background()
	if _, err := s.Generate(ctx, input); !errors.Is(err, p115.ErrShareUnderReview) {
		t.Fatal(err)
	}
	task := taskHistory(t, db)[0]
	if task.NextRetryAt == nil {
		t.Fatal("未安排审核重试")
	}
	if err := s.retryDue(ctx, *task.NextRetryAt); err != nil {
		t.Fatal(err)
	}
	if task = taskHistory(t, db)[0]; attempts != 2 || task.Status != "success" || task.Total != 6000 {
		t.Fatal("重试结果错误", attempts, task.Status, task.Total)
	}
}

func setupShareTasks(t *testing.T, gen MediaGenerator) (*ShareTasks, *storage.Store, GenerateInput) {
	t.Helper()
	root := t.TempDir()
	db, err := storage.Open(context.Background(), filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	settings, err := NewAutomationStore(filepath.Join(root, "automation.json"), root, "http://nas:8115")
	if err != nil {
		t.Fatal(err)
	}
	value := settings.Value()
	value.ReviewRetryEnabled = true
	value.ReviewRetryMax = 2
	if err := settings.Save(value); err != nil {
		t.Fatal(err)
	}
	return &ShareTasks{Store: db, Generator: gen, Settings: settings, Cookie: func() string { return "UID=42_A; SEID=private-cookie" }}, db, generationOptions(t)
}

func taskHistory(t *testing.T, db *storage.Store) []model.ShareTask {
	t.Helper()
	tasks, err := db.ListShareTasks(context.Background(), "", "", "", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func TestShareReviewRetryDelay(t *testing.T) {
	for _, tc := range []struct {
		capMinutes int
		seconds    []int
	}{
		{1, []int{45, 60, 60, 60, 60, 60, 60}},
		{6, []int{45, 120, 300, 360, 360, 360, 360}},
		{30, []int{45, 120, 300, 900, 1800, 1800, 1800}},
		{60, []int{45, 120, 300, 900, 1800, 3600, 3600}},
		{120, []int{45, 120, 300, 900, 1800, 3600, 7200, 7200}},
		{0, []int{45, 120, 300, 900, 1800, 1800, 1800}},
	} {
		for retries, seconds := range tc.seconds {
			if got := shareReviewRetryDelay(retries, tc.capMinutes); got != time.Duration(seconds)*time.Second {
				t.Errorf("上限 %d 分钟，已重试 %d 次，等待 %v，预期 %d 秒", tc.capMinutes, retries, got, seconds)
			}
		}
	}
}

func TestShareReviewRetrySchedule(t *testing.T) {
	ctx := context.Background()
	s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		return nil, p115.ErrShareUnderReview
	}))
	settings := s.Settings.Value()
	settings.ReviewRetryMinutes, settings.ReviewRetryMax = 6, 5
	if err := s.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := s.Generate(ctx, input)
	var waiting *ShareReviewRetryError
	if !errors.As(err, &waiting) || waiting.Delay != 45*time.Second {
		t.Fatal("首次重试应等待 45 秒", err)
	}
	for retries, step := range []struct {
		delay time.Duration
		text  string
	}{
		{45 * time.Second, "45 秒后自动重试（0/5）"},
		{2 * time.Minute, "2 分钟后自动重试（1/5）"},
		{5 * time.Minute, "5 分钟后自动重试（2/5）"},
		{6 * time.Minute, "6 分钟后自动重试（3/5）"},
		{6 * time.Minute, "6 分钟后自动重试（4/5）"},
	} {
		task := taskHistory(t, db)[0]
		if task.Status != "waiting_review" || task.Retries != retries || !strings.Contains(task.Error, step.text) {
			t.Fatalf("重试 %d 次后状态或提示错误：%s，%s", retries, task.Status, task.Error)
		}
		if task.NextRetryAt == nil || task.NextRetryAt.Before(start.Add(step.delay)) || task.NextRetryAt.After(task.UpdatedAt.Add(step.delay)) {
			t.Fatalf("重试 %d 次后应等待 %v，下次重试时间为 %v", retries, step.delay, task.NextRetryAt)
		}
		start = time.Now()
		if err := s.retryDue(ctx, *task.NextRetryAt); err != nil {
			t.Fatal(err)
		}
	}
	if task := taskHistory(t, db)[0]; task.Status != "review" || task.NextRetryAt != nil {
		t.Fatal("达到次数上限后仍安排重试", task.Status, task.NextRetryAt)
	}
}

func TestShareReviewRetryReason(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
		delay  time.Duration
		wait   string
	}{
		{p115.ErrShareSnapshotPending, "分享目录尚未就绪", 45 * time.Second, "45 秒"},
		{p115.ErrShareUnderReview, "分享正在审核中", 2 * time.Minute, "2 分钟"},
		{p115.ErrShareUnderReview, "分享正在审核中", 95 * time.Second, "1 分 35 秒"},
		{errors.Join(p115.ErrShareSnapshotPending, p115.ErrShareUnderReview), "分享正在审核中", 0, "10 分钟"},
	} {
		retry := &ShareReviewRetryError{Err: tc.err, Delay: tc.delay, Minutes: 10, Retries: 1, MaxRetries: 3}
		if retry.Error() != tc.reason+"，已安排 "+tc.wait+"后自动重试（1/3），无需重复提交" {
			t.Error(retry.Error())
		}
	}
}

func TestReviewRetryLimitAndSuccess(t *testing.T) {
	for _, passAt := range []int{2, 99} {
		name := "审核通过后完成"
		if passAt == 99 {
			name = "达到上限停止"
		}
		t.Run(name, func(t *testing.T) {
			calls := 0
			s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
				calls++
				if calls < passAt {
					return nil, p115.ErrShareUnderReview
				}
				return &GenerationResult{Written: 2, Files: make([]GeneratedSTRM, 2)}, nil
			}))
			if _, err := s.Generate(context.Background(), input); !errors.Is(err, p115.ErrShareUnderReview) {
				t.Fatal(err)
			}
			task := taskHistory(t, db)[0]
			if task.Status != "waiting_review" || task.NextRetryAt == nil || task.Retries != 0 || strings.Contains(string(task.Request), "UID=42_A; SEID=private-cookie") {
				t.Fatal("等待状态或凭证存储错误")
			}
			// 模拟重新装配调度器，不依赖原请求或内存队列。
			restarted := &ShareTasks{
				Store:     db,
				Generator: s.Generator,
				Settings:  s.Settings,
				Cookie:    s.Cookie,
			}
			for i := 0; i < 4; i++ {
				if err := restarted.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			task = taskHistory(t, db)[0]
			if passAt == 2 {
				if calls != 2 || task.Status != "success" || task.Retries != 1 || task.Written != 2 || task.NextRetryAt != nil {
					t.Fatal("审核通过未正确完成", task.Status, calls)
				}
			} else if calls != 3 || task.Status != "review" || task.Retries != 2 || task.NextRetryAt != nil || !strings.Contains(task.Error, "次数已用尽") {
				t.Fatal("超过最大重试次数", calls, task.Status)
			}
		})
	}
}

func TestSourceReviewSchedulesWithoutCloudMutation(t *testing.T) {
	fake := &transferFake{reviewStage: "source"}
	workflow, input := setupWorkflow(t, fake)
	s, db, _ := setupShareTasks(t, workflow)
	s.Cookie = workflow.Cookie
	s.Settings = workflow.Settings
	settings := s.Settings.Value()
	settings.ReviewRetryEnabled = true
	if err := s.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	input.Mode = "reshare"
	if _, err := s.Generate(context.Background(), input); !errors.Is(err, p115.ErrShareUnderReview) {
		t.Fatal(err)
	}
	if taskHistory(t, db)[0].Status != "waiting_review" || len(fake.calls) != 0 {
		t.Fatal("原分享审核未安排重试，或提前执行了云端写入")
	}
}

func TestReviewRetryReusesOwnShare(t *testing.T) {
	calls := 0
	s, db, input := setupShareTasks(t, generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		calls++
		if calls == 1 {
			return &GenerationResult{ReshareURL: "https://115cdn.com/s/own?password=new1", TempDirectoryID: "123"}, p115.ErrShareUnderReview
		}
		checkShareDeadline(t, ctx, 6*time.Hour)
		if in.Mode != "direct" || in.URL != "https://115cdn.com/s/own?password=new1" || in.Password != "" || in.CID != "0" {
			t.Fatal("重试没有复用新分享，可能重复转存")
		}
		return &GenerationResult{Written: 1, Files: make([]GeneratedSTRM, 1)}, nil
	}))
	input.Mode = "reshare"
	_, _ = s.Generate(context.Background(), input)
	if err := s.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	task := taskHistory(t, db)[0]
	if calls != 2 || task.Status != "success" || task.ShareURL == "" || task.Note == "" || task.Mode != "reshare" {
		t.Fatal("新分享或目录保留提示丢失")
	}
}

func TestReviewRetryStopsForOtherFailuresAndSettings(t *testing.T) {
	for _, kind := range []string{"http405", "unsafe-transfer", "disabled", "signed-out"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
				calls++
				if kind == "http405" {
					return nil, errors.New("HTTP 405")
				}
				return nil, p115.ErrShareUnderReview
			}))
			if kind == "unsafe-transfer" {
				input.Mode = "reshare"
			}
			_, _ = s.Generate(context.Background(), input)
			if kind == "disabled" {
				settings := s.Settings.Value()
				settings.ReviewRetryEnabled = false
				if err := s.Settings.Save(settings); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "signed-out" {
				s.Cookie = func() string { return "" }
			}
			if err := s.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			task := taskHistory(t, db)[0]
			if calls != 1 || task.NextRetryAt != nil || task.Status == "waiting_review" {
				t.Fatal("不应自动重新执行", kind)
			}
		})
	}
}

type failFinalTaskStore struct {
	ShareTaskStore
	writes int
}

func (s *failFinalTaskStore) SaveShareTask(ctx context.Context, t model.ShareTask) error {
	s.writes++
	if s.writes > 1 {
		return errors.New("磁盘已满")
	}
	return s.ShareTaskStore.SaveShareTask(ctx, t)
}

func TestShareTaskPersistenceFailureDoesNotScheduleRetry(t *testing.T) {
	s, db, input := setupShareTasks(t, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) { return nil, p115.ErrShareUnderReview }))
	s.Store = &failFinalTaskStore{ShareTaskStore: s.Store}
	_, err := s.Generate(context.Background(), input)
	var waiting *ShareReviewRetryError
	if err == nil || !strings.Contains(err.Error(), "磁盘已满") || errors.As(err, &waiting) {
		t.Fatal("没有报告持久化失败")
	}
	if err := db.InterruptShareTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	task := taskHistory(t, db)[0]
	if task.Status != "interrupted" {
		t.Fatal("中断任务被自动重放")
	}
	due, err := db.DueShareTasks(context.Background(), time.Now().Add(time.Hour))
	if err != nil || len(due) != 0 {
		t.Fatal("未保存的重试不应运行")
	}
}
