package mediaquality

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// 计算规则变化时更新版本，防止旧报告的评分标识与新结果混用。
const revisionPrefix = "mediaquality-v6"

const (
	SlotDV  = "dv"
	SlotHDR = "hdr"
	SlotSDR = "sdr"

	GroupFileSize     = "fileSize"
	GroupVideoBitrate = "videoBitrate"
)

var ErrInvalidPolicy = errors.New("评分配置无效")

type Policy struct {
	Groups    []Group          `json:"groups"`
	Slots     []Slot           `json:"slots"`
	Retention *RetentionPolicy `json:"retention,omitempty"`
}

type Group struct {
	ID     string `json:"id"`
	Weight int    `json:"weight"`
	Items  []Item `json:"items"`
}

type Item struct {
	ID     string `json:"id"`
	Points int    `json:"points"`
}

type Slot struct {
	ID       string `json:"id"`
	Capacity int    `json:"capacity"`
}

type GroupDefinition struct {
	ID    string           `json:"id"`
	Label string           `json:"label"`
	Items []ItemDefinition `json:"items"`
}

type ItemDefinition struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type groupDefault struct {
	id, label string
	weight    int
	items     []itemDefault
}

type itemDefault struct {
	id, label string
	points    int
}

var defaults = []groupDefault{
	{"resolution", "分辨率", 5, []itemDefault{
		{"4320p", "4320p", 11}, {"2160p", "2160p", 10}, {"1440p", "1440p", 9}, {"1080p", "1080p", 8},
		{"1080i", "1080i", 7}, {"720p", "720p", 6}, {"576p", "576p", 4}, {"480p", "480p", 3},
	}},
	{"source", "片源", 5, []itemDefault{
		{"remux", "REMUX", 10}, {"bluray", "BluRay", 9}, {"bdrip", "BDRip", 8}, {"bd", "BD（形式未标）", 8}, {"webdl", "WEB-DL", 7},
		{"webrip", "WEBRip", 5}, {"hdtv", "HDTV", 4}, {"dvdrip", "DVDRip", 3},
	}},
	{"videoCodec", "视频编码", 2, []itemDefault{
		{"h264", "H.264", 6}, {"hevc", "HEVC", 8}, {"av1", "AV1", 8}, {"vp9", "VP9", 6}, {"mpeg2", "MPEG-2", 3},
	}},
	{"bitDepth", "位深", 1, []itemDefault{
		{"8bit", "8 bit", 4}, {"10bit", "10 bit", 6}, {"12bit", "12 bit", 7},
	}},
	{"audio", "音轨", 2, []itemDefault{
		{"truehd-atmos", "TrueHD Atmos", 10}, {"atmos", "Atmos", 8}, {"lossless", "无损音轨", 8},
		{"surround", "多声道", 5}, {"stereo", "双声道", 3}, {"mandarin", "国语音轨", 4},
	}},
	{"subtitles", "字幕", 2, []itemDefault{
		{"zh-styled-ass", "中文 ASS 特效字幕", 10}, {"zh-ass", "中文 ASS 字幕", 7},
		{"zh-text", "中文文本字幕", 5}, {"zh-graphical", "中文图形字幕", 4}, {"zh-external", "中文外挂字幕", 3},
	}},
	{GroupFileSize, "文件大小", 2, []itemDefault{
		{"low", "偏小", -4}, {"standard", "标准", 0}, {"high", "较大", 4},
	}},
	{GroupVideoBitrate, "视频码率", 2, []itemDefault{
		{"low", "偏低", -4}, {"standard", "标准", 0}, {"high", "较高", 4},
	}},
}

var slotIDs = [...]string{SlotDV, SlotHDR, SlotSDR}

func Catalog() []GroupDefinition {
	groups := make([]GroupDefinition, 0, len(defaults))
	for _, source := range defaults {
		group := GroupDefinition{ID: source.id, Label: source.label, Items: make([]ItemDefinition, 0, len(source.items))}
		for _, item := range source.items {
			group.Items = append(group.Items, ItemDefinition{ID: item.id, Label: item.label})
		}
		groups = append(groups, group)
	}
	return groups
}

func DefaultPolicy() Policy {
	policy := Policy{Groups: make([]Group, 0, len(defaults)), Slots: make([]Slot, 0, len(slotIDs))}
	for _, source := range defaults {
		group := Group{ID: source.id, Weight: source.weight, Items: make([]Item, 0, len(source.items))}
		for _, item := range source.items {
			group.Items = append(group.Items, Item{ID: item.id, Points: item.points})
		}
		policy.Groups = append(policy.Groups, group)
	}
	for _, id := range slotIDs {
		policy.Slots = append(policy.Slots, Slot{ID: id, Capacity: 1})
	}
	policy.Retention = defaultRetentionPolicy(policy.Slots)
	return policy
}

type Engine struct {
	policy   Policy
	weights  map[string]int
	points   map[string]map[string]int
	revision string
}

// Compile 校验完整配置并固定一份内部快照，计算时可并行复用。
func Compile(policy Policy) (*Engine, error) {
	legacySlotsRequired := policy.Retention == nil || len(policy.Slots) > 0
	if len(policy.Groups) > len(defaults) || (legacySlotsRequired && len(policy.Slots) != len(slotIDs)) {
		return nil, fmt.Errorf("%w：必须提供完整的评分组和槽位", ErrInvalidPolicy)
	}
	groups := make(map[string]Group, len(defaults))
	for _, group := range policy.Groups {
		if _, exists := groups[group.ID]; exists || group.Weight < 0 || group.Weight > 10 {
			return nil, fmt.Errorf("%w：评分组 %q 重复或权重超出 0–10", ErrInvalidPolicy, group.ID)
		}
		groups[group.ID] = group
	}
	slots := make(map[string]Slot, len(slotIDs))
	for _, slot := range policy.Slots {
		if _, exists := slots[slot.ID]; exists || slot.Capacity < 1 || slot.Capacity > 5 {
			return nil, fmt.Errorf("%w：槽位 %q 重复或保留数量超出 1–5", ErrInvalidPolicy, slot.ID)
		}
		slots[slot.ID] = slot
	}
	engine := &Engine{policy: DefaultPolicy(), weights: make(map[string]int, len(defaults)), points: make(map[string]map[string]int, len(defaults))}
	for i, group := range engine.policy.Groups {
		input, ok := groups[group.ID]
		if !ok && (group.ID == GroupFileSize || group.ID == GroupVideoBitrate) {
			// 旧配置补入新组的默认档位，权重初始为零以保留原评分偏好。
			input, ok = Group{ID: group.ID, Items: group.Items}, true
		}
		if !ok || len(input.Items) > len(group.Items) {
			return nil, fmt.Errorf("%w：评分组 %q 或其档位不完整", ErrInvalidPolicy, group.ID)
		}
		delete(groups, group.ID)
		items := make(map[string]int, len(group.Items))
		for _, item := range input.Items {
			if _, exists := items[item.ID]; exists || item.Points < -100 || item.Points > 100 {
				return nil, fmt.Errorf("%w：评分组 %q 的档位 %q 重复或分值超出 -100–100", ErrInvalidPolicy, group.ID, item.ID)
			}
			items[item.ID] = item.Points
		}
		// 旧配置没有独立的 BD 档位，沿用其 BDRip 分值，保留原有片源偏好。
		if group.ID == "source" && len(items) == len(group.Items)-1 {
			if _, hasBD := items["bd"]; !hasBD {
				if points, hasBDRip := items["bdrip"]; hasBDRip {
					items["bd"] = points
				}
			}
		}
		for j, item := range group.Items {
			points, exists := items[item.ID]
			if !exists {
				return nil, fmt.Errorf("%w：评分组 %q 缺少档位 %q", ErrInvalidPolicy, group.ID, item.ID)
			}
			engine.policy.Groups[i].Items[j].Points = points
		}
		engine.policy.Groups[i].Weight = input.Weight
		engine.weights[group.ID] = input.Weight
		engine.points[group.ID] = items
	}
	if len(groups) != 0 {
		return nil, fmt.Errorf("%w：存在未知评分组", ErrInvalidPolicy)
	}
	if legacySlotsRequired {
		for i, id := range slotIDs {
			slot, exists := slots[id]
			if !exists {
				return nil, fmt.Errorf("%w：缺少槽位 %q", ErrInvalidPolicy, id)
			}
			engine.policy.Slots[i] = slot
		}
	}
	retention, err := compileRetention(policy.Retention, engine.policy.Slots)
	if err != nil {
		return nil, err
	}
	engine.policy.Retention = retention
	encoded, err := json.Marshal(engine.policy)
	if err != nil {
		return nil, fmt.Errorf("编码评分配置: %w", err)
	}
	hash := sha256.Sum256(encoded)
	engine.revision = revisionPrefix + ":" + hex.EncodeToString(hash[:])
	return engine, nil
}

func (e *Engine) Revision() string { return e.revision }

func (e *Engine) Policy() Policy {
	copy := Policy{Groups: make([]Group, len(e.policy.Groups)), Slots: append([]Slot(nil), e.policy.Slots...), Retention: cloneRetentionPolicy(e.policy.Retention)}
	for i, group := range e.policy.Groups {
		copy.Groups[i] = Group{ID: group.ID, Weight: group.Weight, Items: append([]Item(nil), group.Items...)}
	}
	return copy
}
