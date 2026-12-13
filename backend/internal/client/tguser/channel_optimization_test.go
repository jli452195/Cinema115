package tguser

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestChannelTitleSearchBudgetAndResume(t *testing.T) {
	c, tr := searchFixture(t, 1)
	target := ChannelSearchTarget{Title: "天天向上", Kind: "tv", TMDBID: "136377", Year: 2008}
	var offsets []int
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		offsets = append(offsets, r.OffsetID)
		if r.Q == target.TMDBID {
			return &tg.MessagesMessages{}, nil
		}
		start := r.OffsetID - 1
		if r.OffsetID == 0 {
			start = 100
		}
		return &tg.MessagesChannelMessages{Count: 100, Messages: channelMessages(1, start, 20)}, nil
	}
	var cursor string
	for i, want := range []string{"more", "more", "id", "", ""} {
		res, err := c.SearchChannelsForMedia(context.Background(), target, cursor, false)
		if err != nil || !res.HasMore || res.Cursor == "" || res.AutoNext != want || res.Filtered != res.Unverified || len(offsets) != i+1 {
			t.Fatalf("第%d批：%+v %v", i, res, err)
		}
		replay, err := c.SearchChannelsForMedia(context.Background(), target, cursor, false)
		if err != nil || !replay.Cached || replay.Cursor != res.Cursor || replay.AutoNext != want || len(offsets) != i+1 {
			t.Fatalf("重试跳页：%+v %v", replay, err)
		}
		cursor = res.Cursor
	}
	if !slices.Equal(offsets, []int{0, 81, 61, 0, 41}) {
		t.Fatalf("编号补查影响片名进度：%v", offsets)
	}
}

func TestChannelTitleStopsAfterHitOrLimit(t *testing.T) {
	for _, limited := range []bool{false, true} {
		c, tr := searchFixture(t, 1)
		target := ChannelSearchTarget{Title: "乱马½", Year: 1989, Kind: "tv", TMDBID: "57706"}
		tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
			rows := channelMessages(1, 100, 20)
			rows[0] = mediaSearchPost(100, "乱马½ 更新至17集 [2024] 中文字幕 1080p\nhttps://115.com/s/new")
			if r.OffsetID != 0 {
				if limited {
					return nil, &tgerr.Error{Type: "FLOOD_WAIT", Argument: 30}
				}
				rows = channelMessages(1, 80, 20)
				rows[0] = mediaSearchPost(80, "乱马½ (1989)\nhttps://telegra.ph/episode-list")
			}
			return &tg.MessagesChannelMessages{Count: 60, Messages: rows}, nil
		}
		first, err := c.SearchChannelsForMedia(context.Background(), target, "", false)
		if err != nil || first.AutoNext != "more" || first.Conflicts != 1 || first.Unverified != 19 {
			t.Fatalf("首批未正确区分年份：%+v %v", first, err)
		}
		second, err := c.SearchChannelsForMedia(context.Background(), target, first.Cursor, false)
		if err != nil || second.AutoNext != "" || !second.HasMore || second.Partial != limited || (second.RetryAt != nil) != limited || (!limited && len(second.Items) != 1) {
			t.Fatalf("未在命中或限流后停止：%+v %v", second, err)
		}
	}
}

func TestChannelShareVersionEvidence(t *testing.T) {
	target := ChannelSearchTarget{Title: "哆啦A梦", Year: 2005, Kind: "tv", TMDBID: "65733"}
	const share = "https://115.com/s/sample"
	const header = share + "\n哆啦A梦 (2005)"
	matcher := channelMediaMatcher{target: target, ambiguous: func() bool { return true }}
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"哆啦A梦 (2005) 外传\n" + share, false},
		{"哆啦A梦 (2005) 剧场版 4K\n" + share, false},
		{"哆啦A梦 (2005) 重制版 1080p\n" + share, false},
		{"哆啦A梦 (2005) 续集\n" + share, false},
		{header, true}, {share + "\n哆啦A梦（2005） 国语版 中文字幕 1080p", true},
		{share + "\n哆啦A梦 2005", true},
		{share + "\n哆啦A梦 (1979)", false}, {share + "\n哆啦A梦 (2006)", false}, {share + "\n哆啦A梦", false},
		{header + " 外传", false}, {header + " 重制版 4K", false}, {header + "\nhttps://115.com/s/other", false},
		{header + "\n" + channelTestFile("Other.S01E01.mkv"), false},
		{"名称：哆啦A梦\n" + share, false}, {"名称：哆啦A梦\nTMDB ID: 65733\n" + share, true},
		{"名称：哆啦A梦\n" + channelTestFile("哆啦A梦.S01E01.mkv"), false},
		{"名称：哆啦A梦\n" + channelTestFile("哆啦A梦.2005.S01E01.mkv"), true},
		{"哆啦A梦 更新至17集 [2005] 中文字幕 1080p\n" + share, true},
		{"哆啦A梦 外传 更新至17集 [2005] 中文字幕 1080p\n" + share, false},
	} {
		if _, ok := matcher.message(mediaSearchPost(1, tc.text), Channel{ID: "1"}); ok != tc.ok {
			t.Errorf("版本核验不符：%s，实际 %t", tc.text, ok)
		}
	}
	msg := mediaSearchPost(1, header)
	msg.ReplyMarkup = &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButtonClass{&tg.KeyboardButtonURL{URL: "https://115.com/s/hidden"}}}}}
	if _, ok := matcher.message(msg, Channel{ID: "1"}); ok {
		t.Error("按钮中另有分享时不能认领后置标题")
	}
}

func TestChannelAmbiguityLookupSharedAcrossPages(t *testing.T) {
	c, tr := searchFixture(t, 3)
	target := ChannelSearchTarget{Title: "哆啦A梦", Year: 1979, Kind: "tv", TMDBID: "57911"}
	var calls atomic.Int32
	lookup := ChannelMediaLookup{Ambiguous: func(context.Context, ChannelSearchTarget) (bool, error) { calls.Add(1); return true, nil }}
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		rows := channelMessages(r.Peer.(*tg.InputPeerChannel).ChannelID, 100, 20)
		rows[0].(*tg.Message).Message = "名称：哆啦A梦\nhttps://115.com/s/unknown"
		return &tg.MessagesMessages{Messages: rows}, nil
	}
	first, err := c.SearchChannelsWithLookup(context.Background(), target, "", false, lookup)
	if err != nil || first.AutoNext != "id" || len(first.Items) > 0 {
		t.Fatalf("错误认领无年份分享：%+v %v", first, err)
	}
	second, err := c.SearchChannelsWithLookup(context.Background(), target, first.Cursor, false, lookup)
	if err != nil || second.HasMore || len(second.Items) > 0 || calls.Load() != 1 || second.IDQueries != 3 {
		t.Fatalf("同名核验未复用：%+v %v，查询 %d 次", second, err, calls.Load())
	}
}
