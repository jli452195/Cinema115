package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestMemberPlaybackAdminDriveSnapshots(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "drives.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, dir, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.AddPrimary("主账号"); err != nil {
		t.Fatal(err)
	}
	poolID, err := accounts.Add("共享小号")
	if err != nil {
		t.Fatal(err)
	}
	owner := model.PortalUser{ID: "owner", ServerID: "server", EmbyID: "user", Username: "viewer"}
	if err := db.SaveEmbyProfile(ctx, owner); err != nil {
		t.Fatal(err)
	}
	r := model.MemberPlayback{UserID: owner.ID, ServerID: owner.ServerID, EmbyID: owner.EmbyID, EmbyName: owner.Username, Source: "personal"}
	r, err = accounts.BindMember(ctx, r, owner.Username, "UID=987654321_A; SEID=private-cookie", 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err = accounts.SetMemberDirectory(ctx, r, r.PendingAccountID, 1, "87654321")
	if err != nil {
		t.Fatal(err)
	}
	drive := &poolProtocolDrive{}
	members, err := service.NewMemberPlayback(ctx, db, accounts, nil, drive, drive, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	admin := router.Group("/api/admin", func(c *gin.Context) { c.Set("portal_role", c.GetHeader("Test-Role")) }, PortalAdminOnly())
	RegisterMemberPlayback(router.Group("/api/me"), admin, members)
	call := func(method, path string) map[string]json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, "/api/admin/member-playback/"+path, nil)
		denied := httptest.NewRecorder()
		req.Header.Set("Test-Role", "user")
		router.ServeHTTP(denied, req)
		if denied.Code != 403 {
			t.Fatal("普通用户可访问管理接口", path, denied.Code)
		}
		req.Header.Set("Test-Role", "admin")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, w.Code)
		}
		for _, private := range []string{r.AccountID, r.DirectoryID, "987654321", "private-cookie", `"issuedLinks"`, `"binding"`} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatal("管理快照包含个人网盘明细或签发统计", path)
			}
		}
		var out map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	pool := call("GET", "pool")
	var items []struct {
		ID   string                     `json:"id"`
		Pool map[string]json.RawMessage `json:"pool"`
	}
	if len(pool) != 2 || pool["settings"] == nil || json.Unmarshal(pool["accounts"], &items) != nil || len(items) != 1 || items[0].ID != poolID {
		t.Fatal("共享池应仅返回设置和管理员小号列表")
	}
	fields := []string{"state", "mode", "sessions", "retryAt", "checkedAt"}
	if len(items[0].Pool) != len(fields) {
		t.Fatal("小号状态包含多余字段")
	}
	for _, field := range fields {
		if items[0].Pool[field] == nil {
			t.Fatal("缺少小号状态字段", field)
		}
	}
	for _, check := range []struct{ method, path, state string }{{"GET", "personal-drives", "pending"}, {"POST", "personal-drives/owner/check", "ready"}} {
		result := call(check.method, check.path)
		var rows []service.PersonalDriveStatus
		if err := json.Unmarshal(result["drives"], &rows); err != nil || len(rows) != 1 || rows[0].UserID != owner.ID || rows[0].Username != owner.Username || rows[0].DriveStatus.State != check.state {
			t.Fatal("个人网盘状态或归属不符", check.path, err)
		}
	}
	if drive.checks != 1 {
		t.Fatal("只有管理员单次检查应访问网盘", drive.checks)
	}
}
