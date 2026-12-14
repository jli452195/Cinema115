package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"strm115/backend/internal/mediafacts"
	"strm115/backend/internal/mediaquality"
	"strm115/backend/internal/model"
)

// 冲突声明只用于说明跳过原因，绝不据此选片。
var fillDeclaredEpisode = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,4})\s*E([0-9]{1,5})`)

func fillAffectedEpisode(c EpisodeFillCandidate, name string, coord mediafacts.CoordinateClaim, wanted map[model.EpisodeKey]bool) (model.EpisodeKey, bool) {
	n := coord.Numbering
	for e := n.Episode; e <= max(n.Episode, n.EndEpisode); e++ {
		k := model.EpisodeKey{Season: n.Season, Episode: e}
		if wanted[k] {
			return k, true
		}
	}
	if !coord.Valid && coord.Found {
		for _, m := range fillDeclaredEpisode.FindAllStringSubmatch(name, -1) {
			season, _ := strconv.Atoi(m[1])
			episode, _ := strconv.Atoi(m[2])
			k := model.EpisodeKey{Season: season, Episode: episode}
			if wanted[k] {
				return k, true
			}
		}
	}
	if c.Season != nil && c.Episode != nil {
		k := model.EpisodeKey{Season: int(*c.Season), Episode: int(*c.Episode)}
		if float64(k.Season) == *c.Season && float64(k.Episode) == *c.Episode && wanted[k] {
			return k, true
		}
	}
	return model.EpisodeKey{}, false
}

func (p *EpisodeFillPlan) selectED2K(ctx context.Context, inputs []EpisodeFillCandidate, wanted map[model.EpisodeKey]bool, ordered []model.EpisodeKey, policy mediaquality.Policy) error {
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		return err
	}
	byHash := make(map[string]EpisodeFillPick)
	conflicts := make(map[string]string)
	sizes := make(map[string]int64)
	coordinates := make(map[string]model.EpisodeKey)
	rejected := make(map[model.EpisodeKey]EpisodeFillSkip)
	priority := map[string]int{"size_conflict": 3, "invalid_video": 2, "ambiguous_episode": 1}
	reject := func(v EpisodeFillSkip) {
		old, ok := rejected[v.EpisodeKey]
		if !ok || priority[v.Code] > priority[old.Code] || v.Code == old.Code && v.CandidateID < old.CandidateID {
			rejected[v.EpisodeKey] = v
		}
	}
	for _, c := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw := strings.TrimSpace(c.URL)
		if len(raw) > 4096 || len(c.ID) > 128 || len(c.VersionKey) > 2048 || len(c.Version) > 1024 || len(c.Name) > 1024 {
			p.Summary.IgnoredCandidateCount++
			continue
		}
		link, err := parseED2KFile(raw)
		if err != nil {
			p.Summary.IgnoredCandidateCount++
			continue
		}
		id := ed2kResourceKey(link.Hash, link.Size)
		if c.ID != "" && !strings.EqualFold(c.ID, id) {
			p.Summary.IgnoredCandidateCount++
			continue
		}
		if size, ok := sizes[link.Hash]; ok && size != link.Size {
			conflicts[link.Hash] = "size_conflict"
		}
		sizes[link.Hash] = link.Size
		facts := mediafacts.ParseFilename(link.Name)
		coordinate := facts.Coordinate
		k := model.EpisodeKey{Season: coordinate.Numbering.Season, Episode: coordinate.Numbering.Episode}
		affected, relevant := fillAffectedEpisode(c, link.Name, coordinate, wanted)
		if !relevant {
			p.Summary.IgnoredCandidateCount++
		}
		if !ed2kShareVideoAllowed(GenerateInput{}, link.Name, link.Size) {
			if relevant {
				reject(EpisodeFillSkip{EpisodeKey: affected, CandidateID: id, FileName: link.Name, Code: "invalid_video", Reason: "ED2K 文件后缀不是受支持的视频格式"})
			}
			continue
		}
		// 无关候选也参与同哈希冲突核验，避免通过另一个文件名掩盖歧义。
		prev, seen := coordinates[link.Hash]
		coordinates[link.Hash] = k
		if c.Ambiguous || !coordinate.Valid || coordinate.Numbering.EndEpisode != 0 || facts.Identity.Conflict != "" || k.Season < 1 || k.Episode < 1 ||
			c.Season != nil && *c.Season != float64(k.Season) || c.Episode != nil && *c.Episode != float64(k.Episode) ||
			facts.Identity.TMDBID > 0 && facts.Identity.TMDBID != p.TMDBID || seen && prev != k {
			if conflicts[link.Hash] == "" {
				conflicts[link.Hash] = "ambiguous_episode"
			}
			if relevant {
				reject(EpisodeFillSkip{EpisodeKey: affected, CandidateID: id, FileName: link.Name, Code: "ambiguous_episode", Reason: "作品或季集声明冲突、包含多集或缺少明确的正季单集编号"})
			}
			continue
		}
		if !wanted[k] {
			continue
		}
		version := strings.TrimSpace(c.Version)
		if version == "" {
			stem := strings.TrimSuffix(link.Name, path.Ext(link.Name))
			version = strings.Trim(stem[:coordinate.Start]+stem[coordinate.End:], " .-_")
		}
		group := strings.TrimSpace(c.VersionKey)
		if group == "" {
			group = strings.ToLower(version)
		}
		canonical := fmt.Sprintf("ed2k://|file|%s|%d|%s|/", url.PathEscape(link.Name), link.Size, link.Hash)
		if old, ok := byHash[link.Hash]; ok && old.URL <= canonical {
			continue
		}
		label, score := fillFileQuality(engine, id, link.Name, link.Size, "ed2k", facts)
		pick := EpisodeFillPick{EpisodeKey: k, CandidateID: id, FileName: link.Name, Size: link.Size, Version: version,
			QualityLabel: label, Score: score, URL: canonical, group: group}
		byHash[link.Hash] = pick
	}
	pools := make(fillPools)
	for key, pick := range byHash {
		if code := conflicts[key]; code != "" {
			reason := "同一文件的季集声明冲突"
			if code == "size_conflict" {
				reason = "相同 ED2K 哈希对应不同大小"
			}
			reject(EpisodeFillSkip{EpisodeKey: pick.EpisodeKey, CandidateID: pick.CandidateID, FileName: pick.FileName, Code: code, Reason: reason})
			continue
		}
		pools[pick.EpisodeKey] = append(pools[pick.EpisodeKey], pick)
	}
	p.rank(ordered, pools)
	// 只解释最终仍无可用资源的缺集，每集一项；有替代版本时无需告警。
	for _, k := range p.Uncovered {
		if skip, ok := rejected[k]; ok {
			p.Skipped = append(p.Skipped, skip)
		}
	}
	return nil
}

// 调用方已验证文件类型、大小和单集坐标，沿用同一次解析的事实，不再反解链接和文件名。
func fillFileQuality(engine *mediaquality.Engine, id, name string, size int64, source string, facts mediafacts.FilenameFacts) (string, int) {
	q := mediaQualityFilenameEvidence(id, name, "filename")
	q.SizeBytes, q.SizeSource, q.Kind = size, source, "tv"
	q.ComparisonKey, q.ComparisonEpisode = mediaQualityEpisodeScope(facts)
	labels := make([]string, 0, 3)
	for _, field := range []string{"resolution", "source", "videoCodec"} {
		if attr := q.Attributes[field]; attr.State == mediaquality.StateKnown {
			value := attr.Value
			if source == "ed2k" && field != "resolution" {
				value = strings.ToUpper(value)
			}
			labels = append(labels, value)
		}
	}
	return strings.Join(labels, " · "), engine.Evaluate(q).Score
}

type fillVersion struct {
	season int
	group  string
}
type fillCoverage struct {
	count, score int
	first        string
}

func (v EpisodeFillPick) versionKey() fillVersion { return fillVersion{v.Season, v.group} }

type fillPools map[model.EpisodeKey][]EpisodeFillPick

// 优先保留前面各集的首选。当前集没有空闲文件名时，才沿同名关系为前面的集寻找替代。
func (pools fillPools) assign(ordered []model.EpisodeKey) map[model.EpisodeKey]int {
	chosen := make(map[model.EpisodeKey]int)
	owner := make(map[string]model.EpisodeKey)
	names := make(map[model.EpisodeKey][]string)
	for k, pool := range pools {
		names[k] = make([]string, len(pool))
		for i, v := range pool {
			names[k][i] = fillNameKey(v.FileName)
		}
	}
	visited := make(map[model.EpisodeKey]int)
	var place func(model.EpisodeKey, int) bool
	place = func(k model.EpisodeKey, round int) bool {
		if visited[k] == round {
			return false
		}
		visited[k] = round
		for i, name := range names[k] {
			if _, taken := owner[name]; !taken {
				owner[name], chosen[k] = k, i
				return true
			}
		}
		for i, name := range names[k] {
			if place(owner[name], round) {
				owner[name], chosen[k] = k, i
				return true
			}
		}
		return false
	}
	for i, key := range ordered {
		place(key, i+1)
	}
	return chosen
}

// 对已核验来源按季贪心覆盖剩余缺集。重叠部分只分配一次，同一链接的多个版本不重复加权。
func (pools fillPools) preferredShares(qualityFirst bool) map[model.EpisodeKey]string {
	type sourceCoverage struct {
		members map[model.EpisodeKey]int
		score   int
	}
	groups := map[fillVersion]*sourceCoverage{}
	for k, pool := range pools {
		for _, v := range pool {
			if v.Evidence != "snapshot" || qualityFirst && v.Score < pool[0].Score {
				continue
			}
			group := fillVersion{k.Season, v.shareKey}
			if groups[group] == nil {
				groups[group] = &sourceCoverage{members: map[model.EpisodeKey]int{}}
			}
			if _, ok := groups[group].members[k]; !ok {
				groups[group].members[k] = v.Score
				groups[group].score += v.Score
			}
		}
	}
	chosen := map[model.EpisodeKey]string{}
	for len(groups) > 0 {
		var best fillVersion
		count, score := 0, 0
		for group, coverage := range groups {
			n, sum := len(coverage.members), coverage.score
			if n < 2 {
				delete(groups, group)
				continue
			}
			if n > count || n == count && (sum > score || sum == score && group.group < best.group) {
				best, count, score = group, n, sum
			}
		}
		if count == 0 {
			break
		}
		members := groups[best].members
		delete(groups, best)
		// 只扣减被本轮覆盖的集，不再对每条来源重复遍历全部文件。
		for k := range members {
			chosen[k] = best.group
			for _, candidate := range pools[k] {
				if other := groups[fillVersion{k.Season, candidate.shareKey}]; other != nil {
					other.score -= other.members[k]
					delete(other.members, k)
				}
			}
		}
	}
	return chosen
}

// 同一版本每集只计一次，按文件键稳定决胜，不受频道清单返回顺序影响。
func (p *EpisodeFillPlan) rank(ordered []model.EpisodeKey, pools fillPools) {
	stats := make(map[fillVersion]fillCoverage)
	groups := make(map[fillVersion]fillPools)
	keys := make(map[fillVersion][]model.EpisodeKey)
	for _, key := range ordered {
		pool := pools[key]
		slices.SortFunc(pool, func(a, b EpisodeFillPick) int {
			if n := cmp.Compare(b.Score, a.Score); n != 0 {
				return n
			}
			return cmp.Compare(a.CandidateID, b.CandidateID)
		})
		for _, v := range pool {
			group := v.versionKey()
			if groups[group] == nil {
				groups[group] = make(fillPools)
			}
			if len(groups[group][key]) == 0 {
				keys[group] = append(keys[group], key)
			}
			groups[group][key] = append(groups[group][key], v)
		}
	}
	for group, members := range groups {
		var m fillCoverage
		for key, i := range members.assign(keys[group]) {
			v := members[key][i]
			m.count++
			m.score += v.Score
			if m.first == "" || v.CandidateID < m.first {
				m.first = v.CandidateID
			}
		}
		stats[group] = m
	}
	var preferred map[model.EpisodeKey]string
	if p.Source == fillSourceShare {
		preferred = pools.preferredShares(p.Strategy == fillQuality)
	}
	for _, key := range ordered {
		pool := pools[key]
		slices.SortStableFunc(pool, func(a, b EpisodeFillPick) int {
			if p.Strategy == fillQuality && a.Score != b.Score {
				return cmp.Compare(b.Score, a.Score)
			}
			if source := preferred[key]; source != "" && a.shareKey != b.shareKey {
				if a.shareKey == source {
					return -1
				}
				if b.shareKey == source {
					return 1
				}
			}
			x, y := stats[a.versionKey()], stats[b.versionKey()]
			if x.count != y.count {
				return cmp.Compare(y.count, x.count)
			}
			if x.score != y.score {
				return cmp.Compare(y.score, x.score)
			}
			return cmp.Compare(x.first, y.first)
		})
	}
	chosen := pools.assign(ordered)
	for _, key := range ordered {
		pool := pools[key]
		if len(pool) == 0 {
			p.Uncovered = append(p.Uncovered, key)
			continue
		}
		i, ok := chosen[key]
		v := pool[i]
		if !ok {
			p.Skipped = append(p.Skipped, EpisodeFillSkip{EpisodeKey: key, CandidateID: v.CandidateID, FileName: v.FileName, Code: "duplicate_filename", Reason: "文件名或生成的 STRM 名称与其他集冲突"})
			continue
		}
		v.Reason = fmt.Sprintf("同季版本覆盖 %d 集，优先保持一致", stats[v.versionKey()].count)
		if p.Strategy == fillQuality {
			v.Reason = "单集质量优先"
		}
		if v.shareKey != "" && preferred[key] == v.shareKey {
			v.Reason += "，优先复用同一分享"
		}
		if i > 0 {
			v.Reason += "，已避开同名文件"
		}
		p.Episodes = append(p.Episodes, v)
	}
}

func splitEpisodeFill(picks []EpisodeFillPick, dir, delivery string) []EpisodeFillPart {
	parts := []EpisodeFillPart{}
	// 为固定长度的子请求号和 JSON 外壳预留空间，按实际转义后的链接字节计数。
	const budget = (512 << 10) - 256
	size := 0
	for i, v := range picks {
		n := 0
		if delivery != fillCloud {
			raw, _ := json.Marshal(v.URL)
			n = len(raw) + 1
		}
		newPart := len(parts) == 0
		if !newPart {
			last := parts[len(parts)-1]
			switch delivery {
			case fillShare:
				newPart = last.Seasons[0] != v.Season || last.Count >= MaxED2KShareLinks || size+n > budget
			case fillDirect:
				newPart = size+n > budget
			case fillCloud:
				newPart = last.Count >= CloudDownloadBatchSize
			}
		}
		if newPart {
			parts = append(parts, EpisodeFillPart{Index: len(parts), Seasons: []int{v.Season}, OutputDir: dir})
			size = 0
		}
		size += n
		last := &parts[len(parts)-1]
		if last.Seasons[len(last.Seasons)-1] != v.Season {
			last.Seasons = append(last.Seasons, v.Season)
		}
		picks[i].BatchIndex = len(parts) - 1
		parts[len(parts)-1].Count++
	}
	return parts
}
