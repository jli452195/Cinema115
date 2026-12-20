package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func oneRelayPool(t *testing.T, s *ED2KRelayService) {
	t.Helper()
	if err := s.members.Pool.SetMode(context.Background(), "b", "disabled"); err != nil {
		t.Fatal(err)
	}
	if err := s.members.SetED2KRelay(context.Background(), "b", false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestED2KRelayBusyPoolQueuesWithoutPrimaryFallback(t *testing.T) {
	for _, mode := range []string{"prefer_pool", "pool_only"} {
		t.Run(mode, func(t *testing.T) {
			s, r := newRelayTest(t)
			oneRelayPool(t, s)
			relayMode(t, s, mode)
			s.maxConcurrentPerUID = 4
			r.quota = p115.CloudOfflineQuota{Known: true, Surplus: 20}
			limit := s.uidConcurrencyLimit()
			total := limit + 1
			jobs := make([]model.ED2KRelayJob, total)
			for i := range jobs {
				name := fmt.Sprintf("video-%d.mkv", i)
				jobs[i] = submitRelayNamedHash(t, s, name, fmt.Sprintf("%032x", i+1), fmt.Sprintf("busy-%d", i))
			}
			// 前 limit 个任务允许并发进入小号，超出并发上限的任务必须排队而不回退主账号。
			for i := 0; i < limit; i++ {
				relayUntil(t, s, &jobs[i], "relay_ready")
				if jobs[i].Attempt.ExecutorKind != "pool" || jobs[i].Attempt.ExecutorUID != "2" {
					t.Fatalf("并发窗口内应分配小号：%+v", jobs[i].Attempt)
				}
			}
			overflow := &jobs[limit]
			if err := s.step(context.Background(), overflow); err != nil {
				t.Fatal(err)
			}
			if err := s.step(context.Background(), overflow); err != nil || overflow.Status != "running" || overflow.Stage != "select_account" || overflow.Attempt.ExecutorKind != "" {
				t.Fatalf("满并发小号应使超额任务等待而不回退：%+v %v", *overflow, err)
			}
			if len(r.sent) != 0 {
				t.Fatal("小号满并发时已回退主号", r.sent)
			}
			for i := 0; i < limit; i++ {
				r.actual.Name = jobs[i].Name
				relayUntil(t, s, &jobs[i], "completed")
			}
			r.actual.Name = overflow.Name
			relayUntil(t, s, overflow, "relay_ready")
			if overflow.Attempt.ExecutorKind != "pool" || overflow.Attempt.ExecutorUID != "2" {
				t.Fatal("任务未接力到原小号", overflow.Attempt)
			}
			relayUntil(t, s, overflow, "completed")
			for _, uid := range r.sent {
				if uid != "2" {
					t.Fatal("提交给了主账号", r.sent)
				}
			}
		})
	}
}

func TestED2KRelayPendingQuotaReservesOneSlot(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	oneRelayPool(t, s)
	a, _ := s.members.accounts.Get("a")
	if err := s.members.accounts.MarkOfflineQuotaExhausted(a, time.Now().Add(-7*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	r.quota = p115.CloudOfflineQuota{Known: true, Surplus: 1, Total: 10}
	first := submitRelayHash(t, s, fmt.Sprintf("%032x", 1), "first")
	second := submitRelayHash(t, s, fmt.Sprintf("%032x", 2), "second")
	relayUntil(t, s, &first, "select_account")
	relayUntil(t, s, &second, "select_account")
	// 固定在第一单已占位、配额还未返回的窗口，让同名异哈希的第二单独立选号。
	primary, _ := s.members.accounts.Primary("main")
	if account, refresh, err := s.reserveRelayAccount(ctx, &first, primary); err != nil || account.ID != a.ID || !refresh {
		t.Fatal("第一单未获得复核占位", err)
	}
	wait := func() {
		t.Helper()
		if err := s.step(ctx, &second); err != nil || second.Stage != "select_account" || second.Attempt.ExecutorUID != "" {
			t.Fatal("第二单未等待原小号", second.Stage, second.Attempt.ExecutorUID, err)
		}
	}
	wait()
	relayUntil(t, s, &first, "relay_wait")
	wait()
	if r.quotaReads != 1 || len(r.sent) != 1 || r.sent[0] != a.UID || s.members.AccountOptions()[0].ED2KRelayQuota.Surplus != 0 {
		t.Fatal("两单超发或重复复核", r.sent, r.quotaReads)
	}
}

func TestED2KRelayFallbackOnlyWhenPoolHasNoHealthyAccount(t *testing.T) {
	for _, mode := range []string{"prefer_pool", "pool_only"} {
		t.Run(mode, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, mode)
			for _, id := range []string{"a", "b"} {
				if err := s.members.SetED2KRelay(context.Background(), id, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			j := relayJob(t, s, "empty-pool-"+mode)
			if mode == "prefer_pool" {
				relayUntil(t, s, &j, "completed")
				if len(r.sent) != 1 || r.sent[0] != "1" {
					t.Fatal("无可用小号时应回退主账号", r.sent)
				}
			} else {
				relayUntil(t, s, &j, "attention")
				if len(r.sent) != 0 || r.creates != 0 {
					t.Fatal("仅小号策略不得回退", r.sent, r.creates)
				}
			}
		})
	}
}

func TestED2KRelayCoolingPoolQueuesWithoutFallback(t *testing.T) {
	s, r := newRelayTest(t)
	oneRelayPool(t, s)
	relayMode(t, s, "prefer_pool")
	a, err := s.members.accounts.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	s.members.Pool.doc.Health["a"] = model.PlaybackPoolHealth{UID: a.UID, Revision: a.Revision, State: "throttled", Until: time.Now().Add(time.Minute).UnixMilli()}
	j := relayJob(t, s, "cooling-pool")
	if err := s.step(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	if err := s.step(context.Background(), &j); err != nil || j.Status != "running" || j.Stage != "select_account" || len(r.sent) != 0 {
		t.Fatal("小号短暂冷却应等待而非回退", err, j, r.sent)
	}
}

func submitRelayHash(t *testing.T, s *ED2KRelayService, hash, key string) model.ED2KRelayJob {
	t.Helper()
	return submitRelayNamedHash(t, s, "video.mkv", hash, key)
}

func submitRelayNamedHash(t *testing.T, s *ED2KRelayService, name, hash, key string) model.ED2KRelayJob {
	t.Helper()
	j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: key, PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target", RawURL: ed2kSTRMTestLink(name, hash, 100)})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestED2KRelayPrimaryDirectoryLevelResultInNonemptyDirectory(t *testing.T) {
	for _, name := range []string{"video.mkv", "vid eo.mkv"} {
		t.Run(name, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, "primary_only")
			j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: "primary-dir-" + name, PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target", RawURL: ed2kSTRMTestLink(name, relayHash, 100)})
			if err != nil {
				t.Fatal(err)
			}
			r.files["55"] = []p115.ShareFile{{ID: "77", Name: "existing.mkv", Size: 21}}
			relayUntil(t, s, &j, "primary_wait")
			task := r.tasks["1"]
			task.ResultID, task.State = "55", "completed"
			task.TargetCID = ""
			task.Name = name
			if name == "vid eo.mkv" {
				task.Name = "video.mkv"
				r.actual.Name = task.Name
			} else {
				r.actual.Name = name
			}
			r.tasks["1"] = task
			r.files["55"] = []p115.ShareFile{
				{ID: "77", Name: "existing.mkv", Size: 21},
				{ID: "99", Name: task.Name, Size: 100, PickCode: "xyz12345", SHA1: relaySHA},
			}
			relayUntil(t, s, &j, "completed")
			if j.DeliveredFileID != "99" || j.DeliveredParentCID != "55" || r.details != 1 || len(r.sent) != 1 || r.sent[0] != "1" {
				t.Fatal("多文件主目录未精确核验交付", j, r.details, r.sent)
			}
		})
	}
}

func TestED2KRelayPrimaryRefusesPreexistingSameNameWithoutPriorSHA(t *testing.T) {
	s, r := newRelayTest(t)
	relayMode(t, s, "primary_only")
	j := relayJob(t, s, "same-name-existing")
	r.files["55"] = []p115.ShareFile{{ID: "99", Name: j.Name, Size: j.Size}}
	relayUntil(t, s, &j, "attention")
	if j.Status != "attention" || len(r.sent) != 0 {
		t.Fatal("已有同名文件时不应提交或认领", j, r.sent)
	}
}
