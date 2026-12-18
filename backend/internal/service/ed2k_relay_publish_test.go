package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

// 只替换网盘请求。首项由小号交付，第二项小号额度耗尽，第三项在部分发布后才完成。
type mixedRelayDrive struct{ *relayStub }

func (r *mixedRelayDrive) SubmitURLWithCheck(_ context.Context, cookie, raw, cid string, check func() error) error {
	if err := check(); err != nil {
		return err
	}
	c, err := parseED2KFile(raw)
	if err != nil {
		return err
	}
	uid := p115.CookieUserID(cookie)
	r.sent = append(r.sent, uid)
	f := p115.ShareFile{Name: c.Name, Size: c.Size, ID: "88", PickCode: "abc12345", SHA1: relaySHA}
	switch uid {
	case "2":
		if c.Name != "film1.mkv" {
			return p115.ErrCloudQuotaExhausted
		}
	case "123":
		if cid != "12" || c.Name == "film1.mkv" {
			r.t.Fatal("主账号回退错误")
		}
		if c.Name == "film2.mkv" {
			f.ID, f.PickCode, f.SHA1 = "82", "pickcode82", strings.Repeat("B", 40)
		} else {
			f.ID, f.PickCode, f.SHA1 = "83", "pickcode83", strings.Repeat("C", 40)
		}
	default:
		r.t.Fatal("收到其他账号请求")
	}
	r.tasks[uid] = p115.ED2KTaskObservation{Present: true, Hash: c.Hash, TargetCID: cid, ResultID: f.ID, State: "completed"}
	r.files[cid] = append(r.files[cid], f)
	return nil
}

func (r *mixedRelayDrive) InspectED2KTask(_ context.Context, cookie, hash string) (p115.ED2KTaskObservation, error) {
	task := r.tasks[p115.CookieUserID(cookie)]
	if task.Hash != hash {
		return p115.ED2KTaskObservation{}, nil
	}
	return task, nil
}
func (r *mixedRelayDrive) PickCodeInstantInfo(ctx context.Context, pc, cookie string) (*p115.DownloadInfo, error) {
	info, err := r.relayStub.PickCodeInstantInfo(ctx, pc, cookie)
	info.Size = 2097152
	return info, err
}
func (r *mixedRelayDrive) UploadRelay(_ context.Context, info *p115.DownloadInfo, scope, cid, cookie string) (*p115.InstantUploadResult, error) {
	if cid != "12" || p115.CookieUserID(cookie) != "123" || info.Name != "film1.mkv" || info.SHA1 != relaySHA {
		r.t.Fatal("主账号秒传目标错误")
	}
	if err := info.CheckInstantAuthorization(); err != nil {
		return nil, err
	}
	r.posts++
	r.files[cid] = append(r.files[cid], p115.ShareFile{ID: "81", PickCode: "pickcode81", SHA1: info.SHA1, Name: info.Name, Size: info.Size})
	return &p115.InstantUploadResult{FileID: "81"}, nil
}
func (r *mixedRelayDrive) RelayFileInfo(_ context.Context, id, cookie string) (p115.DrivePlaybackFile, error) {
	for _, f := range r.files["12"] {
		if f.ID == id && p115.CookieUserID(cookie) == "123" {
			return p115.DrivePlaybackFile{ID: f.ID, Name: f.Name, PickCode: f.PickCode, CID: "12", Size: f.Size, SHA1: f.SHA1}, nil
		}
	}
	return p115.DrivePlaybackFile{}, fmt.Errorf("主目录无此文件")
}

func TestED2KShareRelaySingleFreshDirectory(t *testing.T) {
	ctx := context.Background()
	fill, _, _ := fillFixture(t, 1)
	svc := fill.shares
	s := fixtureRelay(t, svc.accounts)
	s.store = fill.store
	r := &mixedRelayDrive{s.drive.(*relayStub)}
	s.drive, s.cloud = r, r
	svc.Relay = s
	task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "fresh-directory", Links: []string{fillCandidate(2, "film2.mkv", "").URL}})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := svc.store.GetED2KShareBatch(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &state); err != nil {
		t.Fatal(err)
	}
	name := ed2kShareRootName(batch.ID)
	state.Root = ed2kShareDirectoryState{CID: "12", Name: name, Attempted: true}
	r.dirs["12"] = p115.DriveDirectory{CID: "12", ParentCID: "0", Name: name, Path: "/" + name}
	if err := svc.saveED2KShareBatch(ctx, &batch, state); err != nil {
		t.Fatal(err)
	}
	relayMode(t, s, "prefer_pool")
	primary, err := svc.accounts.Primary(batch.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(ctx, ED2KRelayInput{SourceModule: "ed2k_share", RequestKey: "ed2k-share:" + task.ID + ":0:0", RawURL: batch.Items[0].Link, PrimaryAccountID: primary.ID, PrimaryTargetCID: "12", PrimaryTargetPath: "/" + name})
	if err != nil {
		t.Fatal(err)
	}
	relayUntil(t, s, &j, "primary_wait")
	observation := r.tasks["123"]
	observation.ResultID = "12"
	r.tasks["123"] = observation
	relayUntil(t, s, &j, "completed")
	if j.DeliveredFileID != "82" || !j.Attempt.FreshDirectory {
		t.Fatal(j)
	}
	j.RequestKey = DirectLinkKey("ed2k-relay", "ed2k-share:"+task.ID+":0:1")
	if s.exclusiveShareTarget(ctx, &j, primary, r.dirs["12"]) {
		t.Fatal("重投误认为首次独占目录")
	}
}

func TestED2KShareRelayMixedPublishAndRecycle(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			ctx := context.Background()
			fill, _, _ := fillFixture(t, n)
			svc := fill.shares
			s := fixtureRelay(t, svc.accounts)
			s.store = fill.store
			svc.accounts.value.Accounts = append(svc.accounts.value.Accounts, poolTestAccount("added", "2"))
			if err := s.members.SetED2KRelay(ctx, "added", true, nil); err != nil {
				t.Fatal(err)
			}
			relayMode(t, s, "prefer_pool")
			r := &mixedRelayDrive{s.drive.(*relayStub)}
			s.drive, s.cloud = r, r
			svc.Relay, svc.cloud = s, &ed2kSTRMTaskStub{t: t}
			owner := &ed2kShareCleanupDrive{owner: "123", ed2kSharePublishFake: ed2kSharePublishFake{drive: r.files, shared: map[string][]p115.ShareFile{}}}
			svc.shares.OwnClient = owner
			root := svc.shares.Settings.root
			svc.shares.Generator = &STRMGenerator{Client: owner, Root: root}
			links := make([]string, n)
			for i := range links {
				links[i] = fillCandidate(i+1, fmt.Sprintf("film%d.mkv", i+1), "").URL
			}
			task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "mixed-share-ready", Links: links})
			if err != nil {
				t.Fatal(err)
			}
			read := func() model.ED2KShareBatch {
				b, err := svc.store.GetED2KShareBatch(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			drive := &ed2kShareFlatMoveDrive{ed2kSTRMClientStub: &ed2kSTRMClientStub{t: t, dirs: r.dirs}}
			svc.drive = drive
			r.dirs["0"] = p115.DriveDirectory{CID: "0"}
			r.dirs["9"] = p115.DriveDirectory{CID: "9", Path: "/新目录"}
			drive.listing = func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
				if p115.CookieUserID(cookie) != "123" || r.dirs[cid].CID != cid {
					t.Fatal("目录归属错误", cid)
				}
				return r.dirs[cid], r.files[cid], nil
			}
			drive.create = func(parent, name, cookie string) (string, error) {
				id := "12"
				if parent == "0" && name == ed2kShareRootName(task.ID) {
					id = "13"
				} else if parent != "9" || name != ed2kShareStagingName(task.ID) {
					t.Fatal("建目录错误", parent, name)
				}
				r.dirs[id] = p115.DriveDirectory{CID: id, ParentCID: parent, Name: name, Path: r.dirs[parent].Path + "/" + name}
				if id == "13" {
					owner.root = r.dirs[id]
				}
				return id, nil
			}
			drive.move = func(ids []string, cid, cookie string) error {
				if !slices.Equal(ids, []string{"81", "82"}) || cid != "13" || p115.CookieUserID(cookie) != "123" {
					t.Fatal("移动了未经确认的文件", ids)
				}
				for _, f := range r.files["12"] {
					if !slices.Contains(ids, f.ID) {
						t.Fatal("暂存目录含意外文件")
					}
					r.files[cid] = append(r.files[cid], f)
					f.ID = "9" + f.ID
					owner.shared["0"] = append(owner.shared["0"], f)
				}
				r.files["12"] = nil
				return nil
			}
			recycled := []string{}
			owner.recycle = func(_ context.Context, cid, cookie string) error {
				if p115.CookieUserID(cookie) != "123" || cid != "12" && cid != "13" {
					t.Fatal("错误回收")
				}
				if cid == "12" && len(r.files[cid]) != n-2 {
					t.Fatal("排除项未对账")
				}
				recycled = append(recycled, cid)
				delete(r.dirs, cid)
				return nil
			}
			step := func() model.ED2KShareBatch {
				b := read()
				if err := svc.stepED2KShare(ctx, &b); err != nil {
					t.Fatal(err)
				}
				return read()
			}
			b := step()
			children := make([]model.ED2KRelayJob, n)
			for i, item := range b.Items {
				var state ed2kShareItemState
				if err := readED2KSharePrivate(item.Private, &state); err != nil {
					t.Fatal(err)
				}
				children[i], err = s.Get(ctx, state.File.RelayJobID)
				if err != nil {
					t.Fatal(err, b.Message, item.Message)
				}
				if i == 2 {
					continue
				}
				relayUntil(t, s, &children[i], "completed")
				if children[i].Attempt.ExecutorKind != []string{"pool", "primary"}[i] {
					t.Fatal("未触发混合回退", children[i])
				}
			}
			// 第二项复用首项目录后被拒绝，目录统一清理，回退主号的任务不再持有清理状态。
			if children[1].CleanupState != "none" || children[1].TempDirGroupID != "" {
				t.Fatal("回退主号后仍挂在共享目录", children[1])
			}
			if err := s.cleanup(ctx, &children[0]); err != nil || children[0].CleanupState != "done" || r.creates != 1 {
				t.Fatal("未统一回收中转目录", err, children[0])
			}
			b = step()
			if n == 3 {
				chosen, err := svc.PublishReady(ctx, b.ID, b.Revision)
				if err != nil || chosen.ReadyCount != 2 || chosen.ExcludedCount != 1 {
					t.Fatal(err, chosen)
				}
			}
			b = step()
			if !slices.Equal(owner.requested, []string{"81", "82"}) || owner.sent != 1 || b.Written != 2 || b.ShareURL == "" {
				t.Fatal("发布错误", b.Stage, b.Message, owner.requested)
			}
			if n == 3 {
				if b.Stage != "cleanup" || !slices.Equal(recycled, []string{"13"}) {
					t.Fatal("提前回收暂存目录", b.Stage, b.Message, recycled)
				}
				relayUntil(t, s, &children[2], "completed")
				b = step()
			}
			if b.Status != "completed" || !b.Finished || owner.sent != 1 || !slices.Equal(recycled, []string{"13", "12"}) || r.deleted != 1 || r.removed != 1 || r.posts != 1 || !slices.Equal(r.sent, []string{"2", "2", "123", "123"}[:n+1]) {
				t.Fatal(b.Status, b.Message, recycled, r.sent, r.deleted, r.removed)
			}
			files, err := filepath.Glob(filepath.Join(root, "tv", "*.strm"))
			if err != nil || len(files) != 2 || filepath.Base(files[0]) != "film1.strm" || filepath.Base(files[1]) != "film2.strm" {
				t.Fatal(files, err)
			}
		})
	}
}
