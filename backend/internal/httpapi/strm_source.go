package httpapi

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"strm115/backend/internal/strm"
)

var strmSharePath = regexp.MustCompile(`^/s/([a-zA-Z0-9]{1,128})_([a-zA-Z0-9]{1,32})_([1-9][0-9]{0,19})(?:\.[a-zA-Z0-9]{1,16})?$`)

// parseSTRMURL 从地址的路径和分享参数提取文件身份，无需访问该地址。
func (a *ShareAPI) parseSTRMURL(raw string) (*sharePlaybackParams, error) {
	if len(raw) > 16384 {
		return nil, fmt.Errorf("STRM 地址过长")
	}
	u, err := url.Parse(strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff")))
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawPath != "" || strings.ContainsAny(u.Host, "\\\r\n\t ") {
		return nil, errNotShareSTRM
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errNotShareSTRM
		}
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, errNotShareSTRM
	}
	var value strm.Share
	switch {
	case u.Path == "/api/":
		value, err = strm.ParseShareQuery(u.RawQuery)
	case strings.HasPrefix(u.Path, strm.SharePrefix):
		if u.RawQuery != "" || u.ForceQuery {
			return nil, fmt.Errorf("STRM 分享地址不允许查询参数")
		}
		value, err = strm.ParseSharePath(u.Path)
	case strings.HasPrefix(u.Path, "/s/"):
		parts := strmSharePath.FindStringSubmatch(u.Path)
		if parts == nil {
			return nil, fmt.Errorf("STRM 分享路径格式无效，须为 /s/分享码_提取码_文件ID，可附扩展名")
		}
		if _, err := strconv.ParseUint(parts[3], 10, 64); err != nil {
			return nil, fmt.Errorf("STRM 文件 ID 超出范围")
		}
		// 查询部分是可选的文件名提示，分享身份取自路径。
		value = strm.Share{Code: parts[1], Password: parts[2], FileID: parts[3]}
	default:
		return nil, errNotShareSTRM
	}
	if err != nil {
		return nil, err
	}
	return &sharePlaybackParams{Code: value.Code, SHA1: value.SHA1, Password: value.Password, FileID: value.FileID, Name: value.FileID}, nil
}
