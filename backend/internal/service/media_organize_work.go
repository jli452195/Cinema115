package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"strm115/backend/internal/client/clouddrive2"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/naming"
)

// 扫描和命名使用同一份模板，模板读取不完整时不复用上次失败。
type mediaScanTemplates map[naming.Kind]naming.Snapshot

func (templates mediaScanTemplates) NamingTemplate(_ context.Context, kind naming.Kind) (naming.Snapshot, error) {
	snapshot, ok := templates[kind]
	if !ok {
		return naming.Snapshot{}, ErrMediaOrganizeInput
	}
	return snapshot, nil
}

func (f *mediaOrganizeFiles) freezeTemplates(ctx context.Context, source NamingTemplates) {
	if source == nil {
		return
	}
	templates := make(mediaScanTemplates, 2)
	for _, kind := range []naming.Kind{naming.Movie, naming.TV} {
		snapshot, err := source.NamingTemplate(ctx, kind)
		if err != nil {
			return
		}
		templates[kind] = snapshot
	}
	raw, err := json.Marshal(templates)
	if err == nil {
		f.templates, f.namingRevision = templates, fmt.Sprintf("%x", sha256.Sum256(raw))
	}
}

func (f *mediaOrganizeFiles) recordFailureTemplates(run *MediaOrganizeRun) {
	for _, entry := range run.Entries {
		if entry.File.MediaType == "video" && entry.Status != "done" && entry.Result != nil && mediaInRunTask(run, entry) {
			entry.Result.NamingRevision = f.namingRevision
		}
	}
}

func (s *MediaOrganizer) process(ctx context.Context, run *MediaOrganizeRun, action string) (processErr error) {
	if err := run.prepareRecognition(); err != nil {
		return err
	}
	ctx = pinNamingRecognition(ctx, run.Recognition)
	if run.RecognitionVersion == "" {
		run.RecognitionVersion = MediaRecognitionPolicyVersion
	}
	if run.RecognitionVersion != MediaRecognitionPolicyVersion {
		return fmt.Errorf("整理识别策略版本不可用，请重新扫描来源目录")
	}
	if err := run.prepareClassification(); err != nil {
		return err
	}
	files, err := s.files(ctx, run.Rule)
	if err != nil {
		return err
	}
	defer files.close()
	files.recognition = run.Recognition
	if action == "auto" || action == "retry" {
		files.freezeTemplates(ctx, s.templates)
	}
	files.scanProgress = func(count int, name string) { s.publishMediaProgress(run, "scanning", name, count, 0) }
	if action == "auto" {
		if (run.Trigger == "schedule" || run.Trigger == "realtime") && (run.Rule.Failure == "" || run.Trigger == "realtime") && files.namingRevision != "" {
			files.filterFailures = func(ctx context.Context, entries []MediaOrganizeEntry) ([]MediaOrganizeEntry, error) {
				return s.skipUnchangedFailures(ctx, files, run, entries)
			}
		}
		defer func() {
			s.publishMediaProgress(run, "cleanup", "", 0, 0)
			if err := ctx.Err(); err != nil {
				processErr = errors.Join(processErr, err)
				return
			}
			// 收尾检查点不能提前发布终态，目录清理结束后再一次性公布完成结果。
			status := run.Status
			run.Status = "running"
			processErr = errors.Join(processErr, s.cleanupEmptyDirectories(ctx, files, run))
			if processErr == nil {
				run.Status = status
				files.recordFailureTemplates(run)
				processErr = s.checkpoint(run)
			}
		}()
	}
	s.bindCD2Checkpoint(files, run)
	if action == "auto" && run.Rule.Storage == "cd2" {
		return s.processCD2Auto(ctx, files, run)
	}
	if action == "auto" && run.Rule.Storage == "115" {
		if _, supported := files.drive.(media115DirectoryDrive); supported {
			return s.process115Auto(ctx, files, run)
		}
	}
	if action == "auto" {
		if err = s.scan(ctx, files, run); err != nil {
			return err
		}
		mediaDiscardOrphanSidecars(files, run, files.scanned)
		if err = files.recheckLocalCompanions(ctx, run); err != nil {
			return err
		}
		if err = s.prepareOrphanCleanup(files, run); err != nil {
			return err
		}
		if run.Rule.Storage == "local" {
			s.localScanSucceeded(run.Rule)
		}
	} else if action == "retry" {
		if err = s.restoreRetryLocations(ctx, files, run); err != nil {
			return err
		}
		if err = s.recognize(ctx, run, nil); err != nil {
			return err
		}
		if err = s.render(ctx, files, run); err != nil {
			return err
		}
	}
	if err = s.execute(ctx, files, run); err != nil {
		return err
	}
	if action == "auto" && len(files.unrelated) > 0 {
		status, message, count := run.Status, run.Message, len(run.Entries)
		run.Status = "running"
		if err = s.cleanup(ctx, files, run); err != nil {
			return err
		}
		run.Status, run.Message = status, message
		cleaned := 0
		for _, e := range run.Entries[count:] {
			if e.Status == "done" {
				cleaned++
			}
		}
		if cleaned > 0 {
			run.Message = fmt.Sprintf("已清理 %d 项（无关文件、未归属字幕与附件及空文件夹）", cleaned)
			if count > 0 {
				run.Message = message + "；" + run.Message
			}
		}
		for _, e := range run.Entries[count:] {
			if e.Result != nil && e.Result.Status == "error" {
				run.Status = "partial"
			}
		}
	}
	if action == "auto" {
		return nil
	}
	files.recordFailureTemplates(run)
	return s.checkpoint(run)
}

func (s *MediaOrganizer) scan(ctx context.Context, files *mediaOrganizeFiles, run *MediaOrganizeRun) error {
	if err := run.prepareRecognition(); err != nil {
		return err
	}
	ctx = pinNamingRecognition(ctx, run.Recognition)
	files.recognition = run.Recognition
	var err error
	run.Status = "scanning"
	s.publishMediaProgress(run, "scanning", "", 0, 0)
	if err = s.checkpoint(run); err != nil {
		return err
	}
	entries, err := files.scan(ctx)
	if err != nil {
		if run.Rule.Storage == "local" {
			return &mediaLocalScanError{err}
		}
		return err
	}
	files.scanned = entries
	mediaAppendScanEntries(run, entries)
	// 扫描完成即公布待处理文件，识别期间无需等待整批查询结束。
	if err = s.checkpoint(run); err != nil {
		return err
	}
	if err = s.recognize(ctx, run, nil); err != nil {
		return err
	}
	if err = s.render(ctx, files, run); err != nil {
		return err
	}
	return nil
}

func mediaGroupIdentityKey(identity mediafacts.Identity) mediafacts.Identity {
	// 电影确认后会清掉预填季号，下一批同名文件仍须复用原分组。
	if !identity.SeasonExplicit && identity.Season == 1 {
		identity.Season = 0
	}
	identity.Name, identity.ParentName = mediafacts.NameKey(identity.Name), mediafacts.NameKey(identity.ParentName)
	identity.ChineseTitle, identity.EnglishTitle = mediafacts.NameKey(identity.ChineseTitle), mediafacts.NameKey(identity.EnglishTitle)
	if identity.ParentName == identity.Name {
		identity.ParentName = ""
	}
	identity.AlternativeName = mediafacts.NameKey(identity.AlternativeName)
	identity.AlternativeChineseTitle = mediafacts.NameKey(identity.AlternativeChineseTitle)
	identity.AlternativeEnglishTitle = mediafacts.NameKey(identity.AlternativeEnglishTitle)
	identity.NameSource, identity.YearSource, identity.KindSource = "", "", ""
	identity.TMDBIDSource, identity.SeasonSource, identity.ContentTypeSource = "", "", ""
	return identity
}

func mediaScanVideoIdentity(identity mediafacts.Identity, file *OrganizeFile, contexts map[string]bool) mediafacts.Identity {
	if !mediaOrganizeHasNumbering(*file) {
		return identity
	}
	identity = mediaResolveEpisodeIdentity(identity, file, contexts)
	if file.Season == 0 {
		identity.Season, identity.SeasonExplicit = 0, true
	}
	if file.Season != 0 && !organizeFileSeason.MatchString(file.Name) {
		file.Season = identity.Season
	}
	return identity
}

func mediaAppendScanEntries(run *MediaOrganizeRun, entries []MediaOrganizeEntry) {
	indices := make(map[mediafacts.Identity]int)
	identities, episodeContexts := mediaScanIdentities(run, entries)
	for i, group := range run.Groups {
		indices[mediaGroupIdentityKey(group.Identity)] = i
	}
	for _, e := range entries {
		if e.File.MediaType != "video" {
			run.Entries = append(run.Entries, e)
			continue
		}
		// 跳过的稳定视频仍参与上面的同目录编号互证，不创建本轮任务。
		if e.Status == "retained" {
			continue
		}
		identity := mediaScanVideoIdentity(identities[e.File.ID], &e.File, episodeContexts)
		key := mediaGroupIdentityKey(identity)
		if !mediaOrganizeHasNumbering(e.File) && identity.Kind == "tv" && organizeSpecialFile.MatchString(e.File.Name) {
			key.Name += ":special"
		}
		if identity.Name == "" && identity.TMDBID == 0 {
			key.Name = e.File.ParentID
		}
		if _, ok := indices[key]; !ok {
			indices[key] = len(run.Groups)
			run.Groups = append(run.Groups, MediaOrganizeGroup{ID: strconv.Itoa(len(run.Groups) + 1), Identity: identity})
		}
		group := &run.Groups[indices[key]]
		group.clearDefaultMovieSeason(&e.File)
		e.Group = group.ID
		run.Entries = append(run.Entries, e)
	}
}

// 电影不沿用扫描时预填的第一季。保留原始季集声明和人工编号，便于后续修正。
func (g *MediaOrganizeGroup) clearDefaultMovieSeason(file *OrganizeFile) {
	if g.Kind != "movie" || g.Identity.SeasonExplicit || file.Season != 1 || mediaOrganizeHasNumbering(*file) {
		return
	}
	file.Season = 0
	if g.Identity.Season == 1 {
		g.Identity.Season = 0
	}
	if g.MatchedSeason != nil && *g.MatchedSeason == 1 {
		g.MatchedSeason = nil
	}
}

// 明确季集约束无类型任务，不能让旧编号失效后的重搜命中电影。
func (g *MediaOrganizeGroup) constrainNumberedKind() {
	g.Identity.KindFromCategory = false
	if g.Identity.Kind == "" {
		g.Identity.Kind = "tv"
	}
}

func (s *MediaOrganizer) recognize(ctx context.Context, run *MediaOrganizeRun, groups []int) error {
	byGroup := make(map[string][]int, len(run.Groups))
	for i, entry := range run.Entries {
		if entry.File.MediaType == "video" && entry.Status != "done" && mediaInRunTask(run, entry) {
			byGroup[entry.Group] = append(byGroup[entry.Group], i)
		}
	}
	if groups == nil {
		groups = make([]int, len(run.Groups))
		for i := range groups {
			groups[i] = i
		}
	}
	for progress, i := range groups {
		if err := s.checkOrganizeStop(run); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if i < 0 || i >= len(run.Groups) {
			return ErrMediaOrganizeInput
		}
		g := &run.Groups[i]
		s.publishMediaProgress(run, "recognizing", g.Identity.Name, progress, len(groups))
		indices := byGroup[g.ID]
		if len(indices) == 0 {
			continue
		}
		if g.TMDBID > 0 {
			for _, index := range indices {
				g.clearDefaultMovieSeason(&run.Entries[index].File)
			}
			continue
		}
		g.ResultCode = ""
		numbered, special := false, false
		for _, index := range indices {
			e := &run.Entries[index]
			numbered = numbered || mediaOrganizeHasNumbering(e.File)
			special = special || organizeSpecialFile.MatchString(e.File.Name)
		}
		// 旧快照和人工修正的集号可能只在文件上，查询前按整组实际编号复核。
		if numbered || g.Identity.SeasonExplicit {
			g.constrainNumberedKind()
		}
		if special && !numbered && g.Identity.Kind == "tv" {
			g.Message = "特殊内容需确认对应作品与季集"
			g.ResultCode = "NUMBERING_MISSING"
			continue
		}
		lookup, cancel := context.WithTimeout(ctx, 25*time.Second)
		match, decision, err := recognizeMediaWithDecision(lookup, s.metadata, g.Identity)
		cancel()
		g.ResultCode = decision.ResultCode
		if err != nil {
			g.Message = "查询暂未完成：" + persistentLogText(err.Error())
			continue
		}
		if match == nil {
			g.Message = decision.Message
			if g.Message == "" {
				g.Message = "未找到合适匹配，请选择作品"
			}
			continue
		}
		g.Kind, g.TMDBID, g.Title = match.Detail.Kind, match.Detail.ID, match.Detail.Title
		g.ResultCode = "MATCHED"
		g.Year = mediaRecognitionYear(match.Detail.Date)
		g.Message = ""
		if g.Kind == "tv" {
			g.MatchedSeason = mediaOptionalNumber(&match.Season)
			for _, index := range indices {
				run.Entries[index].File.Season = match.Season
			}
		} else {
			for _, index := range indices {
				g.clearDefaultMovieSeason(&run.Entries[index].File)
			}
		}
	}
	s.publishMediaProgress(run, "recognizing", "", len(groups), len(groups))
	return nil
}

func (s *MediaOrganizer) render(ctx context.Context, files *mediaOrganizeFiles, run *MediaOrganizeRun) error {
	ctx = pinNamingRecognition(ctx, run.Recognition)
	templates := s.templates
	if files.templates != nil {
		templates = files.templates
	}
	s.publishMediaProgress(run, "planning", "", 0, 0)
	prepared := make(map[string]preparedMediaNaming)
	if files.naming != nil {
		prepared = files.naming
	}
	selectedGroups := make(map[string]bool)
	for _, e := range run.Entries {
		if e.File.MediaType == "video" && e.Status != "done" && e.P115Move == nil && mediaInRunTask(run, e) {
			selectedGroups[e.Group] = true
		}
	}
	for i := range run.Groups {
		if err := s.checkOrganizeStop(run); err != nil {
			return err
		}
		g := &run.Groups[i]
		if g.TMDBID < 1 || !selectedGroups[g.ID] {
			continue
		}
		p, cached := prepared[g.ID]
		var err error
		if !cached {
			// 不同来源文件夹可形成独立识别分组，已确认的同一作品仍复用命名资料。
			workKey := "work:" + g.Kind + ":" + strconv.Itoa(g.TMDBID)
			p, cached = prepared[workKey]
			if !cached {
				p, err = (MediaNaming{Templates: templates, Metadata: s.metadata}).prepare(ctx, g.Kind, g.TMDBID, nil)
				if err == nil {
					prepared[workKey] = p
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			g.Message = "查询暂未完成：" + err.Error()
			g.ResultCode = "METADATA_QUERY_FAILED"
			continue
		}
		prepared[g.ID] = p
		g.Title = p.detail.Title
		g.Year = mediaRecognitionYear(p.detail.Date)
		g.Category = ""
		g.Message = ""
		g.ResultCode = "MATCHED"
		if run.Rule.Classify {
			category, err := run.Classification.Classifier.Classify(mediaClassificationFacts(p.detail))
			if err != nil {
				return fmt.Errorf("计算整理分类: %w", err)
			}
			g.Category = category.Path
		}
	}
	results := make(map[string]naming.Result)
	for _, e := range run.Entries {
		if e.File.MediaType == "video" && e.Relative != "" {
			name := path.Base(e.Relative)
			results[e.File.ID] = naming.Result{Directory: path.Dir(e.Relative), Name: name, Stem: strings.TrimSuffix(name, path.Ext(name)), Extension: path.Ext(name), RelativePath: e.Relative}
		}
	}
	for i := range run.Entries {
		e := &run.Entries[i]
		if e.File.MediaType == "cleanup" || !mediaInRunTask(run, *e) {
			continue
		}
		// 未核实的外部写入继续使用持久化原计划，不能因模板或元数据变化改写目标。
		if e.P115Move != nil || e.AttachmentKeep != nil {
			continue
		}
		if e.File.MediaType != "video" && e.Status != "done" {
			if !mediaHasTaskSelection(run) {
				e.Group, e.VideoID = "", ""
			}
			e.Relative, e.Target, e.ResultCode = "", "", ""
			e.Status, e.Message = "unmatched", "未找到唯一对应的视频，保留来源"
		}
		if e.Status == "done" && e.File.MediaType == "video" {
			continue
		}
		if e.File.MediaType != "video" {
			continue
		}
		delete(results, e.File.ID)
		e.Relative, e.Target, e.Message, e.ResultCode = "", "", "", ""
		p, ok := prepared[e.Group]
		if !ok {
			e.Status = "needs_match"
			e.Message = "请选择对应作品"
			for _, group := range run.Groups {
				if group.ID != e.Group {
					continue
				}
				if message := strings.TrimSpace(group.Message); message != "" && message != "未找到合适匹配，请选择作品" {
					e.Message = message
				}
				if group.ResultCode == "NUMBERING_MISSING" {
					if code, message := mediaOrganizeNumberingError(e.File); code != "" {
						e.ResultCode, e.Message = code, message
						if code == "NUMBERING_CONFLICT" || code == "NUMBERING_INVALID" {
							e.Status = "invalid"
						}
					}
				}
				break
			}
			continue
		}
		for _, group := range run.Groups {
			if group.ID == e.Group && group.MatchedSeason != nil && group.Kind == "tv" {
				e.File.Season = *group.MatchedSeason
				break
			}
		}
		if p.snapshot.Template.Kind == naming.TV {
			if code, message := mediaOrganizeNumberingError(e.File); code != "" {
				e.Status, e.ResultCode, e.Message = "invalid", code, message
				continue
			}
		}
		result, err := p.render(ctx, MediaNamingFile{OrganizeSelection: OrganizeSelection{ID: e.File.ID, Season: e.File.Season, Episode: e.File.Episode}, Name: e.File.Name, NamingValues: e.File.NamingValues})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			e.Status = "invalid"
			e.Message = err.Error()
			e.ResultCode = "NAMING_FAILED"
			if p.snapshot.Template.Kind == naming.TV {
				if code, message := mediaOrganizeNumberingError(e.File); code != "" {
					e.ResultCode, e.Message = code, message
				}
			}
			continue
		}
		for _, g := range run.Groups {
			if g.ID == e.Group && g.Category != "" {
				result.Directory = path.Join(g.Category, result.Directory)
				result.RelativePath = path.Join(g.Category, result.RelativePath)
				break
			}
		}
		results[e.File.ID] = result
		e.Relative = result.RelativePath
		e.Target = path.Join(run.Rule.Target, e.Relative)
		e.Status = "ready"
	}
	original := make([]OrganizeFile, 0, len(run.Entries))
	positions := make(map[string]int, len(run.Entries))
	for i, e := range run.Entries {
		original = append(original, e.File)
		positions[e.File.ID] = i
	}
	matchSubtitles := organizeSubtitles
	if !run.streaming {
		original = mediaIncludeVideoCandidates(original, files.localCandidates)
		matchSubtitles = mediaOrganizeSubtitles
	}
	for _, sub := range matchSubtitles(mediaAttachmentMatchFiles(original)) {
		i := positions[sub.File.ID]
		e := &run.Entries[i]
		if e.Status == "done" || e.P115Move != nil || e.AttachmentKeep != nil || !mediaInRunTask(run, *e) {
			continue
		}
		video, ok := results[sub.VideoID]
		if position, exists := positions[sub.VideoID]; exists {
			e.Group = run.Entries[position].Group
			e.VideoID = sub.VideoID
		}
		if !ok {
			if sub.VideoID != "" {
				e.Message = "对应视频尚未就绪，字幕保留来源"
				e.ResultCode = "WAITING_MAIN_FILE"
			}
			continue
		}
		result, err := naming.Companion(video, sub.Tail, sub.File.Name)
		if err != nil {
			e.Status = "invalid"
			e.Message = err.Error()
			continue
		}
		e.Group = run.Entries[positions[sub.VideoID]].Group
		e.Relative = result.RelativePath
		e.Target = path.Join(run.Rule.Target, e.Relative)
		e.Status = "ready"
		e.Message = ""
	}
	mediaOrganizeAttachments(run, results)
	mediaPlanAttachmentChoices(run)
	// 同目标输入交给执行阶段依次尝试，由实际写入检查决定冲突，不提前全部拦截。
	for i := range run.Entries {
		e := &run.Entries[i]
		if e.Status != "ready" || e.P115Move != nil || e.AttachmentKeep != nil || !mediaInRunTask(run, *e) {
			continue
		}
		if err := files.conflict(ctx, *e); err != nil {
			if e.File.MediaType == "subtitle" && errors.Is(err, errMediaTargetExists) {
				mediaMarkSubtitleConflict(e)
				continue
			}
			e.Status = "error"
			if errors.Is(err, errMediaTargetExists) {
				e.Status = "conflict"
				e.ResultCode = "TARGET_EXISTS"
			}
			e.Message = err.Error()
		}
	}
	sort.SliceStable(run.Entries, func(i, j int) bool {
		if run.Entries[i].File.MediaType != run.Entries[j].File.MediaType {
			return run.Entries[i].File.MediaType == "video"
		}
		return run.Entries[i].File.SourcePath < run.Entries[j].File.SourcePath
	})
	return nil
}

func (s *MediaOrganizer) execute(ctx context.Context, files *mediaOrganizeFiles, run *MediaOrganizeRun) error {
	// 本轮附件尝试结束后再提交通知；附件失败不撤销已持久化的视频成功结果。
	defer s.flushMediaRefresh(run)
	if run.Rule.Storage == "cd2" && !run.streaming {
		ctx = clouddrive2.WithDirectoryCache(ctx)
	}
	mediaValidateAttachmentOwners(run, mediaEntryFiles(run.Entries))
	if err := s.prepareAttachmentChoices(ctx, files, run); err != nil {
		return err
	}
	// 已选附件统一留到本轮末尾；普通路径中新发现的失败计划不在同轮重试。
	pendingAttachments := make(map[string]bool, len(run.Entries))
	for _, entry := range run.Entries {
		if entry.AttachmentKeep != nil {
			pendingAttachments[entry.File.ID] = true
		}
	}
	run.Status = "running"
	s.publishMediaEntryProgress(run, "")
	if err := s.checkpoint(run); err != nil {
		return err
	}
	if err := s.quarantine(ctx, files, run, true); err != nil {
		return err
	}
	failures := mediaFailureEntries(run)
	if bulk, ok := files.cd2.(clouddrive2.BatchFilesystem); run.Rule.Storage == "cd2" && ok {
		if err := s.executeCD2Batches(ctx, files, run, bulk, failures); err != nil {
			return err
		}
	} else if drive, ok := files.drive.(media115DirectoryDrive); run.Rule.Storage == "115" && ok {
		if err := s.execute115Batches(ctx, files, run, drive, failures); err != nil {
			return err
		}
		s.tryCleanup115EmptyDirectories(ctx, files, run)
	} else {
		for i := range run.Entries {
			if failures[run.Entries[i].File.ID] || run.Entries[i].AttachmentKeep != nil {
				continue
			}
			if err := s.executeMediaEntry(ctx, files, run, i); err != nil {
				return err
			}
		}
	}
	if err := s.executePendingAttachmentChoices(ctx, files, run, pendingAttachments); err != nil {
		return err
	}
	if err := s.quarantine(ctx, files, run, false); err != nil {
		return err
	}
	if run.streaming {
		return nil
	}
	s.publishMediaEntryProgress(run, "")
	mediaFinishRun(run)
	return nil
}

func (s *MediaOrganizer) flushMediaRefresh(run *MediaOrganizeRun) {
	if s.Refresh != nil && len(run.refreshPaths) > 0 {
		s.Refresh.QueueMediaRefresh(run.refreshPaths)
	}
	run.refreshPaths = nil
}

func mediaFinishRun(run *MediaOrganizeRun) {
	run.Status = "completed"
	run.Message = "整理完成"
	for i := range run.Entries {
		e := &run.Entries[i]
		if mediaInRunTask(run, *e) && e.Status != "done" && e.Status != "retained" {
			target := e.Target
			if e.Failure != nil && e.Failure.State == "stored" {
				target = path.Join(run.Rule.Failure, mediaFailureRelative(*e))
			}
			if e.Result == nil || e.Result.Status != "error" || e.Result.Message != e.Message || e.Result.Target != target {
				e.Result = &MediaOrganizeResult{Status: "error", Message: e.Message, Target: target, At: time.Now()}
			}
		}
	}
	for _, e := range run.Entries {
		if e.Status != "done" && e.Status != "retained" {
			run.Status = "partial"
			run.Message = "已处理可整理文件，其余条目请核对"
			break
		}
	}
	if len(run.Entries) == 0 {
		run.Message = "没有新的可处理文件；新写入文件稳定 30 秒后再扫描"
		if run.Rule.Storage == "cd2" || run.Rule.Storage == "115" {
			run.Message = "没有新的可处理文件"
		}
	}
}
