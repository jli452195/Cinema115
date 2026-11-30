package service

import (
	"context"
	"errors"
	"testing"

	"strm115/backend/internal/mediaquality"
)

func TestMediaQualityPreviewWeightsED2KAndShareFileSizes(t *testing.T) {
	const ed2k = "ed2k://|file|The.Ramparts.Of.Ice.S01E01.1080p.DSNP.WEB-DL.DDP2.0.H.264.mkv|1288490188|0123456789abcdef0123456789abcdef|/"
	const shareName = "The.Ramparts.of.Ice.S01E01.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264.mkv"
	policy := mediaquality.DefaultPolicy()
	policy.Retention = nil
	input := MediaQualityPreviewInput{Policy: &policy, Candidates: []MediaQualityCandidateInput{
		{ID: "ed2k", Name: ed2k},
		{ID: "share", Name: shareName, SizeBytes: "966367642", SizeSource: "share115"},
	}}
	preview, err := (MediaQuality{}).Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	ed2kResult, shareResult := preview.Candidates[0], preview.Candidates[1]
	if ed2kResult.Name == ed2k || ed2kResult.SizeBytes != 1288490188 || ed2kResult.SizeSource != "ed2k" ||
		shareResult.SizeBytes != 966367642 || shareResult.SizeSource != "share115" {
		t.Fatalf("没有采用原视频大小：%+v", preview.Candidates)
	}
	sdr := preview.Slots[2]
	if sdr.ID != "sdr" || sdr.Metric != "fileSize" || len(sdr.CandidateIDs) != 1 || sdr.CandidateIDs[0] != "ed2k" || ed2kResult.Score <= shareResult.Score {
		t.Fatalf("同集候选没有按大小计入总分：%+v %+v", sdr, preview.Candidates)
	}

	input.ComparisonKind = "tv"
	input.Candidates[1].Name = "冰之城墙 (2026) - S01E01 - 1080p.Netflix.WEB-DL.H264.AAC2.0.mkv"
	preview, err = (MediaQuality{}).Preview(context.Background(), input)
	if err != nil || preview.Slots[2].Metric != "fileSize" {
		t.Fatalf("同集确认应允许多语言版本名：%+v, %v", preview.Slots, err)
	}

	input.Candidates[1].Name = "The.Ramparts.of.Ice.S01E02.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264.mkv"
	preview, err = (MediaQuality{}).Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if sdr := preview.Slots[2]; sdr.Metric != "" || sdr.MetricStatus != "incomparable" {
		t.Fatalf("不同集不能直接比较文件大小：%+v", sdr)
	}
}

func TestMediaQualityPreviewRejectsInvalidOriginalFileClaims(t *testing.T) {
	for _, input := range []MediaQualityCandidateInput{
		{ID: "bad", Name: "ed2k://|file|Movie.mkv|0|0123456789abcdef0123456789abcdef|/"},
		{ID: "bad", Name: "Movie.strm", SizeBytes: "1048576"},
		{ID: "bad", Name: "Movie.mkv", SizeBytes: "9223372036854775808"},
		{ID: "bad", Name: "Movie.mkv", SizeSource: "share115"},
	} {
		if _, err := mediaQualityPreviewCandidate(input); !errors.Is(err, ErrMediaQualityInput) {
			t.Errorf("无效候选应返回输入错误：%+v, %v", input, err)
		}
	}
}

func TestMediaQualityPreviewConfirmsLocalizedEpisodeBeforeComparingSizes(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef"
	policy := mediaquality.DefaultPolicy()
	policy.Retention = nil
	input := MediaQualityPreviewInput{Policy: &policy, Candidates: []MediaQualityCandidateInput{
		{ID: "dsnp", Name: "ed2k://|file|The.Ramparts.Of.Ice.S01E01.Lines.and.Walls.1080p.DSNP.WEB-DL.DDP2.0.H.264-ppkhoa.mkv|891541258|" + hash + "|/"},
		{ID: "nf", Name: "ed2k://|file|The.Ramparts.of.Ice.S01E01.Lines.and.Walls.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264-VARYG.mkv|954759905|" + hash + "|/"},
		{ID: "ubweb", Name: "ed2k://|file|[冰之城墙].Koori.no.Jouheki.2026.S01E01.1080p.NF.WEB-DL.H264.AAC-UBWEB.mkv|929206108|" + hash + "|/"},
	}}
	service := MediaQuality{}
	preview, err := service.Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if sdr := preview.Slots[2]; sdr.MetricReason != "scope" || sdr.ScopeSuggestion != "tv" || sdr.Metric != "" {
		t.Fatalf("未确认的多语言文件名应提示同一集确认：%+v", sdr)
	}

	input.ComparisonKind = "tv"
	preview, err = service.Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if sdr := preview.Slots[2]; sdr.Metric != mediaquality.GroupFileSize || !sdr.MetricTieBreak || len(sdr.CandidateIDs) != 1 || sdr.CandidateIDs[0] != "nf" {
		t.Fatalf("确认同一集后应优先推荐同分且大小更大的 NF 版本：%+v", sdr)
	}
	for _, candidate := range preview.Candidates {
		contribution := candidate.Breakdown[len(candidate.Breakdown)-1]
		if contribution.GroupID != mediaquality.GroupFileSize || contribution.ItemID != "standard" || contribution.Score != 0 {
			t.Errorf("三份文件都应落在标准大小档：%s %+v", candidate.ID, contribution)
		}
	}
}
