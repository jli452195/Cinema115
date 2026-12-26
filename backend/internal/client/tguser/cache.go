package tguser

import (
	"slices"
	"time"
)

const searchCacheTTL = 24 * time.Hour
const searchCacheLimit = 64

type cachedSearch struct {
	result  SearchResult
	expires time.Time
}

// 调用方持有 mu；登录身份变化时同时作废缓存与资源操作标识。
func (c *Client) clearSearchLocked() {
	c.clearBotSearchLocked()
	c.channelHints = nil
	c.channelSearches = nil
	c.telegraphCache = nil
}

func (c *Client) clearBotSearchLocked() {
	c.searchCache = make(map[string]cachedSearch)
	c.results = make(map[string]storedAction)
}

func cloneBotMetadata(m *ChannelMetadata) *ChannelMetadata {
	if m == nil {
		return nil
	}
	copy := *m
	copy.Specs = slices.Clone(m.Specs)
	if m.Season != nil {
		value := *m.Season
		copy.Season = &value
	}
	if m.EpisodeNumber != nil {
		value := *m.EpisodeNumber
		copy.EpisodeNumber = &value
	}
	return &copy
}

func cloneBotFiles(files []BotED2KFile) []BotED2KFile {
	files = slices.Clone(files)
	for i := range files {
		files[i].Metadata = cloneBotMetadata(files[i].Metadata)
	}
	return files
}

// 缓存独立副本，避免调用方修改链接或配额指针后污染下次响应。
func cloneResult(result SearchResult) SearchResult {
	result.Versions = slices.Clone(result.Versions)
	for i := range result.Versions {
		v := &result.Versions[i]
		v.Links = slices.Clone(v.Links)
		v.Metadata = cloneBotMetadata(v.Metadata)
	}
	if result.ED2KExport != nil {
		value := *result.ED2KExport
		result.ED2KExport = &value
	}
	result.ED2KActions = slices.Clone(result.ED2KActions)
	result.ED2KFiles = cloneBotFiles(result.ED2KFiles)
	result.resolved = cloneBotFiles(result.resolved)
	result.Items = append([]Action{}, result.Items...)
	result.Links = append([]string{}, result.Links...)
	if result.Remaining != nil {
		value := *result.Remaining
		result.Remaining = &value
	}
	if result.Page != nil {
		value := *result.Page
		result.Page = &value
	}
	if result.ExpiresAt != nil {
		value := *result.ExpiresAt
		result.ExpiresAt = &value
	}
	return result
}

func (c *Client) cachedResult(key string, now time.Time) (SearchResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cachedResultLocked(key, now)
}

func (c *Client) cachedResultLocked(key string, now time.Time) (SearchResult, bool) {
	entry, ok := c.searchCache[key]
	if !ok {
		return SearchResult{}, false
	}
	valid := now.Before(entry.expires)
	// 操作标识可能因容量限制提前淘汰，不能返回已无法点选的资源列表。
	for _, item := range entry.result.Items {
		action, exists := c.results[item.ID]
		valid = valid && exists && now.Before(action.expires)
	}
	for _, version := range entry.result.Versions {
		for _, link := range version.Links {
			valid = valid && now.Before(c.results[link.ID].expires)
		}
	}
	if !valid {
		delete(c.searchCache, key)
		return SearchResult{}, false
	}
	result := cloneResult(entry.result)
	// 回调失效不影响已取得的文件和直链。
	expired := func(id string) bool { return !now.Before(c.results[id].expires) }
	if result.ED2KExport != nil && expired(result.ED2KExport.ID) {
		result.ED2KExport.Expired = true
	}
	for i := range result.ED2KActions {
		if expired(result.ED2KActions[i].ID) {
			result.ED2KActions[i].Expired = true
		}
	}
	result.Cached = true
	return result, true
}

func (c *Client) cacheResult(key string, result SearchResult, now time.Time) SearchResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cacheResultLocked(key, result, now)
}

func (c *Client) cacheResultLocked(key string, result SearchResult, now time.Time) SearchResult {
	// 权限、配额和其他提示不作为资源结果缓存；明确的“未找到”也缓存。
	if !result.Empty && !result.hasResources() {
		delete(c.searchCache, key)
		return result
	}
	expires := now.Add(searchCacheTTL)
	for _, item := range result.Items {
		action, ok := c.results[item.ID]
		if !ok || !now.Before(action.expires) {
			return result
		}
		if action.expires.Before(expires) {
			expires = action.expires
		}
	}
	if c.searchCache == nil {
		c.searchCache = make(map[string]cachedSearch, searchCacheLimit)
	}
	for id, entry := range c.searchCache {
		if !now.Before(entry.expires) {
			delete(c.searchCache, id)
		}
	}
	if _, exists := c.searchCache[key]; !exists && len(c.searchCache) >= searchCacheLimit {
		var oldest string
		var earliest time.Time
		for id, entry := range c.searchCache {
			if earliest.IsZero() || entry.expires.Before(earliest) {
				oldest, earliest = id, entry.expires
			}
		}
		delete(c.searchCache, oldest)
	}
	result.Cached = false
	result.ExpiresAt = &expires
	c.searchCache[key] = cachedSearch{result: cloneResult(result), expires: expires}
	return result
}

func (c *Client) previewAppendedResult(key string, result SearchResult, now time.Time) SearchResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if previous, ok := c.cachedResultLocked(key, now); ok {
		return cloneResult(appendSearchResults(previous, result))
	}
	return cloneResult(result)
}

func (c *Client) appendSearchResult(key string, result SearchResult, now time.Time) SearchResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if previous, ok := c.cachedResultLocked(key, now); ok {
		result = appendSearchResults(previous, result)
	}
	return c.cacheResultLocked(key, result, now)
}

// 搜索缓存保留所有已返回资源，但翻页动作只保留最新结果里的“下一页”。
func appendSearchResults(previous, next SearchResult) SearchResult {
	result := SearchResult{
		Versions:    slices.Concat(previous.Versions, next.Versions),
		ED2KExport:  next.ED2KExport,
		ED2KActions: next.ED2KActions,
		ED2KFiles:   previous.ED2KFiles,
		Items:       make([]Action, 0, len(previous.Items)+len(next.Items)),
		Links:       make([]string, 0, len(previous.Links)+len(next.Links)),
		Remaining:   next.Remaining,
		Page:        next.Page,
		Empty:       next.Empty,
		AllLoaded:   next.AllLoaded,
		Partial:     next.Partial,
		Warning:     next.Warning,
	}
	for _, item := range previous.Items {
		if item.Kind == "resource" {
			result.Items = append(result.Items, item)
		}
	}
	for _, item := range next.Items {
		if item.Kind == "resource" || item.Kind == "page" {
			result.Items = append(result.Items, item)
		}
	}
	result.Links = append(result.Links, previous.Links...)
	result.Links = append(result.Links, next.Links...)
	result.Text = previous.Text
	if result.Text != "" && next.Text != "" {
		result.Text += "\n\n"
	}
	result.Text += next.Text
	if result.Remaining == nil {
		result.Remaining = previous.Remaining
	}
	if result.Page == nil {
		result.Page = previous.Page
	}
	if previous.hasResources() {
		result.Empty = false
	}
	return result
}
