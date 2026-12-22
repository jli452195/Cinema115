package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

func TestMemberBindingAPI(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	main := emby.ManagedUser{ID: strings.Repeat("a", 32), Name: "main", Policy: map[string]any{"IsDisabled": false, "IsAdministrator": false}}
	alt := emby.ManagedUser{ID: strings.Repeat("b", 32), Name: "second", Policy: main.Policy}
	var logins atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/emby/Users/AuthenticateByName":
			logins.Add(1)
			var in struct{ Username, Pw string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Pw != "test-pass" || r.Header.Get("X-Emby-Token") != "" {
				w.WriteHeader(401)
				return
			}
			for _, user := range []emby.ManagedUser{main, alt} {
				if user.Name == in.Username {
					_ = enc.Encode(gin.H{"User": user, "ServerId": "server"})
					return
				}
			}
			w.WriteHeader(401)
		case "/emby/Users":
			_ = enc.Encode([]emby.ManagedUser{main, alt})
		case "/emby/Users/" + main.ID:
			_ = enc.Encode(main)
		case "/emby/Users/" + alt.ID:
			_ = enc.Encode(alt)
		default:
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "members.db"))
	must(err)
	defer db.Close()
	store, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "secret")
	must(err)
	raw, err := json.Marshal(service.EmbyConfig{ServerID: "server", URL: upstream.URL, APIKey: "test-key"})
	must(err)
	must(store.Save(string(raw)))
	server, err := service.NewEmbyService(store, db)
	must(err)
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, t.TempDir(), "secret")
	must(err)
	members, err := service.NewMemberPlayback(ctx, db, accounts, server, nil, nil, nil)
	must(err)
	auth := service.NewPortalAuth(db, "admin", "admin", "secret")
	auth.Members = members
	admin, _, err := auth.LoginAdmin(ctx, "admin", "admin")
	must(err)
	owner, u, err := auth.Login(ctx, "main", "test-pass")
	must(err)
	r := gin.New()
	RegisterMemberPlayback(r.Group("/api/me", PortalAuthenticated(auth)), r.Group("/api/admin", PortalAuthenticated(auth), PortalAdminOnly()), members)
	call := func(method, path, token, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		data := w.Body.String()
		for _, secret := range []string{"test-key", "test-pass", token} {
			if strings.Contains(data, secret) {
				t.Fatal("响应泄露凭据")
			}
		}
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, data)
		}
		return data
	}
	const personal = "/api/me/playback"
	const base = "/api/admin/members/"
	create := base + u.ID + "/bindings"
	entry := create + "/server/" + alt.ID
	self := personal + "/bindings/server/" + alt.ID
	call("POST", create, owner, "{}", 403)
	call("POST", create, admin, `{"embyUserId":"`+alt.ID+`","loginAllowed":true}`, 400)
	response := call("POST", create, admin, `{"embyUserId":"`+alt.ID+`"}`, 200)
	if !strings.Contains(response, `"boundToMemberName":"main"`) || !strings.Contains(response, `"loginAllowed":false`) {
		t.Fatal("缺少关联或默认登录标记")
	}
	var listing struct {
		Members []service.MemberPlaybackAdminView `json:"members"`
	}
	must(json.Unmarshal([]byte(call("GET", base+"users", admin, "", 200)), &listing))
	if len(listing.Members) != 2 {
		t.Fatal("未显示关联账号")
	}
	for _, v := range listing.Members {
		if v.EmbyID == alt.ID {
			if v.BoundToMemberID != u.ID {
				t.Fatal("主成员编号错误")
			}
			call("POST", base+v.UserID+"/settings", admin, "{}", 400)
			call("POST", base+v.UserID+"/proxy-playback", admin, `{"enabled":false,"expectedRevision":0}`, 400)
		} else if len(v.Bindings) != 1 {
			t.Fatal("主成员缺少关联列表")
		}
	}
	call("PATCH", entry, admin, "{}", 400)
	call("PATCH", entry, admin, `{"loginAllowed":true}`, 400)
	call("PATCH", self, owner, `{"loginAllowed":true}`, 200)
	token, _, err := auth.Login(ctx, "second", "test-pass")
	must(err)
	var view service.MemberPlaybackView
	must(json.Unmarshal([]byte(call("GET", personal, token, "", 200)), &view))
	if !view.LoggedInViaBinding || view.CanBindEmby || view.CanManageBindings || len(view.Bindings) != 1 || view.Bindings[0].EmbyURL != "" {
		t.Fatal("副号权限或隐私标记错误")
	}
	call("GET", personal+"/children", token, "", 200)
	call("POST", personal+"/refresh", token, "{}", 200)
	for _, path := range []string{"/children", "/children/child", "/qrcode", "/drive-change", "/disconnect", "/directory", "/use-personal"} {
		call("POST", personal+path, token, "{}", 403)
	}
	call("GET", personal+"/qrcode/status", token, "", 403)
	call("DELETE", self, token, "", 403)
	call("POST", personal+"/bindings", token, "{}", 403)
	call("PATCH", self, token, `{"loginAllowed":false}`, 403)
	call("PATCH", entry, admin, `{"loginAllowed":false}`, 200)
	call("GET", personal, token, "", 401)
	call("DELETE", entry, admin, "", 200)
	call("GET", personal, token, "", 401)
	count := logins.Load()
	data := call("POST", personal+"/bindings", owner, `{"username":"second","password":"test-pass"}`, 200)
	if logins.Load() != count+1 || !strings.Contains(data, `"canManageBindings":true`) || !strings.Contains(data, `"canBindEmby":true`) {
		t.Fatal("未按一次密码核验关联")
	}
	call("PATCH", self, owner, `{"loginAllowed":true}`, 200)
	call("DELETE", self, owner, "", 200)
	call("GET", personal, owner, "", 200)
}
