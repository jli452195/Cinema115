package service

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type driveSTRMLifeFake func(context.Context, int, int, string) (p115.LifeEventPage, error)

// 同步测试显式消费缓存，生产中的 Check 只等待共享采集完成。
func checkAndConsumeLifeEvents(ctx context.Context, r *DriveSTRMEvents) error {
	if err := r.Check(ctx); err != nil {
		return err
	}
	return consumeCachedLifeEvents(ctx, r)
}

func consumeCachedLifeEvents(ctx context.Context, r *DriveSTRMEvents) error {
	for {
		worked := false
		for _, name := range []string{"strm", "organize"} {
			s := r.Hub.consumers[name]
			if _, ok := s.Read(); !ok {
				continue
			}
			worked = true
			if err := r.ConsumeOnce(ctx, name); err != nil {
				return err
			}
		}
		if !worked {
			return r.Hub.checkpoint(ctx)
		}
	}
}

func (f driveSTRMLifeFake) LifeEvents(ctx context.Context, offset, limit int, cookie string) (p115.LifeEventPage, error) {
	return f(ctx, offset, limit, cookie)
}

type driveSTRMObservedSettings struct {
	DriveSTRMStore
	reads    chan struct{}
	settings atomic.Value
}

func (s *driveSTRMObservedSettings) GetDriveSTRMSettings(ctx context.Context) (model.DriveSTRMSettings, error) {
	if err := ctx.Err(); err != nil {
		return model.DriveSTRMSettings{}, err
	}
	value := s.settings.Load().(model.DriveSTRMSettings)
	select {
	case s.reads <- struct{}{}:
	default:
	}
	return value, nil
}

func (s *driveSTRMObservedSettings) SaveDriveSTRMSettings(ctx context.Context, value model.DriveSTRMSettings) error {
	if err := s.DriveSTRMStore.SaveDriveSTRMSettings(ctx, value); err != nil {
		return err
	}
	s.settings.Store(value)
	return nil
}

func TestDriveSTRMEventLoopAppliesPeriodsAndManualCheckRemainsIndependent(t *testing.T) {
	s, _ := driveSTRMEventFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings, _ := s.Settings(ctx)
	settings.EventIntervalSeconds = 0
	if _, err := s.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	reads := make(chan struct{}, 1)
	observed := &driveSTRMObservedSettings{DriveSTRMStore: s.Store, reads: reads}
	observed.settings.Store(settings)
	s.Store = observed
	var requests atomic.Int32
	called := make(chan struct{}, 1)
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(context.Context, int, int, string) (p115.LifeEventPage, error) {
		requests.Add(1)
		select {
		case called <- struct{}{}:
		default:
		}
		return p115.LifeEventPage{}, nil
	}))
	done := make(chan struct{})
	go func() { defer close(done); r.run(ctx, time.Millisecond) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("event worker did not stop")
		}
	}()
	waitReads := func() {
		t.Helper()
		for range 3 {
			select {
			case <-reads:
			case <-time.After(time.Second):
				t.Fatal("event worker stopped refreshing local settings")
			}
		}
	}
	waitReads()
	if requests.Load() != 0 {
		t.Fatal("disabled watcher requested 115")
	}
	settings.EventIntervalSeconds = 20
	if _, err := s.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("period change did not enable the waiting worker")
	}
	settings.EventIntervalSeconds = 0
	if _, err := s.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	waitReads()
	if requests.Load() != 1 {
		t.Fatal("closing the watcher caused another upstream request")
	}
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil || requests.Load() != 2 {
		t.Fatalf("manual check obeyed disabled automatic period: calls=%d err=%v", requests.Load(), err)
	}
}

func TestDriveSTRMEventFailureBackoffNeverShortensSelectedPeriod(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		seconds, failures int
		delay             time.Duration
	}{
		{20, 0, 20 * time.Second},
		{20, 1, 40 * time.Second},
		{20, 4, 5 * time.Minute},
		{20, 50, 5 * time.Minute},
		{300, 1, 5 * time.Minute},
		{1800, 1, 30 * time.Minute},
	} {
		settings := model.DriveSTRMSettings{EventIntervalSeconds: tc.seconds}
		if driveSTRMEventDue(settings, now, tc.failures, now.Add(tc.delay-time.Nanosecond)) ||
			!driveSTRMEventDue(settings, now, tc.failures, now.Add(tc.delay)) {
			t.Fatalf("event retry ignored period=%d failures=%d", tc.seconds, tc.failures)
		}
	}
	if driveSTRMEventDue(model.DriveSTRMSettings{}, time.Time{}, 0, now) {
		t.Fatal("zero period was treated as immediately due")
	}
}

func driveSTRMEventFixture(t *testing.T) (*DriveSTRMService, *storage.Store) {
	t.Helper()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "drive-events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("关闭事件测试数据库: %v", err)
		}
	})
	accounts := &P115Accounts{value: accountDocument{Accounts: []P115Account{{ID: "main", Primary: true, Cookie: "UID=42_A", Revision: 1}}}}
	s := NewDriveSTRMService(db, accounts, nil, t.TempDir())
	settings := model.DefaultDriveSTRMSettings()
	settings.BaseURL, settings.VideoExtensions = "https://cinema.example", "mkv"
	if _, err := s.SaveSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	mapping := model.DriveSTRM{ID: "mapping", AccountID: "main", SourceCID: "10", Enabled: true, UpdatedAt: time.Now()}
	if err := db.SaveDriveSTRM(context.Background(), mapping); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveDriveSTRMFile(context.Background(), model.DriveSTRMFile{MappingID: mapping.ID, FileID: "20", ParentCID: "10", Path: "Season 01", Directory: true}); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func TestDriveSTRMEventsBaselineThenCoalesceOnlyKnownScopes(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	ctx := context.Background()
	var events []p115.LifeEvent
	client := driveSTRMLifeFake(func(_ context.Context, offset, limit int, cookie string) (p115.LifeEventPage, error) {
		if cookie != "UID=42_A" || offset != 0 {
			t.Fatal("reader changed credentials or unexpectedly paged")
		}
		if len(events) == 1 && limit != 1 {
			t.Fatal("initial baseline should read only the head")
		}
		return p115.LifeEventPage{Count: len(events), Events: events}, nil
	})
	r := NewDriveSTRMEvents(s, client)
	events = []p115.LifeEvent{{ID: "100", Type: 8}}
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	first, _ := db.GetDriveSTRM(ctx, "mapping")
	if !first.Queued || !reflect.DeepEqual(first.PendingDirectories, []string{"10"}) {
		t.Fatalf("initial scan not durable before baseline: %+v", first)
	}
	first.Queued, first.PendingDirectories = false, nil
	if err := db.SaveDriveSTRM(ctx, first); err != nil {
		t.Fatal(err)
	}
	events = []p115.LifeEvent{
		{ID: "104", Type: 2, ParentID: "20", FileID: "30"},
		{ID: "103", Type: 2, ParentID: "20", FileID: "31"},
		{ID: "102", Type: 2, ParentID: "999", FileID: "32"},
		{ID: "101", Type: 8, ParentID: "10", FileID: "33"},
		{ID: "100", Type: 8},
	}
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	updated, _ := db.GetDriveSTRM(ctx, "mapping")
	cursor, _ := db.LoadDriveSTRMCursor(ctx, "main")
	if cursor != "104" || !reflect.DeepEqual(updated.PendingDirectories, []string{"20"}) {
		t.Fatalf("unrelated scope triggered scan or cursor lost: cursor=%s pending=%v", cursor, updated.PendingDirectories)
	}
	if r.State().LastCheckedAt.IsZero() || r.State().LastError != "" {
		t.Fatal("reader status unavailable")
	}
}

type driveSTRMFailQueueStore struct {
	DriveSTRMStore
	fail bool
}

func (s *driveSTRMFailQueueStore) SaveDriveSTRM(ctx context.Context, value model.DriveSTRM) error {
	if s.fail {
		return errors.New("queue disk failure")
	}
	return s.DriveSTRMStore.SaveDriveSTRM(ctx, value)
}

func TestDriveSTRMEventsDoNotAdvancePastUncommittedQueue(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	s.Store = &driveSTRMFailQueueStore{DriveSTRMStore: db, fail: true}
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(context.Context, int, int, string) (p115.LifeEventPage, error) {
		return p115.LifeEventPage{Count: 1, Events: []p115.LifeEvent{{ID: "100", Type: 2, ParentID: "10"}}}, nil
	}))
	if err := checkAndConsumeLifeEvents(context.Background(), r); err == nil {
		t.Fatal("queue failure hidden")
	}
	if cursor, _ := db.LoadDriveSTRMCursor(context.Background(), "main"); cursor != "" {
		t.Fatal("cursor advanced without durable queue")
	}
	s.Store.(*driveSTRMFailQueueStore).fail = false
	if err := checkAndConsumeLifeEvents(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if cursor, _ := db.LoadDriveSTRMCursor(context.Background(), "main"); cursor != "100" {
		t.Fatal("failed event not replayed")
	}
}

func TestDriveSTRMEventsCanceledWaitDoesNotStartConcurrentRead(t *testing.T) {
	s, _ := driveSTRMEventFixture(t)
	started := make(chan struct{})
	var calls atomic.Int32
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(ctx context.Context, _, _ int, _ string) (p115.LifeEventPage, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-ctx.Done()
		return p115.LifeEventPage{}, ctx.Err()
	}))
	firstCtx, firstCancel := context.WithCancel(context.Background())
	defer firstCancel()
	finished := make(chan error, 1)
	go func() { finished <- r.Check(firstCtx) }()
	<-started
	waitCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Check(waitCtx); !errors.Is(err, context.Canceled) {
		t.Fatal("queued manual check ignored cancellation", err)
	}
	if calls.Load() != 1 {
		t.Fatal("concurrent upstream reads escaped gate")
	}
	firstCancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDriveSTRMEventsDisabledMappingsMakeNoUpstreamRequests(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	ctx := context.Background()
	value, _ := db.GetDriveSTRM(ctx, "mapping")
	value.Enabled = false
	if err := db.SaveDriveSTRM(ctx, value); err != nil {
		t.Fatal(err)
	}
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(context.Context, int, int, string) (p115.LifeEventPage, error) {
		t.Error("disabled mappings should make no history requests")
		return p115.LifeEventPage{}, nil
	}))
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func TestDriveSTRMEventsPersistHeadAfterAllHistoryPagesAreQueued(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	ctx := context.Background()
	if err := db.SaveDriveSTRMCursor(ctx, "main", "1"); err != nil {
		t.Fatal(err)
	}
	pages := make([]int, 0, 2)
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(_ context.Context, offset, limit int, _ string) (p115.LifeEventPage, error) {
		pages = append(pages, offset)
		out := p115.LifeEventPage{Count: 1001}
		if offset == 0 {
			for id := 1001; id >= 938; id-- {
				out.Events = append(out.Events, p115.LifeEvent{ID: strconv.Itoa(id), Type: 8})
			}
		} else if offset == 64 {
			for id := 937; id >= 1; id-- {
				out.Events = append(out.Events, p115.LifeEvent{ID: strconv.Itoa(id), Type: 8})
			}
		} else {
			t.Fatal("invalid event pagination")
		}
		return out, nil
	}))
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	cursor, _ := db.LoadDriveSTRMCursor(ctx, "main")
	value, _ := db.GetDriveSTRM(ctx, "mapping")
	if cursor != "1001" || !reflect.DeepEqual(pages, []int{0, 64}) || value.Queued {
		t.Fatalf("history pagination or no-change handling failed: cursor=%s pages=%v mapping=%+v", cursor, pages, value)
	}
}

func TestDriveSTRMEventsSnapshotDoesNotSkipArrivalsBetweenPages(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	ctx := context.Background()
	if err := db.SaveDriveSTRMCursor(ctx, "main", "1"); err != nil {
		t.Fatal(err)
	}
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(_ context.Context, offset, _ int, _ string) (p115.LifeEventPage, error) {
		if offset == 0 {
			return p115.LifeEventPage{Count: 3, Events: []p115.LifeEvent{{ID: "4", Type: 8}}}, nil
		}
		// The history changed while paging. Event 5 was unseen at the head;
		// event 6 appearing on a later page must not advance past that gap.
		return p115.LifeEventPage{Count: 3, Events: []p115.LifeEvent{{ID: "6", Type: 8}, {ID: "1", Type: 8}}}, nil
	}))
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	if cursor, _ := db.LoadDriveSTRMCursor(ctx, "main"); cursor != "4" {
		t.Fatalf("new arrivals skipped by moving snapshot watermark: %s", cursor)
	}
}

func TestDriveSTRMEventsTruncatedHistoryQueuesFullRepair(t *testing.T) {
	for _, cursor := range []string{"0", "1"} {
		s, db := driveSTRMEventFixture(t)
		ctx := context.Background()
		if err := db.SaveDriveSTRMCursor(ctx, "main", cursor); err != nil {
			t.Fatal(err)
		}
		r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(_ context.Context, offset, limit int, _ string) (p115.LifeEventPage, error) {
			out := p115.LifeEventPage{Count: 10001, Events: make([]p115.LifeEvent, 0, limit)}
			for i := 0; i < limit; i++ {
				out.Events = append(out.Events, p115.LifeEvent{ID: strconv.Itoa(20000 - offset - i), Type: 8})
			}
			return out, nil
		}))
		if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
			t.Fatal(err)
		}
		value, _ := db.GetDriveSTRM(ctx, "mapping")
		if !value.Queued || !reflect.DeepEqual(value.PendingDirectories, []string{"10"}) {
			t.Fatalf("truncated history did not leave durable full repair: %+v", value)
		}
	}
}

func TestDriveSTRMEventsClearedHistoryRepairsOnce(t *testing.T) {
	s, db := driveSTRMEventFixture(t)
	ctx := context.Background()
	if err := db.SaveDriveSTRMCursor(ctx, "main", "100"); err != nil {
		t.Fatal(err)
	}
	r := NewDriveSTRMEvents(s, driveSTRMLifeFake(func(context.Context, int, int, string) (p115.LifeEventPage, error) {
		return p115.LifeEventPage{Count: 0, Events: []p115.LifeEvent{}}, nil
	}))
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	value, _ := db.GetDriveSTRM(ctx, "mapping")
	cursor, _ := db.LoadDriveSTRMCursor(ctx, "main")
	if !value.Queued || cursor != "0" {
		t.Fatalf("cleared history not repaired/reset: %+v cursor=%s", value, cursor)
	}
	value.Queued, value.PendingDirectories = false, nil
	if err := db.SaveDriveSTRM(ctx, value); err != nil {
		t.Fatal(err)
	}
	if err := checkAndConsumeLifeEvents(ctx, r); err != nil {
		t.Fatal(err)
	}
	value, _ = db.GetDriveSTRM(ctx, "mapping")
	if value.Queued {
		t.Fatal("empty retained history repeatedly scans library")
	}
}
