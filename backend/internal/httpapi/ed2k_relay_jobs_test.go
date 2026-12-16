package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestED2KRelayJobsAndCloudDownload(t *testing.T) {
	ctx := context.Background()
	r, accounts, primary := setupAccountsAPI(t, nil, nil)
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := &poolProtocolDrive{}
	m, err := service.NewMemberPlayback(ctx, db, accounts, nil, fake, fake, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := m.Pool.Settings()
	cfg.ED2KRelayMode = "pool_only"
	if err := m.ConfigurePool(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	coord := &service.CloudDownloadCoordinator{}
	cloud, drive := p115.NewCloudClient(), p115.NewShareClient()
	relay, err := service.NewED2KRelayService(ctx, db, m, &service.PlaybackCache{}, drive, cloud, coord)
	if err != nil {
		t.Fatal(err)
	}
	admin := r.Group("/api/admin")
	RegisterED2KRelay(admin, relay)
	settings := testCloudDownloadSettings(t, accounts)
	profile := testCloudDownloadTarget(t, settings, primary)
	client := &cloudSubmitAPIFake{}
	RegisterCloudDownload(admin, accounts, settings, &service.CloudDownloadService{Accounts: accounts, Client: client, Coordinator: coord, Relay: relay}, cloud, drive)
	call := func(path, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/admin/p115/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		got := w.Body.String()
		if w.Code != status {
			t.Fatal(w.Code, path, got)
		}
		for _, v := range []string{"ed2k://", "private", "Cookie", "rawUrl", "pickCode", "credentialScope", "hidden", "secret", "SEID="} {
			if strings.Contains(strings.ToLower(got), strings.ToLower(v)) {
				t.Fatal("响应泄露私有字段", v)
			}
		}
		return got
	}
	input := `"requestId":"request01","profileId":"` + profile.ID + `","accountId":"` + primary + `","targetCID":"99"`
	link := `"ed2k://|file|book.pdf|123|0123456789abcdef0123456789abcdef|/"`
	var response struct {
		Queued, Relayed bool
		RelayJobID      string
		Job             service.ED2KRelayJobView
	}
	if err := json.Unmarshal([]byte(call("cloud-download/tasks", "{"+input+","+`"url":`+link+"}", 202)), &response); err != nil || !response.Queued || !response.Relayed || response.Job.ID == "" || response.Job.ID != response.RelayJobID || response.Job.CreatedAt == 0 {
		t.Fatal(err, response)
	}
	batch := "{" + input + "," + `"urls":[` + link + "]}"
	a := call("cloud-download/tasks/batch", batch, 200)
	b := call("cloud-download/tasks/batch", batch, 200)
	if a != b || !strings.Contains(a, `"relayed":true`) || len(client.steps) > 0 {
		t.Fatal("批次重放或分流错误")
	}
	const jobs = "ed2k-relay/jobs"
	retry := jobs + "/" + response.Job.ID + "/retry"
	call(retry, "{}", 409)
	call(jobs+"/missing/retry", "{}", 404)
	call(jobs+"?status=broken", "", 400)
	call(jobs+"?limit=101", "", 400)
	if got := call(jobs+"?sourceModule=cloud_download&status=queued&limit=1&offset=0", "", 200); !strings.Contains(got, `"hasMore":true`) {
		t.Fatal(got)
	}
	j, err := relay.Get(ctx, response.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	j.Attempt.TempPickCode, j.DeliveredPickCode = "hidden", "secret"
	j.Status, j.Stage, j.Message = "attention", "primary_submit", "token=hidden"
	j.Attempt.ExecutorKind, j.Attempt.ExecutorUID = "primary", j.PrimaryUID
	if _, err := db.SaveED2KRelayJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	call(jobs+"?status=attention", "", 200)
	if got := call(retry, "{}", 200); !strings.Contains(got, `"stage":"primary_wait"`) {
		t.Fatal("不明写入未限定原任务核对", got)
	}
	j, _ = relay.Get(ctx, j.ID)
	j.Status, j.Stage, j.CleanupState = "completed", "completed", "attention"
	if _, err := db.SaveED2KRelayJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got := call(retry, "{}", 200); !strings.Contains(got, `"cleanupState":"pending"`) || !strings.Contains(got, `"status":"completed"`) {
		t.Fatal(got)
	}
	call(retry, "{}", 409)
}
