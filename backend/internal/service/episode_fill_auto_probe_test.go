package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestEpisodeFillAutoProbeCovered(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 3, func(w http.ResponseWriter, _ *http.Request) { fillSnap(w, 1, 2, 3) })
	s.shares.logs = &GenerationLogs{}
	in := fillShareInputs("S01E01", "S01E02", "S01E03", "全集")
	in.AutoProbe = true
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 0 || p.Summary.ProbeRequestsUsed != 0 || len(p.Episodes) != 3 || p.ProbeCandidates == nil || len(p.ProbeCandidates) != 0 || p.ProbeNotice != "" || fillLogText(t, s.shares.logs, "") != "" {
		t.Fatal(p.Summary, p.ProbeNotice)
	}
}

func TestEpisodeFillAutoProbeDancing(t *testing.T) {
	t.Parallel()
	const dir = "世界在起舞 (2026) {tmdbid-312020}"
	s, in, hits := dancingShareFixture(t, []string{dir, dir}, "World Is Dancing.2026.S01E13.1080P.WEB-DL.H.264.AAC.{tmdbid-312020}.mkv")
	s.matcher.Library.(*resourceLibraryFake).match.Items[0].EndEpisode = 9
	in.ShareCandidates = append(in.ShareCandidates, EpisodeFillShareCandidate{Title: "世界在起舞 {tmdb-312020} S01E10", ShareURL: "https://115cdn.com/s/single?password=abcd"})
	ctx := context.Background()
	p, err := s.Plan(ctx, fillDancingID, in)
	if err != nil || hits() != 0 || len(p.Episodes) != 1 || len(p.Uncovered) != 3 || len(p.ProbeCandidates) != 1 {
		t.Fatal(err, p.Summary, hits())
	}
	in.AutoProbe = true
	for _, want := range []int{3, 0} {
		p, err = s.Plan(ctx, fillDancingID, in)
		if err != nil || hits() != 3 || p.Summary.ProbeRequestsUsed != want || p.Summary.SourceShareCount != 1 || len(p.Episodes) != 4 || len(p.Uncovered) != 0 || p.ProbeCandidates == nil || len(p.ProbeCandidates) != 0 || p.ProbeNotice != "" {
			t.Fatal(err, p.Summary, p.ProbeNotice, hits())
		}
		for i, v := range p.Episodes {
			if v.Episode != 10+i || v.Evidence != "snapshot" {
				t.Fatal(v.Episode, v.Evidence)
			}
		}
	}
}

func TestEpisodeFillAutoProbeConsolidatesTopCollection(t *testing.T) {
	var labels []string
	var numbers []int
	for n := 1; n <= 36; n++ {
		labels = append(labels, fmt.Sprintf("S01E%02d", n))
		numbers = append(numbers, n)
	}
	s, _, hits, _ := fillShareFixture(t, 36, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("share_code") != "code37" {
			t.Error("未优先检查最高分合集")
		}
		fillSnap(w, numbers...)
	})
	in := fillShareInputs(append(labels, "", "第1季 已完结 4K HDR10 AAC 194.59 GB")...)
	in.AutoProbe = true
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || p.Summary.SourceShareCount != 1 || len(p.Episodes) != 36 || p.ProbeCandidates == nil || len(p.ProbeCandidates) != 0 || p.ProbeRecommendation != "" {
		t.Fatal(p.Summary, p.ProbeRecommendation, hits.Load())
	}
}

func TestEpisodeFillAutoProbeBudgetAndResume(t *testing.T) {
	t.Parallel()
	s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, _ *http.Request) { fillSnap(w, 2) })
	in := fillShareInputs("", "", "", "", "")
	in.AutoProbe = true
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 3 || p.Summary.ProbeRequestsUsed != 3 || p.Summary.ProbePendingCount != 2 || len(p.ProbeCandidates) != 2 || p.ProbeNotice == "" {
		t.Fatal(p.Summary, hits.Load())
	}
	for i, post := range p.ProbeCandidates {
		if post.ID != in.ShareCandidates[i+3].ID {
			t.Fatal("已查完的分享仍在候选中")
		}
	}
	// 复用含 autoProbe 的请求体时，手动操作只检查用户指定的一条。
	p, err := s.Probe(context.Background(), 72505, EpisodeFillProbeInput{EpisodeFillInput: in, ProbeIDs: []string{p.ProbeCandidates[1].ID}})
	if err != nil || hits.Load() != 4 || p.Summary.ProbeRequestsUsed != 1 || len(p.ProbeCandidates) != 1 || p.ProbeCandidates[0].ID != in.ShareCandidates[3].ID {
		t.Fatal(err, p.Summary, hits.Load())
	}
	p = fillSharePlan(t, s, in, true)
	if hits.Load() != 5 || p.Summary.ProbeRequestsUsed != 1 || p.ProbeCandidates == nil || len(p.ProbeCandidates) != 0 {
		t.Fatal(p.Summary, hits.Load())
	}
}

func TestEpisodeFillAutoProbeOnlyOneCollection(t *testing.T) {
	t.Parallel()
	s, _, hits, _ := fillShareFixture(t, 4, func(w http.ResponseWriter, _ *http.Request) { fillSnap(w, 5) })
	in := fillShareInputs("S01E01", "S01E02", "S01E03", "S01E04", "全集", "全集", "全集")
	in.AutoProbe = true
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || len(p.ProbeCandidates) != 2 || p.ProbeRecommendation == "" {
		t.Fatal(p.Summary, hits.Load())
	}
	// 手动继续检查仍可使用三条链接的预算，不能再次套用自动合并的一条限制。
	p = fillSharePlan(t, s, in, true)
	if hits.Load() != 3 || p.Summary.ProbeRequestsUsed != 2 || len(p.ProbeCandidates) != 0 || p.ProbeRecommendation != "" {
		t.Fatal(p.Summary, hits.Load())
	}
}

func TestEpisodeFillAutoProbeStopsOnLastGap(t *testing.T) {
	s, _, hits, _ := fillShareFixture(t, 5, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"state":true,"data":{"count":2,"list":[{"fid":"105","n":"Show.S01E05.mkv","s":"2097152"}]}}`)
	})
	in := fillShareInputs("S01E01", "S01E02", "S01E03", "S01E04", "全集", "全集")
	in.AutoProbe = true
	p := fillSharePlan(t, s, in, false)
	if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || len(p.Uncovered) != 0 || p.Summary.SourceShareCount != 5 || p.ProbeRecommendation == "" || len(p.ProbeCandidates) != 2 {
		t.Fatal(p.Summary, hits.Load())
	}
}

func TestEpisodeFillAutoProbePageBounds(t *testing.T) {
	for _, tc := range []struct{ singles, requests int }{{0, 6}, {4, 4}} {
		t.Run(fmt.Sprint(tc.requests), func(t *testing.T) {
			t.Parallel()
			s, _, hits, _ := fillShareFixture(t, 4, func(w http.ResponseWriter, r *http.Request) {
				offset := r.URL.Query().Get("offset")
				fmt.Fprintf(w, `{"state":true,"data":{"count":8,"list":[{"fid":"10%s","n":"Show.S01E10.mkv","s":"2097152"}]}}`, offset)
			})
			labels := []string{"S01E01", "S01E02", "S01E03", "S01E04"}
			in := fillShareInputs(append(labels[:tc.singles], "全集", "全集")...)
			in.AutoProbe = true
			p := fillSharePlan(t, s, in, false)
			if int(hits.Load()) != tc.requests || p.Summary.ProbeRequestsUsed != tc.requests || len(p.ProbeCandidates) != 2 {
				t.Fatal(p.Summary, hits.Load())
			}
		})
	}
}

func TestEpisodeFillAutoProbeSkipsUnavailableShares(t *testing.T) {
	for _, tc := range []struct{ message, reason string }{
		{"分享已取消", "已失效"},
		{"分享正在审核中", "审核中"},
		{"正在生成文件快照", "正在生成快照"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			t.Parallel()
			s, _, hits, _ := fillShareFixture(t, 3, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Query().Get("share_code") {
				case "code0":
					fmt.Fprintf(w, `{"state":false,"error":%q}`, tc.message)
				case "code1":
					fillSnap(w, 1, 2, 3)
				default:
					t.Error("已补齐全部缺集后仍在检查其他分享")
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			s.shares.logs = &GenerationLogs{}
			detail := s.matcher.Metadata.(*resourceMetadataFake).detail
			detail.ID, detail.Title = 284581, "最强废渣皇子暗中活跃于帝位之争"
			in := fillShareInputs("全集", "全集", "全集")
			in.AutoProbe = true
			for i := range in.ShareCandidates {
				in.ShareCandidates[i].Title = detail.Title + " {tmdb-284581} 全集"
			}
			in.ShareCandidates[1].Size = "15.99 GB"
			p, err := s.Plan(context.Background(), detail.ID, in)
			if err != nil || hits.Load() != 2 || p.Summary.ProbeRequestsUsed != 2 || len(p.Episodes) != 3 || len(p.Uncovered) != 0 || p.ProbeCandidates == nil || len(p.ProbeCandidates) != 0 {
				t.Fatal(err, hits.Load(), p.Summary, p.ProbeNotice)
			}
			for _, item := range p.Episodes {
				if item.ShareURL != in.ShareCandidates[1].ShareURL || item.Evidence != "snapshot" {
					t.Fatal("未使用第二条合集的实际文件")
				}
			}
			logs := fillLogText(t, s.shares.logs, p.PlanID)
			if !strings.Contains(p.ProbeNotice, "已跳过 1 条"+tc.reason) || strings.Contains(p.ProbeNotice, "停止") || !strings.Contains(logs, "INFO") || !strings.Contains(logs, p.ProbeNotice) {
				t.Fatal(p.ProbeNotice, logs)
			}
		})
	}
}

func TestEpisodeFillAutoProbeStopAndLog(t *testing.T) {
	for _, status := range []int{405, 429} {
		s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		})
		s.shares.logs = &GenerationLogs{}
		in := fillShareInputs("全集", "全集")
		in.AutoProbe = true
		p := fillSharePlan(t, s, in, false)
		lines := fillLogText(t, s.shares.logs, p.PlanID)
		if hits.Load() != 1 || p.Summary.ProbeRequestsUsed != 1 || !strings.Contains(lines, "WARNING") || !strings.Contains(lines, p.ProbeNotice) {
			t.Fatal(status, p.Summary, lines)
		}
		if !strings.Contains(p.ProbeNotice, "限流") || len(p.ProbeCandidates) != 2 {
			t.Fatal(status, p.Summary, p.ProbeNotice)
		}
		cooling := fillSharePlan(t, s, in, false)
		if hits.Load() != 1 || cooling.Summary.ProbeRequestsUsed != 0 || !strings.Contains(cooling.ProbeNotice, "冷却") {
			t.Fatal("冷却期间不应请求下一条分享", hits.Load(), cooling.ProbeNotice)
		}
	}
}
