package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/mediaquality"
)

var ErrMediaQualityInput = errors.New("版本评分输入无效")

const mediaQualityMaxCandidates = 40

type MediaQualityStore interface {
	MediaQualityPolicy(context.Context) (mediaquality.Policy, int64, error)
	SaveMediaQualityPolicy(context.Context, mediaquality.Policy, int64) (int64, error)
}

type MediaQualityLibrary interface {
	Status(context.Context) (EmbyStatus, error)
	Versions(context.Context, string, string, EmbyVersionQuery) (EmbyVersionPage, error)
}

type MediaQuality struct {
	Store   MediaQualityStore
	Library MediaQualityLibrary
}

type MediaQualitySettings struct {
	Revision int64                          `json:"revision"`
	Policy   mediaquality.Policy            `json:"policy"`
	Defaults mediaquality.Policy            `json:"defaults"`
	Catalog  []mediaquality.GroupDefinition `json:"catalog"`
}

func (s MediaQuality) Settings(ctx context.Context) (MediaQualitySettings, error) {
	policy, revision, err := s.Store.MediaQualityPolicy(ctx)
	if err != nil {
		return MediaQualitySettings{}, fmt.Errorf("读取版本评分配置: %w", err)
	}
	return mediaQualitySettings(policy, revision), nil
}

func mediaQualitySettings(policy mediaquality.Policy, revision int64) MediaQualitySettings {
	return MediaQualitySettings{Revision: revision, Policy: policy, Defaults: mediaquality.DefaultPolicy(), Catalog: mediaquality.Catalog()}
}

func (s MediaQuality) Save(ctx context.Context, policy mediaquality.Policy, expected int64) (MediaQualitySettings, error) {
	if expected < 0 || expected >= 1<<53-1 {
		return MediaQualitySettings{}, fmt.Errorf("%w：配置版本不正确", ErrMediaQualityInput)
	}
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		return MediaQualitySettings{}, fmt.Errorf("%w：%v", ErrMediaQualityInput, err)
	}
	canonical := engine.Policy()
	revision, err := s.Store.SaveMediaQualityPolicy(ctx, canonical, expected)
	if err != nil {
		return MediaQualitySettings{}, fmt.Errorf("保存版本评分配置: %w", err)
	}
	return mediaQualitySettings(canonical, revision), nil
}

type MediaQualityWork struct {
	Kind    string `json:"kind"`
	TMDBID  int    `json:"tmdbId"`
	Season  *int   `json:"season,omitempty"`
	Episode *int   `json:"episode,omitempty"`
}

type MediaQualityCandidateInput struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	SizeBytes       string `json:"sizeBytes,omitempty"`
	SizeSource      string `json:"sizeSource,omitempty"`
	DurationSeconds int64  `json:"durationSeconds,omitempty"`
}

type MediaQualityPreviewInput struct {
	Policy         *mediaquality.Policy         `json:"policy,omitempty"`
	Candidates     []MediaQualityCandidateInput `json:"candidates"`
	Work           *MediaQualityWork            `json:"work,omitempty"`
	ComparisonKind string                       `json:"comparisonKind,omitempty"`
}

type MediaQualityPreview struct {
	mediaquality.Report
	LibraryStatus  string `json:"libraryStatus,omitempty"`
	LibraryMessage string `json:"libraryMessage,omitempty"`
}

func (s MediaQuality) Preview(ctx context.Context, input MediaQualityPreviewInput) (MediaQualityPreview, error) {
	if err := validateMediaQualityPreview(input); err != nil {
		return MediaQualityPreview{}, err
	}
	var policy mediaquality.Policy
	if input.Policy != nil {
		policy = *input.Policy
	} else {
		stored, _, err := s.Store.MediaQualityPolicy(ctx)
		if err != nil {
			return MediaQualityPreview{}, fmt.Errorf("读取版本评分配置: %w", err)
		}
		policy = stored
	}
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		if input.Policy != nil {
			return MediaQualityPreview{}, fmt.Errorf("%w：%v", ErrMediaQualityInput, err)
		}
		return MediaQualityPreview{}, fmt.Errorf("编译已保存的版本评分配置: %w", err)
	}
	manual := make([]mediaQualityCandidateFacts, 0, len(input.Candidates))
	for _, item := range input.Candidates {
		candidate, err := mediaQualityPreviewCandidate(item)
		if err != nil {
			return MediaQualityPreview{}, err
		}
		manual = append(manual, candidate)
	}
	confirmed := confirmMediaQualityComparison(manual, input.ComparisonKind, input.Work)
	candidates := make([]mediaquality.Candidate, 0, len(manual))
	for _, candidate := range manual {
		candidates = append(candidates, candidate.Candidate)
	}
	var result MediaQualityPreview
	if input.Work != nil {
		library, status, message := s.libraryCandidates(ctx, *input.Work)
		result.LibraryStatus, result.LibraryMessage = status, message
		for _, item := range library {
			candidate := mediaQualityEmby(item.id, item.name, item.source)
			candidate.Current = true
			candidate.ComparisonKey = ""
			if item.multipleEpisodes {
				candidate.RetentionBlocked = "在库版本包含多集，无法作为单集版本比较"
			} else if !mediaQualityMatchesComparison(candidate.filename, input.Work.Kind, input.Work) {
				candidate.RetentionBlocked = "在库版本的作品或季集证据有冲突"
			} else if confirmed {
				candidate.Kind = input.Work.Kind
				candidate.ComparisonKey = "confirmed:" + candidate.Kind
			}
			candidates = append(candidates, candidate.Candidate)
		}
	}
	if err := ctx.Err(); err != nil {
		return MediaQualityPreview{}, err
	}
	comparable := confirmed
	if input.ComparisonKind == "" && input.Work == nil {
		comparable = mediaQualityAutomaticScope(candidates)
	}
	result.Report = engine.PlanRetention(candidates, mediaquality.RetentionContext{LibraryStatus: result.LibraryStatus, Comparable: comparable})
	return result, nil
}

func mediaQualityAutomaticScope(candidates []mediaquality.Candidate) bool {
	if len(candidates) < 2 {
		return len(candidates) == 1
	}
	key := candidates[0].ComparisonKey
	if key == "" {
		return false
	}
	for _, candidate := range candidates[1:] {
		if candidate.ComparisonKey != key {
			return false
		}
	}
	return true
}

func mediaQualityPreviewCandidate(input MediaQualityCandidateInput) (mediaQualityCandidateFacts, error) {
	name := strings.TrimSpace(input.Name)
	sizeSource := input.SizeSource
	var size int64
	if strings.HasPrefix(strings.ToLower(name), "ed2k://") {
		link, err := parseED2KImport(name)
		if err != nil || input.SizeBytes != "" || sizeSource != "" {
			return mediaQualityCandidateFacts{}, fmt.Errorf("%w：请输入有效的完整 ED2K 视频链接，大小由链接提供", ErrMediaQualityInput)
		}
		name, size, sizeSource = link.Name, link.Size, "ed2k"
	} else if input.SizeBytes != "" {
		bytes, err := strconv.ParseUint(input.SizeBytes, 10, 63)
		if err != nil || bytes == 0 || mediaQualitySTRMName(name) || (sizeSource != "" && sizeSource != "manual" && sizeSource != "share115") {
			return mediaQualityCandidateFacts{}, fmt.Errorf("%w：候选大小必须是原视频的正整数字节数", ErrMediaQualityInput)
		}
		size = int64(bytes)
		if sizeSource == "" {
			sizeSource = "manual"
		}
	} else if sizeSource != "" {
		return mediaQualityCandidateFacts{}, fmt.Errorf("%w：候选缺少大小字节数", ErrMediaQualityInput)
	}
	candidate := mediaQualityFilename(input.ID, name, "filename")
	candidate.SizeBytes, candidate.SizeSource = size, sizeSource
	candidate.DurationSeconds = input.DurationSeconds
	coordinate := candidate.filename.Coordinate
	if candidate.filename.Identity.Conflict != "" {
		candidate.RetentionBlocked = "文件名中的作品信息有冲突"
	} else if coordinate.Valid && coordinate.Numbering.EndEpisode != 0 {
		candidate.RetentionBlocked = "文件名包含多集，无法作为单集版本比较"
	} else if coordinate.Found && !coordinate.Valid {
		candidate.RetentionBlocked = "文件名中的季集信息有冲突"
	}
	return candidate, nil
}

func mediaQualitySTRMName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".strm")
}

func confirmMediaQualityComparison(candidates []mediaQualityCandidateFacts, kind string, work *MediaQualityWork) bool {
	if work != nil {
		kind = work.Kind
	}
	if kind == "" {
		return false
	}
	// 明确确认可合并不同语言的作品名，保留实际声明的 ID 和季集冲突。
	var knownTMDB int
	var knownNumbering mediafacts.Numbering
	var knownEpisode bool
	for i, candidate := range candidates {
		facts := candidate.filename
		if !mediaQualityMatchesComparison(facts, kind, work) {
			candidates[i].ComparisonKey = ""
			return false
		}
		if id := facts.Identity.TMDBID; id > 0 {
			if knownTMDB > 0 && knownTMDB != id {
				candidates[i].ComparisonKey = ""
				return false
			}
			knownTMDB = id
		}
		if facts.Coordinate.Valid {
			numbering := facts.Coordinate.Numbering
			if knownEpisode && (knownNumbering.Season != numbering.Season || knownNumbering.Episode != numbering.Episode) {
				candidates[i].ComparisonKey = ""
				return false
			}
			knownEpisode, knownNumbering = true, numbering
		}
	}
	for i := range candidates {
		candidates[i].Kind = kind
		candidates[i].ComparisonKey = "confirmed:" + kind
	}
	return true
}

func mediaQualityMatchesComparison(facts mediafacts.FilenameFacts, kind string, work *MediaQualityWork) bool {
	if facts.Identity.Conflict != "" || (work != nil && facts.Identity.TMDBID > 0 && facts.Identity.TMDBID != work.TMDBID) {
		return false
	}
	coord := facts.Coordinate
	if !coord.Found {
		return true
	}
	if kind != "tv" || !coord.Valid || coord.Numbering.EndEpisode != 0 {
		return false
	}
	return work == nil || (coord.Numbering.Season == *work.Season && coord.Numbering.Episode == *work.Episode)
}

func validateMediaQualityPreview(input MediaQualityPreviewInput) error {
	if len(input.Candidates) > mediaQualityMaxCandidates || len(input.Candidates) == 0 && input.Work == nil {
		return fmt.Errorf("%w：请输入最多 %d 个候选名称或指定 Emby 作品", ErrMediaQualityInput, mediaQualityMaxCandidates)
	}
	seen := make(map[string]bool, len(input.Candidates))
	for _, candidate := range input.Candidates {
		nameLimit := 1024
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(candidate.Name)), "ed2k://") {
			nameLimit = 4096
		}
		if candidate.ID == "" || len(candidate.ID) > 128 || candidate.ID != strings.TrimSpace(candidate.ID) ||
			strings.HasPrefix(candidate.ID, "emby:") || seen[candidate.ID] || strings.ContainsFunc(candidate.ID, unicode.IsControl) ||
			strings.TrimSpace(candidate.Name) == "" || len(candidate.Name) > nameLimit || strings.ContainsFunc(candidate.Name, unicode.IsControl) {
			return fmt.Errorf("%w：候选标识重复或名称格式不正确", ErrMediaQualityInput)
		}
		if candidate.DurationSeconds < 0 || candidate.DurationSeconds > 1<<53-1 {
			return fmt.Errorf("%w：候选时长必须是正整数秒", ErrMediaQualityInput)
		}
		seen[candidate.ID] = true
	}
	if input.ComparisonKind != "" && input.ComparisonKind != "movie" && input.ComparisonKind != "tv" {
		return fmt.Errorf("%w：请选择电影或单集作为对比范围", ErrMediaQualityInput)
	}
	if work := input.Work; work != nil {
		if work.TMDBID < 1 || work.TMDBID >= 1<<31 || (work.Kind != "movie" && work.Kind != "tv") {
			return fmt.Errorf("%w：请输入有效的 TMDB 作品", ErrMediaQualityInput)
		}
		if work.Kind == "tv" && (work.Season == nil || work.Episode == nil || *work.Season < 0 || *work.Season > 1000 || *work.Episode < 0 || *work.Episode > 10000) ||
			work.Kind == "movie" && (work.Season != nil || work.Episode != nil) {
			return fmt.Errorf("%w：请为剧集指定有效的季号和集号", ErrMediaQualityInput)
		}
	}
	return nil
}

type mediaQualityLibraryCandidate struct {
	id, name         string
	source           emby.Source
	multipleEpisodes bool
}

// 仅读取已选媒体库中的现有版本，使用单独时限让 Emby 异常时仍能显示手工候选评分。
func (s MediaQuality) libraryCandidates(ctx context.Context, work MediaQualityWork) ([]mediaQualityLibraryCandidate, string, string) {
	if s.Library == nil {
		return nil, "unavailable", "Emby 尚未配置"
	}
	lookup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	status, err := s.Library.Status(lookup)
	if err != nil {
		return nil, "unavailable", "暂时无法读取 Emby 媒体库状态"
	}
	if !status.Configured {
		return nil, "unavailable", "Emby 尚未配置"
	}
	if status.Active == "" {
		return nil, "incomplete", "Emby 媒体库尚未完成同步"
	}
	query := EmbyVersionQuery{Season: work.Season, Episode: work.Episode, ExpectedScope: status.Scope}
	versions, err := s.Library.Versions(lookup, work.Kind, strconv.Itoa(work.TMDBID), query)
	if err != nil && len(versions.Versions) == 0 {
		return nil, "unavailable", "暂时无法读取 Emby 媒体版本，仍可比较手工候选"
	}
	incomplete := err != nil || versions.HasMore || len(versions.Versions) < versions.Total ||
		status.Pending > 0 || status.Failed > 0 || status.MetadataPending > 0 || status.MetadataFailed > 0 ||
		status.ConnectionError != "" || status.Status == "running" || status.Status == "queued"
	out := make([]mediaQualityLibraryCandidate, 0, min(len(versions.Versions), mediaQualityMaxCandidates))
	seen := make(map[string]bool, cap(out))
	for _, item := range versions.Versions {
		if len(item.Sources) == 0 {
			item.Sources = []emby.Source{{}}
		}
		for index, source := range item.Sources {
			if len(out) == mediaQualityMaxCandidates {
				return out, "incomplete", "Emby 版本过多，仅显示已读取的部分版本"
			}
			if len(source.MediaStreams) == 0 {
				incomplete = true
			}
			sourceKey := "id:" + source.ID
			if source.ID == "" {
				sourceKey = "index:" + strconv.Itoa(index)
				incomplete = true
			}
			id := fmt.Sprintf("emby:%x", sha256.Sum256([]byte(item.ItemID+"\x00"+sourceKey)))
			if seen[id] {
				incomplete = true
				continue
			}
			seen[id] = true
			out = append(out, mediaQualityLibraryCandidate{id: id, name: item.Name, source: source, multipleEpisodes: item.MultipleEpisodes})
		}
	}
	if incomplete {
		return out, "incomplete", "Emby 媒体库或媒体版本信息未读全，排序仅供参考"
	}
	if len(out) == 0 {
		return out, "empty", "已选 Emby 媒体库中未找到对应版本"
	}
	return out, "ready", ""
}
