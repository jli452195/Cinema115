package p115

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// 回收目录后 get_info 的业务码与文件不同。仅目录核对处理这类响应，避免影响播放判定。
var errDriveDirectoryMissing = fmt.Errorf("目录不存在: %w", ErrDriveRejected)

func confirmedMissingDirectory(raw []byte) bool {
	fields, err := animeObject(raw)
	return err == nil && len(fields) == 3 && string(fields["state"]) == "false" &&
		string(fields["code"]) == "800001" && responseMessage(fields["message"]) == "目录不存在。"
}

// 回收完成后，精查可能转为正常返回回收站条目。文件的 cid 是其父目录，不能用它证明目录已回收。
func recycledDirectory(raw []byte, id string) bool {
	fields, err := animeObject(raw)
	if err != nil || string(fields["state"]) != "true" || string(fields["code"]) != "0" {
		return false
	}
	for key := range fields {
		switch key {
		case "code", "state", "message", "data":
		default:
			return false
		}
	}
	var rows []json.RawMessage
	if json.Unmarshal(fields["data"], &rows) != nil || len(rows) != 1 {
		return false
	}
	row, err := animeObject(rows[0])
	if err != nil || row["fid"] != nil || row["file_id"] != nil {
		return false
	}
	var area, cid json.Number
	return json.Unmarshal(row["aid"], &area) == nil && area == "120" && json.Unmarshal(row["cid"], &cid) == nil && cid.String() == id
}

// 仅接受精查原编号时明确的不存在或回收站回执。空列表、重定向、HTTP 404 和网络错误均不能证明删除。
func (c *ShareClient) DirectoryMissing(ctx context.Context, id, cookie string) (bool, error) {
	if !validDriveID(id, false) {
		return false, fmt.Errorf("核对目录 ID 无效")
	}
	raw, err := c.requestEnvelope(ctx, http.MethodGet, c.WebURL+"/files/get_info?"+url.Values{"file_id": {id}}.Encode(), cookie, nil)
	if errors.Is(err, ErrDriveFileMissing) || errors.Is(err, errDriveDirectoryMissing) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("核对目录是否删除: %w", err)
	}
	return recycledDirectory(raw, id), nil
}
