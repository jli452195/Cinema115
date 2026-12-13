package tguser

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

func TestChannelShareBeforeTitle(t *testing.T) {
	target := ChannelSearchTarget{Title: "宇宙闪烁请注意", Kind: "tv", Year: 2025, TMDBID: "309100"}
	const link = "https://115cdn.com/s/series"
	const title = "宇宙闪烁请注意 (2025)[tmdbid-309100]"
	for _, text := range []string{
		"【国综】\n" + link + "\n" + title,
		"【综艺】\n" + link + "\n宇宙闪烁请注意[tmdbid-309100]",
		link + "\n剧名：宇宙闪烁请注意（2025）\nTMDB ID：309100",
		"【国综】\n" + title + "\n" + link,
	} {
		item, ok := channelMessageForTarget(mediaSearchPost(1, text+"\n访问码：ab12\n更新至6集 4K"), Channel{ID: "1"}, target)
		if !ok || len(item.Links) != 1 || !strings.Contains(item.Links[0].URL, "password=ab12") || !strings.HasPrefix(item.Title, target.Title) {
			t.Errorf("未识别后置标题或访问码：%q", text)
		}
	}
	for _, text := range []string{
		"【电影】\n" + link + "\n" + title,
		"【国综】\n" + link + "\n宇宙闪烁请注意[tmdbid-42]",
		link + "\n其他节目[tmdbid-309100]",
		link + "\n简介：\n" + title,
		link + "\n相关推荐：\n" + title,
		link + "\n" + title + "\nhttps://115.com/s/second",
		link + "\n" + title + "\n影视：别的剧",
		"剧名：宇宙闪烁请注意\nTMDB_ID: 42\n" + link,
		"剧名：宇宙闪烁请注意\nTMDB ID：42\n" + link,
	} {
		if _, ok := channelMessageForTarget(mediaSearchPost(1, text), Channel{ID: "1"}, target); ok {
			t.Errorf("错误绑定分享：%q", text)
		}
	}
}

func TestChannelED2KSeasonYearNeedsConfirmedWork(t *testing.T) {
	target := ChannelSearchTarget{Title: "宇宙闪烁请注意", Kind: "tv", Year: 2025, TMDBID: "309100"}
	const header = "🎬 剧名：宇宙闪烁请注意（2025）\n📺 质量：2160p · SDR\n📁 文件：第 2 季 · 第 4 集\n"
	const id = "🎞 TMDB ID：309100\n"
	const body = "🏷 标签：真人秀\n🔗 链接：ed2k://|file|宇宙闪烁请注意.Wander.Together.S02E04.2026.2160p.iQIYI.WEB-DL.H265.DDP5.1.mkv|123|0123456789abcdef0123456789abcdef|/"
	for _, tc := range []struct {
		field, episode string
		ok             bool
	}{
		{id, "S02E04.2026", true}, {id, "S03E04.2027", true}, {"", "S03E04.2027", false},
		{id, "S01E04.2027", false}, {id, "S03E04.2019", false}, {id, "(2018).S03E04", false},
		{"TMDB ID: 42\n", "S02E04.2026", false}, {id, "S02E04.2026.[tmdbid-42]", false},
	} {
		msg := mediaSearchPost(1, header+tc.field+strings.Replace(body, "S02E04.2026", tc.episode, 1))
		item, ok := channelMessageForTarget(msg, Channel{ID: "1"}, target)
		if ok != tc.ok || ok && (len(item.Links) != 1 || item.Metadata == nil || !strings.HasPrefix(tc.episode, item.Metadata.Episode) || item.Metadata.EpisodeNumber == nil || *item.Metadata.EpisodeNumber != 4) {
			t.Errorf("%+v，实际保留=%t，规格=%+v", tc, ok, item.Metadata)
		}
	}
}

func TestTelegraphChannelReleaseTitles(t *testing.T) {
	target := ChannelSearchTarget{Title: "宇宙闪烁请注意", Kind: "tv", Year: 2025, TMDBID: "309100"}
	for _, title := range []string{"宇宙闪烁请注意 s01e01-e09", "宇宙闪烁请注意 S02E04", "宇宙闪烁请注意 (2025-12-27)", "宇宙闪烁请注意 s01e01-e09 (2025-12-27)", "宇宙闪烁请注意 (2025) S01E01-E09 [tmdbid-309100]"} {
		page := telegraphFixture(title, []any{telegraphTestNode("p", telegraphShareAnchor("https://115cdn.com/s/series?password=abcd", "查看链接"))})
		result, err := parseTelegraph(context.Background(), page, target, nil)
		if err != nil || len(result.ShareGroups) != 1 || len(result.ShareGroups[0].Links) != 1 || len(result.Groups) != 0 {
			t.Errorf("%s：分享清单未通过：%v", title, err)
		}
	}
	for _, title := range []string{"宇宙闪烁请注意 S01E01-E09 花絮", "宇宙闪烁请注意 续集 S01E01-E09", "宇宙闪烁请注意 S01E01-E09 (2018-12-27)", "宇宙闪烁请注意 S02E04 TMDB ID：42", "宇宙闪烁请注意 第五季 幕后纪录片"} {
		if matchesTelegraphTestTitle(title, target) {
			t.Errorf("不应识别：%s", title)
		}
	}
	for _, tc := range []struct {
		work, title string
		ok          bool
	}{
		{"海军罪案调查处", "海军罪案调查处 第23季 更新至3集 1080P AMZN源 深影字幕组翻译字幕【6.98GB】", true},
		{"海军罪案调查处", "反贪风暴 (2014)", false},
		{"海军罪案调查处", "海军罪案调查处：纽约 第1季", false},
		{"怪奇物语", "怪奇物语 第五季 1-4 1080", true},
		{"怪奇物语", "怪奇物语 第五季 2160P SDR", true},
		{"怪奇物语", "怪奇物语：1985故事集 第2季", false},
		{"怪奇物语", "致命弯道 (2003)", false},
	} {
		if matchesTelegraphTestTitle(tc.title, ChannelSearchTarget{Title: tc.work, Kind: "tv"}) != tc.ok {
			t.Errorf("清单识别结果不符：%s", tc.title)
		}
	}
	target.Kind = "movie"
	if matchesTelegraphTestTitle("宇宙闪烁请注意 s01e01-e09", target) {
		t.Fatal("同名电影不能接收剧集清单")
	}
}

func TestTelegraphSkipsConflictingFileIDBeforeDeduplication(t *testing.T) {
	target := ChannelSearchTarget{Title: "怪奇物语", Kind: "tv", TMDBID: "66732"}
	wrong := strings.Replace(channelED2K, "movie 1080p", "怪奇物语.S01E01.[tmdbid-42]", 1)
	right := strings.Replace(wrong, "tmdbid-42", "tmdbid-66732", 1)
	page := telegraphFixture(target.Title, []any{telegraphTestNode("p", wrong), telegraphTestNode("p", right)})
	result, err := parseTelegraph(context.Background(), page, target, nil)
	if err != nil || len(result.Groups) != 1 || len(result.Groups[0].Links) != 1 || result.Groups[0].Links[0].URL != right {
		t.Fatalf("清单中编号冲突的文件不应占用去重位置：%+v %v", result, err)
	}
}

func TestChannelRefreshSkipsIDQueryAfterHit(t *testing.T) {
	c, transport := searchFixture(t, 1)
	target := ChannelSearchTarget{Title: "怪奇物语", Kind: "tv", TMDBID: "66732"}
	transport.search = func(_ context.Context, req *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		if req.Q != target.Title {
			return nil, errors.New("命中后不应补查编号")
		}
		return &tg.MessagesMessages{Messages: []tg.MessageClass{mediaSearchPost(10, "https://www.themoviedb.org/tv/66732\nhttps://115.com/s/one\nhttps://115.com/s/two")}}, nil
	}
	result, err := c.SearchChannelsForMedia(context.Background(), target, "", true)
	if err != nil || result.IDQueries != 0 || len(result.Items) != 1 || len(result.Items[0].Links) != 2 {
		t.Fatalf("结构化标题后的多个分享应保留且无需补查：%+v %v", result, err)
	}
}

func TestChannelRefreshIDQueryKeepsTargetAndPagination(t *testing.T) {
	c, transport := searchFixture(t, 1)
	target := ChannelSearchTarget{Title: "怪奇物语", OriginalTitle: "Stranger Things", Kind: "tv", Year: 2016, TMDBID: "66732"}
	var queries []string
	transport.search = func(_ context.Context, req *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		queries = append(queries, req.Q)
		if req.Q == target.Title {
			return &tg.MessagesMessages{Messages: []tg.MessageClass{mediaSearchPost(99, "其他作品\nhttps://115.com/s/unrelated")}}, nil
		}
		if req.Q != target.TMDBID {
			return nil, errors.New("非预期的搜索词")
		}
		if req.OffsetID == 0 {
			rows := channelMessages(1, 40, 20)
			rows[0] = mediaSearchPost(40, "Stranger Things (2016) [tmdbid-66732]\nhttps://115.com/s/original")
			rows[1] = mediaSearchPost(39, "另一部作品 [tmdbid-66732]\nhttps://115.com/s/other")
			return &tg.MessagesChannelMessages{Count: 21, Messages: rows}, nil
		}
		if req.OffsetID != 21 {
			return nil, errors.New("编号搜索分页位置错误")
		}
		return &tg.MessagesMessages{Messages: []tg.MessageClass{mediaSearchPost(20, "怪奇物语\nhttps://115.com/s/next")}}, nil
	}
	first, err := c.SearchChannelsForMedia(context.Background(), target, "", false)
	if err != nil || !first.HasMore || first.AutoNext != "id" || first.Scanned != 1 || first.Filtered != 1 || len(queries) != 1 {
		t.Fatalf("片名已查完，应安排独立的编号补查：%v %v", queries, err)
	}
	refreshed, err := c.SearchChannelsForMedia(context.Background(), target, "", true)
	if err != nil || refreshed.AutoNext != "id" || refreshed.Cursor == first.Cursor || len(queries) != 2 {
		t.Fatalf("刷新没有重建补查进度：%+v %v", refreshed, err)
	}
	refreshed, err = c.SearchChannelsForMedia(context.Background(), target, refreshed.Cursor, false)
	if err != nil || !refreshed.HasMore || len(refreshed.Items) != 1 || refreshed.Items[0].ID != "1:40" {
		t.Fatalf("补查结果错误：%+v %v", refreshed, err)
	}
	next, err := c.SearchChannelsForMedia(context.Background(), target, refreshed.Cursor, false)
	if err != nil || next.HasMore || len(next.Items) != 2 || next.Scanned != 22 || next.Filtered != 20 || next.IDQueries != 2 || !slices.Equal(queries, []string{target.Title, target.Title, target.TMDBID, target.TMDBID}) {
		t.Fatalf("分页或统计错误：%+v %v %v", next, queries, err)
	}
}
