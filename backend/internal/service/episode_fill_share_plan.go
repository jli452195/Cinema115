package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/mediaquality"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

type EpisodeFillShareCandidate struct {
	ID           string   `json:"id"`
	ShareURL     string   `json:"shareUrl"`
	Title        string   `json:"title"`
	Episode      string   `json:"episode"`
	Specs        []string `json:"specs"`
	Size         string   `json:"size"`
	PostedAt     string   `json:"postedAt"`
	ChannelTitle string   `json:"channelTitle"`
	Versions     []string `json:"versions"`
}

type EpisodeFillProbeCandidate struct {
	ID       string   `json:"id"`
	ShareURL string   `json:"shareUrl"`
	Title    string   `json:"title"`
	Specs    []string `json:"specs"`
	Size     string   `json:"size"`
	PostedAt string   `json:"postedAt"`
	Reason   string   `json:"reason"`
}

type EpisodeFillProbeInput struct {
	EpisodeFillInput
	problem     string
	ProbeIDs    []string `json:"probeIds"`
	MaxLinks    int      `json:"maxLinks"`
	MaxRequests int      `json:"maxRequests"`
}

func (s *EpisodeFillService) Probe(ctx context.Context, id int, in EpisodeFillProbeInput) (EpisodeFillPlan, error) {
	// 手动继续检查时，即使复用预览请求体，也只执行指定的链接和预算。
	in.AutoProbe = false
	return s.planWithProbe(ctx, id, in)
}

func (s *EpisodeFillService) planWithProbe(ctx context.Context, id int, in EpisodeFillProbeInput) (EpisodeFillPlan, error) {
	if in.Source != fillSourceShare || in.MaxLinks < 0 || in.MaxRequests < 0 || len(in.ProbeIDs) > 500 {
		return EpisodeFillPlan{}, fillError("invalid_request", "请核对分享来源和检查次数上限")
	}
	if in.MaxLinks == 0 || in.MaxLinks > 3 {
		in.MaxLinks = 3
	}
	if in.MaxRequests == 0 || in.MaxRequests > 6 {
		in.MaxRequests = 6
	}
	p, err := s.plan(ctx, id, in.EpisodeFillInput, &in)
	switch {
	case err != nil:
		s.fillLog(p.PlanID, "ERROR", "TMDB %d 的分享检查未完成", id)
	case in.problem != "":
		s.fillLog(p.PlanID, "WARNING", "TMDB %d 检查分享时请求 115 共 %d 次，%s", id, p.Summary.ProbeRequestsUsed, in.problem)
	case p.Summary.ProbeRequestsUsed > 0:
		s.fillLog(p.PlanID, "INFO", "TMDB %d 检查分享时请求 115 共 %d 次，可补 %d 集，涉及 %d 条分享。%s", id, p.Summary.ProbeRequestsUsed, len(p.Episodes), p.Summary.SourceShareCount, p.ProbeNotice)
	}
	return p, err
}

type fillSharePost struct {
	input           EpisodeFillShareCandidate
	share           *p115.ShareInfo
	cacheKey        string
	retryOrder      uint64
	possible        []model.EpisodeKey
	declared        bool
	titleOnly       bool
	collection      bool
	priority, score int
	reason          string
}

var fillShareCode = regexp.MustCompile(`^[a-zA-Z0-9]{1,128}$`)
var fillCollection = regexp.MustCompile(`(?i)全集|全季|全[0-9]+集|合集|完结|全套|complete|collection`)
var fillSeasonHint = regexp.MustCompile(`(?i)第\s*[一二三四五六七八九十百0-9]+\s*季|\bS[0-9]{1,4}\b`)
var fillShortRange = regexp.MustCompile(`(?i)(S\d{1,4}E\d{1,4})\s*[-~～至到]\s*E?(\d{1,4})(?:$|\b)`)
var fillPostSize = regexp.MustCompile(`(?i)^\s*([0-9]+(?:\.[0-9]+)?)\s*(G|M|T)(?:I?B)?\s*$`)

func fillPostBytes(raw string) int64 {
	m := fillPostSize.FindStringSubmatch(raw)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	scale := map[string]float64{"M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[strings.ToUpper(m[2])]
	if n*scale >= 1<<53 {
		return 0
	}
	return int64(n * scale)
}

func parseFillSharePost(c EpisodeFillShareCandidate, a P115Account, target MediaIdentity, missing []EpisodeRef, dates map[model.EpisodeKey]string, engine *mediaquality.Engine) *fillSharePost {
	if len(c.Title) > 1024 || len(c.ShareURL) > 2048 || len(c.Episode) > 128 || len(c.Specs) > 40 || len(c.Versions) > 40 || len(c.Size) > 64 || len(c.PostedAt) > 64 || len(strings.Join(c.Specs, " ")) > 1024 || len(strings.Join(c.Versions, " ")) > 2048 {
		return nil
	}
	info, err := p115.ParseShareURL(c.ShareURL)
	if err != nil || !fillShareCode.MatchString(info.Code) || strm.ValidatePassword(info.Password) != nil {
		return nil
	}
	if resourceTMDBPattern.MatchString(c.Episode) {
		return nil
	}
	raw := fillShortRange.ReplaceAllString(strings.TrimSpace(c.Title+" "+c.Episode), "${1}-E${2}")
	decision := MatchResource(target, missing, ResourceCandidate{Title: raw})
	// 纯片名只能供管理员按需检查。不能放宽 MatchResource，也不能由帖子直接声明单集。
	if !decision.Matched {
		parsed := decision.Parsed
		title := normalizeResourceTitle(parsed.Title)
		if parsed.Kind != "" && parsed.Kind != target.Kind || parsed.Year != "" || parsed.TMDBID != 0 || resourceTMDBConflict(raw, target.TMDBID) ||
			title == "" || title != normalizeResourceTitle(target.Title) && title != normalizeResourceTitle(target.OriginalTitle) {
			return nil
		}
		decision.MatchedMissing = parsed.coveredMissing(missing)
		if len(decision.MatchedMissing) == 0 {
			return nil
		}
	}
	post := &fillSharePost{input: c, share: info, cacheKey: fillCacheKey(a, info), titleOnly: !decision.Matched, reason: "季集范围不明确，需核对分享文件"}
	posted, _ := time.Parse(time.RFC3339, c.PostedAt)
	late := false
	for _, ref := range decision.MatchedMissing {
		k := model.EpisodeKey{Season: ref.Season, Episode: ref.Episode}
		post.possible = append(post.possible, k)
		if !posted.IsZero() && dates[k] != "" && posted.UTC().Format("2006-01-02") >= dates[k] {
			late = true
		}
	}
	collection := fillCollection.MatchString(raw)
	post.collection = len(post.possible) > 1 && (collection || fillSeasonHint.MatchString(raw) || decision.Coverage == "explicit" || decision.Identity == "tmdb" || fillPostBytes(c.Size) >= 5<<30)
	if decision.Identity == "tmdb" {
		post.priority += 8
	}
	if collection || decision.Coverage == "explicit" {
		post.priority += 4
		post.reason = "疑似合集或季集范围覆盖缺集"
	}
	if late {
		post.priority += 2
		post.reason += "，发布时间不早于缺集播出日"
	}
	if fillPostBytes(c.Size) >= 100<<20 {
		post.priority++
	}
	post.score = engine.Evaluate(mediaQualityFilename("", c.Title+" "+strings.Join(c.Specs, " ")+" "+strings.Join(c.Versions, " ")+".mkv", "filename").Candidate).Score
	if post.titleOnly {
		post.priority--
		post.reason = "片名一致但未标年份，需核对目录和文件名"
		return post
	}
	coords := mediafacts.ParseStandardCoordinates(raw)
	if !collection && len(decision.Parsed.Spans) == 1 && coords.Valid && coords.Numbering.EndEpisode == 0 && len(post.possible) == 1 {
		span := decision.Parsed.Spans[0]
		post.declared = !span.WholeSeason && span.StartSeason == span.EndSeason && span.StartEpisode == span.EndEpisode && span.StartSeason == coords.Numbering.Season && span.StartEpisode == coords.Numbering.Episode
	}
	return post
}

func (p *fillSharePost) pending() EpisodeFillProbeCandidate {
	c := p.input
	return EpisodeFillProbeCandidate{ID: p.share.URL, ShareURL: p.share.URL, Title: c.Title, Specs: append([]string{}, c.Specs...), PostedAt: c.PostedAt, Size: c.Size, Reason: p.reason}
}

// 文件名必须独立给出明确的标准正季单集。帖子声明不可替代实际文件编号。
func fillLeafEpisode(file fillShareLeaf, id int) (model.EpisodeKey, mediafacts.FilenameFacts) {
	if !ed2kShareVideoAllowed(GenerateInput{}, file.Name, file.Size) || strings.ContainsAny(file.Name, "/\\\r\n\x00") {
		return model.EpisodeKey{}, mediafacts.FilenameFacts{}
	}
	facts := mediafacts.ParseFilename(strings.TrimSpace(file.Name))
	n := facts.Coordinate.Numbering
	k := model.EpisodeKey{Season: n.Season, Episode: n.Episode}
	if !facts.Coordinate.Valid || n.EndEpisode != 0 || k.Season < 1 || k.Episode < 1 || facts.Identity.Conflict != "" || facts.Identity.TMDBID != 0 && facts.Identity.TMDBID != id || resourceTMDBConflict(file.Name, id) {
		return model.EpisodeKey{}, mediafacts.FilenameFacts{}
	}
	return k, facts
}
func fillLeafID(key string, file fillShareLeaf) string {
	return "sf_" + DirectLinkKey(key, file.parent, file.ID, file.SHA1, file.Name, strconv.FormatInt(file.Size, 10))
}

// 年份必须独立成词，避免误读集数、分辨率或更长的数字。
var fillPathYear = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:19|20)[0-9]{2})\b`)

// 只核验本文件的祖先，兄弟目录不能互相作证。明确的 ID 优先于年份，但多个 ID 必须全部一致。
func fillPathIdentity(file fillShareLeaf, target MediaIdentity) (accepted, verified bool) {
	var idMatch, yearMatch, yearConflict bool
	for _, name := range append(file.ancestors[:], file.Name) {
		if name == "" {
			continue
		}
		if resourceTMDBConflict(name, target.TMDBID) {
			return false, false
		}
		if resourceTMDBPattern.MatchString(name) {
			idMatch = true
		}
		if idMatch || target.Year == "" {
			continue
		}
		for _, match := range fillPathYear.FindAllStringSubmatch(strings.ReplaceAll(name, "_", "."), -1) {
			if match[1] == target.Year {
				yearMatch = true
			} else {
				yearConflict = true
			}
		}
	}
	return idMatch || !yearConflict, idMatch || yearMatch
}

func (p *fillSharePost) picks(entry fillShareEntry, target MediaIdentity, wanted map[model.EpisodeKey]bool, engine *mediaquality.Engine, memo map[fillShareLeaf]EpisodeFillPick) ([]EpisodeFillPick, fillShareView) {
	view := entry.view()
	if entry.expired || entry.retryOrder != 0 {
		return nil, view
	}
	if len(entry.pages) == 0 && p.declared {
		k := p.possible[0]
		version := strings.Join(p.input.Specs, " · ")
		pick := EpisodeFillPick{EpisodeKey: k, CandidateID: "sd_" + DirectLinkKey(p.cacheKey, episodeLabel(k.Season, k.Episode)), FileName: episodeLabel(k.Season, k.Episode) + " " + p.input.Title, Size: fillPostBytes(p.input.Size), Version: version, QualityLabel: version, Score: p.score, group: strings.ToLower(version), Evidence: "declared", ShareURL: p.share.URL, shareKey: p.cacheKey, TransferSupported: true}
		return []EpisodeFillPick{pick}, view
	}
	var picks []EpisodeFillPick
	for _, file := range view.leaves {
		// 本轮已读的页只检查可达性，不反复解析和评分。缓存不跨链接、策略或任务。
		if pick, ok := memo[file]; ok {
			if pick.CandidateID != "" {
				picks = append(picks, pick)
			}
			continue
		}
		if memo != nil && view.incomplete {
			memo[file] = EpisodeFillPick{}
		}
		k, facts := fillLeafEpisode(file, target.TMDBID)
		// 帖子只用于筛查链接。已读到的文件按真实编号与本次缺集范围取交集。
		if !wanted[k] {
			continue
		}
		titleOnly := false
		if p.titleOnly {
			ok, verified := fillPathIdentity(file, target)
			if !ok {
				continue
			}
			titleOnly = !verified
		}
		id := fillLeafID(p.cacheKey, file)
		coord := facts.Coordinate
		name := strings.TrimSpace(file.Name)
		stem := strings.TrimSuffix(name, path.Ext(name))
		if !coord.Valid || coord.End > len(stem) {
			continue
		}
		version := strings.Trim(stem[:coord.Start]+stem[coord.End:], " .-_")
		label, score := fillFileQuality(engine, id, name, file.Size, fillSourceShare, facts)
		picks = append(picks, EpisodeFillPick{EpisodeKey: k, CandidateID: id, FileName: file.Name, Size: file.Size, Version: version, QualityLabel: label, Score: score, group: strings.ToLower(version), Evidence: "snapshot", ShareURL: p.share.URL, shareKey: p.cacheKey, TransferSupported: file.owner != "", titleOnly: titleOnly})
		if memo != nil && view.incomplete {
			memo[file] = picks[len(picks)-1]
		}
	}
	return picks, view
}

type skippedShareLinks struct {
	expired, review, pending int
}

// 仅跳过 115 明确指出该分享暂时或永久不可用的情况。账号、限流及未知错误必须停止整轮检查。
func (s *skippedShareLinks) add(err error) bool {
	switch {
	case !p115.CloudRequestRetryAt(err).IsZero() || errors.Is(err, p115.ErrShareThrottled):
		return false
	case errors.Is(err, p115.ErrShareExpired):
		s.expired++
	case errors.Is(err, p115.ErrShareUnderReview):
		s.review++
	case errors.Is(err, p115.ErrShareSnapshotPending):
		s.pending++
	default:
		return false
	}
	return true
}

func (s skippedShareLinks) notice() string {
	var reasons []string
	if s.expired > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 条已失效的分享", s.expired))
	}
	if s.review > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 条审核中的分享", s.review))
	}
	if s.pending > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 条正在生成快照的分享", s.pending))
	}
	return "已跳过 " + strings.Join(reasons, "、")
}

func shareProbeNotice(err error) string {
	var changed *EpisodeFillError
	var upstream *p115.HTTPError
	switch {
	case errors.As(err, &changed):
		return changed.Message
	case !p115.CloudRequestRetryAt(err).IsZero() || errors.Is(err, p115.ErrShareThrottled):
		return "115 正在限流或冷却，已停止检查，请稍后重试"
	case errors.Is(err, p115.ErrShareLoginRequired) || errors.As(err, &upstream) && upstream.Status == http.StatusUnauthorized:
		return "115 主账号登录已失效，请重新登录后再检查"
	case errors.Is(err, context.Canceled):
		return "检查已取消，已保留核对过的结果"
	case errors.Is(err, context.DeadlineExceeded):
		return "检查超时，已保留核对过的结果，请稍后重试"
	case errors.Is(err, p115.ErrShareExpired):
		return "分享已取消或已失效，请更换分享链接"
	case errors.Is(err, p115.ErrShareUnderReview):
		return "分享正在审核中，请稍后再检查"
	case errors.Is(err, p115.ErrShareSnapshotPending):
		return "115 正在生成分享快照，请稍后再检查"
	default:
		return "暂时无法读取分享目录，已停止检查并保留已有结果"
	}
}

func (f *fillShareService) plan(ctx context.Context, p *EpisodeFillPlan, inputs []EpisodeFillShareCandidate, probe *EpisodeFillProbeInput, a P115Account, identity MediaIdentity, ordered []model.EpisodeKey, dates map[model.EpisodeKey]string, policy mediaquality.Policy) error {
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		return err
	}
	refs := make([]EpisodeRef, 0, len(ordered))
	wanted := make(map[model.EpisodeKey]bool, len(ordered))
	for _, k := range ordered {
		wanted[k] = true
		refs = append(refs, EpisodeRef{Season: k.Season, Episode: k.Episode})
	}
	var posts []*fillSharePost
	seen := map[string]*fillSharePost{}
	for _, c := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		post := parseFillSharePost(c, a, identity, refs, dates, engine)
		if post == nil {
			p.Summary.IgnoredCandidateCount++
			continue
		}
		entry := f.cache.get(post.cacheKey)
		if entry.expired {
			p.Summary.IgnoredCandidateCount++
			continue
		}
		if probe != nil && len(probe.ProbeIDs) == 0 {
			post.retryOrder = entry.retryOrder
		}
		if prev := seen[post.cacheKey]; prev != nil {
			if !slices.Equal(prev.possible, post.possible) || prev.declared != post.declared {
				// 对同一链接的不同声明只检查一次，不能凭其中一个标题直接投递。
				prev.declared = false
				prev.possible = ordered
				prev.reason = "同一链接的季集声明不一致，需核对分享文件"
			}
			p.Summary.IgnoredCandidateCount++
			continue
		}
		seen[post.cacheKey] = post
		posts = append(posts, post)
	}
	slices.SortFunc(posts, func(x, y *fillSharePost) int {
		// 批量检查先看未尝试的分享，再从最早遇到审核或快照等待的分享开始重试。
		if x.retryOrder != y.retryOrder {
			return cmp.Compare(x.retryOrder, y.retryOrder)
		}
		if x.priority != y.priority {
			return cmp.Compare(y.priority, x.priority)
		}
		if x.score != y.score {
			return cmp.Compare(y.score, x.score)
		}
		if x.input.PostedAt != y.input.PostedAt {
			return cmp.Compare(y.input.PostedAt, x.input.PostedAt)
		}
		return cmp.Compare(x.share.URL, y.share.URL)
	})
	covered := make(map[model.EpisodeKey]int)
	pending := make(map[string]fillShareView)
	byPost := make(map[string][]EpisodeFillPick)
	skippedThisRound := make(map[string]bool)
	var skippedLinks skippedShareLinks
	uid := p115.CookieUserID(a.Cookie)
	total := 0
	refresh := func(post *fillSharePost, memo map[fillShareLeaf]EpisodeFillPick) {
		for _, v := range byPost[post.cacheKey] {
			covered[v.EpisodeKey]--
			if covered[v.EpisodeKey] == 0 {
				delete(covered, v.EpisodeKey)
			}
			total--
		}
		entry := f.cache.get(post.cacheKey)
		picks, view := post.picks(entry, identity, wanted, engine, memo)
		if skippedThisRound[post.cacheKey] {
			// 后续页出现审核或快照未就绪时，本轮也不使用该链接先前读到的文件。
			picks = nil
		}
		if root := entry.pages[generationSnapshotPageKey{CID: "0"}]; root != nil && root.OwnerID != "" {
			for i := range picks {
				if !picks[i].TransferSupported {
					continue
				}
				picks[i].Ownership = "external"
				if root.OwnerID == uid {
					picks[i].Ownership = "own"
				}
			}
		}
		view.leaves = nil
		if len(picks) > maxFillCandidates-total {
			picks = picks[:maxFillCandidates-total]
			p.ProbeNotice = "候选文件已达到单次选片上限，请缩小季集范围"
		}
		total += len(picks)
		byPost[post.cacheKey] = picks
		pending[post.cacheKey] = view
		for _, v := range picks {
			covered[v.EpisodeKey]++
		}
	}
	for _, post := range posts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if total >= maxFillCandidates {
			p.ProbeNotice = "候选文件已达到单次选片上限，请缩小季集范围"
			break
		}
		refresh(post, nil)
	}
	rank := func() EpisodeFillPlan {
		pools := make(fillPools)
		for _, post := range posts {
			for _, v := range byPost[post.cacheKey] {
				pools[v.EpisodeKey] = append(pools[v.EpisodeKey], v)
			}
		}
		result := EpisodeFillPlan{Strategy: p.Strategy, Source: p.Source}
		result.rank(ordered, pools)
		keys := map[string]bool{}
		for _, v := range result.Episodes {
			keys[v.shareKey] = true
		}
		result.Summary.SourceShareCount = len(keys)
		return result
	}
	current := rank()
	canConsolidate := func(post *fillSharePost) bool {
		return current.Summary.SourceShareCount >= 4 && post.collection && !skippedThisRound[post.cacheKey]
	}
	fillsGap := func(post *fillSharePost) bool {
		if len(current.Uncovered) == 0 {
			return false
		}
		for _, k := range post.possible {
			if covered[k] == 0 {
				return true
			}
		}
		return false
	}
	needs := func(post *fillSharePost) bool {
		return canConsolidate(post) || fillsGap(post)
	}
	if probe != nil {
		// 按首次选片固定本轮目的。补齐后不继续消耗剩余预算做来源合并。
		shouldProbe := needs
		if probe.AutoProbe {
			if len(current.Uncovered) > 0 {
				shouldProbe = fillsGap
			} else {
				shouldProbe = canConsolidate
				probe.MaxLinks, probe.MaxRequests = 1, 4
			}
		}
		allowed := make(map[string]bool, len(probe.ProbeIDs))
		for _, id := range probe.ProbeIDs {
			allowed[id] = true
		}
		links := 0
		for _, post := range posts {
			if p.ProbeNotice != "" || links >= probe.MaxLinks || p.Summary.ProbeRequestsUsed >= probe.MaxRequests {
				break
			}
			if skippedThisRound[post.cacheKey] || pending[post.cacheKey].next.CID == "" || len(allowed) > 0 && !allowed[post.share.URL] || !shouldProbe(post) {
				continue
			}
			if a.ID == "" || a.UID == "" || a.Cookie == "" {
				p.ProbeNotice = "请先配置并登录 115 主账号"
				probe.problem = p.ProbeNotice
				break
			}
			links++
			memo := make(map[fillShareLeaf]EpisodeFillPick)
			for n := 0; n < fillSharePageLimit && shouldProbe(post) && p.ProbeNotice == "" && p.Summary.ProbeRequestsUsed < probe.MaxRequests; n++ {
				next := pending[post.cacheKey].next
				if next.CID == "" {
					break
				}
				used, e := f.fetchPage(ctx, a, post.share, next)
				p.Summary.ProbeRequestsUsed += used
				if canceled := ctx.Err(); canceled != nil {
					e = canceled
				}
				if e != nil {
					if skippedLinks.add(e) {
						skippedThisRound[post.cacheKey] = true
						post.reason = shareProbeNotice(e)
					} else {
						p.ProbeNotice = shareProbeNotice(e)
						probe.problem = p.ProbeNotice
					}
				}
				refresh(post, memo)
				current = rank()
				if e != nil {
					break
				}
			}
		}
	}
	p.Episodes = append(p.Episodes, current.Episodes...)
	p.Uncovered = append(p.Uncovered, current.Uncovered...)
	p.Skipped = append(p.Skipped, current.Skipped...)
	p.Summary.SourceShareCount = current.Summary.SourceShareCount
	for _, post := range posts {
		if !needs(post) {
			continue
		}
		view := pending[post.cacheKey]
		if view.next.CID != "" {
			p.ProbeCandidates = append(p.ProbeCandidates, post.pending())
			if canConsolidate(post) {
				p.ProbeRecommendation = fmt.Sprintf("所选剧集分散在 %d 条分享中。检查可能包含整季的分享，有机会减少核对和转存次数。", p.Summary.SourceShareCount)
			}
		} else if view.incomplete && p.ProbeNotice == "" {
			p.ProbeNotice = "部分分享超出目录层数或分页限制，未自动选择未核验的文件"
		}
	}
	p.Summary.ProbePendingCount = len(p.ProbeCandidates)
	if probe != nil && probe.problem == "" {
		if p.ProbeNotice == "" && p.Summary.ProbePendingCount > 0 {
			p.ProbeNotice = fmt.Sprintf("还有 %d 条分享可继续检查。", p.Summary.ProbePendingCount)
		}
		if len(skippedThisRound) > 0 {
			p.ProbeNotice = skippedLinks.notice() + "。" + p.ProbeNotice
		}
	}
	for i := range p.Episodes {
		item := &p.Episodes[i]
		if item.Evidence == "declared" {
			item.Reason += "，帖子声明单集，执行时核验"
		} else if item.titleOnly {
			item.Reason += "，仅片名一致，未标年份或 TMDB"
		} else {
			item.Reason += "，已核验分享文件"
		}
		item.sealed, err = f.seal(item.ShareURL, item.CandidateID)
		if err != nil {
			return err
		}
	}
	return nil
}
