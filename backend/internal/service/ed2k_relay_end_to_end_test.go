package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type relayPublicationClient struct{ *ed2kSharePublishFake }

func (c relayPublicationClient) List(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	page, err := c.ed2kSharePublishFake.List(ctx, share, cid, offset, cookie)
	if err == nil {
		page.OwnerID = p115.CookieUserID(cookie)
	}
	return page, err
}

// 混批仅磁力直提。中转从离线意图到落盘和回收均恢复真实检查点，再将核验后的文件交给分享发布器。
func TestED2KRelayMixedBatchRestartPublish(t *testing.T) {
	ctx := context.Background()
	s, r := newRelayTest(t)
	magnet := "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	link := ed2kSTRMTestLink("video.mkv", relayHash, 100)
	direct := 0
	d := &CloudDownloadService{Accounts: s.members.accounts, Relay: s, Coordinator: s.coordinator, Client: &cloudWorkflowStub{
		add: func(_ context.Context, cookie, url, cid string) (json.RawMessage, error) {
			if url != magnet || cid != "55" || cookie != "UID=1_A" {
				t.Fatal("直提资源、账号或目录错误")
			}
			direct++
			return nil, nil
		}}}
	batch, err := d.PrepareBatchWithKey(CloudDownloadConfig{AccountID: "main", TargetCID: "55", TargetPath: "/target"}, []string{link, magnet}, "web-batch:restart")
	if err != nil {
		t.Fatal(err)
	}
	events, stop := batch.SubmitChunk(ctx, 0)
	if stop || direct != 1 || !events[0].Relayed || !events[0].Accepted || !events[1].Accepted || events[1].Relayed {
		t.Fatal(events)
	}
	j, err := s.Get(ctx, events[0].RelayJobID)
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &j, "relay_wait")
	s = restartRelay(t, s, r, &j)
	relayUntil(t, s, &j, "primary_verify")
	s = restartRelay(t, s, r, &j)
	relayUntil(t, s, &j, "completed")
	if !slices.Equal(r.sent, []string{"2"}) || r.posts != 2 || r.ranges != 1 || j.DeliveredFileID != "99" || j.CleanupState != "pending" {
		t.Fatal(j)
	}
	s = restartRelay(t, s, r, &j)
	if err := s.cleanup(ctx, &j); err != nil || j.CleanupState != "done" || r.deleted != 1 || r.removed != 1 {
		t.Fatal(err, j)
	}
	in := ED2KRelayInput{SourceModule: "ed2k_share", RequestKey: "publish", RawURL: link, PrimaryAccountID: "main", PrimaryTargetCID: "55", PrimaryTargetPath: "/target"}
	shared, err := s.Submit(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟原请求在本地提交后丢失回执。提交上下文已经失效，独立查回仍应命中且校验身份。
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if recovered, err := s.Submit(cancelled, in); err != nil || recovered.ID != shared.ID {
		t.Fatal("未能找回原提交", err)
	}
	relayUntil(t, s, &shared, "completed")
	if !verifiedRelayDelivery(shared, "ed2k_share", relayHash, 100, "main", "1", "55") || r.posts != 2 || len(r.sent) != 1 {
		t.Fatal(shared)
	}
	publisher, client, input := setupED2KSharePublisher(t)
	c := relayPublicationClient{client}
	publisher.OwnClient, publisher.Generator.(*STRMGenerator).Client = c, c
	input.Account, _ = s.members.accounts.Primary("main")
	input.DirectoryID, input.FlatWorkspace, input.BatchDirectories = "55", true, nil
	file := relayShareFile(shared)
	input.Members = []ED2KSharePublishMember{{File: file}}
	client.root.CID = "55"
	client.drive["55"] = r.files["55"]
	file.ID = "901"
	client.shared["0"] = []p115.ShareFile{file}
	var state ED2KSharePublishState
	for range 2 {
		var saved ED2KSharePublishState
		result, err := publisher.PublishED2KShare(ctx, input, &state, func(_ context.Context, value ED2KSharePublishState) error { saved = value; return nil })
		if err != nil || result.Written != 1 || client.sent != 1 || !slices.Equal(client.requested, []string{"99"}) {
			t.Fatal(result, err)
		}
		if _, err := os.Stat(filepath.Join(result.Directory, "video.strm")); err != nil {
			t.Fatal(err)
		}
		state = saved
	}
}

type relayRefreshLibrary struct {
	*resourceLibraryFake
	paths []string
}

func (l *relayRefreshLibrary) queueMediaRefresh(paths []string, _ string) int {
	l.paths = append(l.paths, paths...)
	return len(paths)
}

type fillRelayDrive struct{ *relayStub }

func (r *fillRelayDrive) SubmitURLWithCheck(_ context.Context, cookie, raw, cid string, beforeSend func() error) error {
	if err := beforeSend(); err != nil {
		return err
	}
	claim, err := parseED2KFile(raw)
	if err != nil {
		return err
	}
	uid := p115.CookieUserID(cookie)
	if uid != "2" {
		r.t.Fatal("仅小号策略下发生主账号回退")
	}
	r.sent = append(r.sent, uid)
	r.tasks[uid] = p115.ED2KTaskObservation{Hash: claim.Hash, TargetCID: cid, Present: true, ResultID: "88", State: "completed"}
	r.files[cid] = []p115.ShareFile{{Name: claim.Name, Size: claim.Size, ID: "88", PickCode: "abc12345", SHA1: relaySHA}}
	return nil
}
func (r *fillRelayDrive) PickCodeInstantInfo(ctx context.Context, pc, cookie string) (*p115.DownloadInfo, error) {
	info, err := r.relayStub.PickCodeInstantInfo(ctx, pc, cookie)
	info.Size = 2097152
	return info, err
}
func (r *fillRelayDrive) InstantUpload(_ context.Context, info *p115.DownloadInfo, cid, cookie string, _ func(p115.InstantProgress)) (*p115.InstantUploadResult, error) {
	if cid != "9" || p115.CookieUserID(cookie) != "123" || info.Name != "Show.S01E01.mkv" || info.SHA1 != relaySHA {
		r.t.Fatal("未使用原补集目标")
	}
	r.posts++
	r.files[cid] = []p115.ShareFile{{ID: "99", Name: info.Name, Size: info.Size, PickCode: "xyz12345", SHA1: info.SHA1}}
	r.actual.CID, r.actual.Name, r.actual.Size = cid, info.Name, info.Size
	return &p115.InstantUploadResult{FileID: "99"}, nil
}

func TestEpisodeFillCloudAttentionRetryDelivery(t *testing.T) {
	ctx := context.Background()
	fill, _, lib := fillFixture(t, 1)
	library := &relayRefreshLibrary{resourceLibraryFake: lib}
	fill.matcher.Library = library
	target := fillCloudFixture(fill, &cloudWorkflowStub{})
	s := fixtureRelay(t, fill.shares.accounts)
	s.store = fill.store
	s.Bind(fill.shares, &ED2KSTRMService{}, fill.CloudDownloads, fill)
	r := &fillRelayDrive{s.drive.(*relayStub)}
	r.dirs["9"] = p115.DriveDirectory{CID: "9", Path: "/剧集"}
	s.drive, s.cloud = r, r
	p := fillPreview(t, fill, fillCandidate(1, "Show.S01E01.mkv", ""))
	parent, err := fill.Apply(ctx, 72505, EpisodeFillSelection{PlanID: p.PlanID, RequestID: "retry-fill", Delivery: fillCloud, CloudDownloadTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	parent = runFillWorker(t, fill, parent.ID)
	child, err := s.Get(ctx, parent.Items[0].RelayJobID)
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &child, "attention")
	parent = runFillWorker(t, fill, parent.ID)
	if parent.Status != "attention" || parent.Items[0].Status != "attention" || parent.WrittenCount != 0 {
		t.Fatal(parent)
	}
	if active, err := fill.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) != 1 {
		t.Fatal("过早释放占位", err)
	}
	s.members.accounts.value.Accounts = append(s.members.accounts.value.Accounts, poolTestAccount("added", "2"))
	if err := s.members.SetED2KRelay(ctx, "added", true, nil); err != nil {
		t.Fatal(err)
	}
	child, err = s.Retry(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &child, "completed")
	if due, err := fill.store.NextEpisodeFill(ctx); err != nil || due.IsZero() || due.After(time.Now()) {
		t.Fatal("未唤醒父任务", err, due)
	}
	for range 2 {
		parent = runFillWorker(t, fill, parent.ID)
		if parent.Status != "written" || parent.Batches[0].Status != "completed" || parent.WrittenCount != 1 || !slices.Equal(library.paths, []string{"/剧集/Show.S01E01.mkv"}) {
			t.Fatal(parent, library.paths)
		}
	}
	lib.match.Items = []model.EmbyItem{{Type: "Episode", Season: 1, Episode: 1}}
	parent = runFillWorker(t, fill, parent.ID)
	if active, err := fill.store.EpisodeFillActive(ctx, 72505); err != nil || len(active) != 0 || parent.Status != "in_library" || parent.WrittenCount != 1 || len(library.paths) != 1 || r.posts != 1 {
		t.Fatal(active, parent, err)
	}
}
