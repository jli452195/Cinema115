package service

import (
	"regexp"
	"strconv"
	"strings"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/mediaquality"
	"strm115/backend/internal/naming"
	"strm115/backend/internal/releaseparse"
)

type mediaQualityCandidateFacts struct {
	mediaquality.Candidate
	filename mediafacts.FilenameFacts
}

func mediaQualityFilename(id, name, source string) mediaQualityCandidateFacts {
	return prepareMediaQualityCandidate(mediaQualityFilenameEvidence(id, name, source), true)
}

func mediaQualityFilenameEvidence(id, name, source string) mediaquality.Candidate {
	values := mediafacts.Values(name, releaseparse.Spec{}, "")
	candidate := mediaquality.Candidate{ID: id, Name: name, Attributes: make(map[string]mediaquality.Evidence, 7)}
	addMediaQualityTag(candidate.Attributes, "resolution", values, naming.Resolution, source, strings.ToLower)
	addMediaQualityTag(candidate.Attributes, "videoCodec", values, naming.VideoCodec, source, mediaQualityVideoCodec)
	addMediaQualityTag(candidate.Attributes, "bitDepth", values, naming.BitDepth, source, strings.ToLower)
	addMediaQualitySource(candidate.Attributes, name, values, source)
	addMediaQualityFilenameRange(candidate.Attributes, name, values, source)
	inferMediaQualitySDR(candidate.Attributes)
	if audio := mediaQualityFilenameAudio(values, source); audio.State != "" {
		candidate.Attributes["audio"] = audio
	}
	if mode, supplied := values[naming.SubtitleMode]; supplied && mode == "" {
		candidate.Attributes["subtitles"] = mediaquality.Evidence{State: "conflict", Source: source}
	} else if mode == "external" {
		for _, language := range strings.Split(values[naming.Languages], "+") {
			if language == "zh" || strings.HasPrefix(language, "zh-") {
				candidate.Attributes["subtitles"] = mediaquality.Evidence{Value: "zh-external", State: "inferred", Source: source}
				break
			}
		}
	}
	return candidate
}

func prepareMediaQualityCandidate(candidate mediaquality.Candidate, inferEpisode bool) mediaQualityCandidateFacts {
	facts := mediafacts.ParseFilename(candidate.Name)
	if inferEpisode {
		candidate.ComparisonKey, candidate.ComparisonEpisode = mediaQualityEpisodeScope(facts)
		if candidate.ComparisonEpisode != "" {
			candidate.Kind = "tv"
		}
	}
	return mediaQualityCandidateFacts{Candidate: candidate, filename: facts}
}

func mediaQualityEpisodeScope(facts mediafacts.FilenameFacts) (key, episode string) {
	coordinate, identity := facts.Coordinate, facts.Identity
	if !coordinate.Valid || coordinate.Numbering.EndEpisode != 0 || identity.Conflict != "" {
		return "", ""
	}
	episode = strconv.Itoa(coordinate.Numbering.Season) + ":" + strconv.Itoa(coordinate.Numbering.Episode)
	title := mediafacts.NameKey(identity.Name)
	if title == "" {
		return "", episode
	}
	return "tv:" + title + ":" + identity.Year + ":" + strconv.Itoa(identity.TMDBID) + ":" + episode, episode
}

func addMediaQualityTag(attributes map[string]mediaquality.Evidence, attribute string, values map[naming.Field]string, field naming.Field, source string, normalize func(string) string) {
	value, supplied := values[field]
	if !supplied {
		return
	}
	if value == "" {
		attributes[attribute] = mediaquality.Evidence{State: "conflict", Source: source}
		return
	}
	if value = normalize(value); value != "" {
		attributes[attribute] = mediaquality.Evidence{Value: value, State: "known", Source: source}
	}
}

const qualityBDResolution = `(?:[0-9]{3,4}(?:[pi]|[ \t]*[x×][ \t]*[0-9]{3,4}[pi]?)|[48]k)`
const qualityBDSpecSeparator = `[ ._,\t\[\]()【】（）]`

// 只接受分辨率旁的独立 BD。以 -BD 结尾的写法可能是发布组，不纳入评分。
var qualityBDSource = regexp.MustCompile(`(?i)(?:(?:^|` + qualityBDSpecSeparator + `)` + qualityBDResolution + qualityBDSpecSeparator + `+bd|[\[(【（][ \t]*bd` + qualityBDSpecSeparator + `+` + qualityBDResolution + `)(?:$|` + qualityBDSpecSeparator + `)`)

var qualityFilenamePQ = regexp.MustCompile(`(?i)(?:^|` + qualityBDSpecSeparator + `)(?:pq|smpte[ ._-]?2084)(?:$|` + qualityBDSpecSeparator + `)`)
var qualityFilenameDVCue = regexp.MustCompile(`(?i)(?:^|` + qualityBDSpecSeparator + `)(?:rpu|fel|mel|p8[._-][14]|profile[ ._-]?(?:[57]|8(?:[._-][14])?))(?:$|` + qualityBDSpecSeparator + `)`)

func addMediaQualitySource(attributes map[string]mediaquality.Evidence, name string, values map[naming.Field]string, source string) {
	addMediaQualityTag(attributes, "source", values, naming.Source, source, mediaQualityReleaseSource)
	if values[naming.Resolution] == "" || !qualityBDSource.MatchString(name) {
		return
	}
	current, supplied := attributes["source"]
	if !supplied {
		attributes["source"] = mediaquality.Evidence{Value: "bd", State: mediaquality.StateInferred, Source: source}
		return
	}
	// 具体蓝光版本仍用原档位，其他介质与规格中的 BD 并列时视为冲突。
	switch current.Value {
	case "bluray", "bdrip", "remux", "":
	default:
		attributes["source"] = mediaquality.Evidence{State: mediaquality.StateConflict, Source: source}
	}
}

func mediaQualityReleaseSource(value string) string {
	var medium string
	var remux bool
	for _, part := range strings.Fields(value) {
		if part == "REMUX" {
			remux = true
			continue
		}
		medium = mediaQualityToken(part)
	}
	if remux && (medium == "" || medium == "bluray") {
		return "remux"
	}
	return medium
}

func mediaQualityFilenameRange(value string) string {
	for _, part := range strings.Fields(value) {
		if part == "DV" {
			return "dv"
		}
	}
	if value == "SDR" {
		return "sdr"
	}
	return "hdr"
}

func addMediaQualityFilenameRange(attributes map[string]mediaquality.Evidence, name string, values map[naming.Field]string, source string) {
	addMediaQualityTag(attributes, "dynamicRange", values, naming.DynamicRange, source, mediaQualityFilenameRange)
	if values[naming.Resolution] == "" || (attributes["source"].Value == "" && values[naming.VideoCodec] == "") {
		return
	}
	current, supplied := attributes["dynamicRange"]
	// PQ 表示 HDR 传递函数。仅有 RPU 或 DV Profile 时先留待确认。
	if qualityFilenamePQ.MatchString(name) {
		switch {
		case current.State == mediaquality.StateConflict:
		case current.Value == "sdr" || strings.Contains(values[naming.DynamicRange], "HLG"):
			attributes["dynamicRange"] = mediaquality.Evidence{State: mediaquality.StateConflict, Source: source}
		case !supplied:
			attributes["dynamicRange"] = mediaquality.Evidence{Value: "hdr", State: mediaquality.StateKnown, Source: source}
		}
	} else if !supplied && qualityFilenameDVCue.MatchString(name) {
		attributes["dynamicRange"] = mediaquality.Evidence{State: mediaquality.StateUnknown, Source: source}
	}
}

func inferMediaQualitySDR(attributes map[string]mediaquality.Evidence) {
	source := attributes["source"]
	if _, supplied := attributes["dynamicRange"]; supplied || attributes["resolution"].Value == "" || source.Value == "" {
		return
	}
	attributes["dynamicRange"] = mediaquality.Evidence{Value: "sdr", State: mediaquality.StateInferred, Source: source.Source}
}

func mediaQualityFilenameAudio(values map[naming.Field]string, source string) mediaquality.Evidence {
	for _, field := range []naming.Field{naming.AudioCodec, naming.Channels, naming.AudioEffect} {
		if value, supplied := values[field]; supplied && value == "" {
			return mediaquality.Evidence{State: "conflict", Source: source}
		}
	}
	// 文件名标签只能贡献单项推定分，不能把多个独立标签组合成同一条音轨。
	var hint string
	switch {
	case values[naming.AudioEffect] == "Atmos":
		hint = "atmos"
	case mediaQualityLosslessCodec(mediaQualityAudioCodec(values[naming.AudioCodec], "")):
		hint = "lossless"
	case values[naming.Channels] == "2.0":
		hint = "stereo"
	case values[naming.Channels] == "5.1" || values[naming.Channels] == "6.1" || values[naming.Channels] == "7.1":
		hint = "surround"
	}
	if hint == "" {
		return mediaquality.Evidence{}
	}
	return mediaquality.Evidence{Value: hint, State: "inferred", Source: source}
}

func mediaQualityEmby(id, name string, source emby.Source) mediaQualityCandidateFacts {
	// 用本地文件名作证据，再用版本标签补缺；媒体路径和播放地址不参与评分。
	label := mediaQualityEmbyName(source.Name)
	candidate := mediaQualityFilenameEvidence(id, label, "emby_name")
	filename := source.FileName
	if !strings.ContainsAny(filename, `/\:?#`) && mediaFileType(filename) == "video" {
		local := mediaQualityFilenameEvidence(id, filename, "emby_filename")
		for field, evidence := range candidate.Attributes {
			current, supplied := local.Attributes[field]
			if !supplied || field == "dynamicRange" && current.State == "inferred" && evidence.State != "inferred" {
				local.Attributes[field] = evidence
			}
		}
		candidate = local
		// STRM 的本地字节数可能只是指针文本，缺少可确认的原视频文件名时也不采纳。
		if source.Size > 0 && !mediaQualitySTRMName(filename) {
			candidate.SizeBytes, candidate.SizeSource = source.Size, "emby"
		}
	}
	candidate.DurationSeconds = max(0, source.RunTimeTicks/10_000_000)
	hasSourceName := candidate.Name != ""
	if !hasSourceName {
		candidate.Name = mediaQualityEmbyName(name)
	}
	if candidate.Name == "" {
		candidate.Name = "Emby 媒体源"
	}
	var video []emby.Stream
	for _, stream := range source.MediaStreams {
		switch strings.ToLower(stream.Type) {
		case "video":
			if stream.IsAttachedPic == nil || !*stream.IsAttachedPic {
				video = append(video, stream)
			}
		case "audio":
			candidate.Audio = append(candidate.Audio, mediaQualityEmbyAudio(stream))
		case "subtitle":
			candidate.Subtitles = append(candidate.Subtitles, mediaQualityEmbySubtitle(stream))
		}
	}
	// 媒体源可能只带部分轨道，只有已返回的同类轨道覆盖名称里推定的标签。
	if len(candidate.Audio) > 0 {
		delete(candidate.Attributes, "audio")
	}
	if len(candidate.Subtitles) > 0 {
		delete(candidate.Attributes, "subtitles")
	}
	video = mediaQualityEmbyPrimaryVideo(video)
	if len(video) == 1 && video[0].BitRate != nil && *video[0].BitRate > 0 {
		candidate.VideoBitrateBps, candidate.VideoBitrateSource = *video[0].BitRate, "emby"
	}
	for field, evidence := range mediaQualityEmbyVideo(video) {
		if field == "dynamicRange" && evidence.Value == "hdr" && evidence.State == "inferred" {
			// Emby 的泛称 HDR 也可能是 DV 的基础层，显式 DV 仍是可用的补充证据。
			if fallback := candidate.Attributes[field]; fallback.State == "conflict" || fallback.Value == "dv" && fallback.State == "known" {
				continue
			}
			evidence.State = "known"
		}
		candidate.Attributes[field] = evidence
	}
	inferMediaQualitySDR(candidate.Attributes)
	return prepareMediaQualityCandidate(candidate, hasSourceName)
}

func mediaQualityEmbyName(value string) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") || strings.HasPrefix(strings.ToLower(value), "file:") || strings.HasPrefix(value, "//") || strings.HasPrefix(value, `\\`) {
		return ""
	}
	if !strings.HasPrefix(value, "/") && !strings.Contains(value, `\`) && strings.Count(value, "/") < 2 {
		return value
	}
	return strings.TrimSpace(value[strings.LastIndexAny(value, `/\`)+1:])
}

func mediaQualityEmbyPrimaryVideo(streams []emby.Stream) []emby.Stream {
	var selected []emby.Stream
	for index, stream := range streams {
		if stream.IsDefault == nil || !*stream.IsDefault {
			continue
		}
		if selected != nil {
			return streams
		}
		selected = streams[index : index+1]
	}
	if selected != nil {
		return selected
	}
	return streams
}

func mediaQualityEmbyVideo(streams []emby.Stream) map[string]mediaquality.Evidence {
	facts := make(map[string]mediaquality.Evidence, 4)
	observations := make(map[string]int, 4)
	for _, stream := range streams {
		for field, value := range map[string]string{
			"resolution": mediaQualityEmbyResolution(stream),
			"videoCodec": mediaQualityVideoCodec(stream.Codec),
			"bitDepth":   mediaQualityEmbyBitDepth(stream.BitDepth),
		} {
			if value != "" {
				observations[field]++
				mergeMediaQualityVideoEvidence(facts, field, mediaquality.Evidence{Value: value, State: "known", Source: "emby"})
			}
		}
		if dynamic := mediaQualityEmbyRange(stream); dynamic.State != "" {
			observations["dynamicRange"]++
			mergeMediaQualityVideoEvidence(facts, "dynamicRange", dynamic)
		}
	}
	// 主视频不唯一时，不能把不同视频轨各自的唯一字段拼成一个可比较的规格。
	for field, count := range observations {
		if count != len(streams) {
			facts[field] = mediaquality.Evidence{State: "conflict", Source: "emby"}
		}
	}
	return facts
}

func mergeMediaQualityVideoEvidence(facts map[string]mediaquality.Evidence, field string, value mediaquality.Evidence) {
	current, exists := facts[field]
	if !exists || current.Value == value.Value && current.State == "inferred" && value.State == "known" {
		facts[field] = value
		return
	}
	if current.State == "conflict" || value.State == "conflict" || current.Value != value.Value {
		facts[field] = mediaquality.Evidence{State: "conflict", Source: "emby"}
	}
}

func mediaQualityEmbyResolution(stream emby.Stream) string {
	if stream.Width <= 0 && stream.Height <= 0 {
		return ""
	}
	// 宽度用于识别保留原宽的宽银幕片源，避免按裁边后的实际高度误降档。
	for _, tier := range []struct{ width, height int }{
		{7680, 4320}, {3840, 2160}, {2560, 1440}, {1920, 1080}, {1280, 720}, {0, 576}, {0, 480},
	} {
		if stream.Height < tier.height && (tier.width == 0 || stream.Width < tier.width) {
			continue
		}
		scan := "p"
		if stream.IsInterlaced != nil && *stream.IsInterlaced {
			scan = "i"
		}
		return strconv.Itoa(tier.height) + scan
	}
	return ""
}

func mediaQualityEmbyBitDepth(value *int) string {
	if value == nil || *value <= 0 {
		return ""
	}
	return strconv.Itoa(*value) + "bit"
}

var qualityDolbyVision = regexp.MustCompile(`(?i)\b(?:dv|dovi|dolby[ ._-]*vision)\b`)

func mediaQualityEmbyRange(stream emby.Stream) mediaquality.Evidence {
	var genericHDR, hdr, sdr bool
	for _, value := range []string{stream.VideoRange, stream.VideoRangeType, stream.ExtendedVideoType, stream.ExtendedVideoSubTypeDescription} {
		key := mediaQualityToken(value)
		switch {
		case strings.HasPrefix(key, "dovi") || strings.HasPrefix(key, "dolbyvision") || qualityDolbyVision.MatchString(value):
			return mediaquality.Evidence{Value: "dv", State: "known", Source: "emby"}
		case key == "hdr":
			genericHDR = true
		case key == "hlg" || strings.HasPrefix(key, "hdr10"):
			hdr = true
		case key == "sdr" || key == "standarddynamicrange":
			sdr = true
		}
	}
	if stream.DvProfile != nil && *stream.DvProfile > 0 {
		return mediaquality.Evidence{Value: "dv", State: "known", Source: "emby"}
	}
	switch mediaQualityToken(stream.ColorTransfer) {
	case "aribstdb67", "smpte2084", "pq":
		genericHDR = true
	}
	switch {
	case sdr && (hdr || genericHDR):
		return mediaquality.Evidence{State: "conflict", Source: "emby"}
	case hdr:
		return mediaquality.Evidence{Value: "hdr", State: "known", Source: "emby"}
	case genericHDR:
		return mediaquality.Evidence{Value: "hdr", State: "inferred", Source: "emby"}
	case sdr:
		return mediaquality.Evidence{Value: "sdr", State: "known", Source: "emby"}
	}
	return mediaquality.Evidence{}
}

var qualityAtmos = regexp.MustCompile(`(?i)\batmos\b`)
var qualityNegatedAtmos = regexp.MustCompile(`(?i)\b(?:no|without)\s+atmos\b|非全景声|无(?:杜比)?全景声`)
var qualityStyledSubtitle = regexp.MustCompile(`(?i)特效|\b(?:effects|styled)\b`)
var qualityNegatedStyle = regexp.MustCompile(`(?i)[无無非]特效|\b(?:no|without)\s+effects\b|\bunstyled\b`)

func mediaQualityEmbyAudio(stream emby.Stream) mediaquality.Track {
	labels := stream.Profile + " " + stream.DisplayTitle + " " + stream.Title
	track := mediaquality.Track{
		Codec:    mediaQualityAudioCodec(stream.Codec, stream.Profile),
		Language: mediaQualityEmbyLanguage(stream, false),
		Atmos:    qualityAtmos.MatchString(labels) && !qualityNegatedAtmos.MatchString(labels),
		Source:   "emby",
	}
	if stream.Channels != nil && *stream.Channels > 0 {
		track.Channels = *stream.Channels
	}
	return track
}

func mediaQualityEmbySubtitle(stream emby.Stream) mediaquality.Track {
	codec := mediaQualityToken(stream.Codec)
	switch codec {
	case "subrip":
		codec = "srt"
	case "hdmvpgssubtitle", "pgssub":
		codec = "pgs"
	case "dvdsubtitle", "dvdsub":
		codec = "vobsub"
	case "dvbsubtitle":
		codec = "dvb_subtitle"
	case "movtext":
		codec = "mov_text"
	}
	labels := stream.Title + " " + stream.DisplayTitle
	track := mediaquality.Track{
		Codec: codec, Language: mediaQualityEmbyLanguage(stream, true), Source: "emby",
		Styled: qualityStyledSubtitle.MatchString(labels) && !qualityNegatedStyle.MatchString(labels),
	}
	if stream.IsExternal != nil {
		track.ExternalKnown, track.External = true, *stream.IsExternal
	}
	if stream.IsForced != nil && *stream.IsForced {
		track.Meaning = "forced"
	} else if stream.IsHearingImpaired != nil && *stream.IsHearingImpaired {
		track.Meaning = "sdh"
	}
	return track
}

func mediaQualityEmbyLanguage(stream emby.Stream, subtitle bool) string {
	language := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(stream.Language), "_", "-"))
	if language == "und" || language == "unknown" {
		language = ""
	}
	switch language {
	case "chi", "zho", "zh", "chinese", "":
		if value := mediaQualityChineseLabel(stream.DisplayLanguage, subtitle); value != "" {
			return value
		}
		if value := mediaQualityChineseLabel(stream.Title, subtitle); value != "" {
			return value
		}
		if language != "" {
			return "zh"
		}
	case "cmn", "zho-cmn", "zh-cmn":
		return "cmn"
	case "yue", "zho-yue", "zh-yue":
		return "yue"
	case "zh-hans", "zho-hans", "chi-hans", "zh-cn":
		return "zh-CN"
	case "zh-hant", "zho-hant", "chi-hant", "zh-tw":
		return "zh-TW"
	case "jpn":
		return "ja"
	case "eng":
		return "en"
	}
	return language
}

func mediaQualityChineseLabel(value string, subtitle bool) string {
	value = strings.ToLower(value)
	if subtitle {
		switch {
		case strings.Contains(value, "简体") || strings.Contains(value, "簡體") || strings.Contains(value, "simplified chinese"):
			return "zh-CN"
		case strings.Contains(value, "繁体") || strings.Contains(value, "繁體") || strings.Contains(value, "traditional chinese"):
			return "zh-TW"
		}
		return ""
	}
	switch {
	case strings.Contains(value, "国语") || strings.Contains(value, "國語") || strings.Contains(value, "普通话") || strings.Contains(value, "普通話") || strings.Contains(value, "mandarin"):
		return "cmn"
	case strings.Contains(value, "粤语") || strings.Contains(value, "粵語") || strings.Contains(value, "cantonese"):
		return "yue"
	}
	return ""
}

var qualityTokenReplacer = strings.NewReplacer(" ", "", "-", "", "_", "", ".", "")

func mediaQualityToken(value string) string {
	return qualityTokenReplacer.Replace(strings.ToLower(value))
}

func mediaQualityVideoCodec(value string) string {
	switch codec := mediaQualityToken(value); codec {
	case "avc", "x264", "avc1":
		return "h264"
	case "h265", "x265", "hev1", "hvc1":
		return "hevc"
	case "mpeg2video":
		return "mpeg2"
	default:
		return codec
	}
}

func mediaQualityAudioCodec(value, profile string) string {
	codec := mediaQualityToken(value)
	switch {
	case codec == "dts" && (strings.HasPrefix(mediaQualityToken(profile), "dtshdma") || strings.Contains(strings.ToLower(profile), "master audio")):
		return "dtshdma"
	case codec == "dd":
		return "ac3"
	case codec == "ddp" || codec == "dd+":
		return "eac3"
	case strings.HasPrefix(codec, "pcm"):
		return "pcm"
	}
	return codec
}

func mediaQualityLosslessCodec(codec string) bool {
	switch codec {
	case "truehd", "dtshdma", "flac", "pcm", "alac":
		return true
	}
	return false
}
