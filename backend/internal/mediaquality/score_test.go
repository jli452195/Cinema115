package mediaquality

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestPolicyRevisionUsesCanonicalOrderAndCopiesInputs(t *testing.T) {
	policy := DefaultPolicy()
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	reordered := DefaultPolicy()
	slices.Reverse(reordered.Groups)
	slices.Reverse(reordered.Slots)
	for _, group := range reordered.Groups {
		slices.Reverse(group.Items)
	}
	compiled, err := Compile(reordered)
	if err != nil || compiled.Revision() != engine.Revision() {
		t.Fatalf("顺序不应影响策略摘要: err=%v", err)
	}
	policy.Groups[0].Items[0].Points++
	updated, err := Compile(policy)
	if err != nil || updated.Revision() == engine.Revision() {
		t.Fatalf("修改分值后应使用新策略摘要: err=%v", err)
	}
	snapshot := engine.Policy()
	snapshot.Groups[0].Items[0].Points++
	if engine.Policy().Groups[0].Items[0].Points != DefaultPolicy().Groups[0].Items[0].Points {
		t.Fatal("调用方修改策略副本不应影响已编译评分器")
	}
	policy.Slots[0].Capacity = 0
	if _, err := Compile(policy); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("零保留数量应拒绝: %v", err)
	}
}

func TestDefaultSourceScoresAndLegacyBDPoints(t *testing.T) {
	score := func(engine *Engine, source string) int {
		return engine.Evaluate(Candidate{Attributes: map[string]Evidence{
			"source": {Value: source, State: StateKnown},
		}}).Score
	}
	policy := DefaultPolicy()
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int{"remux": 50, "bluray": 45, "bdrip": 40, "bd": 40, "webdl": 35, "webrip": 25} {
		if got := score(engine, source); got != want {
			t.Errorf("默认片源 %s = %d，期望 %d", source, got, want)
		}
	}
	for i := range policy.Groups {
		group := &policy.Groups[i]
		if group.ID != "source" {
			continue
		}
		group.Items = slices.DeleteFunc(group.Items, func(item Item) bool { return item.ID == "bd" })
		group.Weight = 3
		for j, item := range group.Items {
			if item.ID == "bdrip" {
				group.Items[j].Points = 4
			}
		}
	}
	legacy, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	if score(legacy, "bd") != 12 || score(legacy, "bdrip") != 12 || score(legacy, "webdl") != 21 {
		t.Fatal("旧配置应沿用原片源权重与 BDRip 分值补全 BD", legacy.Policy())
	}
}

func defaultRangeSlotPolicy() Policy {
	policy := DefaultPolicy()
	policy.Retention.Mode = RetentionModeSlots
	policy.Retention.FallbackEnabled = false
	return policy
}

func planComparableVersions(engine *Engine, candidates []Candidate) Report {
	return engine.PlanRetention(candidates, RetentionContext{Comparable: true})
}

func TestPlanRetentionSeparatesRangeAndKeepsCurrentOnTie(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	candidates := []Candidate{
		{ID: "dv-new", Attributes: map[string]Evidence{"dynamicRange": {Value: "DV HDR10", State: StateKnown}}},
		{ID: "dv-current", Current: true, Attributes: map[string]Evidence{"dynamicRange": {Value: "DV SDR", State: StateKnown}}},
		{ID: "hdr", Attributes: map[string]Evidence{"dynamicRange": {Value: "HDR10+", State: StateKnown}}},
		{ID: "sdr", Attributes: map[string]Evidence{"dynamicRange": {Value: "SDR", State: StateKnown}}},
		{ID: "inferred", Attributes: map[string]Evidence{"dynamicRange": {Value: "SDR", State: StateInferred}}},
		{ID: "conflict", Attributes: map[string]Evidence{"dynamicRange": {Value: "DV HDR10 SDR", State: StateKnown}}},
	}
	report := planComparableVersions(engine, candidates)
	slices.Reverse(candidates)
	if !reflect.DeepEqual(report, planComparableVersions(engine, candidates)) {
		t.Fatal("候选输入顺序改变了排序结果")
	}
	if got := report.Slots; len(got) != 3 || !slices.Equal(got[0].CandidateIDs, []string{"dv-current"}) ||
		!slices.Equal(got[0].RankedCandidateIDs, []string{"dv-current", "dv-new"}) ||
		!slices.Equal(got[1].CandidateIDs, []string{"hdr"}) || !slices.Equal(got[2].CandidateIDs, []string{"sdr"}) {
		t.Fatalf("槽位结果错误: %+v", got)
	}
	if report.Candidates[0].ID != "conflict" || report.Candidates[0].SlotState != StateConflict || report.Candidates[4].ID != "inferred" || report.Candidates[4].SlotState != StateInferred {
		t.Fatalf("不明确的槽位应展示证据状态: %+v", report.Candidates)
	}
	if candidate := report.Candidates[4]; !candidate.Inferred || candidate.SlotHint != SlotSDR || !slices.Equal(candidate.InferredFields, []string{"dynamicRange"}) {
		t.Fatalf("推定 SDR 只能作为提示: %+v", candidate)
	}
}

func TestInferredSDRRequiresKnownResolutionAndRecognizableSource(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resolution Evidence
		source     Evidence
		want       string
	}{
		{"1080p WEB-DL", Evidence{Value: "1080p", State: StateKnown}, Evidence{Value: "webdl", State: StateKnown}, SlotSDR},
		{"1080i 推定 BD", Evidence{Value: "1080i", State: StateKnown}, Evidence{Value: "bd", State: StateInferred}, SlotSDR},
		{"1080p 无片源", Evidence{Value: "1080p", State: StateKnown}, Evidence{}, ""},
		{"2160p WEB-DL", Evidence{Value: "2160p", State: StateKnown}, Evidence{Value: "webdl", State: StateKnown}, ""},
		{"推定分辨率", Evidence{Value: "1080p", State: StateInferred}, Evidence{Value: "webdl", State: StateKnown}, ""},
		{"片源冲突", Evidence{Value: "1080p", State: StateKnown}, Evidence{Value: "webdl", State: StateConflict}, ""},
		{"未知片源分类", Evidence{Value: "1080p", State: StateKnown}, Evidence{Value: "other", State: StateKnown}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := Candidate{Attributes: map[string]Evidence{
				"dynamicRange": {Value: SlotSDR, State: StateInferred, Source: "filename"},
				"resolution":   tc.resolution,
				"source":       tc.source,
			}}
			if slot, evidence := Classify(candidate); slot != tc.want || evidence.State != StateInferred || evidence.Source != "filename" {
				t.Fatalf("推定 SDR 分槽错误: slot=%q evidence=%+v 期望=%q", slot, evidence, tc.want)
			}
		})
	}
}

func TestRankTiedSDRPrefersCurrentBeforeKnownRange(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	makeCandidate := func(id, state string, current bool) Candidate {
		return Candidate{ID: id, Current: current, Attributes: map[string]Evidence{
			"dynamicRange": {Value: SlotSDR, State: state},
			"resolution":   {Value: "1080p", State: StateKnown},
			"source":       {Value: "webdl", State: StateKnown},
		}}
	}
	current := makeCandidate("z-current", StateInferred, true)
	inferred := makeCandidate("a-inferred", StateInferred, false)
	known := makeCandidate("z-known", StateKnown, false)
	report := planComparableVersions(engine, []Candidate{inferred, known, current})
	if got := report.Slots[2].RankedCandidateIDs; !slices.Equal(got, []string{current.ID, known.ID, inferred.ID}) {
		t.Fatalf("同分时应优先现有版本，再选明确 SDR: %v", got)
	}
	if scored, explicit := engine.Evaluate(inferred), engine.Evaluate(known); scored.Score != explicit.Score || scored.SlotState != StateInferred || !scored.Inferred {
		t.Fatalf("推定 SDR 应保留依据且不改变评分: inferred=%+v explicit=%+v", scored, explicit)
	}
}

func TestEvaluateReportsPartialTracksAndKeepsTheirKnownPoints(t *testing.T) {
	engine, err := Compile(DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	result := engine.Evaluate(Candidate{
		Audio:     []Track{{Codec: "truehd", Channels: 8, Source: "emby"}},
		Subtitles: []Track{{Codec: "ass", Language: "zh-CN", Source: "emby"}},
	})
	if len(result.Breakdown) != 2 || result.Score != 30 || !slices.Contains(result.Unknown, "audio") || !slices.Contains(result.Unknown, "subtitles") {
		t.Fatalf("应保留轨道已知得分，并报告语言或来源未确认: %+v", result)
	}
}

func TestEvaluateKeepsTrackEvidenceSeparate(t *testing.T) {
	engine, err := Compile(DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	result := engine.Evaluate(Candidate{
		ID: "file", Attributes: map[string]Evidence{
			"resolution": {Value: "2160p", State: StateKnown, Source: "emby"},
			"source":     {Value: "remux", State: StateConflict, Source: "filename"},
		},
		Audio: []Track{
			{Codec: "truehd", Language: "eng", Channels: 8, Source: "emby"},
			{Codec: "eac3", Language: "cmn", Channels: 6, Atmos: true, Source: "emby"},
			{Codec: "aac", Language: "cmn", Channels: 2, Source: "emby"},
		},
		Subtitles: []Track{
			{Codec: "ass", Language: "en", Styled: true, Source: "emby"},
			{Codec: "ass", Language: "zh-CN", Source: "emby", ExternalKnown: true},
			{Codec: "ass", Language: "zh-CN", Styled: true, Meaning: "forced", Source: "sidecar"},
		},
	})
	if result.Score != 88 || !slices.Equal(result.Conflicts, []string{"source"}) || len(result.Breakdown) != 4 {
		t.Fatalf("评分结果错误: %+v", result)
	}
	if result.Breakdown[1].ItemID != "atmos" || result.Breakdown[2].ItemID != "mandarin" || result.Breakdown[3].ItemID != "zh-ass" {
		t.Fatalf("不同轨道的属性被错误合并或重复加分: %+v", result.Breakdown)
	}
	if !slices.Equal(result.Unknown, []string{"dynamicRange", "videoCodec", "bitDepth"}) {
		t.Fatalf("缺失属性状态错误: %+v", result.Unknown)
	}
}
