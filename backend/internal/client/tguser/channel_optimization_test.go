package tguser

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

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
	var phases []string
	lookup := ChannelMediaLookup{Progress: func(stage string) { phases = append(phases, stage) }}
	for i, queries := range []int{4, 1} {
		want := len(offsets) + queries
		res, err := c.SearchChannelsWithLookup(context.Background(), target, cursor, false, lookup)
		if err != nil || !res.HasMore || res.Cursor == "" || res.Queries != queries || res.Filtered != res.Unverified || len(offsets) != want || tr.statusCalls != i+1 {
			t.Fatalf("第%d批：%+v %v", i, res, err)
		}
		replay, err := c.SearchChannelsForMedia(context.Background(), target, cursor, false)
		if err != nil || !replay.Cached || replay.Cursor != res.Cursor || len(offsets) != want || tr.statusCalls != i+1 {
			t.Fatalf("重试跳页：%+v %v", replay, err)
		}
		cursor = res.Cursor
	}
	if !slices.Equal(phases, []string{"more", "more", "id"}) {
		t.Fatalf("进度错误：%v", phases)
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
		second, err := c.SearchChannelsForMedia(context.Background(), target, "", false)
		if err != nil || second.Conflicts != 1 || second.Unverified < 19 || second.Queries != 2 || tr.statusCalls != 1 || !second.HasMore || second.Partial != limited || (second.RetryAt != nil) != limited || (!limited && len(second.Items) != 1) {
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
	second, err := c.SearchChannelsWithLookup(context.Background(), target, "", false, lookup)
	if err != nil || second.HasMore || len(second.Items) > 0 || calls.Load() != 1 || second.IDQueries != 3 {
		t.Fatalf("同名核验未复用：%+v %v，查询 %d 次", second, err, calls.Load())
	}
}

func TestChannelIDProbeBudget(t *testing.T) {
	c, tr := searchFixture(t, 1)
	target := ChannelSearchTarget{Title: "天天向上", Kind: "tv", Year: 2008, TMDBID: "136377"}
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		if r.Q == target.Title {
			return &tg.MessagesMessages{Messages: channelMessages(1, 100, 20)}, nil
		}
		if r.Q == "136377" {
			return &tg.MessagesMessages{Messages: []tg.MessageClass{mediaSearchPost(1, "天天向上 (2008)\nhttps://115.com/s/test")}}, nil
		}
		return &tg.MessagesMessages{}, nil
	}
	for _, id := range []string{"1", "1", "1", "2", "3"} {
		t1 := target
		t1.TMDBID = id
		res, err := c.SearchChannelsForMedia(context.Background(), t1, "", true)
		if err != nil || res.Queries != 2 {
			t.Fatalf("刷新没有探测：%+v %v", res, err)
		}
		if id != "3" && c.channelHints["1"].deferProbe(time.Now()) {
			t.Fatal("样本不足不能延后")
		}
	}
	if c.channelHints["1"].deferProbe(time.Now().Add(25 * time.Hour)) {
		t.Fatal("到期需要重新探测")
	}
	probe := target
	probe.TMDBID = "4"
	if r, err := c.SearchChannelsForMedia(context.Background(), probe, "", true); err != nil || r.Queries != 2 || r.Deferred != 0 {
		t.Fatalf("刷新不能跳过低命中频道：%+v %v", r, err)
	}
	res, err := c.SearchChannelsForMedia(context.Background(), target, "", false)
	if err != nil || res.Queries != 1 || res.Deferred != 1 || !res.HasMore || res.Cursor == "" {
		t.Fatalf("应保留手动入口：%+v %v", res, err)
	}
	res, err = c.SearchChannelsForMedia(context.Background(), target, res.Cursor, false)
	if err != nil || res.Queries != 1 || res.IDHits != 1 || res.HasMore || c.channelHints["1"].deferProbe(time.Now()) {
		t.Fatalf("手动命中后应恢复自动补查：%+v %v", res, err)
	}
}

func TestChannelManualRetryKeepsIDProbe(t *testing.T) {
	c, tr := searchFixture(t, 1)
	target := ChannelSearchTarget{Title: "天天向上", Kind: "tv", TMDBID: "136377"}
	var queries []string
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		queries = append(queries, r.Q)
		if len(queries) == 1 {
			return nil, context.DeadlineExceeded
		}
		return &tg.MessagesMessages{}, nil
	}
	var cursor string
	for i, query := range []string{target.Title, target.Title, target.TMDBID} {
		r, err := c.SearchChannelsForMedia(context.Background(), target, cursor, false)
		if err != nil || len(queries) != i+1 || queries[i] != query || r.Partial != (i == 0) || r.HasMore != (i < 2) {
			t.Fatalf("超时后手动续查进度错误：%+v %v %v", r, queries, err)
		}
		cursor = r.Cursor
	}
}

func TestChannelCancelBetweenBatches(t *testing.T) {
	c, tr := searchFixture(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	tr.search = func(context.Context, *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		calls++
		return &tg.MessagesMessages{}, nil
	}
	_, err := c.SearchChannelsWithLookup(ctx, ChannelSearchTarget{Title: "天天向上", Kind: "tv", TMDBID: "136377"}, "", false, ChannelMediaLookup{Progress: func(string) { cancel() }})
	if err == nil || calls != 1 || len(c.channelSearches) != 0 || len(c.channelHints) != 0 {
		t.Fatalf("取消后不应继续或写入空缓存：%d %v", calls, err)
	}
}

func TestChannelFivePeersRPCBudget(t *testing.T) {
	c, tr := searchFixture(t, 5)
	var calls atomic.Int32
	target := ChannelSearchTarget{Title: "天天向上", Kind: "tv", TMDBID: "136377"}
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		calls.Add(1)
		if r.Q == target.TMDBID {
			return &tg.MessagesMessages{}, nil
		}
		start := r.OffsetID - 1
		if r.OffsetID == 0 {
			start = 100
		}
		return &tg.MessagesChannelMessages{Count: 100, Messages: channelMessages(r.Peer.(*tg.InputPeerChannel).ChannelID, start, 20)}, nil
	}
	res, err := c.SearchChannelsForMedia(context.Background(), target, "", false)
	if err != nil || tr.statusCalls != 1 || calls.Load() != 20 || res.Queries != 20 || res.IDQueries != 5 || res.Scanned != 300 || len(res.Items) != 0 {
		t.Fatalf("五频道查询预算不符：%+v %v，校验 %d 次，查询 %d 次", res, err, tr.statusCalls, calls.Load())
	}
}

func TestChannelAuthorizationFailureClearsHistory(t *testing.T) {
	c, tr := searchFixture(t, 1)
	tr.search = func(_ context.Context, r *tg.MessagesSearchRequest) (tg.MessagesMessagesClass, error) {
		if r.Q == "136377" {
			return nil, &tgerr.Error{Type: "SESSION_REVOKED"}
		}
		return &tg.MessagesMessages{}, nil
	}
	if _, err := c.SearchChannels(context.Background(), "已缓存", "", false); err != nil {
		t.Fatal(err)
	}
	if len(c.channelSearches) == 0 || len(c.channelHints) == 0 {
		t.Fatal("未建立测试缓存")
	}
	_, err := c.SearchChannelsForMedia(context.Background(), ChannelSearchTarget{Title: "天天向上", Kind: "tv", TMDBID: "136377"}, "", false)
	if err == nil || c.authorized || len(c.channelSearches) != 0 || len(c.channelHints) != 0 {
		t.Fatalf("登录失效后不能保留旧搜索：%v", err)
	}
}

func TestChannelCacheBudgets(t *testing.T) {
	c := &Client{}
	store := func(key string, i, size int) {
		c.storeChannelSearchLocked(key, &channelSearch{key: key, expires: time.Unix(int64(i), 0), result: ChannelSearchResult{Items: make([]ChannelResource, size)}})
	}
	for i, key := range []string{"a", "b", "c", "d"} {
		store(key, i, 1000)
	}
	store("d", 4, 1000)
	if len(c.channelSearches) != 4 || c.channelSearches["a"] == nil {
		t.Fatal("替换分页不应额外淘汰其他搜索")
	}
	store("e", 5, 1)
	if len(c.channelSearches) != 4 || c.channelSearches["a"] != nil || c.channelSearches["e"] == nil {
		t.Fatal("消息总量超限应淘汰最早到期的搜索")
	}
}
