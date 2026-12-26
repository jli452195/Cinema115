package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func TestED2KRelayPoolPolicy(t *testing.T) {
	for _, tc := range []struct {
		mode, status string
		want         []string
	}{
		{"primary_only", "completed", []string{"1"}},
		{"prefer_pool", "completed", []string{"2", "3", "1"}},
		{"pool_only", "attention", []string{"2", "3"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s, r := newRelayTest(t)
			s.members.accounts.value.Accounts = append(s.members.accounts.value.Accounts, poolTestAccount("alias", "2"))
			if err := s.members.SetED2KRelay(context.Background(), "alias", true, nil); err != nil {
				t.Fatal(err)
			}
			settings := s.members.Pool.Settings()
			settings.ED2KRelayMode = tc.mode
			if err := s.members.ConfigurePool(context.Background(), settings); err != nil {
				t.Fatal(err)
			}
			r.reject["2"] = p115.ErrCloudQuotaExhausted
			r.reject["3"] = p115.ErrCloudListFull
			j := relayJob(t, s, "test")
			relayUntil(t, s, &j, tc.status)
			activeDirs, err := s.store.ListActiveED2KRelayDirs(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.sent, tc.want) || len(activeDirs) != len(j.Attempt.TriedUIDs) {
				t.Fatal("回退或同 UID 重复", r.sent, j, len(activeDirs))
			}
			for i := range activeDirs {
				if err := s.cleanupSharedDir(context.Background(), &activeDirs[i]); err != nil || activeDirs[i].CleanupState == "attention" {
					t.Fatal("拒绝后未清空独立空目录", err, activeDirs[i])
				}
			}
			if r.removed != 0 || r.deleted != r.creates {
				t.Fatal("删除了不属于本次的任务")
			}
		})
	}
}

func TestED2KRelayCheckTargetBeforeOffline(t *testing.T) {
	s, r := newRelayTest(t)
	j := relayJob(t, s, "target")
	r.dirs["55"] = p115.DriveDirectory{CID: "55", Path: "/moved"}
	relayUntil(t, s, &j, "attention")
	if len(r.sent) != 0 || r.creates != 0 || r.posts != 0 {
		t.Fatal("主账号目录已漂移仍发起写入")
	}
}

func TestED2KRelayPolicyChangeBeforeSubmit(t *testing.T) {
	for _, tc := range []struct{ before, stage, after string }{
		{"primary_only", "primary_ready", "pool_only"},
		{"pool_only", "relay_ready", "primary_only"},
	} {
		s, r := newRelayTest(t)
		settings := s.members.Pool.Settings()
		settings.ED2KRelayMode = tc.before
		if err := s.members.ConfigurePool(context.Background(), settings); err != nil {
			t.Fatal(err)
		}
		j := relayJob(t, s, "policy")
		relayUntil(t, s, &j, tc.stage)
		settings.ED2KRelayMode = tc.after
		if err := s.members.ConfigurePool(context.Background(), settings); err != nil {
			t.Fatal(err)
		}
		relayUntil(t, s, &j, "attention")
		activeDirs, err := s.store.ListActiveED2KRelayDirs(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(r.sent) > 0 || len(activeDirs) != r.creates {
			t.Fatal("策略变更后仍提交或遗漏空目录")
		}
	}
}

func TestED2KRelayConflictingMappings(t *testing.T) {
	s, r := newRelayTest(t)
	for _, sha := range []string{relaySHA, "BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		j := relayJob(t, s, sha)
		j.Status, j.DeliveredSHA1 = "completed", sha
		if err := s.save(context.Background(), &j); err != nil {
			t.Fatal(err)
		}
	}
	j := relayJob(t, s, "conflict")
	relayUntil(t, s, &j, "attention")
	if len(r.sent) != 0 || r.posts != 0 {
		t.Fatal("已核验内容冲突仍继续写入")
	}
}

func TestED2KRelaySelectAccount(t *testing.T) {
	for _, tc := range []string{"占用", "冷却", "零配额", "配额排序", "空间排序", "同 UID 忙", "失效"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			p := s.members.Pool
			ctx := context.Background()
			switch tc {
			case "占用":
				p.doc.Leases["active"] = model.PlaybackPoolLease{UID: "2", Issued: true, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
				if p.RelayActiveLeases("2") != 1 {
					t.Fatal("未按 UID 汇总")
				}
			case "冷却":
				p.recordRelayQuota(poolTestAccount("a", "2"), p115.CloudOfflineQuota{}, time.Now().Add(time.Minute))
			case "零配额":
				p.recordRelayQuota(poolTestAccount("a", "2"), p115.CloudOfflineQuota{Known: true}, time.Time{})
			case "配额排序":
				p.recordRelayQuota(poolTestAccount("a", "2"), p115.CloudOfflineQuota{Known: true, Surplus: 1}, time.Time{})
				p.recordRelayQuota(poolTestAccount("b", "3"), p115.CloudOfflineQuota{Known: true, Surplus: 2}, time.Time{})
			case "空间排序":
				s.members.accounts.value.Accounts[2].Summary = model.P115Summary{SpaceKnown: true, RemainingBytes: 1000}
			case "同 UID 忙":
				s.members.accounts.value.Accounts = append(s.members.accounts.value.Accounts, poolTestAccount("alias", "2"))
				if err := s.members.SetED2KRelay(ctx, "alias", true, nil); err != nil {
					t.Fatal(err)
				}
				other, err := s.Submit(ctx, ED2KRelayInput{SourceModule: "ed2k_share", PrimaryAccountID: "main", PrimaryTargetCID: "55", RequestKey: "different", RawURL: "ed2k://|file|file.mkv|100|1123456789abcdef0123456789abcdef|/"})
				if err != nil {
					t.Fatal(err)
				}
				relayUntil(t, s, &other, "relay_ready")
			case "失效":
				p.doc.Health["a"] = model.PlaybackPoolHealth{UID: "2", Revision: 1, State: "invalid_credentials"}
			}
			j := relayJob(t, s, "test")
			relayUntil(t, s, &j, "relay_wait")
			if !slices.Equal(r.sent, []string{"3"}) || p.RelayActiveLeases("3") != 0 {
				t.Fatal("选号有误或占用播放名额", r.sent)
			}
		})
	}
}

func TestED2KRelayUncertainNeverResubmits(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, &p115.HTTPError{Status: 502}, &p115.CloudSubmissionRejection{Code: 10008}, p115.ErrCloudTaskExists, p115.ErrCloudSubmissionUncertain} {
		s, r := newRelayTest(t)
		r.reject["2"] = cause
		r.hide = true
		j := relayJob(t, s, "test")
		relayUntil(t, s, &j, "relay_wait")
		s = restartRelay(t, s, r, &j)
		for i := 0; i < 3; i++ {
			if err := s.step(context.Background(), &j); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(r.sent, []string{"2"}) || j.Stage != "relay_wait" || r.creates != 1 {
			t.Fatal("未知回执换号或重投", j)
		}
		r.hide = false
		if errors.Is(cause, p115.ErrCloudTaskExists) {
			r.tasks["2"] = p115.ED2KTaskObservation{Present: true, Hash: relayHash, TargetCID: "999"}
			relayUntil(t, s, &j, "attention")
			continue
		}
		relayUntil(t, s, &j, "relay_verify")
		if j.Attempt.ExecutorUID != "2" || len(r.sent) != 1 {
			t.Fatal("原任务恢复错误")
		}
	}
}

func TestED2KRelayRestartIntentsAndCredentialDrift(t *testing.T) {
	s, r := newRelayTest(t)
	r.createErr = context.DeadlineExceeded
	j := relayJob(t, s, "test")
	relayUntil(t, s, &j, "relay_mkdir")
	s = restartRelay(t, s, r, &j)
	relayUntil(t, s, &j, "relay_ready")
	if r.creates != 1 || !s.Excluded("2", "", "101") {
		t.Fatal("建目录意图恢复失败")
	}
	j.Stage = "relay_submit"
	if err := s.save(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	s = restartRelay(t, s, r, &j)
	relayUntil(t, s, &j, "relay_wait")
	if len(r.sent) != 0 {
		t.Fatal("重启重复提交")
	}
	s.members.accounts.value.Accounts[1].Revision++
	relayUntil(t, s, &j, "attention")
	if len(r.sent) != 0 || r.deleted != 0 {
		t.Fatal("使用变化后的凭据")
	}
}

func TestED2KRelayVerificationAndUnsupported(t *testing.T) {
	for _, cause := range []string{"父目录", "哈希", "主凭据", "不支持"} {
		t.Run(cause, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "test")
			relayUntil(t, s, &j, "relay_verify")
			switch cause {
			case "父目录":
				r.actual.CID = "444"
			case "哈希":
				r.actual.SHA1 = "BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			case "主凭据":
				s.members.accounts.value.Accounts[0].Revision++
			case "不支持":
				r.unsupported = true
			}
			if cause == "不支持" {
				relayUntil(t, s, &j, "failed")
				if r.posts != 1 || r.ranges != 0 || j.CleanupState != "pending" {
					t.Fatal("发生整片上传或遗漏清理")
				}
				if _, err := s.Retry(context.Background(), j.ID); err == nil {
					t.Fatal("不可秒传终态独立重启")
				}
				if err := s.cleanup(context.Background(), &j); err != nil || r.deleted != 1 {
					t.Fatal("未清理失败中转", err)
				}
			} else {
				relayUntil(t, s, &j, "attention")
				if j.DeliveredFileID != "" || cause == "主凭据" && r.posts != 0 {
					t.Fatal("错误标记交付")
				}
			}
		})
	}
}

func TestED2KRelayInstantCheck(t *testing.T) {
	s, r := newRelayTest(t)
	ctx := context.Background()
	if err := s.store.SaveED2KSTRMResource(ctx, model.ED2KSTRMResource{Hash: relayHash, Size: 100, Name: "video.mkv", SHA1: relaySHA, Status: "ready", FileID: "77"}); err != nil {
		t.Fatal(err)
	}
	s.cache.doc.Entries = []PlaybackCacheEntry{{Key: "k", UID: "3", Status: "ready", File: p115.DrivePlaybackFile{ID: "77", SHA1: relaySHA, PickCode: "donor", Size: 100}}}
	s.cache.rebuildPlaybackIndexLocked()
	j := relayJob(t, s, "test")
	j.Attempt.NoPrimaryFallback = true
	relayUntil(t, s, &j, "completed")
	if !j.Attempt.NoPrimaryFallback {
		t.Fatal("重建秒传尝试丢失禁止回退标记")
	}
	if len(r.sent) != 0 || r.posts != 1 || r.creates != 0 || r.targets != 1 || r.light != 0 || r.details != 1 || j.Attempt.ExecutorKind != "instant" {
		t.Fatal("未短路离线")
	}
}

func TestED2KRelayAccountRules(t *testing.T) {
	s, _ := newRelayTest(t)
	ctx := context.Background()
	m := s.members
	accounts := m.accounts
	personal := poolTestAccount("personal", "6")
	personal.OwnerUserID = "user"
	personal.Ownership = "member"
	accounts.value.Accounts = append(accounts.value.Accounts, personal, poolTestAccount("member_child", "8"), poolTestAccount("same", "1"), P115Account{ID: "empty", Revision: 1})
	for _, id := range []string{"main", "personal", "member_child", "same", "empty", "missing"} {
		if err := m.SetED2KRelay(ctx, id, true, nil); err == nil {
			t.Fatal("非法开启", id)
		}
	}
	wrong := uint64(9)
	if !errors.Is(m.SetED2KRelay(ctx, "a", true, &wrong), ErrAccountChanged) {
		t.Fatal("未核对版本")
	}
	for _, mode := range []string{"disabled", "draining"} {
		if err := m.Pool.SetMode(ctx, "a", mode); err != nil {
			t.Fatal(err)
		}
		v := m.AccountOptions()[0]
		if v.ED2KRelayEligible || v.ED2KRelayEnabled || m.Pool.doc.Accounts["a"].ED2KRelayUID != "" || m.SetED2KRelay(ctx, "a", true, nil) == nil {
			t.Fatal("禁用时仍可中转")
		}
		if err := m.Pool.SetMode(ctx, "a", "enabled"); err != nil {
			t.Fatal(err)
		}
		if m.AccountOptions()[0].ED2KRelayEnabled {
			t.Fatal("重启用后恢复旧开关")
		}
		if err := m.SetED2KRelay(ctx, "a", true, nil); err != nil {
			t.Fatal(err)
		}
	}
	accounts.value.Accounts[1].Cookie = ""
	if m.AccountOptions()[0].ED2KRelayEnabled {
		t.Fatal("清空凭据后仍可中转")
	}
	accounts.value.Accounts[1] = poolTestAccount("a", "11")
	if m.AccountOptions()[0].ED2KRelayEnabled {
		t.Fatal("更换 UID 后授权未失效")
	}
}
