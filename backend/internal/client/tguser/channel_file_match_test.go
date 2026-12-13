package tguser

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gotd/td/tg"
)

var smartphoneTarget = ChannelSearchTarget{Title: "带着智能手机闯荡异世界", OriginalTitle: "異世界はスマートフォンとともに。", Kind: "tv", Year: 2017, TMDBID: "72505"}

const smartphoneTitle = "🎬 剧名：带着智能手机闯荡异世界（2017）\n"
const smartphoneHeader = smartphoneTitle + "📺 质量：1080p · SDR\n📁 文件：第 1 季 · 第 2 集\n💾 大小：4.8 GB\n🎞 TMDB ID：72505\n🏷 标签：#动画 #动作冒险\n📝 简介：作品介绍\n🔗 链接："
const smartphoneFile = "In.Another.World.with.My.Smartphone.S01E02.2017.1080p.BluRay.Remux.AVC.FLAC.2.0.2Audio.mkv"

func channelTestFile(name string) string {
	return "ed2k://|file|" + name + "|1073741824|0123456789abcdef0123456789abcdef|/"
}

func TestChannelPostFileInheritance(t *testing.T) {
	for _, name := range []string{smartphoneFile, "Isekai.wa.Smartphone.to.Tomo.ni.S01E02.mkv", "Isekai.Smartphone.02.mkv", "[字幕组] 异世界手机 [02].mkv", "异世界手机侠.02.mkv", "S01E02.mkv", "02.mkv", "第02集.mkv", "[字幕组][02][1080p].mkv", "02.BDrip.1080p.mkv"} {
		t.Run(name, func(t *testing.T) {
			msg := mediaSearchPost(1, smartphoneHeader+channelTestFile(name))
			item, ok := channelMessageForTarget(msg, Channel{ID: "1"}, smartphoneTarget)
			if !ok || len(item.Links) != 1 || item.Links[0].File.Name != name || item.Metadata == nil || item.Metadata.Episode != "S01E02" || item.Metadata.Size != "1 GiB" || item.Metadata.Resolution != "1080p" || item.Metadata.DynamicRange != "SDR" {
				t.Errorf("继承错误：%v %+v", ok, item.Metadata)
			}
		})
	}
	first := strings.Replace(smartphoneHeader, "第 2 集", "第 1 集", 1) + channelTestFile(strings.Replace(smartphoneFile, "E02", "E01", 1))
	item, ok := channelMessageForTarget(mediaSearchPost(2, first), Channel{ID: "1"}, smartphoneTarget)
	if !ok || item.Metadata == nil || item.Metadata.Episode != "S01E01" {
		t.Fatalf("首集丢失：%+v", item.Metadata)
	}
}

func TestChannelPostFileBoundaries(t *testing.T) {
	for _, tc := range []struct {
		header, name string
		want         bool
	}{
		{smartphoneTitle, "02.mkv", true}, {smartphoneTitle, smartphoneFile, false},
		{smartphoneTitle + "文件：S1E2\n", smartphoneFile, true},
		{smartphoneTitle + "简介：\n文件：S1E2\n", smartphoneFile, false},
		{smartphoneTitle + "TMDB ID：72505\n", smartphoneFile, false},
		{"动漫合集\n" + smartphoneHeader, smartphoneFile, false},
		{smartphoneHeader + "\n相关推荐：\n", smartphoneFile, false},
		{smartphoneHeader, "另一部动画.S01E02.mkv", false},
		{smartphoneHeader, "带着智能手机闯荡异世界外传.S01E02.mkv", false},
		{smartphoneHeader, "Isekai.S02E02.mkv", false},
		{smartphoneHeader, "Isekai.S01E03.mkv", false},
		{smartphoneHeader, "S01E03.mkv", false},
		{smartphoneHeader, "03.mkv", false},
		{smartphoneHeader, "Isekai.S01E02-E04.mkv", false},
		{smartphoneHeader, "Isekai.S01E02.2010.mkv", false},
		{smartphoneHeader, "Isekai.S01E02.[tmdbid-42].mkv", false},
		{strings.Replace(smartphoneHeader, "72505", "42", 1), "带着智能手机闯荡异世界.S01E02.mkv", false},
		{strings.Replace(smartphoneHeader, "第 2 集", "第 2 集\n季集：S01E05", 1), smartphoneFile, false},
		{smartphoneHeader + "\nhttps://115.com/s/other\n", smartphoneFile, false},
	} {
		item, _ := channelMessageForTarget(mediaSearchPost(1, tc.header+channelTestFile(tc.name)), Channel{ID: "1"}, smartphoneTarget)
		got := false
		for _, link := range item.Links {
			got = got || link.File != nil
		}
		if got != tc.want {
			t.Errorf("%q %s: 文件保留=%v", tc.header, tc.name, got)
		}
	}
}

func TestChannelPostFileOriginalScope(t *testing.T) {
	// 另一个文件藏在按钮里，不能先过滤再把单集帖子套到剩下的陌生作品上。
	msg := mediaSearchPost(1, smartphoneHeader+channelTestFile(smartphoneFile))
	msg.ReplyMarkup = &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButtonClass{&tg.KeyboardButtonURL{Text: "其他", URL: channelTestFile("其他作品.S01E03.mkv")}}}}}
	if _, ok := channelMessageForTarget(msg, Channel{ID: "1"}, smartphoneTarget); ok {
		t.Fatal("多作品帖子不可继承")
	}
	msg.Message = smartphoneHeader + channelTestFile("带着智能手机闯荡异世界.S01E06.2160p.mkv")
	item, ok := channelMessageForTarget(msg, Channel{ID: "1"}, smartphoneTarget)
	if !ok || len(item.Links) != 1 || item.Metadata == nil || item.Metadata.Episode != "S01E06" || item.Metadata.Resolution != "2160p" || item.Metadata.DynamicRange != "" {
		t.Fatalf("部分过滤后错误继承：%+v", item.Metadata)
	}
	msg.ReplyMarkup = nil
	item, ok = channelMessageForTarget(msg, Channel{ID: "1"}, smartphoneTarget)
	if !ok || item.Metadata == nil || item.Metadata.Episode != "S01E06" || item.Metadata.Resolution != "2160p" || item.Metadata.DynamicRange != "SDR" {
		t.Fatalf("未优先使用文件事实：%+v", item.Metadata)
	}
}

func TestChannelStrongPostWithKnownTranslations(t *testing.T) {
	index := channelFileNames(context.Background(), smartphoneTarget, func(context.Context, string, int) ([]string, error) {
		return []string{"In Another World with My Smartphone"}, nil
	})
	matcher := channelMediaMatcher{target: smartphoneTarget, aliases: func() *channelNameIndex { return index }}
	for name, want := range map[string]bool{
		"带着智能手机闯荡异世界.02.mkv":                                   true,
		"In.Another.World.with.My.Smartphone.02.mkv":           true,
		"Isekai.wa.Smartphone.to.Tomo.ni.S01E02.mkv":           true,
		"Other.Show.S01E02.mkv":                                false,
		"In.Another.World.with.My.Smartphone.Extra.S01E02.mkv": false,
		"In.Another.World.with.My.Smartphone.03.mkv":           false,
	} {
		_, ok := matcher.message(mediaSearchPost(1, smartphoneHeader+channelTestFile(name)), Channel{ID: "1"})
		if ok != want {
			t.Errorf("%s: 文件保留=%v", name, ok)
		}
	}
}

func TestChannelConflictingHeaderDoesNotSupplyEpisode(t *testing.T) {
	links := []ChannelLink{{Type: "ed2k", File: &ChannelFile{Name: "带着智能手机闯荡异世界.mkv", SizeBytes: "1024"}}}
	meta := channelMetadata("带着智能手机闯荡异世界 S01E01", "文件：第 1 季 · 第 2 集", links)
	if meta == nil || meta.Episode != "" {
		t.Fatalf("冲突的标题和文件字段不应补集号：%+v", meta)
	}
}

func TestChannelFileTranslationsOnceAcrossPages(t *testing.T) {
	c, transport := searchFixture(t, 2)
	var calls atomic.Int32
	names := func(ctx context.Context, kind string, id int) ([]string, error) {
		calls.Add(1)
		if kind != "tv" || id != 72505 {
			return nil, errors.New("作品身份错误")
		}
		return []string{"In Another World with My Smartphone", "异世界手机侠"}, nil
	}
	transport.search = func(_ context.Context, req *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		id := req.Peer.(*tg.InputPeerChannel).ChannelID
		rows := channelMessages(id, 40, 20)
		if req.OffsetID > 0 {
			rows = channelMessages(id, 20, 1)
		}
		for i, row := range rows {
			file := smartphoneFile
			if i%2 != 0 {
				file = "异世界手机侠.S01E02.mkv"
			}
			row.(*tg.Message).Message = smartphoneTitle + channelTestFile(file)
		}
		return &tg.MessagesChannelMessages{Count: 21, Messages: rows}, nil
	}
	cursor := ""
	for _, count := range []int{40, 42} {
		r, err := c.SearchChannelsForMediaWithNames(context.Background(), smartphoneTarget, cursor, false, names)
		if err != nil || len(r.Items) != count || calls.Load() != 1 {
			t.Fatalf("译名核验：错误=%v，保留=%d，查询=%d", err, len(r.Items), calls.Load())
		}
		cursor = r.Cursor
	}
}

func TestChannelFileTranslationFailureIsOptional(t *testing.T) {
	c, transport := searchFixture(t, 1)
	var calls atomic.Int32
	lookup := func(context.Context, string, int) ([]string, error) {
		calls.Add(1)
		return nil, context.DeadlineExceeded
	}
	for i, filename := range []string{"带着智能手机闯荡异世界.S01E02.mkv", smartphoneFile} {
		transport.search = func(context.Context, *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
			return &tg.MessagesMessages{Messages: []tg.MessageClass{mediaSearchPost(1, smartphoneHeader+channelTestFile(filename))}}, nil
		}
		r, err := c.SearchChannelsForMediaWithNames(context.Background(), smartphoneTarget, "", true, lookup)
		if err != nil || len(r.Items) != 1 || calls.Load() != int32(i) || r.Partial {
			t.Fatalf("%s: 译名请求不应影响正常搜索：%v，保留=%d，查询=%d", filename, err, len(r.Items), calls.Load())
		}
	}
}

func TestChannelNumberedBatchOnlySharesCommonSpecs(t *testing.T) {
	head := smartphoneTitle + "质量：1080p SDR\n大小：60 GB\n"
	files := channelTestFile("01.mkv") + "\n" + strings.Replace(channelTestFile("02.mkv"), "0123456789abcdef", "1123456789abcdef", 1)
	item, ok := channelMessageForTarget(mediaSearchPost(1, head+files), Channel{ID: "1"}, smartphoneTarget)
	if !ok || len(item.Links) != 2 || item.Metadata != nil {
		t.Fatalf("多集文件丢失或规格放错层级：%+v", item)
	}
	for i, link := range item.Links {
		m := link.Metadata
		if m == nil || m.Resolution != "1080p" || m.Size != "1 GiB" || m.Season != nil || m.EpisodeNumber == nil || *m.EpisodeNumber != i+1 {
			t.Fatalf("多集文件规格错误：%+v", m)
		}
	}
	if _, ok := channelMessageForTarget(mediaSearchPost(1, head+files+"\n"+channelTestFile("其他作品.S01E03.mkv")), Channel{ID: "1"}, smartphoneTarget); ok {
		t.Fatal("混合文件不可沿用纯编号批次策略")
	}
}
