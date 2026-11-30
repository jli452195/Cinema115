package emby

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientRejectsRedirectsAndInvalidURLs(t *testing.T) {
	for _, raw := range []string{"ftp://server", "http://user:password@server", "http://server?api_key=secret", "http://server#fragment", "server"} {
		if _, err := NormalizeURL(raw); err == nil {
			t.Fatalf("未拒绝无效地址 %q", raw)
		}
	}
	if got, err := NormalizeURL("http://server/prefix/emby/"); err != nil || got != "http://server/prefix" {
		t.Fatal(got, err)
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("不应将密钥发送到重定向目标") }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer origin.Close()
	if _, err := New(origin.URL, "private-key").Info(context.Background()); err == nil || strings.Contains(err.Error(), "private-key") {
		t.Fatal("未拒绝重定向或泄露密钥", err)
	}
}
func TestEmbyResponsePreservesIDsAndStripsPrivateMediaFields(t *testing.T) {
	var page Page
	err := json.Unmarshal([]byte(`{"Items":[{"Id":"9007199254740993","Type":"Episode","SeriesId":"series","ParentId":"season","DateCreated":"2026-09-17T10:20:30.1234567+08:00","ParentIndexNumber":1,"IndexNumber":2,"IndexNumberEnd":3,"ProviderIds":{"Tmdb":"777"},"MediaSources":[{"Container":"mkv","Size":123,"Path":"private-path","RequiredHttpHeaders":{"Cookie":"private-cookie"},"MediaStreams":[{"Type":"Video","Codec":"hevc","Width":3840,"Height":2160,"VideoRange":"HDR"}]}]}],"TotalRecordCount":1}`), &page)
	if err != nil {
		t.Fatal(err)
	}
	item, ok := page.Items[0].Record("lib")
	if !ok || item.ID != "9007199254740993" || item.SeriesID != "series" || item.Season != 1 || item.EndEpisode != 3 || item.DateCreated != "2026-09-17T02:20:30.1234567Z" {
		t.Fatal(item)
	}
	data, _ := json.Marshal(page.Items[0].MediaSources)
	if strings.Contains(string(data), "private-") {
		t.Fatal("媒体版本响应泄露私人路径或请求头")
	}
}

func TestEmbySourceKeepsOnlyLocalFileNameForBackend(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"本地盘", `"Path":"D:\\private-dir\\Video.2160p.mkv","Protocol":"File"`, "Video.2160p.mkv"},
		{"本地 STRM", `"Path":"/private-dir/Video.strm"`, "Video.strm"},
		{"网络链接", `"Path":"https://private-dir/Video.mkv?token=private-secret"`, ""},
		{"签名路径", `"Path":"/private-dir/Video.mkv?token=private-secret"`, ""},
		{"其他协议", `"Path":"/private-dir/Video.mkv","Protocol":"Http"`, ""},
		{"协议格式未知", `"Path":"/private-dir/Video.mkv","Protocol":1`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source Source
			input := `{"Id":"media-source","Name":"公开名称","Size":172,` + tc.path + `}`
			if err := json.Unmarshal([]byte(input), &source); err != nil {
				t.Fatal(err)
			}
			if source.ID != "media-source" || source.Size != 172 || source.FileName != tc.want {
				t.Fatalf("媒体源投影错误: %+v", source)
			}
			output, err := json.Marshal(source)
			if err != nil || strings.Contains(string(output), "Video") || strings.Contains(string(output), "private-") || strings.Contains(string(output), `"Path"`) {
				t.Fatalf("公共响应包含内部路径证据: %s, %v", output, err)
			}
		})
	}
}

func TestEmbySourceReadsOptionalRuntimeForBackend(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		want    int64
	}{
		{`15340000000`, 15340000000},
		{`null`, 0},
		{`"unknown"`, 0},
	} {
		var source Source
		input := `{"Id":"media-source","Size":172,"RunTimeTicks":` + tc.runtime + `}`
		if err := json.Unmarshal([]byte(input), &source); err != nil {
			t.Fatalf("可选片长不应影响读取媒体源: %v", err)
		}
		if source.Size != 172 || source.RunTimeTicks != tc.want {
			t.Fatalf("读取媒体源片长失败: %+v", source)
		}
		encoded, err := json.Marshal(source)
		if err != nil || strings.Contains(string(encoded), `"RunTimeTicks"`) {
			t.Fatalf("公共媒体源应保留原响应结构: %s, %v", encoded, err)
		}
	}
}
