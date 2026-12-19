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

// 搜索索引未命中时，电影和剧集的 ID 可能重号。仅在一侧详情精确印证片名和声明时回退。
func (s *mediaRecognitionSearch) matchUntypedID(ctx context.Context, identity mediafacts.Identity) (*mediaRecognition, MediaRecognitionDecision, error) {
	var match *mediaRecognition
	title := mediaRecognitionTitle(identity)
	decision := MediaRecognitionDecision{ResultCode: "NO_CANDIDATE", Message: "明确的 TMDB ID 未找到对应作品"}
	for _, kind := range []string{"movie", "tv"} {
		detail, err := s.detail(ctx, kind, identity.TMDBID)
		if err != nil {
			return nil, decision, fmt.Errorf("核对未指定类型的 TMDB ID: %w", err)
		}
		if detail == nil {
			continue
		}
		decision = MediaRecognitionDecision{ResultCode: "NO_ELIGIBLE_CANDIDATE", Message: "TMDB 详情与来源声明不符，请核对作品"}
		if detail.Kind != kind || detail.ID != identity.TMDBID || identity.SeasonExplicit && kind != "tv" {
			continue
		}
		if code, _ := mediaRecognitionContentType(identity.ContentType, detail); code != "" {
			continue
		}
		if kind == "movie" && identity.Year != "" {
			declared, err := strconv.Atoi(identity.Year)
			released, dateErr := strconv.Atoi(mediaRecognitionYear(detail.Date))
			if err != nil || dateErr != nil || released < declared-1 || released > declared+1 {
				continue
			}
		}
		names := []string{detail.Title, detail.OriginalTitle}
		if !mediaExactName(title, names) {
			aliases, err := s.alternativeNames(ctx, &mediaRecognitionObservation{item: detail.Item})
			if err != nil {
				return nil, decision, fmt.Errorf("核对未指定类型的 TMDB ID 别名: %w", err)
			}
			if !mediaExactName(title, aliases) {
				continue
			}
			names = append(names, aliases...)
		}
		season, ok, err := s.season(ctx, identity, detail, names, identity.Year)
		if err != nil {
			return nil, decision, err
		}
		if !ok {
			continue
		}
		if match != nil {
			return nil, MediaRecognitionDecision{ResultCode: "AMBIGUOUS_KIND", Message: "该 TMDB ID 同时匹配电影与剧集，请指定作品类型"}, nil
		}
		match = &mediaRecognition{Detail: detail, Season: season}
	}
	if match != nil {
		decision = MediaRecognitionDecision{ResultCode: "TMDB_ID", Message: "已核实来源声明的作品及类型"}
	}
	return match, decision, nil
}

func (o *mediaRecognitionObservation) matchesYear() bool {
	year := o.query.identity.Year
	return year != "" && strings.HasPrefix(o.item.Date, year)
}

func (s *mediaRecognitionSearch) choose(ctx context.Context, observations []*mediaRecognitionObservation, mode string) (*mediaRecognition, error) {
	if mode == "alias" {
		// 先把别名查询额度留给同年候选，保持同组顺序和后续模糊匹配的原始顺序。
		ordered := make([]*mediaRecognitionObservation, 0, len(observations))
		for _, sameYear := range []bool{true, false} {
			for _, observation := range observations {
				if observation.matchesYear() == sameYear {
					ordered = append(ordered, observation)
				}
			}
		}
		observations = ordered
	}
	for _, observation := range observations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item, identity := observation.item, observation.query.identity
		if identity.Year == "" && mode == "fuzzy" {
			continue
		}
		if item.ID < 1 || item.Kind != "tv" && item.Kind != "movie" || identity.Kind != "" && item.Kind != identity.Kind || identity.TMDBID > 0 && item.ID != identity.TMDBID {
			continue
		}
		names := []string{item.Title, item.OriginalTitle}
		if mode == "alias" {
			if year := mediaRecognitionYear(item.Date); item.Kind == "movie" && identity.Year != "" && year != "" && year != identity.Year {
				continue
			}
			aliases, err := s.alternativeNames(ctx, observation)
			if err != nil {
				s.queryError = fmt.Errorf("查询作品别名: %w", err)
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
		if basis == "" {
			continue
		}
		year := identity.Year
		parentYear := identity.YearFromParent && identity.ParentName != ""
		relatedParent := parentYear && mediaRelatedName(identity.ParentName, names)
		if parentYear && !relatedParent && !identity.YearExplicit {
			year = ""
		}
		if year == "" && mode == "fuzzy" {
			continue
		}
		detail, err := s.detail(ctx, item.Kind, item.ID)
		if err != nil {
			return nil, fmt.Errorf("查询作品候选详情: %w", err)
		}
		if detail == nil || detail.ID != item.ID || detail.Kind != item.Kind {
			continue
		}
		if code, _ := mediaRecognitionContentType(identity.ContentType, detail); code != "" {
			continue
		}
		// 明确目录年份只在副标题得到季资料印证时忽略，不能把地区版等同名前缀当作季度。
		if relatedParent && identity.SeasonExplicit && !mediaExactName(identity.ParentName, names) &&
			(!identity.YearExplicit && identity.Season != 1 || mediaRecognitionSeasonSubtitle(identity.ParentName, detail, names)) {
			year = ""
		}
		if year == "" && mode == "fuzzy" {
			continue
		}
		if item.Kind == "movie" && year != "" && !strings.HasPrefix(detail.Date, year) {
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
		// 第一条合格结果核实后立即返回，不为统计候选数量继续请求。
		s.decision.ResultCode, s.decision.Message = mediaRecognitionBasisCode(basis), "已匹配作品"
		return &mediaRecognition{Detail: detail, Season: season}, nil
	}
	return nil, nil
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

func (s *mediaRecognitionSearch) detail(ctx context.Context, kind string, id int) (*tmdb.Detail, error) {
	key := kind + ":" + strconv.Itoa(id)
	if detail, ok := s.details[key]; ok {
		return detail, s.detailErrors[key]
	}
	if s.detailCalls >= mediaRecognitionDetailLimit {
		return nil, fmt.Errorf("本次作品详情查询已达到数量上限")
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
	if !ok || observation.rank > 3 && !observation.matchesYear() {
		return nil, nil
	}
	if s.aliasCalls >= mediaRecognitionAliasLimit {
		return nil, nil
	}
	s.aliasCalls++
	names, err := source.AlternativeNames(ctx, observation.item.Kind, observation.item.ID)
	// 别名只保留本次比较所需的有界文本，外部返回不能使任务快照无限增长。
	bounded := make([]string, 0, min(len(names), 50))
	seen := make(map[string]bool, cap(bounded))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] || len([]rune(name)) > 200 {
			continue
		}
		seen[name] = true
		bounded = append(bounded, name)
		if len(bounded) == 50 {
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
