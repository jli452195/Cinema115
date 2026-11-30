package service

import (
	"context"
	"testing"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/mediaquality"
)

func TestMediaQualityFilenameEvidence(t *testing.T) {
	candidate := mediaQualityFilename("one", "电影.1080p.720p.WEB-DL.TrueHD.Atmos.[简体外挂].mkv", "filename")
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "", "", "")
	assertMediaQualityEvidence(t, candidate, "resolution", "", mediaquality.StateConflict, "filename")
	assertMediaQualityEvidence(t, candidate, "source", "webdl", mediaquality.StateKnown, "filename")
	assertMediaQualityEvidence(t, candidate, "audio", "atmos", mediaquality.StateInferred, "filename")
	assertMediaQualityEvidence(t, candidate, "subtitles", "zh-external", mediaquality.StateInferred, "filename")
	if candidate.Audio != nil || candidate.Subtitles != nil {
		t.Fatal("文件名声明不能充当已读取的独立媒体轨", candidate)
	}
}

func TestMediaQualityPreviewRanksConventionalInferredSDR(t *testing.T) {
	const episode = "The.Ramparts.of.Ice.S01E11.Inversion.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264-VARYG.mkv"
	examples := []struct {
		id, name, slot, state string
	}{
		{"episode", episode, "sdr", mediaquality.StateInferred},
		{"bdrip", "Movie.1080p.BDRip.HEVC.10bit.mkv", "sdr", mediaquality.StateInferred},
		{"uhd", "Movie.2160p.WEB-DL.HEVC.mkv", "", mediaquality.StateInferred},
		{"bare", "Movie.mkv", "", mediaquality.StateUnknown},
		{"no-source", "Movie.1080p.HEVC.mkv", "", mediaquality.StateUnknown},
		{"range-conflict", "Movie.1080p.WEB-DL.HDR10.SDR.mkv", "", mediaquality.StateConflict},
		{"source-conflict", "Movie.1080p.WEB-DL.BluRay.mkv", "", mediaquality.StateUnknown},
		{"hlg", "Movie.1080p.WEB-DL.HLG.mkv", "hdr", mediaquality.StateKnown},
		{"pq", "Movie.1080p.WEB-DL.PQ.mkv", "hdr", mediaquality.StateKnown},
		{"pq-conflict", "Movie.1080p.WEB-DL.PQ.HLG.mkv", "", mediaquality.StateConflict},
		{"rpu", "Movie.1080p.WEB-DL.P8.1.RPU.mkv", "", mediaquality.StateUnknown},
		{"dv", "Movie.1080p.WEB-DL.DoVi.HDR10.mkv", "dv", mediaquality.StateKnown},
	}
	policy := mediaquality.DefaultPolicy()
	policy.Retention = nil
	input := MediaQualityPreviewInput{Policy: &policy}
	for _, example := range examples {
		input.Candidates = append(input.Candidates, MediaQualityCandidateInput{ID: example.id, Name: example.name})
	}
	preview, err := (MediaQuality{}).Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]mediaquality.Result, len(examples))
	for _, candidate := range preview.Candidates {
		byID[candidate.ID] = candidate
	}
	for _, example := range examples {
		result := byID[example.id]
		if result.SlotID != example.slot || result.SlotState != example.state || (result.Status == "ranked") != (example.slot != "") {
			t.Errorf("%s：分槽或证据状态不符：%+v", example.id, result)
		}
	}
	if score := byID["episode"].Score; score != 93 {
		t.Errorf("默认分数 = %d，期望 93", score)
	}
}

func TestMediaQualityFilenameBDRequiresTechnicalContext(t *testing.T) {
	for _, example := range []struct {
		name  string
		value string
		state string
	}{
		{"Movie.1080p.BD.x264.mkv", "bd", mediaquality.StateInferred},
		{"Movie.[BD][1080p].mkv", "bd", mediaquality.StateInferred},
		{"[Group] Show 13 (BD, 720p, AAC) [CRC].mkv", "bd", mediaquality.StateInferred},
		{"Movie.【BD 1920x1080 HEVC】.mkv", "bd", mediaquality.StateInferred},
		{"Movie.1080p.BD.BDRip.mkv", "bdrip", mediaquality.StateKnown},
		{"Movie.1080p.BD.REMUX.mkv", "remux", mediaquality.StateKnown},
		{"Movie.1080p.BD.WEB-DL.mkv", "", mediaquality.StateConflict},
		{"Movie.1080p.BD.BluRay.WEB-DL.mkv", "", mediaquality.StateConflict},
		{"BD.Club.1080p.WEB-DL.mkv", "webdl", mediaquality.StateKnown},
		{"BD.1080p.mkv", "", ""},
		{"Movie.1080p-BD.mkv", "", ""},
		{"Movie.1080p.BD-BOX.mkv", "", ""},
		{"Movie.1080p.BDWeb.mkv", "", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			candidate := mediaQualityFilename("candidate", example.name, "filename")
			if example.state == "" {
				if got, exists := candidate.Attributes["source"]; exists {
					t.Fatalf("缺少可靠片源声明：%+v", got)
				}
				return
			}
			assertMediaQualityEvidence(t, candidate, "source", example.value, example.state, "filename")
		})
	}
}

func TestMediaQualityComparisonKeyRequiresUnambiguousEpisode(t *testing.T) {
	const episode = "The.Ramparts.Of.Ice.S01E01.Lines.and.Walls.1080p.DSNP.WEB-DL.DDP2.0.H.264-ppkhoa.mkv"
	first := mediaQualityFilename("first", episode, "filename")
	other := mediaQualityFilename("other", "The Ramparts-of Ice - s1e1 - Lines and Walls.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264-VARYG.mkv", "filename")
	if first.Kind != "tv" || first.ComparisonKey == "" || first.ComparisonKey != other.ComparisonKey {
		t.Fatalf("同一集的有效名称应得到相同的比较键: %q, %q", first.ComparisonKey, other.ComparisonKey)
	}
	for _, filename := range []string{
		"The.Ramparts.of.Ice.S01E02.1080p.WEB-DL.mkv",
		"The.Ramparts.of.Ice.S02E01.1080p.WEB-DL.mkv",
		"The.Ramparts.of.Ice.2026.S01E01.1080p.WEB-DL.mkv",
	} {
		got := mediaQualityFilename("candidate", filename, "filename")
		if got.Kind != "tv" || got.ComparisonKey == "" || got.ComparisonKey == first.ComparisonKey {
			t.Errorf("不同作品身份或季集不能使用相同比较键: %q, %q", filename, got.ComparisonKey)
		}
	}
	for _, filename := range []string{
		"The.Ramparts.of.Ice.S01E01-E02.1080p.WEB-DL.mkv",
		"The.Ramparts.of.Ice.S01E01.S01E02.1080p.WEB-DL.mkv",
		"电影.1080p.WEB-DL.mkv",
	} {
		if got := mediaQualityFilename("candidate", filename, "filename"); got.ComparisonKey != "" {
			t.Errorf("无明确单集时不可生成比较键: %q, %q", filename, got.ComparisonKey)
		}
	}
}

func TestMediaQualityEmbyUsesVersionAndTrackEvidence(t *testing.T) {
	external := true
	candidate := mediaQualityEmby("source", "电影", emby.Source{
		Name: `D:\library\电影.1080p.BluRay.SDR.mkv`,
		MediaStreams: []emby.Stream{
			{Type: "Video", Width: 3840, Height: 1600, Codec: "h265", VideoRange: "HDR", VideoRangeType: "DOVIWithHDR10"},
			{Type: "Audio", Codec: "truehd", Language: "eng", Title: "Atmos"},
			{Type: "Audio", Codec: "eac3", Language: "chi"},
			{Type: "Subtitle", Codec: "ass", Language: "zh-Hant", IsExternal: &external},
		},
	})
	if candidate.Name != "电影.1080p.BluRay.SDR.mkv" {
		t.Fatal("应显示不包含目录的版本名称", candidate.Name)
	}
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "dv", mediaquality.StateKnown, "emby")
	assertMediaQualityEvidence(t, candidate, "resolution", "2160p", mediaquality.StateKnown, "emby")
	assertMediaQualityEvidence(t, candidate, "videoCodec", "hevc", mediaquality.StateKnown, "emby")
	assertMediaQualityEvidence(t, candidate, "source", "bluray", mediaquality.StateKnown, "emby_name")
	if len(candidate.Audio) != 2 || candidate.Audio[0].Language != "en" || !candidate.Audio[0].Atmos || candidate.Audio[1].Language != "zh" || candidate.Audio[1].Atmos {
		t.Fatal("不同音轨的语言与特性应分别保留", candidate.Audio)
	}
	if len(candidate.Subtitles) != 1 || candidate.Subtitles[0].Language != "zh-TW" || !candidate.Subtitles[0].External || !candidate.Subtitles[0].ExternalKnown || candidate.Subtitles[0].Styled {
		t.Fatal("外挂 ASS 不应仅凭格式认作特效字幕", candidate.Subtitles)
	}
}

func TestMediaQualityEmbyAmbiguousVideoDoesNotMixTracks(t *testing.T) {
	candidate := mediaQualityEmby("source", "电影", emby.Source{
		Name: "电影.2160p.DV.mkv",
		MediaStreams: []emby.Stream{
			{Type: "Video", Width: 3840, Height: 2160, VideoRange: "SDR"},
			{Type: "Video", Width: 1920, Height: 1080, Codec: "av1"},
		},
	})
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "", mediaquality.StateConflict, "emby")
	assertMediaQualityEvidence(t, candidate, "resolution", "", mediaquality.StateConflict, "emby")
	assertMediaQualityEvidence(t, candidate, "videoCodec", "", mediaquality.StateConflict, "emby")
}

func TestMediaQualityEmbyGenericHDRCanUseExplicitDVLabel(t *testing.T) {
	candidate := mediaQualityEmby("source", "电影", emby.Source{
		Name:         "电影.2160p.DV.mkv",
		MediaStreams: []emby.Stream{{Type: "Video", Width: 3840, Height: 2160, VideoRange: "HDR", ColorTransfer: "smpte2084"}},
	})
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "dv", mediaquality.StateKnown, "emby_name")
}

func TestMediaQualityEmbyMeasuredRangeOvertakesInferredSDR(t *testing.T) {
	source := emby.Source{FileName: "Movie.1080p.BDRip.HEVC.10bit.mkv"}
	candidate := mediaQualityEmby("source", "Movie", source)
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "sdr", mediaquality.StateInferred, "emby_filename")
	source.MediaStreams = []emby.Stream{{Type: "Video", Width: 1920, Height: 1080, VideoRangeType: "HDR10"}}
	candidate = mediaQualityEmby("source", "Movie", source)
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "hdr", mediaquality.StateKnown, "emby")
}

func TestMediaQualityEmbyLocalFileNamePrecedesVersionLabel(t *testing.T) {
	candidate := mediaQualityEmby("source", "电影", emby.Source{
		Name: "1080p SDR HEVC", FileName: "电影.2160p.BluRay.REMUX.DV.strm",
	})
	if candidate.Name != "电影.2160p.BluRay.REMUX.DV.strm" {
		t.Fatal("应显示本地媒体源的名称", candidate.Name)
	}
	assertMediaQualityEvidence(t, candidate, "dynamicRange", "dv", mediaquality.StateKnown, "emby_filename")
	assertMediaQualityEvidence(t, candidate, "resolution", "2160p", mediaquality.StateKnown, "emby_filename")
	assertMediaQualityEvidence(t, candidate, "source", "remux", mediaquality.StateKnown, "emby_filename")
	assertMediaQualityEvidence(t, candidate, "videoCodec", "hevc", mediaquality.StateKnown, "emby_name")
}

func TestMediaQualityEmbyUsesOnlyOriginalFileSizeAndMainVideoBitrate(t *testing.T) {
	const originalSize = 1234567890
	mainBitrate, otherBitrate, audioBitrate := int64(6_000_000), int64(9_000_000), int64(192_000)
	yes := true
	source := emby.Source{
		Name: "作品 1080p", FileName: "作品.S01E01.1080p.mkv", Size: originalSize,
		RunTimeTicks: 15340000000,
		MediaStreams: []emby.Stream{
			{Type: "video", IsAttachedPic: &yes, IsDefault: &yes, BitRate: &otherBitrate},
			{Type: "video", IsDefault: &yes, BitRate: &mainBitrate},
			{Type: "video", BitRate: &otherBitrate},
			{Type: "audio", BitRate: &audioBitrate},
		},
	}
	candidate := mediaQualityEmby("source", "作品", source)
	if candidate.SizeBytes != originalSize || candidate.SizeSource != "emby" || candidate.DurationSeconds != 1534 ||
		candidate.VideoBitrateBps != mainBitrate || candidate.VideoBitrateSource != "emby" {
		t.Fatalf("应使用原视频大小、同源片长和主视频流码率: %+v", candidate)
	}
	source.FileName = "作品.S01E01.1080p.STRM"
	strm := mediaQualityEmby("source", "作品", source)
	if strm.SizeBytes != 0 || strm.SizeSource != "" || strm.VideoBitrateBps != mainBitrate {
		t.Fatalf("STRM 文本大小不可计分，流码率仍可用: %+v", strm)
	}
	source.FileName = ""
	source.MediaStreams[1].IsDefault = nil
	unknown := mediaQualityEmby("source", "作品", source)
	if unknown.SizeBytes != 0 || unknown.SizeSource != "" || unknown.VideoBitrateBps != 0 || unknown.VideoBitrateSource != "" {
		t.Fatalf("原文件和主视频轨均未确认时应保持未知: %+v", unknown)
	}
}

func assertMediaQualityEvidence(t *testing.T, candidate mediaQualityCandidateFacts, field, value, state, source string) {
	t.Helper()
	expected := mediaquality.Evidence{Value: value, State: state, Source: source}
	if actual := candidate.Attributes[field]; actual != expected {
		t.Fatalf("%s = %+v, want %+v", field, actual, expected)
	}
}
