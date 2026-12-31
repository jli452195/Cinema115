package service

import (
	"context"
	"fmt"
	"strings"

	"strm115/backend/internal/client/p115"
)

// 根条目范围仅在服务内部传递，审核重试单独持久化这组新分享 ID。
type generationRootIDsKey struct{}

type shareTreeEntry struct {
	path, sha string
	dir       bool
}
type shareTrees map[string][]shareTreeEntry

// 两边都提供大小或摘要时不得冲突。目录按相对路径核对子文件，不依赖分页顺序。
func sharedRootMatch(a, b p115.ShareFile, left, right []shareTreeEntry) (compatible, exact bool) {
	if strings.TrimSpace(a.Name) != strings.TrimSpace(b.Name) || a.Directory != b.Directory || len(left) != len(right) {
		return false, false
	}
	if !a.Directory {
		if a.Size > 0 && b.Size > 0 && a.Size != b.Size {
			return false, false
		}
		if a.SHA1 == "" || b.SHA1 == "" {
			return true, false
		}
		return strings.EqualFold(a.SHA1, b.SHA1), true
	}
	complete := true
	for i, child := range left {
		other := right[i]
		if child.path != other.path {
			return false, false
		}
		if child.dir {
			continue
		}
		if child.sha == "" || other.sha == "" {
			complete = false
			continue
		}
		if !strings.EqualFold(child.sha, other.sha) {
			return false, false
		}
		exact = true
	}
	return true, exact && complete
}

// 先跨来源分配有摘要证据的条目，再匹配剩余唯一候选。全部对应后才能开始写 STRM。
func matchSharedRoots(ctx context.Context, items []preparedShare, snapshot generationSnapshot) error {
	trees := make(shareTrees)
	_, _, _, err := scanShareTree(ctx, "0", "正在复用已读取的分享目录", func(_ context.Context, id string, offset int) (*p115.SharePage, error) {
		page := snapshot.Pages[generationSnapshotPageKey{CID: id, Offset: offset}]
		if page == nil {
			return nil, fmt.Errorf("已确认快照缺少目录页 %s/%d", id, offset)
		}
		return page, nil
	}, trees)
	if err != nil {
		return err
	}
	used := make(map[string]bool, len(snapshot.Roots))
	for _, exact := range []bool{true, false} {
		for i := range items {
			item := &items[i]
			if exact {
				item.ids = make([]string, len(item.roots))
			}
			for j, root := range item.roots {
				if item.ids[j] != "" {
					continue
				}
				for _, candidate := range snapshot.Roots {
					if used[candidate.ID] {
						continue
					}
					ok, hashed := sharedRootMatch(root, candidate, item.trees[root.ID], trees[candidate.ID])
					if !ok || hashed != exact {
						continue
					}
					if item.ids[j] != "" {
						return fmt.Errorf("新分享存在多个匹配条目，无法确定来源：%s", root.Name)
					}
					item.ids[j] = candidate.ID
					// 同名同摘要文件内容一致，按快照顺序逐个分配。
					if exact && !root.Directory {
						break
					}
				}
				if id := item.ids[j]; id != "" {
					used[id] = true
				} else if !exact {
					return fmt.Errorf("新分享无法对应原始条目：%s", root.Name)
				}
			}
		}
	}
	return nil
}
