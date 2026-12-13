package tguser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/errgroup"
)

const channelSearchTTL = 10 * time.Minute
const channelSearchPageSize = 20
const channelSearchBatchSize = 6
const channelSearchItemLimit = 1000
const channelAutoTitleBatches = 3

type ChannelLink struct {
	Type     string           `json:"type"`
	URL      string           `json:"url"`
	Metadata *ChannelMetadata `json:"metadata,omitempty"`
	File     *ChannelFile     `json:"file,omitempty"`
}
type ChannelFile struct {
	Name      string `json:"name"`
	Hash      string `json:"hash"`
	SizeBytes string `json:"sizeBytes"`
}
type ChannelSource struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	URL   string `json:"url"`
	Label string `json:"label"`
}
type ChannelResource struct {
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	Text      string           `json:"text"`
	Channel   Channel          `json:"channel"`
	SourceURL string           `json:"sourceUrl"`
	PostedAt  time.Time        `json:"postedAt"`
	Links     []ChannelLink    `json:"links"`
	Metadata  *ChannelMetadata `json:"metadata,omitempty"`
	Sources   []ChannelSource  `json:"sources,omitempty"`
	Version   string           `json:"version,omitempty"`
}
type ChannelSearchWarning struct {
	Channel Channel `json:"channel"`
	Error   string  `json:"error"`
}
type ChannelSearchResult struct {
	// 仅供操作日志区分没有搜到与匹配过滤，不保存消息正文或链接。
	Scanned    int                    `json:"-"`
	Filtered   int                    `json:"-"`
	IDQueries  int                    `json:"-"`
	Conflicts  int                    `json:"-"`
	Unverified int                    `json:"-"`
	AutoNext   string                 `json:"autoNext,omitempty"`
	Items      []ChannelResource      `json:"items"`
	Warnings   []ChannelSearchWarning `json:"warnings"`
	Cursor     string                 `json:"cursor"`
	HasMore    bool                   `json:"hasMore"`
	Partial    bool                   `json:"partial"`
	Cached     bool                   `json:"cached"`
	ExpiresAt  time.Time              `json:"expiresAt"`
	RetryAt    *time.Time             `json:"retryAt,omitempty"`
	Truncated  bool                   `json:"truncated,omitempty"`
}
type channelPosition struct {
	peer      channelPeer
	offset    int
	idOffset  int
	idPending bool
	searched  bool
	done      bool
	warning   string
}
type channelSearch struct {
	key, fingerprint       string
	ownerID                int64
	expires                time.Time
	positions              []channelPosition
	next                   int
	cursor, previousCursor string
	result                 ChannelSearchResult
	target                 ChannelSearchTarget
	fileNames              *channelNameIndex
	ambiguous              *bool
	batches                int
}

// 搜索进度由服务端决定，前端只用原游标继续。编号查完后仍能按原片名偏移手动翻页。
func (s *channelSearch) planNext() {
	s.batches++
	r := &s.result
	if len(r.Items) != 0 || r.Partial || r.Truncated || r.RetryAt != nil || s.target.TMDBID == "" || s.target.TMDBID == s.target.Title || r.IDQueries != 0 || s.batches > channelAutoTitleBatches {
		return
	}
	if r.HasMore && s.batches < channelAutoTitleBatches {
		r.AutoNext = "more"
		return
	}
	// 仅补查本轮已读过的频道。每次请求仍受频道数量和并发上限约束。
	for i := range s.positions {
		if s.positions[i].searched {
			s.positions[i].idPending = true
			r.AutoNext, r.HasMore = "id", true
		}
	}
}

// ChannelSearchTarget 保留作品身份，外链详情解析不能丢失电影与剧集的区别。
type ChannelSearchTarget struct {
	Title         string
	OriginalTitle string
	Kind          string
	TMDBID        string
	Year          int
}

func channelFingerprint(settings channelSettings) string {
	data, _ := json.Marshal(settings)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// Caller holds mu. Local results are available even while a remote search or
// an account writer is waiting; only a matching current owner may reuse them.
func (c *Client) channelSearchStateLocked(title, cursor string, refresh bool) (*channelSearch, bool, error) {
	if c.closed {
		return nil, false, context.Canceled
	}
	if c.sessionStore.Value() == "" {
		return nil, false, ErrLogin
	}
	now := time.Now()
	fingerprint, owner := channelFingerprint(c.channels), c.displayOwnerLocked()
	for key, search := range c.channelSearches {
		if now.After(search.expires) || search.fingerprint != fingerprint || search.ownerID != owner {
			delete(c.channelSearches, key)
		}
	}
	var search *channelSearch
	for _, candidate := range c.channelSearches {
		if candidate.key == title && ((cursor != "" && (candidate.cursor == cursor || candidate.previousCursor == cursor)) || (cursor == "" && !refresh)) {
			search = candidate
			break
		}
	}
	if search != nil && (cursor == "" || cursor == search.previousCursor) {
		return search, true, nil
	}
	if cursor != "" && search == nil {
		return nil, false, &OperationError{Code: "channel_search_expired", Message: "频道搜索已过期或配置已改变，请重新搜索"}
	}
	if now.Before(c.channelRetryAt) {
		retryAt := c.channelRetryAt
		return nil, false, &OperationError{Code: "channel_search_limited", Message: "Telegram 搜索频率受限，请稍后再试", RetryAt: &retryAt}
	}
	return search, false, nil
}

// SearchChannels never sends messages or invokes callbacks. Each request reads
// a bounded batch; pagination and failed channels retain their own offsets.
func (c *Client) SearchChannels(ctx context.Context, title, cursor string, refresh bool) (ChannelSearchResult, error) {
	return c.SearchChannelsForMedia(ctx, ChannelSearchTarget{Title: title}, cursor, refresh)
}

func (c *Client) SearchChannelsForMedia(ctx context.Context, target ChannelSearchTarget, cursor string, refresh bool) (ChannelSearchResult, error) {
	return c.SearchChannelsForMediaWithNames(ctx, target, cursor, refresh, nil)
}

// SearchChannelsForMediaWithNames 仅在文件名需要核验时读取当前作品的译名和别名。
func (c *Client) SearchChannelsForMediaWithNames(ctx context.Context, target ChannelSearchTarget, cursor string, refresh bool, names ChannelAlternativeNames) (ChannelSearchResult, error) {
	return c.SearchChannelsWithLookup(ctx, target, cursor, refresh, ChannelMediaLookup{Names: names})
}

type ChannelMediaLookup struct {
	Names     ChannelAlternativeNames
	Ambiguous func(context.Context, ChannelSearchTarget) (bool, error)
}

func (c *Client) SearchChannelsWithLookup(ctx context.Context, target ChannelSearchTarget, cursor string, refresh bool, lookup ChannelMediaLookup) (ChannelSearchResult, error) {
	title := target.Title
	title = strings.TrimSpace(title)
	target.Title = title
	if target.Kind != "" && target.Kind != "movie" && target.Kind != "tv" {
		return ChannelSearchResult{}, ErrInput
	}
	if target.TMDBID != "" {
		id, err := strconv.ParseUint(target.TMDBID, 10, 63)
		if err != nil || id == 0 || target.Kind == "" {
			return ChannelSearchResult{}, ErrInput
		}
		target.TMDBID = strconv.FormatUint(id, 10)
	}
	key := title
	if target.Kind != "" {
		key = target.Kind + "/" + target.TMDBID + "/" + strconv.Quote(title) + "/" + strconv.Quote(target.OriginalTitle) + "/" + strconv.Itoa(target.Year)
	}
	if title == "" || len([]rune(title)) > 256 || len(cursor) > 64 || (refresh && cursor != "") {
		return ChannelSearchResult{}, ErrInput
	}
	if err := ctx.Err(); err != nil {
		return ChannelSearchResult{}, err
	}
	c.mu.Lock()
	search, cached, err := c.channelSearchStateLocked(key, cursor, refresh)
	if err != nil || cached {
		c.mu.Unlock()
		if cached {
			result := search.result
			result.Cached = true
			return result, nil
		}
		return ChannelSearchResult{}, err
	}
	c.mu.Unlock()
	release, err := c.read(ctx)
	if err != nil {
		return ChannelSearchResult{}, err
	}
	defer release()
	unlock, err := c.acquire(ctx, c.channelSearchGate, 1)
	if err != nil {
		return ChannelSearchResult{}, err
	}
	defer unlock()
	c.mu.Lock()
	search, cached, err = c.channelSearchStateLocked(key, cursor, refresh)
	c.mu.Unlock()
	if err != nil {
		return ChannelSearchResult{}, err
	}
	if cached {
		result := search.result
		result.Cached = true
		return result, nil
	}

	var result ChannelSearchResult
	err = c.run(ctx, func(ctx context.Context, client *telegram.Client) error {
		if err := c.status(ctx, client); err != nil {
			return err
		}
		c.mu.Lock()
		if !c.authorized {
			c.mu.Unlock()
			return ErrLogin
		}
		if len(c.channels.Peers) == 0 || c.channels.OwnerID != c.userID {
			c.mu.Unlock()
			return &OperationError{Code: "channels_unconfigured", Message: "请先在 TG 频道配置中选择搜索频道"}
		}
		if search != nil && (search.ownerID != c.userID || search.fingerprint != channelFingerprint(c.channels)) {
			c.mu.Unlock()
			return &OperationError{Code: "channel_search_expired", Message: "频道账号或配置已改变，请重新搜索"}
		}
		if search == nil {
			search = &channelSearch{key: key, target: target, fingerprint: channelFingerprint(c.channels), ownerID: c.userID, expires: time.Now().Add(channelSearchTTL), positions: make([]channelPosition, len(c.channels.Peers))}
			for i, p := range c.channels.Peers {
				search.positions[i].peer = p
			}
		}
		// Work on copies: cancellation or a lost connection must leave the cursor retryable.
		next := *search
		next.positions = append([]channelPosition(nil), search.positions...)
		c.mu.Unlock()
		indices := make([]int, 0, channelSearchBatchSize)
		for step := 0; step < len(next.positions) && len(indices) < channelSearchBatchSize; step++ {
			i := (next.next + step) % len(next.positions)
			p := next.positions[i]
			if p.idPending || !p.done && next.result.AutoNext != "id" {
				indices = append(indices, i)
			}
		}
		type page struct {
			items      []ChannelResource
			position   channelPosition
			retry      time.Time
			scanned    int
			idQueries  int
			conflicts  int
			unverified int
		}
		pages := make([]page, len(indices))
		var limited atomic.Bool
		group, groupCtx := errgroup.WithContext(ctx)
		group.SetLimit(3)
		// 并发频道共享一次查询。分页只复用成功的名称集合，不缓存请求上下文或临时错误。
		matcher := channelMediaMatcher{target: target}
		matcher.aliases = sync.OnceValue(func() *channelNameIndex {
			if next.fileNames == nil && lookup.Names != nil && target.TMDBID != "" {
				next.fileNames = channelFileNames(groupCtx, target, lookup.Names)
			}
			return next.fileNames
		})
		if lookup.Ambiguous != nil && target.TMDBID != "" && target.Year > 0 {
			matcher.ambiguous = sync.OnceValue(func() bool {
				if next.ambiguous == nil {
					checkCtx, cancel := context.WithTimeout(groupCtx, 2*time.Second)
					defer cancel()
					ambiguous, err := lookup.Ambiguous(checkCtx, target)
					if err != nil {
						return false
					}
					next.ambiguous = &ambiguous
				}
				return *next.ambiguous
			})
		}
		for j, index := range indices {
			group.Go(func() error {
				position := next.positions[index]
				pages[j].position = position
				if limited.Load() {
					return nil
				}
				requestCtx, cancel := context.WithTimeout(groupCtx, 8*time.Second)
				defer cancel()
				query, start := target.Title, position.offset
				if position.idPending {
					query, start = target.TMDBID, position.idOffset
					pages[j].idQueries++
				}
				local := matcher
				local.rejected = func(post channelPostMatch) {
					if post.level == channelPostConflict {
						pages[j].conflicts++
					} else if !post.matched() {
						pages[j].unverified++
					}
				}
				items, offset, done, err := searchChannelPage(requestCtx, client.API(), position.peer, local, query, start, &pages[j].scanned)
				if groupCtx.Err() != nil {
					return groupCtx.Err()
				}
				if err != nil {
					if wait, ok := tgerr.AsFloodWait(err); ok {
						limited.Store(true)
						pages[j].retry = time.Now().Add(wait)
					}
					position.warning = publicError(err).Error()
					if errors.Is(err, context.DeadlineExceeded) {
						position.warning = "频道读取超时，可加载更多重试"
					}
					if tgerr.Is(err, "CHANNEL_PRIVATE", "CHANNEL_INVALID", "CHAT_ADMIN_REQUIRED", "USER_BANNED_IN_CHANNEL") {
						position.done, position.idPending = true, false
						position.warning = "当前账号无法读取此频道，请检查频道配置"
					}
				} else {
					position.warning, position.searched = "", true
					if position.idPending {
						position.idOffset, position.idPending = offset, !done
					} else {
						position.offset, position.done = offset, done
					}
					pages[j].items = items
				}
				pages[j].position = position
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		items := make([]ChannelResource, 0, len(next.result.Items)+len(indices)*channelSearchPageSize)
		items = append(items, next.result.Items...)
		seen := make(map[string]bool, len(items))
		for _, item := range items {
			seen[item.ID] = true
		}
		var retryAt time.Time
		scanned, filtered, idQueries := next.result.Scanned, next.result.Filtered, next.result.IDQueries
		for j, page := range pages {
			next.result.Conflicts += page.conflicts
			next.result.Unverified += page.unverified
			scanned += page.scanned
			filtered += page.scanned - len(page.items)
			idQueries += page.idQueries
			next.positions[indices[j]] = page.position
			if page.retry.After(retryAt) {
				retryAt = page.retry
			}
			for _, item := range page.items {
				if !seen[item.ID] {
					seen[item.ID] = true
					items = append(items, item)
				}
			}
		}
		// Keep older results fixed; sort only the newly fetched messages.
		sort.SliceStable(items[len(next.result.Items):], func(i, j int) bool {
			offset := len(next.result.Items)
			return items[offset+i].PostedAt.After(items[offset+j].PostedAt)
		})
		if len(indices) > 0 {
			next.next = (indices[len(indices)-1] + 1) % len(next.positions)
		}
		warnings := make([]ChannelSearchWarning, 0)
		hasMore := false
		for _, position := range next.positions {
			hasMore = hasMore || !position.done || position.idPending
			if position.warning != "" {
				warnings = append(warnings, ChannelSearchWarning{Channel: position.peer.Channel, Error: position.warning})
			}
		}
		truncated := len(items) > channelSearchItemLimit || (len(items) == channelSearchItemLimit && hasMore)
		if truncated {
			items = items[:channelSearchItemLimit]
			hasMore = false
		}
		token, err := channelToken()
		if err != nil {
			return err
		}
		next.previousCursor, next.cursor = cursor, ""
		next.result = ChannelSearchResult{Items: items, Warnings: warnings, HasMore: hasMore, Partial: len(warnings) > 0, ExpiresAt: next.expires, Truncated: truncated, Conflicts: next.result.Conflicts, Unverified: next.result.Unverified}
		next.result.Scanned, next.result.Filtered, next.result.IDQueries = scanned, filtered, idQueries
		if !retryAt.IsZero() {
			next.result.RetryAt = &retryAt
		}
		next.planNext()
		if next.result.HasMore {
			next.cursor, next.result.Cursor = token, token
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if !c.authorized || c.userID != next.ownerID || channelFingerprint(c.channels) != next.fingerprint {
			return &OperationError{Code: "channel_search_expired", Message: "频道账号或配置已改变，请重新搜索"}
		}
		if c.channelSearches == nil {
			c.channelSearches = make(map[string]*channelSearch)
		}
		if len(c.channelSearches) >= 16 {
			var oldest string
			var expiry time.Time
			for id, cached := range c.channelSearches {
				if oldest == "" || cached.expires.Before(expiry) {
					oldest, expiry = id, cached.expires
				}
			}
			delete(c.channelSearches, oldest)
		}
		for id, cached := range c.channelSearches {
			if cached == search || (refresh && cached.key == key) {
				delete(c.channelSearches, id)
			}
		}
		c.channelSearches[token] = &next
		if retryAt.After(c.channelRetryAt) {
			c.channelRetryAt = retryAt
		}
		result = next.result
		return nil
	})
	return result, publicError(err)
}

func searchChannelPage(ctx context.Context, api *tg.Client, channel channelPeer, matcher channelMediaMatcher, query string, offset int, scanned *int) ([]ChannelResource, int, bool, error) {
	id, err := strconv.ParseInt(channel.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, offset, false, ErrInput
	}
	response, err := api.MessagesSearch(ctx, &tg.MessagesSearchRequest{Peer: &tg.InputPeerChannel{ChannelID: id, AccessHash: channel.AccessHash}, Q: query, Filter: &tg.InputMessagesFilterEmpty{}, OffsetID: offset, Limit: channelSearchPageSize})
	if err != nil {
		return nil, offset, false, err
	}
	modified, ok := response.AsModified()
	if !ok {
		return nil, offset, false, errors.New("频道未返回可用消息")
	}
	items := make([]ChannelResource, 0, len(modified.GetMessages()))
	last := 0
	for _, raw := range modified.GetMessages() {
		message, ok := raw.(*tg.Message)
		if !ok || message.ID <= 0 || !samePeer(message.PeerID, &tg.PeerChannel{ChannelID: id}) {
			continue
		}
		if offset > 0 && message.ID >= offset {
			continue
		}
		if last == 0 || message.ID < last {
			last = message.ID
		}
		(*scanned)++
		if item, ok := matcher.message(message, channel.Channel); ok {
			items = append(items, item)
		}
	}
	done := len(modified.GetMessages()) < channelSearchPageSize
	if _, full := response.(*tg.MessagesMessages); full {
		done = true
	}
	if len(modified.GetMessages()) > 0 && last == 0 && !done {
		return nil, offset, false, errors.New("频道分页未前进")
	}
	if last > 0 {
		offset = last
	}
	return items, offset, done, nil
}

var channelURLPattern = regexp.MustCompile(`(?i)(?:https?://[^\s<>"\x{3000}]+|ed2k://\|file\|[^\r\n<>]+?\|/)`)
var channelUsernamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)

func channelMessage(message *tg.Message, channel Channel, query string) (ChannelResource, bool) {
	return channelMessageForTarget(message, channel, ChannelSearchTarget{Title: query})
}

func channelMessageForTarget(message *tg.Message, channel Channel, target ChannelSearchTarget) (ChannelResource, bool) {
	return channelMediaMatcher{target: target}.message(message, channel)
}

func (matcher channelMediaMatcher) message(message *tg.Message, channel Channel) (ChannelResource, bool) {
	target := matcher.target
	mediaSearch := target.Kind != ""
	var post channelPostMatch
	if mediaSearch {
		post = channelMatchPost(message, target)
		// 同名版本不能仅凭标题分配分享或清单。文件仍可凭自身年份、编号独立核验。
		if post.matched() && !post.confirmedID && !post.exactYear && matcher.ambiguous != nil && matcher.ambiguous() {
			post.ambiguous = true
			post.level = channelPostUnverified
		}
	}
	links := make([]ChannelLink, 0)
	sources := make([]ChannelSource, 0, 1)
	seen := make(map[string]bool)
	originalLinks := make(map[string]bool)
	shareCount, shareIndex := 0, -1
	matchedPost := post.matched()
	body := message.Message
	if mediaSearch {
		// 推荐区不是当前作品的下载区，正文和隐藏链接按相同边界处理。
		body = channelBeforeRecommendations(body)
	}

	add := func(raw, label string, start, end int) {
		if source, ok := channelTelegraphSource(raw); ok {
			if seen[source.URL] || len(sources) >= 4 {
				return
			}
			if mediaSearch {
				switch {
				case post.collection:
					if !channelCollectionSourceMatches(message.Message, label, start, end, target) {
						return
					}
				case !matchedPost && (post.level == channelPostConflict || post.title != ""):
					return
				}
			}
			seen[source.URL] = true
			sources = append(sources, source)
			return
		}
		if value := shareLink(raw); value != "" {
			if !originalLinks[value] {
				originalLinks[value] = true
				shareCount++
			}
			if seen[value] || (mediaSearch && !matchedPost) || post.leadingShare != "" && value != post.leadingShare {
				return
			}
			seen[value] = true
			shareIndex = len(links)
			links = append(links, ChannelLink{Type: "115", URL: value})
			return
		}
		if seen[raw] || !strings.HasPrefix(strings.ToLower(raw), "ed2k://") {
			return
		}
		file, err := channelED2KIdentity(raw)
		if err != nil {
			return
		}
		originalLinks[raw] = true
		seen[raw] = true
		links = append(links, ChannelLink{Type: "ed2k", URL: raw, File: file})
	}
	for _, span := range channelURLPattern.FindAllStringIndex(body, -1) {
		add(message.Message[span[0]:span[1]], "", span[0], span[1])
	}
	for _, raw := range message.Entities {
		if entity, ok := raw.(*tg.MessageEntityTextURL); ok {
			start, end, label := -1, -1, ""
			if len(body) != len(message.Message) && channelTextByteOffset(body, entity.Offset+entity.Length) < 0 {
				continue
			}
			if mediaSearch && post.collection && entity.Length > 0 {
				start = channelTextByteOffset(message.Message, entity.Offset)
				end = channelTextByteOffset(message.Message, entity.Offset+entity.Length)
				if start >= 0 && end > start {
					label = message.Message[start:end]
				}
			}
			add(entity.URL, label, start, end)
		}
	}
	if markup, ok := message.ReplyMarkup.(*tg.ReplyInlineMarkup); ok {
		for _, row := range markup.Rows {
			for _, raw := range row.Buttons {
				if button, ok := raw.(*tg.KeyboardButtonURL); ok {
					add(button.URL, button.Text, -1, -1)
				}
			}
		}
	}
	// 标题后置的帖子必须能够唯一关联分享，包括隐藏链接与按钮。
	if post.leadingShare != "" && (len(originalLinks) > 1 || len(sources) > 0) && shareIndex >= 0 {
		links = append(links[:shareIndex], links[shareIndex+1:]...)
		shareIndex = -1
	}
	// 过滤前统计原帖链接，防止多文件帖删到只剩一个后误继承。
	if shareCount == 1 && shareIndex >= 0 {
		links[shareIndex].URL = shareWithPassword(links[shareIndex].URL, body)
	}
	if mediaSearch {
		allowInheritance := len(originalLinks) == len(links) && len(sources) == 0 && len(body) == len(message.Message)
		links = matcher.filterLinks(links, post, allowInheritance)
	}
	if len(links) == 0 && len(sources) == 0 {
		if matcher.rejected != nil {
			matcher.rejected(post)
		}
		return ChannelResource{}, false
	}
	if !mediaSearch && target.Title != "" && !channelRelevant(message.Message, links, target.Title) {
		return ChannelResource{}, false
	}
	title, metadataTitle, metadataText := post.title, post.title, body
	switch {
	case !mediaSearch:
		title = channelLegacyTitle(message.Message, target.Title)
		metadataTitle = title
	case !matchedPost:
		title, metadataTitle, metadataText = target.Title, "", ""
		if len(links) == 0 && !post.collection {
			title = "频道资源"
		}
		if len(links) == 1 && links[0].File != nil {
			title = links[0].File.Name
		}
	case len(originalLinks) != len(links) || len(sources) > 0 && len(links) > 0:
		// 部分链接被排除后，原帖规格与体积可能属于被排除的文件。
		metadataTitle, metadataText = "", ""
	}
	if title == "" {
		title = target.Title
	}
	if runes := []rune(title); len(runes) > 240 {
		if metadataTitle == title {
			metadataTitle = string(runes[:240])
		}
		title = string(runes[:240])
	}
	if matchedPost && metadataText != "" && len(links) > 0 && shareCount == 0 {
		metadataText = post.header
	}
	metadata := channelMetadata(metadataTitle, metadataText, links)
	if !mediaSearch {
		title = channelDisplayTitle(title, metadata)
	}
	path := "c/" + channel.ID
	if channelUsernamePattern.MatchString(channel.Username) {
		path = channel.Username
	}
	return ChannelResource{ID: channel.ID + ":" + strconv.Itoa(message.ID), Title: title, Text: message.Message, Channel: channel, SourceURL: "https://t.me/" + path + "/" + strconv.Itoa(message.ID), PostedAt: time.Unix(int64(message.Date), 0).UTC(), Links: links, Metadata: metadata, Sources: sources}, true
}

func channelLegacyTitle(text, query string) string {
	title := "频道资源"
	queryKey := channelTextKey(query)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(strings.ToLower(line), "http") && !strings.HasPrefix(strings.ToLower(line), "ed2k:") {
			if title == "频道资源" {
				title = line
			}
			if queryKey != "" && strings.Contains(channelTextKey(line), queryKey) {
				title = line
				break
			}
		}
	}
	return title
}

// 合集不能以整帖命中给所有条目授权，只有链接自己的标题或紧邻的小标题可以作为证据。
func channelCollectionSourceMatches(text, label string, start, end int, target ChannelSearchTarget) bool {
	if !channelGenericSourceLabel(label) {
		return channelMatchSourceLabel(label, target)
	}
	if start < 0 || end <= start || end > len(text) {
		return false
	}
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if next := strings.IndexByte(text[end:], '\n'); next >= 0 {
		lineEnd = end + next
	}
	before, after := text[lineStart:start], text[end:lineEnd]
	earlier := channelURLPattern.FindAllStringIndex(before, -1)
	if len(earlier) > 0 {
		before = before[earlier[len(earlier)-1][1]:]
	}
	if !channelGenericSourceLabel(before) {
		return channelMatchSourceLabel(before, target)
	}
	if len(earlier) == 0 && !channelURLPattern.MatchString(after) && !channelGenericSourceLabel(after) {
		return channelMatchSourceLabel(after, target)
	}
	previous := strings.TrimRight(text[:lineStart], " \t\r\n")
	previous = previous[strings.LastIndexByte(previous, '\n')+1:]
	// 链接列表只允许紧邻的独立标题作为证据，作品枚举或上一条链接不能替下一条背书。
	return len(earlier) == 0 && !channelURLPattern.MatchString(after) && !channelURLPattern.MatchString(previous) &&
		!strings.HasPrefix(channelTextKey(previous), "包含影片") && channelMatchSourceLabel(previous, target)
}

func channelGenericSourceLabel(text string) bool {
	switch channelTextKey(text) {
	case "", "链接", "清单", "查看", "查看清单", "点击跳转", "文件清单", "文件列表", "ed2k链接", "资源链接", "telegraph":
		return true
	}
	return false
}
