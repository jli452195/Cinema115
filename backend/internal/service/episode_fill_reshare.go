package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/strm"
)

// 仅保存本次授权的文件和回执。目录列表、原始 Cookie 和网络响应不进入任务。
type fillPublication struct {
	Root              fillWorkDir
	Seasons           []fillWorkDir
	Members           []fillMember
	Received          int
	Intent            string
	Publish           ED2KSharePublishState
	Deadline, RetryAt time.Time
}

type fillWorkDir struct {
	Name, CID string
	Verified  bool
	Season    int
}

type fillMember struct {
	Index   int
	Source  p115.ShareFile
	DriveID string
}

// 运行时对象持有本轮固定的凭据、配置及已解密来源，不参与序列化。
type fillPublisher struct {
	s               *EpisodeFillService
	f               *fillShareService
	r               *model.EpisodeFillRecord
	b               *model.EpisodeFillBatch
	d               *model.EpisodeFillDispatch
	items           []model.EpisodeFillItem
	a               P115Account
	cfg             AutomationSettings
	links           []*p115.ShareInfo
	state           fillPublication
	paths           []string
	membersBySeason map[int][]int
}

func (f *fillShareService) readPublication(d model.EpisodeFillDispatch) (fillPublication, error) {
	var p fillPublication
	raw, err := f.unseal(d.Publication, "publish/"+d.RequestID)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	return p, err
}

func (w *fillPublisher) check() error {
	return w.s.checkShareTarget(w.r.Target)
}

var errFillCheckpoint = errors.New("补集发布检查点保存失败")
var errFillWorkspace = errors.New("工作目录身份或内容不符")
var errFillUncertain = errors.New("上次远端写入结果不明")
var errFillConfirmSettings = errors.New("需只读复核分享设置")

func (w *fillPublisher) save(ctx context.Context) error {
	raw, err := json.Marshal(w.state)
	if err != nil {
		return errors.Join(errFillCheckpoint, err)
	}
	value, err := w.f.seal(string(raw), "publish/"+w.d.RequestID)
	if err != nil {
		return errors.Join(errFillCheckpoint, err)
	}
	w.d.Publication = value
	w.r.Job.UpdatedAt = time.Now().UTC()
	summarizeEpisodeFill(&w.r.Job)
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	written := -1
	if len(w.state.Publish.WrittenPaths) > 0 {
		written = w.b.Index
	}
	if err = w.s.saveFill(persist, w.r, time.Now().Add(10*time.Second), written); err != nil {
		return errors.Join(errFillCheckpoint, err)
	}
	// 写盘回执持久化后即按实际路径排队，回收等待或异常不阻塞入库。
	w.s.refreshFill(w.r, w.paths)
	w.paths = nil
	return nil
}

// 每个远端写入单独落意图与回执。只有门控明确报告未发出时才允许重新排队。
func (w *fillPublisher) mutate(ctx context.Context, intent string, send func() error) error {
	if err := w.check(); err != nil {
		return err
	}
	w.state.Intent = intent
	if err := w.save(ctx); err != nil {
		return err
	}
	if err := w.check(); err != nil {
		return err
	}
	err := send()
	var deferred *p115.CloudRequestDeferredError
	if intent == "分享设置" && err != nil && (errors.Is(err, p115.ErrShareConfigurationUnverified) || !errors.As(err, &deferred)) {
		return errors.Join(errFillConfirmSettings, err)
	}
	if err != nil && !errors.As(err, &deferred) {
		return err
	}
	w.state.Intent = ""
	if err != nil && intent == "分享创建" {
		w.state.Publish.Attempted = false
	}
	if saveErr := w.save(ctx); saveErr != nil {
		return saveErr
	}
	return err
}

func (s *EpisodeFillService) dispatchReshare(ctx context.Context, r *model.EpisodeFillRecord, index int, items []model.EpisodeFillItem) ([]string, error) {
	b, d := &r.Job.Batches[index], &r.Dispatches[index]
	a, cfg, target, setup := s.shares.prepareTarget("")
	w := &fillPublisher{s: s, f: s.share115, r: r, b: b, d: d, items: items, a: a, cfg: cfg}
	if w.f == nil || r.Job.Delivery != fillShare || setup != nil || fillShareMode(cfg) != "reshare" || shareFillTarget(target) != r.Target {
		w.stop("原主账号、凭据或分享设置已变化，已停止操作")
		return nil, nil
	}
	if err := s.checkFillScope(ctx, r); err != nil {
		var drift *EpisodeFillError
		if !errors.As(err, &drift) {
			return nil, err
		}
		w.stop(drift.Message)
		return nil, nil
	}
	if d.Publication != "" {
		p, err := w.f.readPublication(*d)
		if err != nil {
			w.stop("加密的发布回执无法读取，禁止重投")
			return nil, nil
		}
		w.state = p
		if time.Now().Before(p.RetryAt) {
			return nil, nil
		}
	}
	for n, link := range d.Links {
		info, err := w.f.open(link, items[n].CandidateID)
		if err != nil {
			w.stop("无法核验原分享参数，已停止操作")
			return nil, nil
		}
		w.links = append(w.links, info)
	}
	ctx = w.f.gate.WithRequestGate(ctx)
	err := w.run(ctx)
	if errors.Is(err, errFillCheckpoint) {
		return nil, err
	}
	if err == nil {
		return w.paths, nil
	}
	p := &w.state
	retry := p115.CloudRequestRetryAt(err)
	pending := errors.Is(err, p115.ErrShareSnapshotPending) || errors.Is(err, p115.ErrDriveDirectorySnapshotChanged) || errors.Is(err, p115.ErrShareUnderReview)
	canRetry := p.Intent == "" && (pending || !retry.IsZero()) ||
		p.Intent == "分享设置" && (errors.Is(err, errFillConfirmSettings) || !retry.IsZero())
	if canRetry && time.Now().Before(p.Deadline) {
		p.RetryAt = maxFillRetry(retry)
		b.Status, b.Message = "publishing", "等待 115 文件到齐、快照生成或请求冷却"
		if p.Intent == "分享设置" {
			b.Message = "等待只读核验分享有效期和提取码"
		}
		if err := w.save(ctx); err != nil {
			return nil, err
		}
		if !retry.IsZero() {
			s.fillLog(r.Job.ID, "WARNING", "115 请求已进入冷却，稍后按原进度复核")
		}
		return w.paths, nil
	}
	msg := "转分享核验未通过，已停止，未重投"
	switch {
	case errors.Is(err, p115.ErrReceiveRejected):
		msg = "115 拒绝精准接收所选文件，未改为整包转存"
	case errors.Is(err, p115.ErrShareExpired):
		msg = "原分享已失效，已停止转存"
	case errors.Is(err, errFillWorkspace):
		msg = "工作目录归属或文件清单不符，未继续发布或回收"
	case p.Intent != "":
		msg = p.Intent + "结果不明，已停止，禁止重复提交"
	case pending:
		msg = "文件或新分享快照未在时限内核验通过"
	case errors.Is(err, ErrED2KShareNotReady):
		msg = "主账号凭据或设置变化，已停止"
	}
	w.stop(msg)
	return w.paths, nil
}

func maxFillRetry(retry time.Time) time.Time {
	next := time.Now().Add(10 * time.Second)
	if retry.After(next) {
		return retry
	}
	return next
}

func (w *fillPublisher) stop(msg string) {
	if w.state.Root.Name != "" && (w.state.Root.CID != "" || w.state.Intent != "") {
		msg += "，请核对 " + w.state.Root.Name
	}
	if w.b.Written == w.b.Total || len(w.state.Publish.WrittenPaths) > 0 {
		w.r.Job.CleanupWarning = msg
		w.b.Status, w.b.Message = "completed", "STRM 已写入，工作目录回收待核对"
		return
	}
	status := "attention"
	if w.d.Publication == "" && w.state.Intent == "" {
		status = "failed"
	}
	w.b.Status, w.b.Message = status, msg
	for i := range w.items {
		it := &w.items[i]
		if it.Status == "preparing" || it.Status == "queued" || it.Status == "failed" && w.state.Publish.Code != "" {
			it.Status, it.Message = status, msg
		}
	}
}

func (w *fillPublisher) run(ctx context.Context) error {
	p := &w.state
	// 已有意图而无回执时，配置可只读复核，其余写入不推断成功或重放。
	if p.Intent != "" && p.Intent != "分享设置" {
		return errFillUncertain
	}
	if p.Deadline.IsZero() {
		p.Deadline = time.Now().Add(ShareGenerationTimeout)
	}
	ctx, cancel := context.WithDeadline(ctx, p.Deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	p.RetryAt = time.Time{}
	if p.Root.Name == "" {
		if err := w.prepare(ctx); err != nil {
			return err
		}
		w.s.fillLog(w.r.Job.ID, "INFO", "分享来源核验完成，%d 集自有直出，%d 集外部聚合", len(w.d.OwnIndexes), len(p.Members))
		if len(p.Members) == 0 {
			w.b.Status, w.b.Message = "completed", "已完成自有分享直出"
			if w.b.Written == 0 {
				w.b.Status, w.b.Message = "failed", "没有可核验的分享文件"
			}
			return nil
		}
		token, err := organizeToken()
		if err != nil {
			return err
		}
		p.Root.Name = "Cinema115-补集-" + token
		password, err := newSharePassword(w.cfg.FixedSharePassword)
		if err != nil || !sharePasswordPattern.MatchString(password) {
			return ErrED2KShareNotReady
		}
		p.Publish.Password = password
		p.Publish.Flat = len(p.Members) <= 1000
		if !p.Publish.Flat {
			seen := map[int]bool{}
			for _, m := range p.Members {
				n := w.items[m.Index].Season
				if !seen[n] {
					p.Seasons = append(p.Seasons, fillWorkDir{Name: fmt.Sprintf("S%02d", n), Season: n})
					seen[n] = true
				}
			}
			if len(p.Seasons) > 1000 {
				return errFillWorkspace
			}
		}
	}
	w.b.Status, w.b.Message = "publishing", "正在核对及发布选中的分享文件"
	if p.Publish.Code == "" {
		if p.Publish.Attempted {
			return errFillUncertain
		}
		if err := w.receive(ctx); err != nil {
			return err
		}
		ids, err := w.verifyWorkspace(ctx, false)
		if err != nil {
			return err
		}
		w.s.fillLog(w.r.Job.ID, "INFO", "精准接收完成，已核对 %d 个文件，共 %d 次接收", len(p.Members), p.Received)
		p.Publish.Attempted = true
		if err := w.mutate(ctx, "分享创建", func() error {
			info, err := w.f.client.SendShare(ctx, ids, w.a.Cookie)
			if err != nil {
				return err
			}
			if info == nil || !fillShareCode.MatchString(info.Code) {
				return errFillUncertain
			}
			p.Publish.Code = info.Code
			return nil
		}); err != nil {
			return err
		}
		w.s.fillLog(w.r.Job.ID, "INFO", "已创建汇总分享，正在设置长期有效")
	}
	share := &p115.ShareInfo{Code: p.Publish.Code, Password: p.Publish.Password}
	if !p.Publish.Configured {
		if p.Intent == "分享设置" {
			if err := w.f.client.VerifyShareConfiguration(ctx, share, share.Password, w.a.Cookie); err != nil {
				return err
			}
			p.Intent, p.Publish.Configured = "", true
			if err := w.save(ctx); err != nil {
				return err
			}
		} else if err := w.mutate(ctx, "分享设置", func() error {
			err := w.f.client.ConfigureShare(ctx, share, share.Password, w.a.Cookie)
			p.Publish.Configured = err == nil
			return err
		}); err != nil {
			return err
		}
		w.s.fillLog(w.r.Job.ID, "INFO", "已核验汇总分享长期有效及提取码设置")
	}
	share.URL = p.Publish.URL()
	if len(p.Publish.WrittenPaths) == 0 {
		files, err := w.readPublished(ctx, share)
		if err != nil {
			return err
		}
		selected := make([]*model.EpisodeFillItem, 0, len(files))
		for _, m := range p.Members {
			selected = append(selected, &w.items[m.Index])
		}
		if err := w.check(); err != nil {
			return err
		}
		paths, err := w.f.writeLeaves(ctx, w.a, w.cfg, share, w.check, files, selected, w.r.Job.OutputDir, w.b)
		w.paths = append(w.paths, paths...)
		if err != nil || len(paths) != len(files) {
			return errors.New("STRM 未完整写入")
		}
		p.Publish.WrittenPaths = paths
		w.b.Status, w.b.Message = "publishing", "STRM 已写入，正在核对工作目录"
		if err := w.save(ctx); err != nil {
			return err
		}
		w.s.fillLog(w.r.Job.ID, "INFO", "汇总分享 STRM 已写入 %d 集", len(paths))
	}
	if _, err := w.verifyWorkspace(ctx, true); err != nil {
		return err
	}
	if err := w.mutate(ctx, "目录回收", func() error {
		if err := w.f.client.DeleteDirectory(ctx, p.Root.CID, w.a.Cookie); err != nil {
			return err
		}
		w.b.Status, w.b.Message = "completed", "聚合分享 STRM 已写入，工作目录已回收"
		return nil
	}); err != nil {
		return err
	}
	w.s.fillLog(w.r.Job.ID, "INFO", "已复核并回收聚合临时目录")
	return nil
}

func (w *fillPublisher) prepare(ctx context.Context) error {
	// 探测限流后可从已缓存的源重建清单；此阶段还没有向工作目录接收文件。
	w.state.Members = nil
	groups := map[string][]int{}
	var order []string
	for i, info := range w.links {
		if len(groups[info.URL]) == 0 {
			order = append(order, info.URL)
		}
		groups[info.URL] = append(groups[info.URL], i)
	}
	names := map[string]bool{}
	for _, it := range w.items {
		if it.WrittenPath != "" {
			names[fillNameKey(it.FileName)] = true
		}
	}
	for _, url := range order {
		indices := groups[url]
		info := w.links[indices[0]]
		var items []model.EpisodeFillItem
		for _, i := range indices {
			items = append(items, w.items[i])
		}
		leaves, err := w.f.resolveLeaves(ctx, w.a, info, w.r.Job.TMDBID, items)
		if err != nil && (!p115.CloudRequestRetryAt(err).IsZero() || ctx.Err() != nil) {
			return err
		}
		var own []p115.ShareFile
		var selected []*model.EpisodeFillItem
		for _, i := range indices {
			it := &w.items[i]
			if it.WrittenPath != "" || it.Status == "in_library" || it.Status == "excluded" || it.Status == "failed" {
				continue
			}
			leaf, ok := leaves[it.EpisodeKey]
			if err != nil || !ok || leaf.owner == "" || !ed2kShareVideoAllowed(w.cfg.Generation, leaf.Name, leaf.Size) {
				it.Status, it.Message = "excluded", "分享归属或目标视频无法核验，已跳过"
				if err != nil {
					it.Message = shareProbeNotice(err)
				}
				continue
			}
			if _, e := strm.SharePath(strm.Share{Code: info.Code, Password: info.Password, SHA1: leaf.SHA1, FileID: leaf.ID}); e != nil {
				it.Status, it.Message = "excluded", "缺少有效文件 ID 或 SHA1"
				continue
			}
			name := fillNameKey(leaf.Name)
			if names[name] {
				it.Status, it.Message = "excluded", "转存文件重名，已跳过"
				continue
			}
			names[name] = true
			it.FileName = leaf.Name
			if leaf.owner == p115.CookieUserID(w.a.Cookie) {
				w.d.OwnIndexes = append(w.d.OwnIndexes, i)
				own = append(own, leaf.ShareFile)
				selected = append(selected, it)
			} else {
				it.Status, it.Message = "preparing", "已确认分享视频，等待聚合转存"
				w.state.Members = append(w.state.Members, fillMember{Index: i, Source: leaf.ShareFile})
			}
		}
		if len(own) > 0 {
			paths, e := w.f.writeLeaves(ctx, w.a, w.cfg, info, w.check, own, selected, w.r.Job.OutputDir, w.b)
			w.paths = append(w.paths, paths...)
			if e != nil {
				return e
			}
		}
	}
	return nil
}
