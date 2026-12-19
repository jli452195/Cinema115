package tmdb

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// AlternativeNames 仅在识别需要核对别名时查询。
func (c *Client) AlternativeNames(ctx context.Context, kind string, id int) ([]string, error) {
	if !validKind(kind) || id < 1 {
		return nil, ErrInput
	}
	var raw struct {
		ID          int `json:"id"`
		Alternative struct {
			Titles []struct {
				Title string `json:"title"`
			} `json:"titles"`
			Results []struct {
				Title string `json:"title"`
			} `json:"results"`
		} `json:"alternative_titles"`
		Translations struct {
			Items []struct {
				Data struct {
					Name  string `json:"name"`
					Title string `json:"title"`
				} `json:"data"`
			} `json:"translations"`
		} `json:"translations"`
	}
	if err := c.get(ctx, "/"+kind+"/"+strconv.Itoa(id), url.Values{"append_to_response": {"alternative_titles,translations"}}, &raw); err != nil {
		return nil, err
	}
	if raw.ID != id {
		return nil, ErrInput
	}
	names := make([]string, 0, len(raw.Alternative.Titles)+len(raw.Alternative.Results)+len(raw.Translations.Items))
	seen := make(map[string]bool, cap(names))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, item := range raw.Alternative.Titles {
		add(item.Title)
	}
	for _, item := range raw.Alternative.Results {
		add(item.Title)
	}
	for _, item := range raw.Translations.Items {
		add(item.Data.Name)
		add(item.Data.Title)
	}
	return names, nil
}
