package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"strm115/backend/internal/client/p115"
)

var ErrRecycleBusy = errors.New("该账号正在清空回收站，请稍候重试")
var ErrRecycleCanceled = fmt.Errorf("已取消本次回收站清空：%w", ErrAccountChanged)

type RecycleCleaner interface {
	CleanRecycleBinWithCheck(context.Context, string, string, func() error) error
}

type P115RecycleService struct {
	accounts *P115Accounts
	client   RecycleCleaner
	members  *MemberPlaybackService
	logs     *GenerationLogs
	wake     chan struct{}
	mu       sync.Mutex
	active   map[string]bool
}

func signalRecycle(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

func NewP115RecycleService(accounts *P115Accounts, client RecycleCleaner, members *MemberPlaybackService, logs *GenerationLogs) *P115RecycleService {
	s := &P115RecycleService{accounts: accounts, client: client, members: members, logs: logs, wake: make(chan struct{}, 1), active: make(map[string]bool)}
	var pool *DynamicPool
	if members != nil {
		pool = members.Pool
	}
	accounts.mu.Lock()
	accounts.recycleWake = s.wake
	accounts.recyclePool = pool
	accounts.mu.Unlock()
	if pool != nil {
		pool.mu.Lock()
		pool.recycleWake = s.wake
		pool.mu.Unlock()
	}
	return s
}

type recyclePlan struct {
	id, uid         string
	revision        uint64
	recycleRevision uint64
	at              time.Time
}

// 仅由 Run 持有计划，保存下一次尚未消费的分钟槽。首次启动和配置变更都从当前时间往后排。
func (s *P115RecycleService) Run(ctx context.Context) {
	var plans map[string]recyclePlan
	for ctx.Err() == nil {
		var next time.Time
		plans, next = s.schedule(ctx, plans, time.Now())
		var timer *time.Timer
		var tick <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-tick:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (s *P115RecycleService) schedule(ctx context.Context, previous map[string]recyclePlan, now time.Time) (map[string]recyclePlan, time.Time) {
	views := s.accounts.managedAccounts()
	plans := make(map[string]recyclePlan, len(views))
	due := make([]recyclePlan, 0, len(views))
	// 一轮扫描会推进所有到期计划。按真实 UID 和原定分钟去重，保留各配置独立的凭据与结果。
	type slot struct {
		uid    uint64
		minute int64
	}
	seen := make(map[slot]bool, len(views))
	var next time.Time
	for _, v := range views {
		r := v.RecycleClean
		if !v.Configured || v.UID == "" || !r.Enabled || r.Paused || s.accounts.recycleDisabled(v.ID, v.Primary) {
			continue
		}
		plan, ok := previous[v.ID]
		if !ok || plan.revision != v.Revision || plan.uid != v.UID || plan.recycleRevision != r.Revision {
			plan = recyclePlan{id: v.ID, uid: v.UID, revision: v.Revision, recycleRevision: r.Revision}
		} else if !plan.at.After(now) {
			uid, err := strconv.ParseUint(plan.uid, 10, 64)
			key := slot{uid, plan.at.Unix() / 60}
			if err == nil && uid != 0 && !seen[key] {
				seen[key] = true
				due = append(due, plan)
			}
			plan.at = time.Time{}
		}
		if plan.at.IsZero() {
			cron, err := parseCron(r.Cron)
			if err != nil {
				continue
			}
			plan.at, ok = cron.Next(now)
			if !ok {
				continue
			}
		}
		plans[v.ID] = plan
		if next.IsZero() || next.After(plan.at) {
			next = plan.at
		}
	}
	for i, plan := range due {
		if i > 0 {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return plans, next
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			break
		}
		_, _ = s.execute(ctx, plan, true)
	}
	return plans, next
}

func (s *P115RecycleService) RunNow(ctx context.Context, accountID string, revision uint64) (P115RecycleCleanView, error) {
	return s.execute(ctx, recyclePlan{id: accountID, revision: revision}, false)
}

func (s *P115RecycleService) execute(ctx context.Context, plan recyclePlan, scheduled bool) (P115RecycleCleanView, error) {
	var empty P115RecycleCleanView
	snapshot, err := s.accounts.Get(plan.id)
	if err != nil {
		return empty, err
	}
	if err = snapshot.checkRecycle(plan.revision); err != nil {
		return empty, err
	}
	uid := p115.CookieUserID(snapshot.Cookie)
	s.mu.Lock()
	if s.active[uid] {
		s.mu.Unlock()
		return empty, ErrRecycleBusy
	}
	s.active[uid] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.active, uid); s.mu.Unlock() }()

	if scheduled && (snapshot.UID != plan.uid || snapshot.RecycleClean.Revision != plan.recycleRevision || !snapshot.RecycleClean.Enabled || snapshot.RecycleClean.Paused || s.accounts.recycleDisabled(plan.id, snapshot.Primary)) {
		return empty, ErrRecycleCanceled
	}
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if s.members != nil {
		ctx = s.members.RelayBackground(ctx)
		defer s.members.PersistPoolCooling()
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	runErr := s.client.CleanRecycleBinWithCheck(ctx, snapshot.Cookie, snapshot.RecycleClean.Password, func() error {
		return s.checkBeforeSend(snapshot, scheduled)
	})
	// 仅保留固定分类，不允许客户端或存储层的原始错误进入响应或日志。
	var upstream *p115.HTTPError
	switch {
	case runErr == nil:
	case errors.Is(runErr, ErrRecycleCanceled), errors.Is(runErr, ErrAccountMissing):
		return empty, runErr
	case errors.Is(runErr, p115.ErrRecyclePasswordRequired):
		runErr = p115.ErrRecyclePasswordRequired
	case errors.Is(runErr, p115.ErrShareLoginRequired):
		runErr = p115.ErrShareLoginRequired
	case errors.Is(runErr, p115.ErrShareThrottled), errors.As(runErr, &upstream) && upstream.Status == http.StatusTooManyRequests:
		runErr = p115.ErrShareThrottled
	case errors.Is(runErr, p115.ErrRateQueueFull):
		runErr = p115.ErrRateQueueFull
	default:
		runErr = p115.ErrRecycleCleanFailed
	}
	view, saveErr := s.accounts.RecordRecycleCleanResult(snapshot, runErr)
	source := "手动清空回收站"
	if scheduled {
		source = "定时清空回收站"
	}
	level := "INFO"
	if runErr != nil {
		level = "WARNING"
	}
	_, message, _ := recycleResult(runErr)
	if saveErr != nil {
		level = "ERROR"
		message += "，执行结果未能写回"
	}
	s.logs.Append("STRM", s.logs.NewTaskID("recycle"), source, level, "115 账号 "+snapshot.ID+"："+message)
	if saveErr != nil {
		return empty, saveErr
	}
	return view, runErr
}

// 与中转授权保持相同的池锁、账号锁顺序，复核通过后立即释放，不持锁执行网络请求。
func (s *P115RecycleService) checkBeforeSend(snapshot P115Account, scheduled bool) error {
	if scheduled && !snapshot.Primary && s.members != nil && s.members.Pool != nil {
		pool := s.members.Pool
		pool.mu.Lock()
		defer pool.mu.Unlock()
		if pool.doc.Modes[snapshot.ID] == "disabled" {
			return ErrRecycleCanceled
		}
	}
	a, err := s.accounts.Get(snapshot.ID)
	if err != nil {
		return err
	}
	if a.personal() || a.UID != snapshot.UID || a.Cookie != snapshot.Cookie || a.Revision != snapshot.Revision || a.RecycleClean.Revision != snapshot.RecycleClean.Revision {
		return ErrRecycleCanceled
	}
	if scheduled && (!a.RecycleClean.Enabled || a.RecycleClean.Paused) {
		return ErrRecycleCanceled
	}
	return nil
}
