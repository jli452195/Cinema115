package tguser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/tg"
)

const (
	singleED2K = "ed2k://|file|名侦探柯南 S01E1221.mkv|42|ABCDEF0123456789ABCDEF0123456789|h=ABCDEF|/"
	otherED2K  = "ed2k://|file|Other%20File.mkv|123|11111111111111111111111111111111|/"
)

func botTestPage(id, page int) *tg.Message {
	header := fmt.Sprintf("资源列表\n[日番] 名侦探柯南 (1996) {tmdb-30983}\n1080P · S01E122%d · 1 GB\n", page)
	msg := &tg.Message{ID: id, Message: header + fmt.Sprintf("网盘链接\n提取码：abcd\n第 %d 页", page),
		Entities: []tg.MessageEntityClass{&tg.MessageEntityTextURL{Offset: len(utf16.Encode([]rune(header))), Length: 4, URL: fmt.Sprintf("https://115.com/s/file%d#&", page)}}}
	markup := &tg.ReplyInlineMarkup{}
	add := func(label, data string) {
		if len(markup.Rows) == 0 || len(markup.Rows[len(markup.Rows)-1].Buttons) == 5 {
			markup.Rows = append(markup.Rows, tg.KeyboardButtonRow{})
		}
		row := &markup.Rows[len(markup.Rows)-1]
		row.Buttons = append(row.Buttons, &tg.KeyboardButtonCallback{Text: label, Data: []byte(data)})
	}
	if page == 1 {
		for i := 0; i < 30; i++ {
			add("S1E1221", fmt.Sprintf("file%d", i))
		}
		add("资源31", "file30")
		add("资源32", "file31")
		add("📄 导出全部 ED2K", "export")
	} else {
		add("上一页", "previous")
	}
	add("下一页", fmt.Sprintf("next%d", page))
	msg.ReplyMarkup = markup
	return msg
}

func TestBotResolveAndEdit(t *testing.T) {
	c, f := transportClient(t)
	ctx := context.Background()
	page := 1
	var calls []string
	var replies []*tg.Message
	data := []byte("\ufeff" + otherED2K + "\r\n" + singleED2K + "\n" + singleED2K)
	for i := 0; i < 30; i++ {
		data = fmt.Appendf(data, "\ned2k://|file|file%d.mkv|42|%032x|/", i, i+1)
	}
	f.reply = func(id, poll int) []*tg.Message { return append([]*tg.Message{botTestPage(id+1, page)}, replies...) }
	f.callback = func(req *tg.MessagesGetBotCallbackAnswerRequest, answer *tg.MessagesBotCallbackAnswer) error {
		calls = append(calls, string(req.Data))
		if req.MsgID != 101 || req.Peer.(*tg.InputPeerUser).UserID != 2 {
			return ErrInput
		}
		switch string(req.Data) {
		case "file17":
			title := "📁 名侦探柯南"
			n := len(utf16.Encode([]rune(title)))
			replies = append(replies, &tg.Message{ID: 102, Message: title + "\n" + singleED2K, Entities: []tg.MessageEntityClass{&tg.MessageEntityBold{Length: n}, &tg.MessageEntityCode{Offset: n + 1, Length: len(utf16.Encode([]rune(singleED2K)))}}})
		case "export":
			replies = append(replies, &tg.Message{ID: 103, Message: "名侦探柯南：共导出 32 条 ED2K 链接", Media: &tg.MessageMediaDocument{Document: &tg.Document{ID: 8, Size: int64(len(data)), Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "名侦探柯南_全部链接.txt"}}}}})
		case "next1":
			page = 2
		default:
			return ErrInput
		}
		return nil
	}
	downloads := 0
	f.download = func(req *tg.UploadGetFileRequest, out *tg.UploadFileBox) error {
		downloads++
		if req.Limit != 512<<10 || req.Offset != 0 || req.Location.(*tg.InputDocumentFileLocation).ID != 8 {
			return ErrInput
		}
		out.File = &tg.UploadFile{Bytes: data}
		return nil
	}
	result, err := c.Search(ctx, "柯南", false)
	if err != nil || len(result.Items) != 2 || len(result.Versions) != 1 || result.ED2KExport == nil || result.ED2KExport.Count != 32 || len(result.ED2KActions) != 32 || len(calls) > 0 {
		t.Fatalf("搜索结果错误: %+v %v", result, err)
	}
	seen := map[string]bool{}
	for i, button := range result.ED2KActions {
		a := c.results[button.ID]
		if seen[button.ID] || a.row != i/5 || a.col != i%5 || a.message != 101 || string(a.data) != fmt.Sprintf("file%d", i) || button.Kind != botItem {
			t.Fatalf("坐标或数据错误: %+v", a)
		}
		seen[button.ID] = true
		if _, err := c.Select(ctx, button.ID); !errors.Is(err, ErrBotActionKind) {
			t.Fatal(err)
		}
	}
	if _, err := c.Select(ctx, result.ED2KExport.ID); !errors.Is(err, ErrBotActionKind) {
		t.Fatal(err)
	}
	if _, err := c.Resolve(ctx, result.ED2KExport.ID, botItem); !errors.Is(err, ErrBotActionKind) {
		t.Fatal(err)
	}
	if _, err := c.Resolve(ctx, result.Items[1].ID, botItem); !errors.Is(err, ErrBotActionKind) {
		t.Fatal(err)
	}
	single, err := c.Resolve(ctx, result.ED2KActions[17].ID, botItem)
	if err != nil || len(single.Files) != 1 || single.Files[0].URL != singleED2K || single.Files[0].Name != "名侦探柯南 S01E1221.mkv" || single.Files[0].Title != "📁 名侦探柯南" || single.Files[0].ID != "abcdef0123456789abcdef0123456789:42" {
		t.Fatalf("单项错误: %+v %v", single, err)
	}
	batch, err := c.Resolve(ctx, result.ED2KExport.ID, botExport)
	if err != nil || len(batch.Files) != 32 || len(batch.ED2KFiles) != 32 || batch.Cached || batch.Partial || batch.Files[0].Name != "Other File.mkv" || downloads != 1 {
		t.Fatalf("导出错误: %+v %v", batch, err)
	}
	batch.ED2KFiles[0].Name = "污染"
	batch.Files[0].Name = "污染"
	again, err := c.Resolve(ctx, result.ED2KExport.ID, botExport)
	if err != nil || !again.Cached || again.Files[0].Name != "Other File.mkv" || again.ED2KFiles[0].Name == "污染" || downloads != 1 {
		t.Fatalf("重复导出未命中缓存: %+v %v", again, err)
	}
	next, err := c.Select(ctx, result.Items[1].ID)
	if err != nil || len(next.ED2KFiles) != 32 || len(next.Versions) != 2 || len(next.Links) != 2 || len(next.ED2KActions) != 0 || next.ED2KExport != nil || *next.Page != 2 {
		t.Fatalf("翻页错误: %+v %v", next, err)
	}
	cached, err := c.Select(ctx, result.Items[1].ID)
	if err != nil || !cached.Cached || len(cached.ED2KFiles) != 32 || cached.Versions[0].ID == cached.Versions[1].ID {
		t.Fatalf("重复翻页未复用聚合缓存: %+v %v", cached, err)
	}
	_, err = c.Resolve(ctx, result.ED2KActions[0].ID, botItem)
	requireOperationError(t, err, "expired")
	old, err := c.Select(ctx, result.Items[0].ID)
	if err != nil || len(old.Links) != 1 || old.Links[0] != "https://115cdn.com/s/file1?password=abcd" || result.Versions[0].Links[0].URL != old.Links[0] || result.Versions[0].Links[0].ID != result.Items[0].ID {
		t.Fatalf("首个分享丢失: %+v %v", old, err)
	}
	if strings.Join(calls, ",") != "file17,export,next1" {
		t.Fatal(calls)
	}
}

func TestBotDocumentAndConflicts(t *testing.T) {
	ctx := context.Background()
	for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
		var data []byte
		for _, u := range utf16.Encode([]rune("\ufeff" + singleED2K)) {
			data = order.AppendUint16(data, u)
		}
		got, err := decodeBotDocument(data)
		if err != nil || got != singleED2K {
			t.Fatal(err, got)
		}
	}
	_, err := downloadBotDocument(ctx, nil, &tg.Document{Size: maxBotDocument + 1})
	requireOperationError(t, err, "document_limit")
	if _, err = decodeBotDocument(make([]byte, maxBotDocument+1)); err == nil {
		t.Fatal("接受超限文件")
	}
	if _, err = decodeBotDocument(make([]byte, maxBotDocument)); err != nil {
		t.Fatal(err)
	}
	msg := &tg.Message{Message: singleED2K, Entities: []tg.MessageEntityClass{&tg.MessageEntityPre{Length: len(utf16.Encode([]rune(singleED2K)))}}}
	var batch botFileBatch
	found, err := batch.collect(ctx, nil, msg)
	if err != nil || !found || len(batch.files) != 1 || batch.files[0].URL != singleED2K {
		t.Fatal(batch.files, err)
	}
	_, err = batch.collect(ctx, nil, &tg.Message{Message: otherED2K + "\n" + strings.Replace(singleED2K, "|42|", "|43|", 1)})
	if err != nil {
		t.Fatal(err)
	}
	files, all, skipped, err := batch.merge(nil)
	if err != nil || len(files) != 1 || files[0].URL != otherED2K || len(all) != 1 || skipped != 2 {
		t.Fatalf("同哈希异大小未完全拦截: %v %v %d %v", files, all, skipped, err)
	}
	_, err = batch.collect(ctx, nil, &tg.Message{Message: strings.Repeat(otherED2K+"\n", 1001)})
	requireOperationError(t, err, "ed2k_limit")
}

func TestBotDeepCopyAndEviction(t *testing.T) {
	c := testClient(t)
	c.config.Bot = testBotUsername
	c.authorized, c.userID = true, 1
	key := "search:test"
	result, _, err := c.parseBotReply(botTestPage(1, 1), testBotUsername, key, 2)
	if err != nil {
		t.Fatal(err)
	}
	id := result.ED2KExport.ID
	n := 1
	metadata := &ChannelMetadata{Specs: []string{"4K"}, Season: &n, EpisodeNumber: &n}
	result.Versions[0].Metadata = metadata
	result.ED2KFiles = []BotED2KFile{{Name: "原文件", Metadata: metadata}}
	now := time.Now()
	c.cacheResult(key, result, now)
	result.Versions[0].Links[0].URL = ""
	result.ED2KExport.Label = ""
	result.ED2KActions[0].Label = ""
	result.ED2KFiles[0].Name = ""
	metadata.Specs[0] = ""
	n = 0
	copy, ok := c.cachedResult(key, now)
	if !ok || copy.ED2KExport.Label == "" || copy.ED2KActions[0].Label == "" || copy.Versions[0].Links[0].URL == "" || copy.ED2KFiles[0].Name == "" || copy.ED2KFiles[0].Metadata.Specs[0] == "" || *copy.Versions[0].Metadata.Season != 1 || *copy.ED2KFiles[0].Metadata.EpisodeNumber != 1 {
		t.Fatal(copy)
	}
	raw, _ := json.Marshal(copy)
	if strings.Contains(string(raw), "file17") || strings.Contains(string(raw), "callbackData") {
		t.Fatal("响应泄漏回调数据")
	}
	c.userID = 9
	_, err = c.Resolve(context.Background(), id, botExport)
	requireOperationError(t, err, "expired")
	c.userID = 1
	for i := 0; i < searchCacheLimit; i++ {
		c.cacheResult(fmt.Sprint(i), SearchResult{Empty: true}, now.Add(time.Second))
	}
	_, err = c.Resolve(context.Background(), id, botExport)
	requireOperationError(t, err, "expired")
}

func TestBotCallbackPeerAndEditedKeyboard(t *testing.T) {
	ctx := context.Background()
	c, f := transportClient(t)
	page := 1
	f.reply = func(id, poll int) []*tg.Message { return []*tg.Message{botTestPage(id+1, page)} }
	calls := 0
	f.callback = func(req *tg.MessagesGetBotCallbackAnswerRequest, answer *tg.MessagesBotCallbackAnswer) error {
		calls++
		answer.Message = otherED2K
		return nil
	}
	result, err := c.Search(ctx, "柯南", false)
	if err != nil {
		t.Fatal(err)
	}
	id := result.ED2KActions[0].ID
	action := c.results[id]
	action.peer = 7
	c.results[id] = action
	_, err = c.Resolve(ctx, id, botItem)
	requireOperationError(t, err, "expired")
	action.peer = 2
	c.results[id] = action
	page = 2
	_, err = c.Resolve(ctx, id, botItem)
	requireOperationError(t, err, "expired")
	if calls != 0 {
		t.Fatal("错误的 Bot 身份或已编辑的按钮被执行")
	}
	page = 1
	resolved, err := c.Resolve(ctx, id, botItem)
	if err != nil || len(resolved.Files) != 1 || resolved.Files[0].URL != otherED2K || calls != 1 {
		t.Fatalf("回调文本未解析: %+v %v", resolved, err)
	}
}

func TestBotAmbiguousEpisodesRemainSelectable(t *testing.T) {
	for _, spec := range []string{"S01-S02", "更新至E12"} {
		c := testClient(t)
		c.config.Bot = testBotUsername
		header := "资源列表\n[日番] 正相反的你与我 (2026) {tmdb-12}\n热更 · " + spec + " · 16.39 GB\n"
		offset := len(utf16.Encode([]rune(header)))
		msg := &tg.Message{ID: 80, Message: header + "E01 · E02", Entities: []tg.MessageEntityClass{
			&tg.MessageEntityTextURL{Offset: offset, Length: 3, URL: "https://115.com/s/one"},
			&tg.MessageEntityTextURL{Offset: offset + 6, Length: 3, URL: "https://115.com/s/two"},
		}}
		result, _, err := c.parseBotReply(msg, testBotUsername, "search:手动", 2)
		if err != nil || len(result.Items) != 0 || len(result.Versions) != 1 || len(result.Versions[0].Links) != 2 {
			t.Fatalf("不明确的季号误入追更或手动链接缺失: %+v %v", result, err)
		}
		c.cacheResult("search:手动", result, time.Now())
		for i, link := range result.Versions[0].Links {
			selected, err := c.Select(context.Background(), link.ID)
			if err != nil || len(selected.Links) != 1 || selected.Links[0] != link.URL || link.Label != fmt.Sprintf("E%02d", i+1) {
				t.Fatalf("手动选集错误: %+v %v", selected, err)
			}
		}
	}
}

func TestBotCallbackOutsideHistoryWindow(t *testing.T) {
	ctx := context.Background()
	c, f := transportClient(t)
	f.reply = func(id, poll int) []*tg.Message { return []*tg.Message{botTestPage(id+1, 1)} }
	result, err := c.Search(ctx, "柯南", false)
	if err != nil {
		t.Fatal(err)
	}
	f.reply = func(id, poll int) []*tg.Message {
		recent := make([]*tg.Message, 30)
		for i := range recent {
			recent[i] = &tg.Message{ID: id + 2 + i, Message: otherED2K}
		}
		return recent
	}
	page, lookups, calls := 2, 0, 0
	f.original = func(id int) *tg.Message {
		lookups++
		if id != 101 {
			return nil
		}
		msg := botTestPage(id, page)
		msg.PeerID = &tg.PeerUser{UserID: 2}
		return msg
	}
	f.callback = func(req *tg.MessagesGetBotCallbackAnswerRequest, answer *tg.MessagesBotCallbackAnswer) error {
		calls++
		switch string(req.Data) {
		case "file0":
			answer.Message = singleED2K
		case "next1":
			page = 2
		default:
			return ErrInput
		}
		return nil
	}
	_, err = c.Resolve(ctx, result.ED2KActions[0].ID, botItem)
	requireOperationError(t, err, "expired")
	if calls != 0 || lookups != 1 {
		t.Fatal("旧键盘未补查拦截")
	}
	page = 1
	resolved, err := c.Resolve(ctx, result.ED2KActions[0].ID, botItem)
	if err != nil || len(resolved.Files) != 1 || resolved.Files[0].URL != singleED2K {
		t.Fatal(resolved, err)
	}
	before := lookups
	next, err := c.Select(ctx, result.Items[1].ID)
	if err != nil || calls != 2 || lookups-before < 2 || next.Page == nil || *next.Page != 2 || len(next.ED2KFiles) != 1 {
		t.Fatalf("原消息未补查或原地编辑未被识别: %+v %v", next, err)
	}
}

func TestBotInterruptedResolveCanRetry(t *testing.T) {
	ctx := context.Background()
	c, f := transportClient(t)
	f.reply = func(id, poll int) []*tg.Message { return []*tg.Message{botTestPage(id+1, 1)} }
	calls := 0
	f.callback = func(req *tg.MessagesGetBotCallbackAnswerRequest, answer *tg.MessagesBotCallbackAnswer) error {
		calls++
		answer.Message = otherED2K
		if calls == 1 {
			answer.Message = singleED2K
			f.historyErr = errors.New("模拟中断")
		}
		return nil
	}
	result, err := c.Search(ctx, "柯南", false)
	if err != nil {
		t.Fatal(err)
	}
	id := result.ED2KActions[0].ID
	first, err := c.Resolve(ctx, id, botItem)
	if err != nil || !first.Partial || first.Warning == "" || len(first.ED2KFiles) != 1 {
		t.Fatal(first, err)
	}
	f.historyErr = nil
	c.mu.Lock()
	c.cooldown = time.Time{}
	c.mu.Unlock()
	retry, err := c.Resolve(ctx, id, botItem)
	if err != nil || retry.Cached || retry.Partial || calls != 2 || len(retry.Files) != 1 || len(retry.ED2KFiles) != 2 {
		t.Fatal(retry, err)
	}
}

func TestBotPartialExportWarningsAndRetry(t *testing.T) {
	ctx := context.Background()
	c, f := transportClient(t)
	var reply *tg.Message
	f.reply = func(id, poll int) []*tg.Message {
		page := botTestPage(id+1, 1)
		rows := page.ReplyMarkup.(*tg.ReplyInlineMarkup).Rows
		page.ReplyMarkup = &tg.ReplyInlineMarkup{Rows: rows[6:]}
		if reply != nil {
			return []*tg.Message{page, reply}
		}
		return []*tg.Message{page}
	}
	bodies := []string{
		singleED2K + "\n" + singleED2K,
		singleED2K + "\n" + otherED2K + "\ned2k://|file|bad|42|garbage|/",
		otherED2K + "\n" + strings.Replace(singleED2K, "|42|", "|43|", 1),
		singleED2K + "\n" + otherED2K,
	}
	calls := 0
	f.callback = func(req *tg.MessagesGetBotCallbackAnswerRequest, answer *tg.MessagesBotCallbackAnswer) error {
		if calls >= len(bodies) {
			return ErrInput
		}
		body := bodies[calls]
		calls++
		reply = &tg.Message{ID: 101 + calls, Message: body}
		if calls == 2 {
			reply.Message = "导出完成"
			reply.Media = &tg.MessageMediaDocument{Document: &tg.Document{ID: 8, Size: int64(len(body)), Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "导出.txt"}}}}
		}
		return nil
	}
	f.download = func(req *tg.UploadGetFileRequest, out *tg.UploadFileBox) error {
		out.File = &tg.UploadFile{Bytes: []byte(bodies[1])}
		return nil
	}
	result, err := c.Search(ctx, "柯南", false)
	if err != nil || result.ED2KExport.Count != 2 {
		t.Fatal(result, err)
	}
	for i, want := range []int{1, 2, 1, 2} {
		got, err := c.Resolve(ctx, result.ED2KExport.ID, botExport)
		if err != nil || got.Cached || len(got.Files) != want || got.Partial != (i < 3) || calls != i+1 || got.Partial && !strings.Contains(got.Warning, "另有 1 条") {
			t.Fatalf("第 %d 次导出回复错误: %+v %v", i+1, got, err)
		}
	}
	final, err := c.Resolve(ctx, result.ED2KExport.ID, botExport)
	if err != nil || !final.Cached || final.Partial || final.Warning != "" || calls != 4 || len(final.ED2KFiles) != 2 {
		t.Fatal(final, err)
	}
}
