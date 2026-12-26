package httpapi

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestED2KAdminCleanupContracts(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := gin.New()
	admin := r.Group("/api/admin")
	accounts, _ := proxyTestAccounts(t)
	fake := &poolProtocolDrive{}
	m, err := service.NewMemberPlayback(ctx, db, accounts, nil, fake, fake, nil)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := service.NewED2KRelayService(ctx, db, m, &service.PlaybackCache{}, p115.NewShareClient(), p115.NewCloudClient(), &service.CloudDownloadCoordinator{})
	if err != nil {
		t.Fatal(err)
	}
	share := service.NewED2KShareService(db, accounts, nil, nil, nil, nil, nil)
	share.Relay = relay
	RegisterED2KShare(admin, share)
	RegisterED2KRelay(admin, relay)
	RegisterEpisodeFill(admin, service.NewEpisodeFillService(db, nil, share))
	call := func(method, path string, want int, part string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/admin/"+path, nil))
		if w.Code != want || !strings.Contains(w.Body.String(), part) || want == 204 && w.Body.Len() != 0 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	const sharePath = "p115/ed2k-share/tasks/"
	for _, status := range []string{"queued", "preparing", "publishing", "completed", "attention", "failed"} {
		now := time.Now()
		b := model.ED2KShareBatch{ID: status, RequestID: status, Fingerprint: "f", AccountID: "a", AccountRevision: 1, UID: "1", Status: status, CreatedAt: now, UpdatedAt: now, Items: []model.ED2KShareItem{{ID: "test"}}}
		if _, _, err := db.CreateED2KShareBatch(ctx, b); err != nil {
			t.Fatal(err)
		}
		path := sharePath + status
		call("DELETE", path+"?revision=2", 409, `"code":"task_conflict"`)
		switch status {
		case "completed", "attention", "failed":
			call("GET", path, 200, `"canDelete":true`)
			call("DELETE", path+"?revision=1", 204, "")
			call("DELETE", path, 404, "")
		default:
			call("GET", path, 200, `"canDelete":false`)
			call("DELETE", path, 409, "任务正在执行中，请等待当前步骤结束后再删除")
		}
	}
	const path = "p115/ed2k-relay/jobs/r"
	j, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: "r", RequestKey: "request", ResourceKey: "key", PrimaryAccountID: "a", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "1", Size: 2})
	if err != nil {
		t.Fatal(err)
	}
	call("GET", "p115/ed2k-relay/jobs", 200, `"canDelete":false`)
	call("DELETE", path, 409, "清理")
	call("POST", path+"/dismiss", 409, "待核对")
	j.Status = "attention"
	if _, err = db.SaveED2KRelayJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	call("POST", path+"/dismiss", 200, `"status":"cancelled"`)
	call("GET", "p115/ed2k-relay/jobs", 200, `"canDelete":true`)
	call("DELETE", path, 204, "")
	call("DELETE", path, 404, "不存在")
	legacy, _, err := db.SubmitOrGetED2KRelayJob(ctx, model.ED2KRelayJob{ID: "legacy", RequestKey: "legacy", ResourceKey: "key", PrimaryAccountID: "a", PrimaryUID: "1", PrimaryCredentialScope: "scope", PrimaryTargetCID: "1", Size: 2})
	if err != nil {
		t.Fatal(err)
	}
	legacy.Status = "cancelled"
	legacy.Attempt = model.ED2KRelayAttempt{ExecutorKind: "pool", ExecutorUID: "2", TempDirCID: "101"}
	if _, err = db.SaveED2KRelayJob(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	call("GET", "p115/ed2k-relay/jobs", 200, `"canRetryCleanup":true`)
	call("POST", "p115/ed2k-relay/jobs/legacy/retry", 200, `"canDelete":false`)
	const fillPath = "episode-fill/jobs/f/dismiss"
	call("POST", fillPath, 404, "job_not_found")
	rec, err := db.CreateEpisodeFill(ctx, "fill", model.EpisodeFillRecord{Job: model.EpisodeFillJob{ID: "f", Status: "queued", TMDBID: 1, Total: 1, Items: []model.EpisodeFillItem{{EpisodeKey: model.EpisodeKey{Season: 1, Episode: 1}}}, Batches: []model.EpisodeFillBatch{{Total: 1}}}, Dispatches: []model.EpisodeFillDispatch{{RequestID: "child", Links: []string{"x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	call("POST", fillPath, 409, `"code":"job_active"`)
	rec.Job.Status = "failed"
	if err = db.SaveEpisodeFill(ctx, rec, time.Time{}); err != nil {
		t.Fatal(err)
	}
	call("POST", fillPath, 200, `"dismissed":true`)
	call("GET", "episode-fill/jobs/f", 200, `"dismissed":true`)
}
