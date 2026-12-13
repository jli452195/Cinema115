package tguser

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"strm115/backend/internal/mediafacts"
)

// 译名仅用于核验文件，不扩大 Telegram 搜索词，也不作为外部清单的身份证明。
type channelMediaMatcher struct {
	target    ChannelSearchTarget
	aliases   func() *channelNameIndex
	ambiguous func() bool
	rejected  func(channelPostMatch)
}

type channelNameIndex struct {
	titles     map[string]bool
	latinWords map[string]bool
}

func channelFileNames(ctx context.Context, target ChannelSearchTarget, lookup ChannelAlternativeNames) *channelNameIndex {
	id, err := strconv.Atoi(target.TMDBID)
	if err != nil || id < 1 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	names, err := lookup(ctx, target.Kind, id)
	if err != nil {
		return nil
	}
	index := &channelNameIndex{titles: make(map[string]bool, len(names)), latinWords: make(map[string]bool)}
	for _, name := range names {
		key := mediafacts.NameKey(name)
		if key == "" {
			continue
		}
		index.titles[key] = true
		if channelLatinName(key) {
			for _, word := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) }) {
				if len([]rune(word)) >= 4 && word != "with" && word != "from" && word != "that" {
					index.latinWords[word] = true
				}
			}
		}
	}
	return index
}

func (m channelMediaMatcher) fileNames() channelNameIndex {
	if m.aliases != nil {
		if index := m.aliases(); index != nil {
			return *index
		}
	}
	return channelNameIndex{}
}

func channelBeforeRecommendations(text string) string {
	offset := 0
	for _, line := range strings.Split(text, "\n") {
		if channelRecommendations.MatchString(channelHeaderText(line)) {
			return text[:offset]
		}
		offset += len(line) + 1
	}
	return text
}

type channelFileState uint8

const (
	fileUnknown channelFileState = iota
	fileMatched
	fileConflict
)

// 先判定文件自身的证据。未知译名不是冲突，显式编号、类型或年份冲突则不能继承。
func (m channelMediaMatcher) fileState(stem string, identity mediafacts.Identity, post channelPostMatch) channelFileState {
	target := m.target
	if post.level == channelPostConflict || channelMatchBareTMDBConflict(stem, target) {
		return fileConflict
	}
	if post.ambiguous && identity.Year != strconv.Itoa(target.Year) && !channelTMDBID.MatchString(stem) {
		return fileUnknown
	}
	// 已核实的多季作品中，集号后的裸年份属于本季；括号年份仍按作品年份核验。
	if post.matched() && post.confirmedID && target.Kind == "tv" && identity.SeasonExplicit && identity.Season > 1 && !identity.YearExplicit {
		if match := channelEpisodeYear.FindStringSubmatch(stem); match != nil && match[2] == identity.Year {
			if year, _ := strconv.Atoi(identity.Year); year > target.Year {
				identity.Year = ""
			}
		}
	}
	matched, conflict := channelMatchIdentity(stem, identity, target)
	if conflict {
		return fileConflict
	}
	if matched {
		return fileMatched
	}
	// 仅核对完整片名。没有作品标题的纯文件帖与合集也可以凭官方译名独立命中。
	if (post.matched() || post.collection || post.ambiguous || post.title == "") && !channelNumberOnly(identity) {
		names := m.fileNames().titles
		for _, n := range []string{identity.Name, identity.ChineseTitle, identity.EnglishTitle} {
			if names[mediafacts.NameKey(n)] {
				return fileMatched
			}
		}
		if identity.AlternativeYear != "" && names[mediafacts.NameKey(identity.AlternativeName)] {
			year, _ := strconv.Atoi(identity.AlternativeYear)
			if !channelYearMatches(year, target) {
				return fileConflict
			}
			return fileMatched
		}
	}
	return fileUnknown
}

func channelNumberOnly(i mediafacts.Identity) bool {
	return i.Name == "" || channelMatchBareNumber.MatchString(i.Name)
}

var channelNumberedFile = regexp.MustCompile(`(?i)^(?:S\d{1,2}E\d{1,5}|第\d{1,5}集|(?:EP?)?\d{1,3}(?:v\d+)?)\.[a-z0-9]+$`)

// 文件数量以过滤前为准。只有整帖均为独立集号时，才允许无片名的多集文件沿用帖子身份。
func (m channelMediaMatcher) filterLinks(links []ChannelLink, post channelPostMatch, allowInheritance bool) []ChannelLink {
	allowInheritance = allowInheritance && !post.episodeConflict
	numberedBatch := allowInheritance && post.matched() && m.target.Kind == "tv" && len(links) > 1 && post.episode == ""
	if numberedBatch {
		for _, link := range links {
			if link.File == nil || !channelNumberedFile.MatchString(link.File.Name) {
				numberedBatch = false
				break
			}
		}
	}
	single := allowInheritance && len(links) == 1
	kept := links[:0]
	for _, link := range links {
		if link.File == nil || numberedBatch || m.acceptFile(link.File.Name, post, single) {
			kept = append(kept, link)
		}
	}
	return kept
}

func (m channelMediaMatcher) acceptFile(name string, post channelPostMatch, single bool) bool {
	stem := strings.TrimSuffix(name, path.Ext(name))
	identity := channelTitleIdentity(stem)
	switch m.fileState(stem, identity, post) {
	case fileMatched:
		return true
	case fileConflict:
		return false
	}
	if !single || !post.matched() {
		return false
	}
	// 无片名的文件沿用已确认的单作品标题。明确的季集矛盾不能靠帖子覆盖。
	ep := channelFileEpisode(name)
	if post.episode != "" && identity.SeasonExplicit && !strings.HasPrefix(post.episode, fmt.Sprintf("S%02dE", identity.Season)) {
		return false
	}
	if channelNumberOnly(identity) {
		if post.episode == "" {
			return true
		}
		if ep == "" {
			return !channelSeasonEpisode.MatchString(name)
		}
		return channelEpisodeAgrees(ep, post.episode)
	}
	// 仅对强匹配、单集、编号一致的异语文件和简称兜底，不能用外语放宽同名续集。
	if post.level != channelPostStrong || post.episode == "" || !channelEpisodeAgrees(ep, post.episode) {
		return false
	}
	// 文件尾部明确分隔的集号不属于片名；不能将作品本身的数字后缀当作集号删除。
	namePart := identity.Name
	if channelNumberEpisode.MatchString(ep) {
		if loc := channelFileCounter.FindStringIndex(namePart); loc != nil {
			namePart = namePart[:loc[0]]
		}
	}
	title := mediafacts.NameKey(namePart)
	if channelNameMatches(namePart, m.target) {
		return true
	}
	for _, work := range []string{m.target.Title, m.target.OriginalTitle} {
		if key := mediafacts.NameKey(work); key != "" && strings.HasPrefix(title, key) {
			return false
		}
	}
	aliases := m.fileNames()
	if aliases.titles[title] {
		return true
	}
	for key := range aliases.titles {
		if strings.HasPrefix(title, key) && len([]rune(key)) >= 4 {
			return false
		}
	}
	if strings.ContainsFunc(title, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		// 简称必须更短，并保留原名中的连续片段；仅有相同前缀的续作不能继承。
		work := mediafacts.NameKey(m.target.Title)
		chars := []rune(title)
		if len(chars) >= len([]rune(work)) || !post.confirmedID {
			return false
		}
		for i := 3; i <= len(chars); i++ {
			if strings.Contains(work, string(chars[i-3:i])) {
				return true
			}
		}
		return false
	}
	if !channelLatinName(title) || channelLatinName(m.target.Title) || channelLatinName(m.target.OriginalTitle) {
		return false
	}
	// 已有拉丁字母译名时，简称或罗马音至少应有可辨认的共同词，不能仅靠相同集号放行其他剧。
	for _, word := range strings.Fields(strings.ToLower(namePart)) {
		if aliases.latinWords[word] {
			return true
		}
	}
	return len(aliases.latinWords) == 0
}

func channelLatinName(name string) bool {
	letters := false
	for _, r := range name {
		if !unicode.IsLetter(r) {
			continue
		}
		if !unicode.Is(unicode.Latin, r) {
			return false
		}
		letters = true
	}
	return letters
}

var channelFileCounter = regexp.MustCompile(`(?i)(?:^|[._ -])([0-9]{2,3})(?:v[0-9]+)?(?:$|[._ -]+(?:BDRip|WEB-DL|BluRay|1080p|2160p|720p)\b)`)

func channelFileEpisode(name string) string {
	if ep := channelEpisode(name); ep != "" || channelSeasonEpisode.MatchString(name) {
		return ep
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	if channelMatchBareNumber.MatchString(stem) {
		return channelEpisode(stem)
	}
	if m := channelFileCounter.FindStringSubmatch(stem); m != nil {
		n, _ := strconv.Atoi(m[1])
		return "第" + strconv.Itoa(n) + "集"
	}
	return ""
}
