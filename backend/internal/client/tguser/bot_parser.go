package tguser

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"github.com/gotd/td/tg"
	"strm115/backend/internal/client/resourcesearch"
)

type BotResourceVersion struct {
	ID         string           `json:"id"`
	GroupTitle string           `json:"groupTitle"`
	Title      string           `json:"title"`
	TMDBID     string           `json:"tmdbId,omitempty"`
	Quality    string           `json:"quality,omitempty"`
	Spec       string           `json:"spec,omitempty"`
	Size       string           `json:"size,omitempty"`
	Metadata   *ChannelMetadata `json:"metadata,omitempty"`
	Links      []BotVersionLink `json:"links"`
}

type BotVersionLink struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

type BotCallbackAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Count   int    `json:"count,omitempty"`
	Expired bool   `json:"expired,omitempty"`
}

const (
	botExport = "ed2k_export"
	botItem   = "ed2k_item"
)

func botMessage(m *tg.Message) resourcesearch.Message {
	msg := resourcesearch.Message{ID: m.ID, Text: m.Message, Entities: make([]resourcesearch.Entity, 0, len(m.Entities))}
	for _, e := range m.Entities {
		entity := resourcesearch.Entity{Offset: e.GetOffset(), Length: e.GetLength()}
		switch v := e.(type) {
		case *tg.MessageEntityBold:
			entity.Type = "bold"
		case *tg.MessageEntityTextURL:
			entity.Type, entity.URL = "text_link", v.URL
		case *tg.MessageEntityURL:
			entity.Type = "url"
		case *tg.MessageEntityCode:
			entity.Type = "code"
		case *tg.MessageEntityPre:
			entity.Type = "pre"
		default:
			continue
		}
		msg.Entities = append(msg.Entities, entity)
	}
	return msg
}

var itemButton = regexp.MustCompile(`(?i)^(?:S\d+E\d+|资源\s*\d+)$`)

func callbackKind(title string) string {
	title = strings.TrimSpace(strings.ReplaceAll(title, "\u00a0", " "))
	switch {
	case strings.Contains(title, "导出全部") && strings.Contains(strings.ToUpper(title), "ED2K"):
		return botExport
	case itemButton.MatchString(title) || strings.Contains(strings.ToUpper(title), "ED2K"):
		return botItem
	case strings.Contains(title, "下一页"):
		return "page"
	}
	return ""
}

func (c *Client) parse(m *tg.Message, botUsername, searchKey string) (SearchResult, bool, error) {
	peer, _ := m.FromID.(*tg.PeerUser)
	var peerID int64
	if peer != nil {
		peerID = peer.UserID
	}
	return c.parseBotReply(m, botUsername, searchKey, peerID)
}

func (c *Client) parseBotReply(m *tg.Message, botUsername, searchKey string, peerID int64) (SearchResult, bool, error) {
	msg := botMessage(m)
	parsed := resourcesearch.Parse(msg)
	result := SearchResult{Text: m.Message, Items: make([]Action, 0, len(parsed.Items)), Links: []string{}, Remaining: parsed.Remaining, Page: parsed.Page, Empty: parsed.Empty}
	seen := make(map[string]bool)
	addLink := func(raw string) {
		if value := shareLink(raw); value != "" && !seen[value] {
			seen[value] = true
			result.Links = append(result.Links, value)
		}
	}
	for _, version := range parsed.Versions {
		for _, item := range version.Links {
			addLink(item.URL)
		}
	}
	for _, e := range msg.Entities {
		if e.Type == "text_link" {
			addLink(e.URL)
		}
	}
	for _, raw := range webURL.FindAllString(m.Message, -1) {
		addLink(raw)
	}
	markup, _ := m.ReplyMarkup.(*tg.ReplyInlineMarkup)
	if markup != nil {
		for _, row := range markup.Rows {
			for _, raw := range row.Buttons {
				if b, ok := raw.(*tg.KeyboardButtonURL); ok {
					addLink(b.URL)
				}
			}
		}
	}
	// 全部链接收齐后再补提取码，保证直达动作和展示链接一致。
	if len(result.Links) == 1 {
		result.Links[0] = shareWithPassword(result.Links[0], strings.ReplaceAll(m.Message, "\u00a0", " "))
	}
	base := storedAction{message: m.ID, peer: peerID, searchKey: searchKey}
	prefix := strconv.Itoa(m.ID) + "-"
	if parsed.Page != nil {
		prefix += strconv.Itoa(*parsed.Page) + "-"
	}
	for i, v := range parsed.Versions {
		version := BotResourceVersion{ID: prefix + strconv.Itoa(i), GroupTitle: v.GroupTitle, Title: v.Title, TMDBID: v.TMDBID, Quality: v.Quality, Spec: v.Spec, Size: v.Size, Links: make([]BotVersionLink, 0, len(v.Links))}
		for _, item := range v.Links {
			action := base
			action.command, action.direct = botCommand(item.URL, botUsername), shareLink(item.URL)
			if action.command == "" && action.direct == "" {
				continue
			}
			if action.direct != "" && len(result.Links) == 1 {
				action.direct = result.Links[0]
			}
			entry, err := c.addAction(action, item.Title, "resource", item.TMDBID, item.Size)
			if err != nil {
				return result, false, err
			}
			// 季号不明确时保留手动取链动作，避免追更把裸集号当作整部资源。
			if !item.AmbiguousSeason {
				result.Items = append(result.Items, entry)
			}
			version.Links = append(version.Links, BotVersionLink{ID: entry.ID, Label: item.Label, URL: action.direct})
		}
		if len(version.Links) > 0 || len(v.Links) == 0 {
			version.Metadata = channelFactsLabel(channelFacts(v.Title), channelEpisode(v.Spec), v.Size)
			result.Versions = append(result.Versions, version)
		}
	}
	if markup != nil {
		for i, row := range markup.Rows {
			for j, raw := range row.Buttons {
				button, ok := raw.(*tg.KeyboardButtonCallback)
				if !ok || len(button.Data) == 0 {
					continue
				}
				kind := callbackKind(button.Text)
				if kind == "" {
					continue
				}
				action := base
				action.row, action.col, action.data = i, j, bytes.Clone(button.Data)
				entry, err := c.addAction(action, button.Text, kind, "", "")
				if err != nil {
					return result, false, err
				}
				callback := BotCallbackAction{ID: entry.ID, Label: button.Text, Kind: kind}
				switch kind {
				case "page":
					result.Items = append(result.Items, entry)
				case botExport:
					result.ED2KExport = &callback
				case botItem:
					result.ED2KActions = append(result.ED2KActions, callback)
				}
			}
		}
	}
	if result.ED2KExport != nil {
		result.ED2KExport.Count = len(result.ED2KActions)
	}
	recognized := parsed.Recognized || result.hasResources()
	for _, text := range []string{"认证", "权限", "次数不足", "次数已用完", "订阅", "请先加入", "操作频繁", "稍后再试"} {
		if strings.Contains(m.Message, text) {
			recognized = true
		}
	}
	return result, recognized, nil
}

func (r SearchResult) hasResources() bool {
	return len(r.Items)+len(r.Links)+len(r.Versions)+len(r.ED2KActions)+len(r.ED2KFiles) > 0 || r.ED2KExport != nil
}

func (a storedAction) matchesButton(m *tg.Message) bool {
	markup, ok := m.ReplyMarkup.(*tg.ReplyInlineMarkup)
	if !ok || a.row >= len(markup.Rows) || a.col >= len(markup.Rows[a.row].Buttons) {
		return false
	}
	button, ok := markup.Rows[a.row].Buttons[a.col].(*tg.KeyboardButtonCallback)
	return ok && callbackKind(button.Text) == a.kind && bytes.Equal(button.Data, a.data)
}
