package service

import (
	"context"
	"testing"

	"strm115/backend/internal/mediaquality"
)

type retentionPreviewLibrary struct {
	active   string
	versions []EmbyVersion
}

func (l retentionPreviewLibrary) Status(context.Context) (EmbyStatus, error) {
	status := EmbyStatus{Configured: true}
	status.Active = l.active
	return status, nil
}

func (l retentionPreviewLibrary) Versions(context.Context, string, string, EmbyVersionQuery) (EmbyVersionPage, error) {
	return EmbyVersionPage{Versions: l.versions, Total: len(l.versions)}, nil
}

func TestMediaQualityPreviewRetentionUsesConfirmedEmptyLibraryForTemporaryFallback(t *testing.T) {
	policy := mediaquality.DefaultPolicy()
	policy.Retention.Mode = mediaquality.RetentionModeSlots
	season, episode := 1, 1
	input := MediaQualityPreviewInput{
		Policy:     &policy,
		Work:       &MediaQualityWork{Kind: "tv", TMDBID: 283428, Season: &season, Episode: &episode},
		Candidates: []MediaQualityCandidateInput{{ID: "title-only", Name: "The.Ramparts.of.Ice.S01E01.mkv"}},
	}
	svc := MediaQuality{Library: retentionPreviewLibrary{active: "已同步"}}
	preview, err := svc.Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if preview.LibraryStatus != "empty" || preview.FallbackStatus != "selected" || preview.Candidates[0].RetentionStatus != "fallback" {
		t.Fatalf("媒体库确认无版本时应允许一份临时保底：%+v", preview)
	}

	svc.Library = retentionPreviewLibrary{}
	preview, err = svc.Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if preview.LibraryStatus != "incomplete" || preview.FallbackStatus != "unavailable" || preview.Candidates[0].RetentionStatus == "fallback" {
		t.Fatalf("同步未完成不能推定媒体库空缺：%+v", preview)
	}

	input.Candidates[0].Name = "The.Ramparts.of.Ice.S01E01-E02.1080p.WEB-DL.H264.mkv"
	svc.Library = retentionPreviewLibrary{active: "已同步"}
	preview, err = svc.Preview(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if preview.FallbackStatus == "selected" || preview.Candidates[0].RetentionStatus != "pending" {
		t.Fatalf("多集不能按单集保留：%+v", preview)
	}
}
