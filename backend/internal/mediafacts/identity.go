package mediafacts

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"strm115/backend/internal/releaseparse"
)

// Identity contains filename declarations, not an established metadata match.
type Identity struct {
	Name   string `json:"name"`
	Year   string `json:"year,omitempty"`
	Kind   string `json:"kind,omitempty"`
	TMDBID int    `json:"tmdbId,omitempty"`
	Season int    `json:"season"`
	// 明确双语边界中的完整标题独立保留，不能把任意关键词当成别名。
	ChineseTitle string `json:"chineseTitle,omitempty"`
	EnglishTitle string `json:"englishTitle,omitempty"`
	// Parent hints are independent declarations, not permission to replace a
	// filename identity with the contents of a mixed collection directory.
	ParentName     string `json:"parentName,omitempty"`
	YearFromParent bool   `json:"yearFromParent,omitempty"`
	// 括号或多个年份词元构成明确年份，跨语言名称尚未核实时也不能直接丢弃。
	YearExplicit   bool `json:"yearExplicit,omitempty"`
	SeasonExplicit bool `json:"seasonExplicit,omitempty"`
	// 目录层级来源不入快照，单独保留弱分类证据，避免重启后与明确类型混淆。
	KindFromCategory bool `json:"kindFromCategory,omitempty"`
	// 裸年份保留完整片名和“片名＋年份”两种解释，不能直接当作明确声明冲突。
	AlternativeName         string `json:"alternativeName,omitempty"`
	AlternativeYear         string `json:"alternativeYear,omitempty"`
	AlternativeChineseTitle string `json:"alternativeChineseTitle,omitempty"`
	AlternativeEnglishTitle string `json:"alternativeEnglishTitle,omitempty"`
	ContentType             string `json:"contentType,omitempty"`
	NameSource              string `json:"-"`
	YearSource              string `json:"-"`
	KindSource              string `json:"-"`
	TMDBIDSource            string `json:"-"`
	SeasonSource            string `json:"-"`
	ContentTypeSource       string `json:"-"`
	Conflict                string `json:"conflict,omitempty"`
}

var identityID = regexp.MustCompile(`(?i)[\[{]tmdb(?:id)?[=-](\d+)[\]}]`)
var identityYear = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:19|20)\d{2})`)
var identityYearRange = regexp.MustCompile(`(?:19|20)\d{2}\s*[-~～至到]\s*(?:19|20)\d{2}`)
var identitySeason = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:S|SEASON[ ._-]*)(\d{1,4}))(?:E|$|[^0-9])|第\s*([0-9一二三四五六七八九十]+)\s*季`)
var identityExplicitEpisode = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:EPISODE|EP)[ ._-]*\d+)(?:v\d+)?(?:$|[^a-z0-9])|第\s*\d+\s*[集话話]`)
var identityEpisode = regexp.MustCompile(`(?i)(?:^|[ ._\-])S\d{1,4}[ ._-]*E\d+|(?:^|[ ._\-])(?:EPISODE|EP|E)[ ._-]*\d+|[ ._]+-[ ._]*\d+|第\s*\d+\s*[集话話]|[\[【]\d{1,4}(?:v\d+)?[\]】]`)
var identitySpec = regexp.MustCompile(`(?i)(?:^|[ ._\[【(（-])(?:\d{3,4}[pi]|\d{3,4}\s*[x×]\s*\d{3,4}|[48]K|WEB[ ._-]?DL|WEBRIP|BLU[ ._-]?RAY|BD(?:RIP)?|REMUX|HDTV|HEVC|AVC|X26[45]|H[ .]?26[45]|AAC|FLAC|DUAL AUDIO|10BIT|CHS|CHT|SC_TC|GB|BIG5|MP4|MKV)(?:$|[^a-z0-9])`)
var identityGroup = regexp.MustCompile(`(?i)字幕[组組]|(?:SUBS?|RAWS?)$|^(?:SubsPlease|VCB(?:-S)?|Cleo|ANK|LoliHouse|Nix)(?:$|[-_ ])`)
var identitySpecial = regexp.MustCompile(`(?i)(?:^|[ ._\[【(（-])(?:NCOP|NCED|OVA|OAD|SP|PV|CM)(?:[0-9]|$|[^a-z0-9])|[\[【(（](?:SPECIALS?|BONUS|EXTRAS?|特典|番外|特别篇|特別篇)(?:\s*[0-9]+)?[\]】)）]`)
var identityMovie = regexp.MustCompile(`(?i)(?:^|[ ._\[【(（-])(?:MOVIE|FILM|GEKIJOUBAN)(?:$|[^a-z0-9])|剧场版|劇場版`)
var identityMovieTag = regexp.MustCompile(`(?i)[\[【(（](?:MOVIE|FILM)[\]】)）]`)
var identityEpisodeCount = regexp.MustCompile(`全\s*[0-9]+\s*[集话話]`)
var identityCollection = regexp.MustCompile(`(?i)合集|\bcollection\b`)
var identityNumericTitle = regexp.MustCompile(`^[1-9][0-9]*(?: +[0-9]+)*$`)
var identityBareEpisode = regexp.MustCompile(`(?i)^[0-9]{2,4}(?:v[0-9]+)?$`)
var identityVersion = regexp.MustCompile(`(?i)(?:^|[ ._-])(?:V|REV)[0-9]{1,3}(?:$|[^a-z0-9])`)

// ParseIdentity uses the file first and at most two meaningful parent folders.
// Generic download/library roots must be excluded by the caller.
func ParseIdentity(name string, parents ...string) Identity {
	out := Identity{Season: 1}
	parts := append([]string{strings.TrimSuffix(name, path.Ext(name))}, parents...)
	explicitEpisode := identityExplicitEpisode.MatchString(parts[0])
	tvContext := identitySeason.MatchString(parts[0]) || explicitEpisode
	for _, parent := range parents[:min(len(parents), 2)] {
		tvContext = tvContext || identitySeason.MatchString(parent) || identityEpisodeCount.MatchString(parent)
	}
	fileName, parentChosen := false, false
	specialFile := identitySpecial.MatchString(parts[0])
	if specialFile {
		out.Kind = "tv"
		out.KindSource = "filename"
	}
	for i, original := range parts {
		if i > 2 {
			break
		}
		if i > 0 && identityCollection.MatchString(original) {
			continue
		}
		source := "filename"
		if i > 0 {
			source = "parent:" + strconv.Itoa(i)
		}
		value := strings.TrimSpace(original)
		value = identityContentDeclaration(value, source, &out)
		for _, m := range identityID.FindAllStringSubmatch(value, -1) {
			id, _ := strconv.Atoi(m[1])
			if out.TMDBID == 0 {
				out.TMDBID = id
				out.TMDBIDSource = source
			} else if id > 0 && id != out.TMDBID {
				identityAddConflict(&out, "TMDB_ID_CONFLICT")
			}
		}
		value = identityID.ReplaceAllString(value, "")
		if m := identitySeason.FindStringSubmatch(value); m != nil {
			if (out.Kind == "" || i == 0 && specialFile) && (i == 0 || !specialFile) {
				out.Kind = "tv"
				out.KindSource = source
				out.SeasonExplicit = true
				out.SeasonSource = source
				if m[2] != "" {
					out.Season, _ = strconv.Atoi(m[2])
				} else {
					out.Season = chineseSeason(m[3])
				}
			}
		}
		if out.Kind == "" && identityMovie.MatchString(value) && (i == 0 || !specialFile) {
			out.Kind = "movie"
			out.KindSource = source
		}
		// 先从完整原文读取标识、类型和季集声明，再只对片名部分跳过附加标签。
		if title, year := identityBracketedRelease(strings.TrimSpace(original), &out); year != "" {
			value = title + " (" + year + ")"
		} else {
			value = identityStripGroup(value)
		}
		year, strongYear := identityYearDeclaration(value)
		ambiguousYear := year != nil && i == 0 && !tvContext && !strongYear
		end := len(value)
		if year != nil && !ambiguousYear {
			end = year[0]
		}
		// 英文季集标记前的边界可能是片名末尾的汉字，截断时只取标记自身的起点。
		for _, pattern := range []*regexp.Regexp{identitySeason, identityExplicitEpisode} {
			if loc := pattern.FindStringSubmatchIndex(value); loc != nil {
				end = min(end, max(loc[0], loc[2]))
			}
		}
		for _, pattern := range []*regexp.Regexp{identityYearRange, identityEpisode, identitySpec, identitySpecial, identityMovieTag, identityEpisodeCount} {
			if loc := pattern.FindStringIndex(value); loc != nil && loc[0] < end {
				// 破折号后的四位裸年份仍有片名和发行年两种解释。
				if pattern == identityEpisode && ambiguousYear && loc[1] == year[1] && loc[0] < year[0] {
					continue
				}
				end = loc[0]
			}
		}
		if ambiguousYear {
			if loc := identityVersion.FindStringIndex(value); loc != nil && loc[0] >= year[1] && loc[0] < end {
				end = loc[0]
			}
		}
		// 明确编号已提供截断位置，不能再用相同数字截掉编号前的正式片名。
		if !identityMovie.MatchString(value) && !identityEpisode.MatchString(value) && !(i == 0 && explicitEpisode) &&
			!ParseStandardCoordinates(value).Valid {
			parsed, err := releaseparse.Title(value)
			if err == nil && parsed.Kind == "episode" && identityBareEpisode.MatchString(parsed.RawEpisode) && (tvContext || year == nil && strings.HasPrefix(parsed.RawEpisode, "0")) {
				if start := strings.LastIndex(value[:end], parsed.RawEpisode); start > 0 {
					end = start
				}
			}
		}
		var title, alternative, chinese, english string
		if !ambiguousYear {
			title, chinese, english = identityTitles(value[:end])
		} else if year[0] < end {
			// 保留完整数字片名优先级，只有备选解释使用年份前的原始双语边界。
			alternative, chinese, english = identityTitles(value[:year[0]])
			title = strings.TrimSpace(alternative + " " + identityTitleSeparators.Replace(value[year[0]:end]))
		} else {
			title = strings.Trim(identityTitleSeparators.Replace(value[:end]), " []【】()（）-")
		}
		key := NameKey(title)
		if year != nil && !ambiguousYear && out.Year == "" {
			// 直接传入父目录时保留季包、电影标签和副标题的弱提示，普通异名目录不补裸年份。
			if !fileName || strongYear || key == NameKey(out.Name) || strings.HasPrefix(title, out.Name+" ") ||
				identitySeason.MatchString(value) || identityEpisodeCount.MatchString(value) || identityMovie.MatchString(value) {
				out.Year = value[year[0]:year[1]]
				out.YearFromParent = i > 0
				out.YearSource = source
				out.YearExplicit = strongYear
			}
		}
		// 独立四位年份可作电影片名，其余数字标题仍须发行年或标准坐标印证。
		digits := onlyDigits(key)
		numericTitle := i == 0 && digits && key != out.Year && IsNumericTitle(title) &&
			(year != nil && (strongYear || len(key) == 4) || !tvContext && len(title) == 4 && identityYear.MatchString(title) ||
				strings.Contains(title, " ") && ParseStandardCoordinates(value).Valid)
		if out.Name == "" && key != "" && (!digits || numericTitle) && key != "season" && key != "specials" && key != "sp" {
			out.Name = title
			out.NameSource = source
			if !ambiguousYear {
				out.ChineseTitle, out.EnglishTitle = chinese, english
			} else if altKey := NameKey(alternative); altKey != "" && altKey != key {
				out.AlternativeName, out.AlternativeYear = alternative, value[year[0]:year[1]]
				out.AlternativeChineseTitle, out.AlternativeEnglishTitle = chinese, english
			}
		}
		if i == 0 {
			fileName = out.Name != ""
		} else if fileName && !parentChosen && key != "" && !onlyDigits(key) && key != "season" && key != "specials" && key != "sp" {
			parentChosen = true
			if key != NameKey(out.Name) {
				out.ParentName = title
			}
		}
	}
	if explicitEpisode && out.Kind == "" {
		out.Kind, out.KindSource = "tv", "filename"
	}
	return out
}

// 年份词元须独立存在；开头数字标题、分辨率和合集范围不作发行年，采用最后一个有效年份。
func identityYearDeclaration(value string) ([]int, bool) {
	// 只扫描一次年份，同时保留开头数字标题对多年份解释的证据。
	indices := identityYearIndices(value, true)
	if len(indices) == 0 {
		return nil, false
	}
	year := indices[len(indices)-1]
	if year[0] == 0 {
		return nil, false
	}
	return year, len(indices) > 1 || identityBracketedYear(value, year)
}

func identityYearIndices(value string, leading bool) [][]int {
	ranges := append(identityYearRange.FindAllStringIndex(value, -1), resourceQuality.FindAllStringIndex(value, -1)...)
	found := make([][]int, 0, 2)
	for _, m := range identityYear.FindAllStringSubmatchIndex(value, -1) {
		start, end := m[2], m[3]
		if start == 0 && !leading || end < len(value) && numberingAlnum(value[end]) {
			continue
		}
		inRange := false
		for _, span := range ranges {
			inRange = inRange || start >= span[0] && end <= span[1]
		}
		if !inRange {
			found = append(found, []int{start, end})
		}
	}
	return found
}

// 配对括号提供发行年份证据，单独的裸年份仍可能属于作品标题。
func identityBracketedYear(value string, year []int) bool {
	left, right := strings.TrimSpace(value[:year[0]]), strings.TrimSpace(value[year[1]:])
	for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}, {"{", "}"}, {"（", "）"}, {"【", "】"}} {
		if strings.HasSuffix(left, pair[0]) && strings.HasPrefix(right, pair[1]) {
			return true
		}
	}
	return false
}

func identityStripGroup(value string) string {
	// 发布组附带年份时仍整体去除前缀，不能把发布年当作作品发行年。
	if block := identitySquareBlock.FindStringSubmatch(value); block != nil {
		parts := identityTitleYear.FindStringSubmatch(strings.TrimSpace(block[1] + block[2]))
		if parts != nil && identityGroup.MatchString(strings.TrimSpace(parts[1])) {
			return strings.TrimSpace(value[len(block[0]):])
		}
	}
	if !strings.HasPrefix(value, "[") {
		return value
	}
	end := strings.IndexByte(value, ']')
	if end <= 0 {
		return value
	}
	prefix, rest := value[1:end], strings.TrimSpace(value[end+1:])
	known := identityGroup.MatchString(prefix)
	// An unknown compact publisher needs a separate title after it. Never
	// remove [Work title] just because numbering or specifications follow.
	if !known && rest != "" && !strings.ContainsAny(prefix, " \t_") && !onlyDigits(prefix) && len(prefix) == len([]rune(prefix)) {
		candidate := strings.TrimLeft(rest, " ._-[]【】()（）")
		known = !identitySpec.MatchString("[" + prefix + "]")
		for _, pattern := range []*regexp.Regexp{identityEpisode, identitySeason, identitySpec, identitySpecial} {
			if m := pattern.FindStringIndex(candidate); m != nil && m[0] == 0 {
				known = false
			}
		}
		if candidate != "" && candidate[0] >= '0' && candidate[0] <= '9' {
			known = false
		}
	}
	if known {
		return rest
	}
	return value
}

// IsNumericTitle 只判断已解析标题的数字形态，不单独作为作品证据。
func IsNumericTitle(title string) bool {
	return identityNumericTitle.MatchString(title)
}

func onlyDigits(value string) bool {
	return strings.Trim(value, "0123456789") == ""
}

func chineseSeason(value string) int {
	if n, err := strconv.Atoi(value); err == nil {
		return n
	}
	digits := map[rune]int{'一': 1, '二': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	n, last := 0, 0
	for _, r := range value {
		if r == '十' {
			if last == 0 {
				last = 1
			}
			n += last * 10
			last = 0
		} else {
			last = digits[r]
		}
	}
	return n + last
}
