package tgtodrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestTgtoDriveSearchAndCopy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer api-key" || r.Header.Get("Cookie") != "" {
			t.Error("令牌模式鉴权错误")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("请求体不是 JSON")
		}
		switch r.URL.Path {
		case "/api/media/resources/search":
			want := map[string]any{"media_type": "movie", "tmdb_id": float64(157336), "title": "星际穿越", "original_title": "Interstellar", "year": "2014", "sources": []any{"re0"}}
			if !reflect.DeepEqual(body, want) {
				t.Error("搜索参数错误", body)
			}
			fmt.Fprint(w, `{"success":true,"data":{"items":[
				{"provider":"quark","slug":"a"},
				{"provider":"115","slug":"b","link_type":"ed2k"},
				{"provider":"115","slug":"c","link_type":"magnet"},
				{"provider":"115","slug":" "},
				{"provider":"115","slug":"a","link_type":"share","item_key":"key","title":"作品","remark":"说明","message_body":"正文","size":"106GB","resolution_tags":["2160p"],"resolution":"1080p","source_tags":["Remux"],"quality":"BD","subtitle_languages":["中文"],"subtitle_types":["内封"],"sharer":"发布者","published_at":"今天","points_known":true,"unlock_points":4,"unlocked_users_count":8,"is_official":true,"validate_status":"valid"},
				{"provider":"115","slug":"a"},
				{"provider":"115","slug":"b","message_body":"正文","message_text":"文本","resolution":"720p","quality":"BD","unlock_points":0},
				{"provider":"115","slug":"c","message_text":"文本","is_unlocked":true},
				{"provider":"115","slug":"d","title":"标题","points_known":true,"unlock_points":0}
			],"errors":[]}}`)
		case "/api/media/resources/copy-link":
			if !reflect.DeepEqual(body, map[string]any{"source": "re0", "provider": "115", "slug": "a"}) {
				t.Error("解锁参数错误", body)
			}
			fmt.Fprint(w, `{"success":true,"data":{"share_url":"https://115cdn.com/s/abc"}}`)
		default:
			t.Error("意外请求", r.URL.Path)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	client := New(server.URL, "api-key", "")
	items, err := client.Search(ctx, SearchInput{Kind: "movie", TMDBID: 157336, Title: "星际穿越", OriginalTitle: "Interstellar", Year: "2014"})
	if err != nil || len(items) != 4 {
		t.Fatal("资源筛选或去重错误", err, len(items))
	}
	a, b, c, d := items[0], items[1], items[2], items[3]
	if a.Source != "re0" || a.PanType != "115" || a.Key != "key" || a.Name != "说明" || a.Remark != a.Name || a.Title != "作品" || a.Size != "106GB" ||
		a.Resolution[0] != "2160p" || a.Sources[0] != "Remux" || a.SubtitleLanguage[0] != "中文" || a.SubtitleType[0] != "内封" ||
		a.Publisher != "发布者" || a.PublishedAt != "今天" || a.Points == nil || *a.Points != 4 || a.UnlockedUsers != 8 || !a.Official || a.Validity != "valid" {
		t.Error("资源字段映射错误", a)
	}
	if b.Key != "b" || b.Name != "正文" || b.Resolution[0] != "720p" || b.Sources[0] != "BD" || b.Points != nil || c.Name != "文本" || !c.Unlocked || d.Name != "标题" || d.Points == nil || *d.Points != 0 {
		t.Error("兼容字段映射错误", b, c, d)
	}
	if link, err := client.CopyLink(ctx, "a"); err != nil || link != "https://115cdn.com/s/abc" {
		t.Error("获取分享链接失败", err)
	}
}

func TestTgtoDriveLoginAndValidation(t *testing.T) {
	for _, value := range []string{"file:///x", "http://x\n", "http://user@x", "http://x/api", "http://x?secret=1"} {
		if _, err := NormalizeBaseURL(value); !errors.Is(err, ErrInput) {
			t.Error("放行了无效地址")
		}
	}
	if base, err := NormalizeBaseURL("http://192.168.0.3:12366/"); err != nil || base != "http://192.168.0.3:12366" {
		t.Fatal("内网地址校验失败")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/login" {
			var body map[string]string
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["username"] != "admin" || body["password"] != "pass" {
				t.Error("登录请求错误")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test", HttpOnly: true, Path: "/"})
			fmt.Fprint(w, `{"success":true}`)
			return
		}
		if r.URL.Path != "/api/re0/status" || r.Method != "GET" || r.Header.Get("Cookie") != "session=test" || r.Header.Get("Authorization") != "" {
			t.Error("登录态错误")
		}
		fmt.Fprint(w, `{"success":true,"authorized":true,"status_available":true,"user":{"id":123,"points":0}}`)
	}))
	defer server.Close()
	client := New(server.URL, "", "")
	if _, err := client.Login(context.Background(), "admin", "pass"); err != nil {
		t.Fatal(err)
	}
	if st, err := client.Status(context.Background()); err != nil || !st.Authorized || st.Available == nil || !*st.Available || st.User.ID.String() != "123" || st.User.Points == nil || *st.User.Points != 0 {
		t.Fatal("状态解析错误", err)
	}
}

func TestTgtoDriveOptionalAvailability(t *testing.T) {
	var missing, unavailable Status
	if err := json.Unmarshal([]byte(`{"authorized":true}`), &missing); err != nil || missing.Available != nil {
		t.Fatal("未区分缺省状态", err)
	}
	if err := json.Unmarshal([]byte(`{"authorized":true,"status_available":false}`), &unavailable); err != nil || unavailable.Available == nil || *unavailable.Available {
		t.Fatal("未保留明确不可用状态", err)
	}
}
