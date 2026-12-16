package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestED2KRelayStorage(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("DROP TABLE ed2k_relay_jobs; PRAGMA user_version=79;"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	in := model.ED2KRelayJob{ID: "job", RequestKey: "r", ResourceKey: "hash:1", ED2KHash: "hash", SourceModule: "cloud_download", Size: 1, Name: "file", PrimaryAccountID: "main", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "2"}
	j, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || !created || j.Revision != 1 || j.Status != "queued" {
		t.Fatal(err, j)
	}
	in.ID = "new"
	if prev, created, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil || created || prev.ID != j.ID {
		t.Fatal("幂等提交错误", err)
	}
	in.PrimaryTargetCID = "3"
	if _, _, err = db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("异目标复用")
	}
	if list, err := db.DueED2KRelayJobs(ctx, time.Now(), 1); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	j.Status = "completed"
	j.CleanupState = "pending"
	j.Cleanup = []model.ED2KRelayAttempt{{ExecutorUID: "11", TempDirCID: "9"}}
	if n, err := db.SaveED2KRelayJob(ctx, j); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := db.SaveED2KRelayJob(ctx, j); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("旧版本覆盖")
	}
	if list, err := db.DueED2KRelayJobs(ctx, time.Now(), 1); err != nil || len(list) != 0 {
		t.Fatal(err, list)
	}
	if list, err := db.DueED2KRelayCleanups(ctx, time.Now(), 1); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	if list, err := db.ListActiveRelayExclusions(ctx); err != nil || len(list) != 1 || len(list[0].Cleanup) != 1 || list[0].Cleanup[0].TempDirCID != "9" {
		t.Fatal(err, list)
	}
	if list, err := db.ListED2KRelayJobs(ctx, 2, 0); err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
}

func TestED2KRelayMigrationAndExpectedHash(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "old.db")
	db, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	in := model.ED2KRelayJob{ID: "old", RequestKey: "old", SourceModule: "ed2k_strm", ResourceKey: "key", PrimaryUID: "1", PrimaryAccountID: "main", PrimaryTargetCID: "0", PrimaryCredentialScope: "scope", Size: 1}
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("ALTER TABLE ed2k_relay_jobs DROP COLUMN initial_policy; ALTER TABLE ed2k_relay_jobs DROP COLUMN expected_sha1; PRAGMA user_version=81"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old, err := db.ED2KRelayByRequest(ctx, "old")
	if err != nil || old.ID != "old" || old.InitialPolicy != "" || old.ExpectedSHA1 != "" {
		t.Fatal(old, err)
	}
	in.ExpectedSHA1 = strings.Repeat("a", 40)
	wrong := in
	wrong.PrimaryUID = "9"
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, wrong); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("异账号错误回填", err)
	}
	if got, err := db.GetED2KRelayJob(ctx, old.ID); err != nil || got.ExpectedSHA1 != "" {
		t.Fatal(got, err)
	}
	backfilled, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || created || backfilled.ID != old.ID || backfilled.ExpectedSHA1 != strings.ToUpper(in.ExpectedSHA1) || backfilled.Revision != old.Revision+1 {
		t.Fatal(backfilled, err)
	}
	if _, err := db.SaveED2KRelayJob(ctx, old); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("回填未废止旧版本", err)
	}
	in.ExpectedSHA1 = strings.Repeat("b", 40)
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("已绑定哈希被覆盖", err)
	}
	in.ID, in.RequestKey, in.InitialPolicy, in.ExpectedSHA1 = "new", "new", "pool_only", strings.Repeat("a", 40)
	j, created, err := db.SubmitOrGetED2KRelayJob(ctx, in)
	if err != nil || !created || j.InitialPolicy != "pool_only" || j.ExpectedSHA1 != in.ExpectedSHA1 || j.CreatedAt == 0 || j.Status != "queued" || j.Revision != 1 {
		t.Fatal(j, err)
	}
	in.InitialPolicy = "primary_only"
	if prev, created, err := db.SubmitOrGetED2KRelayJob(ctx, in); err != nil || created || prev.InitialPolicy != "pool_only" {
		t.Fatal(prev, err)
	}
	in.ExpectedSHA1 = strings.Repeat("B", 40)
	if _, _, err := db.SubmitOrGetED2KRelayJob(ctx, in); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("复用不兼容的哈希", err)
	}
	j.Status, j.DeliveredSHA1 = "completed", in.ExpectedSHA1
	if _, err := db.SaveED2KRelayJob(ctx, j); !errors.Is(err, ErrED2KRelayConflict) {
		t.Fatal("冲突写入可信映射", err)
	}
	if sha, err := db.RelayVerifiedSHA1(ctx, j.ResourceKey); err != nil || sha != "" {
		t.Fatal(sha, err)
	}
}
