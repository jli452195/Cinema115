package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

type fillAPIReader struct{}

func (fillAPIReader) Details(context.Context, string, int) (*tmdb.Detail, error) {
	return &tmdb.Detail{Item: tmdb.Item{Kind: "tv", ID: 72505, Title: "测试剧集"}, Seasons: []tmdb.SeasonSummary{{Number: 1, EpisodeCount: 1}}}, nil
}
func (fillAPIReader) Schedule(context.Context, int, int) (*tmdb.Schedule, error) {
	return &tmdb.Schedule{Number: 1, Episodes: []tmdb.ScheduledEpisode{{Number: 1, Date: "2020-01-01"}}}, nil
}
func (fillAPIReader) Matches(context.Context, []model.EmbyMatch, bool) ([]model.EmbyMatch, error) {
	return []model.EmbyMatch{{State: "absent"}}, nil
}

func fillHTTPFixture(t *testing.T, client *p115.ShareClient) (*service.EpisodeFillService, *service.AutomationStore, *gin.Engine) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(context.Background(), filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	accounts, _ := proxyTestAccounts(t)
	settings, err := service.NewAutomationStore(filepath.Join(root, "settings.json"), root, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	settings.PrimaryID = accounts.PrimaryID
	settings.ValidateAccount = func(string) error { return nil }
	cfg := settings.ShareValue()
	cfg.Generation.OutputDir = "tv"
	if err := settings.SaveShare(cfg); err != nil {
		t.Fatal(err)
	}
	tasks := &service.ShareTasks{Settings: settings, Store: store}
	shares := service.NewED2KShareService(store, accounts, nil, nil, nil, tasks, nil)
	matcher := service.NewResourceMatchService(fillAPIReader{}, fillAPIReader{})
	r := gin.New()
	admin := r.Group("/api/admin")
	RegisterResourceMatch(admin, matcher)
	fill := service.NewEpisodeFillService(store, matcher, shares)
	if err := fill.EnableShare115(client, p115.NewCloudClient(), &service.STRMGenerator{Root: root}, nil, nil, "test-secret"); err != nil {
		t.Fatal(err)
	}
	RegisterEpisodeFill(admin, fill)
	RegisterShareTasks(admin, store, tasks)
	return fill, settings, r
}

func TestEpisodeFillShareHistoryHTTP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":true,"data":{"userinfo":{"user_id":"321"},"count":1,"list":[{"fid":"1001","n":"Show.S01E01.mkv","s":"2097152000","sha":"1111111111111111111111111111111111111111"}]}}`))
	}))
	defer upstream.Close()
	client := p115.NewShareClient()
	client.WebURL = upstream.URL
	fill, settings, r := fillHTTPFixture(t, client)
	cfg := settings.ShareValue()
	cfg.ReshareEnabled = false
	cfg.Generation.Mode = "direct"
	if err := settings.SaveShare(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); fill.Run(ctx) }()
	defer func() { cancel(); <-done }()
	const url = "https://115cdn.com/s/abc?password=1234"
	p, err := fill.Plan(ctx, 72505, service.EpisodeFillInput{Source: "share115", ShareCandidates: []service.EpisodeFillShareCandidate{{Title: "测试剧集 {tmdb-72505} S01E01", ShareURL: url}}})
	if err != nil {
		t.Fatal(err)
	}
	j, err := fill.Apply(ctx, 72505, service.EpisodeFillSelection{RequestID: "http-history", PlanID: p.PlanID})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/p115/share/tasks?mode=direct&search=abc", nil))
		var response struct {
			Entries []model.ShareTask `json:"entries"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || strings.Contains(w.Body.String(), "fillLink") || strings.Contains(w.Body.String(), "SEID=private") {
			t.Fatal("生成历史返回异常")
		}
		if len(response.Entries) == 0 {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		task := response.Entries[0]
		if len(response.Entries) != 1 || task.ID != j.ID+"_0" || task.Source != "剧集补集" || task.Status != "success" || task.CanRetry || task.ShareURL != url || task.Written != 1 {
			t.Fatal(task.Status, task.Source, task.Written, task.Error)
		}
		return
	}
	t.Fatal("后台工作器未及时写入分享历史")
}

func TestEpisodeFillHTTPContract(t *testing.T) {
	_, settings, r := fillHTTPFixture(t, p115.NewShareClient())
	cfg := settings.ShareValue()
	call := func(method, url, body string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/admin/"+url, strings.NewReader(body)))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "SEID=private") {
			t.Fatalf("响应异常 %d %s", w.Code, w.Body.String())
		}
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response
	}
	const route = "library/tv/72505/episode-fill/"
	const share = `{"source":"share115","autoProbe":true,"shareCandidates":[{"id":"https://115cdn.com/s/abc?password=1234","shareUrl":"https://115cdn.com/s/abc?password=1234","title":"测试剧集 {tmdb-72505}","episode":"S01E01","specs":["1080p"],"size":"1 GB","channelTitle":"测试","versions":[],"postedAt":"2026-01-01T01:00:00Z"}]}`
	for _, op := range []string{"plan", "probe"} {
		body := share
		if op == "probe" {
			body = strings.TrimSuffix(share, "}") + `,"maxLinks":3,"maxRequests":6,"probeIds":["unused"]}`
		}
		p := call("POST", route+op, body, 200)["plan"].(map[string]any)
		pick := p["episodes"].([]any)[0].(map[string]any)
		if p["probeCandidates"] == nil || p["probeNotice"] != "" || pick["evidence"] != "declared" || pick["shareUrl"] == "" || pick["transferSupported"] == nil || p["summary"].(map[string]any)["probeRequestsUsed"] != float64(0) {
			t.Fatal(p)
		}
		call("POST", route+"apply", `{"planId":"`+p["planId"].(string)+`","requestId":"try-transfer","delivery":"share_transfer","shareTransferTarget":{"profileId":"target","accountId":"a","targetCID":"9"}}`, 422)
	}
	call("POST", route+"probe", `{"source":"ed2k"}`, 400)
	call("POST", route+"probe", `{"source":"share115","maxRequests":-1}`, 400)
	call("POST", route+"probe", `{"source":"share115","bypass":true}`, 400)
	const payload = `{"candidates":[{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:1099511627","url":"ed2k://|file|Show.S01E01.mkv|1099511627|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/","season":1,"episode":1,"version":"A","versionKey":"A","ambiguousEpisode":false}]}`
	preview := func() string {
		plan := call("POST", route+"plan", payload, 200)["plan"].(map[string]any)
		if len(plan["episodes"].([]any)) != 1 || plan["skipped"] == nil || plan["uncovered"] == nil || plan["probeCandidates"] == nil || plan["strategy"] != "season_consistency" {
			t.Fatal(plan)
		}
		if plan["summary"].(map[string]any)["ignoredCandidateCount"] != float64(0) || !strings.HasPrefix(plan["episodes"].([]any)[0].(map[string]any)["url"].(string), "ed2k://|file|") {
			t.Fatal(plan)
		}
		return plan["planId"].(string)
	}
	request := func(id, key string) string { return `{"planId":"` + id + `","requestId":"` + key + `"}` }
	one, two := preview(), preview()
	prefix := strings.TrimSuffix(request(one, "delivery-test"), "}")
	call("POST", route+"apply", prefix+`,"delivery":"unknown"}`, 400)
	call("POST", route+"apply", prefix+`,"delivery":"ed2k_strm","ed2kStrmTargetId":"missing"}`, 422)
	call("POST", route+"apply", prefix+`,"delivery":"cloud_download","cloudDownloadTarget":{"accountId":"a","profileId":"p","targetCID":"9"}}`, 422)
	call("POST", route+"apply", prefix+`,"delivery":"share_strm","selectedEpisodes":[]}`, 422)
	for _, selection := range []string{"null", `[{"season":1,"episode":1,"extra":0}]`} {
		body := strings.TrimSuffix(request(one, "bad-selection"), "}") + `,"selectedEpisodes":` + selection + "}"
		if data := call("POST", route+"apply", body, 400); data["code"] != "invalid_request" {
			t.Fatal(data)
		}
	}
	if data := call("POST", route+"apply", request("expired", "expired-1"), 409); data["code"] != "plan_expired" {
		t.Fatal(data)
	}
	if data := call("POST", route+"plan", `{"source":"other"}`, 400); data["code"] != "invalid_request" {
		t.Fatal(data)
	}
	cfg.Generation.OutputDir = "changed"
	if err := settings.SaveShare(cfg); err != nil {
		t.Fatal(err)
	}
	if data := call("POST", route+"apply", request(one, "changed-1"), 409); data["code"] != "config_changed" {
		t.Fatal(data)
	}
	cfg.Generation.OutputDir = "tv"
	if err := settings.SaveShare(cfg); err != nil {
		t.Fatal(err)
	}
	body := request(one, "request-1")
	job := call("POST", route+"apply", body, 202)["job"].(map[string]any)
	if job["delivery"] != "share_strm" {
		t.Fatal(job)
	}
	id := job["id"].(string)
	if data := call("POST", route+"apply", body, 202); data["job"].(map[string]any)["id"] != id {
		t.Fatal(data)
	}
	if data := call("POST", route+"apply", request(two, "request-2"), 409); data["code"] != "already_in_flight" {
		t.Fatal(data)
	}
	if data := call("POST", route+"apply", request(two, "request-1"), 409); data["code"] != "request_conflict" {
		t.Fatal(data)
	}
	if data := call("GET", "episode-fill/jobs/"+id, "", 200); data["job"].(map[string]any)["total"] != float64(1) {
		t.Fatal(data)
	}
	if data := call("GET", route+"jobs?limit=5", "", 200); len(data["jobs"].([]any)) != 1 {
		t.Fatal(data)
	}
	call("GET", "episode-fill/jobs/unknown", "", 404)
}
