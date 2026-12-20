package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

const relayHash = "0123456789abcdef0123456789abcdef"
const relaySHA = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

type relayStub struct {
	picks, light, roots, targets, temps, inspections, details, tickets, quotaReads int
	pause                                                                          string
	direct, noReceipt, pickOnly                                                    bool
	quota                                                                          p115.CloudOfflineQuota
	quotaErr                                                                       error
	beforeChallenge                                                                func()
	pickOverride                                                                   *p115.DownloadInfo
	afterTaskRemoved                                                               func()
	relayDetail                                                                    p115.DrivePlaybackFile
	relayDetails                                                                   int
	failAt                                                                         string
	beforeRange                                                                    func()
	beforeSubmit                                                                   func()
	CloudClient                                                                    *p115.CloudClient
	t                                                                              *testing.T
	dirs                                                                           map[string]p115.DriveDirectory
	files                                                                          map[string][]p115.ShareFile
	tasks                                                                          map[string]p115.ED2KTaskObservation
	reject                                                                         map[string]error
	sent                                                                           []string
	removed, deleted, creates, posts, ranges                                       int
	deleteErr, createErr                                                           error
	actual                                                                         p115.DrivePlaybackFile
	unsupported, hide                                                              bool
	client                                                                         *p115.ShareClient
}

func (r *relayStub) WithRequestGate(ctx context.Context) context.Context {
	return r.CloudClient.WithRequestGate(ctx)
}
func (r *relayStub) RequestCooldown(uid string) time.Time {
	return r.CloudClient.RequestCooldown(uid)
}

func (r *relayStub) OfflineQuota(context.Context, string) (p115.CloudOfflineQuota, error) {
	r.quotaReads++
	return r.quota, r.quotaErr
}
func (r *relayStub) ReadDirectory(_ context.Context, cid, cookie string) (p115.DriveDirectory, error) {
	r.light++
	if cid == "0" {
		return p115.DriveDirectory{CID: "0", Path: "/"}, nil
	}
	return r.dirs[cid], nil
}
func (r *relayStub) PlaybackRangeSHA1(ctx context.Context, info *p115.DownloadInfo, start, end int64) (string, error) {
	return r.client.PlaybackRangeSHA1(ctx, info, start, end)
}
func (r *relayStub) ReadDirectoryFiles(_ context.Context, cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
	if cid == "0" {
		r.roots++
	} else if cid == "55" {
		r.targets++
		if r.failAt == "/files" {
			return p115.DriveDirectory{}, nil, context.DeadlineExceeded
		}
	} else {
		r.temps++
	}
	if cid == "0" {
		if p115.CookieUserID(cookie) == "1" {
			return p115.DriveDirectory{CID: "0", Path: "/"}, r.files[cid], nil
		}
		var files []p115.ShareFile
		for key, v := range r.dirs {
			if v.ParentCID == "0" {
				files = append(files, p115.ShareFile{Directory: true, ID: key, Name: v.Name})
			}
		}
		return p115.DriveDirectory{CID: "0"}, files, nil
	}
	d, ok := r.dirs[cid]
	if !ok {
		return d, nil, errors.New("不存在")
	}
	return d, r.files[cid], nil
}
func (r *relayStub) CreateDirectory(_ context.Context, parent, name, cookie string) (string, error) {
	r.creates++
	if parent != "0" || (!validShortRelayDirName(name) && !strings.HasPrefix(name, "Cinema115-ed2k-relay-")) || cookie == "UID=1_A" {
		r.t.Fatal("中转目录归属错误")
	}
	id := fmt.Sprint(100 + r.creates)
	r.dirs[id] = p115.DriveDirectory{CID: id, Name: name, ParentCID: "0"}
	if r.createErr != nil {
		return "", r.createErr
	}
	return id, nil
}
func (r *relayStub) SubmitURLWithCheck(_ context.Context, cookie, link, cid string, beforeSend func() error) error {
	if r.beforeSubmit != nil {
		r.beforeSubmit()
	}
	if err := beforeSend(); err != nil {
		return err
	}
	uid := p115.CookieUserID(cookie)
	claim, parseErr := parseED2KFile(link)
	if parseErr != nil {
		r.t.Fatal(parseErr)
	}
	r.sent = append(r.sent, uid)
	err := r.reject[uid]
	if err != nil && p115.CloudSubmissionCause(err) != p115.ErrCloudSubmissionUncertain {
		return err
	}
	id, pc := "88", "abc12345"
	if uid == "1" {
		id, pc = "99", "xyz12345"
	}
	r.tasks[uid] = p115.ED2KTaskObservation{Present: true, Hash: claim.Hash, TargetCID: cid, ResultID: id, State: "completed", Name: claim.Name, Size: claim.Size}
	r.files[cid] = []p115.ShareFile{{ID: id, PickCode: pc, Name: claim.Name, Size: claim.Size, SHA1: relaySHA}}
	return err
}
func (r *relayStub) InspectED2KTask(_ context.Context, cookie, hash string) (p115.ED2KTaskObservation, error) {
	r.inspections++
	if r.pause == "relay_ready" {
		return p115.ED2KTaskObservation{}, context.DeadlineExceeded
	}
	if r.hide {
		return p115.ED2KTaskObservation{}, nil
	}
	task := r.tasks[p115.CookieUserID(cookie)]
	if task.Hash != hash {
		return p115.ED2KTaskObservation{}, nil
	}
	return task, nil
}
func (r *relayStub) DeleteTaskKeepFiles(_ context.Context, cookie, hash string) error {
	uid := p115.CookieUserID(cookie)
	if uid == "1" || r.tasks[uid].Hash != hash {
		r.t.Fatal("误删任务")
	}
	delete(r.tasks, uid)
	r.removed++
	if r.afterTaskRemoved != nil {
		r.afterTaskRemoved()
	}
	return nil
}
func (r *relayStub) ListED2KTasks(_ context.Context, _ string, _ int) (map[string]p115.ED2KTaskObservation, bool, error) {
	// 既有单任务测试通过单条 InspectED2KTask 校验精确计数，这里返回未完整页以走单条回退路径。
	return nil, false, nil
}
func (r *relayStub) DeleteTasksKeepFiles(ctx context.Context, cookie string, hashes []string) error {
	for _, h := range hashes {
		if err := r.DeleteTaskKeepFiles(ctx, cookie, h); err != nil {
			return err
		}
	}
	return nil
}
func (r *relayStub) DirectoryMissing(_ context.Context, cid, cookie string) (bool, error) {
	_, found := r.dirs[cid]
	return !found, nil
}
func (r *relayStub) DeleteDirectory(_ context.Context, cid, cookie string) error {
	if cid == "0" || cid == "55" || p115.CookieUserID(cookie) == "1" {
		r.t.Fatal("误删主账号或根目录")
	}
	r.deleted++
	if r.deleteErr == nil {
		delete(r.dirs, cid)
	}
	return r.deleteErr
}
func (r *relayStub) PickCodeInstantInfo(_ context.Context, pc, cookie string) (*p115.DownloadInfo, error) {
	r.picks++
	if r.pickOverride != nil {
		return r.pickOverride, nil
	}
	if pc != "abc12345" || p115.CookieUserID(cookie) == "1" {
		r.t.Fatal("取链来源错误")
	}
	return &p115.DownloadInfo{FileID: "88", Size: 100, SHA1: relaySHA, Name: "other", URL: "https://cdn.115cdn.net/file?sign=secret"}, nil
}
func (r *relayStub) RelayFileInfo(_ context.Context, id, cookie string) (p115.DrivePlaybackFile, error) {
	if p115.CookieUserID(cookie) == "2" {
		if id != "88" {
			r.t.Fatal("精查未固定小号与文件编号")
		}
		r.relayDetails++
		return r.relayDetail, nil
	}
	r.details++
	if r.pause == "primary_verify" {
		return p115.DrivePlaybackFile{}, context.DeadlineExceeded
	}
	return r.actual, nil
}
func (r *relayStub) UploadRelay(ctx context.Context, info *p115.DownloadInfo, scope, cid, cookie string) (*p115.InstantUploadResult, error) {
	if cookie != "UID=1_A" || cid != "55" || info.Name != r.actual.Name || info.SHA1 != relaySHA {
		r.t.Fatal("未固定主账号目标与文件身份")
	}
	result := &p115.InstantUploadResult{FileID: "99", PickCode: "xyz12345"}
	if info.FileID == "" {
		r.posts++
	} else {
		var err error
		result, err = r.client.UploadRelay(ctx, info, scope, cid, cookie)
		if err != nil {
			return nil, err
		}
	}
	r.files[cid] = []p115.ShareFile{{ID: "99", Name: info.Name, Size: 100, SHA1: relaySHA, PickCode: "xyz12345"}}
	if r.noReceipt {
		return nil, p115.ErrInstantUncertain
	}
	return result, nil
}

// 用真实 115 秒传协议驱动二次校验，仅替换传输层和网盘列表。
func (r *relayStub) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == r.failAt {
		return nil, context.DeadlineExceeded
	}
	reply := func(v []byte) *http.Response {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(v))}
	}
	if req.URL.Host == "cdn.115cdn.net" {
		if r.beforeRange != nil {
			r.beforeRange()
		}
		r.ranges++
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("Range") != "bytes=1-3" || req.Header.Get("User-Agent") != p115.PlaybackUserAgent {
			r.t.Fatal("校验片段范围或凭据错误")
		}
		resp := reply([]byte("abc"))
		resp.StatusCode = 206
		resp.Header.Set("Content-Range", "bytes 1-3/100")
		return resp, nil
	}
	if req.Header.Get("Cookie") != "UID=1_A" {
		r.t.Fatal("秒传使用了其他凭据")
	}
	switch req.URL.Path {
	case "/files":
		r.t.Fatal("秒传内部重复读取目录")
	case "/files/uploadinfo":
		r.tickets++
		return reply([]byte(`{"user_id":1,"userkey":"test"}`)), nil
	case "/4.0/initupload.php":
		r.posts++
		data, _ := io.ReadAll(req.Body)
		plain, err := p115.AESDecryptCBC(data)
		if err != nil {
			r.t.Fatal(err)
		}
		form, _ := url.ParseQuery(string(plain))
		if form.Get("target") != "U_1_55" || form.Get("filename") != r.actual.Name || form.Get("sign_val") != "" && form.Get("sign_val") != "A9993E364706816ABA3E25717850C26C9CD0D89D" {
			r.t.Fatal("秒传校验错误")
		}
		body := `{"status":7,"sign_key":"key","sign_check":"1-3"}`
		if r.unsupported {
			body = `{"status":1}`
		} else if r.direct || form.Get("sign_val") != "" {
			body = `{"status":2,"file_id":"99","pickcode":"xyz12345"}`
			if r.pickOnly {
				body = `{"status":2,"pickcode":"xyz12345"}`
			}
		}
		if r.beforeChallenge != nil {
			r.beforeChallenge()
			r.beforeChallenge = nil
		}
		block := []byte{byte(min(15, len(body)) << 4)}
		if len(body) >= 15 {
			block = append(block, byte(len(body)-15))
		}
		block = append(block, body...)
		frame := binary.LittleEndian.AppendUint16(nil, uint16(len(block)))
		frame = append(frame, block...)
		frame = append(frame, 0, 0)
		encrypted, err := p115.AESEncryptCBC(frame)
		if err != nil {
			r.t.Fatal(err)
		}
		return reply(encrypted), nil
	}
	r.t.Fatal("发生非预期的上传请求")
	return nil, nil
}

func newRelayTest(t *testing.T) (*ED2KRelayService, *relayStub) {
	t.Helper()
	return newRelayTestAt(t, filepath.Join(t.TempDir(), "relay.db"))
}

func newRelayTestAt(t *testing.T, path string) (*ED2KRelayService, *relayStub) {
	t.Helper()
	ctx := context.Background()
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	primary := poolTestAccount("main", "1")
	primary.Primary = true
	accounts := &P115Accounts{store: &failingAccountStore{}, value: accountDocument{Version: 1, Accounts: []P115Account{primary, poolTestAccount("a", "2"), poolTestAccount("b", "3")}}}
	pool, err := NewDynamicPool(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	m := &MemberPlaybackService{Pool: pool, accounts: accounts}
	m.PoolRequests.Configure(time.Millisecond, time.Millisecond)
	for _, id := range []string{"a", "b"} {
		if err := m.SetED2KRelay(ctx, id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	r := &relayStub{CloudClient: p115.NewCloudClient(), t: t, dirs: map[string]p115.DriveDirectory{"55": {CID: "55", Path: "/target"}}, files: map[string][]p115.ShareFile{}, tasks: map[string]p115.ED2KTaskObservation{}, reject: map[string]error{}, actual: p115.DrivePlaybackFile{ID: "99", Name: "video.mkv", CID: "55", Size: 100, SHA1: relaySHA, PickCode: "xyz12345"}, client: p115.NewShareClient()}
	r.client.HTTP.Transport = r
	cache := &PlaybackCache{client: r.client, accounts: accounts}
	s, err := NewED2KRelayService(ctx, db, m, cache, r.client, r.CloudClient, &CloudDownloadCoordinator{})
	if err != nil {
		t.Fatal(err)
	}
	s.drive, s.cloud, m.RelayQuotaClient = r, r, r
	return s, r
}
func relayJob(t *testing.T, s *ED2KRelayService, key string) model.ED2KRelayJob {
	t.Helper()
	j, err := s.Submit(context.Background(), ED2KRelayInput{SourceModule: "cloud_download", RequestKey: key, RawURL: "ed2k://|file|video.mkv|100|" + relayHash + "|/", PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target"})
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func relayUntil(t *testing.T, s *ED2KRelayService, j *model.ED2KRelayJob, want string) {
	t.Helper()
	// 连续执行的两个阶段通过模拟下一次只读请求超时停在持久化检查点。
	if r, ok := s.drive.(*relayStub); ok && (want == "relay_ready" || want == "primary_verify") {
		r.pause = want
		defer func() { r.pause = "" }()
	}
	for i := 0; i < 18; i++ {
		if j.Stage == want || j.Status == want {
			return
		}
		if err := s.step(context.Background(), j); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("未到达 %s，当前 %s/%s %s", want, j.Status, j.Stage, j.Message)
}
func restartRelay(t *testing.T, s *ED2KRelayService, r *relayStub, j *model.ED2KRelayJob) *ED2KRelayService {
	t.Helper()
	next, err := NewED2KRelayService(context.Background(), s.store, s.members, s.cache, r.client, r.CloudClient, s.coordinator)
	if err != nil {
		t.Fatal(err)
	}
	next.drive, next.cloud, s.members.RelayQuotaClient = r, r, r
	*j, err = next.Get(context.Background(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	return next
}
func TestED2KRelayDeliveryAndCleanup(t *testing.T) {
	s, r := newRelayTest(t)
	j := relayJob(t, s, "one")
	relayUntil(t, s, &j, "relay_ready")
	if !s.Excluded("2", "88", "101") || s.Excluded("1", "88", "101") {
		t.Fatal("临时目录未按 UID 隔离")
	}
	other := relayJob(t, s, "two")
	if err := s.step(context.Background(), &other); err != nil || other.Status != "queued" {
		t.Fatal("相同资源并发提交", err)
	}
	relayUntil(t, s, &j, "completed")
	if r.posts != 2 || r.ranges != 1 || !slices.Equal(r.sent, []string{"2"}) || j.DeliveredParentCID != "55" || j.DeliveredSHA1 != relaySHA || j.CleanupState != "pending" || r.deleted != 0 {
		t.Fatal("交付或二次校验异常", j)
	}
	s = restartRelay(t, s, r, &j)
	if !s.Excluded("2", "88", "other") || s.cache.put(PlaybackCacheEntry{UID: "2", File: p115.DrivePlaybackFile{ID: "88"}}) == nil {
		t.Fatal("重启后未恢复排除集")
	}
	b, _ := json.Marshal(j)
	if bytes.Contains(b, []byte("UID=")) || bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("xyz12345")) {
		t.Fatal("泄露凭据")
	}
	ctx := context.Background()
	r.files["101"] = append(r.files["101"], p115.ShareFile{ID: "foreign"})
	// 同资源的后续任务仍在排队，模拟五秒复用窗口已过再进入终审。
	group, err := s.store.GetED2KRelayDir(ctx, j.TempDirGroupID)
	if err != nil {
		t.Fatal(err)
	}
	group.UpdatedAt = time.Now().Add(-6 * time.Second).UnixMilli()
	if err := s.cleanupSharedDir(ctx, &group); err != nil {
		t.Fatal(err)
	}
	j, err = s.Get(ctx, j.ID)
	if err != nil || j.Status != "completed" || j.CleanupState != "attention" || r.deleted != 0 {
		t.Fatal("误删其他文件或影响交付", err)
	}
	r.files["101"] = r.files["101"][:1]
	r.deleteErr = context.DeadlineExceeded
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "attention" || !s.Excluded("2", "88", "") {
		t.Fatal("删除未知时丢失排除", err)
	}
	s = restartRelay(t, s, r, &j)
	r.deleteErr = nil
	dir := r.dirs["101"]
	moved := dir
	moved.ParentCID = "900"
	r.dirs["101"] = moved
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "attention" || !s.Excluded("2", "88", "") || r.deleted != 1 {
		t.Fatal("移动目录被误判为已删除", err)
	}
	r.dirs["101"] = dir
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" || r.removed != 1 || r.deleted != 2 || s.Excluded("2", "88", "101") {
		t.Fatal("清理恢复错误", err, j)
	}
	relayUntil(t, s, &other, "completed")
	if len(r.sent) != 1 || other.Attempt.ExecutorKind != "instant" {
		t.Fatal("未复用已核验交付")
	}
}
