package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/storage"
)

func TestED2KRelayAbandonSharedWhileRunning(t *testing.T) {
	ctx := context.Background()
	s, b, jobs, d := setupSlowRelayBatch(t, 3)
	j := &jobs[1]
	j.Status, j.Stage, j.DeliveredFileID = "attention", "relay_wait", ""
	j.Attempt.TempFileID = ""
	if err := s.save(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Dismiss(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	task := b.taskMap["2"][j.ED2KHash]
	b.taskMap["2"][j.ED2KHash] = p115.ED2KTaskObservation{Present: true, Hash: j.ED2KHash}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.deleted != 0 || b.removed != 0 || !s.Excluded("2", "", d.DirCID) {
		t.Fatal("身份未确认时清理了共享目录", d, err)
	}
	if saved, err := s.Get(ctx, j.ID); err != nil || saved.CleanupState != "attention" || saved.Attempt.TaskRemoved {
		t.Fatal(saved, err)
	}
	b.taskMap["2"][j.ED2KHash] = task
	if retried, err := s.Retry(ctx, j.ID); err != nil || retried.Status != "cancelled" || retried.CleanupState != "pending" {
		t.Fatal(retried, err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.deleted != 0 || !slices.Equal(b.deletedHash, []string{j.ED2KHash}) || !s.Excluded("2", "", d.DirCID) {
		t.Fatal("取消操作影响了同组在途任务", err, d, b.deletedHash)
	}
	if err := s.Delete(ctx, j.ID); !errors.Is(err, storage.ErrED2KRelayConflict) {
		t.Fatal(err)
	}
	slow := &jobs[2]
	if err := s.attention(ctx, slow, "待核对"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Dismiss(ctx, slow.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupSharedDir(ctx, &d); err != nil || b.deleted != 1 || d.State != "closed" || s.Excluded("2", "", d.DirCID) {
		t.Fatal("收尾失败", err, d)
	}
	if err := s.Delete(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
}

func TestED2KRelayAbandonLegacyGuards(t *testing.T) {
	for _, tc := range []string{"正常", "原结果编号", "结果不符", "无结果编号", "异目录新任务", "主账号", "非专属目录", "移出根目录", "身份变化"} {
		t.Run(tc, func(t *testing.T) {
			ctx := context.Background()
			s, r := newRelayTest(t)
			j := relayJob(t, s, tc)
			account, _ := s.members.accounts.Get("a")
			setRelayExecutor(&j, account, "pool")
			a := &j.Attempt
			a.TempDirName, a.TempDirCID, a.ResultID = fmt.Sprintf("Cinema115-ed2k-relay-%s-1", j.ID), "101", "88"
			dir := p115.DriveDirectory{Name: a.TempDirName, CID: "101", ParentCID: "0"}
			task := p115.ED2KTaskObservation{Hash: j.ED2KHash, Present: true, TargetCID: "101", ResultID: "88"}
			switch tc {
			case "原结果编号":
				task.TargetCID = ""
			case "结果不符":
				task.TargetCID, task.ResultID = "", "89"
			case "无结果编号":
				task.TargetCID, task.ResultID, a.ResultID = "", "", ""
			case "异目录新任务":
				task.TargetCID = "102"
			case "主账号":
				a.ExecutorKind = "primary"
				a.ExecutorAccountID = "main"
				a.ExecutorUID = "1"
			case "非专属目录":
				dir.Name = "我的文件"
			case "移出根目录":
				dir.ParentCID = "8"
			case "身份变化":
				a.ExecutorUID = "3"
			}
			r.dirs["101"] = dir
			r.tasks["2"] = task
			r.files["101"] = []p115.ShareFile{{ID: "888", Name: "未核验文件"}}
			j.Status, j.Stage = "attention", "relay_wait"
			if err := s.save(ctx, &j); err != nil {
				t.Fatal(err)
			}
			j, err := s.Dismiss(ctx, j.ID)
			if err != nil || j.Status != "cancelled" {
				t.Fatal(err, j)
			}
			if tc == "主账号" {
				if len(j.Cleanup) > 0 || j.CleanupState != "none" {
					t.Fatal(j)
				}
				return
			}
			if !s.Excluded(a.ExecutorUID, "", "101") || j.CleanupState != "pending" {
				t.Fatal("清理前排除失效", j)
			}
			if err = s.cleanup(ctx, &j); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "正常", "原结果编号", "异目录新任务":
				if r.deleted != 1 || (r.removed == 1) != (tc != "异目录新任务") || j.CleanupState != "done" || s.Excluded("2", "", "101") {
					t.Fatal(r.deleted, r.removed, j)
				}
			default:
				if r.deleted != 0 || r.removed != 0 || j.CleanupState != "attention" || j.Cleanup[0].TaskRemoved || !s.Excluded(a.ExecutorUID, "", "101") {
					t.Fatal("误清理", j)
				}
			}
		})
	}
}

func TestED2KRelayLegacyCancelledRetryCleanup(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	j := relayJob(t, s, "legacy-cleanup")
	account, _ := s.members.accounts.Get("a")
	setRelayExecutor(&j, account, "pool")
	j.Status, j.Stage = "cancelled", "relay_wait"
	j.Attempt.TempDirCID, j.Attempt.TempDirName = "101", "Cinema115-ed2k-relay-"+j.ID+"-1"
	r.dirs["101"] = p115.DriveDirectory{CID: "101", Name: j.Attempt.TempDirName, ParentCID: "0"}
	r.tasks["2"] = p115.ED2KTaskObservation{Present: true, Hash: j.ED2KHash, TargetCID: "101"}
	if err := s.save(ctx, &j); err != nil {
		t.Fatal(err)
	}
	s = restartRelay(t, s, r, &j)
	if view := s.View(j); !view.CanRetryCleanup || view.CanDelete {
		t.Fatal("旧版忽略记录应仅允许补清理", view)
	}
	if err := s.Delete(ctx, j.ID); !errors.Is(err, storage.ErrED2KRelayConflict) || !s.Excluded("2", "", "101") {
		t.Fatal("未清理的历史记录被删除", err)
	}
	j, err := s.Retry(ctx, j.ID)
	if err != nil || j.Status != "cancelled" || j.CleanupState != "pending" || len(j.Cleanup) != 1 || !j.Cleanup[0].AbandonCleanup {
		t.Fatal(j, err)
	}
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" || r.deleted != 1 || r.removed != 1 || len(r.sent) != 0 || s.Excluded("2", "", "101") {
		t.Fatal(j, err)
	}
	if view := s.View(j); view.CanRetryCleanup || !view.CanDelete {
		t.Fatal("清理确认后应允许删除", view)
	}
	if err := s.Delete(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
}

func TestED2KRelayLegacySharedCancelledRetryCleanup(t *testing.T) {
	ctx := context.Background()
	s, b := newBatchRelayStub(t)
	j := relayJob(t, s, "legacy-shared")
	relayUntil(t, s, &j, "relay_wait")
	j.Status = "cancelled"
	if err := s.save(ctx, &j); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "attention" || j.Attempt.AbandonCleanup || b.deleted != 0 || b.removed != 0 {
		t.Fatal("普通清理不能认领未知文件", j, err)
	}
	checkView := func(retry, remove bool) {
		t.Helper()
		list, _, err := s.List(ctx, "", "cancelled", 10, 0)
		if err != nil || len(list) != 1 || list[0].CanRetryCleanup != retry || list[0].CanDelete != remove {
			t.Fatal(list, err)
		}
	}
	checkView(true, false)
	j, err := s.Retry(ctx, j.ID)
	if err != nil || !j.Attempt.AbandonCleanup || j.Status != "cancelled" || j.CleanupState != "pending" {
		t.Fatal(j, err)
	}
	d, err := s.store.GetED2KRelayDir(ctx, j.TempDirGroupID)
	if err != nil || d.CleanupNextAt != 0 || d.CleanupState != "pending" || !s.Excluded("2", "", d.DirCID) {
		t.Fatal(d, err)
	}
	checkView(true, false)
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" || b.deleted != 1 || b.removed != 1 || s.Excluded("2", "", d.DirCID) {
		t.Fatal("补清理未收口", j, err)
	}
	checkView(false, true)
	if err := s.Delete(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
}

func TestED2KRelayConflictNeverFallsBack(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"停用", "额度耗尽"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, "prefer_pool")
			j := relayJob(t, s, "conflict")
			r.tasks["2"] = p115.ED2KTaskObservation{Present: true, Hash: j.ED2KHash, TargetCID: "999"}
			relayUntil(t, s, &j, "select_account")
			if err := s.step(ctx, &j); err != nil {
				t.Fatal(err)
			}
			s = restartRelay(t, s, r, &j)
			if !j.Attempt.NoPrimaryFallback || j.Stage != "select_account" || !slices.Equal(j.Attempt.TriedUIDs, []string{"2"}) {
				t.Fatal("换号后丢失冲突标记", j.Attempt)
			}
			if tc == "停用" {
				oneRelayPool(t, s)
			} else {
				r.reject["3"] = p115.ErrCloudQuotaExhausted
			}
			relayUntil(t, s, &j, "attention")
			if !j.Attempt.NoPrimaryFallback || !strings.Contains(j.Message, "异目录冲突") || slices.Contains(r.sent, "1") || r.removed != 0 || tc == "额度耗尽" && !slices.Equal(r.sent, []string{"3"}) {
				t.Fatal("异目录冲突意外回退主账号", j, r.sent)
			}
			for _, id := range []string{"a", "b"} {
				if err := s.members.SetED2KRelay(ctx, id, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			j, err := s.Retry(ctx, j.ID)
			if err != nil || !j.Attempt.NoPrimaryFallback || j.Stage != "instant_check" {
				t.Fatal("手动重试丢失禁止回退标记", j, err)
			}
			relayUntil(t, s, &j, "attention")
			if !strings.Contains(j.Message, "异目录冲突") || slices.Contains(r.sent, "1") {
				t.Fatal("停用小号后手动重试回退了主账号", j, r.sent)
			}
		})
	}
}

func TestED2KRelayMissingTaskBounded(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ mode, stage, uid string }{{"pool_only", "relay_wait", "2"}, {"primary_only", "primary_wait", "1"}} {
		t.Run(tc.mode, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, tc.mode)
			j := relayJob(t, s, "missing")
			relayUntil(t, s, &j, tc.stage)
			r.hide = true
			if err := s.step(ctx, &j); err != nil || j.Attempt.MissingTaskChecks != 1 {
				t.Fatal(err, j)
			}
			obs := r.tasks[tc.uid]
			obs.State = "downloading"
			r.tasks[tc.uid] = obs
			r.hide = false
			if err := s.step(ctx, &j); err != nil || j.Attempt.MissingTaskChecks != 0 {
				t.Fatal("恢复可见后未重置计数", err, j)
			}
			r.hide = true
			for n := 1; n < relayMissingTaskLimit; n++ {
				if err := s.step(ctx, &j); err != nil || j.Status != "running" || j.Attempt.MissingTaskChecks != n {
					t.Fatal(n, err, j)
				}
			}
			s = restartRelay(t, s, r, &j)
			if err := s.step(ctx, &j); err != nil || j.Status != "attention" || j.Stage != tc.stage || !j.PendingWrite() {
				t.Fatal("查无记录未转待核对", err, j)
			}
			next := relayJob(t, s, "next")
			if s.Blocker(ctx, next) == nil {
				t.Fatal("查无记录提前释放互斥")
			}
			j, err := s.Retry(ctx, j.ID)
			if err != nil || j.Stage != tc.stage || j.Attempt.MissingTaskChecks != 0 {
				t.Fatal(err, j)
			}
			relayUntil(t, s, &j, "attention")
			if _, err := s.Dismiss(ctx, j.ID); err != nil || s.Blocker(ctx, next) != nil || !slices.Equal(r.sent, []string{tc.uid}) {
				t.Fatal("核对过程中重投或未解除互斥", err, r.sent)
			}
		})
	}
}

func TestED2KRelayPrecheckRecovery(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"终态", "同组活跃", "非专属", "切换小号"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			if tc != "切换小号" {
				oneRelayPool(t, s)
			}
			s.members.accounts.value.Accounts[1].Name = "共享小号 1"
			old := relayJob(t, s, "old")
			relayUntil(t, s, &old, "relay_wait")
			cid := old.Attempt.TempDirCID
			if err := s.attention(ctx, &old, "等待核对"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Dismiss(ctx, old.ID); err != nil {
				t.Fatal(err)
			}
			if tc == "同组活跃" {
				other := submitRelayHash(t, s, strings.Repeat("a", 32), "active")
				other.TempDirGroupID = old.TempDirGroupID
				if err := s.save(ctx, &other); err != nil {
					t.Fatal(err)
				}
			} else if tc != "终态" {
				r.dirs[cid] = p115.DriveDirectory{CID: cid, ParentCID: "0", Name: "私人目录"}
			}
			j := relayJob(t, s, "new")
			switch tc {
			case "终态":
				relayUntil(t, s, &j, "relay_wait")
				if r.removed != 1 || r.deleted != 0 || !slices.Equal(r.sent, []string{"2", "2"}) || j.Attempt.TempDirCID == cid {
					t.Fatal(j, r.sent)
				}
				d, err := s.store.GetED2KRelayDir(ctx, old.TempDirGroupID)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.cleanupSharedDir(ctx, &d); err != nil || r.removed != 1 || r.tasks["2"].TargetCID != j.Attempt.TempDirCID {
					t.Fatal("清理旧目录误删新投递", err, d)
				}
			case "切换小号":
				relayUntil(t, s, &j, "relay_wait")
				if r.removed != 0 || !slices.Equal(r.sent, []string{"2", "3"}) || !slices.Contains(j.Attempt.TriedUIDs, "2") {
					t.Fatal(j, r.sent)
				}
			default:
				relayUntil(t, s, &j, "attention")
				if r.removed != 0 || len(r.sent) != 1 || !strings.Contains(j.Message, "共享小号 1") {
					t.Fatal(j, r.sent)
				}
			}
		})
	}
}

func TestED2KShareAbandonRelays(t *testing.T) {
	ctx := context.Background()
	for _, status := range []string{"queued", "attention", "failed", "running"} {
		t.Run(status, func(t *testing.T) {
			fill, _, _ := fillFixture(t, 2)
			s := fill.shares
			r := fixtureRelay(t, s.accounts)
			r.store = fill.store
			s.Relay = r
			task, err := s.Submit(ctx, ED2KShareInput{RequestID: "share-abandon", Links: []string{fillCandidate(1, "first.mkv", "").URL, fillCandidate(2, "second.mkv", "").URL}})
			if err != nil {
				t.Fatal(err)
			}
			b, err := s.store.GetED2KShareBatch(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			input := ED2KRelayInput{SourceModule: "ed2k_share", RequestKey: "current", RawURL: b.Items[1].Link, PrimaryAccountID: b.AccountID, PrimaryTargetCID: "12"}
			child, err := r.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			child.Status = status
			if err = r.save(ctx, &child); err != nil {
				t.Fatal(err)
			}
			b.Status, b.Stage, b.Items[0].Status = "attention", "prepare", "ready"
			if err := writeED2KSharePrivate(&b.Items[1].Private, ed2kShareItemState{File: ed2kShareFileState{DeliveryPath: "relay", RelayJobID: child.ID}}); err != nil {
				t.Fatal(err)
			}
			b.Revision, err = s.store.SaveED2KShareBatch(ctx, b)
			if err != nil {
				t.Fatal(err)
			}
			if status == "queued" {
				input.RequestKey = "blocking"
				old, err := r.Submit(ctx, input)
				if err != nil {
					t.Fatal(err)
				}
				old.Status, old.Stage, old.Message = "attention", "primary_wait", "Cookie=secret"
				if err := r.save(ctx, &old); err != nil {
					t.Fatal(err)
				}
				view, err := s.Task(ctx, b.ID)
				if err != nil || !view.CanDelete || view.Items[1].RelayJobID != child.ID || view.Items[1].Blocker == nil || view.Items[1].Blocker.JobID != old.ID || strings.Contains(view.Items[1].Blocker.Message, "secret") {
					t.Fatal(err, view)
				}
			}
			if status == "attention" {
				view, err := s.Task(ctx, b.ID)
				if err != nil || view.Items[1].Blocker != nil || view.Items[1].RelayJobID != child.ID {
					t.Fatal(view, err)
				}
				if err = s.Delete(ctx, b.ID, &b.Revision); err != nil {
					t.Fatal(err)
				}
			} else {
				if status == "running" && !errors.Is(s.Delete(ctx, b.ID, nil), ErrED2KShareActive) {
					t.Fatal("不应删除进行中的中转")
				}
				if _, err = s.PublishReady(ctx, b.ID, b.Revision); err != nil {
					t.Fatal(err)
				}
			}
			child, err = r.Get(ctx, child.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == "running" {
				if !child.Attempt.AbandonRequested {
					t.Fatal(child)
				}
				if err = r.step(ctx, &child); err != nil {
					t.Fatal(err)
				}
			}
			if child.Status != "cancelled" {
				t.Fatal(child)
			}
		})
	}
}
