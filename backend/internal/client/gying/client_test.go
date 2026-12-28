package gying

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestExtractObjectAfterHandlesNestedBraces(t *testing.T) {
	got, ok := extractObjectAfter(`prefix _obj.search = {"l":{"title":["A {cut}"],"i":["1"]}}; suffix`, "_obj.search")
	if !ok {
		t.Fatal("未提取到 JSON")
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(got), &value); err != nil {
		t.Fatalf("提取结果不是 JSON: %v", err)
	}
}

func TestDetailLinksClassifiesAllLinkTypes(t *testing.T) {
	detail := detailData{}
	detail.Panlist.URL = []string{"https://115.com/s/abc", "https://pan.baidu.com/s/def", "https://115.com/s/abc"}
	detail.Panlist.Type = []int{5, 1, 5}
	detail.Panlist.Pass = []string{"abcd", "", "abcd"}
	detail.Panlist.Name = []string{"115 版本", "百度版本"}
	detail.Panlist.Time = []string{"今天", "昨天"}
	detail.Downlist.List.Hash = []string{"0123456789ABCDEF0123456789ABCDEF01234567", "0123456789ABCDEF0123456789ABCDEF01234567"}
	detail.Downlist.List.Title = []string{"种子"}
	detail.Downlist.List.Size = []string{"1 GB"}
	detail.Downlist.Type.Labels = []string{"720P", "中字720P", "1080P", "中字1080P", "4K", "中字4K", "原盘"}
	detail.Downlist.Type.Codes = []string{"i1", "i2", "i7", "i3", "i0", "i9", "i4"}
	detail.Downlist.List.CategoryCodes = []string{"i4", "i4"}
	detail.Downlist.List.Seeds = []int{9, 1}
	links := detailLinks(detail)
	if len(links) != 3 {
		t.Fatalf("重复链接没有去重或有效链接被丢弃: %#v", links)
	}
	if links[0].Type != "115" || links[0].Password != "abcd" {
		t.Fatalf("115 链接解析错误: %#v", links[0])
	}
	if links[1].Type != "baidu" {
		t.Fatalf("百度链接解析错误: %#v", links[1])
	}
	if links[2].Category != "torrent" || !strings.HasPrefix(links[2].URL, "magnet:?xt=urn:btih:") {
		t.Fatalf("磁力链接解析错误: %#v", links[2])
	}
	if links[2].SubType != "i4" || links[2].SubTypeLabel != "原盘" || links[2].Seeds == nil || *links[2].Seeds != 9 {
		t.Fatalf("磁力分类或做种数解析错误: %#v", links[2])
	}
}

func TestDetailLinksMapsMagnetCategoriesAndUnknownCode(t *testing.T) {
	detail := detailData{}
	detail.Downlist.Type.Labels = []string{"720P", "中字720P", "1080P"}
	detail.Downlist.Type.Codes = []string{"i1", "i2", "i7"}
	detail.Downlist.List.Hash = []string{
		"0123456789abcdef0123456789abcdef01234567",
		"1123456789abcdef0123456789abcdef01234567",
		"2123456789abcdef0123456789abcdef01234567",
	}
	detail.Downlist.List.CategoryCodes = []string{"i1", "i7", "i9"}
	detail.Downlist.List.Seeds = []int{2, 3, 4}
	links := detailLinks(detail)
	if len(links) != 3 {
		t.Fatalf("磁力数量错误: %#v", links)
	}
	if links[0].SubTypeLabel != "720P" || links[1].SubTypeLabel != "1080P" || links[2].SubTypeLabel != "未知" {
		t.Fatalf("磁力分类映射错误: %#v", links)
	}
	if links[2].SubType != "i9" || links[2].Seeds == nil || *links[2].Seeds != 4 {
		t.Fatalf("未知分类编码或做种数丢失: %#v", links[2])
	}
}

func TestMagnetMetadataFromResponsePreservesZeroAndMissingValues(t *testing.T) {
	var detail detailData
	// k is deliberately identical for every row; p carries the actual codes.
	err := json.Unmarshal([]byte(`{"downlist":{"type":{"a":["原盘","1080P"],"b":["i4","i7","i9"]},"list":{
		"m":["0123456789abcdef0123456789abcdef01234567","1123456789abcdef0123456789abcdef01234567","2123456789abcdef0123456789abcdef01234567","3123456789abcdef0123456789abcdef01234567"],
		"p":["i4","i7","i9"],"k":[0,0,0,0],"e":[0,34,-1]
	}}}`), &detail)
	if err != nil {
		t.Fatal(err)
	}
	links := detailLinks(detail)
	if len(links) != 4 {
		t.Fatalf("expected four magnets: %+v", links)
	}
	wantLabels := []string{"原盘", "1080P", "未知", "未知"}
	for i, label := range wantLabels {
		if links[i].SubTypeLabel != label {
			t.Fatalf("row %d: expected %s, got %+v", i, label, links[i])
		}
	}
	if links[0].Seeds == nil || *links[0].Seeds != 0 || links[1].Seeds == nil || *links[1].Seeds != 34 || links[2].Seeds != nil || links[3].Seeds != nil {
		t.Fatalf("zero, positive, invalid and missing seed counts: %+v", links)
	}
	raw, err := json.Marshal(links)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"seeds":0`) || strings.Count(string(raw), `"seeds"`) != 2 {
		t.Fatalf("seed JSON must retain zero but omit missing values: %s", raw)
	}
}

func TestDetailLinksPrefersRecognizedDomainOverReportedType(t *testing.T) {
	detail := detailData{}
	detail.Panlist.URL = []string{
		"https://www.123684.com/s/actual-123",
		"https://www.guangyapan.com/s/actual-guangya",
		"https://www.123865.com/s/actual-123",
	}
	// The site currently reports these domains with legacy type codes. A known
	// domain is more reliable than that metadata and must win classification.
	detail.Panlist.Type = []int{5, 6, 5}

	links := detailLinks(detail)
	if len(links) != 3 {
		t.Fatalf("recognized links were lost: %#v", links)
	}
	if links[0].Type != "123" || links[0].TypeLabel != "123" {
		t.Fatalf("123 domain was overridden by the reported type: %#v", links[0])
	}
	if links[1].Type != "guangya" || links[1].TypeLabel != "光鸭网盘" {
		t.Fatalf("Guangya domain was overridden by the reported type: %#v", links[1])
	}
	if links[2].Type != "123" || links[2].TypeLabel != "123" {
		t.Fatalf("123865 domain was overridden by the reported type: %#v", links[2])
	}
}

func TestClassifyPanURLUsesExactRootDomains(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{url: "https://www.123684.com/s/a", want: "123"},
		{url: "https://www.123865.com/s/a", want: "123"},
		{url: "https://123865.com/s/a", want: "123"},
		{url: "https://share.123865.com/s/a", want: "123"},
		{url: "https://not123865.com/s/a", want: "other"},
		{url: "https://123865.com.example.org/s/a", want: "other"},
		{url: "https://www.123pan.com/s/a", want: "123"},
		{url: "https://share.123pan.cn/s/a", want: "123"},
		{url: "https://www.guangyapan.com/s/a", want: "guangya"},
		{url: "https://cdn.guangyapan.com/s/a", want: "guangya"},
		{url: "https://anxia.com/s/a", want: "115"},
		{url: "https://www.anxia.com/s/a", want: "115"},
		{url: "https://not123684.com/s/a", want: "other"},
		{url: "https://123evil.example/s/a", want: "other"},
	}
	for _, test := range tests {
		t.Run(test.url, func(t *testing.T) {
			if got := classifyPanURL(test.url); got != test.want {
				t.Fatalf("classifyPanURL(%q) = %q, want %q", test.url, got, test.want)
			}
		})
	}
}

func TestDetailDataAcceptsObjectNullAndEmptyArrayResourceGroups(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		panURLs    int
		downHashes int
	}{
		{
			name:       "objects",
			body:       `{"code":200,"panlist":{"url":["https://pan.quark.cn/s/test"]},"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`,
			panURLs:    1,
			downHashes: 1,
		},
		{name: "nulls", body: `{"code":200,"panlist":null,"downlist":null}`},
		{name: "empty arrays", body: `{"code":200,"panlist":[],"downlist":[]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var detail detailData
			if err := json.Unmarshal([]byte(test.body), &detail); err != nil {
				t.Fatal(err)
			}
			if len(detail.Panlist.URL) != test.panURLs || len(detail.Downlist.List.Hash) != test.downHashes {
				t.Fatalf("unexpected decoded detail: %#v", detail)
			}
		})
	}
}

func TestDetailDataRejectsUnsupportedResourceGroupShapes(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		field string
	}{
		{name: "non-empty panlist array", body: `{"panlist":[{"url":[]}]}`, field: "panlist"},
		{name: "non-empty downlist array", body: `{"downlist":[{"list":{}}]}`, field: "downlist"},
		{name: "panlist scalar", body: `{"panlist":"invalid"}`, field: "panlist"},
		{name: "downlist scalar", body: `{"downlist":42}`, field: "downlist"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var detail detailData
			err := json.Unmarshal([]byte(test.body), &detail)
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("expected an error naming %s, got %v", test.field, err)
			}
		})
	}
}

func TestDetailLinksKeepsDownlistWhenPanlistIsEmptyArray(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	var detail detailData
	if err := json.Unmarshal([]byte(`{"code":200,"panlist":[],"downlist":{"list":{"m":["`+hash+`"],"t":["test"]}}}`), &detail); err != nil {
		t.Fatal(err)
	}
	links := detailLinks(detail)
	if len(links) != 1 || links[0].Category != "torrent" || !strings.Contains(links[0].URL, hash) {
		t.Fatalf("downlist resource was not preserved: %#v", links)
	}
}

func writeDetailTabs(t *testing.T, w http.ResponseWriter, r *http.Request, bt, pan string) {
	t.Helper()
	switch r.URL.RawQuery {
	case "tab=bt":
		fmt.Fprint(w, bt)
	case "tab=pan":
		fmt.Fprint(w, pan)
	default:
		t.Errorf("详情请求缺少有效分类: %s", r.URL.RequestURI())
		fmt.Fprint(w, "0")
	}
}

func TestDetailTabsMergeAndEmptyResults(t *testing.T) {
	const bt = `{"code":200,"downlist":{"hex":"ticket","list":{"m":["0123456789abcdef0123456789abcdef01234567"],"u":["Film"],"k":[0]}},"panlist":0}`
	const pan = `{"code":200,"panlist":{"url":["https://115.com/s/right"],"p":["a1b2"]},"downlist":0}`
	for _, tc := range []struct {
		name, bt, pan   string
		wantBT, wantPan bool
	}{
		{"忽略其他分类的异常字段", bt, pan, true, true},
		{"仅磁力", bt, `{"panlist":[]}`, true, false},
		{"仅网盘", `{"downlist":null}`, pan, false, true},
		{"空对象", `{}`, pan, false, true},
		{"空数组", bt, `[]`, true, false},
		{"空值", `null`, pan, false, true},
		{"均为空", `{"downlist":{}}`, `{"panlist":{}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				writeDetailTabs(t, w, r, tc.bt, tc.pan)
			}))
			defer server.Close()
			client, err := New(server.URL, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			detail, err := client.fetchDetail(context.Background(), "mv", "one")
			if err != nil || detail.partial || strings.Join(calls, ",") != "GET /res/downurl/mv/one?tab=bt,GET /res/downurl/mv/one?tab=pan" {
				t.Fatal(calls, detail, err)
			}
			links := detailLinks(detail)
			if tc.wantPan {
				if len(links) == 0 || links[0].URL != "https://115.com/s/right" || links[0].Password != "a1b2" {
					t.Fatal(links)
				}
				links = links[1:]
			}
			if tc.wantBT {
				if len(links) == 0 || links[0].TorrentPath != "/dbt/Film/ticket" {
					t.Fatal(links)
				}
				links = links[1:]
			}
			if len(links) != 0 {
				t.Fatal("混入其他分类的链接", links)
			}
		})
	}
}

func TestClientSearchKeepsMultipleItems(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"原名","l":{"title":["第一季","第二季"],"year":[2020,2021],"d":["tv","tv"],"i":["one","two"],"info":["A","B"],"daoyan":["导演A","导演B"],"zhuyan":["主演A","主演B"]}};</script>`))
		case "/res/downurl/tv/one":
			writeDetailTabs(t, w, r, `{"downlist":[]}`, `{"code":200,"panlist":{"url":["https://115.com/s/one"],"type":[5],"p":["a1b2"]}}`)
		case "/res/downurl/tv/two":
			writeDetailTabs(t, w, r, `{"downlist":[]}`, `{"code":200,"panlist":{"url":["https://pan.baidu.com/s/two"],"type":[1],"p":["c3d4"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Search(context.Background(), "原名")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("多条标题结果没有全部保留: %#v", result.Items)
	}
	if result.Items[0].Title != "第一季" || result.Items[1].Title != "第二季" {
		t.Fatalf("结果顺序或标题错误: %#v", result.Items)
	}
	if result.Items[0].CoverURL != "/api/gying/image/tv/one.webp" || result.Items[1].CoverURL != "/api/gying/image/tv/two.webp" {
		t.Fatalf("封面未使用条目对应的 NAS 地址: %#v", result.Items)
	}
}

func TestLoginAcceptsStringCodeAndUsesHomePageFirst(t *testing.T) {
	steps := make([]string, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		steps = append(steps, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Header().Add("Set-Cookie", "PHPSESSID=test; Path=/; HttpOnly")
			_, _ = w.Write([]byte(`<html>login</html>`))
		case r.Method == http.MethodPost && r.URL.Path == "/user/login":
			if err := r.ParseForm(); err != nil || r.Form.Get("username") != "user" || r.Form.Get("password") != "password" {
				t.Fatalf("登录表单错误: %v %#v", err, r.Form)
			}
			_, _ = w.Write([]byte(`{"code":"200"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/mv/wkMn":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Login(context.Background(), "user", "password"); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /", "POST /user/login", "GET /mv/wkMn"}
	if strings.Join(steps, ",") != strings.Join(want, ",") {
		t.Fatalf("登录步骤错误: got=%v want=%v", steps, want)
	}
}

func TestSearchByTitleFallsBackToIMDb(t *testing.T) {
	queries := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/res/downurl/") {
			writeDetailTabs(t, w, r, `{"downlist":null}`, `{"code":200,"panlist":{"url":[]}}`)
			return
		}
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		queries = append(queries, r.URL.Query().Get("q"))
		if r.URL.Query().Get("q") != "tt33332385" {
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"原名","l":{"title":[],"year":[],"d":[],"i":[]}};</script>`))
			return
		}
		_, _ = w.Write([]byte(`<script>_obj.search = {"q":"tt33332385","l":{"title":["Window's Bay"],"year":[2026],"d":["tv"],"i":["window"],"info":[]}};</script>`))
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.SearchByTitle(context.Background(), "原名", "tt33332385")
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || queries[0] != "原名" || queries[1] != "tt33332385" {
		t.Fatalf("查询顺序错误: %#v", queries)
	}
	if result.MatchedBy != "imdb" {
		t.Fatalf("兜底来源错误: %#v", result)
	}
	if len(result.Attempts) != 2 || result.Attempts[0].Method != "title" || result.Attempts[1].Method != "imdb" {
		t.Fatalf("搜索过程记录错误: %#v", result.Attempts)
	}
}

func TestSearchReportsPartialDetailFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"测试","l":{"title":["有效","失败"],"year":[2025,2025],"d":["tv","tv"],"i":["ok","failed"]}};</script>`))
		case "/res/downurl/tv/ok":
			writeDetailTabs(t, w, r, `{"downlist":[]}`, `{"code":200,"panlist":{"url":["https://pan.quark.cn/s/ok"],"type":[2]}}`)
		case "/res/downurl/tv/failed":
			http.Error(w, "temporary", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Search(context.Background(), "测试")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || result.FailedDetails != 1 || len(result.Items) != 1 {
		t.Fatalf("部分失败状态错误: %#v", result)
	}
	if len(result.Attempts) != 1 || result.Attempts[0].Total != 2 || result.Attempts[0].Usable != 1 || result.Attempts[0].Failed != 1 {
		t.Fatalf("部分失败统计错误: %#v", result.Attempts)
	}
}

func TestSearchFailsWhenEveryDetailFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"测试","l":{"title":["失败"],"d":["tv"],"i":["failed"]}};</script>`))
			return
		}
		http.Error(w, "temporary", http.StatusBadGateway)
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Search(context.Background(), "测试"); err == nil || !strings.Contains(err.Error(), "读取观影资源详情失败") {
		t.Fatalf("详情全部失败没有返回明确错误: %v", err)
	}
}

func TestComputeNonces(t *testing.T) {
	challenge := challengeData{ID: "id", Salt: "salt", Diff: 2}
	for nonce := 0; nonce <= challenge.Diff; nonce++ {
		sum := sha256.Sum256([]byte(string(rune('0'+nonce)) + challenge.Salt))
		challenge.Challenge = append(challenge.Challenge, hex.EncodeToString(sum[:]))
	}
	got, err := computeNonces(context.Background(), challenge)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 0 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("nonce 计算错误: %#v", got)
	}
}
func TestNewRejectsQueryAndPath(t *testing.T) {
	for _, raw := range []string{"https://example.com/path", "https://example.com/?x=1", "example.com"} {
		if _, err := New(raw, nil); err == nil {
			t.Fatalf("应拒绝站点地址 %q", raw)
		}
	}
	if _, err := url.Parse("https://example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestDetailRemotePoWPostsVerificationToPowEndpoint(t *testing.T) {
	verified := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.RequestURI() == "/res/downurl/mv/one?tab=bt":
			_, _ = w.Write([]byte(`{"downlist":{"list":{"m":["0123456789abcdef0123456789abcdef01234567"]}}}`))
		case r.URL.RequestURI() == "/res/downurl/mv/one?tab=pan" && !verified:
			_, _ = w.Write([]byte(`<html><title>浏览器安全验证</title><script src="powSolve-test.js"></script>安全验证</html>`))
		case r.URL.Path == "/res/pow" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"N":"11","x":"2","t":1}`))
		case r.URL.Path == "/res/pow" && r.Method == http.MethodPost:
			if err := r.ParseForm(); err != nil || r.Form.Get("y") != "4" || r.Form.Get("action") != "" {
				t.Errorf("远程 PoW 提交内容错误: %v %#v", err, r.Form)
			}
			verified = true
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.RequestURI() == "/res/downurl/mv/one?tab=pan" && verified:
			_, _ = w.Write([]byte(`{"panlist":{"url":["https://115.com/s/test"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var progress []string
	ctx := WithProgress(context.Background(), func(level, message string) {
		if level != "DEBUG" {
			t.Errorf("unexpected progress level: %s", level)
		}
		progress = append(progress, message)
	})
	detail, err := client.fetchDetail(ctx, "mv", "one")
	if err != nil || detail.partial || len(detailLinks(detail)) != 2 {
		t.Fatal(detail, err)
	}
	if !verified {
		t.Fatal("没有提交远程 PoW")
	}
	if len(progress) != 2 || !strings.Contains(progress[0], "开始处理") || !strings.Contains(progress[1], "安全验证通过") {
		t.Fatalf("challenge progress missing: %v", progress)
	}
}

func TestLiveChallengeProtocol(t *testing.T) {
	if os.Getenv("GYING_LIVE_TEST") != "1" {
		t.Skip("set GYING_LIVE_TEST=1 to verify the current public challenge")
	}
	client, err := New(DefaultLiveBaseURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = client.Check(context.Background())
	if err != nil && !errors.Is(err, ErrForbidden) {
		t.Fatalf("安全验证协议失败: %v", err)
	}
}

const DefaultLiveBaseURL = "https://www.xn--wcv59z.com"
