package mediaquality

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestRetentionPolicyLegacyMigrationRetainsSlotCapacities(t *testing.T) {
	policy := DefaultPolicy()
	if retention := policy.Retention; retention.Mode != RetentionModePriority || !retention.FallbackEnabled || len(retention.Priorities) != 5 {
		t.Fatalf("新配置应默认顺位保留一份：%+v", retention)
	}
	policy.Retention = nil
	policy.Slots[1].Capacity = 3
	encoded, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	var legacy Policy
	if err := json.Unmarshal(encoded, &legacy); err != nil {
		t.Fatal(err)
	}
	engine, err := Compile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	retention := engine.Policy().Retention
	if retention.Mode != RetentionModeSlots || !retention.FallbackEnabled || len(retention.Slots) != 3 {
		t.Fatalf("旧配置应迁移为多槽模式：%+v", retention)
	}
	for i, slot := range legacy.Slots {
		rule := retention.Slots[i]
		if rule.ID != slot.ID || rule.Capacity != slot.Capacity || !rule.Enabled || !slices.Equal(rule.Match.DynamicRanges, []string{slot.ID}) {
			t.Fatalf("旧槽配置不一致：%+v，迁移后：%+v", slot, rule)
		}
	}
	stable, err := Compile(engine.Policy())
	if err != nil || stable.Revision() != engine.Revision() {
		t.Fatalf("迁移结果须可再次编译并保持版本：%v", err)
	}
}

func TestRetentionPolicyKeepsRuleOrderAndOwnsSnapshots(t *testing.T) {
	policy := DefaultPolicy()
	policy.Slots = nil
	policy.Retention.FallbackEnabled = false
	policy.Retention.AllowedRanges = []string{SlotSDR, SlotDV}
	policy.Retention.Preserve = []string{"zh", "mandarin"}
	policy.Retention.Priorities = []RetentionRule{
		{ID: "later-id", Label: "  兼容播放  ", Enabled: true, Match: RetentionMatch{DynamicRanges: []string{SlotSDR, SlotDV}, Resolutions: []string{"1080p", "720p"}}},
		{ID: "former-id", Label: "关闭的规则", Capacity: 1},
	}
	policy.Retention.Slots = []RetentionRule{}
	engine, err := Compile(policy)
	if err != nil {
		t.Fatal(err)
	}
	compiled := engine.Policy()
	rules := compiled.Retention.Priorities
	if len(compiled.Slots) != 3 || compiled.Retention.Slots == nil || len(compiled.Retention.Slots) != 0 || compiled.Retention.FallbackEnabled || rules[0].Label != "兼容播放" || rules[0].Capacity != 1 || rules[1].Enabled {
		t.Fatalf("顺位、容量或显式空配置不一致：%+v", compiled.Retention)
	}
	if rules[0].ID != "later-id" || rules[1].ID != "former-id" || !slices.Equal(rules[0].Match.DynamicRanges, []string{SlotDV, SlotSDR}) {
		t.Fatalf("应保留规则顺序，只规范化单项多选条件：%+v", rules)
	}
	canonical := engine.Policy()
	policy.Retention.Priorities[0].Match.DynamicRanges[0] = SlotHDR
	policy.Retention.AllowedRanges[0] = SlotHDR
	policy.Retention.Preserve[0] = "zh-styled-ass"
	compiled.Retention.Priorities[0].Match.Resolutions[0] = "2160p"
	compiled.Retention.Priorities[1].Label = "改写尝试"
	if !reflect.DeepEqual(engine.Policy(), canonical) {
		t.Fatalf("输入和返回值的变更不得影响引擎快照：%+v", engine.Policy().Retention)
	}
	canonical.Retention.Priorities[0], canonical.Retention.Priorities[1] = canonical.Retention.Priorities[1], canonical.Retention.Priorities[0]
	reordered, err := Compile(canonical)
	if err != nil || reordered.Revision() == engine.Revision() {
		t.Fatalf("调换规则顺序须改变版本：%v", err)
	}
}

func TestRetentionPolicyRejectsInvalidRuleAndConditions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*RetentionPolicy)
	}{
		{"未知模式", func(p *RetentionPolicy) { p.Mode = "unknown" }},
		{"保底编号", func(p *RetentionPolicy) { p.Slots[0].ID = RetentionFallbackID }},
		{"重复规则", func(p *RetentionPolicy) { p.Priorities[1].ID = p.Priorities[0].ID }},
		{"保留数量", func(p *RetentionPolicy) { p.Slots[0].Capacity = 0 }},
		{"顺位仅保留一份", func(p *RetentionPolicy) { p.Priorities[0].Capacity = 2 }},
		{"空名称", func(p *RetentionPolicy) { p.Slots[0].Label = " " }},
		{"开启无条件", func(p *RetentionPolicy) { p.Slots[0].Match = RetentionMatch{} }},
		{"未知范围", func(p *RetentionPolicy) { p.AllowedRanges = []string{"hlg"} }},
		{"最低分辨率", func(p *RetentionPolicy) { p.MinResolution = "min" }},
		{"未知编码", func(p *RetentionPolicy) { p.Slots[0].Match.VideoCodecs = []string{"unknown"} }},
		{"未知必保项目", func(p *RetentionPolicy) { p.Preserve = []string{"original"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := DefaultPolicy()
			tc.change(policy.Retention)
			if _, err := Compile(policy); !errors.Is(err, ErrInvalidPolicy) {
				t.Fatalf("应拒绝无效保留配置：%v", err)
			}
		})
	}
}
