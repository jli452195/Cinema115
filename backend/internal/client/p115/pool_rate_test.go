package p115

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPoolBudgetDebugTraceIsRequestScoped(t *testing.T) {
	now := time.Unix(1000, 0)
	b := &RequestBudget{clock: func() time.Time { return now }, wait: func(_ context.Context, at time.Time) error { now = at; return nil }}
	plain := WithRequestBudget(context.Background(), b)
	if budgetEndpointContext(plain, "https://fake/files/search") != plain || withBudgetStage(plain, "instant_upload") != plain || WithDonorBudget(plain) != plain || WithBudgetSource(plain, "1") != plain {
		t.Fatal("未开启调试时仍标记请求分类")
	}
	ctx, trace := WithBudgetTrace(plain)
	for _, c := range []context.Context{
		budgetEndpointContext(ctx, "https://fake/files/search?cookie=secret"),
		budgetEndpointContext(WithBudgetSource(ctx, "1"), "https://fake/app/downurl?token=secret"),
		budgetEndpointContext(WithDonorBudget(ctx), "https://fake/files/get_info?id=secret"),
		WithBackgroundBudget(withBudgetStage(ctx, "credential_check")),
	} {
		if err := WaitRequestBudget(c, "UID=1_A"); err != nil {
			t.Fatal(err)
		}
	}
	if err := WaitRequestBudget(plain, "UID=1_A"); err != nil {
		t.Fatal(err)
	}
	stages, origins := trace.Snapshot()
	if len(stages) != 3 || len(origins) != 4 || stages["file_lookup"] != 2 || stages["direct_link"] != 1 || stages["credential_check"] != 1 {
		t.Fatal(stages)
	}
	for _, origin := range []string{"source", "target", "donor", "probe"} {
		if origins[origin] != 1 {
			t.Fatal(origins)
		}
	}
	stages["file_lookup"] = 999
	origins["source"] = 999
	fresh, sources := trace.Snapshot()
	if fresh["file_lookup"] != 2 || sources["source"] != 1 {
		t.Fatal("mutable stats map")
	}
}

func TestPoolBackgroundBudgetYieldsAndSharesCooling(t *testing.T) {
	b := &RequestBudget{waiting: 1, lastBackground: time.Now()}
	ctx := WithBackgroundBudget(WithRequestBudget(context.Background(), b))
	if err := WaitRequestBudget(ctx, "UID=1_A"); !errors.Is(err, ErrRateQueueFull) {
		t.Fatal("background queued behind foreground", err)
	}
	if b.waiting != 1 || !b.global.IsZero() {
		t.Fatal("后台让行不应消耗请求名额")
	}
	b.waiting = 0
	if err := WaitRequestBudget(ctx, "UID=1_A"); err != nil {
		t.Fatal(err)
	}
	ObserveRequestBudget(ctx, 429, time.Minute)
	if b.CoolingUntil() != b.cooling.UnixMilli() || b.waiting != 0 {
		t.Fatal("后台请求未触发全局冷却或未释放队列")
	}
	if err := WaitRequestBudget(WithRequestBudget(context.Background(), b), "UID=2_A"); !errors.Is(err, ErrShareThrottled) {
		t.Fatal("前台请求绕过全局冷却", err)
	}
}

func TestPoolBudgetVirtualClockSpacingAndRetryAfter(t *testing.T) {
	now := time.Unix(1000, 0)
	b := &RequestBudget{clock: func() time.Time { return now }, wait: func(ctx context.Context, at time.Time) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now = at
		return nil
	}}
	b.Configure(250*time.Millisecond, 50*time.Millisecond)
	ctx := WithRequestBudget(context.Background(), b)
	start := now
	for _, cookie := range []string{"UID=1_A", "UID=1_B", "UID=2_A"} {
		if err := WaitRequestBudget(ctx, cookie); err != nil {
			t.Fatal(err)
		}
	}
	if now.Sub(start) != 300*time.Millisecond {
		t.Fatal("incorrect UID/global spacing", now.Sub(start))
	}
	ObserveRequestBudget(ctx, 429, time.Minute)
	if err := WaitRequestBudget(ctx, "UID=3_A"); !errors.Is(err, ErrShareThrottled) {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if b.CoolingUntil() != 0 {
		t.Fatal("已到期的冷却不可继续持久化")
	}
	if err := WaitRequestBudget(ctx, "UID=3_A"); err != nil {
		t.Fatal("cooling did not end", err)
	}
	b.next["3"] = now.Add(4 * time.Second)
	if err := WaitRequestBudget(ctx, "UID=3_B"); !errors.Is(err, ErrRateQueueFull) {
		t.Fatal("unbounded scheduling", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := WaitRequestBudget(canceled, "UID=4_A"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if b.waiting != 0 {
		t.Fatal("cancel leaked queue")
	}
}

func TestPoolRequestBudgetCancellationAndGlobalThrottle(t *testing.T) {
	b := &RequestBudget{}
	ctx := WithRequestBudget(context.Background(), b)
	if err := WaitRequestBudget(ctx, "UID=1_A"); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, time.Millisecond)
	defer cancel()
	if err := WaitRequestBudget(deadline, "UID=1_B"); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrRateQueueFull) {
		t.Fatal("same UID escaped rate limit", err)
	}
	if b.waiting != 0 {
		t.Fatal("cancelled waiter leaked")
	}
	ObserveRequestBudget(ctx, 429, time.Minute)
	if err := WaitRequestBudget(ctx, "UID=2_A"); !errors.Is(err, ErrShareThrottled) {
		t.Fatal("429 escaped via another UID", err)
	}
	if time.Until(b.cooling) < 59*time.Second {
		t.Fatal("Retry-After shortened")
	}
}

func TestPoolRequestBudgetBoundedQueue(t *testing.T) {
	b := &RequestBudget{waiting: 64}
	ctx := WithRequestBudget(context.Background(), b)
	if err := WaitRequestBudget(ctx, "UID=1_A"); !errors.Is(err, ErrRateQueueFull) {
		t.Fatal(err)
	}
	b.waiting = 0
	b.next = map[string]time.Time{"1": time.Now().Add(4 * time.Second)}
	if err := WaitRequestBudget(ctx, "UID=1_B"); !errors.Is(err, ErrRateQueueFull) {
		t.Fatal("unbounded delay", err)
	}
}
