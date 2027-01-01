package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type fillPublishFake struct {
	t                                 *testing.T
	sources, drive, published         map[string][]p115.ShareFile
	dirs                              map[string]p115.DriveDirectory
	own, fault                        string
	cooldown                          time.Time
	received                          [][]string
	targets, codes, sent              []string
	sends, configs, verifies, deletes int
}

func fillVideo(season, episode int) p115.ShareFile {
	id := season*10000 + episode
	return p115.ShareFile{ID: strconv.Itoa(id), Name: fmt.Sprintf("Show.S%02dE%03d.mkv", season, episode), Size: 2 << 20, SHA1: fmt.Sprintf("%040x", id)}
}

func fillPublishSetup(t *testing.T, counts ...int) (*EpisodeFillService, *resourceLibraryFake, *fillPublishFake) {
	t.Helper()
	s, _, lib := fillFixture(t, counts...)
	cfg := s.shares.shares.Settings
	cfg.value.ReshareEnabled = true
	cfg.value.FixedSharePassword = "q9Wz"
	client := p115.NewShareClient()
	if err := s.EnableShare115(client, p115.NewCloudClient(), &STRMGenerator{Root: cfg.root, Client: client}, nil, &ShareLinkTransferService{}, "test-secret"); err != nil {
		t.Fatal(err)
	}
	fake := &fillPublishFake{t: t, sources: map[string][]p115.ShareFile{}, drive: map[string][]p115.ShareFile{}, published: map[string][]p115.ShareFile{}, dirs: map[string]p115.DriveDirectory{}}
	s.share115.client = fake
	return s, lib, fake
}

func (f *fillPublishFake) ReceiveCooldown(string) time.Time { return f.cooldown }

func (f *fillPublishFake) List(_ context.Context, info *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	files := f.sources[info.Code]
	owner := "321"
	if info.Code == f.own {
		owner = "123"
	}
	if info.Code == "owncode" {
		files = f.published[cid]
		owner = "123"
		if f.fault == "foreign" {
			owner = "987"
		}
	}
	if f.fault == "throttled" && info.Code == "code1" {
		return nil, &p115.HTTPError{Status: 429}
	}
	if p115.CookieUserID(cookie) != "123" || len(files) == 0 || offset >= len(files) {
		f.t.Fatalf("无效的目录读取 %s/%s@%d", info.Code, cid, offset)
	}
	return &p115.SharePage{OwnerID: owner, Count: len(files), Offset: offset, Files: slices.Clone(files[offset:min(offset+100, len(files))])}, nil
}

func (f *fillPublishFake) CreateDirectory(_ context.Context, parent, name, cookie string) (string, error) {
	if len(f.dirs) == 0 && (parent != "0" || !strings.HasPrefix(name, "Cinema115-补集-")) || len(f.dirs) > 0 && parent != "201" {
		f.t.Fatal(parent, name)
	}
	id := strconv.Itoa(len(f.dirs) + 201)
	f.dirs[id] = p115.DriveDirectory{CID: id, ParentCID: parent, Name: name}
	f.drive[parent] = append(f.drive[parent], p115.ShareFile{Directory: true, ID: id, Name: name})
	return id, nil
}

func (f *fillPublishFake) ReadDirectoryFiles(_ context.Context, cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
	files := slices.Clone(f.drive[cid])
	if len(files) > 0 {
		switch f.fault {
		case "extra":
			files = append(files, fillVideo(1, 999))
		case "missing":
			files = files[1:]
		case "replaced":
			if f.sends > 0 {
				files[0].ID = "7777"
			}
		case "sha":
			files[0].SHA1 = strings.Repeat("f", 40)
		}
	}
	return f.dirs[cid], files, nil
}

func (f *fillPublishFake) ReceiveShare(_ context.Context, info *p115.ShareInfo, ids []string, cid, cookie string) error {
	if f.dirs[cid].Name == "S01" && len(f.dirs) > 2 {
		f.t.Fatal("第一季尚未接收完就创建了后续季目录")
	}
	if len(ids) > 100 || info.Code == f.own || f.dirs[cid].CID == "" || info.Password != "abcd" {
		f.t.Fatal("接收范围错误")
	}
	f.received = append(f.received, slices.Clone(ids))
	f.codes = append(f.codes, info.Code)
	f.targets = append(f.targets, cid)
	for _, id := range ids {
		files := f.sources[info.Code]
		i := slices.IndexFunc(files, func(v p115.ShareFile) bool { return v.ID == id })
		if i < 0 || files[i].Directory {
			f.t.Fatal("收到未选中的文件或整目录", id)
		}
		v := files[i]
		v.ID = "4" + id
		f.drive[cid] = append(f.drive[cid], v)
	}
	return nil
}

type coolingFillClient struct{ *fillPublishFake }

func (coolingFillClient) ReceiveCooldown(string) time.Time { return time.Now().Add(time.Hour) }

func TestEpisodeFillReceiveCooldown(t *testing.T) {
	s, _, f := fillPublishSetup(t, 1)
	s.share115.client = coolingFillClient{f}
	f.sources["code0"] = []p115.ShareFile{fillVideo(1, 1)}
	j := applyPublish(t, s, fillSharePlan(t, s, fillShareInputs("S01E01"), false))
	if len(f.dirs) != 0 || len(f.received) != 0 || !strings.Contains(j.Batches[0].Message, "拒绝精准接收") {
		t.Fatal(j.Batches, f.dirs, f.received)
	}
}

func (f *fillPublishFake) SendShare(_ context.Context, ids []string, cookie string) (*p115.ShareInfo, error) {
	f.sends++
	f.sent = slices.Clone(ids)
	if f.fault == "lost" {
		return nil, errors.New("断连")
	}
	var publish func(string, string)
	publish = func(cid, target string) {
		for _, v := range f.drive[cid] {
			if target == "0" && !slices.Contains(ids, v.ID) {
				f.t.Fatal("未发布准确的落盘条目", v.ID)
			}
			if v.Directory {
				publish(v.ID, "8"+v.ID)
			}
			v.ID = "8" + v.ID
			f.published[target] = append(f.published[target], v)
		}
		slices.Reverse(f.published[target])
	}
	publish("201", "0")
	return &p115.ShareInfo{Code: "owncode"}, nil
}

func (f *fillPublishFake) ConfigureShare(_ context.Context, info *p115.ShareInfo, password, cookie string) error {
	f.configs++
	if password != "q9Wz" || info.Code != "owncode" {
		f.t.Fatal("分享设置不符")
	}
	if f.fault == "config" {
		return errors.New("回读失败")
	}
	return nil
}
func (f *fillPublishFake) VerifyShareConfiguration(_ context.Context, info *p115.ShareInfo, password, cookie string) error {
	f.verifies++
	return nil
}
func (f *fillPublishFake) DeleteDirectory(_ context.Context, cid, cookie string) error {
	f.deletes++
	if cid != "201" {
		f.t.Fatal("回收目录错误")
	}
	if f.fault == "cleanup" {
		return errors.New("回收失败")
	}
	return nil
}

func applyPublish(t *testing.T, s *EpisodeFillService, p EpisodeFillPlan) model.EpisodeFillJob {
	t.Helper()
	if !p.Readiness.Ready || p.ShareMode != "reshare" {
		t.Fatal(p.Readiness, p.ShareMode)
	}
	j, err := s.Apply(context.Background(), 72505, fillShareRequest(s, p, false))
	if err != nil {
		t.Fatal(err)
	}
	return runFillWorker(t, s, j.ID)
}

func TestEpisodeFillShareAggregate(t *testing.T) {
	for _, mix := range []string{"external", "declared-own", "cached-own"} {
		t.Run(mix, func(t *testing.T) {
			s, lib, f := fillPublishSetup(t, 3)
			if mix != "external" {
				f.own = "code1"
			}
			in := fillShareInputs("S01E01", "S01E02", "S01E03")
			for n, c := range in.ShareCandidates {
				f.sources[fmt.Sprint("code", n)] = []p115.ShareFile{fillVideo(1, n+1), fillVideo(1, 9)}
				if mix == "cached-own" {
					a, _ := s.shares.accounts.CloudDownloadPrimary("")
					info, _ := p115.ParseShareURL(c.ShareURL)
					if _, err := s.share115.fetchPage(context.Background(), a, info, generationSnapshotPageKey{CID: "0"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			p := fillSharePlan(t, s, in, false)
			want := 3
			if f.own != "" {
				want--
			}
			batches := 1
			if mix == "cached-own" {
				batches = 2
				if p.Episodes[1].Ownership != "own" || p.Episodes[0].Ownership != "external" {
					t.Fatal(p.Episodes)
				}
			}
			if len(p.Batches) != batches || p.Summary.SourceShareCount != 3 {
				t.Fatal(p.Summary, p.Batches)
			}
			j := applyPublish(t, s, p)
			for i := 1; i < batches; i++ {
				j = runFillWorker(t, s, j.ID)
			}
			if j.Status != "written" || j.WrittenCount != 3 || f.sends != 1 || f.configs != 1 || f.deletes != 1 || len(f.sent) != want || len(f.received) != want {
				t.Fatal(j, f.received, f.sent)
			}
			for n, group := range f.received {
				if f.targets[n] != "201" || len(group) != 1 || group[0] == "10009" {
					t.Fatal(f.targets, f.received)
				}
			}
			for _, it := range j.Items {
				v := fillVideo(1, it.Episode)
				data, err := os.ReadFile(filepath.Join(s.share115.generator.Root, "tv", filepath.Base(it.WrittenPath)))
				code, id := "owncode", "84"+v.ID
				if it.Episode == 2 && f.own != "" {
					code, id = f.own, v.ID
				}
				if err != nil || !strings.Contains(string(data), code) || !strings.Contains(string(data), id) {
					t.Fatal(it, string(data), err)
				}
			}
			ctx := context.Background()
			r, err := s.store.EpisodeFill(ctx, j.ID)
			raw, _ := json.Marshal(r)
			if err != nil || strings.Contains(string(raw), "password=") || strings.Contains(string(raw), "q9Wz") || strings.Contains(string(raw), "UID=123") {
				t.Fatal("任务中含有明文凭据", err)
			}
			if replay, err := s.Apply(ctx, 72505, fillShareRequest(s, p, false)); err != nil || replay.ID != j.ID || f.sends != 1 {
				t.Fatal(replay, err)
			}
			lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 3}}
			if j, err = s.Get(ctx, j.ID); err != nil || j.Status != "in_library" || j.InLibraryCount != 3 {
				t.Fatal(j, err)
			}
		})
	}
}

func TestEpisodeFillShareLongSeries(t *testing.T) {
	for _, counts := range [][]int{{120}, {501, 500}} {
		t.Run(fmt.Sprint(counts), func(t *testing.T) {
			s, _, f := fillPublishSetup(t, counts...)
			for i, count := range counts {
				for n := 1; n <= count; n++ {
					f.sources["code0"] = append(f.sources["code0"], fillVideo(i+1, n))
				}
			}
			total := len(f.sources["code0"])
			in := fillShareInputs("全集")
			a, _ := s.shares.accounts.CloudDownloadPrimary("")
			info, _ := p115.ParseShareURL(in.ShareCandidates[0].ShareURL)
			for offset := 0; offset < total; offset += 100 {
				if _, err := s.share115.fetchPage(context.Background(), a, info, generationSnapshotPageKey{CID: "0", Offset: offset}); err != nil {
					t.Fatal(err)
				}
			}
			p := fillSharePlan(t, s, in, false)
			if len(p.Batches) != 1 || len(p.Episodes) != total {
				t.Fatal(p.Summary)
			}
			j := applyPublish(t, s, p)
			if j.Status != "written" || j.WrittenCount != total || f.sends != 1 || f.deletes != 1 {
				t.Fatal(j.Status, j.Message, j.Batches, j.WrittenCount, len(f.received))
			}
			if total == 120 {
				if len(f.sent) != 120 || !slices.Equal(f.targets, []string{"201", "201"}) || len(f.received[0]) != 100 || len(f.received[1]) != 20 {
					t.Fatal(f.sent, f.targets)
				}
			} else if !slices.Equal(f.sent, []string{"202", "203"}) || len(f.received) != 11 || f.dirs["202"].Name != "S01" || f.dirs["203"].Name != "S02" {
				t.Fatal(f.sent, f.targets, f.dirs)
			}
		})
	}
}

func TestEpisodeFillSharePublicationSafety(t *testing.T) {
	for _, fault := range []string{"extra", "missing", "sha", "lost", "replaced", "cleanup", "config", "foreign"} {
		t.Run(fault, func(t *testing.T) {
			s, _, f := fillPublishSetup(t, 1)
			f.fault = fault
			f.sources["code0"] = []p115.ShareFile{fillVideo(1, 1)}
			j := applyPublish(t, s, fillSharePlan(t, s, fillShareInputs("S01E01"), false))
			ctx := context.Background()
			r, err := s.store.EpisodeFill(ctx, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			state, err := s.share115.readPublication(r.Dispatches[0])
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "foreign":
				if j.Status != "attention" || j.WrittenCount != 0 || f.deletes != 0 || f.sends != 1 {
					t.Fatal(j)
				}
			case "lost", "config":
				if fault == "config" && (state.Intent != "分享设置" || state.RetryAt.IsZero() || j.Stage != "publishing") {
					t.Fatal(j)
				}
				if !state.Publish.Attempted || fault == "lost" && state.Publish.Code != "" {
					t.Fatal("分享创建意图未保存")
				}
				state.RetryAt = time.Time{}
				raw, _ := json.Marshal(state)
				r.Dispatches[0].Publication, err = s.share115.seal(string(raw), "publish/"+r.Dispatches[0].RequestID)
				if err != nil {
					t.Fatal(err)
				}
				if fault == "lost" {
					// 模拟创建请求已经发出，进程在写回终态前退出。
					r.Job.Batches[0].Status = "publishing"
					r.Job.Items[0].Status = "preparing"
				}
				if err = s.store.SaveEpisodeFill(ctx, r, time.Now()); err != nil {
					t.Fatal(err)
				}
				j = runFillWorker(t, s, j.ID)
				if f.sends != 1 || fault == "lost" && (j.Status != "attention" || f.deletes > 0) || fault == "config" && (j.Status != "written" || f.configs != 1 || f.verifies != 1) {
					t.Fatal(j, f.sends, f.configs, f.verifies)
				}
			case "cleanup", "replaced":
				j = runFillWorker(t, s, j.ID)
				if j.Status != "written" || j.CleanupWarning == "" || fault == "replaced" && f.deletes != 0 || fault == "cleanup" && f.deletes != 1 {
					t.Fatal(j, f.deletes)
				}
			default:
				if f.sends != 0 || f.deletes != 0 || j.WrittenCount != 0 || j.Status != "attention" && j.Stage != "publishing" {
					t.Fatal(j, f.sends, f.deletes)
				}
			}
		})
	}
}

func TestEpisodeFillShareResumeSources(t *testing.T) {
	s, _, f := fillPublishSetup(t, 2)
	f.fault = "throttled"
	f.sources["code0"] = []p115.ShareFile{fillVideo(1, 1)}
	f.sources["code1"] = []p115.ShareFile{fillVideo(1, 2)}
	j := applyPublish(t, s, fillSharePlan(t, s, fillShareInputs("S01E01", "S01E02"), false))
	ctx := context.Background()
	r, err := s.store.EpisodeFill(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.share115.readPublication(r.Dispatches[0])
	if err != nil || len(state.Members) != 1 || state.RetryAt.IsZero() || len(f.dirs) > 0 {
		t.Fatal(j, err)
	}
	f.fault = ""
	state.RetryAt = time.Time{}
	raw, _ := json.Marshal(state)
	r.Dispatches[0].Publication, err = s.share115.seal(string(raw), "publish/"+r.Dispatches[0].RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.store.SaveEpisodeFill(ctx, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "written" || f.sends != 1 || !slices.Equal(f.codes, []string{"code0", "code1"}) {
		t.Fatal(j, f.codes)
	}
}

func TestEpisodeFillShareProbeForConsolidation(t *testing.T) {
	var labels []string
	var numbers []int
	for n := 1; n <= 36; n++ {
		labels = append(labels, fmt.Sprintf("S01E%02d", n))
		numbers = append(numbers, n)
	}
	s, _, hits, _ := fillShareFixture(t, 36, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("share_code") != "code36" {
			t.Error("错误探测单集")
		}
		fillSnap(w, numbers...)
	})
	in := fillShareInputs(append(labels, "第1季 已完结 4K HDR10 AAC 194.59 GB")...)
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 0 || p.Summary.SourceShareCount != 36 || len(p.ProbeCandidates) != 1 || p.ProbeRecommendation == "" {
		t.Fatal(p.Summary, p.ProbeRecommendation)
	}
	p = fillSharePlan(t, s, in, true)
	if hits.Load() != 1 || p.Summary.SourceShareCount != 1 || len(p.Episodes) != 36 || len(p.ProbeCandidates) != 0 || p.ProbeRecommendation != "" {
		t.Fatal(p.Summary, p.ProbeRecommendation, hits.Load())
	}
}

func TestEpisodeFillShareCooldownDoesNotAbortReceivedResume(t *testing.T) {
	s, _, f := fillPublishSetup(t, 1)
	f.sources["code0"] = []p115.ShareFile{fillVideo(1, 1)}
	f.fault = "missing"
	j := applyPublish(t, s, fillSharePlan(t, s, fillShareInputs("S01E01"), false))
	if j.Status != "running" || len(f.received) != 1 {
		t.Fatal(j, f.received)
	}
	// 所有分组已接收完毕，等待落盘期间主账号进入冷却，恢复核验不应被误杀。
	f.fault = ""
	f.cooldown = time.Now().Add(time.Hour)
	ctx := context.Background()
	r, err := s.store.EpisodeFill(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.share115.readPublication(r.Dispatches[0])
	if err != nil {
		t.Fatal(err)
	}
	state.RetryAt = time.Time{}
	raw, _ := json.Marshal(state)
	r.Dispatches[0].Publication, err = s.share115.seal(string(raw), "publish/"+r.Dispatches[0].RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.store.SaveEpisodeFill(ctx, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	j = runFillWorker(t, s, j.ID)
	if j.Status != "written" || f.sends != 1 || f.deletes != 1 {
		t.Fatal(j, f.sends, f.deletes)
	}
}
