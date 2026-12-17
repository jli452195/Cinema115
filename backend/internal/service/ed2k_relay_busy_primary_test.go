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
			jobs := make([]model.ED2KRelayJob, 3)
			for i := range jobs {
				jobs[i] = submitRelayHash(t, s, fmt.Sprintf("%032x", i+1), fmt.Sprintf("busy-%d", i))
			}
			relayUntil(t, s, &jobs[0], "relay_ready")
			for i := 1; i < len(jobs); i++ {
				if err := s.step(context.Background(), &jobs[i]); err != nil || jobs[i].Status != "running" || jobs[i].Stage != "select_account" || jobs[i].Attempt.ExecutorKind != "" {
					t.Fatalf("忙碌小号应使任务等待：%+v %v", jobs[i], err)
				}
			}
			if len(r.sent) != 0 {
				t.Fatal("小号繁忙时已回退主号", r.sent)
			}
			relayUntil(t, s, &jobs[0], "completed")
			for i := 1; i < len(jobs); i++ {
				relayUntil(t, s, &jobs[i], "relay_ready")
				if jobs[i].Attempt.ExecutorKind != "pool" || jobs[i].Attempt.ExecutorUID != "2" {
					t.Fatal("任务未接力到原小号", jobs[i].Attempt)
				}
				relayUntil(t, s, &jobs[i], "completed")
			}
			for _, uid := range r.sent {
				if uid != "2" {
					t.Fatal("提交给了主账号", r.sent)
				}
			}
		})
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
	j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: key, PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target", RawURL: ed2kSTRMTestLink("video.mkv", hash, 100)})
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
