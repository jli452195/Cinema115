package mediaquality

import (
	"slices"
	"strconv"
	"strings"
)

func retentionEligibility(candidate Candidate, result Result, policy *RetentionPolicy) (state, reason string) {
	if candidate.RetentionBlocked != "" {
		return "pending", candidate.RetentionBlocked
	}
	if len(policy.AllowedRanges) > 0 {
		if result.DynamicRange == "" {
			return "pending", "无法确认是否满足接受的动态范围"
		}
		if !slices.Contains(policy.AllowedRanges, result.DynamicRange) {
			return "excluded", "动态范围不在接受范围内"
		}
	}
	if policy.MinResolution != "" {
		resolution := candidate.Attributes["resolution"]
		if resolution.State != StateKnown || !allowedRetentionValue("resolution", resolution.Value) {
			return "pending", "无法确认是否满足最低分辨率"
		}
		if retentionResolution(resolution.Value) < retentionResolution(policy.MinResolution) {
			return "excluded", "低于最低分辨率"
		}
	}
	if result.SlotState == StateConflict || candidate.Attributes["resolution"].State == StateConflict ||
		candidate.Attributes["source"].State == StateConflict || candidate.Attributes["videoCodec"].State == StateConflict {
		return "pending", "版本规格存在冲突，待核对"
	}
	return "", ""
}

func retentionResolution(value string) int {
	lines, _ := strconv.Atoi(strings.TrimRight(value, "pi"))
	return lines
}

func retentionMatches(entry slotCandidate, match RetentionMatch) bool {
	candidate := entry.candidate
	return (len(match.DynamicRanges) == 0 || slices.Contains(match.DynamicRanges, entry.result.DynamicRange)) &&
		retentionMatchAttribute(candidate.Attributes["resolution"], match.Resolutions, false) &&
		retentionMatchAttribute(candidate.Attributes["source"], match.Sources, true) &&
		retentionMatchAttribute(candidate.Attributes["videoCodec"], match.VideoCodecs, false) &&
		(len(match.Audio) == 0 || slices.ContainsFunc(match.Audio, func(value string) bool {
			return retentionMatchAudio(candidate, value)
		})) &&
		(len(match.Subtitles) == 0 || slices.ContainsFunc(match.Subtitles, func(value string) bool {
			return retentionMatchSubtitle(candidate, value)
		}))
}

func retentionMatchAttribute(evidence Evidence, values []string, allowInferred bool) bool {
	return len(values) == 0 || (evidence.State == StateKnown || allowInferred && evidence.State == StateInferred) &&
		slices.Contains(values, evidence.Value)
}

func retentionMatchAudio(candidate Candidate, value string) bool {
	evidence := candidate.Attributes["audio"]
	if evidence.State == StateConflict {
		return false
	}
	if candidate.Audio == nil {
		return evidence.State == StateKnown && evidence.Value == value
	}
	for _, track := range candidate.Audio {
		switch value {
		case "mandarin":
			if isMandarinAudio(track) {
				return true
			}
		case "stereo":
			if track.Channels == 2 {
				return true
			}
		case "surround":
			if track.Channels > 2 {
				return true
			}
		case "atmos":
			if track.Atmos {
				return true
			}
		case "lossless":
			if isLosslessAudio(track) {
				return true
			}
		default:
			if audioItem(track) == value {
				return true
			}
		}
	}
	return false
}

func retentionMatchSubtitle(candidate Candidate, value string) bool {
	evidence := candidate.Attributes["subtitles"]
	if evidence.State == StateConflict {
		return false
	}
	if candidate.Subtitles == nil {
		return evidence.State == StateKnown && (evidence.Value == value || value == "zh" && slices.Contains([]string{
			"zh-styled-ass", "zh-ass", "zh-text", "zh-graphical", "zh-external",
		}, evidence.Value))
	}
	for _, track := range candidate.Subtitles {
		if !chineseSubtitle(track.Language) || strings.EqualFold(track.Meaning, "forced") {
			continue
		}
		if value == "zh" || subtitleItem(track) == value {
			return true
		}
		// 外挂或特效是额外特征，仍可匹配轨道本身的中文格式。
		track.External, track.Styled = false, false
		if subtitleItem(track) == value {
			return true
		}
	}
	return false
}

func retentionPreserved(candidate Candidate, features []string) uint8 {
	var found uint8
	for i, value := range features {
		if (value == "mandarin" && retentionMatchAudio(candidate, value)) ||
			(value != "mandarin" && retentionMatchSubtitle(candidate, value)) {
			found |= 1 << i
		}
	}
	return found
}

func retentionPreservedLabel(features []string, mask uint8) string {
	var labels []string
	for i, value := range features {
		if mask&(1<<i) == 0 {
			continue
		}
		switch value {
		case "mandarin":
			labels = append(labels, "国语音轨")
		case "zh":
			labels = append(labels, "中文字幕")
		case "zh-styled-ass":
			labels = append(labels, "中文 ASS 特效字幕")
		}
	}
	return strings.Join(labels, "、")
}
