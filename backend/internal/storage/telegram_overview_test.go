package storage

import (
	"context"
	"strm115/backend/internal/model"
	"testing"
)

func TestTelegramReadOnlyOverview(t *testing.T) {
	ctx := context.Background()
	f, job, _ := animeStatusStoreFixture(t)
	total, enabled, jobs, err := f.store.AnimeAttention(ctx)
	if err != nil || total != 1 || enabled != 1 || len(jobs) != 1 || jobs[0].Title == "" || jobs[0].Episode != 30 || jobs[0].Download != job.DownloadState {
		t.Fatalf("动漫概况 %d %d %+v %v", total, enabled, jobs, err)
	}
	for i := 1; i <= 12; i++ {
		if err := f.store.Subscribe(ctx, "viewer", model.Follow{Kind: "tv", TMDBID: i, Title: "剧集"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.store.db.ExecContext(ctx, `UPDATE follow_checks SET aired=10,owned=7,checked_at=100 WHERE tmdb_id=12`); err != nil {
		t.Fatal(err)
	}
	shows, err := f.store.FollowAttention(ctx)
	if err != nil || len(shows) != 8 || shows[0].Aired-shows[0].Owned != 3 || shows[0].CheckedAt != 100 {
		t.Fatalf("追更排序或统计错误 %+v %v", shows, err)
	}
}
