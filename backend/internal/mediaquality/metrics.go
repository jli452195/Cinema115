package mediaquality

import (
	"cmp"
	"math/bits"
)

type slotCandidate struct {
	candidate Candidate
	result    Result
}

type slotMetric struct {
	group, status, reason    string
	tieBreak, sizeByDuration bool
}

func (m slotMetric) compareValues(a, b Candidate) int {
	if m.group == GroupVideoBitrate {
		return cmp.Compare(b.VideoBitrateBps, a.VideoBitrateBps)
	}
	if !m.sizeByDuration {
		return cmp.Compare(b.SizeBytes, a.SizeBytes)
	}
	// 用交叉乘积比较字节每秒，完整保留整数精度并避免乘积溢出。
	bHi, bLo := bits.Mul64(uint64(b.SizeBytes), uint64(a.DurationSeconds))
	aHi, aLo := bits.Mul64(uint64(a.SizeBytes), uint64(b.DurationSeconds))
	if order := cmp.Compare(bHi, aHi); order != 0 {
		return order
	}
	return cmp.Compare(bLo, aLo)
}

type bitrateBands struct{ low, high int64 }

// 视频流档位以 H.264 为基准，按分辨率和编码设置。档位是评分预设，实际档位分由策略配置。
var h264BitrateBands = map[string]bitrateBands{
	"480p":  {800_000, 1_500_000},
	"576p":  {1_000_000, 2_000_000},
	"720p":  {1_700_000, 3_400_000},
	"1080i": {3_500_000, 5_750_000},
	"1080p": {3_500_000, 5_750_000},
	"1440p": {6_000_000, 10_000_000},
	"2160p": {10_000_000, 18_000_000},
	"4320p": {30_000_000, 55_000_000},
}

func candidateBitrateBands(candidate Candidate) (bitrateBands, bool) {
	resolution, codec := candidate.Attributes["resolution"], candidate.Attributes["videoCodec"]
	bands, exists := h264BitrateBands[resolution.Value]
	if !exists || resolution.State != StateKnown || codec.State != StateKnown {
		return bitrateBands{}, false
	}
	var scale int64
	switch codec.Value {
	case "h264":
		scale = 10
	case "hevc":
		scale = 7
	case "av1":
		scale = 6
	case "vp9":
		scale = 8
	case "mpeg2":
		scale = 15
	default:
		return bitrateBands{}, false
	}
	return bitrateBands{bands.low * scale / 10, bands.high * scale / 10}, true
}

// scoreCommonMetric 先为整槽选择一项，再统一计算档位分，保证任意候选排序时使用同一依据。
func (e *Engine) scoreCommonMetric(candidates []slotCandidate) slotMetric {
	if len(candidates) < 2 {
		return slotMetric{}
	}
	useRate, useSize := e.weights[GroupVideoBitrate] > 0, e.weights[GroupFileSize] > 0
	if !useRate && !useSize {
		return slotMetric{status: "disabled"}
	}
	reference := candidates[0].candidate
	sameScope := reference.ComparisonKey != ""
	allRates, allSizes, allDurations, allProfiles, sameRawProfile := true, true, true, true, true
	for _, item := range candidates {
		candidate := item.candidate
		sameScope = sameScope && candidate.ComparisonKey == reference.ComparisonKey
		_, hasProfile := candidateBitrateBands(candidate)
		allProfiles = allProfiles && hasProfile
		allRates = allRates && candidate.VideoBitrateBps > 0
		allSizes = allSizes && candidate.SizeBytes > 0
		allDurations = allDurations && candidate.DurationSeconds > 0
		sameRawProfile = sameRawProfile && candidate.Kind == reference.Kind &&
			candidate.Attributes["resolution"].Value == reference.Attributes["resolution"].Value &&
			candidate.Attributes["videoCodec"].Value == reference.Attributes["videoCodec"].Value
	}
	// 缺版本时长时，只有同规格同类型的候选才共用一个参考时长，按原文件大小分档。
	var referenceSeconds int64
	if sameRawProfile && !allDurations {
		switch reference.Kind {
		case "tv":
			referenceSeconds = 25 * 60
		case "movie":
			referenceSeconds = 120 * 60
		}
	}
	canUseRate := useRate && allRates && allProfiles
	canUseSize := useSize && allSizes && allProfiles && (allDurations || referenceSeconds > 0)
	if !canUseRate && !canUseSize {
		if useRate && allRates || useSize && allSizes {
			return slotMetric{status: "incomparable", reason: "specification"}
		}
		return slotMetric{status: "missing"}
	}
	if !sameScope {
		return slotMetric{status: "incomparable", reason: "scope"}
	}
	if canUseRate {
		for i := range candidates {
			item := &candidates[i]
			bands, _ := candidateBitrateBands(item.candidate)
			band := metricBand(float64(item.candidate.VideoBitrateBps), bands)
			e.add(&item.result, GroupVideoBitrate, band, item.candidate.VideoBitrateSource)
		}
		return slotMetric{group: GroupVideoBitrate, status: "applied", tieBreak: sameRawProfile && e.prefersLargerMetric(GroupVideoBitrate)}
	}
	for i := range candidates {
		item := &candidates[i]
		bands, _ := candidateBitrateBands(item.candidate)
		// 原文件档位包含音轨、字幕和封装，使用文件大小组自己的预设边界。
		bands.low += 500_000
		bands.high += 500_000
		duration := referenceSeconds
		if allDurations {
			duration = item.candidate.DurationSeconds
		}
		band := metricBand(float64(item.candidate.SizeBytes)/float64(duration)*8, bands)
		e.add(&item.result, GroupFileSize, band, item.candidate.SizeSource)
	}
	return slotMetric{
		group: GroupFileSize, status: "applied", sizeByDuration: allDurations,
		tieBreak: sameRawProfile && e.prefersLargerMetric(GroupFileSize),
	}
}

func suggestEpisodeScope(candidates []Candidate) string {
	if len(candidates) < 2 {
		return ""
	}
	episode := candidates[0].ComparisonEpisode
	if episode == "" {
		return ""
	}
	for _, candidate := range candidates {
		if candidate.Current || candidate.ComparisonEpisode != episode {
			return ""
		}
	}
	return "tv"
}

func (e *Engine) prefersLargerMetric(group string) bool {
	points := e.points[group]
	return points["low"] <= points["standard"] && points["standard"] <= points["high"] && points["low"] < points["high"]
}

func metricBand(value float64, bands bitrateBands) string {
	switch {
	case value < float64(bands.low):
		return "low"
	case value >= float64(bands.high):
		return "high"
	default:
		return "standard"
	}
}
