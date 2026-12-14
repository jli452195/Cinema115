package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

func fillLogText(t *testing.T, logs *GenerationLogs, id string) string {
	t.Helper()
	var lines []string
	for _, entry := range logs.Snapshot("ALL") {
		if entry.Source != fillLogSource || entry.Module != "STRM" || id != "" && entry.TaskID != id {
			t.Fatalf("补集日志归属错误 %+v", entry)
		}
		for _, secret := range []string{"UID=", "SEID=", "password=", "q9Wz", "abcd", "https://", "cookie="} {
			if strings.Contains(entry.Message, secret) {
				t.Fatal("日志含凭据或链接")
			}
		}
		lines = append(lines, entry.Level+" "+entry.Message)
	}
	return strings.Join(lines, "\n")
}

func TestEpisodeFillHistoryAndLogs(t *testing.T) {
	for _, mode := range []string{"direct", "reshare", "mixed", "cleanup", "lost", "direct-failure"} {
		t.Run(mode, func(t *testing.T) {
			s, lib, f := fillPublishSetup(t, 2)
			s.shares.logs = &GenerationLogs{}
			tasks := s.shares.shares
			tasks.Store = s.store
			direct := strings.HasPrefix(mode, "direct")
			tasks.Settings.value.ReshareEnabled = !direct
			if mode == "mixed" {
				f.own = "code1"
			}
			f.fault = mode
			f.sources["code0"] = []p115.ShareFile{fillVideo(1, 1), fillVideo(1, 2)}
			in := fillShareInputs("全集")
			if mode == "mixed" {
				in = fillShareInputs("S01E01", "S01E02")
				f.sources["code1"] = []p115.ShareFile{fillVideo(1, 2)}
			}
			if mode == "direct-failure" {
				in = fillShareInputs("S01E01")
				f.sources["code0"] = []p115.ShareFile{fillVideo(1, 2)}
			}
			ctx := context.Background()
			if due, err := s.store.NextEpisodeFill(ctx); err != nil || !due.IsZero() {
				t.Fatal(due, err)
			}
			p := fillSharePlan(t, s, in, mode != "mixed" && mode != "direct-failure")
			if lines := fillLogText(t, s.shares.logs, ""); lines != "" {
				t.Fatal(lines)
			}
			req := fillShareRequest(s, p, false)
			job, err := s.Apply(ctx, 72505, req)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-s.wake:
			default:
				t.Fatal("未唤醒补集工作器")
			}
			if due, err := s.store.NextEpisodeFill(ctx); err != nil || due.IsZero() || due.After(time.Now()) {
				t.Fatal(due, err)
			}
			j := runFillWorker(t, s, job.ID)
			expected := 1
			if mode == "mixed" {
				expected = 2
			}
			rows, err := s.store.ListShareTasks(ctx, "", "", "", 10, 0)
			if err != nil || len(rows) != expected {
				t.Fatal(j.Status, len(rows), err)
			}
			failed := mode == "direct-failure" || mode == "lost"
			for _, row := range rows {
				if row.Source != fillLogSource || !strings.HasPrefix(row.ID, j.ID+"_0") || row.OutputDir != "/strm/tv" || row.CreatedAt.IsZero() || row.UpdatedAt.Before(row.CreatedAt) || row.CanRetry || tasks.RetryReason(row) == "" {
					t.Fatal(row)
				}
				var req map[string]any
				if json.Unmarshal(row.Request, &req) != nil || req["retrySafe"] != false || req["input"] != nil {
					t.Fatal("补集历史必须禁用重试")
				}
				if strings.Contains(row.ShareURL+row.SourceURL+string(row.Request), "password=") || strings.Contains(string(row.Request), "UID=") {
					t.Fatal("数据库记录泄露凭据")
				}
				tasks.RestoreFillHistoryLink(&row)
				want := "reshare"
				if direct || strings.Contains(row.ID, "_own_") {
					want = "direct"
				}
				if row.Mode != want {
					t.Fatal(row.Mode, want)
				}
				if want == "direct" && (!strings.HasSuffix(row.ShareURL, "?password=abcd") || row.SourceURL != row.ShareURL) {
					t.Fatal("直出链接未还原")
				}
				if want == "reshare" && !failed && !strings.HasSuffix(row.ShareURL, "/owncode?password=q9Wz") {
					t.Fatal("聚合分享链接未还原")
				}
				if failed && (row.Status != "failed" || row.Error == "" || row.Written != 0) || !failed && (row.Status != "success" || row.Written != row.Total || row.Total == 0) {
					t.Fatal(row.Status, row.Error, row.Total, row.Written)
				}
				results, err := tasks.RetryTasks(ctx, []string{row.ID})
				if err != nil || len(results) != 1 || results[0].Accepted || results[0].Reason == "" {
					t.Fatal(results, err)
				}
			}
			if !failed {
				lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 2}}
				j = runFillWorker(t, s, j.ID)
				if j.Status != "in_library" {
					t.Fatal(j)
				}
				if due, err := s.store.NextEpisodeFill(ctx); err != nil || !due.IsZero() {
					t.Fatal(due, err)
				}
			}
			lines := fillLogText(t, s.shares.logs, j.ID)
			if strings.Count(lines, "已受理 TMDB 72505") != 1 || !strings.Contains(lines, fmt.Sprintf("共 %d 集、1 个分片", j.Total)) {
				t.Fatal(lines)
			}
			if !failed && strings.Count(lines, "Emby 已确认") != 1 || mode == "direct-failure" && !strings.Contains(lines, "ERROR") || mode == "lost" && !strings.Contains(lines, "WARNING") {
				t.Fatal(lines)
			}
			if mode == "reshare" {
				for _, want := range []string{"来源核验完成", "临时目录", "精准接收完成", "已创建汇总分享", "长期有效", "STRM 已写入", "已复核并回收"} {
					if !strings.Contains(lines, want) {
						t.Fatal(want, lines)
					}
				}
			}
			if mode == "cleanup" && !strings.Contains(lines, "WARNING 临时目录回收") {
				t.Fatal(lines)
			}
			if _, err = s.Apply(ctx, 72505, req); err != nil {
				t.Fatal(err)
			}
			runFillWorker(t, s, j.ID)
			if after := fillLogText(t, s.shares.logs, j.ID); after != lines {
				t.Fatal("重复对账产生多余日志", after)
			}
			if n, err := s.store.ClearShareTasks(ctx, nil); err != nil || int(n) != expected {
				t.Fatal(n, err)
			}
			if mode == "lost" {
				lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1, EndEpisode: 2}}
			}
			runFillWorker(t, s, j.ID)
			if rows, err = s.store.ListShareTasks(ctx, "", "", "", 10, 0); err != nil || len(rows) != 0 {
				t.Fatal("已清理记录被重新插入", err)
			}
		})
	}
}

func TestEpisodeFillProbeLogOnlyForRequestsOrErrors(t *testing.T) {
	for _, status := range []int{200, 429} {
		s, _, hits, _ := fillShareFixture(t, 1, func(w http.ResponseWriter, r *http.Request) {
			if status != 200 {
				w.WriteHeader(status)
				return
			}
			fillSnap(w, 1)
		})
		s.shares.logs = &GenerationLogs{}
		in := fillShareInputs("全集")
		fillSharePlan(t, s, in, false)
		if lines := fillLogText(t, s.shares.logs, ""); lines != "" {
			t.Fatal(lines)
		}
		p := fillSharePlan(t, s, in, true)
		lines := fillLogText(t, s.shares.logs, p.PlanID)
		if hits.Load() != 1 || strings.Count(lines, "检查分享时请求 115 共 1 次") != 1 || status == 429 && !strings.Contains(lines, "WARNING") {
			t.Fatal(lines)
		}
		if status == 200 {
			fillSharePlan(t, s, in, true)
			if lines != fillLogText(t, s.shares.logs, p.PlanID) {
				t.Fatal("缓存命中不应产生检查日志")
			}
		}
	}
}

func TestEpisodeFillDeliveryLogsOnlyOnChange(t *testing.T) {
	s, _, _ := fillFixture(t, 1)
	for _, delivery := range []string{fillShare, fillTransfer, fillDirect, fillCloud} {
		s.shares.logs = &GenerationLogs{}
		job := model.EpisodeFillJob{ID: "efj_delivery", Delivery: delivery, Status: "partial", Total: 2, WrittenCount: 1, FailedCount: 1, Batches: []model.EpisodeFillBatch{{Status: "completed", Total: 2, Written: 1}}}
		before := model.EpisodeFillJob{Status: "running", Batches: []model.EpisodeFillBatch{{Status: "preparing"}}}
		s.logFillChanges(before, job)
		s.logFillChanges(job, job)
		lines := fillLogText(t, s.shares.logs, job.ID)
		if strings.Count(lines, fillDeliveryName(delivery)) != 1 || strings.Count(lines, "WARNING") != 2 {
			t.Fatal(lines)
		}
	}
}

func TestEpisodeFillPreferredSharesOverlap(t *testing.T) {
	pools := fillPools{}
	add := func(key string, score int, episodes ...int) {
		for _, n := range episodes {
			k := model.EpisodeKey{Season: 1, Episode: n}
			pools[k] = append(pools[k], EpisodeFillPick{EpisodeKey: k, Evidence: "snapshot", Score: score, shareKey: key})
		}
	}
	add("one", 10, 1, 2, 3, 4)
	add("two", 9, 3, 3, 4, 5, 6)
	add("three", 8, 5, 6, 7)
	chosen := pools.preferredShares(false)
	for n := 1; n <= 7; n++ {
		want := "one"
		if n > 4 {
			want = "three"
		}
		if chosen[model.EpisodeKey{Season: 1, Episode: n}] != want {
			t.Fatal(chosen)
		}
	}
}

func TestEpisodeFillMappedRefreshLog(t *testing.T) {
	s, _, _ := fillFixture(t, 1)
	s.shares.logs = &GenerationLogs{}
	lib := &EmbyService{config: EmbyConfig{RefreshAfterOrganize: true, APIKey: "private", RefreshPathMappings: "/media => /library"}}
	s.matcher.Library = lib
	r := model.EpisodeFillRecord{LibraryScope: embyScope(lib.config), Job: model.EpisodeFillJob{ID: "efj_refresh"}}
	for range 2 {
		s.refreshFill(&r, []string{"/media/episode.strm", "/elsewhere/other.strm"})
	}
	lines := fillLogText(t, s.shares.logs, r.Job.ID)
	if strings.Count(lines, "1 条映射路径加入 Emby 刷新队列") != 1 {
		t.Fatal(lines)
	}
}
