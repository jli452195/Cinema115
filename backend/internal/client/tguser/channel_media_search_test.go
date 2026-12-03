package tguser

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/gotd/td/tg"
)

func mediaSearchPost(id int, text string) *tg.Message {
	return &tg.Message{ID: id, Date: 1000 + id, PeerID: &tg.PeerChannel{ChannelID: 1}, Message: text}
}

func searchMediaPosts(t *testing.T, target ChannelSearchTarget, posts ...*tg.Message) []ChannelResource {
	t.Helper()
	client, transport := searchFixture(t, 1)
	messages := make([]tg.MessageClass, 0, len(posts))
	for _, post := range posts {
		messages = append(messages, post)
	}
	transport.search = func(context.Context, *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		return &tg.MessagesMessages{Messages: messages}, nil
	}
	result, err := client.SearchChannelsForMedia(context.Background(), target, "", false)
	if err != nil || result.Partial || result.HasMore {
		t.Fatalf("频道搜索返回异常：%+v，错误：%v", result, err)
	}
	return result.Items
}

func TestChannelMediaSearchUsesTitleForIdentityAndFullHeaderForDisplay(t *testing.T) {
	const header = "谷雨 (2026) 谷雨4K DV杜比视界 高码率"
	const episodeHeader = "谷雨 (2026) S01E09 ✨4K WEB-DL AAC"
	post := mediaSearchPost(10, "🎬 "+header+"\n🌟 评分：9.0\n📽 类型：剧情\n📖 简介：\n旧识希望得到保护\nhttps://115.com/s/guyu")
	episode := mediaSearchPost(11, "📺 "+episodeHeader+"\n🌟 评分：9.0\n📽 类型：剧情\n👥 主演：示例\n📖 简介：\n旧识希望得到保护\n💾 大小：869.38 MB\nhttps://115.com/s/guyu-episode")
	structured := mediaSearchPost(12, "✅新片送达–请您检阅\n👤 分享者：示例\n🎬 影视：希望囚徒\n📦 质量：2160p H.265 AAC5.1\n🌐 平台：示例\n📅 年份：2026\n📖 简介：\nhttps://115.com/s/hope-prisoner")

	if items := searchMediaPosts(t, ChannelSearchTarget{Title: "希望", Kind: "movie", Year: 2026}, post, structured); len(items) != 0 {
		t.Fatalf("简介或更长作品名导致了误命中：%+v", items)
	}
	if items := searchMediaPosts(t, ChannelSearchTarget{Title: "谷雨", Kind: "tv", Year: 2026}, post); len(items) != 1 || items[0].Title != header {
		t.Fatalf("作品未匹配或展示标题丢失：%+v", items)
	}
	if items := searchMediaPosts(t, ChannelSearchTarget{Title: "希望囚徒", Kind: "movie", Year: 2026}, structured); len(items) != 1 || items[0].Title != "希望囚徒" {
		t.Fatalf("未使用结构化作品名：%+v", items)
	}
	items := searchMediaPosts(t, ChannelSearchTarget{Title: "谷雨", Kind: "tv", Year: 2026}, episode)
	if len(items) != 1 || items[0].Title != episodeHeader || items[0].Metadata == nil {
		t.Fatalf("单集未匹配或缺少规格：%+v", items)
	}
	meta := items[0].Metadata
	if meta.Episode != "S01E09" || meta.Resolution != "2160p" || meta.Source != "WEB-DL" || meta.Audio != "AAC" || meta.Size != "869.38 MB" {
		t.Fatalf("集数、规格或大小丢失：%+v", meta)
	}
}

func TestChannelMediaSearchAcceptsYearToleranceAndMissingYear(t *testing.T) {
	posts := []*tg.Message{
		mediaSearchPost(15, "希望 (2027)\nhttps://115.com/s/hope-2027"),
		mediaSearchPost(14, "希望 (2026)\nhttps://115.com/s/hope-2026"),
		mediaSearchPost(13, "希望 (2025)\nhttps://115.com/s/hope-2025"),
		mediaSearchPost(12, "希望 (2013)\nhttps://115.com/s/hope-2013"),
		mediaSearchPost(11, "希望\nhttps://115.com/s/hope-unknown-year"),
		mediaSearchPost(10, "影视：希望\n年份：2013\nhttps://115.com/s/hope-year-field"),
	}
	items := searchMediaPosts(t, ChannelSearchTarget{Title: "希望", Kind: "movie", Year: 2026}, posts...)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	slices.Sort(ids)
	if want := []string{"1:11", "1:13", "1:14", "1:15"}; !slices.Equal(ids, want) {
		t.Fatalf("年份过滤返回消息 %v，期望 %v", ids, want)
	}
}

func TestChannelMediaSearchRejectsConflictingWorkEvidence(t *testing.T) {
	target := ChannelSearchTarget{Title: "希望", OriginalTitle: "Hope", Kind: "movie", TMDBID: "1058424", Year: 2026}
	posts := []*tg.Message{
		mediaSearchPost(17, "希望\nhttps://www.themoviedb.org/tv/1058424\nhttps://115.com/s/wrong-kind"),
		mediaSearchPost(16, "希望 (2026) {tmdbid-85007}\nhttps://115.com/s/wrong-id"),
		mediaSearchPost(15, "希望囚徒 (2026) {tmdbid-1058424}\nhttps://115.com/s/bare-id"),
		mediaSearchPost(14, "希望 (2026) S01E01\nhttps://115.com/s/episodic"),
		mediaSearchPost(13, "Hope (2026)\nhttps://115.com/s/original-title"),
		mediaSearchPost(12, "https://www.themoviedb.org/movie/1058424\nhttps://115.com/s/typed-id"),
		mediaSearchPost(11, "希望 (2026)\n简介：附带推荐 https://www.themoviedb.org/tv/123\nhttps://115.com/s/matched-heading\n相关推荐：\n影视：谷雨 (2026)"),
	}
	items := searchMediaPosts(t, target, posts...)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	slices.Sort(ids)
	if want := []string{"1:11", "1:12", "1:13"}; !slices.Equal(ids, want) {
		t.Fatalf("作品冲突过滤返回消息 %v，期望 %v", ids, want)
	}
}

func TestChannelMediaSearchCollectionWordInOriginalTitle(t *testing.T) {
	target := ChannelSearchTarget{Title: "藏品", OriginalTitle: "The Collection", Year: 2012, Kind: "movie"}
	post := mediaSearchPost(10, "影视：藏品 (The Collection) (2012)\nhttps://115.com/s/the-collection")
	items := searchMediaPosts(t, target, post)
	if len(items) != 1 || len(items[0].Links) != 1 {
		t.Fatalf("单部电影未匹配：%+v", items)
	}
}

func TestChannelMediaSearchRetainsOnlyMatchingED2KFiles(t *testing.T) {
	const targetLink = "ed2k://|file|希望.2026.2160p.mkv|123|0123456789abcdef0123456789abcdef|/"
	const otherLink = "ed2k://|file|谷雨.2026.1080p.mkv|456|fedcba9876543210fedcba9876543210|/"
	post := mediaSearchPost(10, otherLink+"\n"+targetLink)
	items := searchMediaPosts(t, ChannelSearchTarget{Title: "希望", Kind: "movie", Year: 2026}, post)
	if len(items) != 1 || len(items[0].Links) != 1 || items[0].Links[0].Type != "ed2k" || items[0].Links[0].URL != targetLink {
		t.Fatalf("纯 ED2K 帖未按文件作品筛选：%+v", items)
	}
}

func TestChannelMediaSearchKeepsOnlyAttributableCollectionSources(t *testing.T) {
	const anchorURL = "https://telegra.ph/hope-anchor"
	const neighborURL = "https://telegra.ph/hope-neighbor"
	const buttonURL = "https://telegra.ph/hope-button"
	const oneWorkURL = "https://telegra.ph/hope-film"
	collection := mediaSearchPost(11, "📦 影视合集\nhttps://115.com/s/all-works\nhttps://telegra.ph/all-works\n"+
		"🎬 希望（2026）\n"+neighborURL+"\n\n🎬 谷雨（2026）\nhttps://telegra.ph/guyu\n\n希望 (2026)")
	anchor := "希望 (2026)"
	collection.Entities = []tg.MessageEntityClass{&tg.MessageEntityTextURL{
		Offset: len(utf16.Encode([]rune(collection.Message[:strings.Index(collection.Message, anchor)]))),
		Length: len(utf16.Encode([]rune(anchor))),
		URL:    anchorURL,
	}}
	collection.ReplyMarkup = &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButtonClass{
		&tg.KeyboardButtonURL{Text: "希望", URL: buttonURL},
		&tg.KeyboardButtonURL{Text: "谷雨", URL: "https://telegra.ph/other-button"},
		&tg.KeyboardButtonURL{Text: "全部资源", URL: "https://telegra.ph/all-button"},
	}}}}
	standalone := mediaSearchPost(10, "🎬 希望 (2026)\n"+oneWorkURL)
	mixed := mediaSearchPost(12, "影视：希望 (2026)\nhttps://115.com/s/first-work\n影视：谷雨 (2026)\nhttps://115.com/s/second-work")
	items := searchMediaPosts(t, ChannelSearchTarget{Title: "希望", Kind: "movie", Year: 2026}, collection, standalone, mixed)
	if len(items) != 2 {
		t.Fatalf("合集或单作品帖缺失：%+v", items)
	}
	want := map[string][]string{
		"1:10": {oneWorkURL},
		"1:11": {anchorURL, buttonURL, neighborURL},
	}
	for _, item := range items {
		if len(item.Links) != 0 {
			t.Fatalf("通用分享混入了作品结果：%+v", item.Links)
		}
		urls := make([]string, 0, len(item.Sources))
		for _, source := range item.Sources {
			if source.Type != "telegraph" {
				t.Fatalf("返回了非 Telegraph 资源：%+v", source)
			}
			urls = append(urls, source.URL)
		}
		slices.Sort(urls)
		expected, ok := want[item.ID]
		if !ok || !slices.Equal(urls, expected) {
			t.Fatalf("消息 %s 的作品归属链接为 %v，期望 %v", item.ID, urls, expected)
		}
		delete(want, item.ID)
	}
}

func TestChannelMediaSearchPaginatesAfterFilteringEntirePage(t *testing.T) {
	client, transport := searchFixture(t, 1)
	transport.search = func(_ context.Context, req *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		switch req.OffsetID {
		case 0:
			messages := channelMessages(1, 40, 20)
			for _, message := range messages {
				message := message.(*tg.Message)
				message.Message += "\n简介：希望得到保护"
			}
			return &tg.MessagesChannelMessages{Count: 21, Messages: messages}, nil
		case 21:
			return &tg.MessagesChannelMessages{Count: 21, Messages: []tg.MessageClass{
				mediaSearchPost(20, "希望 (2026)\nhttps://115.com/s/hope-next-page"),
			}}, nil
		default:
			return nil, fmt.Errorf("意外的原始消息偏移量：%d", req.OffsetID)
		}
	}
	target := ChannelSearchTarget{Title: "希望", Kind: "movie", Year: 2026}
	first, err := client.SearchChannelsForMedia(context.Background(), target, "", false)
	if err != nil || first.Partial || len(first.Items) != 0 || !first.HasMore || first.Cursor == "" {
		t.Fatalf("过滤后的空页丢失了游标：%+v，错误：%v", first, err)
	}
	next, err := client.SearchChannelsForMedia(context.Background(), target, first.Cursor, false)
	if err != nil || next.Partial || len(next.Items) != 1 || next.Items[0].ID != "1:20" || next.HasMore {
		t.Fatalf("未沿原始消息偏移取到后页结果：%+v，错误：%v", next, err)
	}
}
