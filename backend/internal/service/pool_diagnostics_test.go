package service

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"strm115/backend/internal/client/p115"
)

func TestPoolDiagnosticBoundedAndPrivate(t *testing.T) {
	ctx, d := WithPoolDiagnostic(context.Background())
	p, _ := poolTest(t)
	a := poolTestAccount("a", "1234567")
	b := poolTestAccount("b", "7654321")
	lease, err := p.Acquire(ctx, "session", "user", []P115Account{a, b}, func(_ context.Context, selected P115Account) error {
		if selected.ID == a.ID {
			return p115.ErrShareLoginRequired
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	encoded, _ := json.Marshal(d.Snapshot())
	if strings.Contains(string(encoded), "1234567") || !strings.Contains(string(encoded), "invalid_credentials") || !strings.Contains(string(encoded), "selected") {
		t.Fatal(string(encoded))
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); recordPoolCandidate(ctx, "secret", "probe", "ok", 1); _ = d.Snapshot() }()
	}
	wg.Wait()
	snapshot := d.Snapshot()
	if len(snapshot.Events) != 32 || snapshot.Dropped == 0 {
		t.Fatal(snapshot)
	}
	snapshot.Events[0].Reason = "mutated"
	if d.Snapshot().Events[0].Reason == "mutated" {
		t.Fatal("mutable snapshot")
	}
	ObservePoolAdmission(ctx, ErrPlaybackDeviceConflict)
	if d.Snapshot().Outcome != "device_conflict" {
		t.Fatal(d.Snapshot())
	}
	ObservePoolAdmission(ctx, &PoolAdmissionError{Reason: PoolCapacityFull})
	if d.Snapshot().Outcome != "uid_capacity_full" {
		t.Fatal(d.Snapshot())
	}
}
