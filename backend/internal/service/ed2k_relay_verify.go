package service

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

const relaySourceConflictMessage = "中转文件校验不一致"

func relayDirectory(dir p115.DriveDirectory, a model.ED2KRelayAttempt) bool {
	return organizeID(a.TempDirCID) && a.TempDirCID != "0" && dir.CID == a.TempDirCID && dir.ParentCID == "0" && dir.Name == a.TempDirName &&
		(validShortRelayDirName(dir.Name) || strings.HasPrefix(dir.Name, "Cinema115-ed2k-relay-"))
}
func relayTarget(dir p115.DriveDirectory, j *model.ED2KRelayJob) bool {
	return dir.CID == j.PrimaryTargetCID && (j.PrimaryTargetPath == "" || dir.Path == j.PrimaryTargetPath)
}

func relaySHAAllowed(j *model.ED2KRelayJob, a model.ED2KRelayAttempt, sha string) bool {
	return validMaterialHash(sha) && (j.ExpectedSHA1 == "" || strings.EqualFold(j.ExpectedSHA1, sha)) && (a.ExpectedSHA1 == "" || strings.EqualFold(a.ExpectedSHA1, sha))
}

// 首次取链后填入的哈希只能用于复核，不能当作原先就掌握的内容证据。
func hasPriorRelaySHA(j *model.ED2KRelayJob, a model.ED2KRelayAttempt) bool {
	return validMaterialHash(j.ExpectedSHA1) || validMaterialHash(a.ExpectedSHA1) && (a.TempFileID == "" || a.MatchedBySHA1)
}

// 旧任务只记录了去空格标记，新任务保留同一哈希对应的实际离线名。
func relayOfflineNameMatches(name string, a model.ED2KRelayAttempt, actual string) bool {
	return actual == name || a.TaskStrippedSpaces && actual == relayNormalizedFileName(name) ||
		a.OfflineName != "" && (actual == a.OfflineName || actual == relayNormalizedFileName(a.OfflineName))
}

func directoryResultMatches(j *model.ED2KRelayJob, a model.ED2KRelayAttempt, f p115.ShareFile, fresh bool) bool {
	if f.Directory || !organizeID(f.ID) || f.ID == "0" || f.Size != j.Size {
		return false
	}
	if (a.ExpectedSHA1 != "" || j.ExpectedSHA1 != "") && !relaySHAAllowed(j, a, f.SHA1) {
		return false
	}
	return hasPriorRelaySHA(j, a) || a.ResultID != "" && fresh && (f.ID == a.TempFileID || relayOfflineNameMatches(j.Name, a, f.Name))
}

func (s *ED2KRelayService) resultChild(ctx context.Context, parent string, entry p115.ShareFile, cookie string) (p115.ShareFile, bool, error) {
	if !entry.Directory || !organizeID(entry.ID) || entry.ID == "0" || entry.ID == parent {
		return p115.ShareFile{}, false, nil
	}
	child, rows, err := s.drive.ReadDirectoryFiles(ctx, entry.ID, cookie)
	if err != nil || child.CID != entry.ID || child.ParentCID != parent || child.Name != entry.Name || len(rows) != 1 || rows[0].Directory || rows[0].ID == child.CID || rows[0].ID == parent {
		return p115.ShareFile{}, false, err
	}
	return rows[0], true, nil
}

// 结果编号既可能是文件也可能是结果目录。单任务目录仅接受唯一文件；共享批次目录按结果编号或唯一文件名+大小精确匹配。
func (s *ED2KRelayService) relayFile(ctx context.Context, j *model.ED2KRelayJob, a model.ED2KRelayAttempt, cookie string) (p115.ShareFile, bool, error) {
	if a.TempDirGroupID != "" {
		return s.relayFileInSharedDir(ctx, j, a, cookie)
	}
	dir, files, err := s.drive.ReadDirectoryFiles(ctx, a.TempDirCID, cookie)
	if err != nil || !relayDirectory(dir, a) || len(files) != 1 {
		return p115.ShareFile{}, false, err
	}
	return s.verifyRelayEntry(ctx, j, a, dir, files[0], true, cookie)
}

func (s *ED2KRelayService) relayFileInSharedDir(ctx context.Context, j *model.ED2KRelayJob, a model.ED2KRelayAttempt, cookie string) (p115.ShareFile, bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		dir, files, err := s.readSharedDirFiles(ctx, a.ExecutorUID, a.TempDirCID, cookie, attempt > 0)
		if err != nil {
			return p115.ShareFile{}, false, err
		}
		if !relayDirectory(dir, a) {
			return p115.ShareFile{}, false, nil
		}
		var matches []p115.ShareFile
		if a.ResultID != "" && a.ResultID != a.TempDirCID {
			for _, f := range files {
				if f.ID == a.ResultID {
					matches = append(matches, f)
				}
			}
		} else {
			priorSHA := hasPriorRelaySHA(j, a)
			for _, f := range files {
				if f.Directory || !organizeID(f.ID) || f.ID == "0" || f.ID == a.TempDirCID || f.Size != j.Size {
					continue
				}
				if priorSHA && f.SHA1 != "" {
					if !relaySHAAllowed(j, a, f.SHA1) {
						continue
					}
				} else if !relayOfflineNameMatches(j.Name, a, f.Name) {
					continue
				}
				matches = append(matches, f)
			}
		}
		if len(matches) == 0 && attempt == 0 {
			// 短时缓存可能尚未包含刚落盘的新文件，穿透强制重读一次。
			continue
		}
		if len(matches) == 0 && len(files) == 1 && a.ResultID == a.TempDirCID {
			return s.verifyRelayEntry(ctx, j, a, dir, files[0], true, cookie)
		}
		if len(matches) != 1 {
			return p115.ShareFile{}, false, nil
		}
		f := matches[0]
		// 即使文件名与链接一致，也可能是同组其他任务的落盘文件。
		if a.ResultID == dir.CID && !hasPriorRelaySHA(j, a) {
			jobs, err := s.store.ListED2KRelayJobsByDirGroup(ctx, a.TempDirGroupID)
			if err != nil {
				return p115.ShareFile{}, false, err
			}
			for _, other := range jobs {
				if other.ID == j.ID {
					continue
				}
				resultID := other.Attempt.ResultID
				if other.Attempt.TempFileID == f.ID || resultID != "" && resultID != dir.CID && resultID == f.ID ||
					other.Size == f.Size && relayOfflineNameMatches(other.Name, other.Attempt, f.Name) {
					return p115.ShareFile{}, false, nil
				}
			}
		}
		return s.verifyRelayEntry(ctx, j, a, dir, f, false, cookie)
	}
	return p115.ShareFile{}, false, nil
}

func (s *ED2KRelayService) verifyRelayEntry(ctx context.Context, j *model.ED2KRelayJob, a model.ED2KRelayAttempt, dir p115.DriveDirectory, entry p115.ShareFile, soleFile bool, cookie string) (p115.ShareFile, bool, error) {
	parent := dir.CID
	if entry.Directory {
		if a.ResultID != entry.ID || !organizeID(entry.ID) || entry.ID == "0" || entry.ID == a.TempDirCID {
			return p115.ShareFile{}, false, nil
		}
		child, ok, err := s.resultChild(ctx, dir.CID, entry, cookie)
		if err != nil || !ok {
			return p115.ShareFile{}, false, err
		}
		entry, parent = child, entry.ID
	} else if a.ResultID != "" && a.ResultID != a.TempDirCID && a.ResultID != entry.ID {
		return p115.ShareFile{}, false, nil
	}
	if entry.Directory || !organizeID(entry.ID) || entry.ID == "0" || entry.ID == a.TempDirCID || entry.Size != j.Size || entry.PickCode == "" ||
		a.TempFileID != "" && (a.TempFileID != entry.ID || a.TempPickCode != entry.PickCode) {
		return p115.ShareFile{}, false, nil
	}
	// 只有列表缺失哈希时才按唯一叶子精查，不用精查覆盖畸形或冲突的列表证据。
	if entry.SHA1 == "" && (a.ExpectedSHA1 != "" || j.ExpectedSHA1 != "") {
		actual, err := s.drive.RelayFileInfo(ctx, entry.ID, cookie)
		if err != nil {
			return p115.ShareFile{}, false, err
		}
		if actual.ID != entry.ID || actual.CID != parent || actual.Size != entry.Size || actual.PickCode != entry.PickCode || !validMaterialHash(actual.SHA1) {
			return p115.ShareFile{}, false, p115.ErrInstantSourceConflict
		}
		entry.SHA1 = actual.SHA1
	}
	if entry.SHA1 != "" && !relaySHAAllowed(j, a, entry.SHA1) {
		return p115.ShareFile{}, false, p115.ErrInstantSourceConflict
	}
	fresh := a.FreshDirectory && a.TargetWasEmpty
	// 复用目录仅能认领提交前确认不存在的链接名，不能凭任意离线别名或唯一等大文件认领。
	absent := a.TempDirGroupID != "" && a.TargetNameAbsent && a.ResultID == dir.CID && relayLinkNameMatches(j.Name, entry.Name)
	if a.ResultID != entry.ID && !absent && !directoryResultMatches(j, a, entry, fresh) {
		// 旧任务可能没有记录落盘名。只有独占的新建空目录才能按唯一等大、同后缀文件认领。
		if !soleFile || !fresh || a.ResultID != a.TempDirCID || !strings.EqualFold(path.Ext(entry.Name), path.Ext(j.Name)) {
			return p115.ShareFile{}, false, nil
		}
		if a.TempDirGroupID != "" {
			jobs, err := s.store.ListED2KRelayJobsByDirGroup(ctx, a.TempDirGroupID)
			if err != nil || len(jobs) != 1 || jobs[0].ID != j.ID {
				return p115.ShareFile{}, false, err
			}
		}
	}
	return entry, true, nil
}

// 仅使用本轮开始时冻结的管理员共享副本。二次校验沿用播放的限时、轮换和身份验证。
func (s *ED2KRelayService) instantSource(j *model.ED2KRelayJob, primary P115Account) *p115.DownloadInfo {
	sha := j.Attempt.ExpectedSHA1
	reader, ok := s.cache.client.(playbackRangeClient)
	if !ok || s.effectivePolicy(j) == "primary_only" {
		return nil
	}
	entries := s.cache.entriesByHash(sha)
	grants := make(map[string]uint64)
	sel := &PlaybackCacheSelection{uid: primary.UID}
	accounts := s.members.accounts
	for _, v := range s.members.AccountOptions() {
		a, err := accounts.Get(v.ID)
		if err == nil && v.ED2KRelayEnabled && v.ED2KRelayEligible && v.Revision == a.Revision && v.UID == a.UID && relayAdmin(a) && a.UID != primary.UID {
			sel.donors = append(sel.donors, a)
			grants[a.ID] = v.relayGrant
		}
	}
	m := PlaybackMaterial{SHA1: sha, Name: j.Name, Size: j.Size}
	if len(s.cache.donorCandidates(sel, entries, m)) == 0 {
		return nil
	}
	info := &p115.DownloadInfo{SHA1: sha, Name: j.Name, Size: j.Size}
	info.CheckInstantAuthorization = func() error {
		if s.effectivePolicy(j) == "primary_only" {
			return ErrAccountChanged
		}
		for _, donor := range sel.donors {
			current, err := accounts.Get(donor.ID)
			if err != nil || current.UID != donor.UID || ed2kCredentialScope(current) != ed2kCredentialScope(donor) {
				return ErrAccountChanged
			}
			var v PoolAccountView
			s.members.relayView(&v, current, primary)
			if !v.ED2KRelayEnabled || !v.ED2KRelayEligible || v.relayGrant != grants[donor.ID] {
				return ErrAccountChanged
			}
		}
		return nil
	}
	info.ResolveRangeSHA1 = func(ctx context.Context, start, end int64) (string, error) {
		if start < 0 || end < start || end >= m.Size || end-start+1 > p115.MaxInstantRangeBytes {
			return "", p115.ErrPlaybackRangeUnavailable
		}
		hash, err := s.cache.readPlaybackMaterialRange(ctx, reader, sel, entries, m, start, end)
		if err != nil {
			return "", p115.ErrPlaybackRangeUnavailable
		}
		return hash, nil
	}
	return info
}

func (s *ED2KRelayService) verifyRelay(ctx context.Context, j *model.ED2KRelayJob, account, primary P115Account) error {
	a := &j.Attempt
	f, matched, err := s.relayFile(ctx, j, *a, account.Cookie)
	if errors.Is(err, p115.ErrInstantSourceConflict) {
		return s.attention(ctx, j, relaySourceConflictMessage)
	}
	if err != nil {
		return s.advance(ctx, j, j.Stage, "等待中转文件落盘", 15*time.Second)
	}
	if !matched {
		if a.ResultID == a.TempDirCID && !hasPriorRelaySHA(j, *a) && (!a.FreshDirectory || !a.TargetWasEmpty) {
			return s.attention(ctx, j, "缺少本次新建空目录的记录，请人工核对原离线文件，未交付或删除")
		}
		return s.attention(ctx, j, "中转目录或文件身份不符")
	}
	if err := s.settleRelayQuota(ctx, j, account); err != nil {
		return err
	}
	if !s.authorized(j, account) {
		return s.attention(ctx, j, "中转授权或策略已变化，已停止取链")
	}
	// 列表已给出可靠哈希时，只有二次校验才取链。直链仅留在本轮回调内。
	var source *p115.DownloadInfo
	if f.SHA1 == "" {
		source, err = s.drive.PickCodeInstantInfo(ctx, f.PickCode, account.Cookie)
		if errors.Is(err, p115.ErrInstantSourceConflict) {
			return s.attention(ctx, j, relaySourceConflictMessage)
		}
		if err != nil {
			return s.advance(ctx, j, j.Stage, "等待核验中转文件", 15*time.Second)
		}
		if source == nil || source.FileID != f.ID || source.Size != j.Size {
			return s.attention(ctx, j, relaySourceConflictMessage)
		}
		f.SHA1 = source.SHA1
	}
	if !relaySHAAllowed(j, *a, f.SHA1) {
		return s.attention(ctx, j, relaySourceConflictMessage)
	}
	if a.TempFileID == "" {
		a.MatchedBySHA1 = a.ExpectedSHA1 != "" || j.ExpectedSHA1 != ""
	}
	a.TempFileID, a.TempPickCode, a.ExpectedSHA1 = f.ID, f.PickCode, strings.ToUpper(f.SHA1)
	s.track(*j)
	info := &p115.DownloadInfo{FileID: f.ID, Name: j.Name, Size: j.Size, SHA1: a.ExpectedSHA1}
	info.ResolveRangeSHA1 = func(ctx context.Context, start, end int64) (string, error) {
		if start < 0 || end < start || end >= j.Size || end-start+1 > p115.MaxInstantRangeBytes {
			return "", p115.ErrPlaybackRangeUnavailable
		}
		// authorized 同时复核主账号、原执行凭据和逐号授权。
		if !s.authorized(j, account) {
			return "", ErrAccountChanged
		}
		if source == nil {
			link, err := s.drive.PickCodeInstantInfo(ctx, f.PickCode, account.Cookie)
			if err != nil {
				return "", err
			}
			source = link
		}
		if source == nil || source.FileID != f.ID || source.Size != j.Size || !strings.EqualFold(source.SHA1, info.SHA1) {
			return "", p115.ErrInstantSourceConflict
		}
		if !s.authorized(j, account) {
			return "", ErrAccountChanged
		}
		return s.drive.PlaybackRangeSHA1(ctx, source, start, end)
	}
	return s.upload(ctx, j, primary, info)
}

func (s *ED2KRelayService) upload(ctx context.Context, j *model.ED2KRelayJob, primary P115Account, info *p115.DownloadInfo) error {
	if ok, err := s.checkRelayHash(ctx, j); !ok {
		return err
	}
	if info != nil && (info.Size != j.Size || !relaySHAAllowed(j, j.Attempt, info.SHA1)) {
		return s.attention(ctx, j, "秒传来源与原资源不一致")
	}
	release, err := s.cache.acquirePlayback(ctx, primary.UID)
	if err != nil {
		return err
	}
	released := false
	unlock := func() {
		if !released {
			release()
			released = true
		}
	}
	defer unlock()
	dir, files, err := s.readPrimaryTargetFiles(ctx, primary, j.PrimaryTargetCID, false)
	if err != nil {
		return s.advance(ctx, j, j.Stage, "等待核对主目录", 10*time.Second)
	}
	if !relayTarget(dir, j) {
		s.invalidatePrimaryTargetCache(primary, j.PrimaryTargetCID)
		dir, files, err = s.readPrimaryTargetFiles(ctx, primary, j.PrimaryTargetCID, true)
		if err != nil {
			return s.advance(ctx, j, j.Stage, "等待核对主目录", 10*time.Second)
		}
		if !relayTarget(dir, j) {
			return s.attention(ctx, j, "目标目录身份不符")
		}
	}
	for _, f := range files {
		if f.Name == j.Name {
			if !f.Directory && f.Size == j.Size && strings.EqualFold(f.SHA1, j.Attempt.ExpectedSHA1) {
				return s.verifyPrimary(ctx, j, primary, &relayListing{dir, files})
			}
			// 若命中同名冲突，强制刷新一次主目录列表以排除过时缓存。
			s.invalidatePrimaryTargetCache(primary, j.PrimaryTargetCID)
			freshDir, freshFiles, freshErr := s.readPrimaryTargetFiles(ctx, primary, j.PrimaryTargetCID, true)
			if freshErr != nil {
				return s.advance(ctx, j, j.Stage, "等待核对主目录", 10*time.Second)
			}
			if !relayTarget(freshDir, j) {
				return s.attention(ctx, j, "目标目录身份不符")
			}
			dir, files = freshDir, freshFiles
			for _, ff := range files {
				if ff.Name == j.Name {
					if !ff.Directory && ff.Size == j.Size && strings.EqualFold(ff.SHA1, j.Attempt.ExpectedSHA1) {
						return s.verifyPrimary(ctx, j, primary, &relayListing{dir, files})
					}
					return s.attention(ctx, j, "目标目录存在同名冲突")
				}
			}
			break
		}
	}
	if info == nil {
		info = s.instantSource(j, primary)
		if info == nil {
			return s.advance(ctx, j, "select_account", "未找到可用校验来源", 0)
		}
	}
	checkDonors := info.CheckInstantAuthorization
	info.CheckInstantAuthorization = func() error {
		if j.SourceModule == "ed2k_strm" && j.ExpectedSHA1 == "" {
			if err := s.store.BindSTRMRelaySHA1(ctx, j); err != nil || !relaySHAAllowed(j, j.Attempt, info.SHA1) {
				return ErrAccountChanged
			}
		}
		if _, ok := s.primary(j); !ok || s.effectivePolicy(j) == "conflict" {
			return ErrAccountChanged
		}
		if j.Attempt.ExecutorKind == "pool" {
			a, ok := s.executor(j.Attempt)
			if !ok || !s.authorized(j, a) {
				return ErrAccountChanged
			}
		}
		if checkDonors != nil {
			return checkDonors()
		}
		return nil
	}
	if info.ResolveRangeSHA1 != nil {
		resolve := info.ResolveRangeSHA1
		info.ResolveRangeSHA1 = func(rctx context.Context, start, end int64) (string, error) {
			// 小号取链与 CDN 片段读取不写入主账号，释放主账号写锁让另一路流水线推进。
			unlock()
			hash, rerr := resolve(rctx, start, end)
			if rerr != nil {
				return "", rerr
			}
			// 二次 initupload 写入主账号前重新获取写锁，严格保持主账号目标写入按 UID 串行。
			reacquire, aerr := s.cache.acquirePlayback(rctx, primary.UID)
			if aerr != nil {
				return "", p115.ErrPlaybackRangeUnavailable
			}
			release, released = reacquire, false
			return hash, nil
		}
	}
	if info.CheckInstantAuthorization() != nil {
		return s.attention(ctx, j, "中转凭据或授权已变化，未秒传")
	}
	retryStage := j.Stage
	if err := s.advance(ctx, j, "instant_upload", "正在向主账号秒传", 0); err != nil {
		return err
	}
	result, err := s.drive.UploadRelay(ctx, info, primary.ID, j.PrimaryTargetCID, primary.Cookie)
	if ctx.Err() != nil {
		// 外层超时不应抹掉客户端已经确认的未写入结论。
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	}
	// 挑战阶段的身份冲突也带有未提交标记，不能按瞬时读失败重投。
	if errors.Is(err, p115.ErrInstantSourceConflict) {
		return s.attention(ctx, j, relaySourceConflictMessage)
	}
	if errors.Is(err, ErrAccountChanged) {
		j.Stage = retryStage
		return s.attention(ctx, j, "中转凭据或授权已变化，已停止秒传")
	}
	if j.Attempt.ExecutorKind == "instant" && errors.Is(err, p115.ErrPlaybackRangeUnavailable) {
		return s.advance(ctx, j, "select_account", "校验来源不可用，等待离线处理", 0)
	}
	var deferred *p115.CloudRequestDeferredError
	if !errors.Is(err, p115.ErrInstantUncertain) && (errors.As(err, &deferred) || errors.Is(err, p115.ErrRateQueueFull) || errors.Is(err, p115.ErrInstantNotSubmitted) || errors.Is(err, p115.ErrPlaybackRangeUnavailable)) {
		return s.advance(ctx, j, retryStage, "秒传预检或片段读取未完成，稍后重试", 15*time.Second)
	}
	if errors.Is(err, p115.ErrInstantUnsupported) {
		j.Status = "failed"
		queueRelayCleanup(j)
		return s.advance(ctx, j, "instant_upload", "115 要求普通上传，已停止", 0)
	}
	if err == nil && result != nil {
		j.Attempt.ReceiptPickCode = result.PickCode
		if organizeID(result.FileID) && result.FileID != "0" {
			j.Attempt.ReceiptID = result.FileID
			j.Stage, j.Message = "primary_verify", "正在核验主账号落盘"
			// 写入回执已返回，只读精查前释放主账号写锁。
			unlock()
			// verifyPrimary 在精查前将回执与检查次数一并落盘。
			return s.verifyPrimary(ctx, j, primary, &relayListing{dir: dir})
		}
	}
	// 无确定文件回执时立即使主目录缓存失效，以便下次核对直接读取最新列表。
	s.invalidatePrimaryTargetCache(primary, j.PrimaryTargetCID)
	// 结果不明也只精查目标目录。重启恢复不得重复写入。
	return s.advance(ctx, j, "primary_verify", "正在核验主账号落盘", 0)
}

// 只可在本轮持有主账号写锁期间复用，恢复时一律重新核对。
type relayListing struct {
	dir   p115.DriveDirectory
	files []p115.ShareFile
}

func (s *ED2KRelayService) verifyPrimary(ctx context.Context, j *model.ED2KRelayJob, primary P115Account, listed *relayListing) error {
	// 旧检查点可能只凭同名取过链。事后得到的哈希不能补作离线任务的关联证据。
	a := j.Attempt
	if a.ExecutorKind == "pool" && !hasPriorRelaySHA(j, a) &&
		(a.ResultID == "" || a.TempFileID == "" || a.ResultID != a.TempFileID && !(a.FreshDirectory && a.TargetWasEmpty) &&
			!(a.TempDirGroupID != "" && a.TargetNameAbsent && a.ResultID == a.TempDirCID)) {
		return s.attention(ctx, j, "原中转文件缺少独立关联证据，请人工核对")
	}
	// 即使精查请求超时也留下次数，重启不能把未知写入变成无限等待或再次投递。
	if j.Attempt.VerifyChecks >= 8 {
		return s.attention(ctx, j, "主账号落盘多次核对未确认，请人工核对原任务")
	}
	j.Attempt.VerifyChecks++
	if err := s.save(ctx, j); err != nil {
		return err
	}
	var dir p115.DriveDirectory
	var files []p115.ShareFile
	var err error
	if a.ReceiptID != "" && (a.ExecutorKind == "primary" || !organizeID(a.ReceiptID) || a.ReceiptID == "0" || a.ReceiptID == j.PrimaryTargetCID || !validMaterialHash(a.ExpectedSHA1)) {
		return s.attention(ctx, j, "主账号秒传回执无效")
	}
	switch {
	case listed != nil:
		dir, files = listed.dir, listed.files
	case a.ReceiptID != "":
		dir, err = s.drive.ReadDirectory(ctx, j.PrimaryTargetCID, primary.Cookie)
	default:
		dir, files, err = s.drive.ReadDirectoryFiles(ctx, j.PrimaryTargetCID, primary.Cookie)
	}
	if err != nil {
		return s.advance(ctx, j, "primary_verify", "等待核对主目录", 15*time.Second)
	}
	if !relayTarget(dir, j) {
		return s.attention(ctx, j, "主目录身份不符")
	}
	if ok, err := s.checkRelayHash(ctx, j); !ok {
		return err
	}
	var match p115.ShareFile
	parent := dir.CID
	// 主目录通常是复用目录，不能仅凭同名认领；本次在空目标内生成的结果子目录除外。
	if a.ReceiptID != "" {
		match = p115.ShareFile{ID: a.ReceiptID, Name: j.Name}
	} else if a.ExecutorKind == "primary" && a.ResultID == dir.CID {
		matches := make([]p115.ShareFile, 0, 1)
		for _, f := range files {
			if f.Directory || f.ID == "0" || f.ID == dir.CID || !organizeID(f.ID) || f.Size != j.Size || !relayOfflineNameMatches(j.Name, a, f.Name) {
				continue
			}
			if hasPriorRelaySHA(j, a) {
				if relaySHAAllowed(j, a, f.SHA1) {
					matches = append(matches, f)
				}
			} else if a.TargetWasEmpty || a.TargetNameAbsent && relayLinkNameMatches(j.Name, f.Name) {
				// 非空目录在提交前只排查过链接名及其去空格名。
				matches = append(matches, f)
			}
		}
		if len(matches) != 1 {
			return s.attention(ctx, j, "主目录结果缺少唯一文件或独立关联证据")
		}
		match = matches[0]
	} else if a.ExecutorKind == "primary" && a.ResultID == "" {
		if len(files) != 1 || files[0].ID == dir.CID || !directoryResultMatches(j, a, files[0], a.FreshDirectory && a.TargetWasEmpty) {
			return s.attention(ctx, j, "主目录结果缺少唯一文件或独立关联证据")
		}
		match = files[0]
	} else {
		for _, f := range files {
			if a.ExecutorKind == "primary" && f.ID == a.ResultID && f.Directory {
				child, ok, err := s.resultChild(ctx, dir.CID, f, primary.Cookie)
				if err != nil {
					return s.advance(ctx, j, "primary_verify", "等待核对主账号结果目录", 15*time.Second)
				}
				if !ok || match.ID != "" || !directoryResultMatches(j, a, child, a.TargetWasEmpty) {
					return s.attention(ctx, j, "主账号结果目录归属或文件身份不符")
				}
				match, parent = child, f.ID
				continue
			}
			if a.ExecutorKind == "primary" && f.ID != a.ResultID || a.ExecutorKind != "primary" && f.Name != j.Name {
				continue
			}
			if match.ID != "" || f.Directory || f.Size != j.Size || !organizeID(f.ID) || f.ID == "0" || f.ID == dir.CID {
				return s.attention(ctx, j, "主目录文件身份或数量不符")
			}
			match = f
		}
	}
	if match.ID == "" {
		return s.advance(ctx, j, "primary_verify", "等待主账号文件落盘", 15*time.Second)
	}
	actual, err := s.drive.RelayFileInfo(ctx, match.ID, primary.Cookie)
	if err != nil {
		return s.advance(ctx, j, "primary_verify", "等待精查主文件", 15*time.Second)
	}
	if ok, err := s.checkRelayHash(ctx, j); !ok {
		return err
	}
	if actual.ID != match.ID || actual.CID != parent || actual.Size != j.Size || actual.Name != match.Name || actual.PickCode == "" || match.PickCode != "" && actual.PickCode != match.PickCode || a.ReceiptPickCode != "" && actual.PickCode != a.ReceiptPickCode || !relaySHAAllowed(j, a, actual.SHA1) || match.SHA1 != "" && !strings.EqualFold(match.SHA1, actual.SHA1) {
		return s.attention(ctx, j, "主账号落盘文件核验失败")
	}
	if _, ok := s.primary(j); !ok {
		return s.attention(ctx, j, "主账号凭据已变化")
	}
	j.DeliveredFileID, j.DeliveredParentCID, j.DeliveredPickCode, j.DeliveredName, j.DeliveredSHA1 = actual.ID, actual.CID, actual.PickCode, actual.Name, strings.ToUpper(actual.SHA1)
	j.Status = "completed"
	// 只有 upload 传入本轮列表时才持有主账号写锁，恢复核对不回写缓存。
	if listed != nil {
		s.recordPrimaryTargetFile(primary, actual.CID, p115.ShareFile{ID: actual.ID, Name: actual.Name, Size: actual.Size, SHA1: j.DeliveredSHA1, PickCode: actual.PickCode})
	}
	queueRelayCleanup(j)
	return s.advance(ctx, j, "completed", "主账号文件已核验", 0)
}
