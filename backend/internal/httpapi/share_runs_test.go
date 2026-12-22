package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

type backgroundGenerator func(context.Context, service.GenerateInput) (*service.GenerationResult, error)

func (f backgroundGenerator) Generate(ctx context.Context, in service.GenerateInput) (*service.GenerationResult, error) {
	return f(ctx, in)
}

func TestDirectShareLargeSummaryHTTP(t *testing.T) {
	api := NewShareAPI(func() string { return "test" })
	api.Workflow = backgroundGenerator(func(ctx context.Context, _ service.GenerateInput) (*service.GenerationResult, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 6*time.Hour-time.Minute || time.Until(deadline) > 6*time.Hour {
			t.Error("同步生成未使用 6 小时外层时限")
		}
		return &service.GenerationResult{FileCount: 5010, Written: 5010, Skipped: 123}, nil
	})
	router := gin.New()
	api.Register(router, router.Group("/api/admin"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/admin/p115/share/generate", strings.NewReader(`{"mode":"direct","url":"https://115.com/s/demo"}`)))
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != 200 || body["total"] != float64(5010) || body["count"] != float64(5010) || body["skipped"] != float64(123) || len(response.Body.Bytes()) > 1024 {
		t.Fatal("大库摘要错误", response.Code, err)
	}
}

func TestSharePreviewKeepsPageSize(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") != "100" {
			t.Error("预览偏移错误")
		}
		fmt.Fprint(w, `{"state":true,"data":{"count":1100,"list":[`)
		for id := 101; id <= 1100; id++ {
			if id > 101 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"fid":%d,"n":"movie.mkv"}`, id)
		}
		fmt.Fprint(w, "]}}")
	}))
	defer upstream.Close()
	api := NewShareAPI(func() string { return "test" })
	api.Client.WebURL = upstream.URL
	router := gin.New()
	api.Register(router, router.Group("/api/admin"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/admin/p115/share/files", strings.NewReader(`{"url":"https://115.com/s/demo","offset":100}`)))
	var page p115.SharePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || page.Offset != 100 || page.Count != 1100 || len(page.Files) != 100 || page.Files[99].ID != "200" {
		t.Fatal("预览分页与前端步长不一致", response.Code, err)
	}
}

func TestBackgroundSubmissionAndCancellationHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	db, err := storage.Open(root, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := service.NewAutomationStore(filepath.Join(dir, "automation.json"), dir, "http://nas:3002")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	tasks := &service.ShareTasks{Store: db, Settings: settings, Cookie: func() string { return "UID=42_A" }, Generator: backgroundGenerator(func(ctx context.Context, _ service.GenerateInput) (*service.GenerationResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})}
	runs := service.NewShareRuns(root, tasks)
	done := make(chan struct{})
	go func() { defer close(done); runs.Run() }()
	defer func() { cancel(); <-done }()
	api := NewShareAPI(tasks.Cookie)
	api.Runs = runs
	api.BaseURL = func() string { return "http://nas:3002" }
	router := gin.New()
	api.Register(router, router.Group("/api/admin"))
	path := "/api/admin/p115/share/generation-runs"
	id := strings.Repeat("e", 32)
	caller, closePage := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"id":"`+id+`","inputs":[{"url":"https://115.com/s/demo","outputDir":"strm"}]}`)).WithContext(caller)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 202 {
		t.Fatal("没有立即接收后台任务", response.Code, response.Body.String())
	}
	closePage()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("关闭请求后后台任务未执行")
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+"/"+id, nil))
	var view service.ShareRunView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || view.Status != "running" {
		t.Fatal("断开页面后无法查询运行中任务", err)
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path+"/"+id+"/cancel", nil))
	if response.Code != 200 {
		t.Fatal("独立停止接口失败")
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+"/missing", nil))
	if response.Code != 404 {
		t.Fatal("缺失任务应返回 404")
	}
}
