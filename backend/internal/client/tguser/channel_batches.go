package tguser

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/errgroup"
)

// 只保留当前频道的统计，不存帖子。采样不足、见过编号或编号曾命中的频道始终参与补查。
type channelIDHistory struct {
	samples   int
	misses    [3]string
	hasID     bool
	lastProbe time.Time
}

func (h *channelIDHistory) observe(m *tg.Message) {
	if h.hasID {
		return
	}
	h.samples++
	if channelTMDBID.MatchString(m.Message) || strings.Contains(strings.ToLower(m.Message), "themoviedb.org/") {
		h.hasID = true
		return
	}
	for _, raw := range m.Entities {
		if a, ok := raw.(*tg.MessageEntityTextURL); ok && telegraphTMDBURL.MatchString(channelTrimTMDBURL(a.URL)) {
			h.hasID = true
			return
		}
	}
	if markup, ok := m.ReplyMarkup.(*tg.ReplyInlineMarkup); ok {
		for _, row := range markup.Rows {
			for _, raw := range row.Buttons {
				if b, ok := raw.(*tg.KeyboardButtonURL); ok && telegraphTMDBURL.MatchString(channelTrimTMDBURL(b.URL)) {
					h.hasID = true
					return
				}
			}
		}
	}
}

func (h *channelIDHistory) record(id string, hit bool, now time.Time) {
	h.lastProbe = now
	if hit {
		h.hasID = true
		return
	}
	// 重复刷新同一作品不能让频道提前进入延后名单。
	for i, previous := range h.misses {
		if previous == id {
			return
		}
		if previous == "" {
			h.misses[i] = id
			return
		}
	}
}

func (h channelIDHistory) deferProbe(now time.Time) bool {
	return !h.hasID && h.samples >= 60 && h.misses[len(h.misses)-1] != "" && now.Before(h.lastProbe.Add(24*time.Hour))
}

// 自动补查复用同一次账号校验、连接和名称查询；只有整轮结束才发布新游标。
func (next *channelSearch) readBatches(ctx context.Context, api *tg.Client, lookup ChannelMediaLookup, manual, refresh bool) error {
	target := next.target
	// 并发频道共享一次查询。分页只复用成功的名称集合，不缓存请求上下文或临时错误。
	matcher := channelMediaMatcher{target: target}
	matcher.aliases = sync.OnceValue(func() *channelNameIndex {
		if next.fileNames == nil && lookup.Names != nil && target.TMDBID != "" {
			next.fileNames = channelFileNames(ctx, target, lookup.Names)
		}
		return next.fileNames
	})
	if lookup.Ambiguous != nil && target.TMDBID != "" && target.Year > 0 {
		matcher.ambiguous = sync.OnceValue(func() bool {
			if next.ambiguous == nil {
				checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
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

	next.result.Queries = 0
	next.result.Deferred = 0
	next.result.IDHits = 0
	next.result.PreviousItems = len(next.result.Items)
	started := time.Now()
	byID := false
	for batch := 0; ; batch++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		indices := make([]int, 0, channelSearchBatchSize)
		for step := 0; step < len(next.positions) && len(indices) < channelSearchBatchSize; step++ {
			i := (next.next + step) % len(next.positions)
			p := next.positions[i]
			if byID {
				if !p.idPending {
					continue
				}
				if !refresh && p.history.deferProbe(time.Now()) {
					next.result.Deferred++
					continue
				}
			} else if p.done && !p.idPending {
				continue
			}
			indices = append(indices, i)
		}
		if len(indices) == 0 {
			return nil
		}
		// 不在慢连接上连续占用搜索队列，剩余进度交给手动加载。
		if batch > 0 && time.Since(started) >= 12*time.Second {
			return nil
		}
		if batch > 0 && lookup.Progress != nil {
			phase := "more"
			if byID {
				phase = "id"
			}
			lookup.Progress(phase)
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if err := next.readBatch(ctx, api, matcher, indices); err != nil {
			return err
		}
		r := &next.result
		if byID || r.IDQueries > 0 || len(r.Items) > 0 || r.Partial || r.Truncated || r.RetryAt != nil || target.TMDBID == "" || target.TMDBID == target.Title {
			return nil
		}
		// 超时或限流后由用户续查片名。查完仍为空时给编号留入口，但不追加自动请求。
		if manual && r.HasMore {
			return nil
		}
		if r.HasMore && batch+1 < channelAutoTitleBatches {
			continue
		}
		// 低收益频道只推迟到手动加载，刷新时也会重新探测，不永久丢弃候选。
		byID = true
		for i := range next.positions {
			if next.positions[i].searched {
				next.positions[i].idPending = true
				r.HasMore = true
			}
		}
		if manual {
			return nil
		}
	}
}

func (next *channelSearch) readBatch(ctx context.Context, api *tg.Client, matcher channelMediaMatcher, indices []int) error {
	type page struct {
		items      []ChannelResource
		position   channelPosition
		retry      time.Time
		scanned    int
		idQueries  int
		queries    int
		conflicts  int
		unverified int
	}
	pages := make([]page, len(indices))
	var limited atomic.Bool
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(3)
	for j, index := range indices {
		group.Go(func() error {
			position := next.positions[index]
			pages[j].position = position
			if limited.Load() {
				return nil
			}
			requestCtx, cancel := context.WithTimeout(groupCtx, 8*time.Second)
			defer cancel()
			query, start := next.target.Title, position.offset
			if position.idPending {
				query, start = next.target.TMDBID, position.idOffset
				pages[j].idQueries++
			}
			pages[j].queries++
			local := matcher
			local.rejected = func(post channelPostMatch) {
				if post.level == channelPostConflict {
					pages[j].conflicts++
				} else if !post.matched() {
					pages[j].unverified++
				}
			}
			items, offset, done, err := searchChannelPage(requestCtx, api, position.peer, local, query, start, &pages[j].scanned, &position.history)
			if groupCtx.Err() != nil {
				return groupCtx.Err()
			}
			if err != nil {
				if tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "SESSION_REVOKED", "SESSION_EXPIRED") {
					return ErrLogin
				}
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
					if start == 0 || len(items) > 0 {
						position.history.record(query, len(items) > 0, time.Now())
					}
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
	capacity := len(next.result.Items)
	for _, page := range pages {
		capacity += len(page.items)
	}
	items := make([]ChannelResource, 0, capacity)
	items = append(items, next.result.Items...)
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		seen[item.ID] = true
	}
	var retryAt time.Time
	scanned, filtered, idQueries := next.result.Scanned, next.result.Filtered, next.result.IDQueries
	for j, page := range pages {
		next.result.Queries += page.queries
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
				if page.idQueries > 0 {
					next.result.IDHits++
				}
				items = append(items, item)
			}
		}
	}

	// 保留旧结果顺序，增量分页只能对本次新增的部分排序。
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

	r := &next.result
	r.Items, r.Warnings, r.HasMore = items, warnings, hasMore
	r.Partial, r.ExpiresAt, r.Truncated = len(warnings) > 0, next.expires, truncated
	r.Scanned, r.Filtered, r.IDQueries = scanned, filtered, idQueries
	r.RetryAt = nil
	if !retryAt.IsZero() {
		r.RetryAt = &retryAt
	}
	return nil
}
