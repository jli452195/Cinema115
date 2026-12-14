package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"strm115/backend/internal/model"
)

const fillLogSource = "剧集补集"

// 历史只保留按任务 ID 加密的展示链接，绝不保存可按整个分享重放的生成参数。
type fillHistoryRequest struct {
	RetrySafe bool   `json:"retrySafe"`
	Link      string `json:"fillLink,omitempty"`
}

// RestoreFillHistoryLink 只用于管理员历史视图。数据库搜索列不含提取码。
func (s *ShareTasks) RestoreFillHistoryLink(task *model.ShareTask) {
	if task.Source != fillLogSource || s.openFillLink == nil {
		return
	}
	var req fillHistoryRequest
	if json.Unmarshal(task.Request, &req) != nil || req.Link == "" {
		return
	}
	raw, err := s.openFillLink(req.Link, "history/"+task.ID)
	if err != nil {
		return
	}
	task.ShareURL = string(raw)
	if task.Mode == "direct" {
		task.SourceURL = task.ShareURL
	}
}

// 同一批执行时才识别出的自有分享按原链接记录，外部分享只记录最终汇总链接。
func (s *EpisodeFillService) fillHistory(r *model.EpisodeFillRecord, i int, items []model.EpisodeFillItem) ([]model.ShareTask, error) {
	j, b, d := &r.Job, r.Job.Batches[i], &r.Dispatches[i]
	id := fmt.Sprintf("%s_%d", j.ID, i)
	type group struct {
		id, mode, link string
		total, written int
	}
	main := &group{id: id, mode: "direct", total: b.Total, written: b.Written}
	groups := []*group{main}
	directLink := func(index int) string {
		if s.share115 == nil {
			return ""
		}
		link, err := s.share115.open(d.Links[index], items[index].CandidateID)
		if err != nil {
			return ""
		}
		return link.URL
	}
	if !d.Reshare {
		main.link = directLink(0)
	} else {
		main.mode = "reshare"
		if d.Publication != "" && s.share115 != nil {
			if state, err := s.share115.readPublication(*d); err == nil {
				main.link = state.Publish.URL()
			}
		}
		byURL := map[string]*group{}
		for _, n := range d.OwnIndexes {
			if n < 0 || n >= len(items) {
				return nil, fmt.Errorf("补集自有分享记录超出范围")
			}
			link := directLink(n)
			g := byURL[link]
			if g == nil {
				g = &group{id: fmt.Sprintf("%s_own_%d", id, n), mode: "direct", link: link}
				groups = append(groups, g)
				byURL[link] = g
			}
			main.total--
			g.total++
			if items[n].WrittenPath != "" {
				g.written++
				main.written--
			}
		}
	}
	out := make([]model.ShareTask, 0, len(groups))
	for _, g := range groups {
		if g.total == 0 {
			continue
		}
		task := model.ShareTask{ID: g.id, Source: fillLogSource, Mode: g.mode, Status: "success", Written: g.written, Total: g.total, OutputDir: j.OutputDir,
			CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, Elapsed: j.UpdatedAt.Sub(j.CreatedAt).Seconds(), Note: fmt.Sprintf("TMDB %d，补集任务 %s", j.TMDBID, j.ID)}
		if g.written != g.total {
			task.Status = "failed"
			task.Error = fmt.Sprintf("选中 %d 集，写入 %d 集，请在补集任务中核对", g.total, g.written)
			if b.Message != "" && (b.Status == "failed" || b.Status == "attention") {
				task.Error = b.Message
			}
		}
		req := fillHistoryRequest{}
		if g.link != "" {
			sealed, err := s.share115.seal(g.link, "history/"+task.ID)
			if err != nil {
				return nil, err
			}
			req.Link = sealed
			task.ShareURL, _, _ = strings.Cut(g.link, "?")
			if task.Mode == "direct" {
				task.SourceURL = task.ShareURL
			}
		}
		data, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		task.Request = data
		out = append(out, task)
	}
	return out, nil
}

// 云下载和分享任务在远端写入前均需先持久化本轮投递意图。
func (s *EpisodeFillService) prepareFillWrite(ctx context.Context, r *model.EpisodeFillRecord) error {
	r.Job.UpdatedAt = time.Now().UTC()
	summarizeEpisodeFill(&r.Job)
	return s.saveFill(ctx, r, r.Job.UpdatedAt.Add(CloudDownloadTimeout), -1)
}

// 回收可能晚于发布。写盘成功时即记录历史，后续清理、入库或轮询不重复写入。
func (s *EpisodeFillService) saveFill(ctx context.Context, r *model.EpisodeFillRecord, next time.Time, writtenBatch int) error {
	var history []model.ShareTask
	if r.Job.Source == fillSourceShare && r.Job.Delivery == fillShare {
		pos := 0
		for i, b := range r.Job.Batches {
			items := r.Job.Items[pos : pos+b.Total]
			pos += b.Total
			d := &r.Dispatches[i]
			if d.HistorySaved || i != writtenBatch && b.Status != "completed" && b.Status != "failed" && b.Status != "attention" {
				continue
			}
			tasks, err := s.fillHistory(r, i, items)
			if err != nil {
				return err
			}
			history = append(history, tasks...)
			d.HistorySaved = true
		}
	}
	if err := s.store.SaveEpisodeFill(ctx, *r, next, history...); err != nil {
		return err
	}
	r.Revision++
	return nil
}
