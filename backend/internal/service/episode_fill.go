package service

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

const (
	fillConsistent    = "season_consistency"
	fillQuality       = "quality_first"
	fillShare         = "share_strm"
	fillDirect        = "ed2k_strm"
	fillCloud         = "cloud_download"
	fillTransfer      = "share_transfer"
	fillSourceShare   = "share115"
	fillTTL           = 15 * time.Minute
	maxFillCandidates = 5000
)

type EpisodeFillError struct {
	Code    string
	Message string
}

func (e *EpisodeFillError) Error() string  { return e.Message }
func fillError(code, message string) error { return &EpisodeFillError{code, message} }

type EpisodeFillScope struct {
	Seasons  []int              `json:"seasons"`
	Episodes []model.EpisodeKey `json:"episodes"`
}

type EpisodeFillCandidate struct {
	ID         string   `json:"id"`
	URL        string   `json:"url"`
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	VersionKey string   `json:"versionKey"`
	Season     *float64 `json:"season"`
	Episode    *float64 `json:"episode"`
	Ambiguous  bool     `json:"ambiguousEpisode"`
}

type EpisodeFillInput struct {
	AutoProbe        bool                        `json:"autoProbe"`
	ShareCandidates  []EpisodeFillShareCandidate `json:"shareCandidates"`
	Source           string                      `json:"source"`
	Strategy         string                      `json:"strategy"`
	Scope            EpisodeFillScope            `json:"scope"`
	SearchIncomplete bool                        `json:"searchIncomplete"`
	Candidates       []EpisodeFillCandidate      `json:"candidates"`
}

type EpisodeFillSelection struct {
	ShareTransferTarget *CloudTargetSelection `json:"shareTransferTarget"`
	Delivery            string                `json:"delivery"`
	ED2KSTRMTargetID    string                `json:"ed2kStrmTargetId"`
	CloudDownloadTarget *CloudTargetSelection `json:"cloudDownloadTarget"`
	PlanID              string                `json:"planId"`
	RequestID           string                `json:"requestId"`
	SelectedEpisodes    []model.EpisodeKey    `json:"selectedEpisodes"`
}

type EpisodeFillIssue struct {
	Code          string `json:"code"`
	Field         string `json:"field"`
	Message       string `json:"message"`
	SettingsRoute string `json:"settingsRoute"`
}
type EpisodeFillReadiness struct {
	Ready        bool               `json:"ready"`
	SetupMessage string             `json:"setupMessage"`
	OutputDir    string             `json:"outputDir"`
	StagingPath  string             `json:"stagingPath"`
	Issues       []EpisodeFillIssue `json:"issues"`
}

type EpisodeFillSummary struct {
	SourceShareCount      int `json:"sourceShareCount"`
	ProbePendingCount     int `json:"probePendingCount"`
	ProbeRequestsUsed     int `json:"probeRequestsUsed"`
	IgnoredCandidateCount int `json:"ignoredCandidateCount"`
	MissingTotal          int `json:"missingTotal"`
	SelectedCount         int `json:"selectedCount"`
	SkippedCount          int `json:"skippedCount"`
	UncoveredCount        int `json:"uncoveredCount"`
	InFlightCount         int `json:"inFlightCount"`
	BatchCount            int `json:"batchCount"`
}

type EpisodeFillPick struct {
	model.EpisodeKey
	Ownership         string `json:"ownership,omitempty"`
	Evidence          string `json:"evidence,omitempty"`
	ShareURL          string `json:"shareUrl,omitempty"`
	TransferSupported bool   `json:"transferSupported"`
	shareKey          string
	titleOnly         bool
	sealed            string
	CandidateID       string `json:"candidateId"`
	FileName          string `json:"fileName"`
	Size              int64  `json:"size"`
	Version           string `json:"version"`
	QualityLabel      string `json:"qualityLabel"`
	Score             int    `json:"score"`
	Reason            string `json:"reason"`
	BatchIndex        int    `json:"batchIndex"`
	URL               string `json:"url"`
	group             string
}
type EpisodeFillSkip struct {
	model.EpisodeKey
	CandidateID string `json:"candidateId"`
	FileName    string `json:"fileName"`
	Code        string `json:"code"`
	Reason      string `json:"reason"`
}
type EpisodeFillPart struct {
	Index     int    `json:"index"`
	Seasons   []int  `json:"seasons"`
	Count     int    `json:"count"`
	OutputDir string `json:"outputDir"`
}
type EpisodeFillPlan struct {
	ShareMode           string                      `json:"shareMode,omitempty"`
	ProbeRecommendation string                      `json:"probeRecommendation,omitempty"`
	ProbeCandidates     []EpisodeFillProbeCandidate `json:"probeCandidates"`
	ProbeNotice         string                      `json:"probeNotice"`
	PlanID              string                      `json:"planId"`
	ExpiresAt           time.Time                   `json:"expiresAt"`
	TMDBID              int                         `json:"tmdbId"`
	Source              string                      `json:"source"`
	Strategy            string                      `json:"strategy"`
	NumberingRevision   int64                       `json:"numberingRevision"`
	SearchIncomplete    bool                        `json:"searchIncomplete"`
	Readiness           EpisodeFillReadiness        `json:"readiness"`
	Summary             EpisodeFillSummary          `json:"summary"`
	Episodes            []EpisodeFillPick           `json:"episodes"`
	Skipped             []EpisodeFillSkip           `json:"skipped"`
	Uncovered           []model.EpisodeKey          `json:"uncovered"`
	Batches             []EpisodeFillPart           `json:"batches"`
}

type fillSnapshot struct {
	shareMode         string
	id                int
	strategy, source  string
	expires           time.Time
	numbering, policy int64
	scope             string
	target            model.EpisodeFillTarget
	direct, cloud     map[string]model.EpisodeFillTarget
	transfers         map[string]model.EpisodeFillTarget
	picks             []EpisodeFillPick
}

type EpisodeFillService struct {
	Relay          *ED2KRelayService
	share115       *fillShareService
	ED2KSTRM       *ED2KSTRMService
	CloudDownloads *CloudDownloadService
	CloudSettings  *CloudDownloadSettings
	active         sync.Map
	wake           chan struct{}
	store          *storage.Store
	matcher        *ResourceMatchService
	shares         *ED2KShareService
	mu             sync.Mutex
	plans          map[string]fillSnapshot
}

func NewEpisodeFillService(store *storage.Store, matcher *ResourceMatchService, shares *ED2KShareService) *EpisodeFillService {
	return &EpisodeFillService{store: store, matcher: matcher, shares: shares, plans: make(map[string]fillSnapshot), wake: make(chan struct{}, 1)}
}

func (s *EpisodeFillService) libraryScope() string {
	if library, ok := s.matcher.Library.(*EmbyService); ok {
		return embyScope(library.snapshot())
	}
	return ""
}

func (s *EpisodeFillService) remember(id string, snapshot fillSnapshot) {
	snapshot.picks = slices.Clone(snapshot.picks)
	for i := range snapshot.picks {
		pick := &snapshot.picks[i]
		pick.ShareURL = ""
		if pick.Evidence == "declared" {
			// 帖子正文可能夹带分享参数，待核验的任务仅保留标准集号。
			pick.FileName = episodeLabel(pick.Season, pick.Episode)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var oldest string
	now := time.Now()
	for k, p := range s.plans {
		if !now.Before(p.expires) {
			delete(s.plans, k)
			continue
		}
		if oldest == "" || p.expires.Before(s.plans[oldest].expires) {
			oldest = k
		}
	}
	if len(s.plans) >= 32 {
		delete(s.plans, oldest)
	}
	s.plans[id] = snapshot
}

func fillReadiness(target model.EpisodeFillTarget, setup error, generation GenerateInput, picks []EpisodeFillPick) EpisodeFillReadiness {
	r := EpisodeFillReadiness{Ready: true, Issues: []EpisodeFillIssue{}, StagingPath: target.StagingPath}
	if target.OutputDir != "" {
		r.OutputDir = path.Join("/strm", target.OutputDir)
	}
	if setup != nil {
		issue := EpisodeFillIssue{"invalid_generation", "generation", setup.Error(), "/115/share"}
		if target.AccountID == "" || target.UID == "" {
			issue = EpisodeFillIssue{"primary_required", "accountId", "请先配置并登录 115 主账号", "/helper115"}
		}
		r.Issues = append(r.Issues, issue)
	}
	for _, v := range picks {
		if !ed2kShareVideoAllowed(generation, v.FileName, v.Size) {
			r.Issues = append(r.Issues, EpisodeFillIssue{"invalid_video", "generation", "所选文件不符合分享 STRM 的视频后缀或最小大小设置", "/115/share"})
			break
		}
	}
	if len(picks) > 1 {
		items := make([]model.ED2KShareItem, len(picks))
		for i, v := range picks {
			items[i].Name = v.FileName
		}
		if _, err := ed2kShareStagingParent(target.StagingCID, items); err != nil {
			r.Issues = append(r.Issues, EpisodeFillIssue{"staging_required", "targetCID", err.Error(), "/115/cloud-download"})
		}
	}
	if len(r.Issues) > 0 {
		r.Ready = false
		r.SetupMessage = r.Issues[0].Message
	}
	return r
}

func (s *EpisodeFillService) Plan(ctx context.Context, id int, in EpisodeFillInput) (EpisodeFillPlan, error) {
	if in.Source == fillSourceShare && in.AutoProbe {
		return s.planWithProbe(ctx, id, EpisodeFillProbeInput{EpisodeFillInput: in})
	}
	return s.plan(ctx, id, in, nil)
}

func (s *EpisodeFillService) plan(ctx context.Context, id int, in EpisodeFillInput, probe *EpisodeFillProbeInput) (EpisodeFillPlan, error) {
	var p EpisodeFillPlan
	if in.Source == "" {
		in.Source = "ed2k"
	}
	if in.Strategy == "" {
		in.Strategy = fillConsistent
	}
	if len(in.ShareCandidates) > 500 || in.Source == fillSourceShare && len(in.Candidates) > 0 || in.Source != "share115" && len(in.ShareCandidates) > 0 {
		return p, fillError("invalid_request", "请检查分享来源，每次最多预览 500 个分享链接")
	}
	if id < 1 || in.Source != "ed2k" && in.Source != fillSourceShare || in.Strategy != fillConsistent && in.Strategy != fillQuality || len(in.Candidates) > maxFillCandidates {
		return p, fillError("invalid_request", "请检查剧集、来源和选片策略，每次最多预览 5000 个候选文件")
	}
	seasons := make(map[int]bool)
	episodes := make(map[model.EpisodeKey]bool)
	for _, n := range in.Scope.Seasons {
		if n < 1 {
			return p, fillError("invalid_request", "补集范围仅支持正季")
		}
		seasons[n] = true
	}
	for _, k := range in.Scope.Episodes {
		if k.Season < 1 || k.Episode < 1 {
			return p, fillError("invalid_request", "补集范围仅支持正季正集")
		}
		episodes[k] = true
	}
	scope := s.libraryScope()
	dates := make(map[model.EpisodeKey]string)
	identity, missing, _, err := s.matcher.mediaSnapshot(ctx, "tv", id, dates)
	if scope != s.libraryScope() {
		return p, fillError("invalid_request", "Emby 媒体库范围已变化，请刷新后重试")
	}
	if err != nil {
		reason := "剧集缺集信息暂时不可用"
		if issue, ok := err.(mediaSnapshotIssue); ok {
			reason = string(issue)
		}
		return p, fillError("invalid_request", reason+"，请刷新后重试")
	}
	if identity.Numbering != nil && identity.Numbering.GroupID != "" && len(missing) == 0 {
		return p, fillError("unsupported_numbering", "自定义季集方案暂不支持自动补集")
	}
	token, err := organizeToken()
	if err != nil {
		return p, err
	}
	p = EpisodeFillPlan{PlanID: "efp_" + token, TMDBID: id, Strategy: in.Strategy, Source: in.Source, SearchIncomplete: in.SearchIncomplete,
		ProbeCandidates: []EpisodeFillProbeCandidate{},
		Episodes:        []EpisodeFillPick{}, Skipped: []EpisodeFillSkip{}, Uncovered: []model.EpisodeKey{}, Batches: []EpisodeFillPart{}}
	if identity.Numbering != nil {
		p.NumberingRevision = identity.Numbering.Revision
	}
	account, settings, target, setup := s.shares.prepareTarget("")
	active, err := s.store.EpisodeFillActive(ctx, id)
	if err != nil {
		return p, err
	}
	wanted := make(map[model.EpisodeKey]bool)
	ordered := make([]model.EpisodeKey, 0, len(missing))
	for _, m := range missing {
		k := model.EpisodeKey{Season: m.Season, Episode: m.Episode}
		if len(seasons) > 0 && !seasons[k.Season] || len(episodes) > 0 && !episodes[k] {
			continue
		}
		p.Summary.MissingTotal++
		switch {
		case identity.Numbering != nil && identity.Numbering.GroupID != "":
			p.Skipped = append(p.Skipped, EpisodeFillSkip{EpisodeKey: k, Code: "unsupported_numbering", Reason: "自定义季集方案暂不支持自动补集"})
		case active[k]:
			p.Summary.InFlightCount++
			p.Skipped = append(p.Skipped, EpisodeFillSkip{EpisodeKey: k, Code: "in_flight", Reason: "已有补集任务，正在等待入库"})
		default:
			wanted[k] = true
			ordered = append(ordered, k)
		}
	}
	policy, revision, err := s.store.MediaQualityPolicy(ctx)
	if err != nil {
		return p, err
	}
	snapshot := fillSnapshot{id: id, strategy: p.Strategy, source: p.Source, numbering: p.NumberingRevision, policy: revision, scope: scope, target: target}
	if in.Source == fillSourceShare {
		if s.share115 == nil {
			return p, fillError("setup_not_ready", "115 分享补集尚未初始化")
		}
		snapshot.target = shareFillTarget(target)
		p.ShareMode = fillShareMode(settings)
		snapshot.shareMode = p.ShareMode
		snapshot.transfers = s.share115.transferTargets(account)
		if err := s.share115.plan(ctx, &p, in.ShareCandidates, probe, account, identity, ordered, dates, policy); err != nil {
			return p, err
		}
		p.Readiness = shareFillReadiness(target, setup, settings, p.Episodes)
		p.Batches = shareFillParts(p.Episodes, p.Readiness.OutputDir, false, p.ShareMode)
	} else {
		if len(ordered) > 0 {
			if err := p.selectED2K(ctx, in.Candidates, wanted, ordered, policy); err != nil {
				return p, err
			}
		} else {
			p.Summary.IgnoredCandidateCount = len(in.Candidates)
		}
		p.Readiness = fillReadiness(target, setup, settings.Generation, p.Episodes)
		p.Batches = splitEpisodeFill(p.Episodes, p.Readiness.OutputDir, fillShare)
		snapshot.direct, snapshot.cloud = s.directTargets(ctx), s.cloudTargets()
	}
	p.Summary.SelectedCount = len(p.Episodes)
	p.Summary.UncoveredCount = len(p.Uncovered)
	p.Summary.SkippedCount = len(p.Skipped)
	p.Summary.BatchCount = len(p.Batches)
	p.ExpiresAt = time.Now().UTC().Add(fillTTL)
	snapshot.expires, snapshot.picks = p.ExpiresAt, p.Episodes
	s.remember(p.PlanID, snapshot)
	return p, nil
}

func fillNameKey(name string) string {
	return strings.ToLower(safeSTRMName(strings.TrimSuffix(name, path.Ext(name)))) + ".strm"
}
