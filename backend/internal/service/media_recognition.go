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
	searchCalls := 0
	fullTitleTruncated := false
	for _, query := range queries {
		queryKey := mediafacts.NameKey(query.name)
		if queryKey == "" || queried[queryKey] {
			continue
		}
		if len(queried) >= mediaRecognitionQueryLimit || searchCalls >= mediaRecognitionSearchLimit {
			search.cannotConfirmUnique = true
			break
		}
		// 完整数字片名的搜索已被截断时，不将尾部数字改作年份。
		if fullTitleTruncated && query.alternative {
			continue
		}
		queried[queryKey] = true
		seen := make(map[string]bool, mediaRecognitionPageSize)
		searchKind := kind
		previousTotal := 0
		for pageNumber := 1; pageNumber <= mediaRecognitionPageLimit && searchCalls < mediaRecognitionSearchLimit; pageNumber++ {
			searchCalls++
			page, browseErr := source.Browse(ctx, tmdb.Options{Kind: searchKind, Query: query.name, Page: pageNumber})
			// 剧集搜索的片名索引可能缺失，首屏为空时用聚合搜索补充，仍沿用原身份校验。
			if search.missingID == 0 && browseErr == nil && page != nil && pageNumber == 1 && searchKind == "tv" && len(page.Items) == 0 && searchCalls < mediaRecognitionSearchLimit {
				searchKind = "multi"
				searchCalls++
				page, browseErr = source.Browse(ctx, tmdb.Options{Kind: searchKind, Query: query.name, Page: pageNumber})
			}
			if browseErr != nil {
				return nil, decision, fmt.Errorf("搜索作品候选: %w", browseErr)
			}
			if page == nil {
				return nil, decision, fmt.Errorf("TMDB 未返回有效搜索结果")
			}
			// 无类型编号会在查完详情后复用搜索页。此处只记录异常，不改变普通搜索。
			if page.Page != pageNumber || page.TotalPages < previousTotal || len(page.Items) > 0 && page.TotalPages < pageNumber {
				search.cannotConfirmUnique = true
			}
			previousTotal = page.TotalPages
			hasMorePages := page.TotalPages > pageNumber
			atSearchLimit := pageNumber == mediaRecognitionPageLimit || searchCalls == mediaRecognitionSearchLimit
			if len(page.Items) > mediaRecognitionPageSize || hasMorePages && atSearchLimit {
				search.cannotConfirmUnique = true
				if identity.AlternativeName != "" && query.name == identity.Name {
					fullTitleTruncated = true
				}
			}
			observations := make([]*mediaRecognitionObservation, 0, min(len(page.Items), mediaRecognitionPageSize))
			for index, item := range page.Items[:min(len(page.Items), mediaRecognitionPageSize)] {
				key := item.Kind + ":" + strconv.Itoa(item.ID)
				if seen[key] {
					continue
				}
				seen[key] = true
				rank := (pageNumber-1)*mediaRecognitionPageSize + index + 1
				observation := &mediaRecognitionObservation{item: item, query: query, rank: rank}
				observations = append(observations, observation)
				search.observations = append(search.observations, observation)
			}
			if pageNumber > 1 && len(observations) == 0 {
				// 后续页为空或完全重复首屏，不能证明所有候选都已返回。
				search.cannotConfirmUnique = true
			}
			if search.missingID == 0 {
				if found, matchErr := search.choose(ctx, observations, "exact"); found != nil || matchErr != nil {
					return found, decision, matchErr
				}
			}
			if !hasMorePages {
				break
			}
		}
	}
	if search.missingID > 0 {
		return search.uniqueAfter404(ctx, identity.Year)
	}
	// 所有已搜索片名的直接结果优先于别名和模糊结果，避免近似首条遮住后续精确命中。
	for _, mode := range []string{"alias", "fuzzy"} {
		if found, matchErr := search.choose(ctx, search.observations, mode); found != nil || matchErr != nil {
			return found, decision, matchErr
		}
		if search.queryError != nil {
			return nil, decision, search.queryError
		}
	}
	if fullTitleTruncated && identity.TMDBID == 0 {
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
