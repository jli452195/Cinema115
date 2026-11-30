package mediaquality

import (
	"slices"
	"testing"
)

func TestRetentionPriorityUsesFirstEligibleRuleAndProtectsExistingFeatures(t *testing.T) {
	policy := DefaultPolicy()
	policy.Retention.Preserve = []string{"zh"}
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	old := sizedEpisode("old", 0)
	old.Current = true
	old.Subtitles = []Track{{Language: "zh-CN", Codec: "srt"}}
	higher := retentionUHD("new", "dv hdr10")
	ready := RetentionContext{LibraryStatus: "ready", Comparable: true}

	report := engine.PlanRetention([]Candidate{old, higher}, ready)
	if selected := retentionSelected(report); !slices.Equal(selected, []string{"old"}) ||
		report.Candidates[0].RetentionStatus != "protected" {
		t.Fatalf("高顺位候选必须保留指定字幕：%+v", report)
	}

	higher.Subtitles = old.Subtitles
	report = engine.PlanRetention([]Candidate{old, higher}, ready)
	if selected := retentionSelected(report); !slices.Equal(selected, []string{"new"}) ||
		report.Slots[0].Status != "selected" || report.Slots[1].Status != "skipped" {
		t.Fatalf("高顺位能保留指定字幕时应优先推荐一次：%+v", report)
	}
	report = engine.PlanRetention([]Candidate{old, higher}, RetentionContext{LibraryStatus: "incomplete", Comparable: true})
	if len(retentionSelected(report)) != 0 || len(report.Slots[0].RankedCandidateIDs) != 1 ||
		report.Candidates[0].RetentionStatus != "pending" {
		t.Fatalf("媒体库信息未读全时只能显示参考排序：%+v", report)
	}
}

func TestRetentionSlotsOfferOnlyOneTemporaryFallbackAndDeduplicateWinners(t *testing.T) {
	policy := DefaultPolicy()
	policy.Retention.Mode = RetentionModeSlots
	policy.Retention.Slots = []RetentionRule{
		{ID: "collection", Label: "收藏", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotDV}}},
		{ID: "commentary", Label: "国语", Enabled: true, Capacity: 1, Match: RetentionMatch{Audio: []string{"mandarin"}}},
	}
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	first, second := retentionUHD("first", SlotDV), retentionUHD("second", SlotDV)
	first.Audio = []Track{{Language: "cmn", Codec: "truehd"}}
	second.Audio = []Track{{Language: "cmn", Codec: "aac"}}
	empty := RetentionContext{LibraryStatus: "empty", Comparable: true}
	report := engine.PlanRetention([]Candidate{second, first}, empty)
	if !slices.Equal(retentionSelected(report), []string{"first", "second"}) || report.FallbackStatus != "skipped" {
		t.Fatalf("重叠槽只排除已入选的候选：%+v", report)
	}
	if !slices.Equal(report.Slots[0].RankedCandidateIDs, []string{"first"}) ||
		!slices.Equal(report.Slots[1].RankedCandidateIDs, []string{"second"}) {
		t.Fatalf("每份候选只在实际归入的槽展示其评分：%+v", report)
	}

	unknown := Candidate{ID: "unknown"}
	blocked := Candidate{ID: "multi", RetentionBlocked: "这是多集版本"}
	report = engine.PlanRetention([]Candidate{blocked, unknown}, empty)
	if !slices.Equal(retentionSelected(report), []string{"unknown"}) ||
		report.Slots[2].ID != RetentionFallbackID || report.Candidates[0].RetentionReason != blocked.RetentionBlocked {
		t.Fatalf("已确认空库时仅允许一个归属合格的保底候选：%+v", report)
	}
	for _, context := range []RetentionContext{
		{Comparable: true}, {LibraryStatus: "unavailable", Comparable: true}, {LibraryStatus: "empty"},
	} {
		report = engine.PlanRetention([]Candidate{unknown}, context)
		if len(retentionSelected(report)) != 0 || report.FallbackStatus != "unavailable" {
			t.Fatalf("媒体库或比较范围未确认时不能补位：%+v", report)
		}
	}
	unknown.Current = true
	report = engine.PlanRetention([]Candidate{unknown, {ID: "incoming"}}, RetentionContext{LibraryStatus: "ready", Comparable: true})
	if selected := retentionSelected(report); !slices.Equal(selected, []string{"unknown"}) {
		t.Fatalf("已经在库的未归槽版本应继续保留：%+v", report)
	}
}

func TestRetentionPriorityFallbackRanksWithCurrentCandidateAndHonorsAcceptance(t *testing.T) {
	policy := DefaultPolicy()
	policy.Retention.AllowedRanges = []string{SlotSDR}
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	old := sizedEpisode("old", 0)
	old.Current = true
	old.Attributes["resolution"] = Evidence{Value: "720p", State: StateKnown}
	newVersion := sizedEpisode("new", 0)
	newVersion.Attributes["resolution"] = old.Attributes["resolution"]
	newVersion.Attributes["source"] = Evidence{Value: "bluray", State: StateKnown}
	excluded := retentionUHD("dv", SlotDV)
	report := engine.PlanRetention([]Candidate{old, newVersion, excluded}, RetentionContext{LibraryStatus: "ready", Comparable: true})
	if !slices.Equal(retentionSelected(report), []string{"new"}) || report.FallbackStatus != "selected" ||
		report.Candidates[0].RetentionStatus != "excluded" {
		t.Fatalf("顺位保底须同当前版本比较，且遵守接受范围：%+v", report)
	}
	newVersion.Attributes["source"] = old.Attributes["source"]
	report = engine.PlanRetention([]Candidate{newVersion, old}, RetentionContext{LibraryStatus: "ready", Comparable: true})
	if selected := retentionSelected(report); !slices.Equal(selected, []string{"old"}) {
		t.Fatalf("保底同分须优先在库版本：%+v", report)
	}
}

func TestRetentionAudioFactsRecognizeAtmosTrackAsLosslessAndMandarin(t *testing.T) {
	policy := DefaultPolicy()
	policy.Retention.Priorities[0].Match.Audio = []string{"lossless"}
	policy.Retention.Preserve = []string{"mandarin"}
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	current := sizedEpisode("current", 0)
	current.Current = true
	current.Audio = []Track{{Language: "cmn", Codec: "aac"}}
	candidate := retentionUHD("candidate", SlotDV)
	candidate.Audio = []Track{{Language: "zho-cmn", Codec: "TrueHD", Atmos: true}}
	report := planComparableVersions(engine, []Candidate{current, candidate})
	if selected := retentionSelected(report); !slices.Equal(selected, []string{candidate.ID}) {
		t.Fatalf("TrueHD Atmos 国语轨应该同时满足无损与保留国语条件：%+v", report)
	}
	var audioItems []string
	for _, item := range report.Candidates[0].Breakdown {
		if item.GroupID == "audio" {
			audioItems = append(audioItems, item.ItemID)
		}
	}
	if !slices.Equal(audioItems, []string{"truehd-atmos", "mandarin"}) {
		t.Fatalf("保留匹配不应改变实际计分项：%v", audioItems)
	}
}

func retentionUHD(id, dynamicRange string) Candidate {
	candidate := sizedEpisode(id, 0)
	candidate.Attributes["dynamicRange"] = Evidence{Value: dynamicRange, State: StateKnown}
	candidate.Attributes["resolution"] = Evidence{Value: "2160p", State: StateKnown}
	return candidate
}

func retentionSelected(report Report) []string {
	var selected []string
	for _, slot := range report.Slots {
		selected = append(selected, slot.CandidateIDs...)
	}
	return selected
}
