package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
)

// 仅展示核对所需的有界摘要，不将上游详情原文写入任务记录。
func mediaRecognitionWorkSummary(kind string, detail *tmdb.Detail) string {
	title := strings.TrimSpace(detail.Title)
	if title == "" {
		title = strings.TrimSpace(detail.OriginalTitle)
	}
	if title == "" {
		title = "未提供片名"
	}
	title = boundedLogText(persistentLogText(strings.Join(strings.Fields(title), " ")), 180)
	if year := mediaRecognitionYear(detail.Date); len(year) == 4 && strings.Trim(year, "0123456789") == "" {
		title += " (" + year + ")"
	}
	return mediaRecognitionKindLabel(kind) + "《" + title + "》"
}

// 电影和剧集的编号可能重复。目录分类只决定核验顺序，无分类时仍需排除两侧同时命中。
func (s *mediaRecognitionSearch) matchIDByTitle(ctx context.Context, identity mediafacts.Identity, kinds ...string) (*mediaRecognition, MediaRecognitionDecision, error) {
	var match *mediaRecognition
	decision := MediaRecognitionDecision{ResultCode: "NO_CANDIDATE"}
	var summaries []string
	for _, kind := range kinds {
		detail, err := s.detail(ctx, kind, identity.TMDBID)
		if err != nil {
			return nil, decision, fmt.Errorf("核对 TMDB ID 对应作品: %w", err)
		}
		if detail == nil {
			continue
		}
		summaries = append(summaries, mediaRecognitionWorkSummary(kind, detail))
		if detail.Kind != kind || detail.ID != identity.TMDBID || identity.Name == "" {
			continue
		}
		candidate, err := s.matchIDDetail(ctx, identity, detail)
		// 若完整数字片名不符，再用同一份详情核对与明确年份一致的备选解释。
		if err == nil && candidate == nil && identity.KindFromCategory && identity.AlternativeName != "" &&
			(identity.Year == "" || identity.Year == identity.AlternativeYear) {
			candidate, err = s.matchIDDetail(ctx, mediaAlternativeIdentity(identity), detail)
		}
		if err != nil {
			return nil, decision, err
		}
		if candidate == nil {
			continue
		}
		if match != nil {
			return nil, MediaRecognitionDecision{ResultCode: "AMBIGUOUS_KIND", Message: fmt.Sprintf("TMDB 编号 %d 同时匹配电影与剧集，请指定作品类型", identity.TMDBID)}, nil
		}
		match = candidate
		if identity.KindFromCategory {
			break
		}
	}
	if match != nil {
		decision = MediaRecognitionDecision{ResultCode: "TMDB_ID", Message: "已核实来源声明的作品及类型"}
	} else if len(summaries) > 0 {
		decision.ResultCode = "NO_ELIGIBLE_CANDIDATE"
		decision.Message = fmt.Sprintf("TMDB 编号 %d 对应%s，与来源声明不符，请核对后手动选择或忽略旧编号重搜", identity.TMDBID, strings.Join(summaries, "、"))
	} else {
		decision.Message = fmt.Sprintf("TMDB 编号 %d 在电影和剧集中均不存在（可能已删除或变更），可忽略旧编号按片名重搜或手动选择作品", identity.TMDBID)
	}
	return match, decision, nil
}

// 用详情本身核实来源声明，避免同号作品或过期搜索索引绕过片名、年份和季集约束。
func (s *mediaRecognitionSearch) matchIDDetail(ctx context.Context, identity mediafacts.Identity, detail *tmdb.Detail) (*mediaRecognition, error) {
	if identity.SeasonExplicit && detail.Kind != "tv" {
		return nil, nil
	}
	if code, _ := mediaRecognitionContentType(identity.ContentType, detail); code != "" {
		return nil, nil
	}
	if identity.Year != "" {
		year := mediaRecognitionYear(detail.Date)
		if identity.KindFromCategory && year != identity.Year {
			return nil, nil
		}
		// 只有无类型电影标识允许邻年。
		if !identity.KindFromCategory && detail.Kind == "movie" {
			declared, err := strconv.Atoi(identity.Year)
			released, dateErr := strconv.Atoi(year)
			if err != nil || dateErr != nil || released < declared-1 || released > declared+1 {
				return nil, nil
			}
		}
	}
	title := mediaRecognitionTitle(identity)
	names := []string{detail.Title, detail.OriginalTitle}
	if !mediaExactName(title, names) {
		aliases, err := s.alternativeNames(ctx, &mediaRecognitionObservation{item: detail.Item})
		if err != nil {
			return nil, fmt.Errorf("核对 TMDB ID 对应作品别名: %w", err)
		}
		if !mediaExactName(title, aliases) {
			return nil, nil
		}
		names = append(names, aliases...)
	}
	identity.Name = title
	season, ok, err := s.season(ctx, identity, detail, names, identity.Year)
	if err != nil || !ok {
		return nil, err
	}
	return &mediaRecognition{Detail: detail, Season: season}, nil
}

func (o *mediaRecognitionObservation) matchesYear() bool {
	id := o.query.identity
	if id.Year == "" || mediaFallbackYear(o.item.Date) != id.Year {
		return false
	}
	// 无关目录的弱年份不能改变候选的先后顺序。
	return !id.YearFromParent || id.YearExplicit || id.ParentName == "" || mediaRelatedName(id.ParentName, []string{o.item.Title, o.item.OriginalTitle})
}

// 回退只接受四位数字年份或以该年份开头的标准日期，避免把短前缀或五位数当作年份。
func mediaFallbackYear(date string) string {
	year := mediaRecognitionYear(date)
	if year == "" || year == "0000" || strings.Trim(year, "0123456789") != "" || len(date) > 4 && date[4] != '-' {
		return ""
	}
	return year
}

func (s *mediaRecognitionSearch) matchesYear(date, year string) bool {
	if s.missingID > 0 {
		return mediaFallbackYear(date) == year
	}
	return strings.HasPrefix(date, year)
}

// 仅在原编号明确不存在时复筛。直接片名优先于别名，任一层无法证明唯一都保留原诊断。
func (s *mediaRecognitionSearch) uniqueAfter404(ctx context.Context, year string) (*mediaRecognition, MediaRecognitionDecision, error) {
	if s.cannotConfirmUnique || year == "" || mediaFallbackYear(year) != year {
		return nil, *s.decision, nil
	}
	observations := make([]*mediaRecognitionObservation, 0, len(s.observations))
	for _, observation := range s.observations {
		if observation.item.ID != s.missingID && observation.query.identity.Year == year {
			observations = append(observations, observation)
		}
	}
	for _, mode := range []string{"exact", "alias"} {
		match, err := s.choose(ctx, observations, mode)
		if err != nil || s.cannotConfirmUnique {
			return nil, *s.decision, err
		}
		if match != nil {
			return match, MediaRecognitionDecision{ResultCode: mediaRecognitionBasisCode(mode), Message: "旧 TMDB 编号不存在，已按片名和年份唯一匹配作品"}, nil
		}
	}
	return nil, *s.decision, nil
}

func (s *mediaRecognitionSearch) choose(ctx context.Context, observations []*mediaRecognitionObservation, mode string) (*mediaRecognition, error) {
	after404 := s.missingID > 0
	var unique *mediaRecognition
	// 各层都优先核验同年候选，同组内保留搜索顺序。
	ordered := make([]*mediaRecognitionObservation, 0, len(observations))
	for _, sameYear := range []bool{true, false} {
		for _, observation := range observations {
			if observation.matchesYear() == sameYear {
				ordered = append(ordered, observation)
			}
		}
	}
	for _, observation := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item, identity := observation.item, observation.query.identity
		if after404 {
			identity.TMDBID = 0
			if unique != nil && item.ID == unique.Detail.ID && item.Kind == unique.Detail.Kind {
				continue
			}
		}
		if identity.Year == "" && mode == "fuzzy" {
			continue
		}
		if item.ID < 1 || item.Kind != "tv" && item.Kind != "movie" || identity.Kind != "" && item.Kind != identity.Kind || identity.TMDBID > 0 && item.ID != identity.TMDBID {
			continue
		}
		names := []string{item.Title, item.OriginalTitle}
		// 普通电影搜索可预筛异年作品。编号失效后索引可能过期，需以详情排除同年歧义。
		parentYear := identity.YearFromParent && identity.ParentName != ""
		wrongMovieYear := !after404 && item.Kind == "movie" && identity.Year != "" && mediaFallbackYear(item.Date) != "" && !s.matchesYear(item.Date, identity.Year)
		if wrongMovieYear && (!parentYear || identity.YearExplicit) {
			continue
		}
		if mode == "alias" {
			aliases, err := s.alternativeNames(ctx, observation)
			if err != nil {
				s.queryError = fmt.Errorf("查询作品别名: %w", err)
				if after404 {
					return nil, s.queryError
				}
				continue
			}
			names = append(names, aliases...)
		}
		if mode == "fuzzy" {
			key := item.Kind + ":" + strconv.Itoa(item.ID)
			names = append(names, s.aliases[key]...)
		}
		// 英文译名只补充召回，不能绕过中文整名校验或被当成季副标题。
		if identity.ChineseTitle != "" && !mediaExactName(identity.ChineseTitle, names) {
			continue
		}
		identity.Name = mediaRecognitionTitle(identity)
		basis, _ := mediaRecognitionNameBasis(observation.query.name, identity.Name, item.Kind, names, mode)
		if basis == "" || after404 && !mediaExactName(identity.Name, names) {
			continue
		}
		year := identity.Year
		relatedParent := parentYear && mediaRelatedName(identity.ParentName, names)
		if parentYear && !relatedParent && !identity.YearExplicit {
			year = ""
		}
		if year == "" && (mode == "fuzzy" || after404) || year != "" && wrongMovieYear {
			continue
		}
		detail, err := s.detail(ctx, item.Kind, item.ID)
		if err != nil {
			return nil, fmt.Errorf("查询作品候选详情: %w", err)
		}
		if detail == nil || detail.ID != item.ID || detail.Kind != item.Kind {
			continue
		}
		stale := detail.Title != item.Title || detail.OriginalTitle != item.OriginalTitle
		if after404 && stale {
			// 旧索引只用于召回，别名也必须等到别名层才能参与确认。
			names = append([]string{detail.Title, detail.OriginalTitle}, names[2:]...)
			if !mediaExactName(identity.Name, names) {
				continue
			}
			relatedParent = parentYear && mediaRelatedName(identity.ParentName, names)
			if parentYear && !relatedParent && !identity.YearExplicit {
				continue
			}
		}
		if identity.TMDBID > 0 && stale {
			// 旧索引只能召回候选，不能用旧名确认归属。邻年电影仍留给两侧编号核验。
			if detail.Kind == "movie" && identity.Year != "" && mediaRecognitionYear(detail.Date) != identity.Year {
				continue
			}
			match, err := s.matchIDDetail(ctx, identity, detail)
			if err != nil {
				return nil, err
			}
			if match == nil {
				continue
			}
			if s.queryError != nil {
				return nil, s.queryError
			}
			s.decision.ResultCode, s.decision.Message = "TMDB_ID", "已核实来源声明的作品及类型"
			return match, nil
		}
		if code, _ := mediaRecognitionContentType(identity.ContentType, detail); code != "" {
			continue
		}
		// 明确目录年份只在副标题得到季资料印证时忽略，不能把地区版等同名前缀当作季度。
		if relatedParent && identity.SeasonExplicit && !mediaExactName(identity.ParentName, names) &&
			(!identity.YearExplicit && identity.Season != 1 || mediaRecognitionSeasonSubtitle(identity.ParentName, detail, names)) {
			year = ""
		}
		if year == "" && (mode == "fuzzy" || after404) {
			continue
		}
		if item.Kind == "movie" && year != "" && !s.matchesYear(detail.Date, year) {
			continue
		}
		season, ok, err := s.season(ctx, identity, detail, names, year)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if s.queryError != nil {
			return nil, s.queryError
		}
		if after404 {
			if unique != nil {
				s.cannotConfirmUnique = true
				return nil, nil
			}
			unique = &mediaRecognition{Detail: detail, Season: season}
			continue
		}
		// 第一条合格结果核实后立即返回，不为统计候选数量继续请求。
		s.decision.ResultCode, s.decision.Message = mediaRecognitionBasisCode(basis), "已匹配作品"
		return &mediaRecognition{Detail: detail, Season: season}, nil
	}
	return unique, nil
}

func mediaRecognitionTitle(identity mediafacts.Identity) string {
	if identity.ChineseTitle != "" {
		return identity.ChineseTitle
	}
	return identity.Name
}

func mediaRecognitionNameBasis(query, name, kind string, names []string, mode string) (string, float64) {
	if mode == "fuzzy" {
		querySimilarity := mediaRecognitionSimilarity(query, names)
		if querySimilarity == 0 {
			return "", 0
		}
		nameSimilarity := mediaRecognitionSimilarity(name, names)
		if mediaExactName(name, names) || kind == "tv" && mediaRelatedName(name, names) {
			nameSimilarity = 1
		}
		if nameSimilarity == 0 {
			return "", 0
		}
		return "fuzzy", min(querySimilarity, nameSimilarity)
	}
	if !mediaExactName(query, names) || !mediaExactName(name, names) && (kind != "tv" || !mediaRelatedName(name, names)) {
		return "", 0
	}
	if mode == "alias" {
		directNames := names[:min(2, len(names))]
		if !mediaExactName(name, directNames) && (kind != "tv" || !mediaRelatedName(name, directNames)) {
			return "alias", 0
		}
	}
	for index, candidate := range names {
		if !mediaExactName(query, []string{candidate}) {
			continue
		}
		if index == 0 {
			return "exact_title", 0
		}
		if index == 1 {
			return "original_title", 0
		}
		return "alias", 0
	}
	return "", 0
}

func mediaRecognitionBasisCode(basis string) string {
	switch basis {
	case "alias":
		return "ALIAS_EXACT"
	case "fuzzy":
		return "TITLE_FUZZY"
	default:
		return "TITLE_EXACT"
	}
}

var errMediaRecognitionDetailLimit = errors.New("本次作品详情查询已达到数量上限")

func (s *mediaRecognitionSearch) detail(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	key := kind + ":" + strconv.Itoa(id)
	if detail, ok := s.details[key]; ok {
		return detail, s.detailErrors[key]
	}
	if s.detailCalls >= mediaRecognitionDetailLimit {
		return nil, errMediaRecognitionDetailLimit
	}
	s.detailCalls++
	lookup := ctx
	if source, ok := s.source.(interface {
		PinNumbering(context.Context, int) (context.Context, error)
	}); ok && kind == "tv" {
		var err error
		lookup, err = source.PinNumbering(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("固定候选季集编排: %w", err)
		}
		if s.seasonContexts == nil {
			s.seasonContexts = make(map[int]context.Context, mediaRecognitionSeasonLimit)
		}
		s.seasonContexts[id] = lookup
	}
	detail, err := s.source.Details(lookup, kind, id)
	if errors.Is(err, tmdb.ErrNotFound) {
		detail, err = nil, nil
	} else if detail == nil && err == nil {
		err = fmt.Errorf("TMDB 未返回有效作品详情")
	}
	s.details[key], s.detailErrors[key] = detail, err
	return detail, err
}

func (s *mediaRecognitionSearch) alternativeNames(ctx context.Context, observation *mediaRecognitionObservation) ([]string, error) {
	key := observation.item.Kind + ":" + strconv.Itoa(observation.item.ID)
	if names, ok := s.aliases[key]; ok {
		return names, s.aliasErrors[key]
	}
	source, ok := s.source.(interface {
		AlternativeNames(context.Context, string, int) ([]string, error)
	})
	if !ok || s.missingID == 0 && observation.rank > 3 && !observation.matchesYear() {
		return nil, nil
	}
	if s.aliasCalls >= mediaRecognitionAliasLimit {
		s.cannotConfirmUnique = true
		return nil, nil
	}
	s.aliasCalls++
	names, err := source.AlternativeNames(ctx, observation.item.Kind, observation.item.ID)
	if errors.Is(err, tmdb.ErrNotFound) {
		s.aliases[key], s.aliasErrors[key] = nil, nil
		return nil, nil
	}
	// 别名只保留本次比较所需的有界文本，外部返回不能使任务快照无限增长。
	bounded := make([]string, 0, min(len(names), 50))
	seen := make(map[string]bool, cap(bounded))
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] || len([]rune(name)) > 200 {
			continue
		}
		seen[name] = true
		bounded = append(bounded, name)
		if len(bounded) == 50 {
			if s.missingID > 0 && i+1 < len(names) {
				s.cannotConfirmUnique = true
			}
			break
		}
	}
	s.aliases[key], s.aliasErrors[key] = bounded, err
	return bounded, err
}

func mediaRecognitionSimilarity(name string, names []string) float64 {
	key := mediafacts.NameKey(name)
	left := []rune(key)
	if len(left) < 5 || len(left) > 100 {
		return 0
	}
	best := 0.0
	for _, candidate := range names {
		other := mediafacts.NameKey(candidate)
		right := []rune(other)
		if key == other {
			return 1
		}
		if len(right) < 5 || len(right) > 100 {
			continue
		}
		// 数字、续作序号和直接增减尾词不靠编辑距离放宽，避免把相邻作品视为拼写错误。
		if strings.HasPrefix(key, other) || strings.HasPrefix(other, key) || mediaRecognitionDigits(left) != mediaRecognitionDigits(right) {
			continue
		}
		difference := len(left) - len(right)
		if difference < -2 || difference > 2 {
			continue
		}
		distance := mediaRecognitionEditDistance(left, right)
		if distance > 2 {
			continue
		}
		score := 1 - float64(distance)/float64(max(len(left), len(right)))
		if score >= 0.84 && score > best {
			best = score
		}
	}
	return best
}

func mediaRecognitionDigits(value []rune) string {
	var result strings.Builder
	lastDigit := false
	for _, token := range value {
		if unicode.IsDigit(token) {
			if !lastDigit {
				result.WriteByte('|')
			}
			result.WriteRune(token)
			lastDigit = true
			continue
		}
		lastDigit = false
	}
	return result.String()
}

func mediaRecognitionEditDistance(left, right []rune) int {
	previous, current := make([]int, len(right)+1), make([]int, len(right)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, token := range left {
		current[0] = i + 1
		for j, other := range right {
			cost := 0
			if token != other {
				cost = 1
			}
			current[j+1] = min(previous[j+1]+1, current[j]+1, previous[j]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(right)]
}
