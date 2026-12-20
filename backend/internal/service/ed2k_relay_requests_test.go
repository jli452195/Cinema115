package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func TestED2KRelayRequestCounts(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		direct, missingSHA, noReceipt bool
		picks, posts, ranges, targets int
	}{
		{"直接命中", true, false, false, 0, 1, 0, 1},
		{"二次校验", false, false, false, 1, 2, 1, 1},
		{"缺少哈希只取一次", false, true, false, 1, 2, 1, 1},
		{"仅返回提取标识", false, false, false, 1, 2, 1, 2},
		{"写入回执丢失", false, false, true, 1, 2, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newRelayTest(t)
			r.direct, r.noReceipt = tc.direct, tc.noReceipt
			r.pickOnly = tc.name == "仅返回提取标识"
			r.quota = p115.CloudOfflineQuota{Known: true, Surplus: 2, Total: 10}
			j := relayJob(t, s, "counts")
			relayUntil(t, s, &j, "relay_wait")
			if r.temps != 0 || r.roots != 0 || r.targets != 0 || r.light != 1 || r.inspections != 1 || r.creates != 1 || len(r.sent) != 1 || r.quotaReads != 1 {
				t.Fatal("建目录或提交前预检次数异常")
			}
			q := s.members.AccountOptions()[0].ED2KRelayQuota
			if !q.Known || q.Surplus != 1 || q.Total != 10 {
				t.Fatal("预扣未生效")
			}
			if tc.missingSHA {
				r.files[j.Attempt.TempDirCID][0].SHA1 = ""
				r.relayDetail = relayDetail(j.Attempt.TempDirCID)
			}
			relayUntil(t, s, &j, "completed")
			if r.pickOnly && (j.Attempt.ReceiptID != "" || j.Attempt.ReceiptPickCode == "") {
				t.Fatal("未保留仅有提取标识的回执")
			}
			if r.temps != 1 || r.light != 1 || r.targets != tc.targets || r.details != 1 || r.inspections != 2 || r.tickets != 1 || r.picks != tc.picks || r.posts != tc.posts || r.ranges != tc.ranges {
				t.Fatalf("交付请求异常 临时目录 %d 主目录 %d 明细 %d 票据 %d 取链 %d 提交 %d 片段 %d", r.temps, r.targets, r.details, r.tickets, r.picks, r.posts, r.ranges)
			}
			if r.relayDetails != 0 {
				t.Fatal("交付前重复精查")
			}
			// 共享目录统一清理：1 次终审读目录 + 1 次批量删任务 + 1 次删目录（省去清理前重复查任务与删任务后重读）。
			if err := s.cleanup(context.Background(), &j); err != nil || j.CleanupState != "done" || r.temps != 2 || r.inspections != 2 || r.removed != 1 || r.deleted != 1 {
				t.Fatalf("清理存在重复或缺失请求 err=%v state=%s temps=%d insp=%d removed=%d deleted=%d", err, j.CleanupState, r.temps, r.inspections, r.removed, r.deleted)
			}
			if r.relayDetails != 0 {
				t.Fatal("共享目录核验后不应在清理重复精查", r.relayDetails)
			}
		})
	}
}

func TestED2KRelayCachedRequestTotals(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		main, pool int
	}{{"冷缓存", 7, 10}, {"热缓存", 6, 9}} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newRelayTest(t)
			r.pickOnly = true
			r.quota = p115.CloudOfflineQuota{Known: true, Surplus: 2}
			if tc.name == "热缓存" {
				a, err := s.members.accounts.Get("a")
				if err != nil {
					t.Fatal(err)
				}
				s.members.Pool.recordRelayQuota(a, r.quota, time.Time{})
				primary, err := s.members.accounts.Primary("")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := r.client.PreparePlaybackAccount(ctx, primary.ID, primary.Cookie); err != nil {
					t.Fatal(err)
				}
				r.tickets = 0
			}
			j := relayJob(t, s, "total")
			relayUntil(t, s, &j, "completed")
			if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" {
				t.Fatal("清理失败", err)
			}
			// 按单页目录、一次轮询命中、二次校验后仅返回提取码的实测形态计数。片段另计。
			main := r.light + r.targets + r.tickets + r.posts + r.details
			pool := r.quotaReads + r.creates + r.inspections + len(r.sent) + r.temps + r.roots + r.picks + r.relayDetails + r.removed + r.deleted
			if main != tc.main || pool != tc.pool || r.ranges != 1 {
				t.Fatalf("主账号 %d 小号 %d 片段 %d", main, pool, r.ranges)
			}
		})
	}
}

func TestED2KRelayPoolRetryDuringDelivery(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	r.reject["2"] = p115.ErrCloudQuotaExhausted
	j := relayJob(t, s, "concurrent")
	relayUntil(t, s, &j, "select_account")
	if err := s.step(ctx, &j); err != nil || j.Status != "running" {
		t.Fatal("未保留上一轮目录", err)
	}
	dirs, err := s.store.ListActiveED2KRelayDirs(ctx)
	if err != nil || len(dirs) != 1 {
		t.Fatal("未保留上一轮共享目录", len(dirs), err)
	}
	r.deleteErr = context.DeadlineExceeded
	if err := s.cleanupSharedDir(ctx, &dirs[0]); err != nil || dirs[0].CleanupState != "attention" {
		t.Fatal("未保留异常清理", err, dirs[0])
	}
	if n, k, err := s.members.RetryPoolCleanup(ctx, "a", nil); err != nil || n != 1 || k != 0 {
		t.Fatal("未重排清理", n, k, err)
	}
	if err := s.advance(ctx, &j, "select_account", "继续交付", 0); err != nil {
		t.Fatal(err)
	}
	gotDir, err := s.store.GetED2KRelayDir(ctx, dirs[0].ID)
	if err != nil || gotDir.CleanupState != "pending" || gotDir.CleanupNextAt != 0 || gotDir.CleanupMessage != "等待重新核对清理" {
		t.Fatal("交付推进覆盖了共享目录清理重排", err, gotDir)
	}
}

func TestED2KRelayLazyAuthorization(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"撤权", "取链编号冲突", "取链大小冲突", "取链哈希冲突", "列表哈希冲突", "列表畸形哈希"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "lazy")
			relayUntil(t, s, &j, "relay_verify")
			switch tc {
			case "撤权":
				r.beforeChallenge = func() {
					if err := s.members.SetED2KRelay(ctx, "a", false, nil); err != nil {
						t.Fatal(err)
					}
				}
			case "取链编号冲突":
				r.pickOverride = &p115.DownloadInfo{FileID: "89", Size: 100, SHA1: relaySHA}
			case "取链大小冲突":
				r.pickOverride = &p115.DownloadInfo{FileID: "88", Size: 101, SHA1: relaySHA}
			case "取链哈希冲突":
				r.pickOverride = &p115.DownloadInfo{FileID: "88", Size: 100, SHA1: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"}
			case "列表畸形哈希":
				r.files[j.Attempt.TempDirCID][0].SHA1 = "invalid"
			case "列表哈希冲突":
				j.Attempt.ExpectedSHA1 = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
			}
			if err := s.step(ctx, &j); err != nil {
				t.Fatal(err)
			}
			wantPicks, wantPosts := 0, 0
			if r.pickOverride != nil {
				wantPicks, wantPosts = 1, 1
			} else if tc == "撤权" {
				wantPosts = 1
			}
			if j.Status != "attention" || tc != "撤权" && j.Message != "中转文件校验不一致" || r.ranges != 0 || r.posts != wantPosts || j.DeliveredFileID != "" || len(j.Cleanup) != 0 || r.picks != wantPicks || r.relayDetails != 0 {
				t.Fatal("未拦截错误来源或撤权后的请求", j.Status, j.Message)
			}
			r.direct, r.pickOverride = true, nil
			s = restartRelay(t, s, r, &j)
			if err := s.step(ctx, &j); err != nil || j.Status != "attention" || r.posts != wantPosts || len(r.sent) != 1 {
				t.Fatal("重启后重复提交", err)
			}
			if due, err := s.store.DueED2KRelayJobs(ctx, time.Now().Add(time.Hour), 10); err != nil || len(due) != 0 {
				t.Fatal("冲突任务被重排", err)
			}
		})
	}
}

// 模拟已解密的取链回执缺失哈希，精查和秒传均走真实客户端的响应解析与错误包装。
type relayMetadataDrive struct {
	*relayStub
	response string
	status   int
}

func (d *relayMetadataDrive) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/files/get_info" {
		return d.relayStub.RoundTrip(req)
	}
	d.relayDetails++
	if req.URL.Query().Get("file_id") != "88" || p115.CookieUserID(req.Header.Get("Cookie")) != "2" {
		d.t.Fatal("未使用原文件和小号精查")
	}
	return &http.Response{StatusCode: d.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(d.response))}, nil
}

func (d *relayMetadataDrive) RelayFileInfo(ctx context.Context, id, cookie string) (p115.DrivePlaybackFile, error) {
	return d.client.RelayFileInfo(ctx, id, cookie)
}

func (d *relayMetadataDrive) PickCodeInstantInfo(ctx context.Context, pc, cookie string) (*p115.DownloadInfo, error) {
	info, err := d.relayStub.PickCodeInstantInfo(ctx, pc, cookie)
	if err != nil {
		return nil, err
	}
	info.SHA1 = ""
	f, err := d.client.PickCodeFileInfo(ctx, info.FileID, pc, info.Size, cookie)
	if err != nil {
		return nil, err
	}
	info.SHA1 = f.SHA1
	return info, nil
}

func TestED2KRelayExactSourceConflict(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, fields string
		list         bool
		status       int
	}{
		{"取链和精查均缺哈希但大小冲突", `"file_id":"88","pick_code":"abc12345","file_size":101`, false, 200},
		{"取链和精查均缺哈希但提取码冲突", `"fid":"88","pc":"xyz12345"`, false, 200},
		{"挑战取链编号不匹配", `"fid":"89"`, false, 200},
		{"挑战取链别名冲突", `"fid":"88","s":100,"file_size":101`, false, 200},
		{"列表缺哈希精查别名冲突", `"fid":"88","cid":"101","category_id":"102"`, true, 200},
		{"列表缺哈希精查暂时不可用", "", true, 503},
		{"挑战取链精查暂时不可用", "", false, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "metadata")
			relayUntil(t, s, &j, "relay_verify")
			d := &relayMetadataDrive{relayStub: r, response: `{"state":true,"data":[{` + tc.fields + `}]}`, status: tc.status}
			r.client.HTTP.Transport = d
			r.client.ReadRetryDelays = nil
			s.drive = d
			want := 1
			if tc.list {
				j.Attempt.ExpectedSHA1 = relaySHA
				r.files[j.Attempt.TempDirCID][0].SHA1 = ""
				want = 0
			}
			if err := s.step(ctx, &j); err != nil {
				t.Fatal(err)
			}
			if r.posts != want || r.picks != want || r.ranges != 0 || r.relayDetails != 1 || len(r.sent) != 1 || j.DeliveredFileID != "" {
				t.Fatal("精查失败后继续提交或读取片段", r.posts, r.picks, r.ranges, r.relayDetails)
			}
			if tc.status == 503 {
				if j.Status != "running" || j.Stage != "relay_verify" || j.NextRunAt <= time.Now().UnixMilli() {
					t.Fatal("瞬时错误被误判为身份冲突", j.Status, j.Stage)
				}
				return
			}
			s = restartRelay(t, s, r, &j)
			if j.Status != "attention" || j.Message != "中转文件校验不一致" {
				t.Fatal("精查冲突未持久化为需处理", j.Status, j.Message)
			}
			r.direct = true
			if err := s.step(ctx, &j); err != nil || j.Status != "attention" || r.posts != want || len(r.sent) != 1 {
				t.Fatal("重启后冲突任务再次提交", err)
			}
		})
	}
}

func TestED2KRelayReceiptRecovery(t *testing.T) {
	for _, tc := range []string{"恢复", "改路径", "错误编号", "改名", "错误提取标识", "错误大小"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "recovery")
			relayUntil(t, s, &j, "primary_verify")
			if j.Attempt.ReceiptID != "99" || r.light != 1 || r.targets != 1 || r.details != 1 {
				t.Fatal("未在同轮直接精查回执")
			}
			s = restartRelay(t, s, r, &j)
			switch tc {
			case "改路径":
				r.dirs["55"] = p115.DriveDirectory{CID: "55", Path: "/moved"}
			case "改名":
				r.actual.Name = "other"
			case "错误编号":
				r.actual.ID = "222"
			case "错误提取标识":
				r.actual.PickCode = "other"
			case "错误大小":
				r.actual.Size++
			}
			if err := s.step(context.Background(), &j); err != nil {
				t.Fatal(err)
			}
			if r.light != 2 || r.targets != 1 || r.posts != 2 || len(r.sent) != 1 || tc == "改路径" && r.details != 1 || tc != "改路径" && r.details != 2 || tc == "恢复" && j.Status != "completed" || tc != "恢复" && j.Status != "attention" {
				t.Fatal("回执恢复或身份核验异常", j.Stage)
			}
		})
	}
}

func TestED2KRelayFreshDirectoryAndQuota(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []string{"恢复目录被占用", "同名拒绝", "响应不明", "余额耗尽", "正余额常驻", "清空再登录"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			p := s.members.Pool
			a, _ := s.members.accounts.Get("a")
			now := time.Now()
			p.now = func() time.Time { return now }
			p.recordRelayQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 2}, time.Time{})
			j := relayJob(t, s, "cache")
			switch tc {
			case "正余额常驻":
				now = now.Add(29 * time.Minute)
				if !s.members.AccountOptions()[0].ED2KRelayQuota.Known {
					t.Fatal("缓存提前失效")
				}
				now = now.Add(48 * time.Hour)
				if q := s.members.AccountOptions()[0].ED2KRelayQuota; !q.Known || q.Surplus != 2 {
					t.Fatal("正余额随时间失效")
				}
				return
			case "清空再登录":
				s.members.accounts.value.Accounts[1].RelayEpoch++
				if s.members.AccountOptions()[0].ED2KRelayQuota.Known {
					t.Fatal("旧凭据配额未失效")
				}
				return
			case "同名拒绝":
				r.createErr = p115.ErrDriveRejected
				relayUntil(t, s, &j, "attention")
				if r.roots != 0 || len(r.sent) != 0 || len(j.Cleanup) != 0 || j.Attempt.FreshDirectory {
					t.Fatal("同名冲突目录被认领")
				}
				return
			case "恢复目录被占用":
				relayUntil(t, s, &j, "relay_ready")
				s = restartRelay(t, s, r, &j)
				r.files[j.Attempt.TempDirCID] = []p115.ShareFile{{ID: "999"}}
				relayUntil(t, s, &j, "attention")
				if r.temps != 1 || len(r.sent) != 0 {
					t.Fatal("恢复时遗漏目录检查")
				}
				if err := s.cleanup(ctx, &j); err != nil || r.deleted != 0 {
					t.Fatal("回收了有其他文件的目录", err)
				}
				return
			case "响应不明":
				r.reject["2"] = p115.ErrCloudSubmissionUncertain
			case "余额耗尽":
				r.reject["2"] = p115.ErrCloudQuotaExhausted
			}
			relayUntil(t, s, &j, "select_account")
			if err := s.step(ctx, &j); err != nil {
				t.Fatal(err)
			}
			q := s.members.AccountOptions()[0].ED2KRelayQuota
			if r.quotaReads != 0 || !q.Known || tc == "响应不明" && q.Surplus != 2 || tc == "余额耗尽" && q.Surplus != 0 {
				t.Fatal("配额缓存异常", q.Surplus)
			}
		})
	}
}

func TestED2KRelayQuotaRestart(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	dir := t.TempDir()
	accounts, err := OpenP115AccountsSQLite(ctx, s.store, dir, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	doc := s.members.accounts.copy()
	for i := range doc.Accounts {
		doc.Accounts[i].Name = doc.Accounts[i].ID
		doc.Accounts[i].Ownership = "admin"
	}
	if err := accounts.commit(doc); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	for _, a := range doc.Accounts[:2] {
		if err := accounts.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 8, Total: 10}, old); err != nil {
			t.Fatal(err)
		}
	}
	reopen := func() {
		t.Helper()
		reloaded, err := OpenP115AccountsSQLite(ctx, s.store, dir, "test-key")
		if err != nil {
			t.Fatal(err)
		}
		pool, err := NewDynamicPool(ctx, s.store)
		if err != nil {
			t.Fatal(err)
		}
		s.members.Pool, s.members.accounts, s.cache.accounts = pool, reloaded, reloaded
	}
	reopen()
	main, _ := s.members.accounts.Primary("main")
	q := s.members.AccountOptions()[0].ED2KRelayQuota
	if !main.Summary.OfflineQuotaKnown || main.Summary.OfflineQuotaSurplus != 8 || !q.Known || q.Surplus != 8 || q.Total != 10 || q.CheckedAt != old {
		t.Fatal("重启后丢失正余额", main.Summary, q)
	}
	j := relayJob(t, s, "restart-quota")
	relayUntil(t, s, &j, "relay_wait")
	reopen()
	if q := s.members.AccountOptions()[0].ED2KRelayQuota; r.quotaReads != 0 || !q.Known || q.Surplus != 7 || q.CheckedAt != old {
		t.Fatal("重启后重复查询或扣减未落盘", q, r.quotaReads)
	}
}

func TestED2KRelayQuotaZeroRecheck(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		name    string
		now     time.Time
		age     time.Duration
		surplus int64
		reads   int
	}{
		{"同日不足六小时", now, 6*time.Hour - time.Millisecond, 5, 0},
		{"满六小时", now, 6 * time.Hour, 5, 1},
		{"跨日", now.Add(-12 * time.Hour), time.Minute, 5, 1},
		{"仍然为零", now, 7 * time.Hour, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newRelayTest(t)
			oneRelayPool(t, s)
			s.members.Pool.now = func() time.Time { return tc.now }
			a, _ := s.members.accounts.Get("a")
			checked := tc.now.Add(-tc.age).UnixMilli()
			if err := s.members.accounts.MarkOfflineQuotaExhausted(a, checked); err != nil {
				t.Fatal(err)
			}
			r.quota = p115.CloudOfflineQuota{Known: true, Surplus: tc.surplus, Total: 10}
			j := relayJob(t, s, "zero-recheck")
			want := int64(0)
			if tc.reads > 0 && tc.surplus > 0 {
				relayUntil(t, s, &j, "relay_wait")
				want = tc.surplus - 1
			} else {
				relayUntil(t, s, &j, "primary_ready")
			}
			if tc.reads > 0 {
				checked = tc.now.UnixMilli()
			}
			q := s.members.AccountOptions()[0].ED2KRelayQuota
			saved, _ := s.members.accounts.Get(a.ID)
			if r.quotaReads != tc.reads || !q.Known || q.Surplus != want || q.CheckedAt != checked || saved.Summary.OfflineQuotaCheckedAt != checked || relayQuotaNeedsRecheck(q, tc.now) {
				t.Fatal("零余额复核时机或校准结果错误", q, r.quotaReads)
			}
		})
	}
}

func TestED2KRelayQuotaProbeFailureAndRejection(t *testing.T) {
	s, r := newRelayTest(t)
	a, _ := s.members.accounts.Get("a")
	if err := s.members.accounts.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 4, Total: 9}, 1); err != nil {
		t.Fatal(err)
	}
	a, _ = s.members.accounts.Get("a")
	r.quotaErr = context.DeadlineExceeded
	if _, err := s.members.refreshRelayQuota(context.Background(), a); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	view := s.members.AccountOptions()[0]
	if q := view.ED2KRelayQuota; !q.Known || q.Surplus != 4 || q.CheckedAt != 1 || view.Summary != a.Summary {
		t.Fatal("查询失败覆盖已有余额", q)
	}
	r.reject["2"] = p115.ErrCloudQuotaExhausted
	j := relayJob(t, s, "quota-reject")
	relayUntil(t, s, &j, "select_account")
	if err := s.step(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	view = s.members.AccountOptions()[0]
	q := view.ED2KRelayQuota
	if r.quotaReads != 1 || !q.Known || q.Surplus != 0 || q.CheckedAt <= 1 || !view.Summary.OfflineQuotaKnown || view.Summary.OfflineQuotaSurplus != 0 || view.Summary.OfflineQuotaTotal != 9 || view.Summary.OfflineQuotaCheckedAt != q.CheckedAt {
		t.Fatal("拒绝后未按原总量归零或额外读配额", q, view.Summary, r.quotaReads)
	}
}

type relayQuotaStore struct {
	failingAccountStore
	writes int
}

func (s *relayQuotaStore) Save(data string) error {
	s.writes++
	return s.failingAccountStore.Save(data)
}

func TestED2KRelayBatchQuota(t *testing.T) {
	for _, exhausted := range []bool{false, true} {
		s, b, jobs := setupRelaySubmitBatch(t, 3, 8)
		disk := &relayQuotaStore{}
		s.members.accounts.store = disk
		a, _ := s.members.accounts.Get("a")
		if err := s.members.accounts.MarkOfflineQuotaExhausted(a, time.Now().Add(-7*time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		want := int64(5)
		if exhausted {
			want = 0
			b.response = func(links []string) ([]p115.CloudURLAddResult, error) {
				return []p115.CloudURLAddResult{{URL: links[0], Confirmed: true}, {URL: links[1], Rejected: true, RejectionCause: p115.ErrCloudQuotaExhausted}, {URL: links[2], Confirmed: true}}, nil
			}
		}
		disk.writes = 0
		runRelaySubmitRound(t, s, jobs)
		view := s.members.AccountOptions()[0]
		if b.quotaReads != 1 || disk.writes != 2 || view.ED2KRelayQuota.Surplus != want || view.Summary.OfflineQuotaSurplus != want || view.Summary.OfflineQuotaTotal != 8 {
			t.Fatal("批次应只校准、记账各一次", b.quotaReads, disk.writes, view.Summary)
		}
	}
}

func TestED2KRelayPrimaryQuota(t *testing.T) {
	for _, reject := range []bool{false, true} {
		s, r := newRelayTest(t)
		relayMode(t, s, "primary_only")
		a, _ := s.members.accounts.Primary("main")
		if err := s.members.accounts.SaveOfflineQuota(a, p115.CloudOfflineQuota{Known: true, Surplus: 4, Total: 9}, 1); err != nil {
			t.Fatal(err)
		}
		stage, want := "primary_wait", int64(3)
		if reject {
			r.reject["1"] = p115.ErrCloudQuotaExhausted
			stage, want = "attention", 0
		}
		j := relayJob(t, s, "main-quota")
		relayUntil(t, s, &j, stage)
		got, _ := s.members.accounts.Primary("main")
		if r.quotaReads != 0 || len(r.sent) != 1 || got.Summary.OfflineQuotaSurplus != want || got.Summary.OfflineQuotaTotal != 9 || reject && got.Summary.OfflineQuotaCheckedAt <= 1 {
			t.Fatal("主账号中转记账异常", got.Summary, r.quotaReads)
		}
	}
}

func TestED2KRelayCleanupRetryScope(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	j := relayJob(t, s, "owner")
	relayUntil(t, s, &j, "completed")
	r.deleteErr = errors.New("删除失败")
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "attention" {
		t.Fatal(err, j.CleanupState)
	}
	d, err := s.store.GetED2KRelayDir(ctx, j.TempDirGroupID)
	if err != nil || !d.TasksRemoved || d.CleanupState != "attention" {
		t.Fatal("共享目录异常状态不符", err, d)
	}
	old := d.Revision + 1
	m := s.members
	if _, _, err := m.RetryPoolCleanup(ctx, "a", &old); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("版本过期")
	}
	if _, _, err := m.RetryPoolCleanup(ctx, "main", nil); !errors.Is(err, ErrMemberPlayback) {
		t.Fatal("允许主账号重试")
	}
	if n, k, err := m.RetryPoolCleanup(ctx, "b", nil); err != nil || n != 0 || k != 0 {
		t.Fatal("触碰其他小号", err)
	}
	views, err := m.PoolAccountOptions(ctx)
	if err != nil || views[0].ED2KRelayCleanupAttention != 1 || views[1].ED2KRelayCleanupAttention != 0 {
		t.Fatal("异常归属错误", err)
	}
	before := r.temps
	if n, k, err := m.RetryPoolCleanup(ctx, "a", &d.Revision); err != nil || n != 1 || k != 0 || r.temps != before || r.deleted != 1 {
		t.Fatal("重试应只调度", err)
	}
	gotDir, err := s.store.GetED2KRelayDir(ctx, d.ID)
	if err != nil || gotDir.CleanupState != "pending" || gotDir.CleanupNextAt != 0 {
		t.Fatal("共享目录未重新排期", err, gotDir)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil || got.Revision != j.Revision || got.Status != "completed" || got.DeliveredFileID != j.DeliveredFileID || got.Stage != j.Stage || got.Message != j.Message {
		t.Fatal("重试改变主交付", err)
	}
	r.deleteErr = nil
	if err := s.cleanup(ctx, &got); err != nil || got.CleanupState != "done" || r.temps != before+1 || r.removed != 1 {
		t.Fatal("重试未复核或重复删除任务", err)
	}
	a := j.Attempt
	got.Cleanup = []model.ED2KRelayAttempt{a}
	got.CleanupState = "attention"
	got.Cleanup[0].ExecutorRevision++
	got.Status = "attention"
	if err := s.save(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if n, k, err := m.RetryPoolCleanup(ctx, "a", nil); err != nil || n != 0 || k != 1 {
		t.Fatal("旧凭据被调度", err)
	}
}

func TestED2KRelayCleanupSkipsInvalidTail(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "relay.db")
	s, r := newRelayTestAt(t, path)
	good := relayJob(t, s, "good")
	relayUntil(t, s, &good, "completed")
	// 构造历史单任务清理队列以验证损坏尾项 JSON 的隔离保护。
	legacy := good.Attempt
	legacy.TempDirGroupID = ""
	good.TempDirGroupID = ""
	good.Cleanup = []model.ED2KRelayAttempt{legacy}
	if err := s.save(ctx, &good); err != nil {
		t.Fatal(err)
	}
	r.deleteErr = context.DeadlineExceeded
	if err := s.cleanup(ctx, &good); err != nil || good.CleanupState != "attention" {
		t.Fatal(err)
	}
	bad := relayJob(t, s, "bad")
	db, err := sql.Open("sqlite", filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 队首账号及目录完全有效，仅尾项类型错误。不能把部分解码的队首拿去重排。
	if _, err = db.ExecContext(ctx, `UPDATE ed2k_relay_jobs SET cleanup_state='attention',
		cleanup_json=(SELECT json_insert(replace(cleanup_json,?,?), '$[#]',json_object('executorUid',2)) FROM ed2k_relay_jobs WHERE id=?)
		WHERE id=?`, good.ID, bad.ID, good.ID, bad.ID); err != nil {
		t.Fatal(err)
	}
	if n, k, err := s.members.RetryPoolCleanup(ctx, "a", nil); err != nil || n != 1 || k != 1 {
		t.Fatal("坏尾项影响合法重排", n, k, err)
	}
	got, err := s.Get(ctx, good.ID)
	if err != nil || got.CleanupState != "pending" || got.CleanupNextAt != 0 {
		t.Fatal("合法任务未重排", err)
	}
	var state string
	if err = db.QueryRowContext(ctx, "SELECT cleanup_state FROM ed2k_relay_jobs WHERE id=?", bad.ID).Scan(&state); err != nil || state != "attention" {
		t.Fatal("坏记录被重排", err)
	}
}

func relayDetail(cid string) p115.DrivePlaybackFile {
	return p115.DrivePlaybackFile{ID: "88", CID: cid, Name: "video.mkv", Size: 100, PickCode: "abc12345", SHA1: relaySHA}
}

func TestED2KRelayMissingSHAExactLeaf(t *testing.T) {
	for _, tc := range []string{"平铺", "结果子目录", "错误父目录", "编号变化", "大小变化", "提取码变化", "精查哈希畸形", "精查哈希冲突"} {
		t.Run(tc, func(t *testing.T) {
			s, r := newRelayTest(t)
			j := relayJob(t, s, "leaf")
			relayUntil(t, s, &j, "relay_wait")
			cid := j.Attempt.TempDirCID
			j.Attempt.ExpectedSHA1 = relaySHA
			r.files[cid][0].SHA1 = ""
			parent := cid
			if tc != "平铺" {
				parent = "500"
				task := r.tasks["2"]
				task.ResultID = parent
				r.tasks["2"] = task
				r.dirs[parent] = p115.DriveDirectory{CID: parent, ParentCID: cid, Name: "wrapper"}
				r.files[parent] = r.files[cid]
				r.files[cid] = []p115.ShareFile{{Directory: true, ID: parent, Name: "wrapper"}}
			}
			r.direct = true
			r.relayDetail = relayDetail(parent)
			switch tc {
			case "错误父目录":
				r.relayDetail.CID = cid
			case "编号变化":
				r.relayDetail.ID = "89"
			case "大小变化":
				r.relayDetail.Size++
			case "提取码变化":
				r.relayDetail.PickCode = "other"
			case "精查哈希畸形":
				r.relayDetail.SHA1 = "invalid"
			case "精查哈希冲突":
				r.relayDetail.SHA1 = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
			default:
				relayUntil(t, s, &j, "completed")
				if err := s.cleanup(context.Background(), &j); err != nil || j.CleanupState != "done" || r.relayDetails != 1 || r.picks != 0 || r.deleted != 1 {
					t.Fatalf("缺失哈希精查或清理失败 err=%v state=%s relayDetails=%d picks=%d deleted=%d", err, j.CleanupState, r.relayDetails, r.picks, r.deleted)
				}
				return
			}
			relayUntil(t, s, &j, "attention")
			if r.relayDetails != 1 || r.picks != 0 || r.posts != 0 || r.removed != 0 || r.deleted != 0 {
				t.Fatal("精查冲突后仍然写入")
			}
		})
	}
}

func TestED2KRelayRecheckAfterTaskRemoval(t *testing.T) {
	for _, tc := range []string{"新增文件", "移动目录", "哈希损坏"} {
		t.Run(tc, func(t *testing.T) {
			ctx := context.Background()
			s, r := newRelayTest(t)
			j := relayJob(t, s, "external")
			relayUntil(t, s, &j, "completed")
			// 验证历史单任务清理在删除任务后复核目录变更的护栏。
			legacy := j.Attempt
			legacy.TempDirGroupID = ""
			j.TempDirGroupID = ""
			j.Cleanup = []model.ED2KRelayAttempt{legacy}
			if err := s.save(ctx, &j); err != nil {
				t.Fatal(err)
			}
			cid := j.Cleanup[0].TempDirCID
			r.afterTaskRemoved = func() {
				switch tc {
				case "新增文件":
					r.files[cid] = append(r.files[cid], p115.ShareFile{ID: "90"})
				case "移动目录":
					d := r.dirs[cid]
					d.ParentCID = "123"
					r.dirs[cid] = d
				case "哈希损坏":
					r.files[cid][0].SHA1 = "invalid"
				}
			}
			if err := s.cleanup(ctx, &j); err != nil {
				t.Fatal(err)
			}
			s = restartRelay(t, s, r, &j)
			if j.CleanupState != "attention" || j.Status != "completed" || len(j.Cleanup) != 1 || !j.Cleanup[0].TaskRemoved || !j.Cleanup[0].DeletePending || r.removed != 1 || r.deleted != 0 || r.temps != 3 || r.relayDetails != 0 || !s.Excluded("2", "88", cid) {
				t.Fatal("删任务后未拦截外部变更或丢失检查点")
			}
		})
	}
}
