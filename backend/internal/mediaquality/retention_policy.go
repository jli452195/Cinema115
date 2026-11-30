package mediaquality

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	RetentionModePriority = "priority"
	RetentionModeSlots    = "slots"
	RetentionFallbackID   = "fallback"
)

type RetentionPolicy struct {
	Mode            string          `json:"mode"`
	Priorities      []RetentionRule `json:"priorities"`
	Slots           []RetentionRule `json:"slots"`
	FallbackEnabled bool            `json:"fallbackEnabled"`
	AllowedRanges   []string        `json:"allowedRanges,omitempty"`
	MinResolution   string          `json:"minResolution,omitempty"`
	Preserve        []string        `json:"preserve,omitempty"`
}

type RetentionRule struct {
	ID       string         `json:"id"`
	Label    string         `json:"label"`
	Enabled  bool           `json:"enabled"`
	Capacity int            `json:"capacity"`
	Match    RetentionMatch `json:"match"`
}

// RetentionMatch 每个属性允许命中其中一项，填写的属性须同时满足。
type RetentionMatch struct {
	DynamicRanges []string `json:"dynamicRanges,omitempty"`
	Resolutions   []string `json:"resolutions,omitempty"`
	Sources       []string `json:"sources,omitempty"`
	VideoCodecs   []string `json:"videoCodecs,omitempty"`
	Audio         []string `json:"audio,omitempty"`
	Subtitles     []string `json:"subtitles,omitempty"`
}

func defaultRetentionPolicy(slots []Slot) *RetentionPolicy {
	policy := &RetentionPolicy{
		Mode:            RetentionModePriority,
		FallbackEnabled: true,
		Priorities: []RetentionRule{
			{ID: "uhd-dv", Label: "2160p 杜比视界", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotDV}, Resolutions: []string{"2160p"}}},
			{ID: "uhd-hdr", Label: "2160p HDR", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotHDR}, Resolutions: []string{"2160p"}}},
			{ID: "uhd-sdr", Label: "2160p SDR", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotSDR}, Resolutions: []string{"2160p"}}},
			{ID: "hd-hdr", Label: "1080p 高动态范围", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotDV, SlotHDR}, Resolutions: []string{"1080p"}}},
			{ID: "hd-sdr", Label: "1080p SDR", Enabled: true, Capacity: 1, Match: RetentionMatch{DynamicRanges: []string{SlotSDR}, Resolutions: []string{"1080p"}}},
		},
		Slots: make([]RetentionRule, 0, len(slots)),
	}
	labels := map[string]string{SlotDV: "杜比视界", SlotHDR: "高动态范围", SlotSDR: "标准动态范围"}
	for _, slot := range slots {
		policy.Slots = append(policy.Slots, RetentionRule{
			ID: slot.ID, Label: labels[slot.ID], Enabled: true, Capacity: slot.Capacity,
			Match: RetentionMatch{DynamicRanges: []string{slot.ID}},
		})
	}
	return policy
}

func compileRetention(input *RetentionPolicy, legacySlots []Slot) (*RetentionPolicy, error) {
	if input == nil {
		migrated := defaultRetentionPolicy(legacySlots)
		migrated.Mode = RetentionModeSlots
		return migrated, nil
	}
	if input.Mode != RetentionModePriority && input.Mode != RetentionModeSlots {
		return nil, fmt.Errorf("%w：未知保留方式 %q", ErrInvalidPolicy, input.Mode)
	}
	retention := *input
	var err error
	retention.AllowedRanges, err = normalizeRetentionValues(input.AllowedRanges, "dynamicRange")
	if err != nil {
		return nil, err
	}
	if retention.MinResolution != "" && !allowedRetentionValue("resolution", retention.MinResolution) {
		return nil, fmt.Errorf("%w：最低分辨率 %q 无效", ErrInvalidPolicy, retention.MinResolution)
	}
	retention.Preserve, err = normalizeRetentionValues(input.Preserve, "preserve")
	if err != nil {
		return nil, err
	}
	retention.Priorities, err = compileRetentionRules(input.Priorities, true)
	if err != nil {
		return nil, err
	}
	retention.Slots, err = compileRetentionRules(input.Slots, false)
	if err != nil {
		return nil, err
	}
	return &retention, nil
}

var retentionRuleIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func compileRetentionRules(input []RetentionRule, priority bool) ([]RetentionRule, error) {
	rules := make([]RetentionRule, 0, len(input))
	ids := make(map[string]struct{}, len(input))
	for _, rule := range input {
		if !retentionRuleIDPattern.MatchString(rule.ID) || strings.EqualFold(rule.ID, RetentionFallbackID) {
			return nil, fmt.Errorf("%w：保留规则编号 %q 无效", ErrInvalidPolicy, rule.ID)
		}
		if _, exists := ids[rule.ID]; exists {
			return nil, fmt.Errorf("%w：保留规则编号 %q 重复", ErrInvalidPolicy, rule.ID)
		}
		ids[rule.ID] = struct{}{}
		rule.Label = strings.TrimSpace(rule.Label)
		if rule.Label == "" || strings.ContainsFunc(rule.Label, unicode.IsControl) {
			return nil, fmt.Errorf("%w：保留规则 %q 的名称无效", ErrInvalidPolicy, rule.ID)
		}
		if priority && rule.Capacity == 0 {
			rule.Capacity = 1
		}
		if rule.Capacity < 1 || rule.Capacity > 5 || (priority && rule.Capacity != 1) {
			return nil, fmt.Errorf("%w：保留规则 %q 的数量无效", ErrInvalidPolicy, rule.ID)
		}
		if err := normalizeRetentionMatch(&rule.Match, rule.Enabled); err != nil {
			return nil, fmt.Errorf("保留规则 %q：%w", rule.ID, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func normalizeRetentionMatch(match *RetentionMatch, enabled bool) error {
	conditionCount := 0
	for _, condition := range []struct {
		group  string
		values *[]string
	}{
		{"dynamicRange", &match.DynamicRanges},
		{"resolution", &match.Resolutions},
		{"source", &match.Sources},
		{"videoCodec", &match.VideoCodecs},
		{"audio", &match.Audio},
		{"subtitles", &match.Subtitles},
	} {
		values, err := normalizeRetentionValues(*condition.values, condition.group)
		if err != nil {
			return err
		}
		*condition.values = values
		conditionCount += len(values)
	}
	if enabled && conditionCount == 0 {
		return fmt.Errorf("%w：启用的规则至少需要一项匹配条件", ErrInvalidPolicy)
	}
	return nil
}

func normalizeRetentionValues(input []string, group string) ([]string, error) {
	if len(input) == 0 {
		return nil, nil
	}
	values := slices.Clone(input)
	slices.Sort(values)
	for i, value := range values {
		if !allowedRetentionValue(group, value) || (i > 0 && value == values[i-1]) {
			return nil, fmt.Errorf("%w：%q 的条件 %q 无效或重复", ErrInvalidPolicy, group, value)
		}
	}
	return values, nil
}

func allowedRetentionValue(group, value string) bool {
	switch group {
	case "dynamicRange":
		return slices.Contains(slotIDs[:], value)
	case "preserve":
		return value == "mandarin" || value == "zh" || value == "zh-styled-ass"
	case "subtitles":
		if value == "zh" {
			return true
		}
	}
	for _, definition := range defaults {
		if definition.id == group {
			return slices.ContainsFunc(definition.items, func(item itemDefault) bool { return item.id == value })
		}
	}
	return false
}

func cloneRetentionPolicy(policy *RetentionPolicy) *RetentionPolicy {
	if policy == nil {
		return nil
	}
	clone := *policy
	clone.Priorities = cloneRetentionRules(policy.Priorities)
	clone.Slots = cloneRetentionRules(policy.Slots)
	clone.AllowedRanges = slices.Clone(policy.AllowedRanges)
	clone.Preserve = slices.Clone(policy.Preserve)
	return &clone
}

func cloneRetentionRules(input []RetentionRule) []RetentionRule {
	rules := slices.Clone(input)
	for i := range rules {
		match := &rules[i].Match
		match.DynamicRanges = slices.Clone(match.DynamicRanges)
		match.Resolutions = slices.Clone(match.Resolutions)
		match.Sources = slices.Clone(match.Sources)
		match.VideoCodecs = slices.Clone(match.VideoCodecs)
		match.Audio = slices.Clone(match.Audio)
		match.Subtitles = slices.Clone(match.Subtitles)
	}
	return rules
}
