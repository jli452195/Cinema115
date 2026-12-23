package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
)

type libraryServer struct {
	mu                              sync.Mutex
	forceAfterWrite                 string
	id                              string
	users                           []emby.ManagedUser
	offline                         bool
	libraryReads, userReads, writes int
}

func newLibraryServer(id string) *libraryServer {
	return &libraryServer{id: id, users: []emby.ManagedUser{
		{ID: strings.Repeat("a", 32), Name: "owner", Policy: map[string]any{"EnableAllFolders": true}},
		{ID: strings.Repeat("b", 32), Name: "viewer", Policy: map[string]any{
			"IsAdministrator": false, "IsDisabled": false, "EnableAllFolders": false, "EnabledFolders": []any{id + "-tv"},
			"EnableMediaPlayback": false, "EnableContentDownloading": true, "MaxParentalRating": float64(13),
			"EnableVideoPlaybackTranscoding": true, "EnableAudioPlaybackTranscoding": true, "EnablePlaybackRemuxing": true,
			"EnableSyncTranscoding": false, "EnableMediaConversion": false, "EnabledDevices": []any{"office"}, "EnableRemoteAccess": false,
		}},
		{ID: strings.Repeat("c", 32), Name: "admin", Policy: map[string]any{"IsAdministrator": true}},
		{ID: strings.Repeat("d", 32), Name: "C115_reserved", Policy: map[string]any{}},
	}}
}

func (s *libraryServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offline {
		w.WriteHeader(503)
		return
	}
	if r.Header.Get("X-Emby-Token") != "test-key-"+s.id {
		w.WriteHeader(403)
		return
	}
	enc := json.NewEncoder(w)
	switch r.URL.Path {
	case "/emby/System/Info":
		_ = enc.Encode(gin.H{"Id": s.id, "ServerName": s.id})
	case "/emby/Users":
		s.userReads++
		_ = enc.Encode(s.users)
	case "/emby/Library/VirtualFolders":
		s.libraryReads++
		_ = enc.Encode([]emby.Library{{ID: "1", GUID: s.id + "-movies", Name: "电影", Locations: []string{"private-path"}}, {ID: "2", GUID: s.id + "-tv", Name: "剧集"}})
	default:
		for i, u := range s.users {
			path := "/emby/Users/" + u.ID
			switch r.URL.Path {
			case path:
				_ = enc.Encode(u)
				return
			case path + "/Policy":
				var next map[string]any
				if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&next) != nil {
					w.WriteHeader(400)
					return
				}
				s.writes++
				if s.forceAfterWrite != "" {
					next[s.forceAfterWrite] = true
				}
				s.users[i].Policy = next
				w.WriteHeader(204)
				return
			}
		}
		w.WriteHeader(404)
	}
}

func TestMemberLibraryAPI(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	main, side := newLibraryServer("main"), newLibraryServer("side")
	primary, secondary := httptest.NewServer(main), httptest.NewServer(side)
	defer primary.Close()
	defer secondary.Close()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	must(err)
	defer db.Close()
	store, err := service.NewSessionStore(filepath.Join(t.TempDir(), "emby.enc"), "secret")
	must(err)
	raw, err := json.Marshal(service.EmbyConfig{ServerID: "main", ServerName: "主服", URL: primary.URL, APIKey: "test-key-main"})
	must(err)
	must(store.Save(string(raw)))
	server, err := service.NewEmbyService(store, db)
	must(err)
	accounts, err := service.OpenP115AccountsSQLite(ctx, db, t.TempDir(), "secret")
	must(err)
	m, err := service.NewMemberPlayback(ctx, db, accounts, server, nil, nil, nil)
	must(err)
	proxy, err := service.NewEmbyProxy(ctx, db, nil, accounts, func(service.EmbyProxyConfig) http.Handler { return http.NotFoundHandler() })
	must(err)
	defer proxy.Close()
	secondaries, err := service.NewSecondaryEmbyService(ctx, m, proxy, 3002)
	must(err)
	defer secondaries.Close()
	name, port := "副服", 9201
	key, err := secondaries.Save(ctx, "", service.SecondaryEmbyInput{Name: &name, URL: &secondary.URL, APIKey: "test-key-side", ProxyPort: &port})
	must(err)
	r := gin.New()
	admin := r.Group("/api/admin", func(c *gin.Context) { c.Set("portal_role", c.GetHeader("Role")) }, PortalAdminOnly())
	RegisterMemberPlayback(r.Group("/api/me"), admin, m)
	RegisterSecondaryEmby(admin, secondaries)
	const base = "/api/admin/members/"
	const route = base + "emby-libraries"
	call := func(method, path, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if status != 403 {
			req.Header.Set("Role", "admin")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s 返回 %d，预期 %d", method, path, w.Code, status)
		}
		if strings.Contains(w.Body.String(), "test-key-") || strings.Contains(w.Body.String(), "private-path") || strings.Contains(w.Body.String(), "EnabledDevices") {
			t.Fatal("泄露配置、路径或原始策略")
		}
		if out != nil {
			must(json.Unmarshal(w.Body.Bytes(), out))
		}
	}
	id := strings.Repeat("b", 32)
	adminID := strings.Repeat("c", 32)
	reserved := strings.Repeat("d", 32)
	query := route + "?embyUserId=" + id
	call("GET", query, "", 403, nil)
	call("PATCH", route, "{}", 403, nil)
	call("GET", query+"&serverId=unknown", "", 400, nil)
	call("GET", route+"?embyUserId="+reserved, "", 400, nil)
	call("GET", route+"?embyUserId="+strings.Repeat("e", 32), "", 400, nil)
	call("PATCH", route, fmt.Sprintf(`{"serverId":"main","embyUserId":%q,"all":true}`, reserved), 400, nil)
	for _, body := range []string{
		fmt.Sprintf(`{"embyUserId":%q,"all":true}`, id),
		fmt.Sprintf(`{"serverId":"  ","embyUserId":%q,"all":true}`, id),
	} {
		var result struct{ Error string }
		call("PATCH", route, body, 400, &result)
		if !strings.Contains(result.Error, "缺少目标 Emby 服务编号") {
			t.Fatal("未明确提示缺少目标服务编号")
		}
	}
	call("PATCH", route, fmt.Sprintf(`{"serverId":"unknown","embyUserId":%q,"all":true}`, id), 400, nil)
	call("PATCH", route, fmt.Sprintf(`{"serverId":"main","embyUserId":%q,"all":false}`, id), 400, nil)
	var adminView service.MemberLibraryView
	call("GET", route+"?embyUserId="+adminID, "", 200, &adminView)
	if !adminView.Administrator || !adminView.All || !adminView.LibraryAccess.All {
		t.Fatal("管理员未显示全部媒体库")
	}
	for _, x := range []*libraryServer{main, side} {
		url := query
		if x == side {
			url += "&serverId=side"
		}
		var initial service.MemberLibraryView
		call("GET", url, "", 200, &initial)
		if initial.ServerID != x.id || initial.IsSecondary != (x == side) || initial.All || len(initial.Libraries) != 2 || initial.LibraryAccess.TotalCount != 2 || len(initial.LibraryAccess.Libraries) != 1 || initial.LibraryAccess.Libraries[0].GUID != x.id+"-tv" {
			t.Fatal("单账号摘要错误")
		}
		x.mu.Lock()
		x.users[1].Policy["MaxParentalRating"] = float64(17)
		want := maps.Clone(x.users[1].Policy)
		for _, key := range []string{"EnableVideoPlaybackTranscoding", "EnableAudioPlaybackTranscoding", "EnablePlaybackRemuxing"} {
			want[key] = false
		}
		x.mu.Unlock()
		body := func(user string, all bool, guids string) string {
			return fmt.Sprintf(`{"embyUserId":%q,"serverId":%q,"all":%t,"enabledGuids":%s,"EnableMediaPlayback":true}`, user, x.id, all, guids)
		}
		call("PATCH", route, body(adminID, true, "[]"), 400, nil)
		call("PATCH", route, body(id, false, `["deleted"]`), 400, nil)
		var all service.MemberLibraryView
		call("PATCH", route, body(id, true, "[]"), 200, &all)
		if !all.All || all.EnabledGUIDs == nil || len(all.EnabledGUIDs) != 0 || !all.LibraryAccess.All {
			t.Fatal("全部媒体库未生效")
		}
		want["EnableAllFolders"], want["EnabledFolders"] = true, []any{}
		x.mu.Lock()
		originalOnly := reflect.DeepEqual(x.users[1].Policy, want)
		x.mu.Unlock()
		if !originalOnly {
			t.Fatal("首次保存未强制原文件播放或改变了其他权限")
		}
		want["EnableAllFolders"] = false
		tvs, movies := x.id+"-tv", x.id+"-movies"
		var selected service.MemberLibraryView
		guids := "[" + strings.Repeat(fmt.Sprintf("%q,", tvs), 500) + fmt.Sprintf("%q,%q]", movies, tvs)
		call("PATCH", route, body(id, false, guids), 200, &selected)
		if selected.All || !slices.Equal(selected.EnabledGUIDs, []string{tvs, movies}) || len(selected.LibraryAccess.Libraries) != 2 || selected.LibraryAccess.Libraries[0].GUID != movies {
			t.Fatal("未按提交顺序去重或未按目录顺序展示")
		}
		want["EnabledFolders"] = []any{tvs, movies}
		x.mu.Lock()
		ok := reflect.DeepEqual(x.users[1].Policy, want) && x.writes == 2
		x.mu.Unlock()
		if !ok {
			t.Fatal("覆盖了最新权限或拒绝时仍有写操作")
		}
	}
	var candidates struct{ Users []service.SecondaryEmbyUser }
	call("GET", "/api/admin/emby/secondaries/"+key+"/users", "", 200, &candidates)
	if len(candidates.Users) != 4 || !candidates.Users[1].LibraryAccess.Known || candidates.Users[1].LibraryAccess.Libraries[0].GUID != "side-movies" {
		t.Fatal("副服候选摘要不正确")
	}
	directory := func() service.MemberPlaybackAdminView {
		var list struct {
			Members []service.MemberPlaybackAdminView
		}
		call("GET", base+"users", "", 200, &list)
		for _, v := range list.Members {
			if v.EmbyName == "owner" {
				return v
			}
		}
		t.Fatal("未发现主服账号")
		return service.MemberPlaybackAdminView{}
	}
	owner := directory()
	for _, server := range []string{"main", "side"} {
		call("POST", base+owner.UserID+"/bindings", fmt.Sprintf(`{"serverId":%q,"embyUserId":%q}`, server, id), 200, nil)
	}
	side.mu.Lock()
	side.users[1].Name = "副服新名称"
	side.libraryReads, side.userReads = 0, 0
	side.mu.Unlock()
	owner = directory()
	if len(owner.Bindings) != 2 || !owner.LibraryAccess.All {
		t.Fatal("主成员摘要或关联数错误")
	}
	for _, b := range owner.Bindings {
		if !b.LibraryAccess.Known || len(b.LibraryAccess.Libraries) != 2 || b.LibraryAccess.Libraries[0].GUID != b.ServerID+"-movies" || b.IsSecondary && b.EmbyName != "副服新名称" {
			t.Fatal("关联账号串服或未刷新名称")
		}
	}
	side.mu.Lock()
	countsOK := side.libraryReads == 1 && side.userReads == 1 && side.writes == 2
	side.offline = true
	side.mu.Unlock()
	if !countsOK {
		t.Fatal("副服列表重复请求或写了权限")
	}
	call("PATCH", base+owner.UserID+"/bindings/side/"+id, `{"note":"刷新后保存"}`, 200, nil)
	saved, err := db.MemberEmbyBindings(ctx)
	must(err)
	for _, b := range saved {
		if b.ServerID == "side" && (b.EmbyName != "副服新名称" || b.Note != "刷新后保存") {
			t.Fatal("副服新名称或备注未持久化")
		}
	}
	owner = directory()
	if !owner.LibraryAccess.Known || len(owner.Bindings) != 2 {
		t.Fatal("副服故障影响主服")
	}
	for _, b := range owner.Bindings {
		if b.IsSecondary && b.EmbyName != "副服新名称" {
			t.Fatal("离线或保存备注导致副服用户名回退")
		}
		if b.LibraryAccess == nil || b.LibraryAccess.Known == b.IsSecondary {
			t.Fatal("故障降级未隔离")
		}
	}
	for _, flag := range []string{"EnableVideoPlaybackTranscoding", "EnablePlaybackRemuxing", "IsAdministrator"} {
		main.mu.Lock()
		main.forceAfterWrite = flag
		before := main.writes
		main.mu.Unlock()
		call("PATCH", route, fmt.Sprintf(`{"serverId":"main","embyUserId":%q,"all":true}`, id), 400, nil)
		main.mu.Lock()
		writes := main.writes
		main.mu.Unlock()
		if writes != before+1 {
			t.Fatal("未在实际写入后核验策略")
		}
	}
}
