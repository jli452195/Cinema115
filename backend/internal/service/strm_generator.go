package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/strm"
	"strm115/backend/internal/utils/subtitle"
)

const DefaultVideoExtensions = "mp4,mkv,ts,iso,rmvb,avi,mov,mpeg,mpg,wmv,3gp,asf,m4v,m2ts,webm"
const DefaultMetadataExtensions = "srt,ass,ssa"

const (
	directShareMaxPages   = 50_000
	directShareMaxEntries = 500_000
	directShareMaxVideos  = 200_000
)

var ErrGenerationInput = errors.New("生成配置无效")
var ErrNoMedia = errors.New("没有符合条件的视频，请检查分享目录、视频后缀和最小文件大小")

// generationCookieKey 仅在转存工作流内部传递本次会话，不进入请求参数、日志或持久化记录。
type generationCookieKey struct{}

// 新任务在入口固定凭据，账号切换只影响后续任务。
func generationCookie(ctx context.Context, current func() string) string {
	if cookie, ok := ctx.Value(generationCookieKey{}).(string); ok {
		return cookie
	}
	return current()
}

type ShareLister interface {
	List(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error)
}

// GenerateInput 是网页和后续机器人共用的生成参数，不含管理员令牌和网盘凭证。
type GenerateInput struct {
	Mode               string `json:"mode,omitempty"`
	URL                string `json:"url"`
	Password           string `json:"password"`
	CID                string `json:"cid"`
	SharePath          string `json:"sharePath,omitempty"`
	OutputDir          string `json:"outputDir"`
	BaseURL            string `json:"baseUrl"`
	VideoExtensions    string `json:"videoExtensions"`
	MetadataExtensions string `json:"metadataExtensions"`
	MinSizeMB          int64  `json:"minSizeMB"`
	Recursive          bool   `json:"recursive"`
}

type GeneratedSTRM struct {
	Path    string
	Content string
}
type GeneratedMetadata struct {
	Path string
	ID   string
	Size int64
}
type GenerationResult struct {
	Cached bool `json:"-"`
	// 记录实际执行方式，供任务日志和 Telegram 回执使用。
	Mode            string `json:"-"`
	ReshareURL      string
	TempDirectoryID string
	Cleaned         bool
	Directory       string
	FileCount       int `json:"-"`
	MetadataCount   int `json:"-"`
	Files           []GeneratedSTRM
	Skipped         int
	Written         int
	Failed          int
	MetadataFiles   []GeneratedMetadata
	MetadataWritten int
	MetadataFailed  int
	ConflictRenamed int
}

// 大库和后台摘要不保留路径明细，统计不能依赖切片长度。
func (r *GenerationResult) TotalFiles() int {
	return max(r.FileCount, len(r.Files), r.Written+r.Failed)
}

func (r *GenerationResult) TotalMetadata() int {
	return max(r.MetadataCount, len(r.MetadataFiles), r.MetadataWritten+r.MetadataFailed)
}

var generatedFileWriteMu sync.Mutex

// STRMGenerator 读取分享目录、写入播放入口及选定的配套元数据，不转存或下载视频。
type STRMGenerator struct {
	Client ShareLister
	Cookie func() string
	Root   string
}

// A large batch reports elapsed-time milestones, regardless of file count.
// The outer LoggedGenerator owns the final INFO summary.
type strmWriteProgress struct{ last time.Time }

func (p *strmWriteProgress) report(ctx context.Context, now time.Time, written, total int) {
	if now.Sub(p.last) < 15*time.Second {
		return
	}
	p.last = now
	message := fmt.Sprintf("STRM 生成进度：%d/%d", written, total)
	if total == 0 {
		message = fmt.Sprintf("正在扫描分享，已写入 %d 个 STRM", written)
	}
	reportGenerationWithLevel(ctx, "INFO", "writing", message)
}

func generationInputError(message string) error {
	return fmt.Errorf("%w：%s", ErrGenerationInput, message)
}

// ValidateBaseURL 校验写入 STRM 的服务地址；该地址不会作为后端请求目标。
func ValidateBaseURL(raw string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", generationInputError("播放地址应为完整的 HTTP/HTTPS 服务地址，不含账号、查询参数或锚点")
	}
	return base, nil
}

// 按 UTF-8 字节为扩展名、字幕标签及同名文件序号预留空间。
const (
	maxSafeSTRMStemBytes = 215
	maxSafeSTRMFileBytes = 240
	minSafeSTRMStemBytes = 16
)

func safeSTRMName(raw string) string {
	return safeSTRMNameWithBudget(raw, maxSafeSTRMStemBytes)
}

func cleanSTRMPart(raw string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(raw, "_"))
}

// 旧非平铺 ED2K 任务只识别这些设备名，新增的本地保留名不能改变其目录。
func legacySTRMDevice(stem string) bool {
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	return len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9'
}

// 清洗本地名称，长度由生成和配置校验各自控制。
func cleanSTRMName(raw string) string {
	name := strings.Trim(cleanSTRMPart(raw), ". ")
	if name == "" {
		return "未命名"
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CONIN$", "CONOUT$", "COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
		return "_" + name
	}
	if legacySTRMDevice(stem) {
		return "_" + name
	}
	return name
}

func safeSTRMNameWithBudget(raw string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	name := cleanSTRMName(raw)
	if len(name) <= maxBytes {
		return name
	}
	// 只在折叠时加入完整主干的摘要，区分首尾相同、中段不同的文件。
	digest := sha256.Sum256([]byte(name))
	// 用字母隔开摘要，避免以 e 加数字开头的摘要被识别为另一个集号。
	hash := fmt.Sprintf("h%x", digest[:4])
	marker := "…" + hash + "…"
	tailBytes := 110
	if available := maxBytes - len(marker); available < minSafeSTRMStemBytes {
		// 异常长的扩展名只给主干留下极小预算时，优先保留开头和摘要。
		marker = "…" + hash
		if maxBytes <= len(marker) {
			return "_"
		}
		tailBytes = 0
	} else if available < tailBytes+minSafeSTRMStemBytes {
		tailBytes = available / 2
	}
	tail := len(name) - tailBytes
	for tail < len(name) && !utf8.RuneStart(name[tail]) {
		tail++
	}
	head := maxBytes - len(marker) - (len(name) - tail)
	// 主干已去扩展名，补固定后缀以保留最后一个点号后的原文及完整集号区间。
	coord := mediafacts.ParseFilename(name + ".mediafacts").Coordinate
	if coord.Valid && coord.Start < tail && coord.End > head {
		episode := name[coord.Start:coord.End]
		if head >= len(episode)+1+minSafeSTRMStemBytes {
			head = min(head-len(episode)-1, coord.Start)
			tail = max(tail, coord.End)
			marker = "…" + hash + "." + episode + "…"
		}
	}
	for head > 0 && !utf8.RuneStart(name[head]) {
		head--
	}
	return strings.Trim(name[:head]+marker+name[tail:], ". ")
}

func safeSTRMFileName(raw string) string {
	if name := cleanSTRMName(raw); len(name) <= maxSafeSTRMStemBytes {
		return name
	}
	ext := path.Ext(raw)
	if ext == "" || ext == raw {
		return safeSTRMName(raw)
	}
	stem := strings.TrimSuffix(raw, ext)
	// 语言标签与字幕扩展名一起保留，避免折叠时挤占视频主干的尾部预算。
	isSubtitle := subtitle.Supported(ext) || strings.EqualFold(ext, ".sup")
	for isSubtitle && len(stem) > maxSafeSTRMStemBytes {
		tag := path.Ext(stem)
		if len(tag) < 2 || tag == stem || len(tag)+len(ext) > maxSafeSTRMFileBytes-maxSafeSTRMStemBytes || !subtitle.KnownTag(tag[1:]) {
			break
		}
		stem, ext = strings.TrimSuffix(stem, tag), tag+ext
	}
	safeExt := strings.TrimRight(cleanSTRMPart(ext), ". ")
	if len(safeExt) < 2 || len(safeExt) > maxSafeSTRMFileBytes-minSafeSTRMStemBytes {
		return safeSTRMName(raw)
	}
	return safeSTRMNameWithBudget(stem, min(maxSafeSTRMStemBytes, maxSafeSTRMFileBytes-len(safeExt))) + safeExt
}

func (g *STRMGenerator) Generate(ctx context.Context, input GenerateInput) (output *GenerationResult, err error) {
	share, err := p115.ParseShareURL(input.URL)
	if err != nil {
		return nil, generationInputError(err.Error())
	}
	if input.Password != "" {
		share.Password = strings.TrimSpace(input.Password)
	}
	if err := strm.ValidatePassword(share.Password); err != nil {
		return nil, generationInputError(err.Error())
	}
	base, err := ValidateBaseURL(input.BaseURL)
	if err != nil {
		return nil, err
	}
	if input.MinSizeMB < 0 || input.MinSizeMB > 1<<30 {
		return nil, generationInputError("最小文件大小超出范围")
	}
	directory, err := ResolveOutputDirectory(g.Root, input.OutputDir)
	if err != nil {
		return nil, err
	}
	cid := strings.TrimSpace(input.CID)
	if cid == "" {
		cid = "0"
	}
	if _, err := strconv.ParseUint(cid, 10, 64); err != nil {
		return nil, generationInputError("起始目录 ID 应为数字，分享根目录使用 0")
	}
	extensions := make(map[string]bool)
	rawExtensions := input.VideoExtensions
	if strings.TrimSpace(rawExtensions) == "" {
		rawExtensions = DefaultVideoExtensions
	}
	if len(rawExtensions) > 1024 {
		return nil, generationInputError("视频后缀配置过长")
	}
	for _, ext := range strings.Split(strings.ReplaceAll(rawExtensions, "，", ","), ",") {
		ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if ext == "" {
			continue
		}
		for _, r := range ext {
			if r < 'a' || r > 'z' {
				if r < '0' || r > '9' {
					return nil, generationInputError("视频后缀只能包含英文字母和数字，以逗号分隔")
				}
			}
		}
		extensions["."+ext] = true
	}
	if len(extensions) == 0 {
		return nil, generationInputError("请至少填写一个视频后缀")
	}
	metadataExtensions, err := parseMetadataExtensions(input.MetadataExtensions, extensions)
	if err != nil {
		return nil, err
	}
	cookie, pinned := ctx.Value(generationCookieKey{}).(string)
	if !pinned {
		cookie = g.Cookie()
	}
	if cookie == "" {
		return nil, generationInputError("请在分享基础设置中选择已登录的 115 账号配置")
	}
	if input.Mode == "" {
		input.Mode = "direct"
	}
	input, err = resolveSharePath(ctx, input, func(ctx context.Context, cid string, offset int) (*p115.SharePage, error) {
		return g.Client.List(ctx, share, cid, offset, cookie)
	})
	if err != nil {
		return nil, err
	}
	if input.CID != "" {
		cid = input.CID
	}
	result := &GenerationResult{Files: make([]GeneratedSTRM, 0)}
	started := time.Now()
	var writtenPaths []string
	defer func() {
		// 流式遍历结束后才知道总量，仅小任务保留逐文件调试日志。
		if result.FileCount <= 100 {
			for _, name := range writtenPaths {
				logGeneration(ctx, "DEBUG", "STRM 生成成功："+filepath.ToSlash(filepath.Join(directory, filepath.FromSlash(name))))
			}
		}
		label := "STRM 生成完成！"
		remainder := ""
		if err != nil {
			label = "STRM 生成中断！"
			remainder = fmt.Sprintf("，未处理：%d", result.TotalFiles()-result.Written-result.Failed)
		}
		logGeneration(ctx, "DEBUG", fmt.Sprintf("%s成功：%d，失败：%d%s，耗时 %.2f 秒", label, result.Written, result.Failed, remainder, time.Since(started).Seconds()))
	}()
	visited := make(map[string]bool)
	usedPaths := make(map[string]bool)
	rootIDs, scoped := ctx.Value(generationRootIDsKey{}).([]string)
	firstPage, hasFirstPage := ctx.Value(generationFirstPageKey{}).(generationFirstPage)
	firstPageUsed := false
	snapshot, hasSnapshot := ctx.Value(generationSnapshotKey{}).(generationSnapshot)
	hasSnapshot = hasSnapshot && snapshot.ShareCode == share.Code && snapshot.RootCID == cid
	// 合并转存的重试即便没有快照，也必须先确认所选根条目齐全。
	streaming := !hasSnapshot && !scoped && input.Mode != "reshare"
	maxPages, maxEntries, maxVideos := 500, 20_000, 10_000
	if streaming {
		maxPages, maxEntries, maxVideos = directShareMaxPages, directShareMaxEntries, directShareMaxVideos
		defer func() {
			result.MetadataCount = len(result.MetadataFiles)
			if result.FileCount+result.MetadataCount > shareRunCacheMaxFiles {
				result.MetadataFiles = nil
			}
		}()
	}
	selectedRoots := make(map[string]bool, len(rootIDs))
	for _, id := range rootIDs {
		selectedRoots[id] = false
	}
	entries, pages := 0, 0
	filteredDetails := 0
	progress := strmWriteProgress{last: started}
	writeVideo := func(file *GeneratedSTRM, deferConflict bool) error {
		if err := checkGenerationAccount(ctx); err != nil {
			return err
		}
		if result.Directory == "" {
			result.Directory = directory
			if err := ensureSTRMDirectory(directory); err != nil {
				return fmt.Errorf("创建生成目录: %w", err)
			}
		}
		originalPath := file.Path
		delete(usedPaths, strings.ToLower(originalPath))
		actualPath, renamed, err := writeGeneratedFileWithPolicy(ctx, directory, originalPath, file.Content, usedPaths, deferConflict)
		if err == errDeferSTRMConflict {
			usedPaths[strings.ToLower(originalPath)] = true
			return err
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				result.Failed++
			}
			return fmt.Errorf("写入 STRM: %w", err)
		}
		file.Path = actualPath
		usedPaths[strings.ToLower(actualPath)] = true
		if renamed {
			usedPaths[strings.ToLower(originalPath)] = true
			result.ConflictRenamed++
			logGeneration(ctx, "WARNING", fmt.Sprintf("同名目标内容不同，已保留旧文件并改名：%s -> %s", originalPath, actualPath))
		}
		result.Written++
		if result.FileCount <= 100 {
			writtenPaths = append(writtenPaths, actualPath)
		}
		total := result.FileCount
		if streaming {
			total = 0
		}
		progress.report(ctx, time.Now(), result.Written, total)
		return nil
	}
	// 每页先校验文件、预留同名路径，再按目录顺序写入或下钻，翻页即释放正文。
	type pageItem struct {
		folderID string
		file     GeneratedSTRM
		index    int
	}
	// 使用计数和深度上限防止异常分享目录导致无限分页或无限递归。
	var walk func(string, string, int) error
	walk = func(folderID, parent string, depth int) error {
		if depth > 20 {
			return shareRangeError("分享目录层级超过 20 层，请缩小生成范围")
		}
		if visited[folderID] {
			return fmt.Errorf("分享中出现重复目录，已停止生成，请重试")
		}
		visited[folderID] = true
		seen := make(map[string]bool)
		nextSuffix := make(map[string]int)
		var deferredConflicts []pageItem
		for offset := 0; ; {
			if err := ctx.Err(); err != nil {
				return err
			}
			pages++
			if pages > maxPages {
				return fmt.Errorf("%w：分享扫描超过 %d 页，请缩小生成范围", errShareRange, maxPages)
			}
			var page *p115.SharePage
			var err error
			if hasSnapshot {
				var ok bool
				page, ok = snapshot.Pages[generationSnapshotPageKey{CID: folderID, Offset: offset}]
				if !ok {
					return fmt.Errorf("已确认快照缺少目录页 %s/%d", folderID, offset)
				}
			} else if hasFirstPage && !firstPageUsed && firstPage.Page != nil && firstPage.ShareCode == share.Code && firstPage.CID == folderID && offset == 0 {
				page, firstPageUsed = firstPage.Page, true
			} else {
				page, err = g.Client.List(ctx, share, folderID, offset, cookie)
			}
			if err != nil {
				return fmt.Errorf("读取分享目录: %w", err)
			}
			if page == nil || page.Count < 0 {
				return fmt.Errorf("115 返回了无效的分享分页")
			}
			if len(page.Files) == 0 && offset < page.Count {
				return fmt.Errorf("分享分页不完整，请重试")
			}
			reportGeneration(ctx, "scanning", fmt.Sprintf("读取分享目录第 %d 页，本页 %d 项", pages, len(page.Files)))
			var pending []pageItem
			for _, file := range page.Files {
				if err := ctx.Err(); err != nil {
					return err
				}
				entries++
				if entries > maxEntries {
					return fmt.Errorf("%w：分享超过 %d 个条目，请缩小生成范围", errShareRange, maxEntries)
				}
				key := strconv.FormatBool(file.Directory) + ":" + file.ID
				if file.ID == "" || seen[key] {
					return fmt.Errorf("分享文件列表存在空 ID 或重复条目，请重试")
				}
				seen[key] = true
				selected := true
				if scoped && depth == 0 {
					_, selected = selectedRoots[file.ID]
					if selected {
						selectedRoots[file.ID] = true
					}
				}
				isMetadata := !file.Directory && metadataExtensions[strings.ToLower(path.Ext(file.Name))]
				if !file.Directory && !isMetadata && (!extensions[strings.ToLower(path.Ext(file.Name))] || file.Size < input.MinSizeMB*(1<<20)) {
					if selected {
						result.Skipped++
					}
					filteredDetails++
					if filteredDetails <= 100 {
						logGeneration(ctx, "DEBUG", "按后缀或大小过滤："+safeSTRMName(file.Name))
					}
					continue
				}
				if file.Directory && !input.Recursive {
					continue
				}
				var name string
				switch {
				case file.Directory:
					name = safeSTRMName(file.Name)
				case isMetadata:
					name = safeSTRMFileName(file.Name)
				default:
					name = safeSTRMName(strings.TrimSuffix(file.Name, path.Ext(file.Name))) + ".strm"
				}
				relative := path.Join(parent, name)
				// 清洗后同名的文件可能跨页出现，沿用上次序号，避免每次从头查找。
				pathKey := strings.ToLower(relative)
				for suffix := max(2, nextSuffix[pathKey]); usedPaths[strings.ToLower(relative)]; suffix++ {
					ext := path.Ext(name)
					if file.Directory {
						ext = ""
					}
					relative = path.Join(parent, strings.TrimSuffix(name, ext)+" ("+strconv.Itoa(suffix)+")"+ext)
					nextSuffix[pathKey] = suffix + 1
				}
				usedPaths[strings.ToLower(relative)] = true
				// 先为其他来源的同名根条目保留名称，使分来源生成和重试的路径一致。
				if !selected {
					continue
				}
				if file.Directory {
					if streaming {
						pending = append(pending, pageItem{folderID: file.ID, file: GeneratedSTRM{Path: relative}})
					} else if err := walk(file.ID, relative, depth+1); err != nil {
						return err
					}
					continue
				}
				if isMetadata {
					if file.Size > p115.MaxMetadataSize {
						return fmt.Errorf("元数据文件超过 32 MB：%s", safeSTRMName(file.Name))
					}
					result.MetadataFiles = append(result.MetadataFiles, GeneratedMetadata{Path: relative, ID: file.ID, Size: file.Size})
					continue
				}
				if result.FileCount >= maxVideos {
					return fmt.Errorf("%w：单次生成最多支持 %d 个视频，请缩小范围", errShareRange, maxVideos)
				}
				relativeURL, err := strm.SharePath(strm.Share{Code: share.Code, SHA1: file.SHA1, Password: share.Password, FileID: file.ID})
				if err != nil {
					return fmt.Errorf("生成 STRM %s: %w", safeSTRMName(file.Name), err)
				}
				video := GeneratedSTRM{Path: relative, Content: base + relativeURL + "\n"}
				if streaming {
					pending = append(pending, pageItem{file: video, index: result.FileCount})
				}
				result.FileCount++
				if !streaming || result.FileCount <= shareRunCacheMaxFiles {
					result.Files = append(result.Files, video)
				} else {
					result.Files = nil
				}
			}
			offset += len(page.Files)
			hasMore := offset < page.Count
			// 后续页可能包含真实的同名编号视频和字幕，等本目录预留完所有路径再改名。
			if !hasMore {
				pending = append(pending, deferredConflicts...)
			}
			for _, item := range pending {
				if item.folderID != "" {
					if err := walk(item.folderID, item.file.Path, depth+1); err != nil {
						return err
					}
				} else if err := writeVideo(&item.file, hasMore); err == errDeferSTRMConflict {
					deferredConflicts = append(deferredConflicts, item)
				} else if err != nil {
					return err
				} else if result.Files != nil {
					result.Files[item.index] = item.file
				}
			}
			if !hasMore {
				break
			}
		}
		return nil
	}
	if err := walk(cid, "", 0); err != nil {
		if result.Directory != "" {
			return result, err
		}
		return nil, err
	}
	if filteredDetails > 100 {
		logGeneration(ctx, "DEBUG", fmt.Sprintf("按后缀或大小过滤共 %d 项，仅保留前 100 项明细", filteredDetails))
	}
	for _, found := range selectedRoots {
		if !found {
			return nil, fmt.Errorf("新分享缺少本来源的根条目，已停止生成")
		}
	}
	if !streaming {
		for i := range result.Files {
			if err := writeVideo(&result.Files[i], false); err != nil {
				return result, err
			}
		}
	}
	if result.Written == 0 && result.Failed == 0 {
		return nil, ErrNoMedia
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	reportGeneration(ctx, "writing", fmt.Sprintf("STRM 生成完成：新增 %d", result.Written))
	return result, g.copyMetadata(ctx, share, cookie, directory, result, usedPaths)
}

var errDeferSTRMConflict = errors.New("等待当前目录完成分页后再改名")

// writeGeneratedFile 保留内容不同的已有文件；相同内容直接复用，否则选择稳定的数字后缀。
func writeGeneratedFile(ctx context.Context, directory, relative, content string, reserved map[string]bool) (string, bool, error) {
	return writeGeneratedFileWithPolicy(ctx, directory, relative, content, reserved, false)
}

func writeGeneratedFileWithPolicy(ctx context.Context, directory, relative, content string, reserved map[string]bool, deferConflict bool) (string, bool, error) {
	generatedFileWriteMu.Lock()
	defer generatedFileWriteMu.Unlock()
	for suffix := 1; suffix <= 10000; suffix++ {
		candidate := relative
		if suffix > 1 {
			dir, name := path.Split(relative)
			ext := path.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			number := " (" + strconv.Itoa(suffix) + ")"
			// 同批次已编号的文件还可能与磁盘上的文件冲突。
			if budget := 255 - len(number) - len(ext); len(stem) > budget {
				stem = safeSTRMNameWithBudget(stem, budget)
			}
			candidate = dir + stem + number + ext
		}
		if reserved[strings.ToLower(candidate)] {
			continue
		}
		destination := filepath.Join(directory, filepath.FromSlash(candidate))
		info, err := os.Lstat(destination)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := ensureSTRMDirectory(filepath.Dir(destination)); err != nil {
				return "", false, err
			}
			if err := writeSTRM(ctx, destination, content); err != nil {
				return "", false, err
			}
			return candidate, candidate != relative, nil
		case err != nil:
			return "", false, err
		case info.Mode().IsRegular():
			existing, readErr := os.ReadFile(destination)
			if readErr != nil {
				return "", false, readErr
			}
			if string(existing) == content {
				return candidate, candidate != relative, nil
			}
		}
		if deferConflict {
			return "", false, errDeferSTRMConflict
		}
	}
	return "", false, fmt.Errorf("同名输出超过 10000 个：%s", relative)
}

func writeSTRM(ctx context.Context, destination, content string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := os.Lstat(destination); err == nil && info.Mode().IsRegular() {
		existing, readErr := os.ReadFile(destination)
		if readErr == nil && string(existing) == content {
			return nil
		}
	}
	return replaceSTRM(ctx, destination, content)
}

// 先完整写入同目录临时文件，再替换目标，避免截断旧内容。
func replaceSTRM(ctx context.Context, destination, content string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stream, err := os.CreateTemp(filepath.Dir(destination), ".strm-*")
	if err != nil {
		return err
	}
	defer os.Remove(stream.Name())
	defer stream.Close()
	if err := stream.Chmod(0644); err != nil {
		return err
	}
	if _, err := stream.WriteString(content); err != nil {
		return err
	}
	if err := stream.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(stream.Name(), destination)
}

// 配置目录不折叠，兼容旧版允许的 90 个字符和常规文件系统的 255 字节上限。
func validOutputDirSegment(segment string) bool {
	return segment != "" && utf8.ValidString(segment) &&
		(len(segment) <= 255 || utf8.RuneCountInString(segment) <= 90) &&
		cleanSTRMName(segment) == segment
}

// 单独的 "." 表示显式选择媒体库根目录，其他路径按目录段严格校验。
func ResolveOutputDirectory(root, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, `\:`) || strings.HasPrefix(raw, "/") {
		return "", generationInputError("请填写媒体库内的相对目录，例如 strm、strm2 或 strm/电影")
	}
	for _, segment := range strings.Split(raw, "/") {
		if raw == "." {
			break
		}
		if !validOutputDirSegment(segment) {
			return "", generationInputError("目录名称无效，不能包含 ..、空目录段或特殊字符")
		}
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("未配置媒体库根目录")
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("解析媒体库根目录: %w", err)
	}
	directory := filepath.Join(base, filepath.FromSlash(raw))
	relative, err := filepath.Rel(base, directory)
	if err != nil || !filepath.IsLocal(relative) || (relative == "." && raw != ".") {
		return "", generationInputError("生成目录必须位于媒体库根目录内")
	}
	return directory, nil
}

// 逐层检查已有目录，避免分享子目录通过符号链接写到其他位置。
func ensureSTRMDirectory(directory string) error {
	parent := filepath.Dir(directory)
	if parent != directory {
		if err := ensureSTRMDirectory(parent); err != nil {
			return err
		}
	}
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		if createErr := os.Mkdir(directory, 0755); createErr != nil && !errors.Is(createErr, os.ErrExist) {
			return createErr
		}
		info, err = os.Lstat(directory)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目标不是普通目录：%s", directory)
	}
	return nil
}
