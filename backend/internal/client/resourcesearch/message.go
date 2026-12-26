package resourcesearch

import (
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Entity 使用 Telegram 的 UTF-16 偏移，不能按 UTF-8 字节截取中文和表情。
type Entity struct {
	Type   string
	Offset int
	Length int
	URL    string
}
type Message struct {
	ID       int
	Text     string
	Entities []Entity
}
type Resource struct {
	AmbiguousSeason bool   `json:"-"`
	Label           string `json:"label,omitempty"`
	Title           string `json:"title"`
	URL             string `json:"url"`
	TMDBID          string `json:"tmdbId,omitempty"`
	Size            string `json:"size,omitempty"`
}
type Version struct {
	GroupTitle, Title, TMDBID, Quality, Spec, Size string
	Links                                          []Resource
}

type Result struct {
	Versions   []Version  `json:"versions,omitempty"`
	MessageID  int        `json:"messageId"`
	Items      []Resource `json:"items"`
	Remaining  *int       `json:"remaining,omitempty"`
	Page       *int       `json:"page,omitempty"`
	Empty      bool       `json:"empty"`
	Recognized bool       `json:"recognized"`
}

var quotaPattern = regexp.MustCompile(`本月剩余次数\s*[:：]\s*(\d+)`)
var pagePattern = regexp.MustCompile(`第\s*(\d+)\s*页`)
var tmdbPattern = regexp.MustCompile(`(?i)\{tmdb\s*[-=:：]\s*(\d+)\}`)
var sizePattern = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?\s*(?:[KMGT]i?B|[KMGT]))(?:\s|$)`)

func number(pattern *regexp.Regexp, text string) *int {
	match := pattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return nil
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return nil
	}
	return &n
}

func label(units []uint16, offset, length int) string {
	if offset < 0 || length <= 0 || offset > len(units) || length > len(units)-offset {
		return ""
	}
	end := offset + length
	if offset > 0 && units[offset] >= 0xDC00 && units[offset] <= 0xDFFF {
		return ""
	}
	if end < len(units) && units[end] >= 0xDC00 && units[end] <= 0xDFFF {
		return ""
	}
	return string(utf16.Decode(units[offset:end]))
}

// 仅保留可点击的网页链接；这里不访问外部 URL，也不执行 Telegram 按钮。
func safeURL(value string) string {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.String()
}

// Span 保留原文实体及其所在行，避免归一化空白后按字节偏移截取。
type Span struct {
	Type, Text, URL string
	Line            int
}

func Project(message Message) []Span {
	units := utf16.Encode([]rune(message.Text))
	entities := append([]Entity(nil), message.Entities...)
	sort.SliceStable(entities, func(i, j int) bool { return entities[i].Offset < entities[j].Offset })
	spans := make([]Span, 0, len(entities))
	line, pos := 0, 0
	for _, e := range entities {
		value := label(units, e.Offset, e.Length)
		if value == "" {
			continue
		}
		for ; pos < e.Offset; pos++ {
			if units[pos] == '\n' {
				line++
			}
		}
		target := e.URL
		if e.Type == "url" {
			target = value
		}
		spans = append(spans, Span{Type: e.Type, Text: value, URL: target, Line: line})
	}
	return spans
}

func normalized(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\u00a0", " "))
}

var (
	qualityPrefix = regexp.MustCompile(`(?i)^(?:REMUX|DV|HDR|4K|1080P|热更|其他)$`)
	episodeLabel  = regexp.MustCompile(`(?i)^E\d{1,5}$`)
	seasonPattern = regexp.MustCompile(`(?i)\bS(\d{1,2})(?:\b|E)`)
	seasonRange   = regexp.MustCompile(`(?i)\bS\d{1,2}\s*[-~至～]\s*\d`)
	versionSize   = regexp.MustCompile(`(?i)\s*·\s*(\d+(?:\.\d+)?\s*(?:[KMGT]i?B|[KMGT]))$`)
)

func singleSeason(spec string) string {
	if seasonRange.MatchString(spec) {
		return ""
	}
	season := ""
	for _, m := range seasonPattern.FindAllStringSubmatch(spec, -1) {
		value := "S" + m[1]
		if len(value) == 2 {
			value = "S0" + m[1]
		}
		if season != "" && value != season {
			return ""
		}
		season = value
	}
	return season
}

func (v *Version) complete() {
	if v.Quality == "" {
		return
	}
	if match := versionSize.FindStringSubmatch(v.Spec); len(match) > 1 {
		v.Size = match[1]
		v.Spec = strings.TrimSpace(strings.TrimSuffix(v.Spec, match[0]))
	}
	v.Title = strings.TrimSpace(v.GroupTitle + " " + v.Quality + " " + v.Spec)
	season := singleSeason(v.Spec)
	for i := range v.Links {
		item := &v.Links[i]
		item.Title, item.TMDBID, item.Size = v.Title, v.TMDBID, v.Size
		if episodeLabel.MatchString(item.Label) {
			// 只把该集的编号传给追更，不能沿用整版集数范围和体积。
			item.Label = season + strings.ToUpper(item.Label)
			item.AmbiguousSeason = season == ""
			item.Title = v.GroupTitle + " " + item.Label + " " + v.Quality
			item.Size = ""
		} else if len(v.Links) > 1 && item.Label == "链接" {
			item.Label += " " + strconv.Itoa(i+1)
		}
	}
}

func TMDBID(title string) string {
	if m := tmdbPattern.FindStringSubmatch(title); len(m) > 1 {
		return m[1]
	}
	return ""
}

// Parse 按实体原始位置分行，分组仅在当前消息内生效。
func Parse(message Message) Result {
	spans := Project(message)
	text := normalized(message.Text)
	result := Result{MessageID: message.ID, Items: make([]Resource, 0, len(spans)), Remaining: number(quotaPattern, text), Page: number(pagePattern, text)}
	result.Empty = strings.Contains(text, "没有找到资源") || strings.Contains(text, "未找到资源")
	result.Recognized = result.Empty || strings.Contains(text, "资源列表")
	if !result.Recognized || result.Empty {
		return result
	}
	group := ""
	var current *Version
	seen := make(map[string]bool, len(spans))
	for line, raw := range strings.Split(message.Text, "\n") {
		value := normalized(raw)
		bold := ""
		var links []Resource
		for len(spans) > 0 && spans[0].Line == line {
			span := spans[0]
			spans = spans[1:]
			switch span.Type {
			case "bold":
				bold = normalized(span.Text)
			case "text_link", "url":
				target := safeURL(span.URL)
				title := normalized(span.Text)
				if target != "" && title != "" {
					links = append(links, Resource{Label: title, URL: target})
				}
			}
		}
		if value == "" || pagePattern.MatchString(value) {
			continue
		}
		if len(links) > 0 {
			if current != nil {
				current.Links = append(current.Links, links...)
				continue
			}
			// 旧版每个超链接自身就是一个完整版本。
			for _, item := range links {
				key := item.Label + "\x00" + item.URL
				if seen[key] {
					continue
				}
				seen[key] = true
				item.Title = item.Label
				item.TMDBID = TMDBID(item.Title)
				if matches := sizePattern.FindAllStringSubmatch(item.Title, -1); len(matches) > 0 {
					item.Size = matches[len(matches)-1][1]
				}
				item.Label = "网盘链接"
				result.Versions = append(result.Versions, Version{GroupTitle: item.Title, Title: item.Title, TMDBID: item.TMDBID, Size: item.Size, Links: []Resource{item}})
			}
			continue
		}
		if strings.HasPrefix(value, "[") && (bold == value || tmdbPattern.MatchString(value) || strings.Contains(value, ")")) {
			group, current = value, nil
			continue
		}
		if group == "" {
			continue
		}
		quality, spec, ok := strings.Cut(value, "·")
		quality = strings.TrimSpace(quality)
		if ok && quality != "" && (quality == bold || qualityPrefix.MatchString(quality)) {
			result.Versions = append(result.Versions, Version{GroupTitle: group, TMDBID: TMDBID(group), Quality: quality, Spec: strings.TrimSpace(spec), Links: []Resource{}})
			current = &result.Versions[len(result.Versions)-1]
		} else if current != nil && len(current.Links) == 0 && !versionSize.MatchString(current.Spec) {
			current.Spec += " " + value
		}
	}
	for i := range result.Versions {
		v := &result.Versions[i]
		v.complete()
		for _, item := range v.Links {
			if !item.AmbiguousSeason {
				result.Items = append(result.Items, item)
			}
		}
	}
	return result
}
