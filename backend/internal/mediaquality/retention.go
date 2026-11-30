package mediaquality

import (
	"cmp"
	"slices"
)

type RetentionContext struct {
	LibraryStatus string
	Comparable    bool
}

func (context RetentionContext) canRecommend() bool {
	return context.Comparable && (context.LibraryStatus == "" || context.LibraryStatus == "empty" || context.LibraryStatus == "ready")
}

type retentionCandidate struct {
	slotCandidate
	display           Result
	allowed, selected bool
	preserved         uint8
}

// PlanRetention 只生成保留建议。同一候选未入选时仍可以参加后续槽的竞争。
func (e *Engine) PlanRetention(candidates []Candidate, context RetentionContext) Report {
	policy := e.policy.Retention
	entries := make([]retentionCandidate, 0, len(candidates))
	byID := make(map[string]int, len(candidates))
	for _, candidate := range candidates {
		if _, seen := byID[candidate.ID]; seen {
			continue
		}
		byID[candidate.ID] = len(entries)
		result := e.Evaluate(candidate)
		result.SlotID, result.Status = "", "unclassified"
		state, reason := retentionEligibility(candidate, result, policy)
		allowed := state == ""
		if allowed {
			state, reason = "not-selected", "未命中启用的保留规则"
			if result.DynamicRange == "" {
				state, reason = "pending", "动态范围缺少明确的归槽依据"
			}
		}
		result.RetentionStatus, result.RetentionReason = state, reason
		entries = append(entries, retentionCandidate{
			slotCandidate: slotCandidate{candidate: candidate, result: result},
			display:       result,
			allowed:       allowed,
			preserved:     retentionPreserved(candidate, policy.Preserve),
		})
	}
	report := Report{Revision: e.revision, Mode: policy.Mode, Candidates: make([]Result, 0, len(entries))}
	rules := policy.Slots
	if policy.Mode == RetentionModePriority {
		rules = policy.Priorities
	}
	report.Slots = make([]SlotResult, 0, len(rules)+1)
	suggestedScope := suggestEpisodeScope(candidates)
	var selected int
	for _, rule := range rules {
		slot := retentionSlot(rule.ID, rule.Label, rule.Capacity)
		switch {
		case !rule.Enabled:
			slot.Status = "disabled"
		case policy.Mode == RetentionModePriority && selected != 0:
			slot.Status = "skipped"
		default:
			e.applyRetentionRule(entries, byID, &slot, rule.Match, policy, context, suggestedScope)
		}
		selected += len(slot.CandidateIDs)
		report.Slots = append(report.Slots, slot)
	}
	fallback := e.retentionFallback(entries, byID, policy, context, selected > 0, suggestedScope)
	report.FallbackStatus = fallback.Status
	if policy.Mode == RetentionModePriority || len(fallback.RankedCandidateIDs) > 0 {
		report.Slots = append(report.Slots, fallback)
	}
	for i := range report.Slots {
		slot := &report.Slots[i]
		// 扁平候选只携带所属规则的评分，避免展示其在其他规则下的不可比分数。
		slot.RankedCandidateIDs = slices.DeleteFunc(slot.RankedCandidateIDs, func(id string) bool {
			return entries[byID[id]].display.SlotID != slot.ID
		})
	}
	var retainedFeatures uint8
	for _, entry := range entries {
		if entry.selected {
			retainedFeatures |= entry.preserved
		}
	}
	for _, entry := range entries {
		result := entry.display
		if entry.allowed && !context.Comparable {
			result.RetentionStatus, result.RetentionReason = "pending", "未确认候选属于同一作品或单集，仅显示评分参考"
		} else if entry.allowed && !context.canRecommend() {
			result.RetentionStatus, result.RetentionReason = "pending", "媒体库状态尚未确认，仅显示评分参考"
		} else if context.canRecommend() && entry.candidate.Current && !entry.selected &&
			entry.candidate.RetentionBlocked == "" && entry.preserved&^retainedFeatures != 0 {
			result.RetentionStatus, result.RetentionReason = "protected", "在库版本仍提供必须保留的"+retentionPreservedLabel(policy.Preserve, entry.preserved&^retainedFeatures)
		} else if policy.Mode == RetentionModePriority && selected != 0 &&
			result.RetentionStatus == "not-selected" && result.SlotID == "" {
			result.RetentionReason = "已有更高顺位入选，未参与后续顺位"
		}
		report.Candidates = append(report.Candidates, result)
	}
	slices.SortFunc(report.Candidates, func(a, b Result) int { return cmp.Compare(a.ID, b.ID) })
	return report
}

func retentionSlot(id, label string, capacity int) SlotResult {
	return SlotResult{
		ID: id, Label: label, Capacity: capacity, Status: "empty",
		CandidateIDs: []string{}, RankedCandidateIDs: []string{},
	}
}

func (e *Engine) applyRetentionRule(entries []retentionCandidate, byID map[string]int, slot *SlotResult, match RetentionMatch, policy *RetentionPolicy, context RetentionContext, suggestedScope string) {
	pool := make([]slotCandidate, 0, len(entries))
	var require uint8
	for _, entry := range entries {
		matches := entry.allowed && retentionMatches(entry.slotCandidate, match)
		if !entry.selected && entry.candidate.Current && entry.candidate.RetentionBlocked == "" &&
			(matches || policy.Mode == RetentionModePriority) {
			require |= entry.preserved
		}
		if matches && !entry.selected {
			pool = append(pool, entry.slotCandidate)
		}
	}
	admitted, guarded := make([]slotCandidate, 0, len(pool)), make([]slotCandidate, 0)
	if policy.Mode == RetentionModeSlots && len(pool) <= slot.Capacity {
		require = 0
	}
	for _, ranked := range pool {
		entry := &entries[byID[ranked.candidate.ID]]
		missing := require &^ entry.preserved
		// 单份模式下，旧版同时提供的用户指定特征也必须由入选版完整保留。
		blocked := context.canRecommend() && missing != 0 && (!entry.candidate.Current || policy.Mode == RetentionModePriority)
		if blocked {
			entry.markRetention(ranked.result, slot.ID, "protected", "保留已有版本，候选缺少或未核实指定的"+retentionPreservedLabel(policy.Preserve, missing))
			guarded = append(guarded, ranked)
			continue
		}
		admitted = append(admitted, ranked)
	}
	e.rankRetentionPool(admitted, slot, suggestedScope)
	for _, ranked := range admitted {
		entry := &entries[byID[ranked.candidate.ID]]
		winner := context.canRecommend() && len(slot.CandidateIDs) < slot.Capacity
		switch {
		case winner:
			entry.selected = true
			slot.CandidateIDs = append(slot.CandidateIDs, entry.candidate.ID)
			entry.markRetention(ranked.result, slot.ID, "selected", "命中保留规则")
		case entry.display.SlotID == "":
			entry.markRetention(ranked.result, slot.ID, "not-selected", "同规则内排名未进入保留名额")
		}
	}
	slices.SortFunc(guarded, func(a, b slotCandidate) int { return compare(a, b, slotMetric{}) })
	for _, candidate := range guarded {
		slot.RankedCandidateIDs = append(slot.RankedCandidateIDs, candidate.candidate.ID)
	}
	if len(slot.CandidateIDs) > 0 {
		slot.Status = "selected"
	}
}

func (e *Engine) rankRetentionPool(pool []slotCandidate, slot *SlotResult, suggestedScope string) {
	for i := range pool {
		pool[i].result.Breakdown = slices.Clone(pool[i].result.Breakdown)
	}
	metric := e.scoreCommonMetric(pool)
	slot.Metric, slot.MetricStatus, slot.MetricReason, slot.MetricTieBreak = metric.group, metric.status, metric.reason, metric.tieBreak
	if metric.reason == "scope" {
		slot.ScopeSuggestion = suggestedScope
	}
	slices.SortFunc(pool, func(a, b slotCandidate) int { return compare(a, b, metric) })
	for _, candidate := range pool {
		slot.RankedCandidateIDs = append(slot.RankedCandidateIDs, candidate.candidate.ID)
	}
}

func (entry *retentionCandidate) markRetention(result Result, id, state, reason string) {
	result.SlotID, result.Status, result.RetentionStatus, result.RetentionReason = id, "ranked", state, reason
	entry.display = result
}

func (e *Engine) retentionFallback(entries []retentionCandidate, byID map[string]int, policy *RetentionPolicy, context RetentionContext, selected bool, suggestedScope string) SlotResult {
	label := "临时保底"
	if policy.Mode == RetentionModePriority {
		label = "其他可接受版本"
	}
	slot := retentionSlot(RetentionFallbackID, label, 1)
	slot.Fallback = true
	switch {
	case !policy.FallbackEnabled:
		slot.Status = "disabled"
		return slot
	case selected:
		slot.Status = "skipped"
		return slot
	case !context.canRecommend():
		slot.Status = "unavailable"
		return slot
	}
	pool, current := make([]slotCandidate, 0, len(entries)), make([]slotCandidate, 0)
	var require uint8
	for _, entry := range entries {
		if entry.candidate.Current && entry.candidate.RetentionBlocked == "" {
			require |= entry.preserved
		}
		if !entry.allowed {
			continue
		}
		if entry.candidate.Current {
			current = append(current, entry.slotCandidate)
		}
		pool = append(pool, entry.slotCandidate)
	}
	if len(current) == 0 && context.LibraryStatus != "empty" && policy.Mode == RetentionModeSlots {
		slot.Status = "unavailable"
		return slot
	}
	if policy.Mode == RetentionModeSlots && len(current) > 0 {
		pool = current
	}
	var guarded []string
	if policy.Mode == RetentionModePriority && require != 0 {
		admitted := pool[:0]
		for _, item := range pool {
			entry := &entries[byID[item.candidate.ID]]
			missing := require &^ entry.preserved
			if missing == 0 {
				admitted = append(admitted, item)
				continue
			}
			guarded = append(guarded, item.candidate.ID)
			if entry.display.SlotID == "" {
				entry.markRetention(item.result, slot.ID, "protected", "保留已有版本，候选缺少或未核实指定的"+retentionPreservedLabel(policy.Preserve, missing))
			}
		}
		pool = admitted
	}
	e.rankRetentionPool(pool, &slot, suggestedScope)
	slices.Sort(guarded)
	slot.RankedCandidateIDs = append(slot.RankedCandidateIDs, guarded...)
	if len(pool) == 0 {
		return slot
	}
	winner := pool[0]
	entries[byID[winner.candidate.ID]].selected = true
	slot.CandidateIDs = append(slot.CandidateIDs, winner.candidate.ID)
	slot.Status = "selected"
	reason := "未命中更优顺位，按其他可接受版本保留"
	if policy.Mode == RetentionModeSlots {
		reason = "暂无符合启用槽位的版本，先推荐一份作为临时保底"
	}
	if winner.candidate.Current {
		reason = "暂无合适的正式版本，继续保留在库版本"
	}
	entries[byID[winner.candidate.ID]].markRetention(winner.result, slot.ID, "fallback", reason)
	for _, ranked := range pool[1:] {
		entries[byID[ranked.candidate.ID]].markRetention(ranked.result, slot.ID, "not-selected", "保底规则仅保留排名第一的版本")
	}
	return slot
}
