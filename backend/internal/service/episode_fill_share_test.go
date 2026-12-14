package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func fillShareFixture(t *testing.T, count int, handler http.HandlerFunc) (*EpisodeFillService, *resourceLibraryFake, *atomic.Int32, *shareLinkTransferFake) {
	t.Helper()
	s, _, library := fillFixture(t, count)
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/share/snap" || r.Header.Get("Cookie") == "" {
			t.Error("未固定账号或请求路径不正确")
			w.WriteHeader(400)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	client := p115.NewShareClient()
	client.WebURL, client.RequestInterval = upstream.URL, 0
	a := s.shares.accounts
	cfg := &ShareTransferSettings{PrimaryID: a.PrimaryID, ValidateAccount: a.ValidatePrimary, targets: []ShareTransferTarget{{ID: "target", AccountID: a.PrimaryID(), TargetCID: "9", TargetPath: "/目标", Name: "目标"}}}
	tr := &ShareLinkTransferService{Accounts: a, Settings: cfg}
	gen := &STRMGenerator{Root: s.shares.shares.Settings.root, Client: client}
	if err := s.EnableShare115(client, p115.NewCloudClient(), gen, nil, tr, "test-secret"); err != nil {
		t.Fatal(err)
	}
	fake := &shareLinkTransferFake{targetCID: "9"}
	tr.Client = fake
	return s, library, &hits, fake
}

func fillSnap(w http.ResponseWriter, episodes ...int) {
	var files []string
	for _, e := range episodes {
		files = append(files, fmt.Sprintf(`{"fid":"%d","n":"Show.S01E%02d.mkv","s":"2097152","sha":"%040x"}`, 100+e, e, e))
	}
	fmt.Fprintf(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"share_state":1,"count":%d,"list":[%s]}}`, len(files), strings.Join(files, ","))
}

func fillShareInputs(labels ...string) EpisodeFillInput {
	in := EpisodeFillInput{Source: fillSourceShare}
	for i, label := range labels {
		url := fmt.Sprintf("https://115cdn.com/s/code%d?password=abcd", i)
		in.ShareCandidates = append(in.ShareCandidates, EpisodeFillShareCandidate{ID: url, ShareURL: url, Title: "剧集 (2026) {tmdb-72505} " + label, Specs: []string{"1080p", "WEB-DL"}, PostedAt: "2026-12-14T18:00:00Z", Size: "1.18 GB"})
	}
	return in
}

func fillSharePlan(t *testing.T, s *EpisodeFillService, in EpisodeFillInput, probe bool) EpisodeFillPlan {
	t.Helper()
	var p EpisodeFillPlan
	var err error
	if probe {
		p, err = s.Probe(context.Background(), 72505, EpisodeFillProbeInput{EpisodeFillInput: in, MaxLinks: 99, MaxRequests: 99})
	} else {
		p, err = s.Plan(context.Background(), 72505, in)
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEpisodeFillShareMetadata(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 11, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, 11) })
	in := fillShareInputs("S01E10", "S01E01-E05", "全集", "未知")
	in.ShareCandidates[0].Episode = "S01E10"
	in.ShareCandidates[3].Title = "其他 {tmdb-42} S01E11"
	in.Scope.Episodes = []model.EpisodeKey{{Season: 1, Episode: 10}, {Season: 1, Episode: 11}}
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 0 || len(p.Episodes) != 1 || p.Episodes[0].Episode != 10 || p.Episodes[0].Evidence != "declared" || p.Episodes[0].ShareURL == "" || p.Summary.IgnoredCandidateCount != 2 || p.Summary.ProbePendingCount != 1 || !strings.Contains(p.ProbeCandidates[0].Title, "全集") {
		t.Fatal(p)
	}
	if s.plans[p.PlanID].picks[0].ShareURL != "" {
		t.Fatal("计划保留了原始分享地址")
	}
	p = fillSharePlan(t, s, in, true)
	if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || len(p.Episodes) != 2 || p.Episodes[1].Evidence != "snapshot" || p.ProbeCandidates == nil || len(p.ProbeCandidates) > 0 {
		t.Fatal(p)
	}
	p = fillSharePlan(t, s, in, true)
	if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 0 || len(p.Episodes) != 2 {
		t.Fatal(p)
	}
	_, err := s.Plan(context.Background(), 72505, EpisodeFillInput{Source: fillSourceShare, ShareCandidates: make([]EpisodeFillShareCandidate, 501)})
	assertFillError(t, err, "invalid_request")
}

func TestEpisodeFillShareProbeBudget(t *testing.T) {
	for _, dirs := range []bool{false, true} {
		s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) {
			if dirs && r.URL.Query().Get("cid") == "0" {
				fmt.Fprint(w, `{"state":true,"data":{"count":1,"list":[{"cid":"9","n":"第一季"}]}}`)
				return
			}
			fillSnap(w, 2)
		})
		p := fillSharePlan(t, s, fillShareInputs("全集", "全集", "全集", "全集"), true)
		want := 3
		if dirs {
			want = 6
		}
		if int(hits.Load()) != want || p.Summary.ProbeRequestsUsed != want || len(p.ProbeCandidates) != 1 {
			t.Fatal(p, hits.Load())
		}
	}
}

func TestEpisodeFillShareObserverAndCredentialScope(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 2, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, 1, 2) })
	ctx := context.Background()
	in := fillShareInputs("S01E01", "S01E02")
	in.ShareCandidates[1].ShareURL = in.ShareCandidates[0].ShareURL
	p := fillSharePlan(t, s, in, false)
	if len(p.Episodes) != 0 || len(p.ProbeCandidates) != 1 {
		t.Fatal(p)
	}
	a, err := s.shares.accounts.CloudDownloadPrimary("")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := p115.ParseShareURL(in.ShareCandidates[0].ShareURL)
	if _, err = s.share115.generator.Client.List(ctx, info, "0", 0, a.Cookie); err != nil {
		t.Fatal(err)
	}
	p = fillSharePlan(t, s, in, false)
	if len(p.Episodes) != 2 || len(p.Batches) != 1 || hits.Load() != 1 || p.Episodes[1].Evidence != "snapshot" {
		t.Fatal(p)
	}
	cookie := "UID=123_A; CID=updated"
	if err = s.shares.accounts.Update(a.ID, a.Revision, a.Name, &cookie); err != nil {
		t.Fatal(err)
	}
	for _, transfer := range []bool{true, false} {
		_, err = s.Apply(ctx, 72505, fillShareRequest(s, p, transfer))
		assertFillError(t, err, "config_changed")
	}
	if q := fillSharePlan(t, s, in, false); len(q.Episodes) != 0 || len(q.ProbeCandidates) != 1 || hits.Load() != 1 {
		t.Fatal(q)
	}
}

func TestEpisodeFillShareResumePagination(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 2, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("share_code") != "code1" {
			t.Error("探测了未指定的分享")
		}
		offset := r.URL.Query().Get("offset")
		e := 1
		if offset == "1" {
			e = 2
		} else if offset != "0" {
			t.Error("覆盖所有缺集后没有早停", offset)
		}
		fmt.Fprintf(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"count":3,"list":[{"fid":"%d","n":"Show.S01E%02d.mkv","s":"2097152","sha":"%040x"}]}}`, 100+e, e, e)
	})
	in := fillShareInputs("全集", "全集")
	probe := EpisodeFillProbeInput{EpisodeFillInput: in, ProbeIDs: []string{in.ShareCandidates[1].ID}, MaxRequests: 1}
	p, err := s.Probe(context.Background(), 72505, probe)
	if err != nil || p.Summary.ProbeRequestsUsed != 1 || len(p.Episodes) != 1 || len(p.ProbeCandidates) != 2 {
		t.Fatal(p, err)
	}
	probe.MaxRequests = 6
	p, err = s.Probe(context.Background(), 72505, probe)
	if err != nil || p.Summary.ProbeRequestsUsed != 1 || len(p.Episodes) != 2 || hits.Load() != 2 || len(p.ProbeCandidates) > 0 {
		t.Fatal(p, err)
	}
}

func TestEpisodeFillShareGrouping(t *testing.T) {
	var picks []EpisodeFillPick
	for n := 1; n <= 103; n++ {
		key := "a"
		if n == 2 || n == 4 {
			key = "b"
		}
		picks = append(picks, EpisodeFillPick{EpisodeKey: model.EpisodeKey{Season: 1, Episode: n}, shareKey: key})
	}
	parts := shareFillParts(picks, "dir", true, fillTransfer)
	if len(parts) != 3 || parts[0].Count != 100 || parts[1].Count != 2 || parts[2].Count != 1 || picks[100].Episode != 2 || picks[102].Episode != 103 {
		t.Fatal(parts)
	}
}

func TestEpisodeFillShareDeepProjection(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cid") == "0" {
			fmt.Fprint(w, `{"state":true,"data":{"count":1,"list":[{"cid":"2","n":"Season"}]}}`)
			return
		}
		fillSnap(w, 1, 2)
	})
	p := fillSharePlan(t, s, fillShareInputs("全集"), true)
	if len(p.Episodes) != 1 || p.Episodes[0].TransferSupported {
		t.Fatal(p)
	}
	job, err := s.Apply(context.Background(), 72505, fillShareRequest(s, p, false))
	if err != nil {
		t.Fatal(err)
	}
	job = runFillWorker(t, s, job.ID)
	if job.WrittenCount != 1 || job.Items[0].WrittenPath != "/strm/tv/Show.S01E01.strm" || hits.Load() != 2 {
		t.Fatal(job)
	}
}

func TestEpisodeFillShareProbeStop(t *testing.T) {
	for _, status := range []int{405, 429, 200, 201} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) {
				switch status {
				case 200:
					fmt.Fprint(w, `{"state":false,"error":"分享已取消"}`)
				case 201:
					fmt.Fprint(w, `{"state":false,"error":"分享正在审核中"}`)
				default:
					w.WriteHeader(status)
				}
			})
			in := fillShareInputs("全集", "全集")
			p := fillSharePlan(t, s, in, true)
			if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || p.ProbeNotice == "" {
				t.Fatal(p)
			}
			if status >= 400 && !strings.Contains(p.ProbeNotice, "限流") {
				t.Fatal(p.ProbeNotice)
			}
			if status == 201 && !strings.Contains(p.ProbeNotice, "审核") {
				t.Fatal(p.ProbeNotice)
			}
			q := fillSharePlan(t, s, in, false)
			want := 2
			if status == 200 {
				want = 1
			}
			if len(q.ProbeCandidates) != want || hits.Load() != 1 {
				t.Fatal(q)
			}
		})
	}
}

func TestEpisodeFillShareImmutableCache(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, 1) })
	f := s.share115
	a, err := f.accounts.CloudDownloadPrimary("")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := p115.ParseShareURL(fillShareInputs("").ShareCandidates[0].ShareURL)
	k := generationSnapshotPageKey{CID: "0"}
	key := fillCacheKey(a, info)
	var wg sync.WaitGroup
	var total atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			used, err := f.fetchPage(context.Background(), a, info, k)
			if err != nil {
				t.Error(err)
			}
			total.Add(int32(used))
		}()
	}
	wg.Wait()
	if hits.Load() != 1 || total.Load() != 1 || len(f.cache.get(key).view().leaves) != 1 {
		t.Fatal(hits.Load(), total.Load())
	}
	other := *info
	other.Password = "1234"
	if fillCacheKey(a, &other) == key {
		t.Fatal("提取码未隔离")
	}
	a.Cookie += "; SEID=other"
	if fillCacheKey(a, info) == key {
		t.Fatal("凭据未隔离")
	}
	page := &p115.SharePage{Count: 1, Files: []p115.ShareFile{{Name: "original"}}}
	f.cache.put(key, k, nil, p115.ErrShareExpired)
	f.cache.put(key, k, page, nil)
	if v := f.cache.get(key); !v.expired || len(v.pages) != 0 {
		t.Fatal(v)
	}
	for i := 0; i < 256; i++ {
		f.cache.put(fmt.Sprint(i), k, page, nil)
	}
	page.Files[0].Name = "changed"
	if len(f.cache.entries) != 256 || f.cache.get(key).expired || f.cache.get("0").pages[k].Files[0].Name != "original" {
		t.Fatal("未淘汰或引用了可变页")
	}
}

func fillShareRequest(s *EpisodeFillService, p EpisodeFillPlan, transfer bool) EpisodeFillSelection {
	req := EpisodeFillSelection{RequestID: "share-test-1", PlanID: p.PlanID}
	if transfer {
		req.Delivery = fillTransfer
		req.ShareTransferTarget = &CloudTargetSelection{ProfileID: "target", AccountID: s.shares.accounts.PrimaryID(), TargetCID: "9"}
	}
	return req
}

func TestEpisodeFillShareLeafProjection(t *testing.T) {
	ctx := context.Background()
	s, l, hits, _ := fillShareFixture(t, 12, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) })
	l.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 9}, {Type: "Episode", Season: 1, Episode: 11, EndEpisode: 12}}
	p := fillSharePlan(t, s, fillShareInputs("全集", "合集"), true)
	if hits.Load() != 1 || len(p.Episodes) != 1 || p.Episodes[0].Episode != 10 || !p.Episodes[0].TransferSupported || !p.Readiness.Ready {
		t.Fatal(p)
	}
	req := fillShareRequest(s, p, false)
	job, err := s.Apply(ctx, 72505, req)
	if err != nil {
		t.Fatal(err)
	}
	record, err := s.store.EpisodeFill(ctx, job.ID)
	if err != nil || strings.Contains(record.Dispatches[0].Links[0], "password=") || strings.Contains(job.Items[0].CandidateID, "abcd") {
		t.Fatal("任务未保护分享参数", err)
	}
	job = runFillWorker(t, s, job.ID)
	if job.Status != "written" || job.WrittenCount != 1 || job.Items[0].WrittenPath != "/strm/tv/Show.S01E10.strm" || hits.Load() != 1 {
		t.Fatal(job, hits.Load())
	}
	dir := filepath.Join(s.share115.generator.Root, "tv")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "Show.S01E10.strm" {
		t.Fatal(files, err)
	}
	if replay, err := s.Apply(ctx, 72505, req); err != nil || replay.ID != job.ID {
		t.Fatal(replay, err)
	}
	l.match.Items = append(l.match.Items, model.EmbyItem{Type: "Episode", Season: 1, Episode: 10})
	if confirmed, err := s.Get(ctx, job.ID); err != nil || confirmed.Status != "in_library" {
		t.Fatal(confirmed, err)
	}
}

func TestEpisodeFillShareDeclaredMustVerify(t *testing.T) {
	for _, episode := range []int{1, 2} {
		s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, episode) })
		p := fillSharePlan(t, s, fillShareInputs("S01E01"), false)
		req := fillShareRequest(s, p, false)
		job, err := s.Apply(context.Background(), 72505, req)
		if err != nil || hits.Load() != 0 {
			t.Fatal(p, err)
		}
		job = runFillWorker(t, s, job.ID)
		if hits.Load() != 1 || episode == 1 && job.Status != "written" || episode == 2 && (job.Status != "failed" || job.WrittenCount != 0) {
			t.Fatal(job)
		}
	}
}

func TestEpisodeFillShareConfigChange(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) { fillSnap(w, 1) })
	ctx := context.Background()
	in := fillShareInputs("S01E01")
	p := fillSharePlan(t, s, in, false)
	s.share115.transfers.Settings.targets[0].TargetCID = "10"
	_, err := s.Apply(ctx, 72505, fillShareRequest(s, p, true))
	assertFillError(t, err, "config_changed")
	s.shares.shares.Settings.value.ReshareEnabled = true
	_, err = s.Apply(ctx, 72505, fillShareRequest(s, p, false))
	assertFillError(t, err, "config_changed")
	p = fillSharePlan(t, s, in, false)
	if !p.Readiness.Ready || p.ShareMode != "reshare" {
		t.Fatal(p.Readiness)
	}
	if _, err = s.Apply(ctx, 72505, fillShareRequest(s, p, false)); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal(hits.Load())
	}
}

func TestEpisodeFillShareTransfer(t *testing.T) {
	for _, mode := range []string{"root", "deep", "uncertain", "expired", "rejected", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, l, hits, fake := fillShareFixture(t, 3, func(w http.ResponseWriter, r *http.Request) {
				if mode == "deep" && r.URL.Query().Get("cid") == "0" {
					fmt.Fprint(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"count":1,"list":[{"cid":"9","n":"第一季"}]}}`)
					return
				}
				fillSnap(w, 1, 2, 3)
			})
			in := fillShareInputs("全集")
			p := fillSharePlan(t, s, in, true)
			if len(p.Episodes) != 3 || !p.Episodes[0].TransferSupported {
				t.Fatal(p)
			}
			req := fillShareRequest(s, p, true)
			req.SelectedEpisodes = []model.EpisodeKey{{Season: 1, Episode: 1}, {Season: 1, Episode: 3}}
			job, err := s.Apply(ctx, 72505, req)
			if err != nil || len(job.Batches) != 1 {
				t.Fatal(job, err)
			}
			if mode == "uncertain" {
				fake.failBatch, fake.fail = 1, errors.New("network")
			}
			if mode == "rejected" {
				fake.failBatch, fake.fail = 1, p115.ErrReceiveRejected
			}
			if mode == "expired" {
				fake.failBatch, fake.fail = 1, p115.ErrShareExpired
			}
			if mode == "interrupted" {
				record, err := s.store.EpisodeFill(ctx, job.ID)
				if err != nil {
					t.Fatal(err)
				}
				record.Job.Batches[0].Status = "preparing"
				for n := range record.Job.Items {
					record.Job.Items[n].Status = "preparing"
				}
				if err = s.store.SaveEpisodeFill(ctx, record, job.CreatedAt); err != nil {
					t.Fatal(err)
				}
			}
			job = runFillWorker(t, s, job.ID)
			job = runFillWorker(t, s, job.ID)
			switch mode {
			case "deep":
				if len(fake.received) != 1 || !slices.Equal(fake.received[0], []string{"101", "103"}) || job.Status != "written" || hits.Load() != 2 {
					t.Fatal(job)
				}
				return
			case "interrupted":
				if len(fake.received) != 0 || job.Status != "attention" {
					t.Fatal(job)
				}
			default:
				if len(fake.received) != 1 || !slices.Equal(fake.received[0], []string{"101", "103"}) || hits.Load() != 1 {
					t.Fatal(job, fake.received)
				}
				if mode == "expired" {
					if job.Status != "failed" || len(fillSharePlan(t, s, in, false).Episodes) != 0 {
						t.Fatal(job)
					}
					return
				}
				if mode == "rejected" {
					if job.Status != "failed" || !strings.Contains(job.Batches[0].Message, "精准转存") {
						t.Fatal(job)
					}
					return
				}
				if mode == "uncertain" && job.Status != "attention" || mode == "root" && (job.Status != "written" || job.WrittenCount != 2) {
					t.Fatal(job)
				}
			}
			l.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 3}}
			if confirmed, err := s.Get(ctx, job.ID); err != nil || confirmed.Status != "in_library" {
				t.Fatal(confirmed, err)
			}
		})
	}
}
