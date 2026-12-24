package mediafacts

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var identityTitleSeparators = strings.NewReplacer("_", " ", ".", " ")

var identitySquareBlock = regexp.MustCompile(`^(?:\[([^\[\]【】]*)\]|【([^\[\]【】]*)】)`)
var identityTitleYear = regexp.MustCompile(`^(.+?)[\s\p{Zs}]+((?:19|20)[0-9]{2})$`)

// 仅首个配对方括号内的“片名 空格 年份”构成明确声明，普通发布组和数字片名沿用原解析。
func identityBracketedRelease(value string, out *Identity) (string, string) {
	if !strings.HasPrefix(value, "[") && !strings.HasPrefix(value, "【") {
		return "", ""
	}
	block := identitySquareBlock.FindStringSubmatch(value)
	if block == nil {
		return "", ""
	}
	parts := identityTitleYear.FindStringSubmatch(strings.TrimSpace(block[1] + block[2]))
	if parts == nil {
		return "", ""
	}
	title, year := strings.TrimSpace(parts[1]), parts[2]
	if identityGroup.MatchString(title) || !strings.ContainsFunc(title, unicode.IsLetter) || identityBareEpisode.MatchString(title) ||
		identitySeason.MatchString(title) || identityEpisode.MatchString(title) || coordinateExtraEpisode.MatchString(title) ||
		identityEpisodeCount.MatchString(title) || identitySpec.MatchString(title) {
		return "", ""
	}
	tail := strings.TrimSpace(identityID.ReplaceAllString(value[len(block[0]):], ""))
	// 附加标签也可能是另一份片名与年份声明，先排除分辨率和年份范围再逐个核对。
	checkYears := func(text string) [][]int {
		years := identityYearIndices(text, true)
		for _, span := range years {
			if text[span[0]:span[1]] != year {
				identityAddConflict(out, "YEAR_CONFLICT")
				break
			}
		}
		return years
	}
	for {
		tag := identitySquareBlock.FindStringSubmatch(tail)
		if tag == nil {
			break
		}
		checkYears(tag[1] + tag[2])
		tail = strings.TrimSpace(tail[len(tag[0]):])
	}
	// 只核对规格或季集之前的发行年，分集名和规格中的数字不参与比较。
	for _, pattern := range []*regexp.Regexp{identitySeason, identityExplicitEpisode, coordinateExtraEpisode, identitySpec, identityVersion, identitySpecial, identityMovieTag} {
		if loc := pattern.FindStringIndex(tail); loc != nil {
			tail = tail[:loc[0]]
		}
	}
	// 方括号数字也能表示集号，独立的四位发行年仍需参与一致性校验。
	if loc := identityEpisode.FindStringIndex(tail); loc != nil && !identityYear.MatchString(tail[loc[0]:loc[1]]) {
		tail = tail[:loc[0]]
	}
	if years := checkYears(tail); len(years) > 0 {
		tail = tail[:years[0][0]]
	}
	if _, english := identityBilingualTitles("[" + title + "]" + tail); english != "" {
		return "[" + title + "]." + english, year
	}
	return title, year
}

// 先按原始分隔符判断双语边界，避免单侧去掉中文标题的左括号。
func identityTitles(raw string) (string, string, string) {
	chinese, english := identityBilingualTitles(raw)
	if chinese != "" {
		return chinese + " " + english, chinese, english
	}
	return strings.Trim(identityTitleSeparators.Replace(raw), " []【】()（）-"), "", ""
}

// 明确的中英文双标题最多产生两个完整名称，纯空格混排或标题内嵌英文不拆分。
func identityBilingualTitles(raw string) (string, string) {
	raw = strings.Trim(raw, " ._\t\r\n-")
	// 年份截断点可能位于配对括号内部，去掉截断后残留的末尾左括号。
	raw = strings.TrimRight(raw, " ._\t\r\n-([【（{")
	if raw == "" || utf8.RuneCountInString(raw) > 400 {
		return "", ""
	}
	chinese, english := "", ""
	bracketed := false
	for _, pair := range [][2]string{{"[", "]"}, {"【", "】"}, {"(", ")"}, {"（", "）"}} {
		if !strings.HasPrefix(raw, pair[0]) {
			continue
		}
		end := strings.Index(raw, pair[1])
		if end < 0 {
			return "", ""
		}
		chinese = strings.TrimSpace(raw[len(pair[0]):end])
		english = strings.Trim(raw[end+len(pair[1]):], " ._\t\r\n-")
		bracketed = true
		break
	}
	if chinese == "" {
		start := identityChinesePrefix(raw)
		boundary := start + strings.IndexFunc(raw[start:], func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' })
		if boundary <= start || raw[boundary-1] != '.' && raw[boundary-1] != '_' {
			return "", ""
		}
		chinese, english = strings.Trim(raw[:boundary], " ._\t\r\n-"), raw[boundary:]
	}
	chinese = strings.TrimSpace(identityTitleSeparators.Replace(chinese))
	english = strings.Join(strings.Fields(identityTitleSeparators.Replace(english)), " ")
	if !identityChineseTitle(chinese) || !identityEnglishTitle(english, bracketed) {
		return "", ""
	}
	return chinese, english
}

// 只接受紧贴汉字的前置短缩写，不放宽标题中间的英文或独立发布标签。
func identityChinesePrefix(title string) int {
	for i, r := range title {
		if i > 4 {
			break
		}
		if unicode.Is(unicode.Han, r) {
			return i
		}
		if r < 'A' || r > 'Z' {
			break
		}
	}
	return 0
}

func identityChineseTitle(title string) bool {
	if utf8.RuneCountInString(title) > 200 {
		return false
	}
	title = title[identityChinesePrefix(title):]
	count := 0
	for _, r := range title {
		switch {
		case unicode.Is(unicode.Han, r):
			count++
		case unicode.IsDigit(r), unicode.IsSpace(r), strings.ContainsRune("，。！？：；、·—-,'!?:;", r):
		default:
			return false
		}
	}
	return count >= 2
}

func identityEnglishTitle(title string, bracketed bool) bool {
	if len(title) > 200 {
		return false
	}
	letters, words := 0, 0
	inWord := false
	for _, r := range title {
		if r == ' ' {
			inWord = false
		}
		switch {
		case r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z':
			letters++
			if !inWord {
				words++
			}
			inWord = true
		case r >= '0' && r <= '9', strings.ContainsRune(" ,'-!?:;&", r):
		default:
			return false
		}
	}
	if words >= 2 || bracketed && letters == len(title) {
		return letters >= 5
	}
	// 点号或下划线后的单词必须是纯英文片名，排除缩写和发布修饰词。
	if words != 1 || letters != len(title) || letters < 4 || title == strings.ToUpper(title) {
		return false
	}
	switch strings.ToLower(title) {
	case "complete", "special", "specials", "uncut", "extended", "unrated", "remastered", "proper",
		"repack", "final", "edition", "version", "bonus", "extras", "sample", "preview":
		return false
	}
	return true
}
