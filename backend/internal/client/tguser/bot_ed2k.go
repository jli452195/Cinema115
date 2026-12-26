package tguser

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"strm115/backend/internal/client/resourcesearch"
)

const (
	maxBotDocument = 512 << 10
	maxBotFiles    = 1000
)

type BotED2KFile struct {
	ID        string           `json:"id"`
	URL       string           `json:"url"`
	Name      string           `json:"name"`
	Hash      string           `json:"hash"`
	SizeBytes string           `json:"sizeBytes"`
	Title     string           `json:"title,omitempty"`
	TMDBID    string           `json:"tmdbId,omitempty"`
	Metadata  *ChannelMetadata `json:"metadata,omitempty"`
}

type BotResolveResult struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Message   string        `json:"message"`
	Files     []BotED2KFile `json:"files"`
	ED2KFiles []BotED2KFile `json:"ed2kFiles"`
	Partial   bool          `json:"partial"`
	Warning   string        `json:"warning"`
	Cached    bool          `json:"cached"`
}

var ErrBotActionKind = errors.New("操作类型不匹配，ED2K 资源只能通过专用接口获取")

func validActionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (c *Client) Resolve(ctx context.Context, id, kind string) (BotResolveResult, error) {
	if !validActionID(id) || (kind != botItem && kind != botExport) {
		return BotResolveResult{}, ErrInput
	}
	id = strings.ToLower(id)
	result, err := c.exchange(ctx, storedAction{kind: kind, id: id}, "resolve:"+kind+":"+id, false, nil, nil)
	if err != nil {
		return BotResolveResult{}, err
	}
	return BotResolveResult{ID: id, Kind: kind, Message: "已获取 ED2K 资源", Files: result.resolved, ED2KFiles: result.ED2KFiles, Partial: result.Partial, Warning: result.Warning, Cached: result.Cached}, nil
}

func (a storedAction) isED2K() bool { return a.kind == botItem || a.kind == botExport }

func expiredBotAction() error {
	return &OperationError{Code: "expired", Message: "搜索按钮已过期或已翻页，请刷新搜索"}
}

// 调用方持有 mu。只有当前页的按钮可以发起新请求，已成功的只读缓存。
func (c *Client) resolveLocked(request storedAction) (storedAction, SearchResult, error) {
	action, ok := c.results[request.id]
	if ok && request.kind != action.kind {
		return storedAction{}, SearchResult{}, ErrBotActionKind
	}
	now := time.Now()
	if !ok || !action.expires.After(now) || !c.authorized || action.owner == 0 || action.owner != c.userID || action.peer == 0 {
		return storedAction{}, SearchResult{}, expiredBotAction()
	}
	entry, ok := c.searchCache[action.searchKey]
	if !ok || !entry.expires.After(now) {
		return storedAction{}, SearchResult{}, expiredBotAction()
	}
	page := entry.result
	if len(action.fileIDs) > 0 {
		result := SearchResult{Cached: true, ED2KFiles: cloneBotFiles(page.ED2KFiles)}
		byID := make(map[string]BotED2KFile, len(page.ED2KFiles))
		for _, file := range page.ED2KFiles {
			byID[file.ID] = file
		}
		for _, id := range action.fileIDs {
			file, ok := byID[id]
			if !ok {
				return storedAction{}, SearchResult{}, expiredBotAction()
			}
			result.resolved = append(result.resolved, file)
		}
		result.resolved = cloneBotFiles(result.resolved)
		return action, result, nil
	}
	if page.ED2KExport != nil && page.ED2KExport.ID == action.id && !page.ED2KExport.Expired {
		return action, SearchResult{}, nil
	}
	for _, b := range page.ED2KActions {
		if b.ID == action.id && !b.Expired {
			return action, SearchResult{}, nil
		}
	}
	return storedAction{}, SearchResult{}, expiredBotAction()
}

func (c *Client) saveBotFiles(action storedAction, result SearchResult, batch botFileBatch) (SearchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, _, err := c.resolveLocked(action); err != nil {
		return SearchResult{}, err
	}
	entry := c.searchCache[action.searchKey]
	files, all, skipped, err := batch.merge(entry.result.ED2KFiles)
	if err != nil {
		return SearchResult{}, err
	}
	if export := entry.result.ED2KExport; export != nil && export.ID == action.id {
		// 数量只与本次导出去重后的结果比较，不能用以前单项取到的文件补足。
		skipped = max(skipped, export.Count-len(files))
	}
	if skipped > 0 {
		result.Partial = true
		warning := fmt.Sprintf("已提取 %d 条，另有 %d 条格式无效、大小冲突或未完整返回，可重试或尝试单项获取", len(files), skipped)
		result.Warning = strings.TrimSpace(result.Warning + " " + warning)
	}
	// 部分结果也并入搜索，但只有完整回复才能阻止该按钮再次执行。
	if !result.Partial {
		action.fileIDs = make([]string, 0, len(files))
		for _, f := range files {
			action.fileIDs = append(action.fileIDs, f.ID)
		}
		c.results[action.id] = action
	}
	entry.result.ED2KFiles = cloneBotFiles(all)
	c.searchCache[action.searchKey] = entry
	result.resolved, result.ED2KFiles = files, cloneBotFiles(all)
	return result, nil
}

type botFileBatch struct {
	files   []BotED2KFile
	invalid int
}

// 先标出同哈希异大小的冲突，拒绝本批该哈希的所有候选，保留此前已取文件。
func (b botFileBatch) merge(previous []BotED2KFile) (files, all []BotED2KFile, skipped int, err error) {
	sizes := make(map[string]string, len(previous)+len(b.files))
	known := make(map[string]bool, len(previous))
	for _, file := range previous {
		sizes[file.Hash] = file.SizeBytes
		known[file.ID] = true
	}
	for _, file := range b.files {
		if size, ok := sizes[file.Hash]; ok && size != file.SizeBytes {
			sizes[file.Hash] = ""
		} else {
			sizes[file.Hash] = file.SizeBytes
		}
	}
	files = make([]BotED2KFile, 0, len(b.files))
	all = append([]BotED2KFile{}, previous...)
	skipped = b.invalid
	seen := make(map[string]bool, len(b.files))
	for _, file := range b.files {
		if sizes[file.Hash] == "" {
			skipped++
			continue
		}
		if seen[file.ID] {
			continue
		}
		seen[file.ID] = true
		files = append(files, file)
		if !known[file.ID] {
			all = append(all, file)
		}
	}
	if len(all) > maxBotFiles {
		return nil, nil, 0, &OperationError{Code: "ed2k_limit", Message: "ED2K 文件数量超过 1000 条限制"}
	}
	return files, all, skipped, nil
}

func decodeBotDocument(data []byte) (string, error) {
	if len(data) > maxBotDocument {
		return "", &OperationError{Code: "document_limit", Message: "ED2K 文档超过 512 KiB 限制"}
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		if len(data)%2 != 0 {
			return "", &OperationError{Code: "document_encoding", Message: "ED2K 文档编码无效"}
		}
		var order binary.ByteOrder = binary.LittleEndian
		if data[0] == 0xfe {
			order = binary.BigEndian
		}
		units := make([]uint16, len(data)/2-1)
		for i := range units {
			units[i] = order.Uint16(data[2+i*2:])
		}
		return string(utf16.Decode(units)), nil
	}
	if !utf8.Valid(data) {
		return "", &OperationError{Code: "document_encoding", Message: "ED2K 文档编码无效"}
	}
	return strings.TrimPrefix(string(data), "\ufeff"), nil
}

func downloadBotDocument(ctx context.Context, client *telegram.Client, doc *tg.Document) (string, error) {
	if doc.Size > maxBotDocument {
		return "", &OperationError{Code: "document_limit", Message: "ED2K 文档超过 512 KiB 限制"}
	}
	if doc.Size <= 0 {
		return "", &OperationError{Code: "document_incomplete", Message: "ED2K 文档为空"}
	}
	api := client.API()
	if doc.DCID != 0 && doc.DCID != client.Config().ThisDC {
		dc, err := client.DC(ctx, doc.DCID, 1)
		if err != nil {
			return "", err
		}
		defer dc.Close()
		api = tg.NewClient(dc)
	}
	response, err := api.UploadGetFile(ctx, &tg.UploadGetFileRequest{
		Location: &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference}, Limit: maxBotDocument,
	})
	if err != nil {
		return "", err
	}
	file, ok := response.(*tg.UploadFile)
	if !ok || int64(len(file.Bytes)) != doc.Size {
		return "", &OperationError{Code: "document_incomplete", Message: "未获取完整的 ED2K 文档"}
	}
	return decodeBotDocument(file.Bytes)
}

var botED2K = regexp.MustCompile(`(?i)ed2k://\|file\|[^|\r\n]+\|\d+\|[0-9a-f]{32}\|(?:h=[^|\s]+\|)?/`)

func botTextDocument(m *tg.Message) *tg.Document {
	media, ok := m.Media.(*tg.MessageMediaDocument)
	if !ok {
		return nil
	}
	doc, ok := media.Document.(*tg.Document)
	if !ok {
		return nil
	}
	for _, attr := range doc.Attributes {
		if name, ok := attr.(*tg.DocumentAttributeFilename); ok && strings.HasSuffix(strings.ToLower(name.FileName), ".txt") {
			return doc
		}
	}
	return nil
}

func (b *botFileBatch) collect(ctx context.Context, client *telegram.Client, m *tg.Message) (bool, error) {
	// 代码块已包含在原文内，整段扫描才能同时计入代码块外和格式损坏的链接。
	parts := []string{m.Message}
	title := ""
	for _, span := range resourcesearch.Project(botMessage(m)) {
		switch span.Type {
		case "bold":
			if title == "" {
				title = strings.TrimSpace(span.Text)
			}
		case "text_link":
			if strings.HasPrefix(strings.ToLower(span.URL), "ed2k://") {
				parts = append(parts, span.URL)
			}
		}
	}
	doc := botTextDocument(m)
	if doc != nil {
		body, err := downloadBotDocument(ctx, client, doc)
		if err != nil {
			return false, err
		}
		parts = append(parts, body)
	}
	text := strings.Join(parts, "\n")
	count := strings.Count(strings.ToLower(text), "ed2k://")
	if count == 0 && doc == nil {
		return false, nil
	}
	if count+len(b.files)+b.invalid > maxBotFiles {
		return false, &OperationError{Code: "ed2k_limit", Message: "ED2K 文件数量超过 1000 条限制"}
	}
	urls := botED2K.FindAllString(text, maxBotFiles)
	before := len(b.files)
	for _, raw := range urls {
		f, err := channelED2KIdentity(raw)
		if err != nil {
			continue
		}
		item := BotED2KFile{ID: f.Hash + ":" + f.SizeBytes, URL: raw, Hash: f.Hash, SizeBytes: f.SizeBytes, Name: f.Name, Title: title, TMDBID: resourcesearch.TMDBID(title)}
		if len(urls) == 1 {
			item.Metadata = channelMetadata(title, "", []ChannelLink{{Type: "ed2k", File: f}})
		}
		b.files = append(b.files, item)
	}
	b.invalid += max(1, count) - (len(b.files) - before)
	return true, nil
}
