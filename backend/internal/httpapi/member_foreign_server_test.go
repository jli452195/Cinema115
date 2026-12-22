package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestMemberForeignServerAdminAPI(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "archive.db"))
	must(err)
	defer db.Close()
	store, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "key")
	must(err)
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, t.TempDir(), "secret")
	must(err)
	for _, id := range []string{"old", "child"} {
		must(db.SaveEmbyProfile(ctx, model.PortalUser{ID: id, ServerID: "retired", EmbyID: id, Username: "private-name"}))
		must(db.SaveMemberPlayback(ctx, model.MemberPlayback{UserID: id, EmbyID: id, ServerID: "retired", EmbyURL: "http://old", PlaybackOnly: id == "child", Message: "cookie-hidden"}))
	}
	auth := service.NewPortalAuth(db, "admin", "password123", "secret")
	token, _, err := auth.LoginAdmin(ctx, "admin", "password123")
	must(err)
	router := func() *gin.Engine {
		server, err := service.NewEmbyService(store, db)
		must(err)
		members, err := service.NewMemberPlayback(ctx, db, accounts, server, nil, nil, nil)
		must(err)
		auth.Members = members
		r := gin.New()
		RegisterMemberPlayback(r.Group("/api/me"), r.Group("/api/admin", PortalAuthenticated(auth)), members)
		return r
	}
	r := router()
	call := func(body, credential string, want int) string {
		t.Helper()
		method, path := http.MethodGet, "/api/admin/members/foreign-server"
		if body != "" {
			method = http.MethodPost
			path += "/archive"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("状态码 %d, %s", w.Code, w.Body.String())
		}
		for _, s := range []string{"private-name", "private-api-key", "cookie-hidden", "password123", token} {
			if strings.Contains(w.Body.String(), s) {
				t.Fatal("响应泄露敏感内容")
			}
		}
		return w.Body.String()
	}
	var summary service.ForeignServerSummary
	must(json.Unmarshal([]byte(call("", token, 200)), &summary))
	if summary.HasForeign || summary.CurrentServerID != "" || summary.Servers == nil {
		t.Fatal(summary)
	}
	call(`{"confirmServerId":"new"}`, token, 400)
	raw, err := json.Marshal(service.EmbyConfig{URL: "http://new", ServerID: "new", APIKey: "private-api-key"})
	must(err)
	must(store.Save(string(raw)))
	r = router()
	call("", "invalid", 401)
	call(`{"confirmServerId":"new"}`, "invalid", 401)
	for _, body := range []string{`{}`, `{"confirmServerId":"retired"}`, `{"confirmServerId":"new "}`, `{"confirmServerId":"new","extra":true}`, `{"confirmServerId":"new"}{}`, `{"confirmServerId":"retired","confirmServerId":"new"}`, `{"ConfirmServerID":"new"}`} {
		call(body, token, 400)
	}
	must(json.Unmarshal([]byte(call("", token, 200)), &summary))
	if summary.CurrentServerID != "new" || summary.CurrentURL != "http://new" || !summary.HasForeign || summary.TotalMembers != 2 || summary.TotalChildren != 1 || len(summary.Servers) != 1 || summary.Servers[0].EmbyURL != "http://old" || summary.Servers[0].ServerID != "retired" {
		t.Fatal(summary)
	}
	var result service.ForeignServerResult
	must(json.Unmarshal([]byte(call(`{"confirmServerId":"new"}`, token, 200)), &result))
	if result.Archived.Members != 2 || result.Archived.Children != 1 || result.ForeignServer.HasForeign || result.Settings.ServerID != "new" {
		t.Fatal(result)
	}
}
