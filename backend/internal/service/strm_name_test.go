package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/model"
)

const longPrinceTitle = "Saikyou.Degarashi.Ouji.no.Anyaku.Teii.Arasoi.Munou.wo.Enjiru.SS.Rank.Ouji.wa.Koui.Keishou-sen.wo.Kage.kara.Shihai.suru"

func princeEpisodeFile(n int, share bool) string {
	stem := fmt.Sprintf("%s.S01E%02d.2026.1080p.WEB-DL.x264.AAC", longPrinceTitle, n)
	if share {
		return stem + "-AW.{tmdbid-284581}.mkv"
	}
	return stem + "-ADWeb.mkv"
}

func TestEpisodeFillLongPrinceNames(t *testing.T) {
	const id = 284581
	s, library, hits, _ := fillShareFixture(t, 12, func(w http.ResponseWriter, _ *http.Request) {
		var files []string
		for n := 1; n <= 12; n++ {
			files = append(files, fmt.Sprintf(`{"fid":"%d","n":%q,"s":"2097152","sha":"%040x"}`, n, princeEpisodeFile(n, true), n))
		}
		fmt.Fprintf(w, `{"state":true,"data":{"userinfo":{"user_id":"321"},"count":12,"list":[%s]}}`, strings.Join(files, ","))
	})
	detail := s.matcher.Metadata.(*resourceMetadataFake).detail
	detail.ID, detail.Title = id, "最强废渣皇子暗中活跃于帝位之争"
	var ed2k EpisodeFillInput
	for n := 1; n <= 12; n++ {
		if n%2 == 1 {
			library.match.Items = append(library.match.Items, model.EmbyItem{Type: "Episode", Season: 1, Episode: n})
		} else {
			ed2k.Candidates = append(ed2k.Candidates, fillCandidate(n, princeEpisodeFile(n, false), "web"))
		}
	}
	check := func(p EpisodeFillPlan, err error, share bool) {
		t.Helper()
		if err != nil || p.Summary.MissingTotal != 6 || len(p.Episodes) != 6 || len(p.Skipped) != 0 || len(p.Uncovered) != 0 {
			t.Fatal(p.Summary, p.Skipped, err)
		}
		for i, v := range p.Episodes {
			n := (i + 1) * 2
			want := princeEpisodeFile(n, share)
			if v.Episode != n || v.FileName != want || fillNameKey(v.FileName) != strings.ToLower(strings.TrimSuffix(want, ".mkv"))+".strm" || share && v.Evidence != "snapshot" {
				t.Fatal("集号或作品编号被截断", v.Episode, fillNameKey(v.FileName))
			}
		}
	}
	ctx := context.Background()
	p, err := s.Plan(ctx, id, ed2k)
	check(p, err, false)
	in := fillShareInputs("全集")
	in.ShareCandidates[0].Title = detail.Title + " {tmdb-284581} 全集"
	p, err = s.Plan(ctx, id, in)
	if err != nil || len(p.ProbeCandidates) != 1 || hits.Load() != 0 {
		t.Fatal(p.Summary, err)
	}
	p, err = s.Probe(ctx, id, EpisodeFillProbeInput{EpisodeFillInput: in})
	check(p, err, true)
	if hits.Load() != 1 || p.Summary.SourceShareCount != 1 {
		t.Fatal(hits.Load(), p.Summary)
	}
	p, err = s.Plan(ctx, id, in)
	check(p, err, true)
	if hits.Load() != 1 {
		t.Fatal("重排时重复读取了分享")
	}
}

func TestSTRMNameByteBudget(t *testing.T) {
	for length, name := range map[int]string{
		162: princeEpisodeFile(2, false),
		175: princeEpisodeFile(2, true),
		165: longPrinceTitle + ".S01E02.2026.1080p.CR.WEB-DL.x264.AAC-ADWeb.mkv",
		215: strings.Repeat("a", 215),
	} {
		if len(name) != length || safeSTRMName(name) != name {
			t.Fatalf("应完整保留 %d 字节的文件名，实际长度 %d，输出 %q", length, len(name), safeSTRMName(name))
		}
	}
	for _, prefix := range []string{strings.Repeat("剧", 90), strings.Repeat(longPrinceTitle, 3), strings.Repeat("𠮷", 72)} {
		if got := safeSTRMName(prefix); !utf8.ValidString(got) || len(got) > 215 || !strings.Contains(got, "…") {
			t.Fatal("超长主干未按字节折叠", got)
		}
		var previous string
		for _, episode := range []string{"S01E01", "S01E02"} {
			tail := "." + episode + ".1080p.WEB-DL.{tmdbid-284581}"
			got := safeSTRMName(prefix + tail)
			if got == previous || !utf8.ValidString(got) || len(got) > 215 || len(got+" (10000).strm") > 255 || !strings.HasPrefix(got, prefix[:12]) || !strings.Contains(got, "…") || !strings.HasSuffix(got, tail) {
				t.Fatal("文件名超限或丢失季集、片名、作品编号", got)
			}
			previous = got
		}
	}
	for raw, want := range map[string]string{"CON": "_CON", "COM1": "_COM1", "lpt0.txt": "_lpt0.txt", "CONIN$": "_CONIN$", "conout$.srt": "_conout$.srt", " .. ": "未命名", "a\xffb?c\n": "a_b_c_"} {
		if got := safeSTRMName(raw); got != want {
			t.Fatalf("%q 清洗为 %q，期望 %q", raw, got, want)
		}
	}
	for limit := 16; limit <= 215; limit++ {
		for _, device := range []string{"CON", "CONIN$", "CONOUT$"} {
			got := safeSTRMNameWithBudget(device+"."+strings.Repeat("名𠮷", 42), limit)
			if !utf8.ValidString(got) || len(got) > limit || !strings.HasPrefix(got, "_CON") {
				t.Fatal("保留名超限", limit, got)
			}
		}
	}
}

func TestSTRMFoldedMiddleDistinguishesEpisodes(t *testing.T) {
	head, tail := strings.Repeat("剧", 35)+".", "."+strings.Repeat("b", 110)
	seen := map[string]bool{}
	for _, middle := range []string{"S01E01", "S01E02", "S01E10000", "S01E01-E03", "S01E9999～E10000", "不同版本甲", "不同版本乙"} {
		stem := head + middle + tail
		got := safeSTRMName(stem)
		hash := sha256.Sum256([]byte(stem))
		if seen[got] || !strings.Contains(got, fmt.Sprintf("%x", hash[:4])) || !utf8.ValidString(got) || len(got) > 215 {
			t.Fatal("中段折叠后重名、缺失摘要或超出预算", got)
		}
		seen[got] = true
		if strings.HasPrefix(middle, "S") {
			coord := mediafacts.ParseFilename(got + ".strm").Coordinate
			if !coord.Valid || got[coord.Start:coord.End] != middle || strings.Count(got, middle) != 1 {
				t.Fatal("折叠后应能解析出原始完整集号", got)
			}
		}
		video := driveSTRMOutputPath(stem+".mkv", true)
		if video != got+".strm" || len(video) > 255 || fillNameKey(stem+".mkv") != strings.ToLower(video) {
			t.Fatal("补集与网盘扫描文件名不一致", video)
		}
		for _, ext := range []string{".zh.srt", ".en.ASS", ".zh.ssa", ".zh.sub", ".zh.idx", ".zh.vtt", ".zh.SUP"} {
			if sub := driveSTRMOutputPath(stem+ext, false); sub != got+ext {
				t.Fatal("字幕与视频主干不一致", sub, video)
			}
		}
	}
}

func TestSTRMFileNameAndDirectoryBoundaries(t *testing.T) {
	for _, name := range []string{"film..srt", "movie .nfo", "film..zh.srt", strings.Repeat("a", 210) + "..srt"} {
		if got := safeSTRMFileName(name); got != name {
			t.Fatalf("常规长度配套文件名不应改写，输入 %q，输出 %q", name, got)
		}
	}
	for _, device := range []string{"COM¹", "com²", "COM³", "lpt¹", "LPT²", "lpt³"} {
		if got := safeSTRMFileName(device + ".srt"); got != "_"+device+".srt" || validOutputDirSegment(device) {
			t.Fatal("未正确处理 Windows 保留设备名", device, got)
		}
	}
	stem := strings.Repeat("长名", 80) + ".S01E02"
	for _, ext := range []string{".nfo", ".JPG"} {
		if got := safeSTRMFileName(stem + ".en" + ext); got != safeSTRMName(stem+".en")+ext {
			t.Fatal("非字幕文件不应将语言标记从主干中剥离", got)
		}
	}
	for _, ext := range []string{".zh-Hans.ass", ".srt", ".NFO", ".zh-Hans.forced.srt"} {
		if got := safeSTRMFileName(stem + ext); got != safeSTRMName(stem)+ext || !utf8.ValidString(got) || len(got) > 240 {
			t.Fatal("配套文件与视频主干不一致", got)
		}
	}
	for _, ext := range []string{"." + strings.Repeat("a", 40), "." + strings.Repeat("b", 223)} {
		got := safeSTRMFileName(stem + ext)
		if !strings.HasSuffix(got, ext) || len(got) > 240 || len(got+" (10000)") > 255 || !utf8.ValidString(got) {
			t.Fatal("扩展名截断或输出超限", got)
		}
	}
	for _, raw := range []string{".hidden", "无扩展名", "file.", "file." + strings.Repeat("x", 224)} {
		if safeSTRMFileName(raw) != safeSTRMName(raw) {
			t.Fatal("无效扩展名应回退到普通名称清洗", raw)
		}
	}
	if got := safeSTRMFileName("movie.s\xff?t"); got != "movie.s__t" {
		t.Fatal(got)
	}
	root := t.TempDir()
	for _, raw := range []string{"  ", " .. ", "./movie", "movie/./season", "movie/../season", "movie/ season", "movie /season", "movie./season", "mov\nie", "bad?name", "bad\xff", "CON", "COM1", "CONIN$", "conout$.txt", strings.Repeat("a", 256), strings.Repeat("剧", 91)} {
		if _, err := ResolveOutputDirectory(root, raw); err == nil {
			t.Fatalf("不应接受目录 %q", raw)
		}
	}
	if _, err := ResolveOutputDirectory(root, strings.Repeat("a", 255)); err != nil {
		t.Fatal(err)
	}
}

func TestSTRMDoubleConflictSuffixByteBudget(t *testing.T) {
	// 同批次已占用一次最长编号，磁盘冲突再加一次编号时不能突破单段上限。
	stem := strings.Repeat("a", 215) + " (10000)"
	ext := "." + strings.Repeat("x", 24)
	reserved := map[string]bool{stem + ext: true}
	for n := 2; n < 10000; n++ {
		reserved[fmt.Sprintf("%s (%d)%s", stem, n, ext)] = true
	}
	got, renamed, err := writeGeneratedFile(context.Background(), t.TempDir(), stem+ext, "sub", reserved)
	if err != nil || !renamed || len(got) > 255 || !utf8.ValidString(got) || !strings.HasSuffix(got, " (10000) (10000)"+ext) {
		t.Fatal(got, renamed, err)
	}
}

type longSTRMNameClient struct{ shareListFunc }

func (longSTRMNameClient) ReadMetadata(context.Context, *p115.ShareInfo, string, string) ([]byte, error) {
	return []byte("sub"), nil
}

func TestSTRMGeneratorLongSidecarsMatchDrive(t *testing.T) {
	dir := strings.Repeat("作品", 40) + ".Season.01"
	stem := strings.Repeat(longPrinceTitle, 3) + ".S01E02.{tmdbid-284581}"
	client := longSTRMNameClient{func(_ context.Context, _ *p115.ShareInfo, cid string, _ int, _ string) (*p115.SharePage, error) {
		if cid == "0" {
			return &p115.SharePage{Count: 1, Files: []p115.ShareFile{{Directory: true, Name: dir, ID: "4"}}}, nil
		}
		return &p115.SharePage{Count: 3, Files: []p115.ShareFile{
			{ID: "1", Name: stem + ".mkv", Size: 2 << 20, SHA1: strings.Repeat("a", 40)},
			{ID: "2", Name: stem + ".zh-Hans.ass", Size: 3},
			{ID: "3", Name: stem + ".srt", Size: 3},
		}}, nil
	}}
	g := STRMGenerator{Root: t.TempDir(), Client: client, Cookie: func() string { return "test-cookie" }}
	in := generationOptions(t)
	in.MetadataExtensions = "srt,ass"
	result, err := g.Generate(context.Background(), in)
	if err != nil || result.Written != 1 || result.MetadataWritten != 2 {
		t.Fatal(result, err)
	}
	for ext, actual := range map[string]string{".mkv": result.Files[0].Path, ".zh-Hans.ass": result.MetadataFiles[0].Path, ".srt": result.MetadataFiles[1].Path} {
		drive := driveSTRMOutputPath(dir+"/"+stem+ext, ext == ".mkv")
		if ext == ".mkv" {
			ext = ".strm"
		}
		want := safeSTRMName(dir) + "/" + safeSTRMName(stem) + ext
		if actual != drive || actual != want || path.Dir(drive) != driveSTRMDirectoryPath(dir) || len(path.Base(actual)) > 240 {
			t.Fatal(actual, drive, want)
		}
		if _, err := os.Stat(filepath.Join(result.Directory, filepath.FromSlash(actual))); err != nil {
			t.Fatal(err)
		}
	}
}
