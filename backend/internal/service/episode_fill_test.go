package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func fillFixture(t *testing.T, counts ...int) (*EpisodeFillService, *resourceMetadataFake, *resourceLibraryFake) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(context.Background(), filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	accounts, cfg := cloudWorkflowAccounts(t)
	settings := &AutomationStore{root: root, value: AutomationSettings{AccountID: cfg.AccountID, Generation: GenerateInput{OutputDir: "tv", BaseURL: "https://example.test", MinSizeMB: 1}}}
	shares := NewED2KShareService(store, accounts, nil, nil, nil, &ShareTasks{Settings: settings}, nil)
	shares.DownloadSettings = &CloudDownloadSettings{value: cloudDownloadDocument{CloudDownloadConfig: cfg}}
	meta := &resourceMetadataFake{detail: &tmdb.Detail{Item: tmdb.Item{ID: 72505, Kind: "tv", Title: "剧集"}}, schedules: make(map[int]*tmdb.Schedule)}
	for i, count := range counts {
		n := i + 1
		meta.detail.Seasons = append(meta.detail.Seasons, tmdb.SeasonSummary{Number: n, EpisodeCount: count})
		schedule := &tmdb.Schedule{Number: n}
		for e := 1; e <= count; e++ {
			schedule.Episodes = append(schedule.Episodes, tmdb.ScheduledEpisode{Number: e, Date: "2020-01-01"})
		}
		meta.schedules[n] = schedule
	}
	library := &resourceLibraryFake{match: model.EmbyMatch{State: "present"}}
	return NewEpisodeFillService(store, NewResourceMatchService(meta, library), shares), meta, library
}

func fillCandidate(hash int, name, group string) EpisodeFillCandidate {
	return EpisodeFillCandidate{ID: fmt.Sprintf("%032x:2097152", hash), URL: fmt.Sprintf("ed2k://|file|%s|2097152|%032x|/", name, hash), Version: group, VersionKey: group}
}
func fillPreview(t *testing.T, s *EpisodeFillService, c ...EpisodeFillCandidate) EpisodeFillPlan {
	t.Helper()
	p, e := s.Plan(context.Background(), 72505, EpisodeFillInput{Candidates: c})
	if e != nil {
		t.Fatal(e)
	}
	return p
}

func assertFillError(t *testing.T, err error, code string) {
	t.Helper()
	var e *EpisodeFillError
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("期望 %s，得到 %v", code, err)
	}
}

func TestEpisodeFillUndatedPlaceholder(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t)
	metadata, library := victoriaFixture(t)
	s.matcher = NewResourceMatchService(metadata, library)
	in := EpisodeFillInput{Candidates: []EpisodeFillCandidate{
		fillCandidate(1, "Victoria.S01E09.mkv", "web"),
		fillCandidate(2, "Victoria.S02E01.mkv", "web"),
	}}
	p, err := s.Plan(ctx, 302519, in)
	if err != nil || p.Summary.MissingTotal != 1 || len(p.Episodes) != 1 || p.Episodes[0].Season != 1 || p.Episodes[0].Episode != 9 {
		t.Fatal(p.Summary, err)
	}
	job, err := s.Apply(ctx, 302519, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "victoria-302519"})
	if err != nil || len(job.Items) != 1 || job.Items[0].EpisodeKey != p.Episodes[0].EpisodeKey {
		t.Fatal(job, err)
	}
}

type fillBrokenNumbering struct{ *resourceMetadataFake }

func (m fillBrokenNumbering) PinNumbering(ctx context.Context, id int) (context.Context, error) {
	return ctx, errors.New("https://private.example/?token=secret")
}

func TestEpisodeFillSnapshotMessages(t *testing.T) {
	s, metadata, library := fillFixture(t, 1)
	check := func(reason string) {
		t.Helper()
		_, err := s.Plan(context.Background(), 72505, EpisodeFillInput{})
		assertFillError(t, err, "invalid_request")
		if err.Error() != reason+"，请刷新后重试" {
			t.Fatalf("提示不符，期望 %s，实际 %v", reason, err)
		}
	}
	metadata.detail.CacheStale = true
	check("TMDB 影视详情未就绪")
	metadata.detail.CacheStale = false
	library.match.State = "unknown"
	check("Emby 入库索引未就绪")
	library.match.State = "present"
	metadata.schedules[1].Episodes = nil
	check("TMDB 第 1 季播出排期未就绪")
	metadata.detail.Seasons[0] = tmdb.SeasonSummary{Number: 1, Date: "2020-01-01"}
	check("TMDB 第 1 季分集数量无效")
	s.matcher.Metadata = fillBrokenNumbering{metadata}
	check("剧集缺集信息暂时不可用")
}

func TestEpisodeFillEmbyScopeChanged(t *testing.T) {
	s, metadata, _ := fillFixture(t, 1)
	f := newEmbyFixture(t)
	f.sync(t)
	s.matcher.Library = f.service
	metadata.onSchedule = func(int) {
		f.service.mu.Lock()
		defer f.service.mu.Unlock()
		f.service.config.LibraryIDs = []string{"other"}
	}
	_, err := s.Plan(context.Background(), 72505, EpisodeFillInput{})
	assertFillError(t, err, "invalid_request")
	if !strings.Contains(err.Error(), "Emby 媒体库范围已变化") {
		t.Fatal(err)
	}
}

func TestEpisodeFillStrategiesAndMissing(t *testing.T) {
	s, m, l := fillFixture(t, 7, 1)
	l.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 2}}
	m.schedules[1].Episodes[5].Date = "2099-01-01"
	m.schedules[1].Episodes[6].Date = ""
	m.detail.Seasons = append(m.detail.Seasons, tmdb.SeasonSummary{Number: 0})
	a := fillCandidate(1, "Show.S01E03.1080p.WEB-DL.mkv", "web")
	b := fillCandidate(2, "Show.S01E04.1080p.WEB-DL.mkv", "web")
	c := fillCandidate(3, "Show.S01E03.2160p.BluRay.REMUX.mkv", "remux")
	inputs := []EpisodeFillCandidate{c, b, a, a, fillCandidate(4, "Show.S01E01.mkv", "web")}
	p := fillPreview(t, s, inputs...)
	if p.Summary.MissingTotal != 4 || p.Summary.SelectedCount != 2 || p.Summary.UncoveredCount != 2 || p.Episodes[0].CandidateID != a.ID || p.Episodes[1].CandidateID != b.ID || p.Readiness.OutputDir != "/strm/tv" || !p.Readiness.Ready {
		t.Fatalf("默认计划错误：%+v", p)
	}
	slices.Reverse(inputs)
	q, err := s.Plan(context.Background(), 72505, EpisodeFillInput{Candidates: inputs, Strategy: "quality_first", Scope: EpisodeFillScope{Seasons: []int{1}}, SearchIncomplete: true})
	if err != nil || q.Summary.MissingTotal != 3 || len(q.Episodes) != 2 || q.Episodes[0].CandidateID != c.ID || q.Episodes[0].Score <= p.Episodes[0].Score || !q.SearchIncomplete {
		t.Fatalf("质量优先：%+v %v", q, err)
	}
	m.detail.Numbering = &tmdb.NumberingInfo{GroupID: "custom", Revision: 3}
	q = fillPreview(t, s, inputs...)
	if len(q.Episodes) != 0 || len(q.Skipped) == 0 || q.Skipped[0].Code != "unsupported_numbering" {
		t.Fatal(q)
	}
}

func TestEpisodeFillRejectsUntrustedFiles(t *testing.T) {
	s, _, _ := fillFixture(t, 4)
	first := fillCandidate(1, "Show.S01E01.mkv", "a")
	mismatch := first
	mismatch.URL = strings.Replace(mismatch.URL, "2097152", "2097153", 1)
	mismatch.ID = strings.Replace(mismatch.ID, "2097152", "2097153", 1)
	wrong := fillCandidate(2, "Show.S01E02.mkv", "a")
	n := float64(3)
	wrong.Episode = &n
	flagged := fillCandidate(3, "Show.S01E03.mkv", "a")
	flagged.Ambiguous = true
	p := fillPreview(t, s, first, mismatch, wrong, flagged, fillCandidate(4, "Show.S01E03-E04.mkv", "a"), fillCandidate(5, "01.mkv", "a"), fillCandidate(6, "Show.S01E04.txt", ""), EpisodeFillCandidate{URL: "bad"}, fillCandidate(7, "Show.S01E04.S01E03.mkv", ""), fillCandidate(8, "Show.S01E01.mkv", ""), fillCandidate(8, "Show.S01E02.mkv", ""))
	codes := map[string]int{}
	for _, v := range p.Skipped {
		codes[v.Code]++
	}
	if len(p.Episodes) > 0 || codes["ambiguous_episode"] != 2 || codes["size_conflict"] != 1 || codes["invalid_video"] != 1 || codes["invalid_link"] != 0 || p.Summary.IgnoredCandidateCount != 2 {
		t.Fatalf("不可信的候选未拦截：%+v", p)
	}
}

func TestEpisodeFillCollisionAndBatching(t *testing.T) {
	var keys []model.EpisodeKey
	pools := make(map[model.EpisodeKey][]EpisodeFillPick)
	for i := 1; i <= 3; i++ {
		k := model.EpisodeKey{Season: i, Episode: 1}
		keys = append(keys, k)
		pools[k] = []EpisodeFillPick{{EpisodeKey: k, CandidateID: fmt.Sprint(i), FileName: "Show.mkv", Score: 10}}
	}
	pools[keys[1]] = append(pools[keys[1]], EpisodeFillPick{EpisodeKey: keys[1], CandidateID: "alternate", FileName: "Other.mp4"})
	pools[keys[2]][0].FileName = "show.mp4"
	p := EpisodeFillPlan{Strategy: fillConsistent}
	p.rank(keys, pools)
	if len(p.Episodes) != 2 || p.Episodes[1].CandidateID != "alternate" || len(p.Skipped) != 1 || p.Skipped[0].Code != "duplicate_filename" {
		t.Fatal(p)
	}
	s, _, _ := fillFixture(t, 101, 1)
	var files []EpisodeFillCandidate
	for i := 101; i > 0; i-- {
		files = append(files, fillCandidate(i, fmt.Sprintf("Show.S01E%03d.mkv", i), "a"))
	}
	files = append(files, fillCandidate(102, "Show.S02E01.mkv", "a"))
	p = fillPreview(t, s, files...)
	if len(p.Batches) != 3 || p.Batches[0].Count != 100 || p.Batches[1].Count != 1 || p.Episodes[100].BatchIndex != 1 || p.Batches[2].Seasons[0] != 2 {
		t.Fatalf("分片错误：%+v", p.Batches)
	}
	if parts := splitEpisodeFill(p.Episodes, "direct", fillDirect); len(parts) != 1 || parts[0].Count != 102 {
		t.Fatal(parts)
	}
	if parts := splitEpisodeFill(p.Episodes, "cloud", fillCloud); len(parts) != 2 || parts[0].Count != 100 || parts[1].Count != 2 {
		t.Fatal(parts)
	}
	for i := range p.Episodes {
		p.Episodes[i].URL = strings.Repeat("&", 4000)
	}
	if parts := splitEpisodeFill(p.Episodes, "direct", fillDirect); parts[0].Count > 22 {
		t.Fatal(parts)
	}
	if parts := splitEpisodeFill(p.Episodes, p.Readiness.OutputDir, fillShare); parts[0].Count > 22 {
		t.Fatal("未按 JSON 转义后的字节数切片")
	}
}

func TestEpisodeFillCollisionReassignsEarlierPick(t *testing.T) {
	keys := []model.EpisodeKey{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}
	// 不同视频扩展名映射到相同的 STRM 主干，仍需替换首选。
	stem := strings.Repeat("a", 240)
	pools := fillPools{
		keys[0]: {
			{EpisodeKey: keys[0], CandidateID: "a", FileName: stem + ".mkv", Score: 100},
			{EpisodeKey: keys[0], CandidateID: "b", FileName: "Other.S01E01.mkv", Score: 50},
		},
		keys[1]: {{EpisodeKey: keys[1], CandidateID: "c", FileName: stem + ".mp4", Score: 100}},
	}
	p := EpisodeFillPlan{Strategy: fillConsistent}
	p.rank(keys, pools)
	if len(p.Episodes) != 2 || p.Episodes[0].CandidateID != "b" || p.Episodes[1].CandidateID != "c" || !strings.Contains(p.Episodes[0].Reason, "覆盖 2 集") {
		t.Fatalf("应替换前一集的同名首选：%+v", p)
	}
}

func TestEpisodeFillApplyReplayAndGuards(t *testing.T) {
	ctx := context.Background()
	s, _, _ := fillFixture(t, 2)
	a, b := fillCandidate(1, "Show.S01E01.mkv", "web"), fillCandidate(2, "Show.S01E02.mkv", "web")
	s.shares.DownloadSettings = nil
	p := fillPreview(t, s, a, b)
	if p.Readiness.Ready || p.Readiness.Issues[0].Code != "staging_required" {
		t.Fatal(p)
	}
	in := EpisodeFillSelection{PlanID: p.PlanID, RequestID: "test-apply-1"}
	_, err := s.Apply(ctx, 72505, in)
	assertFillError(t, err, "setup_not_ready")
	in.SelectedEpisodes = []model.EpisodeKey{}
	_, err = s.Apply(ctx, 72505, in)
	assertFillError(t, err, "empty_selection")
	in.SelectedEpisodes = []model.EpisodeKey{{Season: 1, Episode: 2}}
	job, err := s.Apply(ctx, 72505, in)
	if err != nil || job.Total != 1 || job.Items[0].TaskID == "" || job.Items[0].CandidateID != b.ID {
		t.Fatal(job, err)
	}
	newService := NewEpisodeFillService(s.store, s.matcher, s.shares)
	replay, err := newService.Apply(ctx, 72505, in)
	if err != nil || replay.ID != job.ID || replay.Batches[0].TaskID != job.Batches[0].TaskID {
		t.Fatal(replay, err)
	}
	other := in
	other.SelectedEpisodes = nil
	_, err = s.Apply(ctx, 72505, other)
	assertFillError(t, err, "request_conflict")
	other = in
	other.RequestID = "test-apply-2"
	_, err = s.Apply(ctx, 72505, other)
	assertFillError(t, err, "already_in_flight")
	p2 := fillPreview(t, s, a, b)
	if p2.Summary.InFlightCount != 1 || len(p2.Episodes) != 1 || !p2.Readiness.Ready {
		t.Fatal(p2)
	}
	record, err := s.store.EpisodeFill(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(record)
	if strings.Contains(string(raw), "CID=original") || !strings.HasPrefix(record.Dispatches[0].RequestID, "ef_") {
		t.Fatal("任务凭据或子请求号错误")
	}
	record.Job.Batches[0].TaskID = ""
	record.Job.Items[0].TaskID = ""
	recovered, err := newService.reconcile(ctx, record, true)
	if err != nil || recovered.Batches[0].TaskID != job.Batches[0].TaskID {
		t.Fatal(recovered, err)
	}
}

func TestEpisodeFillConcurrentClaims(t *testing.T) {
	s, _, _ := fillFixture(t, 1)
	p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", "web"))
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.Apply(context.Background(), 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: fmt.Sprintf("parallel-%d", i)})
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success++
		} else {
			assertFillError(t, err, "already_in_flight")
		}
	}
	if success != 1 {
		t.Fatalf("并发受理 %d 次", success)
	}
}

func TestEpisodeFillApplyChanges(t *testing.T) {
	for _, kind := range []string{"generation", "primary", "credentials", "staging", "numbering", "missing", "expired"} {
		t.Run(kind, func(t *testing.T) {
			s, m, l := fillFixture(t, 1)
			p := fillPreview(t, s, fillCandidate(1, "Show.S01E01.mkv", "web"))
			expected := "config_changed"
			switch kind {
			case "generation":
				s.shares.shares.Settings.value.Generation.OutputDir = "other"
			case "primary", "credentials":
				a, err := s.shares.accounts.Get(s.shares.accounts.PrimaryID())
				if err != nil {
					t.Fatal(err)
				}
				cookie := "UID=123_A; CID=new"
				if kind == "primary" {
					cookie = "UID=456_B; CID=new"
				}
				if err := s.shares.accounts.Update(a.ID, a.Revision, a.Name, &cookie); err != nil {
					t.Fatal(err)
				}
			case "staging":
				s.shares.DownloadSettings = nil
			case "numbering":
				m.detail.Numbering = &tmdb.NumberingInfo{Revision: 2}
				expected = "numbering_changed"
			case "missing":
				l.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1}}
				expected = "missing_changed"
			case "expired":
				r := s.plans[p.PlanID]
				r.expires = time.Now().Add(-time.Hour)
				s.plans[p.PlanID] = r
				expected = "plan_expired"
			}
			_, err := s.Apply(context.Background(), 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "apply-change"})
			assertFillError(t, err, expected)
		})
	}
}
