package service

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

func shareFillTarget(t model.EpisodeFillTarget) model.EpisodeFillTarget {
	// 原分享直出与 ED2K 整理暂存目录无关。
	t.StagingCID, t.StagingPath = "", ""
	return t
}

func shareFillReadiness(t model.EpisodeFillTarget, setup error, cfg AutomationSettings, picks []EpisodeFillPick) EpisodeFillReadiness {
	ready := fillReadiness(shareFillTarget(t), setup, cfg.Generation, nil)
	if cfg.ReshareEnabled || cfg.Generation.Mode != "" && cfg.Generation.Mode != "direct" {
		ready.Issues = append(ready.Issues, EpisodeFillIssue{"reshare_unsupported", "reshareEnabled", "精准补集仅支持原分享直出，请先在分享设置关闭转存再分享", "/115/share"})
	}
	for _, v := range picks {
		if v.Evidence == "snapshot" && !ed2kShareVideoAllowed(cfg.Generation, v.FileName, v.Size) {
			ready.Issues = append(ready.Issues, EpisodeFillIssue{"invalid_video", "generation", "所选视频不符合分享 STRM 的后缀或最小大小设置", "/115/share"})
			break
		}
	}
	if len(ready.Issues) > 0 {
		ready.Ready = false
		ready.SetupMessage = ready.Issues[0].Message
	}
	return ready
}

func (f *fillShareService) transferTargets(a P115Account) map[string]model.EpisodeFillTarget {
	out := make(map[string]model.EpisodeFillTarget)
	if f.transfers.Ready() != nil || a.ID == "" || a.Cookie == "" {
		return out
	}
	for _, t := range f.transfers.Settings.Targets() {
		if t.AccountID == a.ID && f.transfers.Settings.ValidateSnapshot(t) == nil {
			out[t.ID] = model.EpisodeFillTarget{TargetID: t.ID, AccountID: a.ID, UID: a.UID, CredentialScope: ed2kShareCredentialScope(a), StagingCID: t.TargetCID, StagingPath: t.TargetPath, SettingsDigest: DirectLinkKey(t.Name, t.AssignedBotID)}
		}
	}
	return out
}

// 同一分享合并文件 ID，每百个叶子切一批。预览保留季集顺序，任务存储要求分片连续。
func shareFillParts(picks []EpisodeFillPick, dir string, reorder bool) []EpisodeFillPart {
	parts := []EpisodeFillPart{}
	indexes := map[string]int{}
	for n, v := range picks {
		i, ok := indexes[v.shareKey]
		if !ok || parts[i].Count == 100 {
			i = len(parts)
			indexes[v.shareKey] = i
			parts = append(parts, EpisodeFillPart{Index: i, OutputDir: dir})
		}
		b := &parts[i]
		b.Count++
		if !slices.Contains(b.Seasons, v.Season) {
			b.Seasons = append(b.Seasons, v.Season)
		}
		picks[n].BatchIndex = i
	}
	if reorder {
		slices.SortStableFunc(picks, func(a, b EpisodeFillPick) int { return a.BatchIndex - b.BatchIndex })
	}
	return parts
}

func (f *fillShareService) resolveLeaves(ctx context.Context, a P115Account, info *p115.ShareInfo, id int, items []model.EpisodeFillItem) (map[model.EpisodeKey]fillShareLeaf, error) {
	key := fillCacheKey(a, info)
	for n := 0; ; n++ {
		entry := f.cache.get(key)
		if entry.expired {
			return nil, p115.ErrShareExpired
		}
		view := entry.view()
		files := make(map[model.EpisodeKey][]fillShareLeaf)
		for _, leaf := range view.leaves {
			if k, ok := fillLeafEpisode(leaf, id); ok {
				files[k] = append(files[k], leaf)
			}
		}
		out := make(map[model.EpisodeKey]fillShareLeaf)
		for _, it := range items {
			matches := files[it.EpisodeKey]
			if strings.HasPrefix(it.CandidateID, "sd_") {
				if !view.incomplete && len(matches) == 1 {
					out[it.EpisodeKey] = matches[0]
				}
			} else {
				for _, file := range matches {
					if fillLeafID(key, file) == it.CandidateID {
						out[it.EpisodeKey] = file
						break
					}
				}
			}
		}
		if len(out) == len(items) || view.next.CID == "" || n >= 6 {
			return out, nil
		}
		if _, err := f.fetchPage(ctx, a, info, view.next); err != nil {
			return nil, err
		}
	}
}

func (s *EpisodeFillService) dispatchShare(ctx context.Context, r *model.EpisodeFillRecord) ([]string, error) {
	j := &r.Job
	pos := 0
	for i := range j.Batches {
		b := &j.Batches[i]
		items := j.Items[pos : pos+b.Total]
		pos += b.Total
		if b.Status == "preparing" {
			b.Status, b.Message = "attention", "上次写入结果不明，请核对目标目录，不会自动重投"
			for n := range items {
				if items[n].Status == "preparing" {
					items[n].Status, items[n].Message = "attention", b.Message
				}
			}
			return nil, nil
		}
		if b.Status != "queued" {
			continue
		}
		if err := s.checkFillScope(ctx, r); err != nil {
			var drift *EpisodeFillError
			if errors.As(err, &drift) {
				failFillBatch(b, items, drift.Message)
				return nil, nil
			}
			return nil, err
		}
		if s.share115 == nil || j.Delivery != fillShare && j.Delivery != fillTransfer {
			failFillBatch(b, items, "分享交付服务未就绪")
			return nil, nil
		}
		a, cfg, t, setup := s.shares.prepareTarget("")
		transfer := j.Delivery == fillTransfer
		if a.ID == "" || a.UID == "" || a.Cookie == "" || transfer && s.share115.transferTargets(a)[r.Target.TargetID] != r.Target || !transfer && (shareFillTarget(t) != r.Target || !shareFillReadiness(t, setup, cfg, nil).Ready) {
			failFillBatch(b, items, "主账号、分享设置或目录已变化，未提交此组")
			return nil, nil
		}
		var info *p115.ShareInfo
		for n, v := range r.Dispatches[i].Links {
			parsed, err := s.share115.open(v, items[n].CandidateID)
			if err != nil || info != nil && parsed.URL != info.URL {
				failFillBatch(b, items, "分享投递参数无法核验，请重新预览")
				return nil, nil
			}
			info = parsed
		}
		leaves, err := s.share115.resolveLeaves(ctx, a, info, j.TMDBID, items)
		if err != nil {
			failFillBatch(b, items, shareProbeNotice(err))
			return nil, nil
		}
		files := make([]p115.ShareFile, 0, len(items))
		var selected []*model.EpisodeFillItem
		for n := range items {
			it := &items[n]
			leaf, ok := leaves[it.EpisodeKey]
			switch {
			case !ok:
				it.Status, it.Message = "failed", "未能核验唯一的目标单集文件，未提交整包"
			case transfer && leaf.parent != "0":
				it.Status, it.Message = "excluded", "子目录单集暂不支持精准转存，请改用分享 STRM"
			case transfer && leaf.owner == "":
				it.Status, it.Message = "excluded", "分享者身份无法核验，未转存"
			case !transfer && !ed2kShareVideoAllowed(cfg.Generation, leaf.Name, leaf.Size):
				it.Status, it.Message = "failed", "视频不符合分享 STRM 后缀或大小设置"
			default:
				if !transfer {
					if _, e := strm.SharePath(strm.Share{Code: info.Code, Password: info.Password, SHA1: leaf.SHA1, FileID: leaf.ID}); e != nil {
						it.Status, it.Message = "failed", "分享文件缺少有效的文件 ID 或 SHA1"
						continue
					}
				}
				it.FileName = leaf.Name
				files = append(files, leaf.ShareFile)
				selected = append(selected, it)
			}
		}
		if len(files) == 0 {
			b.Status, b.Message = "failed", items[0].Message
			return nil, nil
		}
		f := s.share115
		if transfer {
			page, err := f.transfers.Client.DriveFiles(f.gate.WithRequestGate(ctx), r.Target.StagingCID, 0, a.Cookie)
			if err != nil || page == nil {
				failFillBatch(b, items, "分享转存目录无法核验，未提交")
				return nil, nil
			}
		}
		// 先固定实际选中的叶子并抢占写入权，重启后只核对，不自动重放不明写入。
		check := func() error {
			current, latest, target, err := s.shares.prepareTarget("")
			if transfer {
				if current.ID != a.ID || f.transferTargets(current)[r.Target.TargetID] != r.Target {
					return ErrShareTransferTargetChanged
				}
			} else if err != nil || latest.ReshareEnabled || shareFillTarget(target) != r.Target {
				return ErrED2KShareNotReady
			}
			return nil
		}
		if check() != nil {
			failFillBatch(b, items, "账号、目录或模式已变化，未执行写入")
			return nil, nil
		}
		b.Status, b.Message = "preparing", "正在提交已核验的单集文件"
		for _, it := range selected {
			it.Status, it.Message = "preparing", b.Message
		}
		j.UpdatedAt = time.Now().UTC()
		summarizeEpisodeFill(j)
		if err := s.store.SaveEpisodeFill(ctx, *r, time.Now().Add(CloudDownloadTimeout)); err != nil {
			return nil, err
		}
		r.Revision++
		if check() != nil {
			failFillBatch(b, items, "账号、目录或模式已变化，未执行写入")
			return nil, nil
		}
		if transfer {
			err := f.transfers.Client.ReceiveShare(f.gate.WithRequestGate(ctx), info, fileIDs(files), r.Target.StagingCID, a.Cookie)
			status := "written"
			b.Status, b.Message, b.Written = "completed", "已提交至 115 分享转存，等待整理入库", len(files)
			if err != nil {
				b.Written = 0
				b.Status, status, b.Message = "attention", "attention", "转存结果不明，请核对目标目录，不会自动重投"
				var deferred *p115.CloudRequestDeferredError
				if errors.Is(err, p115.ErrShareExpired) || errors.Is(err, p115.ErrShareUnderReview) || errors.As(err, &deferred) {
					f.cache.put(fillCacheKey(a, info), generationSnapshotPageKey{}, nil, err)
					b.Status, status, b.Message = "failed", "failed", shareProbeNotice(err)
				}
			}
			for _, it := range selected {
				it.Status, it.Message = status, b.Message
			}
			return nil, nil
		}
		// 只投影已核验的叶子，禁止沿分享根目录递归，也不下载其他集的字幕。
		input := cfg.Generation
		input.URL, input.Password, input.CID, input.SharePath, input.Mode = info.URL, "", "0", "", "direct"
		input.Recursive = false
		root := &p115.SharePage{Files: files, Count: len(files)}
		snap := generationSnapshot{ShareCode: info.Code, RootCID: "0", Roots: files, Files: files, Pages: map[generationSnapshotPageKey]*p115.SharePage{{CID: "0"}: root}}
		call := context.WithValue(ctx, generationCookieKey{}, a.Cookie)
		call = context.WithValue(call, generationAccountCheckKey{}, check)
		call = context.WithValue(call, generationSnapshotKey{}, snap)
		result, err := f.generator.Generate(call, input)
		var paths []string
		b.Status, b.Message = "completed", "分享 STRM 已写入，等待 Emby 入库"
		for n, it := range selected {
			if result == nil || len(result.Files) != len(selected) || n >= result.Written {
				it.Status, it.Message = "failed", "目标 STRM 未写入，请检查文件和目录"
				continue
			}
			name := result.Files[n].Path
			it.Status, it.Message, it.WrittenPath = "written", b.Message, path.Join(j.OutputDir, name)
			paths = append(paths, filepath.ToSlash(filepath.Join(result.Directory, name)))
			b.Written++
		}
		if b.Written == 0 {
			b.Status, b.Message = "failed", "分享 STRM 生成失败"
		} else if err != nil || b.Written < b.Total {
			b.Message = "部分文件已写入，请核对逐集结果"
		}
		return paths, nil
	}
	return nil, nil
}
