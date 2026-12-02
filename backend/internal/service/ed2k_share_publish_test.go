package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type ed2kSharePublishFake struct {
	drive            map[string][]p115.ShareFile
	shared           map[string][]p115.ShareFile
	root             p115.DriveDirectory
	rootReads        int
	rootReadErr      error
	sharePageSize    int
	requested        []string
	sent, configured int
	sendErr          error
	beforeSend       func()
}

func (f *ed2kSharePublishFake) DriveFiles(_ context.Context, cid string, offset int, _ string) (*p115.SharePage, error) {
	if cid == f.root.CID {
		return nil, errors.New("根目录须通过完整快照读取")
	}
	files := f.drive[cid]
	return &p115.SharePage{Count: len(files), Offset: offset, Files: files}, nil
}

func (f *ed2kSharePublishFake) ReadDirectoryFiles(_ context.Context, cid, _ string) (p115.DriveDirectory, []p115.ShareFile, error) {
	f.rootReads++
	return f.root, f.drive[cid], f.rootReadErr
}

func (f *ed2kSharePublishFake) List(_ context.Context, _ *p115.ShareInfo, cid string, offset int, _ string) (*p115.SharePage, error) {
	files, exists := f.shared[cid]
	if !exists || offset < 0 || offset > len(files) || f.sharePageSize == 0 && offset != 0 {
		return nil, errors.New("读取未预期的分享分页")
	}
	end := len(files)
	if f.sharePageSize > 0 {
		end = min(end, offset+f.sharePageSize)
	}
	return &p115.SharePage{Count: len(files), Offset: offset, OwnerID: "42", Files: files[offset:end]}, nil
}

func (f *ed2kSharePublishFake) SendShare(_ context.Context, ids []string, _ string) (*p115.ShareInfo, error) {
	f.sent++
	f.requested = append([]string(nil), ids...)
	if f.beforeSend != nil {
		f.beforeSend()
	}
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &p115.ShareInfo{Code: "batch1"}, nil
}

func (f *ed2kSharePublishFake) ConfigureShare(_ context.Context, share *p115.ShareInfo, password, _ string) error {
	f.configured++
	share.Password = password
	return nil
}

func (*ed2kSharePublishFake) DeleteDirectory(context.Context, string, string) error {
	return errors.New("禁止回收分享发布目录")
}

func setupED2KSharePublisher(t *testing.T) (*ShareTasks, *ed2kSharePublishFake, ED2KSharePublishInput) {
	t.Helper()
	root := t.TempDir()
	one := p115.ShareFile{ID: "31", Name: "同名.mkv", Size: 128, SHA1: strings.Repeat("A", 40)}
	two := p115.ShareFile{ID: "32", Name: "同名.mkv", Size: 128, SHA1: strings.Repeat("B", 40)}
	dir1, dir2 := p115.ShareFile{ID: "21", Name: "member1", Directory: true}, p115.ShareFile{ID: "22", Name: "member2", Directory: true}
	f := &ed2kSharePublishFake{drive: map[string][]p115.ShareFile{
		"11": {dir1, dir2, {ID: "23", Name: "excluded", Directory: true}},
		"21": {one}, "22": {{ID: "24", Name: "包装", Directory: true}}, "24": {two},
	}, root: p115.DriveDirectory{CID: "11", ParentCID: "0", Name: "Cinema115-ED2K分享-batch"}}
	receivedOne, receivedTwo := one, two
	receivedOne.ID, receivedTwo.ID = "901", "902"
	f.shared = map[string][]p115.ShareFile{
		"0": {receivedTwo, receivedOne},
	}
	account := P115Account{ID: "main", Primary: true, UID: "42", Cookie: "UID=42_X1_2"}
	settings := AutomationSettings{AccountID: account.ID, FixedSharePassword: "ab12", Generation: GenerateInput{BaseURL: "http://example.test", OutputDir: "ed2k"}}
	s := &ShareTasks{OwnClient: f, Generator: &STRMGenerator{Client: f, Root: root}, Settings: &AutomationStore{root: root}}
	return s, f, ED2KSharePublishInput{Account: account, DirectoryID: "11", DirectoryName: f.root.Name, Settings: settings,
		BatchDirectories: map[string]string{dir1.ID: dir1.Name, dir2.ID: dir2.Name, "23": "excluded"}, Members: []ED2KSharePublishMember{
			{DirectoryName: dir1.Name, DirectoryID: dir1.ID, File: one},
			{DirectoryName: dir2.Name, DirectoryID: dir2.ID, File: two},
		}}
}

func TestED2KSharePublishSharesOnlyVideoFilesAndWritesFlatSTRM(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	ctx := context.Background()
	var persisted ED2KSharePublishState
	checkpoint := func(_ context.Context, state ED2KSharePublishState) error {
		persisted = state
		return nil
	}
	client.beforeSend = func() {
		if !persisted.Attempted || !persisted.Flat || persisted.Code != "" || !persisted.RecycleRootVerified {
			t.Fatal("分享写入前未保存意图", persisted)
		}
	}
	var state ED2KSharePublishState
	result, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || !slices.Equal(client.requested, []string{"31", "32"}) || client.configured != 1 || persisted.URL() != result.ReshareURL || client.rootReads != 1 || !state.RecycleRootVerified {
		t.Fatal("分享或生成结果错误", result, client.requested, persisted, err)
	}
	for name, fileID := range map[string]string{"同名.strm": "901", "同名 (2).strm": "902"} {
		contents, err := os.ReadFile(filepath.Join(result.Directory, name))
		if err != nil || !strings.Contains(string(contents), "/batch1/") || !strings.HasSuffix(string(contents), "/ab12/"+fileID+"\n") {
			t.Fatal("同名文件的分享身份错误", name, string(contents), err)
		}
	}
	// 重试沿用已知分享，且 115 重排条目也不会改变同名文件的对应关系。
	slices.Reverse(client.shared["0"])
	client.sharePageSize = 1
	result, err = s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || client.sent != 1 || client.configured != 1 || result.ConflictRenamed != 0 || client.rootReads != 1 {
		t.Fatal("重试重复发布或写入", result, err, client.sent)
	}
}

func TestED2KSharePublishUnexpectedRootEntryOnlyBlocksRecycleProof(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	client.drive["11"] = append(client.drive["11"], p115.ShareFile{ID: "25", Name: "未登记目录", Directory: true})
	var state, persisted ED2KSharePublishState
	result, err := s.PublishED2KShare(context.Background(), input, &state, func(_ context.Context, next ED2KSharePublishState) error {
		persisted = next
		return nil
	})
	if err != nil || result.Written != 2 || !slices.Equal(client.requested, []string{"31", "32"}) || client.rootReads != 1 {
		t.Fatal("额外条目不应影响已核对的分享成员", result, client.requested, err)
	}
	if state.RecycleRootVerified || persisted.RecycleRootVerified {
		t.Fatal("含未登记条目的根目录不能用于自动回收")
	}
}

func TestMatchesED2KShareRecycleRoot(t *testing.T) {
	member := p115.ShareFile{ID: "21", Name: "member1", Directory: true}
	known := map[string]string{"21": "member1", "23": "excluded"}
	for _, tc := range []struct {
		name    string
		entries []p115.ShareFile
		known   map[string]string
		want    bool
	}{
		{name: "已登记排除项可以缺失", entries: []p115.ShareFile{member}, known: known, want: true},
		{name: "没有批次清单时不能确认空目录"},
		{name: "同一条目重复", entries: []p115.ShareFile{member, member}, known: known},
		{name: "排除项被改名", entries: []p115.ShareFile{member, {ID: "23", Name: "已改名", Directory: true}}, known: known},
		{name: "文件不能冒充目录", entries: []p115.ShareFile{{ID: "21", Name: "member1"}}, known: known},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesED2KShareRecycleRoot(tc.entries, tc.known); got != tc.want {
				t.Fatalf("回收核验=%v，预期=%v", got, tc.want)
			}
		})
	}
}

func TestED2KSharePublishRejectsChangedRootIdentity(t *testing.T) {
	for _, field := range []string{"CID", "父目录", "目录名"} {
		t.Run(field, func(t *testing.T) {
			s, client, input := setupED2KSharePublisher(t)
			switch field {
			case "CID":
				client.root.CID = "10"
			case "父目录":
				client.root.ParentCID = "10"
			case "目录名":
				client.root.Name = "其他目录"
			}
			var state ED2KSharePublishState
			_, err := s.PublishED2KShare(context.Background(), input, &state, func(context.Context, ED2KSharePublishState) error {
				t.Fatal("根目录身份不一致时不应记录分享意图")
				return nil
			})
			if !errors.Is(err, ErrGenerationInput) || client.rootReads != 1 || client.sent != 0 {
				t.Fatalf("应拒绝根目录身份变化: 读取 %d 次，发布 %d 次，错误 %v", client.rootReads, client.sent, err)
			}
		})
	}
}

func TestED2KSharePublishRootReadKeepsRateLimitDeferral(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	retryAt := time.Now().Add(time.Minute)
	client.rootReadErr = &p115.CloudRequestDeferredError{RetryAt: retryAt}
	var state ED2KSharePublishState
	_, err := s.PublishED2KShare(context.Background(), input, &state, func(context.Context, ED2KSharePublishState) error {
		t.Fatal("等待目录核对时不应记录分享意图")
		return nil
	})
	if !errors.Is(err, errED2KSharePublishRootRead) || !errors.Is(err, errED2KShareFilePending) ||
		!p115.CloudRequestRetryAt(err).Equal(retryAt) || client.sent != 0 {
		t.Fatalf("读取根目录的限速应该保留调度信息: 发布 %d 次，错误 %v", client.sent, err)
	}
}

func TestED2KSharePublishDoesNotResendUnknownCreation(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	client.sendErr = context.DeadlineExceeded
	var state ED2KSharePublishState
	checkpoint := func(context.Context, ED2KSharePublishState) error { return nil }
	for range 2 {
		_, err := s.PublishED2KShare(context.Background(), input, &state, checkpoint)
		if !errors.Is(err, ErrED2KShareCreationUncertain) {
			t.Fatal("应保留分享创建结果待核对", err)
		}
	}
	if client.sent != 1 || client.configured != 0 || !state.Attempted || state.Code != "" {
		t.Fatal("重复创建未确认的分享", state, client.sent)
	}
}

func TestED2KSharePublishReschedulesCreationDeferredBeforeSend(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	retryAt := time.Now().Add(time.Minute)
	client.sendErr = &p115.CloudRequestDeferredError{RetryAt: retryAt}
	var persisted ED2KSharePublishState
	checkpoint := func(_ context.Context, state ED2KSharePublishState) error {
		persisted = state
		return nil
	}
	var state ED2KSharePublishState
	ctx := context.Background()
	_, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if errors.Is(err, ErrED2KShareCreationUncertain) || !p115.CloudRequestRetryAt(err).Equal(retryAt) || state.Attempted || persisted.Attempted {
		t.Fatal("创建可重调度前须清除未发出的请求意图", state, persisted, err)
	}
	client.sendErr = nil
	state = persisted
	result, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || client.sent != 2 || client.configured != 1 {
		t.Fatal("重新调度后应成功创建并生成一次", result, err, client.sent, client.configured)
	}
}

func TestED2KSharePublishRejectsChangedCloudFile(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	client.drive["24"][0].SHA1 = strings.Repeat("C", 40)
	var state ED2KSharePublishState
	checkpoint := func(context.Context, ED2KSharePublishState) error { return nil }
	_, err := s.PublishED2KShare(context.Background(), input, &state, checkpoint)
	if !errors.Is(err, ErrGenerationInput) || client.sent != 0 || state.Attempted {
		t.Fatal("发生身份冲突时不应发出分享请求", state, client.sent, err)
	}
}

func TestED2KSharePublishWaitsForExactSharedContents(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	client.shared["0"][0].SHA1 = strings.Repeat("C", 40)
	var state ED2KSharePublishState
	checkpoint := func(context.Context, ED2KSharePublishState) error { return nil }
	ctx := context.Background()
	_, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if !errors.Is(err, p115.ErrShareSnapshotPending) || state.URL() == "" {
		t.Fatal("分享内容未完整核对，应保存原分享并等待快照", state, err)
	}
	if _, err := os.Stat(filepath.Join(s.Settings.root, "ed2k")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("核验通过前不应生成 STRM", err)
	}
	client.shared["0"][0].SHA1 = input.Members[1].File.SHA1
	result, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || client.sent != 1 {
		t.Fatal("核验通过后应复用原分享生成", result, err, client.sent)
	}
}

func TestED2KSharePublishRejectsDirectoryInNewShareButResumesLegacyShare(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	flat := client.shared["0"]
	client.shared["0"] = []p115.ShareFile{
		{ID: "811", Name: "member1", Directory: true},
		{ID: "812", Name: "member2", Directory: true},
	}
	client.shared["811"] = []p115.ShareFile{flat[1]}
	client.shared["812"] = []p115.ShareFile{flat[0]}
	checkpoint := func(context.Context, ED2KSharePublishState) error { return nil }
	state := ED2KSharePublishState{Attempted: true, Configured: true, Code: "existing", Password: "ab12", Flat: true}
	if _, err := s.PublishED2KShare(context.Background(), input, &state, checkpoint); !errors.Is(err, p115.ErrShareSnapshotPending) {
		t.Fatalf("新分享含目录时不能写入 STRM：%v", err)
	}
	state.Flat = false
	got, err := s.PublishED2KShare(context.Background(), input, &state, checkpoint)
	if err != nil || got.Written != 2 || client.sent != 0 {
		t.Fatalf("旧分享应使用原链接恢复：%+v, %v", got, err)
	}
}

func TestED2KShareFlatWorkspaceReusesExactRootSnapshot(t *testing.T) {
	for _, altered := range []bool{false, true} {
		name := "复用移动后快照"
		if altered {
			name = "同路径同内容但文件 ID 已更换"
		}
		t.Run(name, func(t *testing.T) {
			s, client, input := setupED2KSharePublisher(t)
			input.FlatWorkspace = true
			input.Members[1].File.Name, client.shared["0"][0].Name = "另一部.mkv", "另一部.mkv"
			root := &ed2kSharePublishRootSnapshot{directory: client.root}
			for _, member := range input.Members {
				root.entries = append(root.entries, member.File)
			}
			if altered {
				root.entries[0].ID = "99"
			}
			input.RootSnapshot, client.rootReadErr = root, errors.New("禁止重复读取工作目录")
			for i := range input.Members {
				input.Members[i].DirectoryID, input.Members[i].DirectoryName = "9", "共同暂存目录"
			}
			var state ED2KSharePublishState
			result, err := s.PublishED2KShare(context.Background(), input, &state, func(context.Context, ED2KSharePublishState) error { return nil })
			if altered {
				if !errors.Is(err, ErrGenerationInput) || state.Attempted || client.sent != 0 {
					t.Fatalf("工作目录的原文件 ID 无法核对时不应发布：%+v，%v", state, err)
				}
			} else if err != nil || result.Written != 2 || !slices.Equal(client.requested, []string{"31", "32"}) || state.RecycleRootVerified {
				t.Fatalf("应按已核验文件 ID 平铺分享：%+v，%v", result, err)
			}
			if client.rootReads != 0 {
				t.Fatalf("重复读取工作目录 %d 次", client.rootReads)
			}
		})
	}
}

type ed2kShareFlatMoveDrive struct {
	*ed2kSTRMClientStub
	move func([]string, string, string) error
}

func (d *ed2kShareFlatMoveDrive) MoveEntriesBatch(_ context.Context, ids []string, cid, cookie string) error {
	return d.move(ids, cid, cookie)
}

type ed2kShareFlatMoveStore struct {
	ED2KShareStore
	persisted ed2kShareBatchState
}

func (s *ed2kShareFlatMoveStore) SaveED2KShareBatch(_ context.Context, batch model.ED2KShareBatch) (int64, error) {
	var next ed2kShareBatchState
	if err := json.Unmarshal(batch.Private, &next); err != nil {
		return 0, err
	}
	s.persisted = next
	return batch.Revision + 1, nil
}

func TestED2KShareFlatMoveReconcilesIncompleteReceiptBeforeAnotherWrite(t *testing.T) {
	const batchID = "batch123"
	ctx := context.Background()
	account := P115Account{Cookie: "UID=42_X1_2"}
	state := ed2kShareBatchState{
		Layout: "flat", StagingParentCID: "7",
		Staging: ed2kShareDirectoryState{CID: "8", Name: ed2kShareStagingName(batchID)},
		Root:    ed2kShareDirectoryState{CID: "11", Name: ed2kShareRootName(batchID)},
	}
	var files []p115.ShareFile
	var members []ED2KSharePublishMember
	for i := range p115.DriveMutationBatchLimit + 1 {
		file := p115.ShareFile{ID: fmt.Sprint(100 + i), Name: fmt.Sprintf("%d.mkv", i), Size: 128, SHA1: strings.Repeat("A", 40)}
		files = append(files, file)
		members = append(members, ED2KSharePublishMember{DirectoryID: state.Staging.CID, DirectoryName: state.Staging.Name, File: file})
	}
	store := &ed2kShareFlatMoveStore{}
	var moves, present int
	drive := &ed2kShareFlatMoveDrive{ed2kSTRMClientStub: &ed2kSTRMClientStub{t: t}}
	drive.listing = func(cid, cookie string) (p115.DriveDirectory, []p115.ShareFile, error) {
		if cookie != account.Cookie {
			t.Fatal("读取使用了其他凭据")
		}
		if cid == state.Staging.CID {
			return p115.DriveDirectory{CID: cid, ParentCID: state.StagingParentCID, Name: state.Staging.Name}, files[present:], nil
		}
		return p115.DriveDirectory{CID: cid, ParentCID: "0", Name: state.Root.Name}, files[:present], nil
	}
	drive.move = func(ids []string, cid, cookie string) error {
		moves++
		if cid != state.Root.CID || cookie != account.Cookie || !slices.Equal(store.persisted.MovePending, ids) {
			t.Fatal("移动未固定目录与凭据，或写入意图尚未保存")
		}
		if moves == 1 {
			if len(ids) != p115.DriveMutationBatchLimit {
				t.Fatal("首批移动数量错误", ids)
			}
			present = len(ids) - 1
			return context.DeadlineExceeded
		}
		if !slices.Equal(ids, []string{files[len(files)-1].ID}) {
			t.Fatal("只能提交剩余一条未发出的文件", ids)
		}
		present++
		return nil
	}
	s := &ED2KShareService{store: store, drive: drive}
	batch := model.ED2KShareBatch{ID: batchID}
	beforeWrite := func() error { return nil }
	for range 2 {
		if root, err := s.prepareFlatED2KSharePublication(ctx, ctx, &batch, &state, account, members, beforeWrite); root != nil || !errors.Is(err, errED2KShareFilePending) || moves != 1 {
			t.Fatalf("移动回执不全时必须只核对原操作：%+v，%d，%v", root, moves, err)
		}
		state = store.persisted
	}
	present = p115.DriveMutationBatchLimit
	root, err := s.prepareFlatED2KSharePublication(ctx, ctx, &batch, &state, account, members, beforeWrite)
	if err != nil || root == nil || !matchesED2KShareFlatWorkspace(root.entries, members) || moves != 2 || len(store.persisted.MovePending) != 0 {
		t.Fatalf("核对原回执后应只移动剩余条目：%+v，%d，%v", root, moves, err)
	}
}
