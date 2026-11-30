package mediaquality

import (
	"cmp"
	"strings"
)

const (
	StateKnown    = "known"
	StateInferred = "inferred"
	StateConflict = "conflict"
	StateUnknown  = "unknown"
)

type Evidence struct {
	Value  string `json:"value"`
	State  string `json:"state"`
	Source string `json:"source,omitempty"`
}

type Track struct {
	Codec         string `json:"codec,omitempty"`
	Language      string `json:"language,omitempty"`
	Meaning       string `json:"meaning,omitempty"`
	Source        string `json:"source,omitempty"`
	Channels      int    `json:"channels,omitempty"`
	Atmos         bool   `json:"atmos,omitempty"`
	External      bool   `json:"external,omitempty"`
	ExternalKnown bool   `json:"externalKnown,omitempty"`
	Styled        bool   `json:"styled,omitempty"`
}

type Candidate struct {
	ID                 string              `json:"id"`
	Name               string              `json:"name"`
	Current            bool                `json:"current,omitempty"`
	Attributes         map[string]Evidence `json:"attributes,omitempty"`
	Kind               string              `json:"kind,omitempty"`
	ComparisonKey      string              `json:"-"`
	ComparisonEpisode  string              `json:"-"`
	RetentionBlocked   string              `json:"-"`
	SizeBytes          int64               `json:"sizeBytes,omitempty,string"`
	SizeSource         string              `json:"sizeSource,omitempty"`
	VideoBitrateBps    int64               `json:"videoBitrateBps,omitempty,string"`
	VideoBitrateSource string              `json:"videoBitrateSource,omitempty"`
	DurationSeconds    int64               `json:"durationSeconds,omitempty"`
	// nil 表示缺少轨道资料，空列表表示已明确没有相应轨道。
	Audio     []Track `json:"audio"`
	Subtitles []Track `json:"subtitles"`
}

type Contribution struct {
	GroupID string `json:"groupId"`
	ItemID  string `json:"itemId"`
	Points  int    `json:"points"`
	Weight  int    `json:"weight"`
	Score   int    `json:"score"`
	Source  string `json:"source,omitempty"`
}

type Result struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Current            bool           `json:"current,omitempty"`
	SlotID             string         `json:"slotId,omitempty"`
	SlotHint           string         `json:"slotHint,omitempty"`
	SlotState          string         `json:"slotState"`
	SlotSource         string         `json:"slotSource,omitempty"`
	Status             string         `json:"status"`
	Score              int            `json:"score"`
	Breakdown          []Contribution `json:"breakdown"`
	Unknown            []string       `json:"unknown"`
	Conflicts          []string       `json:"conflicts"`
	Inferred           bool           `json:"inferred,omitempty"`
	InferredFields     []string       `json:"inferredFields"`
	SizeBytes          int64          `json:"sizeBytes,omitempty,string"`
	SizeSource         string         `json:"sizeSource,omitempty"`
	VideoBitrateBps    int64          `json:"videoBitrateBps,omitempty,string"`
	VideoBitrateSource string         `json:"videoBitrateSource,omitempty"`
	DurationSeconds    int64          `json:"durationSeconds,omitempty"`
	DynamicRange       string         `json:"dynamicRange,omitempty"`
	RetentionStatus    string         `json:"retentionStatus,omitempty"`
	RetentionReason    string         `json:"retentionReason,omitempty"`
}

type SlotResult struct {
	ID                 string   `json:"id"`
	CandidateIDs       []string `json:"candidateIds"`
	RankedCandidateIDs []string `json:"rankedCandidateIds"`
	Metric             string   `json:"metric,omitempty"`
	MetricStatus       string   `json:"metricStatus,omitempty"`
	MetricReason       string   `json:"metricReason,omitempty"`
	ScopeSuggestion    string   `json:"scopeSuggestion,omitempty"`
	MetricTieBreak     bool     `json:"metricTieBreak,omitempty"`
	Label              string   `json:"label,omitempty"`
	Capacity           int      `json:"capacity,omitempty"`
	Status             string   `json:"status,omitempty"`
	Fallback           bool     `json:"fallback,omitempty"`
}

type Report struct {
	Revision       string       `json:"revision"`
	Candidates     []Result     `json:"candidates"`
	Slots          []SlotResult `json:"slots"`
	Mode           string       `json:"mode,omitempty"`
	FallbackStatus string       `json:"fallbackStatus,omitempty"`
}

// Classify 按明确动态范围分槽，并允许有片源依据的常规分辨率推定进入 SDR 槽。
func Classify(candidate Candidate) (id string, evidence Evidence) {
	evidence = candidate.Attributes["dynamicRange"]
	switch evidence.State {
	case StateKnown:
		id, evidence.State = rangeSlot(evidence.Value)
		return id, evidence
	case StateConflict:
		return "", evidence
	case StateInferred:
		if slot, _ := rangeSlot(evidence.Value); slot == SlotSDR && canRankInferredSDR(candidate.Attributes) {
			return SlotSDR, evidence
		}
		return "", evidence
	default:
		evidence.State = StateUnknown
		return "", evidence
	}
}

func canRankInferredSDR(attributes map[string]Evidence) bool {
	resolution, source := attributes["resolution"], attributes["source"]
	if resolution.State != StateKnown || (source.State != StateKnown && source.State != StateInferred) {
		return false
	}
	switch resolution.Value {
	case "480p", "576p", "720p", "1080i", "1080p":
	default:
		return false
	}
	switch source.Value {
	case "webdl", "webrip", "bluray", "bdrip", "bd", "hdtv", "dvdrip", "remux":
		return true
	default:
		return false
	}
}

var rangeAliases = strings.NewReplacer("dolby vision", "dv", "dolbyvision", "dv", "dovi", "dv", "hdr10+", "hdr10plus", "+", " ", "/", " ")

func rangeSlot(value string) (string, string) {
	value = rangeAliases.Replace(strings.ToLower(value))
	var dv, hdr, pq, hlg, sdr bool
	for _, token := range strings.Fields(value) {
		switch token {
		case "dv":
			dv = true
		case "hdr":
			hdr = true
		case "hdr10", "hdr10plus":
			pq = true
		case "hlg":
			hlg = true
		case "sdr":
			sdr = true
		default:
			return "", StateUnknown
		}
	}
	switch {
	case pq && hlg || sdr && (hdr || pq || hlg):
		return "", StateConflict
	case dv:
		return SlotDV, StateKnown
	case hdr || pq || hlg:
		return SlotHDR, StateKnown
	case sdr:
		return SlotSDR, StateKnown
	default:
		return "", StateUnknown
	}
}

// Evaluate 对单个候选计算基础评分。大小和码率须在保留规则内用共同依据比较。
func (e *Engine) Evaluate(candidate Candidate) Result {
	result := Result{
		ID: candidate.ID, Name: candidate.Name, Current: candidate.Current,
		Status: "unclassified", Breakdown: make([]Contribution, 0, len(defaults)+1),
		Unknown: []string{}, Conflicts: []string{}, InferredFields: []string{},
	}
	if candidate.SizeBytes > 0 {
		result.SizeBytes, result.SizeSource = candidate.SizeBytes, candidate.SizeSource
	}
	if candidate.VideoBitrateBps > 0 {
		result.VideoBitrateBps, result.VideoBitrateSource = candidate.VideoBitrateBps, candidate.VideoBitrateSource
	}
	result.DurationSeconds = max(0, candidate.DurationSeconds)
	slot, rangeEvidence := Classify(candidate)
	result.SlotID, result.SlotState, result.SlotSource, result.DynamicRange = slot, rangeEvidence.State, rangeEvidence.Source, slot
	if slot != "" {
		result.Status = "ranked"
	} else if rangeEvidence.State == StateInferred {
		result.SlotHint, _ = rangeSlot(rangeEvidence.Value)
	}
	result.note("dynamicRange", rangeEvidence.State)
	for _, group := range e.policy.Groups {
		if group.Weight == 0 {
			continue
		}
		switch group.ID {
		case "audio":
			e.scoreAudio(candidate, &result)
		case "subtitles":
			e.scoreSubtitles(candidate, &result)
		case GroupFileSize, GroupVideoBitrate:
			continue
		default:
			e.scoreFact(group.ID, candidate.Attributes[group.ID], &result)
		}
	}
	return result
}

func (e *Engine) scoreFact(group string, evidence Evidence, result *Result) {
	if evidence.State == StateConflict {
		result.note(group, evidence.State)
		return
	}
	item := strings.ToLower(strings.TrimSpace(evidence.Value))
	_, valid := e.points[group][item]
	if !valid || (evidence.State != StateKnown && evidence.State != StateInferred) {
		result.note(group, StateUnknown)
		return
	}
	result.note(group, evidence.State)
	e.add(result, group, item, evidence.Source)
}

func (r *Result) note(group, state string) {
	switch state {
	case StateConflict:
		r.Conflicts = append(r.Conflicts, group)
	case StateInferred:
		r.Inferred = true
		r.InferredFields = append(r.InferredFields, group)
	case StateUnknown:
		r.Unknown = append(r.Unknown, group)
	}
}

func (e *Engine) add(result *Result, group, item, source string) {
	if item == "" {
		return
	}
	points, weight := e.points[group][item], e.weights[group]
	score := points * weight
	result.Score += score
	result.Breakdown = append(result.Breakdown, Contribution{
		GroupID: group, ItemID: item, Points: points, Weight: weight, Score: score, Source: source,
	})
}

type trackMatch struct{ item, source string }

func (e *Engine) bestTrack(group string, best, next trackMatch) trackMatch {
	if next.item == "" {
		return best
	}
	if best.item == "" {
		return next
	}
	points := e.points[group]
	if points[next.item] > points[best.item] || points[next.item] == points[best.item] && (next.item < best.item || next.item == best.item && next.source < best.source) {
		return next
	}
	return best
}

func audioItem(track Track) string {
	if track.Atmos {
		if strings.EqualFold(track.Codec, "truehd") {
			return "truehd-atmos"
		}
		return "atmos"
	}
	if isLosslessAudio(track) {
		return "lossless"
	}
	if track.Channels > 2 {
		return "surround"
	}
	if track.Channels == 2 {
		return "stereo"
	}
	return ""
}

func isLosslessAudio(track Track) bool {
	codec := strings.ToLower(track.Codec)
	switch codec {
	case "truehd", "dtshdma", "dts-hd ma", "dts-hd-ma", "flac", "alac", "pcm", "mlp":
		return true
	}
	return strings.HasPrefix(codec, "pcm_")
}

func isMandarinAudio(track Track) bool {
	switch strings.ToLower(track.Language) {
	case "cmn", "zh-cmn", "zho-cmn", "mandarin":
		return true
	}
	return false
}

func (e *Engine) scoreAudio(candidate Candidate, result *Result) {
	const group = "audio"
	evidence := candidate.Attributes[group]
	if candidate.Audio == nil || evidence.State == StateConflict {
		e.scoreFact(group, evidence, result)
		return
	}
	var best, mandarin trackMatch
	partial := false
	for _, track := range candidate.Audio {
		item := audioItem(track)
		partial = partial || track.Language == "" || track.Codec == "" || (item == "" && track.Channels == 0)
		best = e.bestTrack(group, best, trackMatch{item: item, source: track.Source})
		if isMandarinAudio(track) {
			mandarin = e.bestTrack(group, mandarin, trackMatch{item: "mandarin", source: track.Source})
		}
	}
	if partial && evidence.State != StateUnknown {
		result.note(group, StateUnknown)
	}
	result.note(group, evidence.State)
	e.add(result, group, best.item, best.source)
	e.add(result, group, mandarin.item, mandarin.source)
}

func subtitleItem(track Track) string {
	if !chineseSubtitle(track.Language) || strings.EqualFold(track.Meaning, "forced") {
		return ""
	}
	codec := strings.ToLower(track.Codec)
	if (codec == "ass" || codec == "ssa") && track.Styled {
		return "zh-styled-ass"
	}
	if track.External && track.ExternalKnown {
		return "zh-external"
	}
	switch codec {
	case "ass", "ssa":
		return "zh-ass"
	case "srt", "subrip", "vtt", "webvtt", "mov_text", "text", "ttml":
		return "zh-text"
	case "pgs", "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "vobsub":
		return "zh-graphical"
	}
	return ""
}

func chineseSubtitle(language string) bool {
	language = strings.ToLower(language)
	switch language {
	case "zh", "zho", "chi", "cmn":
		return true
	}
	return strings.HasPrefix(language, "zh-") || strings.HasPrefix(language, "zho-")
}

func (e *Engine) scoreSubtitles(candidate Candidate, result *Result) {
	const group = "subtitles"
	evidence := candidate.Attributes[group]
	if candidate.Subtitles == nil || evidence.State == StateConflict {
		e.scoreFact(group, evidence, result)
		return
	}
	var best trackMatch
	partial := false
	for _, track := range candidate.Subtitles {
		item := subtitleItem(track)
		if !strings.EqualFold(track.Meaning, "forced") {
			partial = partial || track.Language == "" || (chineseSubtitle(track.Language) && !track.ExternalKnown && item != "zh-styled-ass")
		}
		best = e.bestTrack(group, best, trackMatch{item: item, source: track.Source})
	}
	if partial && evidence.State != StateUnknown {
		result.note(group, StateUnknown)
	}
	result.note(group, evidence.State)
	e.add(result, group, best.item, best.source)
}

// 同分时先保留现有版本，再优先明确动态范围，最后使用可比的精确指标。
func compare(a, b slotCandidate, metric slotMetric) int {
	if order := cmp.Compare(b.result.Score, a.result.Score); order != 0 {
		return order
	}
	if a.result.Current != b.result.Current {
		if a.result.Current {
			return -1
		}
		return 1
	}
	if aKnown, bKnown := a.result.SlotState == StateKnown, b.result.SlotState == StateKnown; aKnown != bKnown {
		if aKnown {
			return -1
		}
		return 1
	}
	if metric.tieBreak {
		if order := metric.compareValues(a.candidate, b.candidate); order != 0 {
			return order
		}
	}
	return cmp.Compare(a.result.ID, b.result.ID)
}
