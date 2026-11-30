package mediaquality

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func sizedEpisode(id string, bytes int64) Candidate {
	return Candidate{
		ID: id, Kind: "tv", ComparisonKey: "同一部作品 S01E01", ComparisonEpisode: "S01E01", SizeBytes: bytes, SizeSource: "ed2k",
		Attributes: map[string]Evidence{
			"dynamicRange": {Value: SlotSDR, State: StateInferred},
			"resolution":   {Value: "1080p", State: StateKnown},
			"videoCodec":   {Value: "h264", State: StateKnown},
			"source":       {Value: "webdl", State: StateKnown},
		},
	}
}

func TestPlanRetentionAsksToConfirmEpisodeThenUsesExactFileSize(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	small := sizedEpisode("a", 891_541_258)
	small.Attributes["audio"] = Evidence{Value: "stereo", State: StateInferred}
	large := sizedEpisode("b", 954_759_905)
	large.Attributes["audio"] = Evidence{Value: "stereo", State: StateInferred}
	alias := sizedEpisode("c", 929_206_108)
	alias.ComparisonKey = "不同语言版本 S01E01"
	candidates := []Candidate{small, large, alias}
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.MetricReason != "scope" || slot.ScopeSuggestion != "tv" || slot.MetricTieBreak || slot.CandidateIDs[0] != small.ID {
		t.Fatalf("季集号相同而作品范围未确定时只应提示确认: %+v", slot)
	}
	otherEpisode := sizedEpisode("other-episode", small.SizeBytes)
	otherEpisode.ComparisonEpisode = "S01E02"
	otherEpisode.Attributes["dynamicRange"] = Evidence{Value: SlotHDR, State: StateKnown}
	if slot := planComparableVersions(engine, append(candidates, otherEpisode)).Slots[2]; slot.MetricReason != "scope" || slot.ScopeSuggestion != "" {
		t.Fatalf("其他槽包含不同集时不能提示确认整批为同一集: %+v", slot)
	}
	candidates[2].SizeBytes = 0
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.MetricStatus != "missing" || slot.ScopeSuggestion != "" {
		t.Fatalf("缺少共同测量时无需确认范围: %+v", slot)
	}
	candidates[2].SizeBytes = alias.SizeBytes
	candidates[2].Attributes["videoCodec"] = Evidence{Value: "hevc", State: StateKnown}
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.MetricReason != "specification" || slot.ScopeSuggestion != "" {
		t.Fatalf("规格不可比时无需确认范围: %+v", slot)
	}
	candidates[2].Attributes["videoCodec"] = Evidence{Value: "h264", State: StateKnown}

	candidates[2].ComparisonEpisode = "S01E02"
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.MetricReason != "scope" || slot.ScopeSuggestion != "" {
		t.Fatalf("不同集不能提示按同一集确认: %+v", slot)
	}
	candidates[2].ComparisonEpisode, candidates[2].Current = small.ComparisonEpisode, true
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.ScopeSuggestion != "" {
		t.Fatalf("含在库候选的槽不应提示手工确认: %+v", slot)
	}
	candidates[2].ComparisonKey, candidates[2].Current = small.ComparisonKey, false
	report := planComparableVersions(engine, candidates)
	slot := report.Slots[2]
	if slot.Metric != GroupFileSize || slot.MetricReason != "" || slot.ScopeSuggestion != "" || !slot.MetricTieBreak || !slices.Equal(slot.RankedCandidateIDs, []string{large.ID, small.ID, alias.ID}) {
		t.Fatalf("确认同一集后应按精确大小决胜同分: %+v", slot)
	}
	for index, want := range []int{93, 93, 87} {
		result := report.Candidates[index]
		measurement := result.Breakdown[len(result.Breakdown)-1]
		if result.Score != want || measurement.GroupID != GroupFileSize || measurement.ItemID != "standard" || measurement.Score != 0 {
			t.Fatalf("同档精确排序不应改变已有总分: %+v", result)
		}
	}
	candidates[0].Current = true
	if first := planComparableVersions(engine, candidates).Slots[2].CandidateIDs[0]; first != small.ID {
		t.Fatalf("同分应优先在库版本，实际: %s", first)
	}
	candidates[0].Current = false
	small.Attributes["dynamicRange"] = Evidence{Value: SlotSDR, State: StateKnown}
	if first := planComparableVersions(engine, candidates).Slots[2].CandidateIDs[0]; first != small.ID {
		t.Fatalf("同分应优先明确动态范围，实际: %s", first)
	}
}

func TestPlanRetentionExactMetricRespectsSelectedScaleAndPolicy(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	longer := sizedEpisode("a", 970_000_000)
	longer.DurationSeconds = 1600
	denser := sizedEpisode("z", 950_000_000)
	denser.DurationSeconds = 1500
	candidates := []Candidate{longer, denser}
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.Metric != GroupFileSize || !slot.MetricTieBreak || slot.CandidateIDs[0] != denser.ID {
		t.Fatalf("已知时长时精确大小顺序应使用字节每秒: %+v", slot)
	}
	candidates[0].VideoBitrateBps, candidates[1].VideoBitrateBps = 5_000_000, 5_200_000
	if slot := planComparableVersions(engine, candidates).Slots[2]; slot.Metric != GroupVideoBitrate || !slot.MetricTieBreak || slot.CandidateIDs[0] != denser.ID {
		t.Fatalf("整槽选择码率时仅按实际视频码率打破同分: %+v", slot)
	}
	for _, points := range [][3]int{{4, 0, -4}, {0, 0, 0}} {
		policy := engine.Policy()
		for i := range policy.Groups {
			group := &policy.Groups[i]
			if group.ID == GroupVideoBitrate {
				for j := range group.Items {
					group.Items[j].Points = points[j]
				}
			}
		}
		custom, err := Compile(policy)
		if err != nil {
			t.Fatal(err)
		}
		if slot := planComparableVersions(custom, candidates).Slots[2]; slot.Metric != GroupVideoBitrate || slot.MetricTieBreak || slot.CandidateIDs[0] != longer.ID {
			t.Fatalf("档位中性或偏好较低时不能自动优先较高码率: %+v", slot)
		}
	}
}

func TestPlanRetentionSharedMetricChangesTotalScore(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	newVersion := sizedEpisode("new", 1_288_490_189)
	current := sizedEpisode("current", 966_367_642)
	current.Current, current.SizeSource = true, "emby"
	current.VideoBitrateBps, current.VideoBitrateSource = 6_500_000, "emby"
	current.Attributes["source"] = Evidence{Value: "bdrip", State: StateKnown}
	check := func(metric, primary string, currentScore, newScore int) Report {
		t.Helper()
		report := planComparableVersions(engine, []Candidate{newVersion, current})
		slot := report.Slots[2]
		if slot.Metric != metric || slot.MetricStatus != "applied" || !slices.Equal(slot.CandidateIDs, []string{primary}) {
			t.Fatalf("槽位指标或推荐不符: %+v", slot)
		}
		if report.Candidates[0].Score != currentScore || report.Candidates[1].Score != newScore {
			t.Fatalf("总分不符: %+v", report.Candidates)
		}
		for _, result := range report.Candidates {
			var measuredGroups []string
			for _, contribution := range result.Breakdown {
				if contribution.GroupID == GroupFileSize || contribution.GroupID == GroupVideoBitrate {
					measuredGroups = append(measuredGroups, contribution.GroupID)
				}
			}
			if !slices.Equal(measuredGroups, []string{metric}) {
				t.Fatalf("候选应共享一个计分指标: %+v", result)
			}
		}
		return report
	}
	// 新版仅有 ED2K 的字节数，全槽按文件大小。该项分差可以超过片源分差。
	check(GroupFileSize, newVersion.ID, 92, 95)
	newVersion.VideoBitrateBps, newVersion.VideoBitrateSource = 4_500_000, "emby"
	report := check(GroupVideoBitrate, current.ID, 100, 87)
	encoded, err := json.Marshal(report.Candidates[1])
	if err != nil || !strings.Contains(string(encoded), `"sizeBytes":"1288490189"`) || !strings.Contains(string(encoded), `"videoBitrateBps":"4500000"`) {
		t.Fatalf("字节数和码率应使用十进制字符串传输: %s，%v", encoded, err)
	}
}

func TestPlanRetentionFileSizeUsesOneScaleForWholeSlot(t *testing.T) {
	engine, err := Compile(defaultRangeSlotPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		modify     func(*Candidate)
		metric     string
		status     string
		newScore   int
		currentTop bool
	}{
		{"原始大小", func(*Candidate) {}, GroupFileSize, "applied", 95, false},
		{"可靠时长消除时长差", func(c *Candidate) { c.DurationSeconds = 2_000 }, GroupFileSize, "applied", 87, true},
		{"不同集", func(c *Candidate) { c.ComparisonKey = "另一集" }, "", "incomparable", 87, true},
		{"无共同范围", func(c *Candidate) { c.ComparisonKey = "" }, "", "incomparable", 87, true},
		{"缺少大小", func(c *Candidate) { c.SizeBytes = 0 }, "", "missing", 87, true},
		{"未知媒体类型", func(c *Candidate) { c.Kind = "" }, "", "incomparable", 87, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := sizedEpisode("current", 966_367_642)
			current.Current, current.DurationSeconds = true, 1500
			newVersion := sizedEpisode("new", 1_288_490_189)
			tc.modify(&newVersion)
			report := planComparableVersions(engine, []Candidate{current, newVersion})
			slot := report.Slots[2]
			if slot.Metric != tc.metric || slot.MetricStatus != tc.status || report.Candidates[1].Score != tc.newScore || (slot.CandidateIDs[0] == "current") != tc.currentTop {
				t.Fatalf("共同依据、总分或推荐不符: %+v %+v", slot, report.Candidates)
			}
		})
	}
	current := sizedEpisode("current", 966_367_642)
	other := sizedEpisode("a", 1_288_490_189)
	unknown := sizedEpisode("b", 0)
	slot := planComparableVersions(engine, []Candidate{current, other, unknown}).Slots[2]
	if slot.Metric != "" || slot.MetricStatus != "missing" || !slices.Equal(slot.RankedCandidateIDs, []string{"a", "b", "current"}) {
		t.Fatalf("存在缺少证据的第三个候选时须整槽跳过: %+v", slot)
	}
}

func TestCompileLegacyPolicyAddsDisabledMetricGroups(t *testing.T) {
	policy := DefaultPolicy()
	policy.Retention = nil
	policy.Groups = slices.DeleteFunc(policy.Groups, func(group Group) bool {
		return group.ID == GroupFileSize || group.ID == GroupVideoBitrate
	})
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range engine.Policy().Groups {
		if (definition.ID == GroupFileSize || definition.ID == GroupVideoBitrate) && (definition.Weight != 0 || len(definition.Items) != 3) {
			t.Fatalf("旧策略应补齐默认档位并停用权重: %+v", definition)
		}
	}
	current := sizedEpisode("current", 966_367_642)
	other := sizedEpisode("other", 1_288_490_189)
	if slot := planComparableVersions(engine, []Candidate{current, other}).Slots[2]; slot.Metric != "" || slot.MetricStatus != "disabled" {
		t.Fatalf("旧策略不应自动启用大小或码率项: %+v", slot)
	}
	policy.Groups = append(policy.Groups, Group{ID: "unexpected"})
	if _, err := Compile(policy); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("缺少新评分组时仍须拒绝未知组: %v", err)
	}
}
