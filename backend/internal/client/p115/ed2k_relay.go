package p115

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

type CloudOfflineQuota struct {
	Known                bool
	Surplus, Total, Used int64
}

// 只信任明确的余量或同时出现的总量与已用量，不把未知结构当作零余额。
func (c *CloudClient) OfflineQuota(ctx context.Context, cookie string) (CloudOfflineQuota, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" || base == "https://clouddownload.115.com" {
		base = "https://lixian.115.com"
	}
	raw, err := c.webRequest(c.WithRequestGate(ctx), cookie, http.MethodGet, base+"/lixian/", url.Values{"ct": {"lixian"}, "ac": {"get_quota_package_info"}}, nil)
	if err != nil {
		return CloudOfflineQuota{}, err
	}
	return parseOfflineQuota(raw), nil
}
func parseOfflineQuota(raw []byte) CloudOfflineQuota {
	var unknown CloudOfflineQuota
	for depth := 0; depth < 3; depth++ {
		m, err := animeObject(raw)
		if err != nil {
			return unknown
		}
		if v := m["state"]; v != nil && !upstreamOK(v) {
			return unknown
		}
		if v := m["success"]; v != nil && !upstreamOK(v) {
			return unknown
		}
		for _, key := range []string{"errno", "errcode", "code"} {
			if v := m[key]; v != nil && string(v) != "0" && string(v) != `"0"` {
				return unknown
			}
		}
		var q CloudOfflineQuota
		var hasS, hasT, hasU bool
		for key, field := range map[string]*int64{"surplus": &q.Surplus, "count": &q.Total, "total": &q.Total, "used": &q.Used} {
			v, ok := m[key]
			if !ok {
				continue
			}
			var number json.Number
			if json.Unmarshal(v, &number) != nil {
				return unknown
			}
			n, err := number.Int64()
			if err != nil || n < 0 {
				return unknown
			}
			switch key {
			case "surplus":
				hasS = true
			case "used":
				hasU = true
			default:
				if hasT && q.Total != n {
					return unknown
				}
				hasT = true
			}
			*field = n
		}
		if hasS || hasT && hasU {
			if hasT && (q.Total < q.Used || q.Total < q.Surplus || hasS && hasU && q.Total-q.Used != q.Surplus) {
				return unknown
			}
			if !hasS {
				q.Surplus = q.Total - q.Used
			}
			if !hasU && hasT {
				q.Used = q.Total - q.Surplus
			}
			if !hasT && hasU {
				q.Total = q.Surplus + q.Used
				if q.Total < 0 {
					return unknown
				}
			}
			q.Known = true
			return q
		}
		raw = m["data"]
		if raw == nil {
			raw = m["quota"]
		}
	}
	return unknown
}

var (
	ErrCloudQuotaExhausted = errors.New("离线配额已耗尽")
	ErrCloudListFull       = errors.New("离线任务列表已满")
	ErrCloudTaskExists     = errors.New("离线任务已存在")
	ErrCloudCredentials    = errors.New("离线账号登录失效")
	ErrCloudDeferred       = errors.New("离线请求已延后")
)

// 仅明确未执行的拒绝可切换账号。未知业务码、传输错误与矛盾回执均须原地核对。
func CloudSubmissionCause(err error) error {
	if err == nil {
		return nil
	}
	var deferred *CloudRequestDeferredError
	if errors.As(err, &deferred) {
		return ErrCloudDeferred
	}
	var status *HTTPError
	if errors.As(err, &status) {
		switch status.Status {
		case 401, 403:
			return ErrCloudCredentials
		case 405, 429:
			return ErrCloudDeferred
		}
	}
	for _, cause := range []error{ErrCloudQuotaExhausted, ErrCloudListFull, ErrCloudTaskExists, ErrCloudCredentials, ErrCloudDeferred} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	return ErrCloudSubmissionUncertain
}

// 不保存上游原文。不同接口的错误码可能复用，切号必须有明确的白名单语义。
func cloudRejectionCause(m map[string]json.RawMessage) error {
	state := string(m["state"])
	rejected := state == "false" || state == "0" || state == "" && cloudExplicitlyRejected(m)
	if !rejected || cloudRejectionCode(m) == 10008 || upstreamOK(m["success"]) ||
		m["file_id"] != nil || m["data"] != nil && string(m["data"]) != "null" {
		return nil
	}
	switch strings.TrimSpace(firstString(m, "error", "message", "msg", "errmsg")) {
	case "离线配额已耗尽", "离线额度不足", "离线配额不足", "离线下载配额不足", "离线下载次数已用完", "离线下载配额已用完", "离线额度已用完", "配额不足":
		return ErrCloudQuotaExhausted
	case "任务列表已满", "离线任务列表已满", "任务列表已达上限":
		return ErrCloudListFull
	case "任务已存在", "该任务已存在", "任务已添加":
		return ErrCloudTaskExists
	}
	return nil
}

func classifyED2KReceipt(raw []byte, link, cid string) error {
	m, ok, code, err := animeEnvelope(raw)
	if err != nil {
		// 兼容普通云下载仅返回相符 info_hash 或内层成功状态的回执。
		m, err = animeObject(raw)
		if err != nil || m["state"] != nil {
			return ErrCloudSubmissionUncertain
		}
		ok = true
	}
	if code == 10008 {
		return ErrCloudSubmissionUncertain
	}
	if !ok {
		if v := m["data"]; v != nil && string(v) != "null" || m["info_hash"] != nil || m["hash"] != nil || m["infoHash"] != nil || m["file_id"] != nil || upstreamOK(m["success"]) {
			return ErrCloudSubmissionUncertain
		}
		return cloudSubmissionRejection(m)
	}
	payload, err := animePayload(m)
	if errors.Is(err, ErrCloudQuotaExhausted) && m["info_hash"] == nil && m["hash"] == nil && m["infoHash"] == nil && m["file_id"] == nil && !upstreamOK(m["success"]) {
		return errors.Join(ErrCloudSubmissionRejected, ErrCloudQuotaExhausted)
	}
	if err != nil {
		return ErrCloudSubmissionUncertain
	}
	resource, _ := ParseCloudResource(link)
	confirmed := upstreamOK(m["state"]) || upstreamOK(payload["state"])
	for _, obj := range []map[string]json.RawMessage{m, payload} {
		for _, key := range []string{"errno", "errcode", "code"} {
			if v := obj[key]; v != nil && string(v) != "0" && string(v) != `"0"` {
				return ErrCloudSubmissionUncertain
			}
		}
		if cloudExplicitlyRejected(obj) || obj["success"] != nil && !upstreamOK(obj["success"]) {
			return ErrCloudSubmissionUncertain
		}
		for _, key := range []string{"info_hash", "hash", "infoHash"} {
			if obj[key] != nil && !resource.MatchesTaskHash(firstString(obj, key)) {
				return ErrCloudSubmissionUncertain
			}
		}
		if obj["wp_path_id"] != nil && firstString(obj, "wp_path_id") != cid {
			return ErrCloudSubmissionUncertain
		}
		confirmed = confirmed || resource.MatchesTaskHash(firstString(obj, "info_hash"))
	}
	if !confirmed {
		return ErrCloudSubmissionUncertain
	}
	return nil
}
