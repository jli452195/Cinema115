package tguser

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/naming"
	"strm115/backend/internal/recognition"
	"strm115/backend/internal/releaseparse"
)

// ChannelMetadata is an unverified description from a post or ED2K filename.
// It is only for display, never episode mapping or download authorization.
type ChannelMetadata struct {
	Episode       string   `json:"episode,omitempty"`
	Specs         []string `json:"specs,omitempty"`
	Size          string   `json:"size,omitempty"`
	Season        *int     `json:"season,omitempty"`
	EpisodeNumber *int     `json:"episodeNumber,omitempty"`
	Resolution    string   `json:"resolution,omitempty"`
	DynamicRange  string   `json:"dynamicRange,omitempty"`
	Source        string   `json:"source,omitempty"`
	Platform      string   `json:"platform,omitempty"`
	VideoCodec    string   `json:"videoCodec,omitempty"`
	BitDepth      string   `json:"bitDepth,omitempty"`
	FrameRate     string   `json:"frameRate,omitempty"`
	Audio         string   `json:"audio,omitempty"`
	Subtitles     string   `json:"subtitles,omitempty"`
	ReleaseGroup  string   `json:"releaseGroup,omitempty"`
}

var (
	channelInlineSize    = regexp.MustCompile(`(?i)\b[0-9]+(?:\.[0-9]+)?\s*(?:[KMGT]i?B|[MGT])\b`)
	channelDecimal       = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	channelSeasonEpisode = regexp.MustCompile(`(?i)S[0-9]{1,2}\s*E[0-9]{1,5}(?:\.[0-9]{1,3})?(?:\s*[-~～至]\s*(?:S[0-9]{1,2}\s*)?E?[0-9]{1,5}(?:\.[0-9]{1,3})?)?`)
	channelQualityDot    = regexp.MustCompile(`(?i)\.((?:480|576|720|1080|1440|2160|4320)[pi])\b`)
	channelDeclaredSize  = regexp.MustCompile(`(?i)^\s*([0-9]+(?:\.[0-9]+)?)\s*(TiB|GiB|MiB|KiB|TB|GB|MB|KB|B|T|G|M|K)\s*$`)
	channelTitlePrefix   = regexp.MustCompile(`^(?:影视|影視|剧集|劇集|电影|電影|名称|名稱|国产剧|國產劇|外语电影|外語電影|日番|番剧|番劇)\s*[:：]\s*`)
	channelExtraSpec     = regexp.MustCompile(`(?i)\bEDR\b|(?:简繁字幕|簡繁字幕|简体字幕|簡體字幕|繁体字幕|繁體字幕|中文字幕|中英字幕|中字|多音轨|多音軌|国语|國語|粤语|粵語|英语|英語|日语|日語)+`)
	channelDolbyVision   = regexp.MustCompile(`(?i)\bDolby\s*Vision\b`)
	channelSpecLine      = regexp.MustCompile(`(?i)^(?:热更\s+)?(?:[0-9]{3,4}[pi]|[48]k)\b`)
	channelLabelLine     = regexp.MustCompile(`^(季\s*集|集\s*数|集\s*數|质量|質量|画质|畫質|版本|规格|規格|字幕|音\s*轨|音\s*軌|大小|体\s*积|體\s*積|文件\s*大小)\s+(.+)$`)
	channelSingleEpisode = regexp.MustCompile(`^S([0-9]{1,2})E([0-9]{1,5})$`)
	channelNumberEpisode = regexp.MustCompile(`^第([0-9]{1,5})集$`)
	channelEpisodeYear   = regexp.MustCompile(`(?i)(S[0-9]{1,2}\s*E[0-9]{1,5})\.((?:19|20)[0-9]{2})([._ -]|$)`)
)

func channelTextKey(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, value)
}

func channelRelevant(text string, links []ChannelLink, query string) bool {
	key := channelTextKey(query)
	if key == "" { // Punctuation-only titles have no meaningful local comparison.
		return true
	}
	// Links and tracking parameters are not evidence of a matching title.
	if strings.Contains(channelTextKey(channelURLPattern.ReplaceAllString(text, " ")), key) {
		return true
	}
	for _, link := range links {
		if name, _ := channelED2KFile(link); name != "" && strings.Contains(channelTextKey(name), key) {
			return true
		}
	}
	return false
}

func channelED2KFile(link ChannelLink) (string, string) {
	if link.Type != "ed2k" {
		return "", ""
	}
	file := link.File
	if file == nil {
		var err error
		file, err = channelED2KIdentity(link.URL)
		if err != nil {
			return "", ""
		}
	}
	bytes, err := strconv.ParseUint(file.SizeBytes, 10, 63)
	if err != nil {
		return file.Name, ""
	}
	value, unit := float64(bytes), 0
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	return file.Name, strings.TrimRight(strings.TrimRight(strconv.FormatFloat(value, 'f', 2, 64), "0"), ".") + " " + units[unit]
}

// 云下载标识解析只校验协议与哈希；展示前还须拒绝损坏转义、控制字符和路径式文件名。
func channelED2KIdentity(raw string) (*ChannelFile, error) {
	resource, err := p115.ParseCloudResource(raw)
	if err != nil || resource.Protocol != "ed2k" {
		return nil, ErrInput
	}
	parts := strings.Split(raw, "|")
	name, err := url.PathUnescape(parts[2])
	if err != nil || !utf8.ValidString(name) || strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return nil, ErrInput
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return nil, ErrInput
		}
	}
	bytes, err := strconv.ParseUint(parts[3], 10, 63)
	if err != nil {
		return nil, ErrInput
	}
	return &ChannelFile{Name: name, Hash: resource.Hash, SizeBytes: strconv.FormatUint(bytes, 10)}, nil
}

func channelEpisode(text string) string {
	// 仅清洗集号识别输入，规格与体积仍从帖子原文提取。
	text = channelInlineSize.ReplaceAllString(text, " ")
	text = channelQualityDot.ReplaceAllString(text, " $1")
	// 集号后紧跟的四位年份是文件名字段，不能截成小数集号。
	text = channelEpisodeYear.ReplaceAllString(text, "$1 $2$3")
	values := make([]string, 0, 2)
	for _, span := range channelSeasonEpisode.FindAllStringIndex(text, -1) {
		ascii := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' }
		if span[0] > 0 && ascii(text[span[0]-1]) || span[1] < len(text) && ascii(text[span[1]]) {
			continue
		}
		value := strings.ToUpper(strings.Join(strings.Fields(text[span[0]:span[1]]), ""))
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	if len(values) == 1 {
		return values[0]
	}
	if len(values) > 1 {
		return "" // Different episodes are not a single file's episode label.
	}
	parsed, err := releaseparse.Title(text)
	if err == nil && parsed.Kind == "episode" && parsed.Episode != nil {
		return "第" + strconv.Itoa(*parsed.Episode) + "集"
	}
	if err == nil && (parsed.Kind == "batch" || parsed.Kind == "special") {
		if channelDecimal.MatchString(parsed.RawEpisode) {
			return ""
		}
		return parsed.RawEpisode
	}
	return ""
}

var channelEpisodeField = regexp.MustCompile(`(?i)^(?:文件|季\s*集|集\s*[数數])\s*[:：]?\s*(?:第\s*(\d{1,2})\s*季[ ·・,，/]*第\s*(\d{1,5})\s*集|S(\d{1,2})\s*E(\d{1,5}))\s*$`)

// 只接受独立的单季单集声明，不能从简介、更新进度或集数范围推断文件身份。
func channelHeaderEpisode(title, header string) (string, bool) {
	episode := ""
	for _, raw := range strings.Split(header, "\n") {
		line := channelHeaderText(raw)
		if channelMatchBody.MatchString(line) || strings.HasPrefix(line, "#") {
			break
		}
		m := channelEpisodeField.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		season, _ := strconv.Atoi(m[1] + m[3])
		number, _ := strconv.Atoi(m[2] + m[4])
		current := fmt.Sprintf("S%02dE%02d", season, number)
		if episode != "" && current != episode {
			return "", true
		}
		episode = current
	}
	if channelSeasonEpisode.MatchString(title) {
		fromTitle := channelEpisode(title)
		parts := channelSingleEpisode.FindStringSubmatch(fromTitle)
		if parts == nil {
			return "", episode != ""
		}
		if episode != "" && !channelEpisodeAgrees(fromTitle, episode) {
			return "", true
		}
		season, _ := strconv.Atoi(parts[1])
		number, _ := strconv.Atoi(parts[2])
		return fmt.Sprintf("S%02dE%02d", season, number), false
	}
	return episode, false
}

func channelEpisodeAgrees(file, post string) bool {
	p := channelSingleEpisode.FindStringSubmatch(post)
	if p == nil {
		return false
	}
	same := func(a, b string) bool { return strings.TrimLeft(a, "0") == strings.TrimLeft(b, "0") }
	if f := channelSingleEpisode.FindStringSubmatch(file); f != nil {
		return same(f[1], p[1]) && same(f[2], p[2])
	}
	f := channelNumberEpisode.FindStringSubmatch(file)
	return f != nil && same(f[1], p[2])
}

// 文件明确写出的规格优先，只有缺失且合并后无歧义的字段才可从帖子或清单补充。
func channelFileFacts(name, specs string) map[naming.Field]string {
	facts := channelFacts(name)
	if strings.TrimSpace(specs) == "" {
		return facts
	}
	extra := channelFacts(specs)
	combined := channelFacts(name + "\n[" + specs + "]")
	for field, value := range extra {
		if value != "" && facts[field] == "" && combined[field] == value {
			facts[field] = value
		}
	}
	return facts
}

// 外链版本只补充本组明确字段；真实文件的规格、季集和大小始终优先。
func channelGroupMetadata(link *ChannelLink, version, fields, subtitles string) {
	if link.File == nil {
		return
	}
	fileFacts := channelFileFacts(link.File.Name, version+"\n"+fields)
	if subtitles != "" && (link.Metadata == nil || link.Metadata.Subtitles == "") {
		fileFacts[naming.Languages] = subtitles
	}
	episode, size := "", ""
	if link.Metadata != nil {
		episode, size = link.Metadata.Episode, link.Metadata.Size
	}
	link.Metadata = channelFactsLabel(fileFacts, episode, size)
}

func channelMetadata(title, text string, links []ChannelLink) *ChannelMetadata {
	// 仅使用明确的标题、季集或规格字段。
	episodeText, specs, size := title, title, ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeftFunc(strings.TrimSpace(line), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		label, value, found := strings.Cut(strings.ReplaceAll(line, "：", ":"), ":")
		if !found {
			if match := channelLabelLine.FindStringSubmatch(line); len(match) == 3 {
				label, value, found = match[1], match[2], true
			}
		}
		if !found {
			if channelSpecLine.MatchString(line) {
				specs += "\n[" + line + "]"
			}
			continue
		}
		switch strings.Join(strings.Fields(label), "") {
		case "季集", "集数", "集數":
			episodeText += "\n" + value
		case "质量", "質量", "画质", "畫質", "版本", "规格", "規格", "字幕", "音轨", "音軌", "平台":
			specs += "\n[" + value + "]"
		case "大小", "体积", "體積", "文件大小":
			if match := channelDeclaredSize.FindStringSubmatch(value); match != nil {
				unit := strings.ToUpper(match[2])
				if len(unit) == 1 && unit != "B" {
					unit += "B"
				}
				if strings.HasSuffix(unit, "IB") {
					unit = unit[:1] + "iB"
				}
				size = match[1] + " " + unit
			}
		}
	}
	// 多文件只共享明确的整帖规格，不能把单集编号或总大小分配给每一集。
	declared, conflict := channelHeaderEpisode(title, text)
	if conflict {
		episodeText = ""
	}
	shared := len(links) > 1 && title != "" && !conflict && declared == "" && !channelMatchTVProgress.MatchString(title)
	for _, link := range links {
		shared = shared && link.Type == "ed2k"
	}
	for i := range links {
		if links[i].Type == "ed2k" && links[i].File == nil {
			links[i].File, _ = channelED2KIdentity(links[i].URL)
		}
		name, fileSize := channelED2KFile(links[i])
		facts := make(map[naming.Field]string)
		episode := ""
		if len(links) == 1 {
			if name == "" {
				facts, episode = channelFacts(specs), channelEpisode(episodeText)
			} else {
				facts = channelFileFacts(name, specs)
				episode = channelEpisode(name)
				if declared != "" && episode == "" {
					episode = channelFileEpisode(name)
				}
				switch {
				case episode == "" && channelSeasonEpisode.MatchString(name):
					// 文件自身含多个互相矛盾的季集，保持未知。
				case declared != "" && (episode == "" || channelEpisodeAgrees(episode, declared)):
					episode = declared
				case episode == "":
					episode = channelEpisode(episodeText)
				}
			}
			if fileSize == "" {
				fileSize = size
			}
		} else if name != "" && shared {
			facts, episode = channelFileFacts(name, specs), channelEpisode(name)
			if episode == "" && channelNumberedFile.MatchString(name) {
				episode = channelFileEpisode(name)
			}
		} else if name != "" {
			facts, episode = channelFacts(name), channelEpisode(name)
		} else if links[i].Type == "115" {
			// A 115 URL has no filename; keep explicit post fields on its
			// own link instead of lifting them to a multi-link card.
			facts, episode, fileSize = channelFacts(specs), channelEpisode(episodeText), size
		}
		links[i].Metadata = channelFactsLabel(facts, episode, fileSize)
	}
	if len(links) == 1 {
		metadata := links[0].Metadata
		links[0].Metadata = nil // One copy at card level; different files stay on their own rows.
		return metadata
	}
	return nil
}

func channelFacts(text string) map[naming.Field]string {
	text = channelDolbyVision.ReplaceAllString(text, "DoVi")
	// Values performs the shared title/spec scan once and also extracts the
	// filename quality tokens; avoid a second independent parse here.
	values := mediafacts.Values(text, releaseparse.Spec{}, "")
	values[naming.Languages], values[naming.SubtitleMode] = mediafacts.VideoSubtitleDisplayLabels(values[naming.Languages], values[naming.SubtitleMode])
	// 发布组和自定义平台复用当前词表；冲突只留空，不根据文件后缀猜发布组。
	if recognized, err := recognition.Current().Recognize(text); err == nil {
		groupsConflict, platformsConflict := false, false
		for _, conflict := range recognized.Conflicts {
			groupsConflict = groupsConflict || conflict.Kind == "groups"
			platformsConflict = platformsConflict || conflict.Kind == "platforms"
		}
		if !groupsConflict {
			values[naming.ReleaseGroup] = strings.Join(recognized.ReleaseGroups, "&")
		}
		if platformsConflict || len(recognized.Platforms) > 1 {
			values[naming.Platform] = ""
		} else if len(recognized.Platforms) == 1 {
			values[naming.Platform] = recognized.Platforms[0]
		}
	}
	// Retain explicit channel terms that the shared filename parser does not know.
	for _, span := range channelExtraSpec.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:span[0]])
		after, _ := utf8.DecodeRuneInString(text[span[1]:])
		if unicode.IsLetter(before) || unicode.IsDigit(before) || unicode.IsLetter(after) || unicode.IsDigit(after) {
			continue
		}
		value := text[span[0]:span[1]]
		if strings.EqualFold(value, "edr") {
			if values[naming.DynamicRange] == "" {
				values[naming.DynamicRange] = "EDR"
			}
		} else if !strings.Contains(values[naming.Languages], value) {
			values[naming.Languages] = strings.TrimSpace(values[naming.Languages] + " " + value)
		}
	}
	return values
}

func channelFactsLabel(values map[naming.Field]string, episode, size string) *ChannelMetadata {
	specs := make([]string, 0, 8)
	for _, field := range []naming.Field{naming.Resolution, naming.DynamicRange, naming.Source, naming.Platform, naming.VideoCodec, naming.BitDepth, naming.FrameRate, naming.AudioCodec, naming.Languages, naming.SubtitleMode, naming.ReleaseGroup} {
		value := values[field]
		if field == naming.AudioCodec {
			value = strings.TrimSpace(value + " " + values[naming.Channels] + " " + values[naming.AudioEffect])
		}
		if value != "" {
			specs = append(specs, value)
		}
	}
	if episode == "" && len(specs) == 0 && size == "" {
		return nil
	}
	metadata := &ChannelMetadata{Episode: episode, Specs: specs, Size: size,
		Resolution: values[naming.Resolution], DynamicRange: values[naming.DynamicRange], Source: values[naming.Source],
		Platform: values[naming.Platform], VideoCodec: values[naming.VideoCodec], BitDepth: values[naming.BitDepth], FrameRate: values[naming.FrameRate],
		Audio:     strings.TrimSpace(values[naming.AudioCodec] + " " + values[naming.Channels] + " " + values[naming.AudioEffect]),
		Subtitles: strings.TrimSpace(values[naming.Languages] + " " + values[naming.SubtitleMode]), ReleaseGroup: values[naming.ReleaseGroup]}
	if match := channelSingleEpisode.FindStringSubmatch(episode); match != nil {
		season, seasonErr := strconv.Atoi(match[1])
		number, numberErr := strconv.Atoi(match[2])
		if seasonErr == nil && numberErr == nil {
			metadata.Season, metadata.EpisodeNumber = &season, &number
		}
	} else if match := channelNumberEpisode.FindStringSubmatch(episode); match != nil {
		if number, err := strconv.Atoi(match[1]); err == nil {
			metadata.EpisodeNumber = &number
		}
	}
	return metadata
}

func channelDisplayTitle(title string, metadata *ChannelMetadata) string {
	title = strings.TrimLeftFunc(title, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("[【(（", r)
	})
	title = channelTitlePrefix.ReplaceAllString(title, "")
	if metadata != nil && metadata.Episode != "" {
		if trimmed := strings.TrimSpace(strings.TrimSuffix(title, metadata.Episode)); trimmed != "" {
			title = trimmed
		}
	}
	return title
}
