package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"strm115/backend/internal/client/tguser"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

type relayDelivery struct {
	target   string
	payload  tguser.RelayPayload
	randomID int64
}
type relayTransportFake struct {
	mu           sync.Mutex
	owner        int64
	connected    bool
	prepareCalls int
	prepareError error
	deliveries   []relayDelivery
	send         func(context.Context, string) error
	sent         chan struct{}
}

func (f *relayTransportFake) View() tguser.View {
	return tguser.View{HasSession: f.RelayOwnerID() != 0}
}
func (f *relayTransportFake) RelayOwnerID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owner
}
func (*relayTransportFake) SavedRelayPeers() []tguser.RelayPeer { return nil }
func (f *relayTransportFake) ListRelayPeers(context.Context, string) (tguser.RelayPeerPage, error) {
	return tguser.RelayPeerPage{}, nil
}
func (*relayTransportFake) RelayAvatar(context.Context, string, string) ([]byte, string, error) {
	return nil, "", tguser.ErrAvatarUnavailable
}
func (f *relayTransportFake) PrepareRelay(_ context.Context, source, target, _, _ string) (tguser.RelayIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepareCalls++
	if f.prepareError != nil {
		return tguser.RelayIdentity{}, f.prepareError
	}
	return tguser.RelayIdentity{OwnerID: f.owner, SourceID: source, SourceTitle: "来源", TargetID: target, TargetTitle: "目标"}, nil
}
func (f *relayTransportFake) RunRelay(ctx context.Context, _ tguser.RelayStateStore, handle func(context.Context, int64, *tg.Message) error, _ func(int64, string)) error {
	f.mu.Lock()
	f.connected = true
	owner := f.owner
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.connected = false; f.mu.Unlock() }()
	if err := handle(ctx, owner, nil); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}
func (f *relayTransportFake) RelayConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}
func (f *relayTransportFake) RelaySend(ctx context.Context, owner int64, target string, payload tguser.RelayPayload, id int64) error {
	f.mu.Lock()
	if owner != f.owner {
		f.mu.Unlock()
		return tguser.ErrLogin
	}
	f.deliveries = append(f.deliveries, relayDelivery{target, payload, id})
	send := f.send
	sent := f.sent
	f.mu.Unlock()
	if send != nil {
		if err := send(ctx, target); err != nil {
			return err
		}
	}
	if sent != nil {
		select {
		case sent <- struct{}{}:
		default:
		}
	}
	return nil
}

type relayFixtureStore struct {
	*storage.Store
	inspect *sql.DB
}

func relayFixture(t *testing.T) (*TelegramRelay, *relayFixtureStore, *relayTransportFake) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay.db")
	database, err := storage.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	inspect, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db := &relayFixtureStore{database, inspect}
	t.Cleanup(func() { inspect.Close(); db.Close() })
	f := &relayTransportFake{owner: 42}
	s, err := NewTelegramRelay(context.Background(), db, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, db, f
}
func relayRuleInput(source, target string) TelegramRelayRuleInput {
	return TelegramRelayRuleInput{SourceID: source, TargetID: target, Enabled: true, LinkTypes: []string{"115", "ed2k"}}
}
func saveRelayRule(t *testing.T, s *TelegramRelay, input TelegramRelayRuleInput) model.TelegramRelayRule {
	t.Helper()
	rule, err := s.Save(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	return rule
}
func relayMessage(id int, text string) *tg.Message {
	return &tg.Message{ID: id, Date: int(time.Now().Unix()) + 1, PeerID: &tg.PeerChannel{ChannelID: 100}, Message: text}
}
func relayRecords(t *testing.T, s *TelegramRelay, id string) []model.TelegramRelayJob {
	t.Helper()
	// Inspect the isolated test DB directly; production has no history API.
	rows, err := s.store.(*relayFixtureStore).inspect.Query(`SELECT id,rule_id,message_id,payload,random_id,attempts,due FROM telegram_relay_jobs WHERE rule_id=? ORDER BY id DESC`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var jobs []model.TelegramRelayJob
	for rows.Next() {
		var job model.TelegramRelayJob
		var due int64
		if err := rows.Scan(&job.ID, &job.RuleID, &job.MessageID, &job.Payload, &job.RandomID, &job.Attempts, &due); err != nil {
			t.Fatal(err)
		}
		job.Due = time.UnixMilli(due)
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestTelegramRelayRuleDelaySeconds(t *testing.T) {
	s, db, f := relayFixture(t)
	ctx := context.Background()
	input := relayRuleInput("channel:100", "user:200")
	for _, delay := range []int{-1, 301} {
		input.DelaySeconds = delay
		if _, err := s.Save(ctx, input); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "0 到 300 秒") || f.prepareCalls != 0 {
			t.Fatalf("转发延迟 %d 秒应在联系 Telegram 前被拒绝：%v", delay, err)
		}
	}
	for _, delay := range []int{45, 300, 0} {
		input.DelaySeconds = delay
		rule := saveRelayRule(t, s, input)
		input.ID = rule.ID
		stored, err := db.GetTelegramRelayRule(ctx, rule.ID)
		if err != nil || rule.DelaySeconds != delay || stored.DelaySeconds != delay {
			t.Fatalf("转发延迟应为 %d 秒，保存返回 %d，读取返回 %d：%v", delay, rule.DelaySeconds, stored.DelaySeconds, err)
		}
	}
}

func TestTelegramRelayDelayedDelivery(t *testing.T) {
	s, db, f := relayFixture(t)
	s.logs = &GenerationLogs{}
	ctx := context.Background()
	input := relayRuleInput("channel:100", "user:200")
	input.DelaySeconds = 45
	rule := saveRelayRule(t, s, input)
	start := time.Now().Truncate(time.Millisecond)
	if err := s.receive(ctx, rule.OwnerID, relayMessage(1, "https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	entries := s.logs.Snapshot("INFO", "Telegram")
	if len(entries) == 0 || !strings.HasSuffix(entries[0].Message, "（延迟 45 秒）") {
		t.Fatal("入队日志缺少转发延迟", entries)
	}
	records := relayRecords(t, s, rule.ID)
	if len(records) != 1 {
		t.Fatal("应生成一条转发任务", records)
	}
	due := records[0].Due
	if jobs, err := db.DueTelegramRelayJobs(ctx, rule.OwnerID, due.Add(-time.Millisecond), 1); err != nil || len(jobs) != 0 {
		t.Fatal("转发任务被提前取出", jobs, err)
	}
	jobs, err := db.DueTelegramRelayJobs(ctx, rule.OwnerID, due, 1)
	if err != nil || len(jobs) != 1 || jobs[0].CreatedAt.Before(start) || jobs[0].CreatedAt.After(time.Now()) || jobs[0].Due.Sub(jobs[0].CreatedAt) != 45*time.Second {
		t.Fatal("转发任务到期时间错误", jobs, err)
	}
	if err := s.sendJob(ctx, rule.OwnerID, jobs[0], rule); err != nil || len(f.deliveries) != 1 || len(relayRecords(t, s, rule.ID)) != 0 {
		t.Fatal("到期后未正常投递并清除任务", err)
	}
}

func TestTelegramRelayQueueDedupEditAndDelivery(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	rule := saveRelayRule(t, s, relayRuleInput("channel:100", "user:200"))
	message := relayMessage(1, "影片 1080p\nhttps://115.com/s/abc123\ned2k://|file|A.mkv|123|0123456789ABCDEF0123456789ABCDEF|/")
	message.Media = &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 9, AccessHash: 12, FileReference: []byte{1, 2}}}
	for i := 0; i < 2; i++ {
		if err := s.receive(ctx, 42, message); err != nil {
			t.Fatal(err)
		}
	}
	jobs := relayRecords(t, s, rule.ID)
	if len(jobs) != 1 || len(f.deliveries) != 0 {
		t.Fatal("save/receive sent messages or duplicate queue", jobs)
	}
	var card tguser.RelayPayload
	if err := json.Unmarshal([]byte(jobs[0].Payload), &card); err != nil || card.Photo == nil || card.Photo.ID != 9 {
		t.Fatal("photo not retained", card, err)
	}
	message.Message += "\n编辑文案"
	if err := s.receive(ctx, 42, message); err != nil {
		t.Fatal(err)
	}
	if len(relayRecords(t, s, rule.ID)) != 1 {
		t.Fatal("text edit replayed old resources")
	}
	message.Message += "\nhttps://115.com/s/new456"
	if err := s.receive(ctx, 42, message); err != nil {
		t.Fatal(err)
	}
	jobs = relayRecords(t, s, rule.ID)
	if len(jobs) != 2 {
		t.Fatal("new edited link missing", jobs)
	}
	if strings.Contains(jobs[0].Payload, "abc123") || !strings.Contains(jobs[0].Payload, "new456") {
		t.Fatal("edited card repeats old link", jobs[0].Payload)
	}
	for i := 0; i < 2; i++ {
		if err := s.sendDue(ctx, 42); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.deliveries) != 2 || len(relayRecords(t, s, rule.ID)) != 0 {
		t.Fatal("successful messages retained in queue")
	}
	if f.deliveries[0].randomID != jobs[1].RandomID || f.deliveries[1].randomID != jobs[0].RandomID {
		t.Fatal("delivery order or random id changed")
	}
}

func TestTelegramRelayValidationFilteringAndOwnerIsolation(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	bad := relayRuleInput("channel:100", "user:200")
	bad.IncludePattern = "["
	if _, err := s.Save(ctx, bad); !errors.Is(err, ErrTelegramRelayInput) || f.prepareCalls != 0 {
		t.Fatal("invalid regex reached Telegram", err)
	}
	input := relayRuleInput("channel:100", "channel:200")
	input.IncludePattern = "1080p"
	input.ExcludePattern = "广告"
	input.LinkTypes = []string{"115"}
	rule := saveRelayRule(t, s, input)
	if _, err := s.Save(ctx, relayRuleInput("channel:100", "channel:200")); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "此来源与目标已有转发规则") {
		t.Fatal("未拦截重复来源和目标", err)
	}
	if _, err := s.Save(ctx, relayRuleInput("channel:200", "channel:100")); !errors.Is(err, ErrTelegramRelayInput) {
		t.Fatal("relay cycle accepted", err)
	}
	for _, text := range []string{"影片 720p https://115.com/s/abc123", "广告 1080p https://115.com/s/abc123", "影片 1080p ed2k://|file|A.mkv|123|0123456789ABCDEF0123456789ABCDEF|/"} {
		if err := s.receive(ctx, 42, relayMessage(1, text)); err != nil {
			t.Fatal(err)
		}
	}
	for _, variant := range []string{"owner", "old", "protected", "other-channel"} {
		m := relayMessage(2, "影片 1080p https://115.com/s/abc123")
		owner := int64(42)
		switch variant {
		case "owner":
			owner = 43
		case "old":
			m.Date = int(rule.StartedAt.Unix()) - 1
		case "protected":
			m.Noforwards = true
		case "other-channel":
			m.PeerID = &tg.PeerChannel{ChannelID: 999}
		}
		if err := s.receive(ctx, owner, m); err != nil {
			t.Fatal(err)
		}
	}
	if len(relayRecords(t, s, rule.ID)) != 0 {
		t.Fatal("filtered message queued")
	}
	if err := s.receive(ctx, 42, relayMessage(3, "影片 1080p https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	if err := s.sendDue(ctx, 43); err != nil || len(f.deliveries) != 0 {
		t.Fatal("sent another owner's queue", err)
	}
	if len(relayRecords(t, s, rule.ID)) != 1 {
		t.Fatal("matching message missing")
	}
}

func TestTelegramRelayFanOutAndReplay(t *testing.T) {
	s, db, f := relayFixture(t)
	ctx := context.Background()
	first := relayRuleInput("channel:100", "user:201")
	first.IncludePattern, first.LinkTypes = "动漫", []string{"115"}
	a := saveRelayRule(t, s, first)
	second := relayRuleInput("channel:100", "user:202")
	second.IncludePattern, second.LinkTypes, second.DelaySeconds = "蓝光", []string{"ed2k"}, 60
	b := saveRelayRule(t, s, second)
	paused := relayRuleInput("channel:100", "user:203")
	paused.Enabled = false
	c := saveRelayRule(t, s, paused)
	const links = "https://115.com/s/abc123\ned2k://|file|A.mkv|123|0123456789ABCDEF0123456789ABCDEF|/"
	m := relayMessage(5, "动漫 蓝光\n"+links)
	m.Out = true
	if _, err := db.inspect.Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON telegram_relay_jobs
 WHEN (SELECT count(*) FROM telegram_relay_jobs)=1 BEGIN SELECT RAISE(ABORT,'second'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.receive(ctx, 42, m); err == nil {
		t.Fatal("第二条规则持久化失败未上报")
	}
	committed := append(relayRecords(t, s, a.ID), relayRecords(t, s, b.ID)...)
	if len(committed) != 1 {
		t.Fatal("第一条已提交的投递应保留", committed)
	}
	if _, err := db.inspect.Exec("DROP TRIGGER fail_second"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.receive(ctx, 42, m); err != nil {
			t.Fatal(err)
		}
	}
	aa, bb := relayRecords(t, s, a.ID), relayRecords(t, s, b.ID)
	if len(aa) != 1 || len(bb) != 1 || len(relayRecords(t, s, c.ID)) != 0 {
		t.Fatal("扇出重放或暂停隔离异常", aa, bb)
	}
	if !strings.Contains(aa[0].Payload, "115cdn.com") || strings.Contains(aa[0].Payload, "ed2k://") ||
		!strings.Contains(bb[0].Payload, "ed2k://") || strings.Contains(bb[0].Payload, "115cdn.com") ||
		bb[0].Due.Sub(aa[0].Due) < 55*time.Second {
		t.Fatal("链接类型或延迟未按规则隔离", aa, bb)
	}
	if err := s.sendDue(ctx, 42); err != nil || len(f.deliveries) != 1 || f.deliveries[0].target != first.TargetID {
		t.Fatal("立即投递目标错误", err, f.deliveries)
	}
	if _, err := db.inspect.Exec("UPDATE telegram_relay_jobs SET due=0"); err != nil {
		t.Fatal(err)
	}
	if err := s.sendDue(ctx, 42); err != nil || len(f.deliveries) != 2 || f.deliveries[1].target != second.TargetID {
		t.Fatal("延迟投递目标错误", err, f.deliveries)
	}
	if err := s.receive(ctx, 42, relayMessage(6, "动漫\n"+links)); err != nil ||
		len(relayRecords(t, s, a.ID)) != 1 || len(relayRecords(t, s, b.ID)) != 0 {
		t.Fatal("关键词筛选未独立生效", err)
	}
}

func TestTelegramRelayGraphBranchesAndDepth(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	saveRelayRule(t, s, relayRuleInput("A", "B"))
	branch := relayRuleInput("A", "C")
	branch.Enabled = false
	saveRelayRule(t, s, branch)
	saveRelayRule(t, s, relayRuleInput("C", "D"))
	if _, err := s.Save(ctx, relayRuleInput("D", "A")); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "形成转发循环") {
		t.Fatal("未检测到暂停分支上的环", err)
	}
	saveRelayRule(t, s, relayRuleInput("B", "D"))
	saveRelayRule(t, s, relayRuleInput("D", "E"))
	saveRelayRule(t, s, relayRuleInput("E", "F"))
	last := saveRelayRule(t, s, relayRuleInput("F", "G"))
	for _, edge := range [][2]string{{"G", "H"}, {"Z", "A"}} {
		if _, err := s.Save(ctx, relayRuleInput(edge[0], edge[1])); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "最多支持 5 级") {
			t.Fatal("未阻止第六跳", edge, err)
		}
	}
	edit := relayRuleInput("G", "F")
	edit.ID = last.ID
	saveRelayRule(t, s, edit)
	f.owner = 43
	saveRelayRule(t, s, relayRuleInput("D", "A"))
}

func TestTelegramRelayLegacyGraphGuard(t *testing.T) {
	_, db, f := relayFixture(t)
	ctx := context.Background()
	// 绕过新建规则的限制，模拟升级前已保存的六跳链。
	now := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 6; i++ {
		rule := model.TelegramRelayRule{
			ID: strconv.Itoa(i), Name: "历史规则", OwnerID: 42, Enabled: true,
			SourceID: "channel:" + strconv.Itoa(100+i), TargetID: "channel:" + strconv.Itoa(101+i),
			LinkTypes: []string{"115"}, StartedAt: now, UpdatedAt: now,
		}
		if err := db.SaveTelegramRelayRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewTelegramRelay(ctx, db, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := relayMessage(1, "动漫 https://115.com/s/abc123")
	if err := s.receive(ctx, 42, m); err != nil {
		t.Fatal(err)
	}
	if view, err := s.List(ctx); err != nil || !strings.Contains(view.Status.Warning, "超过 5 级") || len(relayRecords(t, s, "0")) != 0 {
		t.Fatal("旧链未被拦截或缺少提示", view, err)
	}
	edit := relayRuleInput("channel:105", "channel:100")
	edit.ID, edit.Name, edit.Enabled = "5", "历史规则", false
	edit.LinkTypes = []string{"115"}
	if _, err := s.Save(ctx, edit); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "循环") {
		t.Fatal("停用时修改目标绕过判环", err)
	}
	edit.TargetID = "channel:107"
	if _, err := s.Save(ctx, edit); !errors.Is(err, ErrTelegramRelayInput) {
		t.Fatal("更改目标不应豁免深度校验", err)
	}
	edit.TargetID = "channel:106"
	saveRelayRule(t, s, edit)
	if view, err := s.List(ctx); err != nil || view.Status.Warning != "" {
		t.Fatal("停用修复后仍残留告警", view, err)
	}
	if err := s.receive(ctx, 42, m); err != nil || len(relayRecords(t, s, "0")) != 1 {
		t.Fatal("修复到五跳后未恢复入队", err)
	}
	edit.Enabled = true
	if _, err := s.Save(ctx, edit); !errors.Is(err, ErrTelegramRelayInput) {
		t.Fatal("超长链不应允许恢复", err)
	}
	// 旧库中的环即使原地停用也不能绕过保存校验。
	last, err := db.GetTelegramRelayRule(ctx, edit.ID)
	if err != nil {
		t.Fatal(err)
	}
	last.Enabled, last.TargetID = true, "channel:100"
	if err := db.SaveTelegramRelayRule(ctx, last); err != nil {
		t.Fatal(err)
	}
	s, err = NewTelegramRelay(ctx, db, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.ID++
	if err := s.receive(ctx, 42, m); err != nil || len(relayRecords(t, s, "0")) != 1 || s.lastWarning == "" {
		t.Fatal("运行时未阻断历史环路", err)
	}
	edit.Enabled, edit.TargetID = false, last.TargetID
	if _, err := s.Save(ctx, edit); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "循环") {
		t.Fatal("停用豁免不应跳过环路校验", err)
	}
}

func TestTelegramRelayListOwnerIsolation(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	check := func(owner int64, count int) {
		t.Helper()
		view, err := s.List(ctx)
		if err != nil || view.OwnerID != owner || len(view.Rules) != count {
			t.Fatalf("当前账号应为 %d 且保留 %d 条规则，实际 %+v，错误 %v", owner, count, view, err)
		}
	}
	check(42, 0)
	saveRelayRule(t, s, relayRuleInput("channel:100", "channel:200"))
	saveRelayRule(t, s, relayRuleInput("channel:200", "channel:300"))
	f.owner = 43
	check(43, 2)
	saveRelayRule(t, s, relayRuleInput("channel:100", "channel:200"))
	saveRelayRule(t, s, relayRuleInput("channel:300", "channel:100"))
	if _, err := s.Save(ctx, relayRuleInput("channel:200", "channel:300")); !errors.Is(err, ErrTelegramRelayInput) || !strings.Contains(err.Error(), "循环") {
		t.Fatal("当前账号未独立判环", err)
	}
	if err := s.receive(ctx, 42, nil); err != nil {
		t.Fatal(err)
	}
	check(42, 4)
	f.owner = 0
	check(0, 4)
}

func TestTelegramRelayChainDelivery(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	saveRelayRule(t, s, relayRuleInput("channel:100", "channel:200"))
	saveRelayRule(t, s, relayRuleInput("channel:200", "user:300"))
	f.send = func(ctx context.Context, target string) error {
		if target != "channel:200" {
			return nil
		}
		// 模拟发送回执和实时推送先后到达，第二跳应仅入队一次。
		m := relayMessage(88, f.deliveries[0].payload.Text)
		m.PeerID, m.Out = &tg.PeerChannel{ChannelID: 200}, true
		if err := s.receive(ctx, 42, m); err != nil {
			return err
		}
		return s.receive(ctx, 42, m)
	}
	if err := s.receive(ctx, 42, relayMessage(7, "动漫 https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := s.sendDue(ctx, 42); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.deliveries) != 2 || f.deliveries[0].target != "channel:200" || f.deliveries[1].target != "user:300" ||
		!strings.Contains(f.deliveries[1].payload.Text, "115cdn.com/s/abc123") {
		t.Fatal("链式投递遗漏或重复", f.deliveries)
	}
}

func TestTelegramRelayPauseResumeAndIdentityChange(t *testing.T) {
	s, db, f := relayFixture(t)
	ctx := context.Background()
	input := relayRuleInput("channel:100", "user:200")
	rule := saveRelayRule(t, s, input)
	if err := s.receive(ctx, 42, relayMessage(1, "https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	stale := relayRecords(t, s, rule.ID)[0]
	input.ID = rule.ID
	input.Enabled = false
	paused := saveRelayRule(t, s, input)
	if !paused.StartedAt.Equal(rule.StartedAt) {
		t.Fatal("pause reset start point")
	}
	if err := s.sendDue(ctx, 42); err != nil || len(f.deliveries) != 0 {
		t.Fatal("paused rule sent", err)
	}
	if err := s.receive(ctx, 42, relayMessage(2, "https://115.com/s/new456")); err != nil {
		t.Fatal(err)
	}
	if len(relayRecords(t, s, rule.ID)) != 1 {
		t.Fatal("paused rule accepted new message")
	}
	input.Enabled = true
	saveRelayRule(t, s, input)
	if err := s.sendDue(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if len(f.deliveries) != 1 {
		t.Fatal("resume lost pending message")
	}
	input.TargetID = "user:300"
	saveRelayRule(t, s, input)
	if len(relayRecords(t, s, rule.ID)) != 0 {
		t.Fatal("changed target kept old jobs")
	}
	state, err := db.LoadTelegramRelayState(ctx, 42, "message:"+rule.ID+":1")
	if err != nil || state != "" {
		t.Fatal("changed identity kept old seen state", state, err)
	}
	if err := s.sendJob(ctx, 42, stale, rule); err != nil || len(f.deliveries) != 1 {
		t.Fatal("stale job sent to new target", err)
	}
	if err := s.Delete(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	view, err := s.List(ctx)
	if err != nil || len(view.Rules) != 0 {
		t.Fatal("delete left cached rule", view, err)
	}
}

func TestTelegramRelayRetriesUseStableRandomIDs(t *testing.T) {
	s, db, f := relayFixture(t)
	ctx := context.Background()
	rule := saveRelayRule(t, s, relayRuleInput("channel:100", "user:200"))
	if err := s.receive(ctx, 42, relayMessage(1, "https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	f.send = func(context.Context, string) error { return context.DeadlineExceeded }
	for i := 0; i < 5; i++ {
		job := relayRecords(t, s, rule.ID)[0]
		if err := s.sendJob(ctx, 42, job, rule); err != nil {
			t.Fatal(err)
		}
	}
	job := relayRecords(t, s, rule.ID)[0]
	if job.Attempts != 5 || len(f.deliveries) != 5 {
		t.Fatal("network failures lost pending message", job)
	}
	for _, delivery := range f.deliveries {
		if delivery.randomID != job.RandomID {
			t.Fatal("retry generated duplicate Telegram identity")
		}
	}
	restarted, err := NewTelegramRelay(ctx, db, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pending := relayRecords(t, restarted, rule.ID); len(pending) != 1 || pending[0].RandomID != job.RandomID || pending[0].Attempts != 5 {
		t.Fatal("restart lost retry state", pending)
	}
	f.send = nil
	if err := restarted.sendJob(ctx, 42, job, rule); err != nil {
		t.Fatal(err)
	}
	if len(relayRecords(t, restarted, rule.ID)) != 0 {
		t.Fatal("completed retry retained unnecessary history")
	}
}

func TestTelegramRelaySendDueKeepsOriginalRuleSnapshot(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var edit TelegramRelayRuleInput
	for i := 0; i < 4; i++ {
		edit = relayRuleInput("channel:"+strconv.Itoa(100+i), "user:"+strconv.Itoa(200+i))
		edit.ID = saveRelayRule(t, s, edit).ID
		m := relayMessage(i+1, "动漫 https://115.com/s/abc123")
		m.PeerID = &tg.PeerChannel{ChannelID: int64(100 + i)}
		if err := s.receive(ctx, 42, m); err != nil {
			t.Fatal(err)
		}
	}
	// 前两个发送占满并发槽，第三个等待调度，此时第四条旧任务已出库但尚未分派。
	started, release := make(chan struct{}, 2), make(chan struct{})
	f.send = func(ctx context.Context, target string) error {
		if target == "user:200" || target == "user:201" {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- s.sendDue(ctx, 42) }()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("未进入慢发送窗口")
		}
	}
	edit.TargetID = "user:999"
	saveRelayRule(t, s, edit)
	close(release)
	if err := <-done; err != nil || ctx.Err() != nil {
		t.Fatal("投递异常", err, ctx.Err())
	}
	if len(f.deliveries) != 3 || len(relayRecords(t, s, edit.ID)) != 0 {
		t.Fatal("旧卡片被重新投递或仍残留在队列", f.deliveries)
	}
	for _, sent := range f.deliveries {
		if sent.target == "user:203" || sent.target == edit.TargetID {
			t.Fatal("已删除的旧卡片仍被投递", sent)
		}
	}
}

func TestTelegramRelaySlowTargetAndFloodDoNotLoseJobs(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a := saveRelayRule(t, s, relayRuleInput("channel:100", "user:200"))
	b := saveRelayRule(t, s, relayRuleInput("channel:101", "user:201"))
	for i, rule := range []model.TelegramRelayRule{a, b} {
		m := relayMessage(i+1, "https://115.com/s/abc123")
		if i == 1 {
			m.PeerID = &tg.PeerChannel{ChannelID: 101}
		}
		if err := s.receive(ctx, 42, m); err != nil {
			t.Fatal(rule.ID, err)
		}
	}
	healthy := make(chan struct{})
	f.send = func(ctx context.Context, target string) error {
		if target == "user:201" {
			close(healthy)
			return nil
		}
		select {
		case <-healthy:
			return context.DeadlineExceeded
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := s.sendDue(ctx, 42); err != nil || ctx.Err() != nil {
		t.Fatal("slow target blocked another target", err, ctx.Err())
	}
	if len(relayRecords(t, s, b.ID)) != 0 || len(relayRecords(t, s, a.ID)) != 1 {
		t.Fatal("target failures were coupled")
	}
	retryAt := time.Now().Add(time.Minute)
	f.send = func(context.Context, string) error {
		return &tguser.OperationError{Code: "flood_wait", Message: "limited", RetryAt: &retryAt}
	}
	if err := s.sendJob(ctx, 42, relayRecords(t, s, a.ID)[0], a); err != nil {
		t.Fatal(err)
	}
	job := relayRecords(t, s, a.ID)[0]
	if job.Due.Before(retryAt.Truncate(time.Millisecond)) || !s.cooldown.Equal(retryAt) {
		t.Fatal("flood wait discarded pending work", job)
	}
	shorter := time.Now().Add(10 * time.Second)
	f.send = func(context.Context, string) error {
		return &tguser.OperationError{Code: "flood_wait", RetryAt: &shorter}
	}
	if err := s.sendJob(ctx, 42, job, a); err != nil || !s.cooldown.Equal(retryAt) {
		t.Fatal("short flood wait shortened account cooldown", err)
	}
}

func TestTelegramRelayRestartDrainsQueueWithoutNewPostsAndStops(t *testing.T) {
	s, db, f := relayFixture(t)
	ctx := context.Background()
	rule := saveRelayRule(t, s, relayRuleInput("channel:100", "user:200"))
	if err := s.receive(ctx, 42, relayMessage(1, "https://115.com/s/abc123")); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewTelegramRelay(ctx, db, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.sent = make(chan struct{}, 1)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- restarted.Run(runCtx) }()
	select {
	case <-f.sent:
	case <-time.After(3 * time.Second):
		t.Fatal("restart required new post to drain pending queue")
	}
	deadline := time.Now().Add(time.Second)
	for len(relayRecords(t, restarted, rule.ID)) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("restart did not persist successful delivery")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relay goroutines did not stop")
	}
	if len(relayRecords(t, restarted, rule.ID)) != 0 {
		t.Fatal("restart did not clear completed queue")
	}
}

func TestTelegramRelayCanPauseOfflineWithoutNetwork(t *testing.T) {
	s, _, f := relayFixture(t)
	ctx := context.Background()
	input := relayRuleInput("channel:100", "user:200")
	rule := saveRelayRule(t, s, input)
	f.prepareError = tguser.ErrLogin
	input.ID = rule.ID
	input.Enabled = false
	paused, err := s.Save(ctx, input)
	if err != nil || paused.Enabled || f.prepareCalls != 1 {
		t.Fatal("offline pause requires Telegram", err, f.prepareCalls)
	}
	input.Name = "改名"
	if _, err := s.Save(ctx, input); err != nil || f.prepareCalls != 1 {
		t.Fatal("offline metadata edit requires Telegram", err)
	}
	input.Enabled = true
	if _, err := s.Save(ctx, input); !errors.Is(err, tguser.ErrLogin) {
		t.Fatal("enable did not recheck identity", err)
	}
	view, err := s.List(ctx)
	if err != nil || view.Rules[0].Enabled {
		t.Fatal("failed enable changed persisted state", view, err)
	}
}

func TestTelegramRelayOversizedLinkDoesNotPoisonOtherUpdates(t *testing.T) {
	s, _, _ := relayFixture(t)
	ctx := context.Background()
	rule := saveRelayRule(t, s, relayRuleInput("channel:100", "user:200"))
	bad := "ed2k://|file|" + strings.Repeat("A", 3800) + "|123|0123456789ABCDEF0123456789ABCDEF|/"
	message := relayMessage(1, "影片\n"+bad+"\nhttps://115.com/s/abc123")
	for i := 0; i < 2; i++ {
		if err := s.receive(ctx, 42, message); err != nil {
			t.Fatal("bad content blocked update progress", err)
		}
	}
	jobs := relayRecords(t, s, rule.ID)
	if len(jobs) != 1 || strings.Contains(jobs[0].Payload, bad) || !strings.Contains(jobs[0].Payload, "abc123") {
		t.Fatal("valid resource lost with oversized link", jobs)
	}
	if err := s.receive(ctx, 42, relayMessage(2, "https://115.com/s/next456")); err != nil {
		t.Fatal(err)
	}
	if len(relayRecords(t, s, rule.ID)) != 2 {
		t.Fatal("later post blocked")
	}
}
