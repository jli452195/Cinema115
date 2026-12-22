package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
)

type shareListFunc func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error)

func (f shareListFunc) List(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	return f(ctx, share, cid, offset, cookie)
}

func generationOptions(t *testing.T) GenerateInput {
	t.Helper()
	return GenerateInput{URL: "https://115.com/s/demo?password=old", Password: "abcd", BaseURL: "http://192.168.0.24:3002", OutputDir: "strm", MinSizeMB: 1, Recursive: true}
}

func TestDirectShareKeepsPartialWritesOnErrorOrCancellation(t *testing.T) {
	for _, cause := range []error{errors.New("下一页读取失败"), context.Canceled} {
		t.Run(cause.Error(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			input := generationOptions(t)
			root := t.TempDir()
			dir := filepath.Join(root, input.OutputDir)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(dir, "movie.strm")
			if err := os.WriteFile(old, []byte("保留"), 0600); err != nil {
				t.Fatal(err)
			}
			client := shareListFunc(func(ctx context.Context, _ *p115.ShareInfo, _ string, offset int, _ string) (*p115.SharePage, error) {
				if offset == 2 {
					if cause == context.Canceled {
						cancel()
						return nil, ctx.Err()
					}
					return nil, cause
				}
				name := []string{"movie.mkv", "movie (2).mkv"}[offset]
				return &p115.SharePage{Count: 3, Offset: offset, Files: []p115.ShareFile{{ID: strconv.Itoa(offset + 1), Name: name, Size: 2 << 20, SHA1: strings.Repeat("a", 40)}}}, nil
			})
			g := &STRMGenerator{Client: client, Root: root, Cookie: func() string { return "test" }}
			result, err := g.Generate(ctx, input)
			if !errors.Is(err, cause) || result == nil || result.Written != 1 || result.TotalFiles() != 2 || result.Failed != 0 || result.ConflictRenamed != 0 {
				t.Fatal("中断时未返回已完成部分或原始错误", err)
			}
			if data, err := os.ReadFile(old); err != nil || string(data) != "保留" {
				t.Fatal("覆盖了原有文件")
			}
			if _, err := os.Stat(filepath.Join(dir, "movie (3).strm")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("分页中断时不应提前写入冲突文件")
			}
			file := result.Files[1]
			if data, err := os.ReadFile(filepath.Join(dir, "movie (2).strm")); err != nil || string(data) != file.Content {
				t.Fatal("中断前的完整文件丢失", err)
			}
		})
	}
}

func TestShareSnapshotStillValidatesBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		name               string
		size, count, pages int
		want               string
	}{
		{"缺页", 1, 2, 1, "缺少目录页"},
		{"超过页数", 1, 501, 501, "500 页"},
		{"超过视频数", 1000, 11000, 11, "10000 个视频"},
		{"超过条目数", 1000, 21000, 21, "20000 个条目"},
		{"缺少选定来源", 1, 1, 1, "缺少本来源"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := generationSnapshot{ShareCode: "demo", RootCID: "0", Pages: map[generationSnapshotPageKey]*p115.SharePage{}}
			for page := range tc.pages {
				offset := page * tc.size
				p := &p115.SharePage{Offset: offset, Count: tc.count}
				for index := range tc.size {
					id := strconv.Itoa(offset + index + 1)
					f := p115.ShareFile{ID: id, Name: id + ".mkv", SHA1: strings.Repeat("A", 40), Size: 2 << 20}
					if tc.count > 20000 && id != "1" {
						f.Name = "skip.txt"
					}
					p.Files = append(p.Files, f)
				}
				snap.Pages[generationSnapshotPageKey{CID: "0", Offset: offset}] = p
			}
			ctx := context.WithValue(context.Background(), generationSnapshotKey{}, snap)
			if tc.count == 1 {
				ctx = context.WithValue(ctx, generationRootIDsKey{}, []string{"1", "2"})
			}
			g := &STRMGenerator{Root: t.TempDir(), Cookie: func() string { return "test" }}
			input := generationOptions(t)
			input.Mode = "direct"
			if result, err := g.Generate(ctx, input); err == nil || !strings.Contains(err.Error(), tc.want) || result != nil {
				t.Fatal("转存快照校验未生效", err)
			}
			if _, err := os.Stat(filepath.Join(g.Root, input.OutputDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("快照校验失败前写入了文件")
			}
		})
	}
}

func TestDirectSharePathLargeRoot(t *testing.T) {
	list := func(_ context.Context, _ string, offset int) (*p115.SharePage, error) {
		p := &p115.SharePage{Count: 21001, Offset: offset, Files: make([]p115.ShareFile, min(1000, 21001-offset))}
		if offset == 21000 {
			p.Files[0] = p115.ShareFile{ID: "123", Name: "电影", Directory: true}
		}
		return p, nil
	}
	in := GenerateInput{Mode: "direct", SharePath: "/电影"}
	if out, err := resolveSharePath(context.Background(), in, list); err != nil || out.CID != "123" {
		t.Fatal("未定位大目录下的分享路径", err)
	}
	in.Mode = "reshare"
	if _, err := resolveSharePath(context.Background(), in, list); !errors.Is(err, ErrGenerationInput) {
		t.Fatal("转存定位上限被放开", err)
	}
}

func TestEmptyPasswordGenerationRejectedBeforeCloud(t *testing.T) {
	input := generationOptions(t)
	input.URL, input.Password = "https://115.com/s/demo", ""
	g := &STRMGenerator{Root: t.TempDir(), Cookie: func() string { return "cookie" }, Client: shareListFunc(func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error) {
		t.Error("empty password reached cloud")
		return nil, errors.New("unexpected call")
	})}
	if _, err := g.Generate(context.Background(), input); !errors.Is(err, ErrGenerationInput) {
		t.Fatal(err)
	}
	fake := &transferFake{}
	w, in := setupWorkflow(t, fake)
	in.URL, in.Password = "https://115.com/s/demo", ""
	if _, err := w.Generate(context.Background(), in); !errors.Is(err, ErrGenerationInput) {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 || fake.listCalls != 0 {
		t.Fatal("invalid source started reshare")
	}
}

func TestInvalidVideoSHA1PreventsAllOutput(t *testing.T) {
	for _, hash := range []string{"", "invalid", strings.Repeat("G", 40)} {
		t.Run(hash, func(t *testing.T) {
			root := t.TempDir()
			input := generationOptions(t)
			g := &STRMGenerator{Root: root, Cookie: func() string { return "cookie" }, Client: shareListFunc(func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error) {
				return &p115.SharePage{Count: 2, Files: []p115.ShareFile{
					{ID: "1", Name: "valid.mkv", Size: 2 << 20, SHA1: strings.Repeat("a", 40)},
					{ID: "2", Name: "invalid.mkv", Size: 2 << 20, SHA1: hash},
				}}, nil
			})}
			if _, err := g.Generate(context.Background(), input); err == nil {
				t.Fatal("invalid SHA1 accepted")
			}
			if _, err := os.Stat(filepath.Join(root, input.OutputDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("generation wrote output before validating all files", err)
			}
		})
	}
}

func TestSTRMFailureCountExcludesUnprocessedFiles(t *testing.T) {
	root := t.TempDir()
	input := generationOptions(t)
	// 用普通文件占据所需父目录，模拟真正无法通过改名规避的写入失败。
	if err := os.MkdirAll(filepath.Join(root, input.OutputDir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, input.OutputDir, "Series"), []byte("已有内容"), 0600); err != nil {
		t.Fatal(err)
	}
	client := shareListFunc(func(_ context.Context, _ *p115.ShareInfo, cid string, _ int, _ string) (*p115.SharePage, error) {
		if cid == "0" {
			return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "dir", Name: "Series", Directory: true}}}, nil
		}
		return &p115.SharePage{Count: 2, Files: []p115.ShareFile{{ID: "1", Name: "a.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}, {ID: "2", Name: "b.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
	})
	result, err := (&STRMGenerator{Root: root, Client: client, Cookie: func() string { return "test-cookie" }}).Generate(context.Background(), input)
	if err == nil || result == nil || result.Written != 0 || result.Failed != 1 || len(result.Files) != 2 {
		t.Fatal("写入失败与未处理文件统计错误", err)
	}
}

func TestGenerateRecursivePaginatedDirectory(t *testing.T) {
	input := generationOptions(t)
	calls := 0
	client := shareListFunc(func(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
		calls++
		if share.Password != "abcd" || cookie != "test-cookie" {
			t.Fatal("未传递独立提取码或当前会话")
		}
		if cid == "0" && offset == 0 {
			return &p115.SharePage{Count: 5, Files: []p115.ShareFile{{ID: "dir", Name: "Series", Directory: true}, {ID: "1", Name: "sample.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}, {ID: "2", Name: "sample.MP4", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
		}
		if cid == "0" && offset == 3 {
			return &p115.SharePage{Count: 5, Files: []p115.ShareFile{{ID: "3", Name: "字幕.srt", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}, {ID: "4", Name: "small.mp4", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 100}}}, nil
		}
		if cid == "dir" && offset == 0 {
			return &p115.SharePage{Count: 2, Files: []p115.ShareFile{{ID: "5", Name: "电影.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}, {ID: "6", Name: `../../CON.mp4`, SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
		}
		return nil, fmt.Errorf("意外分页 %s/%d", cid, offset)
	})
	g := &STRMGenerator{Root: t.TempDir(), Client: client, Cookie: func() string { return "test-cookie" }}
	result, err := g.Generate(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(result.Files) != 4 || result.Skipped != 2 {
		t.Fatalf("分页或过滤错误：calls=%d files=%d skipped=%d", calls, len(result.Files), result.Skipped)
	}
	if result.Directory != filepath.Join(g.Root, input.OutputDir) || result.Written != 4 {
		t.Fatal("未直接写入所选目录")
	}
	paths := make(map[string]bool)
	for _, entry := range result.Files {
		if !filepath.IsLocal(filepath.FromSlash(entry.Path)) || strings.Contains(entry.Path, "../") {
			t.Fatalf("不安全的输出路径：%s", entry.Path)
		}
		if paths[strings.ToLower(entry.Path)] {
			t.Fatal("同名媒体覆盖")
		}
		paths[strings.ToLower(entry.Path)] = true
		body, err := os.ReadFile(filepath.Join(g.Root, input.OutputDir, filepath.FromSlash(entry.Path)))
		if err != nil || string(body) != entry.Content {
			t.Fatal("服务器保存内容不正确")
		}
		u, err := url.Parse(strings.TrimSpace(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		if u.Host != "192.168.0.24:3002" || !strings.HasPrefix(u.Path, "/api/share115/demo/0123456789ABCDEF0123456789ABCDEF01234567/abcd/") || u.RawQuery != "" {
			t.Fatalf("生成了错误的播放地址：%s", u.Redacted())
		}
	}
	for _, name := range []string{"sample.strm", "sample (2).strm", "Series/电影.strm"} {
		if !paths[strings.ToLower(name)] {
			t.Fatalf("缺少文件 %s", name)
		}
	}
	second, err := g.Generate(context.Background(), input)
	if err != nil || second.Directory != result.Directory || second.Written != 4 {
		t.Fatal("重复生成应重新写入所有 STRM")
	}
	input.OutputDir = "strm2"
	third, err := g.Generate(context.Background(), input)
	if err != nil || third.Directory != filepath.Join(g.Root, input.OutputDir) || third.Written != 4 {
		t.Fatal("切换目录后应直接写入新目录")
	}
}

func TestGenerationFailureDoesNotLeavePartialFiles(t *testing.T) {
	upstreamErr := errors.New("上游不可用")
	for _, mode := range []string{"empty", "filtered", "upstream", "duplicate", "incomplete", "cycle", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			root := t.TempDir()
			g := &STRMGenerator{Root: root, Cookie: func() string { return "cookie" }, Client: shareListFunc(func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error) {
				switch mode {
				case "empty":
					return &p115.SharePage{}, nil
				case "filtered":
					return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "1", Name: "notes.txt"}}}, nil
				case "upstream":
					return nil, upstreamErr
				case "duplicate":
					return &p115.SharePage{Count: 2, Files: []p115.ShareFile{{ID: "1", Name: "a.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}, {ID: "1", Name: "a.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
				case "incomplete":
					return &p115.SharePage{Count: 10}, nil
				case "cycle":
					return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "0", Name: "parent", Directory: true}}}, nil
				default:
					cancel()
					return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "1", Name: "a.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
				}
			})}
			input := generationOptions(t)
			result, err := g.Generate(ctx, input)
			if err == nil || result != nil {
				t.Fatal("失败的扫描不能返回生成成功")
			}
			if mode == "upstream" && !errors.Is(err, upstreamErr) {
				t.Fatal("丢失上游错误链")
			}
			if mode == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal("未响应取消")
			}
			if (mode == "empty" || mode == "filtered") && !errors.Is(err, ErrNoMedia) {
				t.Fatal("空结果未给出过滤提示")
			}
			files, err := os.ReadDir(root)
			if err != nil || len(files) != 0 {
				t.Fatal("失败后留下了部分输出")
			}
		})
	}
}

func TestGenerationRejectsInvalidConfigBeforeNetwork(t *testing.T) {
	for _, mutate := range []func(*GenerateInput){
		func(i *GenerateInput) { i.OutputDir = "../escape" },
		func(i *GenerateInput) { i.OutputDir = "/strm/../escape" },
		func(i *GenerateInput) { i.OutputDir = "/" },
		func(i *GenerateInput) { i.BaseURL = "javascript:alert(1)" },
		func(i *GenerateInput) { i.BaseURL = "http://user:password@example.com" },
		func(i *GenerateInput) { i.BaseURL = "http://example.com?token=secret" },
		func(i *GenerateInput) { i.URL = "https://example.com/s/test" },
		func(i *GenerateInput) { i.MinSizeMB = -1 },
		func(i *GenerateInput) { i.VideoExtensions = "mp4,../mkv" },
		func(i *GenerateInput) { i.CID = "../" },
	} {
		input := generationOptions(t)
		mutate(&input)
		g := &STRMGenerator{Root: t.TempDir(), Client: shareListFunc(func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error) {
			t.Fatal("无效配置不应请求上游")
			return nil, nil
		})}
		if _, err := g.Generate(context.Background(), input); !errors.Is(err, ErrGenerationInput) {
			t.Fatalf("配置未被拒绝：%v", err)
		}
	}
}

func TestGenerationCanExcludeSubdirectories(t *testing.T) {
	input := generationOptions(t)
	input.Recursive = false
	input.CID = "123"
	g := &STRMGenerator{Root: t.TempDir(), Cookie: func() string { return "cookie" }, Client: shareListFunc(func(_ context.Context, _ *p115.ShareInfo, cid string, _ int, _ string) (*p115.SharePage, error) {
		if cid != "123" {
			t.Fatal("不应进入子目录或错误的起始目录")
		}
		return &p115.SharePage{Count: 2, Files: []p115.ShareFile{{ID: "dir", Name: "sub", Directory: true}, {ID: "7", Name: "a.mp4", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 1 << 20}}}, nil
	})}
	result, err := g.Generate(context.Background(), input)
	if err != nil || len(result.Files) != 1 {
		t.Fatalf("目录开关或大小边界错误：%v", err)
	}
}

func TestRelativeOutputDirectoryResolution(t *testing.T) {
	root := t.TempDir()
	for _, raw := range []string{".", "strm", "strm2", "strm/电影"} {
		resolved, err := ResolveOutputDirectory(root, raw)
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(root, filepath.FromSlash(raw))
		if resolved != want {
			t.Fatalf("实际目录不正确：%s", resolved)
		}
	}
	for _, raw := range []string{"", "..", "./", "./movie", "/strm", "../escape", "strm/../other", "strm/./other", "strm//other", "//server/share", "/", `D:/strm`, `strm\other`, "strm:other", "CON"} {
		if _, err := ResolveOutputDirectory(root, raw); err == nil {
			t.Fatalf("接受了无效目录：%s", raw)
		}
	}
}

func TestGenerateToExplicitSTRMRoot(t *testing.T) {
	root := t.TempDir()
	input := generationOptions(t)
	input.OutputDir = "."
	if err := ValidateGenerationOptions(root, input); err != nil {
		t.Fatal(err)
	}
	g := &STRMGenerator{Root: root, Cookie: func() string { return "cookie" }, Client: shareListFunc(func(_ context.Context, _ *p115.ShareInfo, cid string, _ int, _ string) (*p115.SharePage, error) {
		if cid == "0" {
			return &p115.SharePage{Count: 2, Files: []p115.ShareFile{{ID: "dir", Name: "电影", Directory: true}, {ID: "1", Name: "top.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
		}
		return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "2", Name: "movie.mkv", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
	})}
	if err := os.WriteFile(filepath.Join(root, "top.strm"), []byte("existing content"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := g.Generate(context.Background(), input)
	if err != nil || result.Directory != root || result.Written != 2 || result.ConflictRenamed != 1 {
		t.Fatalf("root generation=%+v err=%v", result, err)
	}
	for _, name := range []string{"top (2).strm", "电影/movie.strm"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "top.strm")); err != nil || string(data) != "existing content" {
		t.Fatal("existing file was overwritten")
	}
	if _, err := os.Stat(filepath.Join(root, "strm")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected extra output directory")
	}
}

func TestGenerationPreservesConflictsAndRegeneratesAfterOrganization(t *testing.T) {
	input := generationOptions(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, input.OutputDir), 0755); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(root, input.OutputDir, "a.strm")
	if err := os.WriteFile(existing, []byte("existing content"), 0600); err != nil {
		t.Fatal(err)
	}
	g := &STRMGenerator{Root: root, Cookie: func() string { return "cookie" }, Client: shareListFunc(func(context.Context, *p115.ShareInfo, string, int, string) (*p115.SharePage, error) {
		return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{ID: "1", Name: "a.mp4", SHA1: "0123456789ABCDEF0123456789ABCDEF01234567", Size: 2 << 20}}}, nil
	})}
	result, err := g.Generate(context.Background(), input)
	if err != nil || result.Written != 1 || result.ConflictRenamed != 1 || result.Files[0].Path != "a (2).strm" {
		t.Fatalf("同名文件未安全另存：%+v %v", result, err)
	}
	content, err := os.ReadFile(existing)
	if err != nil || string(content) != "existing content" {
		t.Fatal("已有同名文件被覆盖")
	}
	generated := filepath.Join(root, input.OutputDir, filepath.FromSlash(result.Files[0].Path))
	generatedContent, err := os.ReadFile(generated)
	if err != nil || string(generatedContent) != result.Files[0].Content {
		t.Fatal("另存的分享内容不正确")
	}
	stable, err := g.Generate(context.Background(), input)
	if err != nil || stable.Files[0].Path != result.Files[0].Path {
		t.Fatal("相同内容没有复用稳定的冲突后缀", err)
	}
	organized := filepath.Join(root, "整理后的电影.strm")
	if err := os.Rename(generated, organized); err != nil {
		t.Fatal(err)
	}
	input.URL = "https://115.com/s/newshare"
	input.Password = "newcode"
	regenerated, err := g.Generate(context.Background(), input)
	if err != nil || regenerated.Written != 1 {
		t.Fatal("整理后无法再次生成", err)
	}
	current, err := os.ReadFile(filepath.Join(root, input.OutputDir, "a (2).strm"))
	if err != nil || !strings.Contains(string(current), "/api/share115/newshare/") || !strings.Contains(string(current), "/newcode/") {
		t.Fatal("新生成文件未使用新分享参数")
	}
	preserved, err := os.ReadFile(organized)
	if err != nil || string(preserved) != string(generatedContent) {
		t.Fatal("影响了其他工具整理后的文件")
	}
	// 同名目录同样保留，输出使用下一个稳定名称。
	input.OutputDir = "strm2"
	if err := os.MkdirAll(filepath.Join(root, input.OutputDir, "a.strm"), 0755); err != nil {
		t.Fatal(err)
	}
	directoryConflict, err := g.Generate(context.Background(), input)
	if err != nil || directoryConflict.Files[0].Path != "a (2).strm" || directoryConflict.ConflictRenamed != 1 {
		t.Fatal("同名目录未安全另存", err)
	}
}

func TestCancelledSTRMWritePreservesPreviousContent(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "电影.strm")
	if err := os.WriteFile(destination, []byte("previous complete content"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := writeSTRM(ctx, destination, "replacement"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	content, err := os.ReadFile(destination)
	if err != nil || string(content) != "previous complete content" {
		t.Fatal("取消时破坏旧文件")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("临时文件未清理")
	}
}

func TestIdenticalSTRMContentDoesNotRewriteFile(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "电影.strm")
	content := "http://nas/api/share115/snapshot/0123456789ABCDEF0123456789ABCDEF01234567/-/1\n"
	if err := os.WriteFile(destination, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSTRM(context.Background(), destination, content); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("相同 STRM 内容仍被重复改写")
	}
}
