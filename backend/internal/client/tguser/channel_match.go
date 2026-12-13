package tguser

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"strm115/backend/internal/mediafacts"
)

type channelPostLevel uint8

const (
	channelPostUnverified channelPostLevel = iota
	channelPostMatched
	channelPostStrong
	channelPostConflict
)

type channelPostMatch struct {
	title           string
	level           channelPostLevel
	collection      bool
	leadingShare    string
	confirmedID     bool
	exactYear       bool
	ambiguous       bool
	episode         string
	episodeConflict bool
	header          string
}

func (p channelPostMatch) matched() bool {
	return p.level == channelPostMatched || p.level == channelPostStrong
}

var (
	channelTMDBID           = regexp.MustCompile(`(?i)[\[{]?tmdb(?:[ \t_]*id)?[ \t]*[-=:：][ \t]*([0-9]+)[\]}]?`)
	channelCategory         = regexp.MustCompile(`^(?:全集|更新)?【(国综|综艺|国产剧|国剧|美剧|韩剧|日剧|港剧|台剧|电视剧|剧集|动漫|动画|电影|纪录片)】$`)
	channelMatchTitleField  = regexp.MustCompile(`^(影视(?:名称)?|影視(?:名稱)?|剧集|劇集|电影(?:名称)?|電影(?:名稱)?|片名|剧名|劇名|名称|名稱|标题|標題|国产剧|國產劇|外语电影|外語電影|日番|番剧|番劇)\s*[:：]\s*(.*)$`)
	channelMatchBody        = regexp.MustCompile(`^(?:剧情简介|劇情簡介|剧情大纲|劇情大綱|简介|簡介|剧情|劇情|梗概|描述|主演|演员|演員|导演|導演|标签|標籤|相关影片|相關影片|相关推荐|相關推薦|猜你喜欢|猜你喜歡|推荐|推薦)(?:\s|[:：]|$)`)
	channelRecommendations  = regexp.MustCompile(`^(?:相关影片|相關影片|相关推荐|相關推薦|猜你喜欢|猜你喜歡|推荐|推薦)(?:\s|[:：]|$)`)
	channelMatchGreeting    = regexp.MustCompile(`^(?:固定招呼语|新片送达|新片送達|欢迎|歡迎|少爷|少爺|温馨提示|溫馨提示|资源更新|資源更新|每日更新|资源分享|資源分享|频道资源|頻道資源|115分享|115 分享|下载链接|下載連結|网盘链接|網盤連結|下载资源|下載資源|资源链接|資源連結|文件)(?:\s*[:：–—-]|[，,！!。]|$)|^(?:欢迎关注|歡迎關注)`)
	channelMatchField       = regexp.MustCompile(`^(?:季\s*集|季\s*[数數]|集\s*[数數]|[总總]集[数數]|[时時][长長]|质\s*量|質\s*量|画质|畫質|版本|规\s*格|規\s*格|字幕|音\s*[轨軌]|大小|体\s*积|體\s*積|文件大小|提取码|提取碼|访问码|密码|密碼|资源|資源|链接|連結|評分|评分|类型|類型|地区|地區|语言|語言|分享者|平台|年份|发行年份|發行年份|(?i:tmdb(?:[ \t_]*id)?|imdb))(?:\s|[:：]|$)`)
	channelMatchYearField   = regexp.MustCompile(`^(?:年份|发行年份|發行年份)\s*[:：]?\s*((?:19|20)[0-9]{2})\s*$`)
	channelMatchTechLine    = regexp.MustCompile(`^(?:简英|簡英|简中|簡中|国配|國配|国语|國語|简繁|簡繁|中字|中英|英语|英語|外挂|外掛|内封|內封|双语|雙語|多音轨|多音軌)\s+`)
	channelMatchTVField     = regexp.MustCompile(`^(?:季\s*集|季\s*[数數]|集\s*[数數]|[总總]集[数數])\s*[:：]?\s*(?:[Ss]?[0-9]|第\s*[一二三四五六七八九十零])`)
	channelMatchTVProgress  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:S[0-9]{1,4}[ ._-]*E|E(?:P(?:ISODE)?)?[ ._-]*)[0-9]+(?:$|[^a-z0-9])|(?:全|[总總]共|更新至\s*(?:第\s*)?)\s*[0-9一二三四五六七八九十零]+\s*[集话話]|第\s*[0-9一二三四五六七八九十零]+\s*[季集话話]`)
	channelMatchMovieTag    = regexp.MustCompile(`[\[【(（]\s*(?:电影|電影)(?:版)?\s*[\]】)）]`)
	channelMatchCollection  = regexp.MustCompile(`(?i)合集|合輯|系列(?:\s|[)）\]】]|$)|包含\s*[:：]?\s*(?:影片|作品|电影|電影|剧集|劇集)|[\[(（【]\s*collection\s*[\])）】]|\bcollection\s*$`)
	channelMatchContents    = regexp.MustCompile(`^包含\s*(?:影片|作品|电影|電影|剧集|劇集)\s*[:：]`)
	channelMatchBareNumber  = regexp.MustCompile(`(?i)^[0-9]{1,3}(?:v[0-9]+)?$`)
	channelMatchListItem    = regexp.MustCompile(`^(?:[0-9]{1,3}[.、:：)）]\s*|第\s*[0-9一二三四五六七八九十]+\s*部\s*[:：]?\s*)`)
	channelMatchBookTitle   = regexp.MustCompile(`^《([^《》]+)》\s*(.*)$`)
	channelMatchBookYear    = regexp.MustCompile(`^[(（]\s*(?:19|20)[0-9]{2}\s*[)）]\s*`)
	channelMatchPairedTitle = regexp.MustCompile(`^(.+?)\s*[(（]([^()（）]+)[)）](.*)$`)
)

// 独立的季集范围与文件元数据共用语法。季号之后只允许明确的集数、规格和字幕说明，
// 不能把“第五季 幕后纪录片”等另一个作品的标题截成剧名。
var channelTVProgress = regexp.MustCompile(`(?i)\s+(?:全\s*[0-9]{1,5}\s*集(?:\s+·\s+S[0-9]{1,2}E[0-9]{1,5}-E[0-9]{1,5})?|更新至\s*(?:第\s*)?[0-9]{1,5}\s*集|` + channelSeasonEpisode.String() + `)\s*$`)
var channelTVSeason = regexp.MustCompile(`(?i)\s+(?:第\s*[0-9一二三四五六七八九十零]{1,4}\s*季|S[0-9]{1,2})(?:\s+|$)`)
var channelTVSeasonField = regexp.MustCompile(`^(?:第[0-9一二三四五六七八九十零]+集|全\d+集|更新至第?\d+集|\d{1,4}[-~～至]\d{1,4}集?)$`)
var channelTVReleaseField = regexp.MustCompile(`(?i)^(?:(?:720|1080|2160|4320)[pi]?|[48]K|SDR|HDR(?:10\+?)?|DV|WEB-DL|AMZN源?|[\p{Han}]{1,12}字幕组(?:翻译)?(?:中英双语)?字幕(?:【\d+(?:\.\d+)?GB】)?|特效字幕|杜比视界(?:\+杜比全景声)?|\d+(?:\.\d+)?G(?:B)?|(?:国语|國語|粤语|粵語|双语|雙語)版?|简繁中字|簡繁中字|中文字幕|中字)$`)
var channelBracketYear = regexp.MustCompile(`[（(【\[]\s*((?:19|20)\d{2})(?:-\d\d-\d\d)?\s*[）)】\]]`)
var channelDerivative = regexp.MustCompile(`外传|外傳|前传|前傳|续集|續集|续篇|續篇|剧场版|劇場版|重制版|重製版|番外篇|幕后纪录片|幕後紀錄片`)

func channelTrimTVProgress(name string) string {
	if loc := channelTVSeason.FindStringIndex(name); loc != nil {
		for _, field := range strings.Fields(name[loc[1]:]) {
			if !channelTVReleaseField.MatchString(field) && !channelTVSeasonField.MatchString(field) {
				return name
			}
		}
		return name[:loc[0]]
	}
	// 从右往左逐个剥离独立规格，遇到无法确认的后缀就停止，保留外传、重制版等身份信息。
	for {
		if base := channelTVProgress.ReplaceAllString(name, ""); base != name {
			return base
		}
		at := strings.LastIndexFunc(name, unicode.IsSpace)
		if at < 0 || !channelTVReleaseField.MatchString(strings.TrimSpace(name[at:])) {
			return name
		}
		name = strings.TrimSpace(name[:at])
	}
}

func channelNameMatches(name string, target ChannelSearchTarget) bool {
	key := mediafacts.NameKey(name)
	return key != "" && (key == mediafacts.NameKey(target.Title) || key == mediafacts.NameKey(target.OriginalTitle))
}

func channelYearMatches(year int, target ChannelSearchTarget) bool {
	return year == 0 || target.Year == 0 || year >= target.Year-1 && year <= target.Year+1
}

func channelHeaderText(line string) string {
	return strings.TrimSpace(strings.TrimLeftFunc(line, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("《〈[【(（#", r)
	}))
}

// 只在作品标题、带标签的标题和头部字段里采信 TMDB 声明。
func channelMatchPost(message *tg.Message, target ChannelSearchTarget) channelPostMatch {
	var result channelPostMatch
	var plainTitle, explicitTitle, explicitName string
	var movieFields, tvFields, wrongYear, typedHeading, exactYear bool
	headerEnd := 0
header:
	for _, raw := range strings.Split(message.Message, "\n") {
		line := channelHeaderText(raw)
		if strings.HasPrefix(line, "#") || channelMatchBody.MatchString(line) {
			break
		}
		matches := channelMatchTitleField.FindStringSubmatch(line)
		category := channelCategory.FindStringSubmatch(line)
		switch {
		case channelEpisodeField.MatchString(line):
			tvFields = true
		case line == "" || channelMatchGreeting.MatchString(line):
			// 频道固定问候、提示和下载入口上的通用文案没有作品身份。
		case category != nil && plainTitle == "" && explicitTitle == "" && !channelNameMatches(line, target):
			switch category[1] {
			case "电影":
				movieFields = true
			case "纪录片", "动漫", "动画":
				// 这些分类既有电影也有剧集。
			default:
				tvFields = true
			}
		case matches != nil:
			value := channelHeaderText(matches[2])
			if value == "" {
				break
			}
			result.collection = result.collection || channelMatchCollection.MatchString(value) && !channelNameMatches(value, target)
			name := channelTitleIdentity(value).Name
			if explicitTitle == "" {
				explicitTitle, explicitName = value, name
			} else if explicitName != "" && name != "" && mediafacts.NameKey(explicitName) != mediafacts.NameKey(name) && !(channelNameMatches(explicitName, target) && channelNameMatches(name, target)) {
				result.collection = true
			}
			kind := channelTitleFieldKind(matches[1])
			movieFields, tvFields = movieFields || kind == "movie", tvFields || kind == "tv"
		case channelMatchField.MatchString(line) || channelSpecLine.MatchString(line) || channelMatchTechLine.MatchString(line):
			tvFields = tvFields || channelMatchTVField.MatchString(line)
			if yearField := channelMatchYearField.FindStringSubmatch(line); yearField != nil {
				year, _ := strconv.Atoi(yearField[1])
				wrongYear = wrongYear || !channelYearMatches(year, target)
				exactYear = exactYear || year == target.Year
			}
		case telegraphTMDBURL.MatchString(channelTrimTMDBURL(line)):
			// 独立的 TMDB 链接也是标题区的结构化声明。
			typedHeading = true
		case strings.HasPrefix(strings.ToLower(line), "http"), strings.HasPrefix(strings.ToLower(line), "ed2k:"):
			// 部分频道把分享放在标题之前。只跨过一条独占一行的分享，不能越过正文寻找片名。
			if typedHeading || plainTitle != "" || explicitTitle != "" || result.leadingShare != "" || len(strings.Fields(line)) != 1 {
				break header
			}
			result.leadingShare = shareLink(line)
			if result.leadingShare == "" {
				break header
			}
		case channelMatchCollection.MatchString(line) && !channelNameMatches(line, target) && !strings.ContainsAny(line, "。！？!?;"):
			result.collection = true
			if plainTitle == "" {
				plainTitle = line
			}
		default:
			if plainTitle != "" || explicitTitle != "" || strings.ContainsAny(line, "。！？!?") && !channelNameMatches(line, target) && !channelNameMatches(channelTitleIdentity(line).Name, target) {
				break header
			}
			plainTitle = line
		}
		headerEnd += len(raw) + 1
	}

	result.title = explicitTitle
	if result.title == "" {
		result.title = plainTitle
	}
	headerEnd = min(headerEnd, len(message.Message))
	if !result.collection {
		result.collection = channelAdditionalWorks(message.Message[headerEnd:], result.title, target)
	}
	if result.collection {
		return result
	}
	var wrongID, typedID bool
	head := message.Message[:headerEnd]
	for _, raw := range channelURLPattern.FindAllString(head, -1) {
		match, conflict := channelMatchTMDBURL(raw, target)
		typedID, wrongID = typedID || match, wrongID || conflict
	}
	for _, raw := range message.Entities {
		if anchor, ok := raw.(*tg.MessageEntityTextURL); ok && anchor.Length > 0 && anchor.Offset >= 0 {
			start := channelTextByteOffset(head, anchor.Offset)
			if start >= 0 && start < len(head) && channelTextByteOffset(head, anchor.Offset+anchor.Length) >= 0 {
				match, conflict := channelMatchTMDBURL(anchor.URL, target)
				typedID, wrongID = typedID || match, wrongID || conflict
			}
		}
	}
	identity := channelTitleIdentity(result.title)
	matched, conflict := channelMatchIdentity(result.title, identity, target)
	// 更新进度、字幕等字段可能让通用解析器漏掉括号年份，必须先核对再去掉规格。
	if target.Year > 0 && !channelNameMatches(result.title, target) {
		for _, parts := range channelBracketYear.FindAllStringSubmatch(result.title, -1) {
			year, _ := strconv.Atoi(parts[1])
			wrongYear = wrongYear || !channelYearMatches(year, target)
			exactYear = exactYear || year == target.Year
		}
	}
	declarations := channelURLPattern.ReplaceAllString(head, " ")
	if conflict || wrongID || wrongYear || channelMatchBareTMDBConflict(declarations, target) || movieFields && target.Kind == "tv" || tvFields && target.Kind == "movie" {
		result.level = channelPostConflict
		return result
	}
	result.confirmedID = typedID || target.TMDBID != "" && channelTMDBID.MatchString(declarations)
	result.exactYear = exactYear || target.Year > 0 && identity.Year == strconv.Itoa(target.Year)
	plainAfterShare := result.leadingShare != "" && !result.confirmedID && explicitTitle == ""
	// “片名 (年份) 外传”中的外传不是发布规格，不能继承正片身份。
	if loc := channelDerivative.FindStringIndex(result.title); loc != nil {
		prefix := channelBracketYear.ReplaceAllString(result.title[:loc[0]], " ")
		if channelNameMatches(prefix, target) && !channelNameMatches(result.title, target) {
			result.level = channelPostConflict
			return result
		}
	}
	if plainAfterShare || !matched && target.Kind == "tv" {
		// 后置标题单独核对完整名称，不能把通用文件名解析器在年份处截断的前缀当作片名。
		name := strings.TrimSpace(channelBracketYear.ReplaceAllString(channelTMDBID.ReplaceAllString(result.title, ""), " "))
		if target.Kind == "tv" {
			name = channelTrimTVProgress(name)
		}
		matched = channelNameMatches(name, target)
		if plainAfterShare && !matched && target.Year > 0 {
			if base, ok := strings.CutSuffix(name, " "+strconv.Itoa(target.Year)); ok && channelNameMatches(base, target) {
				matched, result.exactYear = true, true
			}
		}
	}
	// 后置普通标题须有精确年份或编号；先作候选，收齐隐藏链接和按钮后再核验唯一性。
	if !typedID && (!matched || plainAfterShare && !result.exactYear) {
		return result
	}
	result.header = head
	result.level = channelPostMatched
	if target.Kind == "tv" {
		result.episode, result.episodeConflict = channelHeaderEpisode(result.title, head)
	}
	// 无编号时要求结构化剧名、精确年份和独立季集字段同时成立。是否单文件在收齐链接后判断。
	if result.confirmedID || explicitTitle != "" && tvFields && result.exactYear && result.episode != "" {
		result.level = channelPostStrong
	}
	return result
}

// 首条链接之后仍可能出现其他作品的独立标题。识别这些字段，避免把首个标题套给整帖。
func channelAdditionalWorks(text, title string, target ChannelSearchTarget) bool {
	first := channelTitleIdentity(title)
	for _, raw := range strings.Split(text, "\n") {
		line := channelHeaderText(raw)
		if channelRecommendations.MatchString(line) {
			break
		}
		if channelMatchContents.MatchString(line) {
			return true
		}
		fields := channelMatchTitleField.FindStringSubmatch(line)
		if fields == nil {
			continue
		}
		other := channelTitleIdentity(fields[2])
		if other.Name == "" || first.Name == "" {
			continue
		}
		sameName := mediafacts.NameKey(first.Name) == mediafacts.NameKey(other.Name) ||
			channelNameMatches(first.Name, target) && channelNameMatches(other.Name, target)
		if !sameName || first.Year != "" && other.Year != "" && first.Year != other.Year {
			return true
		}
	}
	return false
}

func channelMatchTMDBURL(raw string, target ChannelSearchTarget) (matched, conflict bool) {
	parts := telegraphTMDBURL.FindStringSubmatch(channelTrimTMDBURL(raw))
	if parts == nil || target.TMDBID == "" {
		return false, false
	}
	matched = strings.EqualFold(parts[1], target.Kind) && channelEqualTMDBID(parts[2], target.TMDBID)
	return matched, !matched
}

func channelTrimTMDBURL(value string) string {
	return strings.TrimRight(value, ".,;:!?)]}。，；：！？）】》")
}

func channelEqualTMDBID(id, target string) bool {
	return strings.TrimLeft(id, "0") == strings.TrimLeft(target, "0")
}

func channelMatchBareTMDBConflict(text string, target ChannelSearchTarget) bool {
	if target.TMDBID == "" {
		return false
	}
	for _, parts := range channelTMDBID.FindAllStringSubmatch(text, -1) {
		if !channelEqualTMDBID(parts[1], target.TMDBID) {
			return true
		}
	}
	return false
}

func channelKindConflict(kind string, target ChannelSearchTarget) bool {
	return kind != "" && target.Kind != "" && kind != target.Kind
}

func channelTitleFieldKind(label string) string {
	switch label {
	case "电影", "电影名称", "電影", "電影名稱", "外语电影", "外語電影":
		return "movie"
	case "剧集", "劇集", "国产剧", "國產劇", "日番", "番剧", "番劇":
		return "tv"
	default:
		return ""
	}
}

func channelTitleIdentity(title string) mediafacts.Identity {
	// 作品标题带小数点规格时，也要保留最后一个点后的内容供识别。
	return mediafacts.ParseIdentity(channelTMDBID.ReplaceAllString(title, "") + ".mkv")
}

func channelMatchIdentity(name string, identity mediafacts.Identity, target ChannelSearchTarget) (matched, conflict bool) {
	year, _ := strconv.Atoi(identity.Year)
	if !channelYearMatches(year, target) || channelKindConflict(identity.Kind, target) || target.Kind == "movie" && channelMatchTVProgress.MatchString(name) || target.Kind == "tv" && channelMatchMovieTag.MatchString(name) {
		return false, true
	}
	if channelNameMatches(name, target) || channelNameMatches(identity.Name, target) || channelNameMatches(identity.ChineseTitle, target) || channelNameMatches(identity.EnglishTitle, target) {
		return true, false
	}
	if parts := channelMatchPairedTitle.FindStringSubmatch(name); parts != nil && channelNameMatches(parts[1], target) && channelNameMatches(parts[2], target) {
		// 两个名称都与 TMDB 中的名称一致时，可从识别输入去掉括号中的原名。
		withoutOriginal := channelTitleIdentity(parts[1] + " " + parts[3])
		if channelNameMatches(withoutOriginal.Name, target) {
			return true, false
		}
	}
	if identity.AlternativeYear != "" && channelNameMatches(identity.AlternativeName, target) {
		alternativeYear, _ := strconv.Atoi(identity.AlternativeYear)
		matched = channelYearMatches(alternativeYear, target)
		return matched, !matched
	}
	return false, false
}

func channelMatchSourceLabel(label string, target ChannelSearchTarget) bool {
	if channelMatchBody.MatchString(channelHeaderText(label)) {
		return false
	}
	if channelMatchSourceEntry(label, target) {
		return true
	}
	start, quoted := 0, false
	for index, r := range label {
		switch r {
		case '《':
			quoted = true
		case '》':
			quoted = false
		case '、', '，', ',', '；', ';', '｜', '|', '／', '/', '\n':
			if !quoted {
				if channelMatchSourceEntry(label[start:index], target) {
					return true
				}
				start = index + utf8.RuneLen(r)
			}
		}
	}
	return start != 0 && channelMatchSourceEntry(label[start:], target)
}

func channelMatchSourceEntry(entry string, target ChannelSearchTarget) bool {
	entry = channelHeaderText(entry)
	entry = channelMatchListItem.ReplaceAllString(entry, "")
	if channelMatchBody.MatchString(entry) || channelMatchBareTMDBConflict(entry, target) {
		return false
	}
	if fields := channelMatchTitleField.FindStringSubmatch(entry); fields != nil {
		if channelKindConflict(channelTitleFieldKind(fields[1]), target) {
			return false
		}
		entry = fields[2]
	}
	if book := channelMatchBookTitle.FindStringSubmatch(entry); book != nil {
		// 书名号后只接受年份或明确规格，避免把《希望》前传视为《希望》。
		suffix := channelMatchBookYear.ReplaceAllString(book[2], "")
		if !channelNameMatches(book[1], target) || suffix != "" && !channelSpecLine.MatchString(suffix) {
			return false
		}
		_, conflict := channelMatchIdentity(entry, channelTitleIdentity(entry), target)
		return !conflict
	}
	matched, _ := channelMatchIdentity(entry, channelTitleIdentity(entry), target)
	return matched
}

// Telegram 的实体位置以 UTF-16 计数，禁止从代理对之间切分链接标签。
func channelTextByteOffset(text string, offset int) int {
	if offset < 0 {
		return -1
	}
	for index, r := range text {
		if offset == 0 {
			return index
		}
		offset--
		if r > 0xffff {
			offset--
		}
		if offset < 0 {
			return -1
		}
	}
	if offset == 0 && utf8.ValidString(text) {
		return len(text)
	}
	return -1
}
