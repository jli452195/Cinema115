package jying

import (
	"encoding/json"
	"net/url"
	"strings"
)

type Badge struct {
	Code     string `json:"code"`
	Label    string `json:"label"`
	Category string `json:"category"`
	Count    int    `json:"count,omitempty"`
}

type Specs struct {
	Resolution       string   `json:"resolution"`
	HDR              string   `json:"hdr"`
	Audio            []string `json:"audio"`
	Source           string   `json:"source"`
	Codec            string   `json:"codec"`
	SubtitleLanguage string   `json:"subtitleLanguage"`
	SubtitleType     string   `json:"subtitleType"`
	FileSize         string   `json:"fileSize"`
	SeasonSpan       string   `json:"seasonSpan"`
	EpisodeRange     string   `json:"episodeRange"`
}

// 不同来源的规格可能使用标量、数组或区间对象。保留无法推断语义的区间原值。
func specText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case []any:
		var parts []string
		for _, item := range x {
			if text := specText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ", ")
	default:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
}

func (s *Specs) UnmarshalJSON(raw []byte) error {
	var values map[string]any
	if json.Unmarshal(raw, &values) != nil {
		values = nil
	}
	audio, ok := values["audio"].([]any)
	if !ok {
		audio = []any{values["audio"]}
	}
	*s = Specs{
		Resolution: specText(values["resolution"]), HDR: specText(values["hdr"]), Audio: []string{},
		Source: specText(values["source"]), Codec: specText(values["codec"]),
		SubtitleLanguage: specText(values["subtitle_language"]), SubtitleType: specText(values["subtitle_type"]),
		FileSize: specText(values["file_size"]), SeasonSpan: specText(values["season_span"]), EpisodeRange: specText(values["episode_range"]),
	}
	for _, a := range audio {
		if text := specText(a); text != "" {
			s.Audio = append(s.Audio, text)
		}
	}
	return nil
}

type ResourcePage struct {
	Status              string        `json:"status"`
	MovieID             int           `json:"movie_id"`
	HasMore             bool          `json:"has_more"`
	Resources           []RawResource `json:"resources"`
	AvailableSpecBadges []Badge       `json:"available_spec_badges"`
}

type RawResource struct {
	ID               int      `json:"id"`
	ResourceType     string   `json:"resource_type"`
	ShareLink        string   `json:"share_link"`
	ExtractionCode   string   `json:"extraction_code"`
	LinkExposed      bool     `json:"link_exposed"`
	LinkHiddenReason string   `json:"link_hidden_reason"`
	FileSize         string   `json:"file_size"`
	Resolution       string   `json:"resolution"`
	PackageKind      string   `json:"package_kind"`
	MatchScore       *float64 `json:"match_score"`
	Specs            Specs    `json:"specs"`
	SpecBadges       []string `json:"spec_badges"`
	SpecBadgeItems   []Badge  `json:"spec_badge_items"`
}

type Resource struct {
	ID               int      `json:"id"`
	Type             string   `json:"type"`
	TypeLabel        string   `json:"typeLabel"`
	Category         string   `json:"category"`
	RawType          string   `json:"rawType"`
	URL              string   `json:"url"`
	Password         string   `json:"password"`
	LinkExposed      bool     `json:"linkExposed"`
	LinkHiddenReason string   `json:"linkHiddenReason"`
	Size             string   `json:"size"`
	Resolution       string   `json:"resolution"`
	ResolutionLabel  string   `json:"resolutionLabel"`
	PackageKind      string   `json:"packageKind"`
	PackageKindLabel string   `json:"packageKindLabel"`
	MatchScore       *float64 `json:"matchScore"`
	Specs            Specs    `json:"specs"`
	SpecBadges       []string `json:"specBadges"`
	SpecBadgeItems   []Badge  `json:"specBadgeItems"`
}

var resourceTypes = []struct{ id, label, category string }{
	{"115", "115 网盘", "pan"}, {"magnet", "磁力链接", "magnet"}, {"ed2k", "电驴 ED2K", "ed2k"},
	{"quark", "夸克网盘", "pan"}, {"baidu", "百度网盘", "pan"}, {"aliyun", "阿里云盘", "pan"},
	{"guangya", "光鸭云盘", "pan"}, {"xunlei", "迅雷云盘", "pan"}, {"123", "123 云盘", "pan"},
	{"uc", "UC 网盘", "pan"}, {"tianyi", "天翼云盘", "pan"}, {"mobile", "移动云盘", "pan"}, {"other", "其他网盘", "pan"},
}

var packageLabels = map[string]string{
	"movie_file": "电影", "multi_season": "多季合集", "season_pack": "整季合集", "episode_pack": "多集包",
	"single_episode": "单集", "audio": "音频", "insufficient": "未分类",
}

func resourceRank(raw, link string) int {
	kind := strings.ToLower(strings.TrimSpace(raw))
	lower := strings.ToLower(strings.TrimSpace(link))
	switch {
	case strings.HasPrefix(lower, "magnet:?"):
		kind = "magnet"
	case strings.HasPrefix(lower, "ed2k://"):
		kind = "ed2k"
	default:
		if u, err := url.Parse(lower); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			for _, domain := range []string{"115.com", "115cdn.com", "anxia.com"} {
				if u.Hostname() == domain || strings.HasSuffix(u.Hostname(), "."+domain) {
					kind = "115"
					break
				}
			}
		}
	}
	switch kind {
	case "magnetlink":
		kind = "magnet"
	case "alipan":
		kind = "aliyun"
	case "pan123":
		kind = "123"
	}
	for rank, t := range resourceTypes {
		if kind == t.id {
			return rank
		}
	}
	return len(resourceTypes) - 1
}

// 资源地址会直接用于详情页的链接，只允许网盘网页和两种离线协议。
func visibleLink(link string) bool {
	lower := strings.ToLower(link)
	if strings.HasPrefix(lower, "magnet:?") || strings.HasPrefix(lower, "ed2k://") {
		return true
	}
	u, err := url.Parse(link)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func (page ResourcePage) Normalized() []Resource {
	// 分桶后顺序拼接，保证同种资源沿用上游顺序。
	buckets := make([][]Resource, len(resourceTypes))
	for _, r := range page.Resources {
		rank := resourceRank(r.ResourceType, r.ShareLink)
		t := resourceTypes[rank]
		resolution := strings.TrimSpace(r.Resolution)
		if resolution == "" {
			resolution = r.Specs.Resolution
		}
		label := strings.ToUpper(resolution)
		for _, b := range r.SpecBadgeItems {
			if b.Category == "resolution" && b.Label != "" && (resolution == "" || strings.EqualFold(b.Code, resolution)) {
				resolution, label = b.Code, b.Label
				break
			}
		}
		pkg := packageLabels[r.PackageKind]
		if pkg == "" {
			pkg = "未分类"
		}
		if r.Specs.Audio == nil {
			r.Specs.Audio = []string{}
		}
		item := Resource{ID: r.ID, Type: t.id, TypeLabel: t.label, Category: t.category, RawType: r.ResourceType,
			LinkExposed: r.LinkExposed, LinkHiddenReason: r.LinkHiddenReason, Size: r.FileSize,
			Resolution: resolution, ResolutionLabel: label, PackageKind: r.PackageKind, PackageKindLabel: pkg,
			MatchScore: r.MatchScore, Specs: r.Specs, SpecBadges: append([]string{}, r.SpecBadges...), SpecBadgeItems: append([]Badge{}, r.SpecBadgeItems...)}
		if r.LinkExposed {
			link := strings.TrimSpace(r.ShareLink)
			if visibleLink(link) {
				item.URL, item.Password = link, r.ExtractionCode
			} else {
				item.LinkExposed = false
				if item.LinkHiddenReason == "" {
					item.LinkHiddenReason = "资源链接不可用"
				}
			}
		}
		buckets[rank] = append(buckets[rank], item)
	}
	items := make([]Resource, 0, len(page.Resources))
	for _, bucket := range buckets {
		items = append(items, bucket...)
	}
	return items
}
