package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func relayMode(t *testing.T, s *ED2KRelayService, mode string) {
	t.Helper()
	config := s.members.Pool.Settings()
	config.ED2KRelayMode = mode
	if err := s.members.ConfigurePool(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	s.members.PoolRequests.Configure(time.Millisecond, time.Millisecond)
}

func TestED2KRelayDirectoryOfflineName(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"去空格", "发布组原名", "旧目录", "缺少名称", "任务大小冲突", "含路径", "含控制字符", "后缀不符", "文件大小不符", "哈希冲突", "清理前改名", "旧清理队列"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			const name = "Film Part 1.mkv"
			r.actual.Name = name
			j, err := s.Submit(ctx, ED2KRelayInput{SourceModule: "cloud_download", RequestKey: "normalized", PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target", RawURL: ed2kSTRMTestLink(name, relayHash, 100)})
			if err != nil {
				t.Fatal(err)
			}
			relayUntil(t, s, &j, "relay_wait")
			cid := j.Attempt.TempDirCID
			task := p115.ED2KTaskObservation{Present: true, Hash: relayHash, State: "downloading"}
			r.tasks["2"] = task
			if err := s.step(ctx, &j); err != nil || j.Status != "running" || j.Stage != "relay_wait" || len(r.sent) != 1 {
				t.Fatal("未结束且省略目标时应只等原任务", err)
			}
			task.State, task.ResultID, task.Name, task.Size = "completed", cid, "FilmPart1.mkv", j.Size
			r.files[cid][0].Name = task.Name
			switch tc {
			case "发布组原名":
				task.Name = "[Group] Original Release 01.mkv"
				r.files[cid][0].Name = task.Name
			case "旧目录":
				j.Attempt.FreshDirectory = false
			case "缺少名称":
				task.Name = ""
			case "任务大小冲突":
				task.Size++
			case "含路径":
				task.Name = "dir/file.mkv"
			case "含控制字符":
				task.Name = "file\n.mkv"
			case "后缀不符":
				r.files[cid][0].Name = "other.mp4"
			case "文件大小不符":
				r.files[cid][0].Name = "other.mkv"
				r.files[cid][0].Size++
			case "哈希冲突":
				r.files[cid][0].Name = "other.mkv"
				j.Attempt.ExpectedSHA1 = strings.Repeat("B", 40)
			}
			r.tasks["2"] = task
			relayUntil(t, s, &j, "relay_verify")
			s = restartRelay(t, s, r, &j)
			wantName := task.Name
			switch tc {
			case "任务大小冲突", "含路径", "含控制字符":
				wantName = ""
			}
			if j.Attempt.OfflineName != wantName {
				t.Fatal("任务落盘名记录不符", j.Attempt.OfflineName)
			}
			switch tc {
			case "旧目录", "后缀不符", "文件大小不符", "哈希冲突":
				relayUntil(t, s, &j, "attention")
				if r.picks != 0 || r.posts != 0 || len(j.Cleanup) > 0 || j.DeliveredFileID != "" {
					t.Fatal("弱证据被误认领")
				}
				return
			}
			relayUntil(t, s, &j, "completed")
			if j.DeliveredName != name || j.TempDirGroupID == "" || len(r.sent) != 1 {
				t.Fatal("未保留原名或目录核验依据")
			}
			if tc == "清理前改名" {
				r.files[cid][0].Name = "other.mkv"
			}
			if tc == "旧清理队列" {
				// 历史任务只记录过去空格，文件已按编号锁定后改名不影响清理。
				legacy := j.Attempt
				legacy.TaskStrippedSpaces, legacy.OfflineName = true, ""
				legacy.TempDirGroupID = ""
				j.TempDirGroupID = ""
				j.Cleanup = []model.ED2KRelayAttempt{legacy}
				task.Name = "other.mkv"
				r.tasks["2"] = task
				r.files[cid][0].Name = task.Name
			}
			if !verifiedRelayDelivery(j, "cloud_download", relayHash, 100, "main", "1", "55") {
				t.Fatal("小号中转交付名应为原名")
			}
			if err := s.cleanup(ctx, &j); err != nil {
				t.Fatal(err)
			}
			if j.CleanupState != "done" || r.deleted != 1 || r.removed != 1 {
				t.Fatal("漏清理")
			}
		})
	}
}

func TestED2KRelayRetryLegacyRenamedFile(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	const name = "假面骑士麦斯 (2026) - S01E02 - 1080p.mkv"
	r.actual.Name = name
	j := submitRelayNamedHash(t, s, name, relayHash, "retry-renamed")
	relayUntil(t, s, &j, "relay_wait")
	cid := j.Attempt.TempDirCID
	task := r.tasks["2"]
	task.ResultID, task.Name = cid, "[Group] Original Release 02.MKV"
	r.tasks["2"] = task
	r.files[cid][0].Name = task.Name
	relayUntil(t, s, &j, "relay_verify")
	j.Attempt.OfflineName = ""
	if err := s.attention(ctx, &j, "中转目录或文件身份不符"); err != nil {
		t.Fatal(err)
	}
	s = restartRelay(t, s, r, &j)
	if j.Status != "attention" || j.Stage != "relay_verify" || j.Attempt.OfflineName != "" || !j.Attempt.FreshDirectory || !j.Attempt.TargetWasEmpty {
		t.Fatal("旧任务检查点不符", j)
	}
	j, err := s.Retry(ctx, j.ID)
	if err != nil || j.Stage != "relay_verify" {
		t.Fatal("未原地核对", err, j)
	}
	relayUntil(t, s, &j, "completed")
	if j.DeliveredName != name || j.Attempt.TempFileID != "88" || len(r.sent) != 1 || r.creates != 1 {
		t.Fatal("错误交付或重投", j)
	}
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" || r.deleted != 1 || r.removed != 1 {
		t.Fatal("旧任务清理失败", err, j)
	}
}

func TestED2KRelayPrimaryStrippedSpaces(t *testing.T) {
	s, r := newRelayTest(t)
	relayMode(t, s, "primary_only")
	j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: "normalized-primary", PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target", RawURL: ed2kSTRMTestLink("vid eo.mkv", relayHash, 100)})
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &j, "primary_wait")
	task := r.tasks["1"]
	task.TargetCID, task.Name, task.Size = "", "video.mkv", j.Size
	r.tasks["1"] = task
	r.files["55"][0].Name = task.Name
	r.actual.Name = task.Name
	relayUntil(t, s, &j, "completed")
	if !verifiedRelayDelivery(j, "cloud_download", relayHash, 100, "main", "1", "55") {
		t.Fatal("主账号离线交付名应匹配任务回执")
	}
	j.DeliveredName = "v ideo.mkv"
	if verifiedRelayDelivery(j, "cloud_download", relayHash, 100, "main", "1", "55") {
		t.Fatal("空格错位不应通过")
	}
}

func TestED2KRelayIndependentEvidence(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"无编号同大小异名", "编号不匹配", "结果目录脱离", "结果目录", "无编号同名", "仅已知哈希", "目录异名替换", "专属目录", "非新建目录", "强关联异名"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "proof")
			relayUntil(t, s, &j, "relay_wait")
			task := r.tasks["2"]
			cid := task.TargetCID
			file := r.files[cid][0]
			switch tc {
			case "无编号同大小异名":
				task.ResultID = ""
				r.files[cid][0].Name = "other.mkv"
			case "编号不匹配":
				task.ResultID = "77"
			case "强关联异名":
				r.files[cid][0].Name = "renamed.mkv"
			case "专属目录", "非新建目录":
				task.ResultID = cid
				if tc == "非新建目录" {
					j.Attempt.FreshDirectory = false
				}
			case "结果目录", "结果目录脱离", "目录异名替换":
				if tc == "目录异名替换" {
					file.Name = "other.mkv"
				}
				task.ResultID, task.TargetCID = "500", ""
				r.files[cid] = []p115.ShareFile{{ID: "500", Name: "wrapper", Directory: true}}
				parent := cid
				if tc == "结果目录脱离" {
					parent = "999"
				}
				r.dirs["500"] = p115.DriveDirectory{CID: "500", Name: "wrapper", ParentCID: parent}
				r.files["500"] = []p115.ShareFile{file}
			case "无编号同名":
				task.ResultID = ""
			case "仅已知哈希":
				task.ResultID = ""
				j.Attempt.ExpectedSHA1 = relaySHA
				r.files[cid][0].Name = "different.mkv"
			}
			r.tasks["2"] = task
			if tc == "结果目录" || tc == "专属目录" || tc == "仅已知哈希" || tc == "强关联异名" {
				relayUntil(t, s, &j, "completed")
				if err := s.cleanup(ctx, &j); err != nil || r.deleted != 1 || r.removed != 1 {
					t.Fatal("有效结果未清理", err, j)
				}
				return
			}
			relayUntil(t, s, &j, "attention")
			if r.picks != 0 || r.posts != 0 || r.deleted != 0 || len(j.Cleanup) != 0 || !s.Excluded("2", "", cid) {
				t.Fatal("弱证据触发取链或删除", j)
			}
		})
	}
}

func TestED2KRelayCleanupRequiresOriginalEvidence(t *testing.T) {
	s, r := newRelayTest(t)
	j := relayJob(t, s, "cleanup-proof")
	relayUntil(t, s, &j, "relay_wait")
	task := r.tasks["2"]
	task.ResultID = task.TargetCID
	r.tasks["2"] = task
	relayUntil(t, s, &j, "completed")
	s = restartRelay(t, s, r, &j)
	r.files[task.TargetCID] = append(r.files[task.TargetCID], p115.ShareFile{ID: "777", Name: "unrelated.mkv", Size: j.Size})
	if err := s.cleanup(context.Background(), &j); err != nil || j.CleanupState != "attention" || r.removed != 0 || r.deleted != 0 {
		t.Fatal("目录存在外来文件仍被清理", err, j)
	}
}

func TestED2KRelayPrimaryRoot(t *testing.T) {
	s, r := newRelayTest(t)
	relayMode(t, s, "primary_only")
	r.actual.CID = "0"
	j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: "root", RawURL: ed2kSTRMTestLink("video.mkv", relayHash, 100), PrimaryAccountID: "main", PrimaryTargetCID: "0", PrimaryTargetPath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &j, "completed")
	if j.DeliveredParentCID != "0" || j.DeliveredFileID != "99" || !slices.Equal(r.sent, []string{"1"}) {
		t.Fatal("根目录交付异常", j)
	}
}

func TestED2KRelayFrozenPolicyAndRevocation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"策略冲突", "禁止回退", "关闭", "draining", "disabled", "登录失效", "片段中撤权"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			relayMode(t, s, "pool_only")
			j := relayJob(t, s, "policy")
			s = restartRelay(t, s, r, &j)
			if j.InitialPolicy != "pool_only" {
				t.Fatal("入队策略丢失")
			}
			if tc == "策略冲突" {
				relayMode(t, s, "primary_only")
			} else if tc == "禁止回退" {
				relayMode(t, s, "prefer_pool")
				for _, id := range []string{"a", "b"} {
					if err := s.members.SetED2KRelay(ctx, id, false, nil); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				relayUntil(t, s, &j, "relay_verify")
				revoke := func() {
					if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil {
						t.Fatal(err)
					}
				}
				switch tc {
				case "关闭":
					revoke()
				case "片段中撤权":
					r.beforeRange = revoke
				case "登录失效":
					s.members.Pool.doc.Health["a"] = model.PlaybackPoolHealth{UID: "2", Revision: 1, State: "invalid_credentials"}
					v := s.members.AccountOptions()[0]
					if !v.ED2KRelayEnabled || v.ED2KRelayEligible {
						t.Fatal("授权态与可用性混淆", v)
					}
				default:
					if err := s.members.Pool.SetMode(ctx, "a", tc); err != nil {
						t.Fatal(err)
					}
				}
			}
			relayUntil(t, s, &j, "attention")
			if slices.Contains(r.sent, "1") || r.deleted != 0 || j.DeliveredFileID != "" {
				t.Fatal("撤权后仍交付", j)
			}
			if tc == "片段中撤权" {
				if r.posts != 1 {
					t.Fatal("撤权后发起最终写入", r.posts)
				}
			} else if r.picks != 0 || r.posts != 0 {
				t.Fatal("撤权后取链")
			}
			if tc == "登录失效" {
				if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil || s.members.AccountOptions()[0].ED2KRelayEnabled {
					t.Fatal(err)
				}
			}
			if (tc == "策略冲突" || tc == "禁止回退") && (len(r.sent) != 0 || r.creates != 0) {
				t.Fatal("不应占用任何额度")
			}
		})
	}
}

func TestED2KRelaySafeRetry(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"目录冲突", "提交前撤权", "主账号拒绝", "主账号延后", "旧检查点"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			if strings.HasPrefix(tc, "主账号") {
				relayMode(t, s, "primary_only")
			}
			j := relayJob(t, s, "safe")
			switch tc {
			case "主账号拒绝":
				r.reject["1"] = p115.ErrCloudQuotaExhausted
			case "主账号延后":
				r.reject["1"] = &p115.CloudRequestDeferredError{}
			case "目录冲突", "提交前撤权", "旧检查点":
				relayUntil(t, s, &j, "relay_ready")
				if tc == "提交前撤权" {
					if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil {
						t.Fatal(err)
					}
				}
				if tc == "目录冲突" {
					oneRelayPool(t, s)
					r.tasks["2"] = p115.ED2KTaskObservation{Present: true, Hash: relayHash, TargetCID: "999"}
				}
				if tc == "旧检查点" {
					if err := s.attention(ctx, &j, "未提交"); err != nil {
						t.Fatal(err)
					}
				}
			}
			relayUntil(t, s, &j, "attention")
			if j.PendingWrite() || !relayCanRestart(j) {
				t.Fatal("未发或明确拒绝后仍有写入锁", j)
			}
			if pending, err := s.store.PendingRelay(ctx, "main", "55", j.ResourceKey); err != nil || pending {
				t.Fatal(err, pending)
			}
			delete(r.reject, "1")
			delete(r.tasks, "2")
			var err error
			j, err = s.Retry(ctx, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			relayUntil(t, s, &j, "completed")
			if len(r.sent) != 1 && !strings.HasPrefix(tc, "主账号") || strings.HasPrefix(tc, "主账号") && len(r.sent) != 2 {
				t.Fatal("没有重新提交", r.sent)
			}
		})
	}
}

func TestED2KRelayPreflightAndUnknownInstant(t *testing.T) {
	for _, fail := range []string{"/files", "/files/uploadinfo", "/file", "/4.0/initupload.php"} {
		t.Run(fail, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "init")
			relayUntil(t, s, &j, "relay_verify")
			r.failAt = fail
			if err := s.step(context.Background(), &j); err != nil {
				t.Fatal(err)
			}
			s = restartRelay(t, s, r, &j)
			r.failAt = ""
			if fail != "/4.0/initupload.php" {
				if j.Stage != "relay_verify" || j.NextRunAt <= time.Now().UnixMilli() {
					t.Fatal("未写入的失败没有退避", j)
				}
				relayUntil(t, s, &j, "completed")
				if len(r.sent) != 1 || r.posts < 2 {
					t.Fatal("预检重试导致重复离线或未交付")
				}
				return
			}
			if j.Stage != "primary_verify" {
				t.Fatal(j)
			}
			relayUntil(t, s, &j, "attention")
			if !j.PendingWrite() || j.Attempt.VerifyChecks != 8 || r.deleted != 0 {
				t.Fatal("写入不明未转人工", j)
			}
			next, err := s.Retry(context.Background(), j.ID)
			if err != nil {
				t.Fatal(err)
			}
			relayUntil(t, s, &next, "attention")
			if len(r.sent) != 1 || r.picks != 0 || next.Attempt.VerifyChecks != 8 {
				t.Fatal("重试重新发起写入", next)
			}
		})
	}
}

func TestED2KRelayCloudReplayAfterPolicyChange(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"关授权", "primary_only"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			d := &CloudDownloadService{Accounts: s.members.accounts, Relay: s, Coordinator: s.coordinator, Client: &cloudWorkflowStub{}}
			cfg := CloudDownloadConfig{AccountID: "main", TargetCID: "55", TargetPath: "/target"}
			raw := ed2kSTRMTestLink("video.mkv", relayHash, 100)
			one, err := d.SubmitWithKey(ctx, cfg, raw, "same")
			if err != nil || one == nil {
				t.Fatal(err)
			}
			batch := func(key, url string) CloudDownloadBatchEvent {
				b, err := d.PrepareBatchWithKey(cfg, []string{url}, key)
				if err != nil {
					t.Fatal(err)
				}
				results, _ := b.SubmitChunk(ctx, 0)
				return results[0]
			}
			original := batch("web-batch:test", raw)
			if !original.Relayed {
				t.Fatal(original)
			}
			j, err := s.Get(ctx, one.ID)
			if err != nil {
				t.Fatal(err)
			}
			r.hide = true
			r.reject["2"] = context.DeadlineExceeded
			relayUntil(t, s, &j, "relay_wait")
			if err := s.attention(ctx, &j, "未确认"); err != nil {
				t.Fatal(err)
			}
			if tc == "primary_only" {
				relayMode(t, s, tc)
			} else {
				for _, id := range []string{"a", "b"} {
					if err := s.members.SetED2KRelay(ctx, id, false, nil); err != nil {
						t.Fatal(err)
					}
				}
			}
			if s.ShouldRelay() {
				t.Fatal("分流未关闭")
			}
			if got, err := d.SubmitWithKey(ctx, cfg, raw, "same"); err != nil || got == nil || got.ID != one.ID {
				t.Fatal(got, err)
			}
			if got := batch("web-batch:test", raw); !got.Relayed || got.RelayJobID != original.RelayJobID {
				t.Fatal(got)
			}
			for _, changed := range []string{"magnet:?xt=urn:btih:" + strings.Repeat("c", 40), strings.Replace(raw, "video", "other", 1)} {
				if _, err := d.SubmitWithKey(ctx, cfg, changed, "same"); !errors.Is(err, storage.ErrED2KRelayConflict) {
					t.Fatal("重用了不同内容", err)
				}
				if got := batch("web-batch:test", changed); got.Accepted || got.Error == "" {
					t.Fatal(got)
				}
			}
			if _, err := d.SubmitWithKey(ctx, cfg, raw, "other"); !errors.Is(err, storage.ErrED2KRelayConflict) || !strings.Contains(CloudDownloadErrorMessage(err), "未决") {
				t.Fatal(err)
			}
			if got := batch("web-batch:new", raw); got.Accepted || !strings.Contains(got.Error, "未决") {
				t.Fatal(got)
			}
			if !slices.Equal(r.sent, []string{"2"}) {
				t.Fatal("重复扣额", r.sent)
			}
		})
	}
}

func TestED2KSTRMRelayKnownSHAConflict(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	v := model.ED2KSTRMResource{Hash: relayHash, Size: 100, Name: "video.mkv", SHA1: strings.Repeat("b", 40), CacheCID: "55", CacheTargetPath: "/target", Stage: "relay_submit", Status: "downloading"}
	primary, err := s.members.accounts.Primary("main")
	if err != nil {
		t.Fatal(err)
	}
	// 真实父服务落库并恢复检查点。
	f := newED2KSTRMFixture(t)
	svc := f.service
	svc.Relay = s
	v.AccountID, v.UID, v.AccountRevision = primary.ID, primary.UID, primary.Revision
	if err := svc.advanceSTRMRelay(ctx, &v, primary); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get(ctx, v.RelayJobID)
	if err != nil || j.ExpectedSHA1 != strings.ToUpper(v.SHA1) {
		t.Fatal(j, err)
	}
	r.dirs["55"] = p115.DriveDirectory{CID: "55", Path: j.PrimaryTargetPath}
	s = restartRelay(t, s, r, &j)
	relayUntil(t, s, &j, "attention")
	if j.Stage != "relay_verify" || r.posts != 0 || r.picks != 0 || len(j.Cleanup) != 0 {
		t.Fatal("旧哈希冲突仍交付", j)
	}
	if sha, err := s.store.RelayVerifiedSHA1(ctx, j.ResourceKey); err != nil || sha != "" {
		t.Fatal(sha, err)
	}
}
