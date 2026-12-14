package p115

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// 115 重命名限制按字符计数，本地落盘的字节限制由各输出端单独校验。
func validRenameName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 255 && strings.TrimSpace(name) != "" && !strings.ContainsAny(name, "/\\\x00\r\n")
}

// RenameEntry performs one mutation without automatic retries. Callers must
// verify the name by ID before treating an ambiguous response as success.
func (c *ShareClient) RenameEntry(ctx context.Context, id, name, cookie string) error {
	if !validDriveID(id, false) || !validRenameName(name) {
		return fmt.Errorf("重命名参数无效")
	}
	_, err := c.requestEnvelope(ctx, http.MethodPost, c.WebURL+"/files/batch_rename", cookie, url.Values{"files_new_name[" + id + "]": {name}})
	if err != nil {
		return fmt.Errorf("115 重命名失败: %w", err)
	}
	return nil
}
