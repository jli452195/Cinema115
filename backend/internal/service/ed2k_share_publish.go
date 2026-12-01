package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/strm"
)

var ErrED2KShareCreationUncertain = errors.New("创建 115 分享的结果未确认，请核对分享记录")
var errED2KSharePublishRootRead = errors.New("未能核对本批次的 115 工作目录")

type ed2kSharePublishRootReader interface {
	ReadDirectoryFiles(context.Context, string, string) (p115.DriveDirectory, []p115.ShareFile, error)
}

type ED2KSharePublishMember struct {
	DirectoryName string
	DirectoryID   string
	File          p115.ShareFile
}

type ED2KSharePublishInput struct {
	Account       P115Account `json:"-"`
	DirectoryID   string
	DirectoryName string
	Members       []ED2KSharePublishMember
	Settings      AutomationSettings
}

// ED2KSharePublishState 记录一次分享的写入意图、回执和已确认的公开提取码。
type ED2KSharePublishState struct {
	Attempted  bool   `json:"attempted,omitempty"`
	Code       string `json:"code,omitempty"`
	Password   string `json:"password,omitempty"`
	Configured bool   `json:"configured,omitempty"`
}

func (s ED2KSharePublishState) URL() string {
	if !s.Configured || s.Code == "" || s.Password == "" {
		return ""
	}
	return "https://115cdn.com/s/" + url.PathEscape(s.Code) + "?password=" + url.QueryEscape(s.Password)
}

// PublishED2KShare 由持有批次执行权的调用方推进。先保存远端写入意图，再以原分享生成本地文件。
func (s *ShareTasks) PublishED2KShare(ctx context.Context, in ED2KSharePublishInput, state *ED2KSharePublishState, checkpoint func(context.Context, ED2KSharePublishState) error) (*GenerationResult, error) {
	if s == nil || s.OwnClient == nil || s.Generator == nil || s.Settings == nil || state == nil || checkpoint == nil {
		return nil, errors.New("ED2K 分享 STRM 服务尚未初始化")
	}
	if state.Attempted && state.Code == "" {
		return nil, ErrED2KShareCreationUncertain
	}
	if !state.Attempted && (state.Code != "" || state.Configured) {
		return nil, generationInputError("已保存的 ED2K 分享状态不完整，请核对原任务")
	}
	if in.Account.ID == "" || !in.Account.Primary || in.Settings.AccountID != in.Account.ID {
		return nil, generationInputError("ED2K 分享的主账号与任务快照不一致")
	}
	cookie := in.Account.Cookie
	uid := p115.CookieUserID(cookie)
	if uid == "" || uid != p115.CookieUserID("UID="+in.Account.UID) {
		return nil, generationInputError("ED2K 分享的主账号 UID 无法核验")
	}
	ctx = context.WithValue(ctx, automationContextKey{}, in.Settings)
	ctx = context.WithValue(ctx, generationCookieKey{}, cookie)
	ctx = context.WithValue(ctx, generationAccountCheckKey{}, func() error {
		if s.AccountCookie != nil && s.AccountCookie(in.Account.ID) != cookie {
			return generationInputError("ED2K 分享的原主账号凭据已变更，请核对原任务")
		}
		return nil
	})
	if err := checkGenerationAccount(ctx); err != nil {
		return nil, err
	}
	input := in.Settings.Generation
	input.Mode, input.URL, input.Password, input.CID, input.SharePath = "direct", "", "", "0", ""
	if err := ValidateGenerationOptions(s.Settings.root, input); err != nil {
		return nil, err
	}
	if err := validateED2KShareMembers(in.DirectoryID, in.Members, input); err != nil {
		return nil, err
	}
	if state.Code == "" {
		if err := s.createED2KShare(ctx, in, state, checkpoint); err != nil {
			return nil, err
		}
	}
	if !sharePasswordPattern.MatchString(state.Password) {
		return nil, generationInputError("已保存的 ED2K 分享提取码无效，请核对原分享")
	}
	share := &p115.ShareInfo{Code: state.Code, Password: state.Password}
	if !state.Configured {
		if err := checkGenerationAccount(ctx); err != nil {
			return nil, err
		}
		reportGeneration(ctx, "sharing", "正在确认 115 分享的提取码和有效期")
		if err := s.OwnClient.ConfigureShare(ctx, share, state.Password, cookie); err != nil {
			return nil, fmt.Errorf("设置 ED2K 分享的有效期和提取码: %w", err)
		}
		next := *state
		next.Configured = true
		if err := saveED2KShareReceipt(ctx, state, next, checkpoint); err != nil {
			return nil, fmt.Errorf("保存 ED2K 分享设置回执: %w", err)
		}
	}
	if err := checkGenerationAccount(ctx); err != nil {
		return nil, err
	}
	share.URL = state.URL()
	_, snapshot, err := captureShareSnapshot(ctx, s.OwnClient, share, "0", cookie)
	if err != nil {
		return nil, err
	}
	files, err := exactED2KShareSnapshot(snapshot, in.Members, uid)
	if err != nil {
		return nil, err
	}
	// 使用已核验的分享条目，并按原提交顺序生成，重试时同名文件仍分配到原路径。
	rootPage := &p115.SharePage{Files: files, Count: len(files)}
	snapshot.Roots, snapshot.Files = files, files
	snapshot.Pages = map[generationSnapshotPageKey]*p115.SharePage{{CID: "0"}: rootPage}
	ctx = context.WithValue(ctx, generationSnapshotKey{}, snapshot)
	if err := checkGenerationAccount(ctx); err != nil {
		return nil, err
	}
	input.URL, input.Password = share.URL, share.Password
	result, err := s.Generator.Generate(WithGenerationSource(ctx, "ED2K 分享 STRM"), input)
	if result != nil {
		result.ReshareURL = share.URL
	}
	if err != nil {
		return result, err
	}
	if result == nil || result.Written != len(in.Members) || result.Failed != 0 || result.MetadataFailed != 0 {
		return result, errors.New("ED2K 分享 STRM 尚未全部生成，可继续使用本次分享重试")
	}
	return result, nil
}

func validateED2KShareMembers(cid string, members []ED2KSharePublishMember, input GenerateInput) error {
	if !organizeID(cid) || cid == "0" || len(members) == 0 || len(members) > MaxED2KShareLinks {
		return generationInputError(fmt.Sprintf("ED2K 分享须包含有效的任务目录，以及 1 至 %d 个视频", MaxED2KShareLinks))
	}
	directories := make(map[string]bool, len(members))
	directoryNames := make(map[string]bool, len(members))
	files := make(map[string]bool, len(members))
	for _, member := range members {
		file := member.File
		if !organizeID(member.DirectoryID) || member.DirectoryID == "0" || member.DirectoryID == cid || member.DirectoryName == "" || directories[member.DirectoryID] || directoryNames[member.DirectoryName] ||
			!organizeID(file.ID) || file.ID == "0" || files[file.ID] || file.Directory || file.Name == "" || file.Size <= 0 || !validMaterialHash(file.SHA1) {
			return generationInputError("ED2K 分享清单的目录或视频身份无效")
		}
		if !ed2kShareVideoAllowed(input, file.Name, file.Size) {
			return generationInputError("ED2K 视频不符合分享 STRM 的后缀或最小文件大小设置：" + safeSTRMName(file.Name))
		}
		directories[member.DirectoryID], files[file.ID] = true, true
		directoryNames[member.DirectoryName] = true
	}
	return nil
}

func ed2kShareVideoAllowed(input GenerateInput, name string, size int64) bool {
	if input.MinSizeMB < 0 || input.MinSizeMB > 1<<30 || size <= 0 || size < input.MinSizeMB*(1<<20) {
		return false
	}
	extension := strings.TrimPrefix(path.Ext(name), ".")
	if extension == "" {
		return false
	}
	videoExtensions := strings.TrimSpace(input.VideoExtensions)
	if videoExtensions == "" {
		videoExtensions = DefaultVideoExtensions
	}
	for _, ext := range strings.FieldsFunc(videoExtensions, func(r rune) bool { return r == ',' || r == '，' }) {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(ext), "."), extension) {
			return true
		}
	}
	return false
}

func (s *ShareTasks) createED2KShare(ctx context.Context, in ED2KSharePublishInput, state *ED2KSharePublishState, checkpoint func(context.Context, ED2KSharePublishState) error) error {
	reportGeneration(ctx, "scanning", "正在核验本批 ED2K 分享文件")
	if in.DirectoryName == "" {
		return generationInputError("缺少本批次的 115 工作目录名称")
	}
	reader, ok := s.OwnClient.(ed2kSharePublishRootReader)
	if !ok {
		return fmt.Errorf("%w：分享服务未提供完整目录读取", errED2KSharePublishRootRead)
	}
	// 以同一个目录快照核对根身份与待分享条目。
	directory, entries, err := reader.ReadDirectoryFiles(ctx, in.DirectoryID, in.Account.Cookie)
	if err != nil {
		return fmt.Errorf("%w: %w", errED2KSharePublishRootRead, ed2kShareDirectoryReadError("核对批次工作目录", err))
	}
	if err := verifyED2KShareDirectory(directory, in.DirectoryID, "0", in.DirectoryName); err != nil {
		return err
	}
	if !matchesED2KShareDirectories(entries, in.Members) {
		return generationInputError("ED2K 分享的选定子目录已变化，未创建分享")
	}
	ids := make([]string, 0, len(in.Members))
	for _, member := range in.Members {
		if err := verifyED2KShareMember(ctx, s.OwnClient, in.Account.Cookie, member); err != nil {
			return err
		}
		ids = append(ids, member.DirectoryID)
	}
	password, err := newSharePassword(in.Settings.FixedSharePassword)
	if err != nil {
		return err
	}
	if !sharePasswordPattern.MatchString(password) {
		return generationInputError("ED2K 分享提取码须为 4 位英文字母或数字")
	}
	if err := checkGenerationAccount(ctx); err != nil {
		return err
	}
	next := ED2KSharePublishState{Attempted: true, Password: password}
	if err := checkpoint(ctx, next); err != nil {
		return fmt.Errorf("保存 ED2K 分享创建意图: %w", err)
	}
	previous := *state
	*state = next
	if err := checkGenerationAccount(ctx); err != nil {
		// 请求尚未发出，仅在确认能保存原状态时允许以后继续创建。
		if saveErr := saveED2KShareReceipt(ctx, state, previous, checkpoint); saveErr != nil {
			return fmt.Errorf("保存未发送的 ED2K 分享状态: %w", saveErr)
		}
		return err
	}
	reportGeneration(ctx, "sharing", "正在创建本批唯一的 115 分享")
	// 分享只选择同一工作目录下已核验的成员目录。排除项和未完成项留在工作目录。
	share, err := s.OwnClient.SendShare(ctx, ids, in.Account.Cookie)
	if err != nil {
		var deferred *p115.CloudRequestDeferredError
		if errors.As(err, &deferred) {
			// 限速在发送前生效，保存撤销意图后允许调度器稍后重新尝试。
			if saveErr := saveED2KShareReceipt(ctx, state, previous, checkpoint); saveErr != nil {
				return fmt.Errorf("保存未发送的 ED2K 分享状态: %w", saveErr)
			}
			return fmt.Errorf("创建 ED2K 分享已延后: %w", err)
		}
		return fmt.Errorf("%w: %w", ErrED2KShareCreationUncertain, err)
	}
	if share == nil {
		return ErrED2KShareCreationUncertain
	}
	file := in.Members[0].File
	if _, err := strm.SharePath(strm.Share{Code: share.Code, Password: password, SHA1: file.SHA1, FileID: file.ID}); err != nil {
		return ErrED2KShareCreationUncertain
	}
	next.Code = share.Code
	if err := saveED2KShareReceipt(ctx, state, next, checkpoint); err != nil {
		return fmt.Errorf("%w，保存分享回执失败: %w", ErrED2KShareCreationUncertain, err)
	}
	return nil
}

func saveED2KShareReceipt(ctx context.Context, state *ED2KSharePublishState, next ED2KSharePublishState, checkpoint func(context.Context, ED2KSharePublishState) error) error {
	// 调用取消时仍保存已收到的远端回执，避免下次只能看到写入意图。
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := checkpoint(saveCtx, next); err != nil {
		return err
	}
	*state = next
	return nil
}

func matchesED2KShareDirectories(entries []p115.ShareFile, members []ED2KSharePublishMember) bool {
	want := make(map[string]string, len(members))
	for _, member := range members {
		want[member.DirectoryID] = member.DirectoryName
	}
	seen := make(map[string]bool, len(members))
	for _, entry := range entries {
		name, ok := want[entry.ID]
		if !ok {
			continue
		}
		if !entry.Directory || entry.Name != name || seen[entry.ID] {
			return false
		}
		seen[entry.ID] = true
	}
	return len(seen) == len(want)
}

func verifyED2KShareMember(ctx context.Context, client drivePageLister, cookie string, member ED2KSharePublishMember) error {
	file, err := readSingleED2KShareFile(member.DirectoryID, func(cid string) (*p115.SharePage, error) {
		return client.DriveFiles(ctx, cid, 0, cookie)
	})
	if err != nil && !errors.Is(err, p115.ErrShareSnapshotPending) {
		return fmt.Errorf("核验 ED2K 分享文件: %w", err)
	}
	if err != nil || file.ID != member.File.ID || ed2kShareIdentity(file) != ed2kShareIdentity(member.File) {
		return generationInputError("ED2K 分享的选定文件已变化，未创建分享")
	}
	return nil
}

func readSingleED2KShareFile(cid string, readPage func(string) (*p115.SharePage, error)) (p115.ShareFile, error) {
	for depth := 0; depth <= 3; depth++ {
		page, err := readPage(cid)
		if err != nil {
			return p115.ShareFile{}, err
		}
		if page == nil || page.Count != 1 || page.Offset != 0 || len(page.Files) != 1 {
			break
		}
		file := page.Files[0]
		if file.ID == "0" || !organizeID(file.ID) {
			break
		}
		if !file.Directory {
			return file, nil
		}
		cid = file.ID
	}
	return p115.ShareFile{}, p115.ErrShareSnapshotPending
}

type ed2kShareFileIdentity struct {
	name, sha1 string
	size       int64
}

func ed2kShareIdentity(file p115.ShareFile) ed2kShareFileIdentity {
	return ed2kShareFileIdentity{name: file.Name, sha1: strings.ToUpper(file.SHA1), size: file.Size}
}

func exactED2KShareSnapshot(snapshot generationSnapshot, members []ED2KSharePublishMember, uid string) ([]p115.ShareFile, error) {
	if len(snapshot.Roots) != len(members) || len(snapshot.Files) != len(members) {
		return nil, p115.ErrShareSnapshotPending
	}
	for _, page := range snapshot.Pages {
		if page.OwnerID != "" && page.OwnerID != uid {
			return nil, generationInputError("115 返回的 ED2K 分享不属于原主账号")
		}
	}
	byName := make(map[string]string, len(members))
	for _, directory := range snapshot.Roots {
		if !directory.Directory || directory.ID == "0" || !organizeID(directory.ID) || byName[directory.Name] != "" {
			return nil, p115.ErrShareSnapshotPending
		}
		byName[directory.Name] = directory.ID
	}
	// 分享响应可能重编目录和视频 ID，按唯一目录名及完整内容身份核验后使用分享实际返回的 ID。
	files := make([]p115.ShareFile, 0, len(members))
	fileIDs := make(map[string]bool, len(members))
	for _, member := range members {
		cid := byName[member.DirectoryName]
		if cid == "" {
			return nil, p115.ErrShareSnapshotPending
		}
		file, err := readSingleED2KShareFile(cid, func(cid string) (*p115.SharePage, error) {
			return snapshot.Pages[generationSnapshotPageKey{CID: cid}], nil
		})
		if err != nil || fileIDs[file.ID] || ed2kShareIdentity(file) != ed2kShareIdentity(member.File) {
			return nil, p115.ErrShareSnapshotPending
		}
		files = append(files, file)
		fileIDs[file.ID] = true
	}
	return files, nil
}
