package mediafacts

import (
	"encoding/json"
	"strings"
	"testing"

	"strm115/backend/internal/releaseparse"
)

func TestIdentityBracketedRelease(t *testing.T) {
	for _, tc := range []struct {
		file, name, chinese, english, year string
	}{
		{"[超时空辉夜姬！ 2026][中日双语字幕].Cosmic.Princess.Kaguya.2026.V1.1080p.BluRay.Remux.AVC.TrueHD.5.1.2Audio-AnimeF@ADE.strm",
			"超时空辉夜姬！ Cosmic Princess Kaguya", "超时空辉夜姬！", "Cosmic Princess Kaguya", "2026"},
		{"[美人猎色 1994][箭影版原盘 DIY 简繁字幕][LPCM 2.0][Audies][35.57G].strm", "美人猎色", "", "", "1994"},
		{"【作品名　2025】[标签]【版本】.Sample.Title.v2.1080p.strm", "作品名 Sample Title", "作品名", "Sample Title", "2025"},
		{"[Sample Title 2025][标签].1080p.strm", "Sample Title", "", "", "2025"},
	} {
		got := ParseFilename(tc.file).Identity
		if got.Name != tc.name || got.ChineseTitle != tc.chinese || got.EnglishTitle != tc.english ||
			got.Year != tc.year || !got.YearExplicit || got.AlternativeName != "" || got.Conflict != "" {
			t.Errorf("%s 首括号片名与年份提取错误: %+v", tc.file, got)
		}
	}
}

func TestIdentityBracketedReleaseBoundaries(t *testing.T) {
	for _, prefix := range []string{"[ANi]", "[LoliHouse]", "[ReinForce]", "[JYFanSub]", "[DHR]", "[1917]", "[2012]",
		"[01]", "[S01E01]", "[2026 01]", "[1917 2025]", "[S01E01 2025]", "[ 2025]", "[片名.2025]", "[片名 2025】"} {
		if _, year := identityBracketedRelease(prefix+".Other.Title.2026", &Identity{}); year != "" {
			t.Errorf("不应将 %s 拆作片名和年份", prefix)
		}
	}
	for _, file := range []string{
		"[片名 2025][字幕].Title.2026.1080p.strm", "【片名 2025】【2026】.strm", "[片名 2025].Title.[2026].strm",
		"[片名 2025][Other Title 2026].strm", "【片名 2025】[标签]【Other Title (2026)】.Title.2025.strm",
	} {
		if got := ParseFilename(file).Identity; got.Conflict != "YEAR_CONFLICT" {
			t.Errorf("矛盾年份未拦截: %+v", got)
		}
	}
	for _, prefix := range []string{"[LoliHouse 2025]", "【某字幕组 2025】", "[Example-Raws 2025]"} {
		got := ParseFilename(prefix + " Real.Title (2024).1080p.strm").Identity
		if got.Name != "Real Title" || got.Year != "2024" || got.Conflict != "" {
			t.Errorf("%s 不应抢占作品标题或年份: %+v", prefix, got)
		}
	}
	if got := ParseFilename("[片名 2025][Other Title 2025][1920x1080][tmdbid=2026].strm").Identity; got.Conflict != "" || got.Year != "2025" || got.TMDBID != 2026 {
		t.Errorf("同年、分辨率或标识不应误报年份冲突: %+v", got)
	}
	for _, file := range []string{
		"[作品名 2025][tmdbid=42][字幕].S01E01v2.strm",
		"【作品名 2025】【标签】[S01E01]{tmdb-42}.strm",
	} {
		facts := ParseFilename(file)
		got := facts.Identity
		if got.Name != "作品名" || got.Year != "2025" || got.TMDBID != 42 || got.Kind != "tv" || got.Season != 1 ||
			!got.SeasonExplicit || !facts.Coordinate.Valid || facts.Coordinate.Numbering.Episode != 1 || got.Conflict != "" {
			t.Errorf("附加括号不能遮住坐标和标识: %+v", facts)
		}
	}
	got := ParseFilename("[中文].English.2021.S01E01.strm").Identity
	if got.ChineseTitle != "中文" || got.EnglishTitle != "English" || got.Year != "2021" || got.Kind != "tv" || got.Season != 1 {
		t.Errorf("普通双语剧集解析发生变化: %+v", got)
	}
}

func TestIdentityBilingualBareYear(t *testing.T) {
	if got := ParseIdentity("[中文名].EnglishName.1985.mkv"); got.AlternativeChineseTitle != "中文名" || got.AlternativeEnglishTitle != "EnglishName" || got.AlternativeYear != "1985" {
		t.Fatalf("独立括号中的完整中文名应和英文名分离: %+v", got)
	}
	for _, file := range []string{
		"夏日福星.Twinkle.Twinkle.Lucky.Stars.1985.BluRay.REMUX.1080p.AVC.DTS-HD.MA.7.1.strm",
		"[夏日福星].Twinkle.Twinkle.Lucky.Stars.1985.1080p.strm",
	} {
		got := ParseFilename(file).Identity
		if got.Name != "夏日福星 Twinkle Twinkle Lucky Stars 1985" || got.Year != "" || got.Kind != "" ||
			got.ChineseTitle != "" || got.EnglishTitle != "" || got.AlternativeYear != "1985" ||
			got.AlternativeChineseTitle != "夏日福星" || got.AlternativeEnglishTitle != "Twinkle Twinkle Lucky Stars" ||
			got.AlternativeName != "夏日福星 Twinkle Twinkle Lucky Stars" {
			t.Fatalf("双语裸年份应保留完整主片名和独立备选: %+v", got)
		}
		body, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var restored Identity
		if err := json.Unmarshal(body, &restored); err != nil || restored != identityWithoutSources(got) {
			t.Fatalf("备选解释未完整保留: %+v %v", restored, err)
		}
	}
}

func TestIdentityExplicitEpisodeAndBareYear(t *testing.T) {
	const dir = "[天涯赤子心].The.Champ.2010.Complete.WEB-DL.4K.HEVC.AAC-CMCTV"
	for _, marker := range []string{"Ep38", "EPISODE_38", "第38集", "第 38 话", "第38話"} {
		file := "[天涯赤子心].The.Champ.2010." + marker + ".WEB-DL.4K.HEVC.AAC-CMCTV.strm"
		ctx, err := ParseDirectoryContext("/strm/手动整理", dir+"/"+file)
		if err != nil {
			t.Fatal(err)
		}
		got := ResolveIdentity(file, ctx)
		if got.Name != "天涯赤子心 The Champ" || got.Year != "2010" || got.ChineseTitle != "天涯赤子心" ||
			got.EnglishTitle != "The Champ" || got.Kind != "tv" || got.YearFromParent || got.AlternativeName != "" || got.ParentName != "" {
			t.Fatalf("%s 未获得完整双语剧名和文件年份: %+v", marker, got)
		}
		if marker == "Ep38" {
			parsed, err := releaseparse.Title(strings.TrimSuffix(file, ".strm"))
			if err != nil || parsed.Kind != "episode" || parsed.Episode == nil || *parsed.Episode != 38 {
				t.Fatalf("明确集号未被识别: %+v %v", parsed, err)
			}
		}
	}
}

func TestIdentityAdjacentSeasonAndDirectoryYear(t *testing.T) {
	repeated := ParseFilename("第22条婚规S01E22.strm")
	if repeated.Identity.Name != "第22条婚规" || !repeated.Identity.SeasonExplicit || repeated.Identity.Season != 1 ||
		!repeated.Coordinate.Valid || repeated.Coordinate.Numbering.Episode != 22 {
		t.Fatalf("片名中的数字不能被同值集号截断: %+v", repeated)
	}
	const file = "天涯织女S01E36.strm"
	facts := ParseFilename(file)
	if !facts.Coordinate.Valid || facts.Coordinate.Start != len("天涯织女") || facts.Coordinate.Numbering != (Numbering{Season: 1, Episode: 36}) {
		t.Fatalf("标准坐标起点或集号错误: %+v", facts)
	}
	for _, suffix := range []string{"S01E36", "SEASON 1", "第一季", "EP36"} {
		if got := ParseIdentity("天涯织女" + suffix + ".strm"); got.Name != "天涯织女" || got.Kind != "tv" || got.Season != 1 {
			t.Fatalf("紧贴标记 %s 截掉片名: %+v", suffix, got)
		}
	}
	for _, parent := range []string{"天涯织女", "天涯织", "其他作品", "天涯织女续集"} {
		direct := ParseIdentity(file, parent+".2010【1080P】")
		if (direct.Year == "2010") != (parent == "天涯织女") {
			t.Fatalf("直接传入目录时也需核对整名: %+v", direct)
		}
		ctx, err := ParseDirectoryContext("/strm/手动整理", parent+".2010【1080P】/"+file)
		if err != nil {
			t.Fatal(err)
		}
		got := ResolveFilenameIdentity(facts, ctx)
		if parent == "天涯织女" {
			if got.Name != parent || got.Year != "2010" || !got.YearFromParent || got.YearExplicit || got.YearSource != "parent:1" || got.ParentName != "" {
				t.Fatalf("同名目录未正确补足年份: %+v", got)
			}
		} else if got.Year != "" || got.YearFromParent {
			t.Fatalf("异名目录不能补入裸年份: %+v", got)
		}
	}
}

func TestIdentityMovieNumbersAreNotEpisodeContext(t *testing.T) {
	for _, title := range []string{"银翼杀手 2049", "1917", "2001", "2046"} {
		got := ParseIdentity(title + ".1080p.mkv")
		if got.Name != title || got.Year != "" || got.Kind != "" || got.SeasonExplicit {
			t.Fatalf("数字片名被改写: %+v", got)
		}
	}
	for _, suffix := range []string{" - 2010", "-[2010]", "[2010]"} {
		got := ParseIdentity("电影名称" + suffix + ".mkv")
		if got.Kind != "" || got.SeasonExplicit || got.Year != "" && !got.YearExplicit {
			t.Fatalf("序号或括号年份不能构成剧集语境: %+v", got)
		}
		if suffix == " - 2010" && (got.Name != "电影名称 2010" || got.AlternativeYear != "2010") {
			t.Fatalf("裸年份不能被集号规则截掉: %+v", got)
		}
	}
}

func TestParseIdentityBilingualCompleteTitles(t *testing.T) {
	for _, tc := range []struct {
		file, chinese, english, year string
		season                       int
	}{
		{"霹雳火.Thunderbolt (1995).strm", "霹雳火", "Thunderbolt", "1995", 1},
		{"星际穿越.Interstellar (2014).mkv", "星际穿越", "Interstellar", "2014", 1},
		{"沙丘_Dune (2021).mkv", "沙丘", "Dune", "2021", 1},
		{"U探泰拉.U.Takes.Terra.2025.S01E07.strm", "U探泰拉", "U Takes Terra", "2025", 1},
		{"AI奇遇记.An.AI.Adventure.S01E02.mkv", "AI奇遇记", "An AI Adventure", "", 1},
		{"你好，星期六.Hello.Saturday.2022.S05E24.2160p.WEB-DL.SDR.HEVC.AAC2.0.strm", "你好，星期六", "Hello Saturday", "2022", 5},
		{"[你的名字我的姓氏].Once.Given.Never.Forgotten.2021.S01E40.WEB-DL.4K.EDR.HEVC.AAC-CMCTV.strm", "你的名字我的姓氏", "Once Given Never Forgotten", "2021", 1},
		{"【你的名字我的姓氏】Once_Given_Never_Forgotten.S01E40.strm", "你的名字我的姓氏", "Once Given Never Forgotten", "", 1},
		{"[LoliHouse]你的名字我的姓氏.Once.Given.Never.Forgotten.2021.S01E40.mkv", "你的名字我的姓氏", "Once Given Never Forgotten", "2021", 1},
		{"中国合伙人2.American.Dreams.in.China.2.(2013).mkv", "中国合伙人2", "American Dreams in China 2", "2013", 1},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got := ParseIdentity(tc.file)
			if got.ChineseTitle != tc.chinese || got.EnglishTitle != tc.english || got.Name != tc.chinese+" "+tc.english || got.Year != tc.year || got.Season != tc.season {
				t.Fatalf("必须保留两个完整名称及原年份、季号，不能遗留右括号: %+v", got)
			}
			if identities := map[Identity]bool{got: true}; !identities[got] {
				t.Fatal("增加双语标题后身份必须仍能作为分组键")
			}
			body, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var restored Identity
			if err := json.Unmarshal(body, &restored); err != nil {
				t.Fatal(err)
			}
			if restored != identityWithoutSources(got) {
				t.Fatalf("双语标题必须随整理任务快照保存: restored=%+v got=%+v", restored, got)
			}
		})
	}
}

func TestParseIdentityBilingualDoesNotInventFragments(t *testing.T) {
	for _, file := range []string{
		"你好，星期六.2022.S05E24.strm",
		"Hello.Saturday.2022.S05E24.strm",
		"我的AI男友.2024.S01E01.strm",
		"阿Q正传.The.True.Story.(1981).mkv",
		"U探泰拉.S01E07.strm",
		"U探泰拉 U Takes Terra.S01E07.strm",
		"GROUP作品.Some.Title.S01E01.strm",
		"新世纪 EVA Final.S01E01.mkv",
		"中国式.AI.S01E01.mkv",
		"你好.Complete.S01E01.mkv",
		"你好.IMAX.S01E01.mkv",
		"你好.Didn't.S01E01.mkv",
		"你好，星期六.Hello.Saturday.特别篇.S00E01.mkv",
		"[你的名字我的姓氏].Once.Given/Never.Forgotten.2021.S01E40.strm",
		"[你的名字我的姓氏].Once.Given+Never.Forgotten.2021.S01E40.strm",
		"[你的名字我的姓氏].Once.Given.Never.Forgotten.2021.1080p.mkv",
	} {
		t.Run(file, func(t *testing.T) {
			got := ParseIdentity(file)
			if got.ChineseTitle != "" || got.EnglishTitle != "" {
				t.Fatalf("缺少完整双标题证据，不能增加片段别名: %+v", got)
			}
		})
	}
	got := ParseIdentity("你好.Complete.S01E01.mkv")
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"chineseTitle", "englishTitle"} {
		if _, ok := fields[field]; ok {
			t.Fatalf("未提取的双语标题不应膨胀普通任务快照: %s", body)
		}
	}
}

func TestResolveIdentityBilingualDirectoryInheritance(t *testing.T) {
	const directory = "[你的名字我的姓氏].Once.Given.Never.Forgotten.2021.S01.Complete"
	ctx, err := ParseDirectoryContext("/source", "/source/"+directory+"/Season 01/E40.strm")
	if err != nil {
		t.Fatal(err)
	}
	got := ResolveIdentity("E40.strm", ctx)
	if got.ChineseTitle != "你的名字我的姓氏" || got.EnglishTitle != "Once Given Never Forgotten" || got.Year != "2021" {
		t.Fatalf("仅集号文件应继承作品目录的完整双语标题: %+v", got)
	}
	got = ResolveIdentity("Other.Show.2024.S01E01.strm", ctx)
	if got.ChineseTitle != "" || got.EnglishTitle != "" || got.Name != "Other Show" {
		t.Fatalf("有独立片名的文件不能继承其他作品的双语标题: %+v", got)
	}
}

func BenchmarkParseIdentityBilingual(b *testing.B) {
	for _, file := range []string{
		"你好，星期六.Hello.Saturday.2022.S05E24.2160p.WEB-DL.SDR.HEVC.AAC2.0.strm",
		"[你的名字我的姓氏].Once.Given.Never.Forgotten.2021.S01E40.WEB-DL.4K.EDR.HEVC.AAC-CMCTV.strm",
	} {
		b.Run(file, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				got := ParseIdentity(file)
				if got.ChineseTitle == "" || got.EnglishTitle == "" {
					b.Fatal("双语片名未提取")
				}
			}
		})
	}
}
