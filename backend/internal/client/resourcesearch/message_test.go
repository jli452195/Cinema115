package resourcesearch

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

func link(text, title, target string) Entity {
	start := strings.Index(text, title)
	return Entity{Type: "text_link", Offset: len(utf16.Encode([]rune(text[:start]))), Length: len(utf16.Encode([]rune(title))), URL: target}
}
func TestResourceMessage(t *testing.T) {
	a := "[动画电影] 你的名字 (2016) {tmdb-372058} 4K REMUX 50.08G"
	b := "[外语电影] 保镖恋人 (2026) {tmdb-1440098} 2160p WEB-DL 14.85G"
	text := "📁 本月剩余次数：735\n资源列表\n🔗 " + a + "\n🔗 " + b + "\n📄 第 1 页"
	first := link(text, a, "https://t.me/resource_bot?start=one")
	result := Parse(Message{ID: 7, Text: text, Entities: []Entity{link(text, b, "https://115cdn.com/s/example?password=abcd"), first, first}})
	if !result.Recognized || result.Empty || result.Remaining == nil || *result.Remaining != 735 || result.Page == nil || *result.Page != 1 || len(result.Items) != 2 {
		t.Fatal("资源列表、额度、页码或去重错误")
	}
	if result.Items[0].Title != a || result.Items[0].TMDBID != "372058" || result.Items[0].Size != "50.08G" || result.Items[1].TMDBID != "1440098" {
		t.Fatal("UTF-16 链接实体或元数据解析错误")
	}
}
func TestEmptyAndInvalidMessage(t *testing.T) {
	result := Parse(Message{Text: "❌ 没有找到资源\n可以点击下方按钮发起悬赏"})
	if !result.Empty || !result.Recognized || len(result.Items) != 0 {
		t.Fatal("未找到资源不能解析成资源列表")
	}
	if Parse(Message{Text: "请求处理中"}).Recognized {
		t.Fatal("处理中消息不应作为搜索完成")
	}
	text := "资源列表\n😀点击"
	valid := link(text, "点击", "https://example.com/resource")
	for _, entity := range []Entity{{Type: "text_link", Offset: -1, Length: 1, URL: valid.URL}, {Type: "text_link", Offset: 6, Length: 1, URL: valid.URL}, {Type: "text_link", Offset: 0, Length: int(^uint(0) >> 1), URL: valid.URL}, {Type: "text_link", Offset: valid.Offset, Length: valid.Length, URL: "javascript:alert(1)"}} {
		if len(Parse(Message{Text: text, Entities: []Entity{entity}}).Items) > 0 {
			t.Fatal("非法偏移或危险链接未过滤")
		}
	}
}

func TestGroupedVersionsAndContinuation(t *testing.T) {
	first := "[日番]\u00a0异国日记 (2026) {tmdb-253476}"
	second := "[日韩电影] 异国日记 (2024)"
	text := "📁 本月剩余次数：\u00a0875\n资源列表\n" + first + "\nREMUX\u00a0·\u00a04K S01E01-E07\nS01E08-E12 · 83.4 GB\nDV · 2160P · 12 GB\n网盘链接\nHDR · 1080P · 4 GB\n链接 · 链接\n" + second + "\n其他 · WEB-DL · 7 GB\nhttps://115.com/s/abcd#\n第\u00a01\u00a0页"
	msg := Message{Text: text}
	for _, title := range []string{first, "REMUX", "DV", "HDR", second, "其他"} {
		e := link(text, title, "")
		e.Type = "bold"
		msg.Entities = append(msg.Entities, e)
	}
	a := link(text, "链接 · 链接", "https://115.com/s/a?password=1234&")
	a.Length = 2
	b := a
	b.Offset += 5
	b.URL = "https://115cdn.com/s/b"
	raw := link(text, "https://115.com/s/abcd#", "")
	raw.Type = "url"
	msg.Entities = append(msg.Entities, b, a, raw, link(text, "网盘链接", "https://115cdn.com/s/one"))
	got := Parse(msg)
	if got.Remaining == nil || *got.Remaining != 875 || got.Page == nil || *got.Page != 1 || len(got.Versions) != 4 || len(got.Items) != 4 {
		t.Fatalf("分组或额度错误: %+v", got)
	}
	v := got.Versions
	if v[0].Links == nil || len(v[0].Links) != 0 || v[0].Spec != "4K S01E01-E07 S01E08-E12" || v[0].Size != "83.4 GB" {
		t.Fatalf("续行或无链版本错误: %+v", v[0])
	}
	if v[1].Links[0].TMDBID != "253476" || v[1].Links[0].Size != "12 GB" || !strings.Contains(v[1].Links[0].Title, "异国日记") {
		t.Fatalf("单链接未继承: %+v", v[1])
	}
	if len(v[2].Links) != 2 || v[2].Links[0].Label != "链接 1" || v[2].Links[0].URL != a.URL || v[2].Links[1].Label != "链接 2" || v[2].Links[1].URL != b.URL {
		t.Fatalf("无名链接错误: %+v", v[2])
	}
	if v[3].TMDBID != "" || got.Items[3].TMDBID != "" || !strings.Contains(got.Items[3].Title, "2024") {
		t.Fatalf("换组未清空编号: %+v", v[3])
	}
}

func TestEpisodeLinksOnlyInheritOneSeason(t *testing.T) {
	for _, tc := range []struct{ spec, prefix string }{{"S01E01-E12 更新至E12", "S01"}, {"S01-S02", ""}, {"S01-02", ""}, {"更新至E12", ""}} {
		msg := Message{Text: "资源列表\n[日番] 正相反的你与我 (2026) {tmdb-12}\n热更 · " + tc.spec + " · 16.39 GB\n"}
		for i := 1; i <= 12; i++ {
			if i > 1 {
				msg.Text += " · "
			}
			name := fmt.Sprintf("E%02d", i)
			msg.Entities = append(msg.Entities, Entity{Offset: len(utf16.Encode([]rune(msg.Text))), Length: 3, Type: "text_link", URL: "https://115.com/s/" + name})
			msg.Text += name
		}
		got := Parse(msg)
		wantItems := 12
		if tc.prefix == "" {
			wantItems = 0
		}
		if got.Remaining != nil || len(got.Versions) != 1 || len(got.Items) != wantItems || len(got.Versions[0].Links) != 12 || got.Versions[0].Size != "16.39 GB" {
			t.Fatalf("分集结果错误: %+v", got)
		}
		for i, item := range got.Versions[0].Links {
			if item.AmbiguousSeason != (tc.prefix == "") {
				t.Fatalf("分集季号判断错误: %+v", item)
			}
			label := fmt.Sprintf("%sE%02d", tc.prefix, i+1)
			if item.Label != label || !strings.Contains(item.Title, label) || item.Size != "" || strings.Contains(item.Title, "E01-E12") || item.TMDBID != "12" {
				t.Fatalf("分集标题或体积错误: %+v", item)
			}
		}
	}
}

func TestLegacySeriesLink(t *testing.T) {
	title := "[欧美剧] 性爱自修室 (2019) {tmdb-81356} 1080P S01-S04 116.63G"
	text := "资源列表\n🔗 " + title
	got := Parse(Message{Text: text, Entities: []Entity{link(text, title, "https://115.com/s/abc")}})
	if len(got.Items) != 1 || got.Items[0].Title != title || got.Items[0].Size != "116.63G" || got.Items[0].TMDBID != "81356" {
		t.Fatal(got)
	}
}
