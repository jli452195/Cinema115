package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
)

func TestFlatShareWritesOriginalFilesWithoutOverwritingSameNames(t *testing.T) {
	f := &batchTransferFake{}
	s, db, input := setupShareTasks(t, nil)
	g := &STRMGenerator{Client: f, Cookie: s.Cookie, Root: s.Settings.root}
	w := NewShareWorkflow(f, g, s.Cookie, s.Settings, s.Settings.root, db)
	input.MinSizeMB = 0
	input.Password = ""
	input.Mode = "reshare"
	inputs := []GenerateInput{input, input}
	inputs[0].URL = "https://115.com/s/a?password=pass"
	inputs[1].URL = "https://115.com/s/b?password=pass"
	out, err := w.GenerateBatch(context.Background(), inputs)
	if err != nil || out[0].Err != nil || out[1].Err != nil {
		t.Fatal("合并生成失败", err, out)
	}
	if f.shares != 1 || len(f.shared) != 2 || f.shared[0].Directory || f.shared[1].Directory || f.shared[0].Name != "同名电影.mkv" {
		t.Fatal("分享根目录仍包含包装目录", f.shared)
	}
	if f.ownListCalls != 1 {
		t.Fatal("平铺分享没有复用已确认快照", f.ownListCalls)
	}
	for i, name := range []string{"同名电影.strm", "同名电影 (2).strm"} {
		data, err := os.ReadFile(filepath.Join(s.Settings.root, input.OutputDir, name))
		if err != nil || !strings.Contains(string(data), fmt.Sprintf("/%d", 11001+i)) || !strings.Contains(string(data), "/api/share115/own/") {
			t.Fatal("同名来源被覆盖或使用了错误文件 ID", name, err)
		}
	}
	// 重试第二个来源仍写入原来的后缀名称，且不会重写第一个来源。
	second := input
	second.URL = out[1].Result.ReshareURL
	second.CID = "0"
	second.Mode = "direct"
	r, err := g.Generate(context.WithValue(context.Background(), generationRootIDsKey{}, out[1].RetryRootIDs), second)
	if err != nil || r.Written != 1 || r.Files[0].Path != "同名电影 (2).strm" {
		t.Fatal("来源重试没有保持文件范围及名称", err)
	}
}

type folderBatchFake struct{ batchTransferFake }

func (f *folderBatchFake) ListForTransfer(_ context.Context, share *p115.ShareInfo, cid string, _ int, _ string) (*p115.SharePage, error) {
	if cid == "0" || cid == "" {
		return &p115.SharePage{OwnerID: "99", Count: 1, Files: []p115.ShareFile{{ID: "10", Name: "剧集", Directory: true}}}, nil
	}
	return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "11", Name: share.Code + ".mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 100}}}, nil
}

func (f *folderBatchFake) ReceiveShare(_ context.Context, share *p115.ShareInfo, _ []string, cid, _ string) error {
	f.received = append(f.received, share.Code)
	id := strconv.Itoa(2000 + len(f.received))
	f.names[id] = "剧集"
	f.drive[cid] = append(f.drive[cid], p115.ShareFile{ID: id, Name: "剧集", Directory: true})
	f.drive[id] = []p115.ShareFile{{ID: strconv.Itoa(3000 + len(f.received)), Name: share.Code + ".mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 100}}
	return nil
}

func (f *folderBatchFake) SendShare(ctx context.Context, ids []string, cookie string) (*p115.ShareInfo, error) {
	share, err := f.batchTransferFake.SendShare(ctx, ids, cookie)
	// 分享顺序与来源顺序相反，用内容校验区分同名目录，不能只按名称盲配。
	for i, j := 0, len(f.shared)-1; i < j; i, j = i+1, j-1 {
		f.shared[i], f.shared[j] = f.shared[j], f.shared[i]
	}
	return share, err
}

func TestMergedRootsScopeManifestAndPreferSHA1(t *testing.T) {
	first := p115.ShareFile{ID: "10", Name: "一/二", Directory: true}
	second := p115.ShareFile{ID: "20", Name: "一", Directory: true}
	empty := p115.ShareFile{ID: "40", Name: "空目录", Directory: true}
	items := []preparedShare{{
		roots: []p115.ShareFile{first, second, empty, {ID: "30", Name: "同名", Size: 1, SHA1: "ABC"}},
		trees: shareTrees{"10": {{path: `/"a":false:1`}}, "20": {{path: `/"b":false:1`}}},
	}}
	snapshot := generationSnapshot{Pages: map[generationSnapshotPageKey]*p115.SharePage{
		{CID: "10"}: {Count: 1, Files: []p115.ShareFile{{ID: "11", Name: "a", Size: 1}}},
		{CID: "20"}: {Count: 1, Files: []p115.ShareFile{{ID: "21", Name: "b", Size: 1}}},
		{CID: "40"}: {},
	}}
	roots := []p115.ShareFile{second, empty, first, {ID: "31", Name: "同名", Size: 1, SHA1: "DEF"}, {ID: "32", Name: "同名", Size: 1}, {ID: "33", Name: "同名", Size: 1, SHA1: "abc"}}
	snapshot.Roots = roots
	snapshot.Pages[generationSnapshotPageKey{CID: "0"}] = &p115.SharePage{Count: len(roots), Files: roots}
	if err := matchSharedRoots(context.Background(), items, snapshot); err != nil || strings.Join(items[0].ids, ",") != "10,20,40,33" {
		t.Fatal(items[0].ids, err)
	}
}

func TestMergedRootsReserveHashesAcrossSources(t *testing.T) {
	for _, dir := range []bool{false, true} {
		root := p115.ShareFile{ID: "10", Name: "同名", Directory: dir, Size: 1}
		items := []preparedShare{{roots: []p115.ShareFile{root}}, {roots: []p115.ShareFile{root}}}
		a, b := root, root
		a.ID, b.ID = "21", "22"
		snapshot := generationSnapshot{Pages: make(map[generationSnapshotPageKey]*p115.SharePage)}
		if dir {
			items[0].trees = shareTrees{"10": {{path: `/"a":false:1`, sha: "B"}}}
			items[1].trees = shareTrees{"10": {{path: `/"a":false:1`, sha: "A"}}}
			for id, sha := range map[string]string{"21": "A", "22": "B"} {
				snapshot.Pages[generationSnapshotPageKey{CID: id}] = &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "31", Name: "a", Size: 1, SHA1: sha}}}
			}
		} else {
			items[1].roots[0].SHA1, a.SHA1 = "A", "A"
		}
		snapshot.Roots = []p115.ShareFile{a, b}
		snapshot.Pages[generationSnapshotPageKey{CID: "0"}] = &p115.SharePage{Count: 2, Files: snapshot.Roots}
		if err := matchSharedRoots(context.Background(), items, snapshot); err != nil || items[0].ids[0] != "22" || items[1].ids[0] != "21" {
			t.Fatal(dir, items, err)
		}
		items[0].trees, items[1].trees = nil, nil
		items[1].roots[0].SHA1 = ""
		if dir {
			for i := range items {
				items[i].trees = shareTrees{"10": {{path: `/"a":false:1`}, {path: `/"cover":false:1`, sha: "C"}}}
				page := snapshot.Pages[generationSnapshotPageKey{CID: snapshot.Roots[i].ID}]
				page.Files = append(page.Files, p115.ShareFile{ID: "32", Name: "cover", Size: 1})
				page.Count++
			}
			snapshot.Pages[generationSnapshotPageKey{CID: "21"}].Files[1].SHA1 = "C"
		}
		if err := matchSharedRoots(context.Background(), items, snapshot); err == nil {
			t.Fatal("摘要不全且有歧义时仍按顺序匹配", dir)
		}
	}
}

func TestFlatSharePreservesOriginalFoldersAndMatchesTheirContents(t *testing.T) {
	f := &folderBatchFake{}
	s, db, input := setupShareTasks(t, nil)
	g := &STRMGenerator{Client: f, Cookie: s.Cookie, Root: s.Settings.root}
	w := NewShareWorkflow(f, g, s.Cookie, s.Settings, s.Settings.root, db)
	input.MinSizeMB = 0
	input.Password = ""
	input.Mode = "reshare"
	inputs := []GenerateInput{input, input}
	inputs[0].URL = "https://115.com/s/a?password=pass"
	inputs[1].URL = "https://115.com/s/b?password=pass"
	out, err := w.GenerateBatch(context.Background(), inputs)
	if err != nil || out[0].Err != nil || out[1].Err != nil {
		t.Fatal("文件夹合并失败", err, out)
	}
	for _, root := range f.shared {
		if root.Name != "剧集" || !root.Directory {
			t.Fatal("没有保留原始目录", root)
		}
	}
	for i, relative := range []string{"剧集 (2)/a.strm", "剧集/b.strm"} {
		data, err := os.ReadFile(filepath.Join(s.Settings.root, input.OutputDir, filepath.FromSlash(relative)))
		if err != nil || !strings.Contains(string(data), fmt.Sprintf("/%d", 13001+i)) {
			t.Fatal("同名目录混淆了来源或子文件", relative, err)
		}
	}
	if out[0].RetryRootIDs[0] != "12001" || out[1].RetryRootIDs[0] != "12002" {
		t.Fatal("来源范围使用了网盘 ID 而非新分享 ID")
	}
	if f.ownListCalls != 3 {
		t.Fatal("嵌套分享没有复用根目录及两个子目录快照", f.ownListCalls)
	}
}
