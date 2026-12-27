package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/mediafacts"
)

func (s *TMDBService) AlternativeNames(ctx context.Context, kind string, id int) ([]string, error) {
	source, ok := s.source.(interface {
		AlternativeNames(context.Context, string, int) ([]string, error)
	})
	if !ok {
		return nil, nil
	}
	names, _, err := cachedTMDB[[]string](ctx, s, "recognition:names:"+kind+":"+strconv.Itoa(id), 30*24*time.Hour, func(ctx context.Context) (any, error) { return source.AlternativeNames(ctx, kind, id) })
	if err != nil {
		return nil, err
	}
	return *names, nil
}

// CurrentAlternativeNames 核验归属时刷新过期别名，避免把已有旧缓存当作最终判定。
func (s *TMDBService) CurrentAlternativeNames(ctx context.Context, kind string, id int) ([]string, error) {
	return s.AlternativeNames(context.WithValue(ctx, tmdbPrewarmKey{}, true), kind, id)
}

type MediaRecognitionSource interface {
	OrganizeMetadata
	Browse(context.Context, tmdb.Options) (*tmdb.Page, error)
}

type mediaRecognition struct {
	Detail *tmdb.Detail
	Season int
}

func recognizeMedia(ctx context.Context, source MediaRecognitionSource, identity mediafacts.Identity) (*mediaRecognition, error) {
	match, _, err := recognizeMediaWithDecision(ctx, source, identity)
	return match, err
}

const (
	mediaRecognitionQueryLimit  = 4
	mediaRecognitionSearchLimit = 6
	mediaRecognitionPageLimit   = 2
	mediaRecognitionPageSize    = 20
	mediaRecognitionAliasLimit  = 6
	mediaRecognitionDetailLimit = 16
	mediaRecognitionSeasonLimit = 4
)

type mediaRecognitionQuery struct {
	name        string
	identity    mediafacts.Identity
	alternative bool
}

type mediaRecognitionObservation struct {
	item  tmdb.Item
	query mediaRecognitionQuery
	rank  int
}

type mediaRecognitionSearch struct {
	source              MediaRecognitionSource
	decision            *MediaRecognitionDecision
	observations        []*mediaRecognitionObservation
	missingID           int
	cannotConfirmUnique bool
	searchCalls         int
	fullTitleTruncated  bool
	details             map[string]*tmdb.Detail
	detailErrors        map[string]error
	aliases             map[string][]string
	aliasErrors         map[string]error
	detailCalls         int
	aliasCalls          int
	queryError          error
	seasonEvidence      map[mediaRecognitionSeasonKey]mediaRecognitionSeasonEvidence
	seasonCalls         int
	seasonRejection     MediaRecognitionDecision
	seasonContexts      map[int]context.Context
}

func newMediaRecognitionSearch(source MediaRecognitionSource, decision *MediaRecognitionDecision) *mediaRecognitionSearch {
	return &mediaRecognitionSearch{
		source: source, decision: decision,
		details: make(map[string]*tmdb.Detail), detailErrors: make(map[string]error),
		aliases: make(map[string][]string), aliasErrors: make(map[string]error),
	}
}

func mediaAlternativeIdentity(identity mediafacts.Identity) mediafacts.Identity {
	identity.Name, identity.Year = identity.AlternativeName, identity.AlternativeYear
	identity.ChineseTitle, identity.EnglishTitle = identity.AlternativeChineseTitle, identity.AlternativeEnglishTitle
	identity.YearFromParent, identity.YearExplicit = false, false
	identity.AlternativeName, identity.AlternativeYear = "", ""
	identity.AlternativeChineseTitle, identity.AlternativeEnglishTitle = "", ""
	return identity
}

// 未声明季号时解析器默认填 1，明确的第一季和特别篇均不能跨类型。
func mediaCanRetryCategory(identity mediafacts.Identity) bool {
	return identity.KindFromCategory && identity.Name != "" && !identity.SeasonExplicit && identity.SeasonSource == "" &&
		(identity.Season == 0 || identity.Season == 1) && (identity.KindSource == "" || strings.HasPrefix(identity.KindSource, "parent:"))
}

func mediaHasTMDBIDConflict(identity mediafacts.Identity) bool {
	return slices.Contains(strings.Split(identity.Conflict, ","), "TMDB_ID_CONFLICT")
}

func mediaRecognitionKindLabel(kind string) string {
	if kind == "tv" {
		return "剧集"
	}
	return "电影"
}

func recognizeMediaWithDecision(ctx context.Context, source MediaRecognitionSource, identity mediafacts.Identity) (match *mediaRecognition, decision MediaRecognitionDecision, err error) {
	decision = MediaRecognitionDecision{ResultCode: "NO_CANDIDATE", Message: "未找到作品候选"}
	defer func() {
		if errors.Is(err, errMediaRecognitionDetailLimit) {
			decision = MediaRecognitionDecision{ResultCode: "SEARCH_INCOMPLETE", Message: "同名候选过多，请手动选择作品"}
			err = nil
			return
		}
		if err != nil {
			decision.ResultCode, decision.Message = "METADATA_QUERY_FAILED", "元数据查询暂未完成，可稍后重试"
		}
	}()
	if source == nil {
		return nil, decision, fmt.Errorf("TMDB 服务未配置")
	}
	if identity.Conflict != "" {
		decision.ResultCode, decision.Message = "DECLARATION_CONFLICT", "来源中的明确声明存在冲突，请核对作品信息"
		if mediaHasTMDBIDConflict(identity) {
			decision.Message = "来源中存在多个冲突的 TMDB 编号，可忽略旧编号按片名重搜或手动选择作品"
		}
		return nil, decision, nil
	}
	search := newMediaRecognitionSearch(source, &decision)
	if identity.TMDBID > 0 && (identity.Kind == "movie" || identity.Kind == "tv") {
		weak := mediaCanRetryCategory(identity)
		if weak {
			other := "movie"
			if identity.Kind == "movie" {
				other = "tv"
			}
			match, decision, err = search.matchIDByTitle(ctx, identity, identity.Kind, other)
		} else {
			match, decision, err = mediaTypedID(ctx, source, identity)
		}
		if err != nil || match != nil || decision.ResultCode != "NO_CANDIDATE" || identity.Name == "" || identity.Year == "" {
			return match, decision, err
		}
		// 编号明确失效后只解除目录弱分类，明确的作品类型和季集仍约束搜索。
		search.missingID, identity.TMDBID = identity.TMDBID, 0
		if weak {
			identity.Kind, identity.KindSource, identity.KindFromCategory = "", "", false
		}
	}
	if identity.Name == "" {
		if identity.TMDBID > 0 && identity.Kind == "" {
			return search.matchIDByTitle(ctx, identity, "movie", "tv")
		}
		decision.ResultCode, decision.Message = "TITLE_MISSING", "没有可用于确定作品的名称或完整作品标识"
		return nil, decision, nil
	}
	kind := identity.Kind
	if kind == "" {
		kind = "multi"
	}
	queries := make([]mediaRecognitionQuery, 0, mediaRecognitionQueryLimit+2)
	addTitles := func(candidate mediafacts.Identity, alternative bool) {
		for _, title := range []string{candidate.ChineseTitle, candidate.EnglishTitle, candidate.Name} {
			if title != "" {
				queries = append(queries, mediaRecognitionQuery{name: title, identity: candidate, alternative: alternative})
			}
		}
	}
	addTitles(identity, false)
	if identity.AlternativeName != "" {
		addTitles(mediaAlternativeIdentity(identity), true)
	}
	if identity.ParentName != "" && mediafacts.NameKey(identity.ParentName) != mediafacts.NameKey(identity.Name) {
		queries = append(queries, mediaRecognitionQuery{name: identity.ParentName, identity: identity})
		// 父目录副标题只补充查询，仍需核对文件片名与季号，不能替换不相关的文件身份。
		if kind == "tv" && !identity.SeasonExplicit {
			if split := strings.LastIndexAny(identity.ParentName, " ：:"); split > 0 {
				queries = append(queries, mediaRecognitionQuery{name: strings.TrimSpace(identity.ParentName[:split]), identity: identity})
			}
		}
	}
	search.observations = make([]*mediaRecognitionObservation, 0, mediaRecognitionQueryLimit*mediaRecognitionPageSize)
	queried := make(map[string]bool, len(queries))
	for _, query := range queries {
		queryKey := mediafacts.NameKey(query.name)
		if queryKey == "" || queried[queryKey] {
			continue
		}
		if len(queried) >= mediaRecognitionQueryLimit || search.searchCalls >= mediaRecognitionSearchLimit {
			search.cannotConfirmUnique = true
			break
		}
		// 完整数字片名的搜索已被截断时，不将尾部数字改作年份。
		if search.fullTitleTruncated && query.alternative {
			continue
		}
		queried[queryKey] = true
		if found, matchErr := search.searchTitle(ctx, query, kind); found != nil || matchErr != nil {
			return found, decision, matchErr
		}
	}
	if search.missingID > 0 {
		return search.uniqueAfter404(ctx, identity.Year)
	}
	// 剩余别名和模糊候选统一复筛，避免近似首条遮住后续精确命中。
	for _, mode := range []string{"alias", "fuzzy"} {
		if found, matchErr := search.choose(ctx, search.observations, mode); found != nil || matchErr != nil {
			return found, decision, matchErr
		}
		if search.queryError != nil {
			return nil, decision, search.queryError
		}
	}
	if search.fullTitleTruncated && identity.TMDBID == 0 {
		decision.ResultCode, decision.Message = "SEARCH_INCOMPLETE", "完整片名搜索达到查询上限，请指定作品"
		return nil, decision, nil
	}
	if identity.TMDBID > 0 && identity.Kind == "" {
		match, decision, err = search.matchIDByTitle(ctx, identity, "movie", "tv")
		if err != nil || match != nil || decision.ResultCode != "NO_CANDIDATE" || identity.Year == "" {
			return match, decision, err
		}
		// 无类型编号已搜索过片名，直接复筛本次观测，不重复请求搜索页。
		search.missingID = identity.TMDBID
		return search.uniqueAfter404(ctx, identity.Year)
	}
	if len(search.observations) > 0 {
		decision.ResultCode, decision.Message = "NO_ELIGIBLE_CANDIDATE", "搜索结果均未满足片名、类型、年份或季号要求"
		if search.seasonRejection.ResultCode != "" {
			decision = search.seasonRejection
		}
	}
	return nil, decision, nil
}

// 按年份缩小候选范围，再按类型和季号决定是否需要扩大搜索。
func (s *mediaRecognitionSearch) searchTitle(ctx context.Context, query mediaRecognitionQuery, kind string) (*mediaRecognition, error) {
	id := query.identity
	options := tmdb.Options{Kind: kind, Query: query.name}
	// 异名目录的弱年份须等候选片名印证，不能先据此缩小上游搜索范围。
	weakParentYear := id.YearFromParent && !id.YearExplicit && id.ParentName != ""
	if !weakParentYear && tmdb.ValidSearchYear(id.Year) {
		options.Year = id.Year
		if kind == "multi" {
			options.Kind = "movie"
		}
	}
	start := len(s.observations)
	if match, err := s.browsePages(ctx, query, options); err != nil || match != nil {
		return match, err
	}
	items := s.observations[start:]
	// 按年搜索命中的译名可直接核实，不为已确认的电影再搜剧集或父目录。
	if options.Year != "" && id.TMDBID == 0 && s.missingID == 0 {
		sameYear := make([]*mediaRecognitionObservation, 0, len(items))
		for _, item := range items {
			if item.matchesYear() {
				sameYear = append(sameYear, item)
			}
		}
		if match, err := s.choose(ctx, sameYear, "alias"); err != nil || match != nil {
			return match, err
		}
		if s.queryError != nil {
			return nil, s.queryError
		}
	}
	if kind == "tv" && options.Year != "" {
		// 首季也可能跨年。编号失效时即使按首播年找到了同名剧，也需排除其他年份的候选。
		options.Year = ""
		if match, err := s.browsePages(ctx, query, options); err != nil || match != nil {
			return match, err
		}
		items = s.observations[start:]
	}
	switch {
	case kind == "multi" && options.Year != "":
		options.Kind = "tv"
	case kind == "tv" && len(items) == 0 && s.missingID == 0:
		// 剧集索引缺失时，聚合搜索仍受原剧集身份约束。
		options.Kind, options.Year = "multi", ""
	case kind == "movie" && options.Year != "" && len(items) == 0:
		options.Year = ""
	default:
		return nil, nil
	}
	return s.browsePages(ctx, query, options)
}

func (s *mediaRecognitionSearch) browsePages(ctx context.Context, query mediaRecognitionQuery, options tmdb.Options) (*mediaRecognition, error) {
	if s.searchCalls >= mediaRecognitionSearchLimit {
		s.cannotConfirmUnique = true
		return nil, nil
	}
	seen := make(map[string]bool, mediaRecognitionPageSize)
	previousTotal := 0
	for pageNumber := 1; pageNumber <= mediaRecognitionPageLimit && s.searchCalls < mediaRecognitionSearchLimit; pageNumber++ {
		s.searchCalls++
		options.Page = pageNumber
		page, browseErr := s.source.Browse(ctx, options)
		if browseErr != nil {
			return nil, fmt.Errorf("搜索作品候选: %w", browseErr)
		}
		if page == nil {
			return nil, fmt.Errorf("TMDB 未返回有效搜索结果")
		}
		// 无类型编号会在查完详情后复用搜索页。此处只记录异常，不改变普通搜索。
		if page.Page != pageNumber || page.TotalPages < previousTotal || len(page.Items) > 0 && page.TotalPages < pageNumber {
			s.cannotConfirmUnique = true
		}
		previousTotal = page.TotalPages
		hasMorePages := page.TotalPages > pageNumber
		atSearchLimit := pageNumber == mediaRecognitionPageLimit || s.searchCalls == mediaRecognitionSearchLimit
		if len(page.Items) > mediaRecognitionPageSize || hasMorePages && atSearchLimit {
			s.cannotConfirmUnique = true
			if query.identity.AlternativeName != "" && query.name == query.identity.Name {
				s.fullTitleTruncated = true
			}
		}
		start := len(s.observations)
		for index, item := range page.Items[:min(len(page.Items), mediaRecognitionPageSize)] {
			key := item.Kind + ":" + strconv.Itoa(item.ID)
			if seen[key] {
				continue
			}
			seen[key] = true
			rank := (pageNumber-1)*mediaRecognitionPageSize + index + 1
			observation := &mediaRecognitionObservation{item: item, query: query, rank: rank}
			s.observations = append(s.observations, observation)
			// 父目录只查一次，同一结果也可用去除裸年份后的文件片名核验。
			if !s.fullTitleTruncated && query.name == query.identity.ParentName && query.identity.AlternativeName != "" {
				alt := mediaRecognitionQuery{name: query.name, identity: mediaAlternativeIdentity(query.identity), alternative: true}
				s.observations = append(s.observations, &mediaRecognitionObservation{item: item, query: alt, rank: rank})
			}
		}
		observations := s.observations[start:]
		if pageNumber > 1 && len(observations) == 0 {
			// 后续页为空或完全重复首屏，不能证明所有候选都已返回。
			s.cannotConfirmUnique = true
		}
		if s.missingID == 0 {
			if found, matchErr := s.choose(ctx, observations, "exact"); found != nil || matchErr != nil {
				return found, matchErr
			}
		}
		if !hasMorePages {
			break
		}
	}
	return nil, nil
}

func mediaTypedID(ctx context.Context, source MediaRecognitionSource, identity mediafacts.Identity) (*mediaRecognition, MediaRecognitionDecision, error) {
	decision := MediaRecognitionDecision{ResultCode: "NO_CANDIDATE"}
	detail, err := source.Details(ctx, identity.Kind, identity.TMDBID)
	if err != nil {
		if errors.Is(err, tmdb.ErrNotFound) {
			decision.Message = fmt.Sprintf("TMDB %s编号 %d 不存在（可能已删除、变更或类型不符），可忽略旧编号按片名重搜或手动选择作品", mediaRecognitionKindLabel(identity.Kind), identity.TMDBID)
			return nil, decision, nil
		}
		return nil, decision, fmt.Errorf("查询明确作品详情: %w", err)
	}
	if detail == nil || detail.ID != identity.TMDBID || detail.Kind != identity.Kind {
		decision.ResultCode, decision.Message = "NO_ELIGIBLE_CANDIDATE", fmt.Sprintf("TMDB 详情与声明的%s编号 %d 不一致，请核对后手动选择或忽略旧编号重搜", mediaRecognitionKindLabel(identity.Kind), identity.TMDBID)
		return nil, decision, nil
	}
	if code, message := mediaRecognitionContentType(identity.ContentType, detail); code != "" {
		decision.ResultCode, decision.Message = "DECLARATION_CONFLICT", fmt.Sprintf("TMDB %s编号 %d 的%s", mediaRecognitionKindLabel(identity.Kind), identity.TMDBID, message)
		return nil, decision, nil
	}
	decision.ResultCode, decision.Message = "TMDB_ID", "已匹配来源声明的作品"
	return &mediaRecognition{Detail: detail, Season: identity.Season}, decision, nil
}

func mediaRecognitionYear(date string) string {
	if len(date) >= 4 {
		return date[:4]
	}
	return ""
}

func mediaRecognitionContentType(contentType string, detail *tmdb.Detail) (string, string) {
	if contentType == "" {
		return "", ""
	}
	animation := false
	for _, genre := range detail.Genres {
		animation = animation || genre.ID == 16
	}
	if contentType == "animation" && !animation || contentType == "live_action" && animation {
		return "CONTENT_TYPE_MISMATCH", "候选与明确声明的动画或真人类型不符"
	}
	if contentType == "live_action" && len(detail.Genres) == 0 {
		return "CONTENT_TYPE_UNKNOWN", "候选缺少类型信息，无法核对真人版声明"
	}
	return "", ""
}
