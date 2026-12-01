package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
)

type ed2kSharePublishFake struct {
	drive            map[string][]p115.ShareFile
	shared           map[string][]p115.ShareFile
	root             p115.DriveDirectory
	rootReads        int
	rootReadErr      error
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
	if !exists || offset != 0 {
		return nil, errors.New("读取未预期的分享分页")
	}
	return &p115.SharePage{Count: len(files), OwnerID: "42", Files: files}, nil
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
	sharedDir1, sharedDir2 := dir1, dir2
	sharedDir1.ID, sharedDir2.ID = "811", "812"
	f.shared = map[string][]p115.ShareFile{
		"0": {sharedDir2, sharedDir1}, "811": {receivedOne}, "812": {{ID: "814", Name: "包装", Directory: true}}, "814": {receivedTwo},
	}
	account := P115Account{ID: "main", Primary: true, UID: "42", Cookie: "UID=42_X1_2"}
	settings := AutomationSettings{AccountID: account.ID, FixedSharePassword: "ab12", Generation: GenerateInput{BaseURL: "http://example.test", OutputDir: "ed2k"}}
	s := &ShareTasks{OwnClient: f, Generator: &STRMGenerator{Client: f, Root: root}, Settings: &AutomationStore{root: root}}
	return s, f, ED2KSharePublishInput{Account: account, DirectoryID: "11", DirectoryName: f.root.Name, Settings: settings, Members: []ED2KSharePublishMember{
		{DirectoryName: dir1.Name, DirectoryID: dir1.ID, File: one},
		{DirectoryName: dir2.Name, DirectoryID: dir2.ID, File: two},
	}}
}

func TestED2KSharePublishSharesSelectedSiblingDirectoriesAndWritesFlatSTRM(t *testing.T) {
	s, client, input := setupED2KSharePublisher(t)
	ctx := context.Background()
	var persisted ED2KSharePublishState
	checkpoint := func(_ context.Context, state ED2KSharePublishState) error {
		persisted = state
		return nil
	}
	client.beforeSend = func() {
		if !persisted.Attempted || persisted.Code != "" {
			t.Fatal("分享写入前未保存意图", persisted)
		}
	}
	var state ED2KSharePublishState
	result, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || !slices.Equal(client.requested, []string{"21", "22"}) || client.configured != 1 || persisted.URL() != result.ReshareURL || client.rootReads != 1 {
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
	result, err = s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || client.sent != 1 || client.configured != 1 || result.ConflictRenamed != 0 || client.rootReads != 1 {
		t.Fatal("重试重复发布或写入", result, err, client.sent)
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
	client.shared["814"][0].SHA1 = strings.Repeat("C", 40)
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
	client.shared["814"][0].SHA1 = input.Members[1].File.SHA1
	result, err := s.PublishED2KShare(ctx, input, &state, checkpoint)
	if err != nil || result.Written != 2 || client.sent != 1 {
		t.Fatal("核验通过后应复用原分享生成", result, err, client.sent)
	}
}
