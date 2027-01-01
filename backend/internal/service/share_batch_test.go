package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
)

// 用独立的网盘树模拟转存与分享快照，分享中的目录 ID 与网盘 ID 不相同。
type batchTransferFake struct {
	owners                   map[string]string
	review                   bool
	sourceErr, receiveErr    error
	deleteErr, snapshotErr   error
	rootCount                int
	next                     int
	drive                    map[string][]p115.ShareFile
	names                    map[string]string
	shared                   []p115.ShareFile
	received                 []string
	shares, deletes, creates int
	ownListCalls             int
	password                 string
	driveReads               map[string]int
	afterReceive             func()
	afterDelete              func()
	cooldown                 time.Time
	clears                   int
}

func (f *batchTransferFake) ReceiveCooldown(string) time.Time { return f.cooldown }

func (f *batchTransferFake) ClearReceiveCooldown(cookie string) {
	f.clears++
	if p115.CookieUserID(cookie) == "42" {
		f.cooldown = time.Time{}
	}
}

func checkShareDeadline(t *testing.T, ctx context.Context, want time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if left := time.Until(deadline); !ok || left < want-time.Minute || left > want {
		t.Errorf("分享阶段剩余时间 %v，预期 %v", left, want)
	}
}

type deadlineShareClient struct {
	*batchTransferFake
	t *testing.T
}

func (f *deadlineShareClient) ListForTransfer(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	if offset > 0 {
		// 非自有来源第二页进入审核，不能缩短同批后续自有分享的时限。
		checkShareDeadline(f.t, ctx, 20*time.Minute)
		return nil, p115.ErrShareUnderReview
	}
	page, err := f.batchTransferFake.ListForTransfer(ctx, share, cid, offset, cookie)
	if share.Code == "review" && err == nil {
		page.Count = 2
	}
	return page, err
}

func (f *deadlineShareClient) ReceiveShare(ctx context.Context, share *p115.ShareInfo, ids []string, cid, cookie string) error {
	checkShareDeadline(f.t, ctx, 20*time.Minute)
	return f.batchTransferFake.ReceiveShare(ctx, share, ids, cid, cookie)
}

func TestTelegramShareBatchTimeoutByPhase(t *testing.T) {
	s, db, input := setupShareTasks(t, nil)
	client := &deadlineShareClient{batchTransferFake: &batchTransferFake{owners: map[string]string{"mine": "42"}}, t: t}
	gen := generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		if _, verified := ctx.Value(generationSnapshotKey{}).(generationSnapshot); verified {
			checkShareDeadline(t, ctx, 20*time.Minute)
		} else {
			checkShareDeadline(t, ctx, 6*time.Hour)
		}
		return &GenerationResult{Written: 1}, nil
	})
	s.Generator = NewShareWorkflow(client, gen, s.Cookie, s.Settings, s.Settings.root, db)
	root, cancel := context.WithCancel(context.Background())
	runs := NewShareRuns(root, s)
	runShareWorker(t, runs, cancel)
	inputs := []GenerateInput{input, input, input, input}
	for i, code := range []string{"review", "mine", "direct", "other"} {
		inputs[i].Mode, inputs[i].URL = "reshare", "https://115.com/s/"+code
	}
	inputs[2].Mode = "direct"
	out, err := runs.GenerateBatch(WithGenerationSource(root, "Telegram"), inputs)
	if err != nil || len(out) != len(inputs) || !errors.Is(out[0].Err, p115.ErrShareUnderReview) {
		t.Fatal("批次未隔离审核来源", err)
	}
	for _, item := range out[1:] {
		if item.Err != nil || item.Result == nil || item.Result.Written != 1 {
			t.Fatal("同批来源未完成", item.Err)
		}
	}
	if client.creates != 1 || len(client.driveReads) != 1 || out[1].Result.Mode != "direct" || out[2].Result.Mode != "direct" || strings.Join(client.received, ",") != "other" {
		t.Fatal("自有分享或直扫分享参与了转存")
	}
}

func (f *batchTransferFake) ListForTransfer(_ context.Context, share *p115.ShareInfo, _ string, _ int, cookie string) (*p115.SharePage, error) {
	if f.sourceErr != nil {
		return nil, f.sourceErr
	}
	if f.rootCount > 0 {
		files := make([]p115.ShareFile, f.rootCount)
		for i := range files {
			files[i] = p115.ShareFile{ID: strconv.Itoa(i + 1), Name: "电影.mkv", Size: 1 << 20}
		}
		return &p115.SharePage{OwnerID: "99", Count: len(files), Files: files}, nil
	}
	if cookie != "UID=42_A; SEID=private-cookie" {
		return nil, errors.New("未使用本次登录 Cookie")
	}
	if share.Code == "review" && f.review {
		return nil, p115.ErrShareUnderReview
	}
	owner := "99"
	if value, ok := f.owners[share.Code]; ok {
		owner = value
	}
	return &p115.SharePage{OwnerID: owner, Count: 1, Files: []p115.ShareFile{{ID: "10", Name: "同名电影.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 1 << 20}}}, nil
}

func (f *batchTransferFake) List(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	if share.Code != "own" {
		return f.ListForTransfer(ctx, share, cid, offset, cookie)
	}
	f.ownListCalls++
	if f.snapshotErr != nil {
		return nil, f.snapshotErr
	}
	if cookie != "UID=42_A; SEID=private-cookie" {
		return nil, errors.New("本人分享校验未携带 Cookie")
	}
	var files []p115.ShareFile
	if cid == "0" {
		files = f.shared
	} else {
		id, err := strconv.Atoi(cid)
		if err != nil {
			return nil, err
		}
		files = f.drive[strconv.Itoa(id-10000)]
	}
	result := make([]p115.ShareFile, len(files))
	copy(result, files)
	for i := range result {
		id, _ := strconv.Atoi(result[i].ID)
		result[i].ID = strconv.Itoa(id + 10000)
	}
	return &p115.SharePage{Count: len(result), Files: result}, nil
}

func (f *batchTransferFake) CreateDirectory(_ context.Context, parent, name, cookie string) (string, error) {
	if strings.HasPrefix(name, "Cinema115-临时-") && parent != "0" {
		return "", errors.New("批次分享转存未使用根目录")
	}
	if cookie != "UID=42_A; SEID=private-cookie" {
		return "", errors.New("创建目录账号错误")
	}
	if f.drive == nil {
		f.drive = make(map[string][]p115.ShareFile)
		f.names = make(map[string]string)
	}
	f.next++
	f.creates++
	id := strconv.Itoa(100 + f.next)
	f.names[id] = name
	f.drive[parent] = append(f.drive[parent], p115.ShareFile{ID: id, Name: name, Directory: true})
	return id, nil
}

func (f *batchTransferFake) ReceiveShare(_ context.Context, share *p115.ShareInfo, ids []string, cid, cookie string) error {
	if cookie != "UID=42_A; SEID=private-cookie" || f.rootCount == 0 && (len(ids) != 1 || ids[0] != "10") {
		return errors.New("转存参数不正确")
	}
	f.received = append(f.received, share.Code)
	if errors.Is(f.receiveErr, p115.ErrReceiveRestricted) {
		f.cooldown = time.Now().Add(2 * time.Hour)
	}
	if f.receiveErr != nil {
		return f.receiveErr
	}
	f.drive[cid] = append(f.drive[cid], p115.ShareFile{ID: strconv.Itoa(1000 + len(f.received)), Name: "同名电影.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 1 << 20})
	if f.afterReceive != nil {
		f.afterReceive()
	}
	return nil
}

func TestMergedShareChecksAccountBetweenSourcesWithoutSwitchingCookie(t *testing.T) {
	for _, action := range []string{"refresh", "sign-out"} {
		t.Run(action, func(t *testing.T) {
			fake := &batchTransferFake{}
			tasks, db, input := setupShareTasks(t, nil)
			settings := tasks.Settings.Value()
			settings.AccountID = "primary"
			if err := tasks.Settings.Save(settings); err != nil {
				t.Fatal(err)
			}
			cookie := tasks.Cookie()
			tasks.AccountCookie = func(id string) string {
				if id != "primary" {
					t.Fatal("batch switched account")
				}
				return cookie
			}
			fake.afterReceive = func() {
				cookie = "UID=42_B; SEID=refreshed"
				if action == "sign-out" {
					cookie = ""
				}
			}
			tasks.Generator = NewShareWorkflow(fake, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
				return &GenerationResult{Written: 1}, nil
			}), tasks.Cookie, tasks.Settings, tasks.Settings.root, db)
			inputs := []GenerateInput{input, input}
			inputs[0].URL, inputs[0].Mode = "https://115.com/s/a", "reshare"
			inputs[1].URL, inputs[1].Mode = "https://115.com/s/b", "reshare"
			outcomes, err := tasks.GenerateBatch(context.Background(), inputs)
			if err != nil {
				t.Fatal(err)
			}
			if action == "refresh" {
				if fake.creates != 3 || len(fake.received) != 2 || fake.shares != 1 || fake.deletes != 1 || outcomes[0].Err != nil || outcomes[1].Err != nil {
					t.Fatal("same-account refresh stopped or changed batch", fake.creates, fake.received, outcomes)
				}
			} else if fake.creates != 2 || len(fake.received) != 1 || fake.shares != 0 || fake.deletes != 0 || outcomes[0].Err == nil {
				t.Fatal("sign-out allowed another source write", fake.creates, fake.received, outcomes)
			}
		})
	}
}

func (f *batchTransferFake) DriveFiles(_ context.Context, cid string, _ int, cookie string) (*p115.SharePage, error) {
	if f.driveReads == nil {
		f.driveReads = make(map[string]int)
	}
	f.driveReads[cid]++
	if cookie != "UID=42_A; SEID=private-cookie" {
		return nil, errors.New("网盘读取账号错误")
	}
	return &p115.SharePage{Count: len(f.drive[cid]), Files: f.drive[cid]}, nil
}

func (f *batchTransferFake) SendShare(_ context.Context, ids []string, _ string) (*p115.ShareInfo, error) {
	f.shares++
	f.shared = nil
	for _, id := range ids {
		if name := f.names[id]; name != "" {
			f.shared = append(f.shared, p115.ShareFile{ID: id, Name: name, Directory: true})
		} else {
			f.shared = append(f.shared, p115.ShareFile{ID: id, Name: "同名电影.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 1 << 20})
		}
	}
	return &p115.ShareInfo{Code: "own", URL: "https://115.com/s/own"}, nil
}

func (f *batchTransferFake) ConfigureShare(_ context.Context, share *p115.ShareInfo, password, _ string) error {
	f.password = password
	share.Password = password
	share.URL = "https://115.com/s/own?password=" + password
	return nil
}

func (f *batchTransferFake) DeleteDirectory(_ context.Context, cid, cookie string) error {
	if cookie != "UID=42_A; SEID=private-cookie" || !strings.HasPrefix(f.names[cid], "Cinema115-临时-") {
		return errors.New("误删了父目录或来源目录")
	}
	f.deletes++
	err := f.deleteErr
	if f.afterDelete != nil {
		f.afterDelete()
	}
	return err
}

func (f *batchTransferFake) ReadDirectory(_ context.Context, id, _ string) (p115.DriveDirectory, error) {
	if f.names[id] == "" {
		return p115.DriveDirectory{}, errors.New("目录不可读")
	}
	return p115.DriveDirectory{CID: id, ParentCID: "0", Name: f.names[id]}, nil
}

func (f *batchTransferFake) DirectoryMissing(_ context.Context, id, _ string) (bool, error) {
	_, exists := f.names[id]
	return !exists, nil
}

func TestMergedShareRootLimitBeforeTransfer(t *testing.T) {
	f := &batchTransferFake{rootCount: 501}
	s, db, input := setupShareTasks(t, nil)
	input.Mode = "reshare"
	s.Generator = NewShareWorkflow(f, nil, s.Cookie, s.Settings, s.Settings.root, db)
	out, err := s.GenerateBatch(context.Background(), []GenerateInput{input, input})
	if err != nil || !errors.Is(out[0].Err, errShareRange) || f.creates != 0 || len(f.received) != 0 {
		t.Fatal(err, out, f.creates)
	}
	for _, task := range taskHistory(t, db) {
		if !strings.Contains(s.RetryReason(task), "范围超出") {
			t.Fatal(s.RetryReason(task))
		}
	}
}

func bindShareRetryAccount(t *testing.T, s *ShareTasks) {
	t.Helper()
	settings := s.Settings.Value()
	settings.AccountID = "primary"
	if err := s.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	s.AccountCookie = func(id string) string {
		if id != "primary" {
			return ""
		}
		return s.Cookie()
	}
}

func TestBatchCleanupRetryChecksDirectoryAndSharesReceipt(t *testing.T) {
	for _, missing := range []bool{false, true} {
		ctx := context.Background()
		ctx = WithShareTelegramReply(ctx, ShareTelegramReply{ChatID: 42})
		f := &batchTransferFake{deleteErr: errors.New("回收回执丢失")}
		s, db, input := setupShareTasks(t, nil)
		bindShareRetryAccount(t, s)
		s.OwnClient = f
		generated := 0
		w := NewShareWorkflow(f, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
			generated++
			return &GenerationResult{Written: 1}, nil
		}), s.Cookie, s.Settings, s.Settings.root, db)
		s.Generator = w
		input.Mode = "reshare"
		other := input
		other.URL = "https://115.com/s/second"
		if _, err := s.GenerateBatch(ctx, []GenerateInput{input, other}); err != nil {
			t.Fatal(err)
		}
		job := workflowJobs(t, w)[0]
		tasks := taskHistory(t, db)
		retry := func(ids ...string) {
			t.Helper()
			results, err := s.RetryTasks(ctx, ids)
			if err != nil || !results[0].Accepted {
				t.Fatal(err, results)
			}
			if err := s.retryDue(ctx, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		f.deleteErr, f.names[job.DirectoryID] = nil, "其他目录"
		retry(tasks[0].ID)
		if f.deletes != 1 {
			t.Fatal("误删改名目录")
		}
		f.names[job.DirectoryID] = job.DirectoryName
		want := 2
		if missing {
			delete(f.names, job.DirectoryID)
			want = 1
		} else {
			f.deleteErr = fmt.Errorf("%w：删除[其他目录]操作尚未执行完成，请稍后再试！", p115.ErrDeleteInProgress)
			f.afterDelete = func() { f.names[job.DirectoryID], f.deleteErr = "Cinema115-临时-已改名", nil }
			retry(tasks[0].ID)
			if f.deletes != 2 || workflowJobs(t, w)[0].Status != "deleting" {
				t.Fatal("退避后未复核目录")
			}
			f.names[job.DirectoryID], f.afterDelete = job.DirectoryName, nil
			want++
		}
		recorder := &shareReplyRecorder{}
		s.Notifier = recorder
		retry(tasks[0].ID, tasks[1].ID)
		if len(recorder.results) != 2 {
			t.Fatal("清理成功回执缺失")
		}
		for _, r := range recorder.results {
			if r == nil || r.Written != 1 || r.FileCount != 1 || !r.Cleaned || r.TempDirectoryID != job.DirectoryID || r.ReshareURL != job.ShareURL {
				t.Fatal("清理回执不完整", r)
			}
		}
		if f.deletes != want || f.shares != 1 || len(f.received) != 2 || generated != 2 || workflowJobs(t, w)[0].Status != "completed" {
			t.Fatal(f.deletes, f.shares, generated)
		}
		for _, task := range taskHistory(t, db) {
			if task.Status != "success" || task.Written != 1 {
				t.Fatal(task.Status, task.Error)
			}
		}
	}
}

func TestShareReadRetryDoesNotReplayReceive(t *testing.T) {
	for _, tc := range []struct {
		read, receive error
		wait, blocked bool
	}{
		{p115.ErrShareExpired, nil, false, true},
		{p115.ErrShareSnapshotPending, nil, true, false},
		{context.DeadlineExceeded, nil, false, false},
		{&p115.HTTPError{Status: 429}, nil, false, false},
		{nil, fmt.Errorf("%w：OOM command not allowed when used memory > 'maxmemory'.", p115.ErrReceiveRejected), false, true},
		{nil, context.DeadlineExceeded, false, true},
		{nil, &p115.HTTPError{Status: 503}, false, true},
	} {
		f := &batchTransferFake{sourceErr: tc.read, receiveErr: tc.receive}
		s, db, input := setupShareTasks(t, nil)
		bindShareRetryAccount(t, s)
		s.Generator = NewShareWorkflow(f, nil, s.Cookie, s.Settings, s.Settings.root, db)
		input.Mode = "reshare"
		if _, err := s.Generate(context.Background(), input); err == nil {
			t.Fatal("预期失败")
		}
		task := taskHistory(t, db)[0]
		reason := s.RetryReason(task)
		if (f.deletes == 1) != errors.Is(tc.receive, p115.ErrReceiveRejected) {
			t.Fatal(tc.receive, f.deletes)
		}
		if (reason != "") != tc.blocked || (task.NextRetryAt != nil) != tc.wait || (tc.read != nil && f.creates != 0) || tc.read == p115.ErrShareExpired && !strings.Contains(reason, "原分享已失效") {
			t.Fatal(tc, task.Status, reason, f.creates)
		}
	}
}

func TestRestrictedBatchRetriesOriginalLink(t *testing.T) {
	ctx := context.Background()
	s, db, input := setupShareTasks(t, nil)
	bindShareRetryAccount(t, s)
	input.Mode = "reshare"
	other := input
	other.URL = "https://115.com/s/other"
	f := &batchTransferFake{receiveErr: p115.ErrReceiveRestricted}
	w := NewShareWorkflow(f, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		return &GenerationResult{Written: 1}, nil
	}), s.Cookie, s.Settings, s.Settings.root, db)
	s.Generator = w
	out, err := s.GenerateBatch(ctx, []GenerateInput{input, other})
	if err != nil || !errors.Is(out[0].Err, p115.ErrReceiveRestricted) || f.creates != 2 || f.deletes != 1 {
		t.Fatal(err, out, f.creates, f.deletes)
	}
	jobs := workflowJobs(t, w)
	if len(jobs) != 1 || jobs[0].Status != "deleted" || !jobs[0].Finished || !strings.Contains(jobs[0].LastError, "已移入回收站") {
		t.Fatal(jobs)
	}
	id := taskHistory(t, db)[0].ID
	retry := func() {
		t.Helper()
		task, err := db.GetShareTask(ctx, id)
		var req shareTaskRequest
		if err != nil || json.Unmarshal(task.Request, &req) != nil || task.ShareURL != "" || strings.Contains(task.Error, "临时目录 ID") || !req.RetrySafe || req.ReshareCleanup != nil || req.ExpectedCounts != nil || req.Input.Mode != "reshare" {
			t.Fatal(err, task.Error, req)
		}
		if results, err := s.RetryTasks(ctx, []string{id}); err != nil || !results[0].Accepted {
			t.Fatal(err, results)
		}
		if err := s.retryDue(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	f.receiveErr, f.cooldown = nil, time.Now().Add(time.Hour)
	retry()
	if f.creates != 2 || len(workflowJobs(t, w)) != 1 || len(f.received) != 1 {
		t.Fatal("冷却期间仍创建了转存任务或目录")
	}
	f.cooldown = time.Time{}
	retry()
	task, err := db.GetShareTask(ctx, id)
	if err != nil || task.Status != "success" || f.creates != 3 || f.shares != 1 || f.deletes != 2 || f.names["103"] == jobs[0].DirectoryName {
		t.Fatal(err, task.Status, task.Error, f.names)
	}
}

func TestManualReshareRetryClearsCooldownOnce(t *testing.T) {
	ctx := context.Background()
	s, db, input := setupShareTasks(t, nil)
	bindShareRetryAccount(t, s)
	f := &batchTransferFake{cooldown: time.Now().Add(time.Hour), receiveErr: p115.ErrReceiveRestricted}
	s.OwnClient = f
	s.Generator = NewShareWorkflow(f, nil, s.Cookie, s.Settings, s.Settings.root, db)
	input.Mode = "reshare"
	for _, code := range []string{"first", "second"} {
		input.URL = "https://115.com/s/" + code
		if _, err := s.Generate(ctx, input); !errors.Is(err, errReceiveCooldown) {
			t.Fatal(err)
		}
	}
	tasks := taskHistory(t, db)
	ids := []string{tasks[0].ID, tasks[1].ID}
	if results, err := s.RetryTasks(ctx, ids); err != nil || !results[0].Accepted || !results[1].Accepted || f.clears != 1 {
		t.Fatal(err, results, f.clears)
	}
	if results, err := s.RetryTasks(ctx, ids); err != nil || results[0].Accepted || results[1].Accepted || f.clears != 1 {
		t.Fatal("重复提交不应清除冷却", err, results, f.clears)
	}
	if err := s.retryDue(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.clears != 1 || f.creates != 1 || len(f.received) != 1 || !time.Now().Before(f.cooldown) {
		t.Fatal(f.clears, f.creates, f.received, f.cooldown)
	}
	tasks = taskHistory(t, db)
	if tasks[0].ManualRetries != 1 || tasks[1].ManualRetries != 1 || !strings.Contains(tasks[0].Error+tasks[1].Error, "接收冷却中") {
		t.Fatal("第二条重试未命中冷却")
	}
	input.Mode = "direct"
	if _, _, err := s.prepareTaskRecord(ctx, input, "direct", "failed"); err != nil {
		t.Fatal(err)
	}
	if results, err := s.RetryTasks(ctx, []string{"direct"}); err != nil || !results[0].Accepted || f.clears != 1 {
		t.Fatal("直扫重试不应清除冷却", err, results, f.clears)
	}
}

func TestRestrictedReceiveRetainsUnconfirmedDirectory(t *testing.T) {
	for _, stage := range []string{"第二包", "第二来源", "回收失败"} {
		s, db, input := setupShareTasks(t, nil)
		bindShareRetryAccount(t, s)
		input.Mode = "reshare"
		f := &batchTransferFake{}
		f.afterReceive = func() { f.receiveErr = p115.ErrReceiveRestricted }
		inputs := []GenerateInput{input}
		wantDeletes, wantReceives := 0, 2
		switch stage {
		case "第二包":
			f.rootCount = 101
		case "第二来源":
			inputs = append(inputs, input)
		case "回收失败":
			f.receiveErr, f.deleteErr = p115.ErrReceiveRestricted, context.DeadlineExceeded
			wantDeletes, wantReceives = 1, 1
		}
		s.Generator = NewShareWorkflow(f, nil, s.Cookie, s.Settings, s.Settings.root, db)
		out, err := s.GenerateBatch(context.Background(), inputs)
		if err != nil || !errors.Is(out[0].Err, p115.ErrReceiveRestricted) || !strings.Contains(out[0].Err.Error(), "保留临时目录") || f.deletes != wantDeletes || len(f.received) != wantReceives {
			t.Fatal(stage, err, out, f.deletes, f.received)
		}
		for _, task := range taskHistory(t, db) {
			if s.RetryReason(task) == "" {
				t.Fatal(stage, "错误放行重试")
			}
		}
	}
}

func TestShareRetryVerifiesSnapshotBeforeGeneration(t *testing.T) {
	ctx := context.Background()
	s, db, input := setupShareTasks(t, nil)
	bindShareRetryAccount(t, s)
	input.Mode, input.MinSizeMB = "reshare", 0
	f := &batchTransferFake{snapshotErr: p115.ErrShareUnderReview}
	s.OwnClient = f
	generated := 0
	s.Generator = NewShareWorkflow(f, generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		generated++
		snap, ok := ctx.Value(generationSnapshotKey{}).(generationSnapshot)
		if !ok || len(snap.Files) != 1 || in.Mode != "direct" {
			t.Fatal("未复用核验后的新分享快照")
		}
		return &GenerationResult{Written: 1}, nil
	}), s.Cookie, s.Settings, s.Settings.root, db)
	if _, err := s.Generate(ctx, input); !errors.Is(err, p115.ErrShareUnderReview) {
		t.Fatal(err)
	}
	complete := f.shared
	f.snapshotErr, f.shared = nil, nil
	retry := func() {
		t.Helper()
		task := taskHistory(t, db)[0]
		if task.NextRetryAt == nil {
			t.Fatal(task.Status, task.Error)
		}
		if err := s.retryDue(ctx, *task.NextRetryAt); err != nil {
			t.Fatal(err)
		}
	}
	retry()
	if generated != 0 {
		t.Fatal("残缺快照进入生成")
	}
	f.shared = complete
	retry()
	if task := taskHistory(t, db)[0]; task.Status != "success" || generated != 1 || f.ownListCalls != 3 || f.shares != 1 || len(f.received) != 1 || f.deletes != 0 {
		t.Fatal(task.Status, generated, f.ownListCalls)
	}
}

func TestBatchRetryReusesNewShareAfterGenerationFailure(t *testing.T) {
	ctx := context.Background()
	f := &batchTransferFake{}
	s, db, input := setupShareTasks(t, nil)
	bindShareRetryAccount(t, s)
	input.Mode = "reshare"
	generated := 0
	s.Generator = NewShareWorkflow(f, generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		generated++
		if generated == 1 {
			return nil, errors.New("写入失败")
		}
		if generated == 2 {
			return &GenerationResult{Written: 1, MetadataFailed: 1}, nil
		}
		if generated == 3 {
			return &GenerationResult{FileCount: 1}, nil
		}
		if in.Mode != "direct" || !strings.Contains(in.URL, "/own?") || in.CID != "0" {
			t.Fatal(in)
		}
		return &GenerationResult{Written: 1}, nil
	}), s.Cookie, s.Settings, s.Settings.root, db)
	if _, err := s.GenerateBatch(ctx, []GenerateInput{input}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		task := taskHistory(t, db)[0]
		if task.Status != "failed" {
			t.Fatal("不完整的生成被标为成功", task)
		}
		if result, err := s.RetryTasks(ctx, []string{task.ID}); err != nil || !result[0].Accepted {
			t.Fatal(result, err)
		}
		if err := s.retryDue(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	task := taskHistory(t, db)[0]
	if generated != 4 || f.creates != 1 || f.shares != 1 || f.deletes != 0 || len(f.received) != 1 || task.Status != "success" || !strings.Contains(task.Note, "临时目录保留") {
		t.Fatal(task.Status, task.Note)
	}
}

func TestMergedShareExcludesReviewAndRetriesOnlyThatSource(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("重试开关%v", enabled), func(t *testing.T) {
			f := &batchTransferFake{review: true}
			s, db, input := setupShareTasks(t, nil)
			settings := s.Settings.Value()
			settings.ReshareEnabled = true
			settings.ReviewRetryEnabled = enabled
			settings.FixedSharePassword = "abcd"
			if err := s.Settings.Save(settings); err != nil {
				t.Fatal(err)
			}
			var generated []GenerateInput
			gen := generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
				if ctx.Value(generationCookieKey{}) != "UID=42_A; SEID=private-cookie" {
					t.Error("生成未固定使用本人 Cookie")
				}
				if in.CID != "0" || len(ctx.Value(generationRootIDsKey{}).([]string)) != 1 || in.URL != "https://115.com/s/own?password=abcd" {
					t.Error("没有在同一新分享的来源目录生成", in.CID)
				}
				generated = append(generated, in)
				return &GenerationResult{Written: 1, Files: []GeneratedSTRM{{Path: "同名电影.strm"}}}, nil
			})
			w := NewShareWorkflow(f, gen, s.Cookie, s.Settings, s.Settings.root, db)
			w.PollInterval = time.Millisecond
			s.Generator = &LoggedGenerator{Generator: w, Logs: &GenerationLogs{}}
			inputs := make([]GenerateInput, 3)
			for i, code := range []string{"a", "review", "b"} {
				inputs[i] = input
				inputs[i].URL = "https://115.com/s/" + code
				inputs[i].Mode = "reshare"
			}
			out, err := s.GenerateBatch(WithGenerationSource(context.Background(), "Telegram"), inputs)
			if err != nil {
				t.Fatal(err)
			}
			if len(out) != 3 || out[0].Err != nil || out[2].Err != nil || !errors.Is(out[1].Err, p115.ErrShareUnderReview) {
				t.Fatal("未隔离审核项", out, err)
			}
			if f.shares != 1 || f.deletes != 1 || f.creates != 3 || strings.Join(f.received, ",") != "a,b" || len(generated) != 2 {
				t.Fatal("没有统一转存分享或审核项被转存", f.shares, f.deletes, f.creates, f.received)
			}
			if f.ownListCalls != 1 {
				t.Fatal("平铺新分享被重复读取", f.ownListCalls)
			}
			for cid, count := range f.driveReads {
				if count != 1 {
					t.Fatalf("verified directory %s reread %d times", cid, count)
				}
			}
			jobs := workflowJobs(t, w)
			if len(jobs) != 1 || jobs[0].Stats == nil || jobs[0].Stats.ScanRounds != 1 {
				t.Fatal("missing persisted scan metrics", jobs)
			}
			if out[0].Result.ReshareURL != out[2].Result.ReshareURL || !out[0].Result.Cleaned || out[0].Result.Written != 1 || out[0].RetryRootIDs[0] == out[2].RetryRootIDs[0] {
				t.Fatal("共用分享、来源目录或计数错误")
			}
			for _, task := range taskHistory(t, db) {
				if strings.Contains(task.SourceURL, "/review") {
					var req shareTaskRequest
					if err := json.Unmarshal(task.Request, &req); err != nil || req.Merged {
						t.Fatal("原分享审核项误标为合并", err)
					}
					req.Merged = true
					if err := s.save(context.Background(), &task, req); err != nil {
						t.Fatal(err)
					}
					want := "review"
					if enabled {
						want = "waiting_review"
					}
					if task.Status != want || (task.NextRetryAt != nil) != enabled {
						t.Fatal("审核重试没有独立持久化", task.Status)
					}
				} else if task.Status != "success" {
					t.Fatal("正常来源未成功", task.Status)
				}
			}
			// 调度器重新装配后仍能从数据库找到审核项；模拟该项审核通过。
			f.review = false
			// 单链接重试仍使用原有工作流，因此生成起始目录为新分享根目录。
			w.Generator = generateFunc(func(_ context.Context, in GenerateInput) (*GenerationResult, error) {
				generated = append(generated, in)
				return &GenerationResult{Written: 1}, nil
			})
			restarted := &ShareTasks{
				Store:     db,
				Generator: s.Generator,
				Settings:  s.Settings,
				Cookie:    s.Cookie,
			}
			if err := restarted.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			want := 1
			if enabled {
				want = 2
				for _, task := range taskHistory(t, db) {
					var req shareTaskRequest
					if strings.Contains(task.SourceURL, "/review") && (json.Unmarshal(task.Request, &req) != nil || req.Merged) {
						t.Fatal("旧审核项重试仍带有合并标记")
					}
				}
			}
			if f.shares != want || len(f.received) != want+1 {
				t.Fatal("自动重试重复处理了正常来源", f.received)
			}
		})
	}
}

func TestMergedShareReceiveReviewDoesNotReplayMutation(t *testing.T) {
	f := &batchTransferFake{receiveErr: p115.ErrShareUnderReview}
	s, db, input := setupShareTasks(t, nil)
	w := NewShareWorkflow(f, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		t.Error("失败转存后继续生成")
		return nil, nil
	}), s.Cookie, s.Settings, s.Settings.root, db)
	s.Generator = w
	input.URL = "https://115.com/s/a"
	input.Mode = "reshare"
	out, err := s.GenerateBatch(context.Background(), []GenerateInput{input})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(out[0].Err, p115.ErrShareUnderReview) || f.shares != 0 || f.deletes != 0 {
		t.Fatal("失败后继续分享或清理")
	}
	task := taskHistory(t, db)[0]
	if task.Status != "review" || task.NextRetryAt != nil {
		t.Fatal("已发起转存的异常被自动重放")
	}
}

func TestMergedAllReviewDoesNotCreateEmptyShare(t *testing.T) {
	f := &batchTransferFake{review: true}
	s, db, input := setupShareTasks(t, nil)
	s.Generator = NewShareWorkflow(f, generateFunc(func(context.Context, GenerateInput) (*GenerationResult, error) {
		t.Error("审核中仍调用生成")
		return nil, nil
	}), s.Cookie, s.Settings, s.Settings.root, db)
	input.URL, input.Mode = "https://115.com/s/review", "reshare"
	out, err := s.GenerateBatch(context.Background(), []GenerateInput{input})
	if err != nil || !errors.Is(out[0].Err, p115.ErrShareUnderReview) || f.creates != 0 || f.shares != 0 || taskHistory(t, db)[0].Status != "waiting_review" {
		t.Fatal("全审核批次创建了空分享或未安排重试", err)
	}
}

func TestMergedOwnShareRetryKeepsSourceCIDAndDoesNotRecreateShare(t *testing.T) {
	f := &batchTransferFake{}
	s, db, input := setupShareTasks(t, nil)
	var retryRoot string
	gen := generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		ids := ctx.Value(generationRootIDsKey{}).([]string)
		if ids[0] == "11001" {
			retryRoot = ids[0]
			return nil, p115.ErrShareUnderReview
		}
		return &GenerationResult{Written: 2}, nil
	})
	w := NewShareWorkflow(f, gen, s.Cookie, s.Settings, s.Settings.root, db)
	s.Generator = w
	inputs := []GenerateInput{input, input}
	inputs[0].URL, inputs[0].Mode = "https://115.com/s/a", "reshare"
	inputs[1].URL, inputs[1].Mode = "https://115.com/s/b", "reshare"
	out, err := s.GenerateBatch(context.Background(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(out[0].Err, p115.ErrShareUnderReview) || out[1].Err != nil || f.deletes != 0 || retryRoot == "" {
		t.Fatal("合并后的来源错误未隔离或误清理")
	}
	for _, task := range taskHistory(t, db) {
		if strings.Contains(task.SourceURL, "/b") && task.Status != "success" {
			t.Fatal("成功来源进入了重试")
		}
	}
	calls := 0
	w.Generator = generateFunc(func(ctx context.Context, in GenerateInput) (*GenerationResult, error) {
		calls++
		if in.Mode != "direct" || in.CID != "0" || ctx.Value(generationRootIDsKey{}).([]string)[0] != retryRoot || !strings.Contains(in.URL, "/own?") {
			t.Fatal("重试没有限定到原合并分享的来源目录", in.CID)
		}
		checkShareDeadline(t, ctx, 20*time.Minute)
		return &GenerationResult{Written: 1}, nil
	})
	if err := s.retryDue(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || f.shares != 1 || len(f.received) != 2 || f.deletes != 0 {
		t.Fatal("审核重试重新转存、分享或清理了合并目录")
	}
}
