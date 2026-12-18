package p115

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ED2KTaskObservation 只保留精确任务身份和状态，不持久化上游原始响应。
type ED2KTaskObservation struct {
	Present   bool
	Hash      string
	TargetCID string
	ResultID  string
	State     string
	// 只在本次查询中用于核对网盘规范化后的文件名，不保存上游原文。
	Name string `json:"-"`
	Size int64  `json:"-"`
}

// ED2KTaskRejection 仅公开经过解析的数字业务码。
type ED2KTaskRejection struct {
	Code int64
}

func (e *ED2KTaskRejection) Error() string {
	return fmt.Sprintf("115 离线任务查询被拒绝（业务码 %d）", e.Code)
}

func (e *ED2KTaskRejection) Unwrap() error { return ErrAnimeOfflineResponse }

func (c *CloudClient) InspectED2KTask(ctx context.Context, cookie, hash string) (ED2KTaskObservation, error) {
	if normalized, ok := normalizeTaskHash(hash, "ed2k"); !ok || normalized != hash {
		return ED2KTaskObservation{}, ErrCloudInput
	}
	raw, err := c.webRequest(ctx, cookie, http.MethodGet, c.BaseURL+"/web/", url.Values{"ac": {"get_user_task"}, "info_hash": {hash}}, nil)
	if err != nil {
		return ED2KTaskObservation{}, err
	}
	return parseED2KTask(raw, hash)
}

func parseED2KTask(raw []byte, hash string) (ED2KTaskObservation, error) {
	var out ED2KTaskObservation
	m, ok, code, err := animeEnvelope(raw)
	if err != nil {
		return out, err
	}
	if !ok {
		if code == 10021 && animeMissingTaskDefaults(m) {
			return out, nil
		}
		if code != 0 {
			return out, &ED2KTaskRejection{Code: code}
		}
		return out, ErrAnimeOfflineResponse
	}
	p, err := animePayload(m)
	if err != nil {
		return out, err
	}
	return parseED2KTaskFields(p, hash, false)
}

func parseED2KTaskFields(p map[string]json.RawMessage, hash string, list bool) (ED2KTaskObservation, error) {
	var out ED2KTaskObservation
	var err error
	for _, key := range []string{"info_hash", "infoHash", "hash"} {
		if v, exists := p[key]; exists {
			var text string
			if json.Unmarshal(v, &text) != nil {
				return out, ErrAnimeOfflineResponse
			}
			n, valid := normalizeTaskHash(text, "ed2k")
			if !valid || n != hash {
				return out, ErrAnimeOfflineResponse
			}
			out.Hash = n
		}
	}
	if out.Hash == "" {
		return out, ErrAnimeOfflineResponse
	}
	var size json.Number
	if json.Unmarshal(p["size"], &size) == nil {
		if n, err := size.Int64(); err == nil && n > 0 {
			out.Size = n
		}
	}
	if name, ok := p["name"]; ok {
		_ = json.Unmarshal(name, &out.Name)
	}
	out.TargetCID, err = taskDriveID(p, true, "wp_path_id")
	if err != nil {
		return out, err
	}
	if v, exists := p["file_id"]; exists && string(v) != `""` && string(v) != "null" {
		out.ResultID, err = animeTaskID(p, "file_id")
		if err != nil {
			return out, err
		}
	}
	out.Present, out.State = true, "unknown"
	var display string
	if json.Unmarshal(p["display_status"], &display) != nil || strings.TrimSpace(display) == "" {
		if !list {
			return out, fmt.Errorf("ED2K 任务状态字段不完整")
		}
		// 列表可能只有数字状态，精查仍要求明确的显示状态。
		var status json.Number
		if json.Unmarshal(p["status"], &status) != nil {
			return out, nil
		}
		switch status.String() {
		case "-1":
			display = "failed"
		case "0", "1":
			display = "downloading"
		case "2":
			display = "completed"
		}
	}
	display = strings.ToLower(strings.TrimSpace(display))
	finished := display == "finished" || display == "completed" || display == "success"
	if list || finished {
		// 列表各进度字段必须一致，不能只取其中一个完成标记。
		var progress float64
		known := false
		for _, key := range []string{"percentDone", "display_percent", "percent_done", "progress", "percent"} {
			v, exists := p[key]
			if !exists {
				continue
			}
			var n json.Number
			if json.Unmarshal(v, &n) != nil {
				return out, ErrAnimeOfflineResponse
			}
			percent, err := n.Float64()
			if err != nil || known && percent != progress || finished && percent != 100 {
				return out, ErrAnimeOfflineResponse
			}
			progress, known = percent, true
		}
		if finished && known {
			out.State = "completed"
		}
	}
	switch display {
	case "failed", "stopped", "cancelled", "canceled":
		out.State = "failed"
	case "pending", "waiting", "parsing", "running", "downloading":
		out.State = "downloading"
	}
	return out, nil
}

// ListED2KTasks 拉取单页离线任务并按严格规则解析为 ED2K 观测表。
// 当 complete 为 true 时表示账号全部任务均已落入本页，未命中的哈希可确认当前不在任务列表中。
func (c *CloudClient) ListED2KTasks(ctx context.Context, cookie string, pageSize int) (map[string]ED2KTaskObservation, bool, error) {
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 100
	}
	page, err := c.ListTasks(ctx, cookie, 1, pageSize, "")
	if err != nil {
		return nil, false, err
	}
	obs := make(map[string]ED2KTaskObservation, len(page.Tasks))
	for _, t := range page.Tasks {
		hash, ok := normalizeTaskHash(t.InfoHash, "ed2k")
		if !ok {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(t.Raw, &fields); err != nil {
			return nil, false, err
		}
		item, err := parseED2KTaskFields(fields, hash, true)
		if err != nil {
			// 列表中某项字段不完整时保留 Present=true, State="unknown"，由调用方回退单条精查。
			obs[hash] = ED2KTaskObservation{Present: true, Hash: hash, State: "unknown"}
			continue
		}
		obs[hash] = item
	}
	complete := page.TotalKnown && page.Total <= len(page.Tasks) && len(page.Tasks) < pageSize
	return obs, complete, nil
}
