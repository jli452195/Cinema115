package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"strm115/backend/internal/model"
)

const fillDancingID = 312020

func dancingShareFixture(t *testing.T, dirs []string, video string) (*EpisodeFillService, EpisodeFillInput, func() int) {
	t.Helper()
	s, library, hits, _ := fillShareFixture(t, 13, func(w http.ResponseWriter, r *http.Request) {
		level, err := strconv.Atoi(r.URL.Query().Get("cid"))
		if err != nil || level < 0 || level > len(dirs) {
			t.Error("请求了无关目录")
			w.WriteHeader(400)
			return
		}
		if level < len(dirs) {
			fmt.Fprintf(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"count":1,"list":[{"cid":"%d","n":%q}]}}`, level+1, dirs[level])
			return
		}
		var files []string
		for n := 1; n <= 13; n++ {
			name := strings.Replace(video, "S01E13", fmt.Sprintf("S01E%02d", n), 1)
			files = append(files, fmt.Sprintf(`{"fid":"%d","n":%q,"s":"700000000","sha":"%040x"}`, 100+n, name, n))
		}
		fmt.Fprintf(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"count":13,"list":[%s]}}`, strings.Join(files, ","))
	})
	detail := s.matcher.Metadata.(*resourceMetadataFake).detail
	detail.ID, detail.Title, detail.OriginalTitle, detail.Date = fillDancingID, "世界在起舞", "World Is Dancing", "2026-07-01"
	library.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 12}}
	in := fillShareInputs("")
	c := &in.ShareCandidates[0]
	c.Title, c.Specs, c.Size, c.PostedAt = detail.Title, []string{"1080p"}, "8.7 GB", "2026-09-23T00:00:00Z"
	return s, in, func() int { return int(hits.Load()) }
}

func TestEpisodeFillShareTitleOnlyDancing(t *testing.T) {
	const dir = "世界在起舞 (2026) {tmdbid-312020}"
	const video = "World Is Dancing.2026.S01E13.1080P.WEB-DL.H.264.AAC.{tmdbid-312020}.mkv"
	for _, tc := range []struct {
		name                 string
		dirs                 []string
		video                string
		selected, unverified bool
	}{
		{"双层同名目录", []string{dir, dir}, video, true, false},
		{"三层套壳", []string{"套壳", dir, "Season 1"}, video, true, false},
		{"四层超出限制", []string{"套壳", dir, "Season 1", "子目录"}, video, false, false},
		{"目录年份冲突", []string{"世界在起舞 (2018)"}, "World Is Dancing.2026.S01E13.mkv", false, false},
		{"外层作品冲突", []string{"世界在起舞 {tmdbid-999999}", dir}, video, false, false},
		{"文件年份冲突", nil, "World Is Dancing.2018.S01E13.mkv", false, false},
		{"下划线分隔年份冲突", nil, "World_Is_Dancing_2018_S01E13.mkv", false, false},
		{"文件作品冲突", nil, "World Is Dancing.2026.S01E13.{tmdbid-999999}.mkv", false, false},
		{"仅片名", []string{"世界在起舞"}, "World Is Dancing.S01E13.1080P.mkv", true, true},
		{"仅文件年份", nil, "World Is Dancing.2026.S01E13.mkv", true, false},
		{"正确ID优先于年份", []string{"世界在起舞 (2018)"}, "World Is Dancing.S01E13.{tmdb-312020}.mkv", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, in, hits := dancingShareFixture(t, tc.dirs, tc.video)
			ctx := context.Background()
			p, err := s.Plan(ctx, fillDancingID, in)
			if err != nil || hits() != 0 || len(p.Episodes) != 0 || len(p.ProbeCandidates) != 1 || !strings.Contains(p.ProbeCandidates[0].Reason, "片名一致但未标年份") || len(p.Uncovered) != 1 || p.Uncovered[0].Episode != 13 {
				t.Fatal(p, err)
			}
			p, err = s.Probe(ctx, fillDancingID, EpisodeFillProbeInput{EpisodeFillInput: in, MaxRequests: 99})
			used := min(len(tc.dirs)+1, 4)
			if err != nil || p.Summary.ProbeRequestsUsed != used || hits() != used || (len(p.Episodes) == 1) != tc.selected {
				t.Fatal(p, hits(), err)
			}
			cached, err := s.Plan(ctx, fillDancingID, in)
			if err != nil || hits() != used || len(cached.Episodes) != len(p.Episodes) {
				t.Fatal(cached, hits(), err)
			}
			if !tc.selected {
				if len(p.Uncovered) != 1 || p.Uncovered[0].Episode != 13 {
					t.Fatal(p)
				}
				return
			}
			for _, plan := range []EpisodeFillPlan{p, cached} {
				pick := plan.Episodes[0]
				if pick.Evidence != "snapshot" || pick.Season != 1 || pick.Episode != 13 || pick.FileName != tc.video || strings.Contains(pick.Reason, "仅片名一致，未标年份或 TMDB") != tc.unverified {
					t.Fatal(pick)
				}
			}
		})
	}
}

func TestEpisodeFillShareTitleOnlyPriority(t *testing.T) {
	s, in, hits := dancingShareFixture(t, nil, "World Is Dancing.S01E13.mkv")
	for n, title := range []string{"世界在起舞 (2026)", "世界在起舞 {tmdbid-312020}"} {
		candidate := in.ShareCandidates[0]
		candidate.Title = title
		candidate.ShareURL = fmt.Sprintf("https://115cdn.com/s/strong%d?password=abcd", n)
		candidate.ID = candidate.ShareURL
		in.ShareCandidates = append(in.ShareCandidates, candidate)
	}
	p, err := s.Plan(context.Background(), fillDancingID, in)
	if err != nil || hits() != 0 || len(p.ProbeCandidates) != 3 || p.ProbeCandidates[2].Title != "世界在起舞" {
		t.Fatal(p, err)
	}
}

func TestEpisodeFillShareTitleOnlyGuards(t *testing.T) {
	s, in, hits := dancingShareFixture(t, nil, "World Is Dancing.S01E13.{tmdbid-999999}.mkv")
	ctx := context.Background()
	for _, title := range []string{"世界在起舞 (2018)", "世界在起舞 {tmdbid-999999}", "世界在起舞 S01E01-E12", "世界在起舞 S02", "[电影] 世界在起舞", "世界在起舞续集"} {
		in.ShareCandidates[0].Title = title
		p, err := s.Plan(ctx, fillDancingID, in)
		if err != nil || len(p.Episodes) != 0 || len(p.ProbeCandidates) != 0 || p.Summary.IgnoredCandidateCount != 1 {
			t.Fatal(title, p, err)
		}
	}
	for _, title := range []string{"世界在起舞 S01E13", "world.is.dancing", "世界在起舞 S01E01-E13"} {
		in.ShareCandidates[0].Title = title
		p, err := s.Plan(ctx, fillDancingID, in)
		if err != nil || len(p.Episodes) != 0 || len(p.ProbeCandidates) != 1 || hits() != 0 {
			t.Fatal(title, p, err)
		}
	}
	in.ShareCandidates[0].Title = "世界在起舞 (2026) {tmdbid-312020} S01E13"
	p, err := s.Plan(ctx, fillDancingID, in)
	if err != nil || len(p.Episodes) != 1 || p.Episodes[0].Evidence != "declared" || hits() != 0 {
		t.Fatal(p, err)
	}
	job, err := s.Apply(ctx, fillDancingID, fillShareRequest(s, p, false))
	if err != nil {
		t.Fatal(err)
	}
	job = runFillWorker(t, s, job.ID)
	if hits() != 1 || job.Status != "failed" || job.WrittenCount != 0 {
		t.Fatal(job)
	}
}
