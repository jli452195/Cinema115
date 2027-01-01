package service

import (
	"context"
	"errors"
	"slices"

	"strm115/backend/internal/client/p115"
)

// 小批平铺，大批用季目录作为公开根条目，工作目录本身永远不公开。
func (w *fillPublisher) directories() []fillWorkDir {
	if w.state.Publish.Flat {
		return []fillWorkDir{w.state.Root}
	}
	return w.state.Seasons
}

func (w *fillPublisher) members(dir fillWorkDir) []int {
	// 来源核验结束后成员顺序固定，接收、发布、回收共用同一个按季索引。
	if w.membersBySeason == nil {
		w.membersBySeason = make(map[int][]int)
		for i, m := range w.state.Members {
			season := 0
			if !w.state.Publish.Flat {
				season = w.items[m.Index].Season
			}
			w.membersBySeason[season] = append(w.membersBySeason[season], i)
		}
	}
	return w.membersBySeason[dir.Season]
}

func (w *fillPublisher) create(ctx context.Context, dir *fillWorkDir, parent string) error {
	if dir.Verified {
		return nil
	}
	if dir.CID == "" {
		err := w.mutate(ctx, "创建"+dir.Name, func() error {
			id, err := w.f.client.CreateDirectory(ctx, parent, dir.Name, w.a.Cookie)
			if err != nil {
				return err
			}
			if id == "0" || !organizeID(id) || id == parent {
				return errFillWorkspace
			}
			for _, d := range w.state.Seasons {
				if d.CID == id {
					return errFillWorkspace
				}
			}
			dir.CID = id
			return nil
		})
		if err != nil {
			return err
		}
	}
	meta, files, err := w.f.client.ReadDirectoryFiles(ctx, dir.CID, w.a.Cookie)
	if err != nil {
		return err
	}
	if verifyED2KShareDirectory(meta, dir.CID, parent, dir.Name) != nil || len(files) != 0 {
		return errFillWorkspace
	}
	dir.Verified = true
	if err := w.save(ctx); err != nil {
		return err
	}
	if parent == "0" {
		w.s.fillLog(w.r.Job.ID, "INFO", "已在主账号根目录创建并核验空的补集临时目录")
	}
	return nil
}

func (w *fillPublisher) receive(ctx context.Context) error {
	p := &w.state
	// 源核验时已将同一链接的成员排在一起。接收分组不能跨分享或季目录。
	group := 0
	dirs := w.directories()
	for i := range dirs {
		dir := dirs[i]
		indexes := w.members(dir)
		for len(indexes) > 0 {
			info := w.links[p.Members[indexes[0]].Index]
			var ids []string
			for len(indexes) > 0 && len(ids) < 100 {
				m := p.Members[indexes[0]]
				if w.links[m.Index].URL != info.URL {
					break
				}
				ids = append(ids, m.Source.ID)
				indexes = indexes[1:]
			}
			group++
			if group <= p.Received {
				continue
			}
			if err := checkReceiveCooldown(w.f.client, w.a.Cookie); err != nil {
				return err
			}
			if err := w.create(ctx, &p.Root, "0"); err != nil {
				return err
			}
			if !p.Publish.Flat {
				if err := w.create(ctx, &dirs[i], p.Root.CID); err != nil {
					return err
				}
				dir = dirs[i]
			} else {
				dir = p.Root
			}
			err := w.mutate(ctx, "精准接收", func() error {
				if err := w.f.client.ReceiveShare(ctx, info, ids, dir.CID, w.a.Cookie); err != nil {
					if errors.Is(err, p115.ErrShareExpired) {
						w.f.cache.put(fillCacheKey(w.a, info), generationSnapshotPageKey{}, nil, err)
					}
					return err
				}
				p.Received++
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// 不相信接收顺序。通过名称、SHA1、大小将源文件和落盘/新分享文件一一对应。
func (w *fillPublisher) matchFiles(dir fillWorkDir, files []p115.ShareFile) ([]int, []p115.ShareFile, error) {
	indexes := w.members(dir)
	if len(files) > len(indexes) {
		return nil, nil, errFillWorkspace
	}
	expected := make([]ED2KSharePublishMember, 0, len(indexes))
	want := map[ed2kShareFileIdentity]bool{}
	for _, i := range indexes {
		file := w.state.Members[i].Source
		expected = append(expected, ED2KSharePublishMember{File: file})
		want[ed2kShareIdentity(file)] = true
	}
	for _, file := range files {
		if file.Directory || !want[ed2kShareIdentity(file)] {
			return nil, nil, errFillWorkspace
		}
		delete(want, ed2kShareIdentity(file))
	}
	if len(want) > 0 {
		return nil, nil, p115.ErrShareSnapshotPending
	}
	ordered, err := matchFlatED2KShareFiles(files, expected)
	return indexes, ordered, err
}

func (w *fillPublisher) verifyWorkspace(ctx context.Context, cleanup bool) ([]string, error) {
	p := &w.state
	var ids []string
	seen := map[string]bool{p.Root.CID: true}
	if !p.Publish.Flat {
		root, entries, err := w.f.client.ReadDirectoryFiles(ctx, p.Root.CID, w.a.Cookie)
		if err != nil {
			return nil, err
		}
		if verifyED2KShareDirectory(root, p.Root.CID, "0", p.Root.Name) != nil || len(entries) != len(p.Seasons) {
			return nil, errFillWorkspace
		}
		names := map[string]string{}
		for _, dir := range p.Seasons {
			names[dir.CID] = dir.Name
			ids = append(ids, dir.CID)
		}
		for _, file := range entries {
			if !file.Directory || seen[file.ID] || names[file.ID] == "" || names[file.ID] != file.Name {
				return nil, errFillWorkspace
			}
			seen[file.ID] = true
		}
	}
	for _, dir := range w.directories() {
		parent := p.Root.CID
		if p.Publish.Flat {
			parent = "0"
		}
		meta, files, err := w.f.client.ReadDirectoryFiles(ctx, dir.CID, w.a.Cookie)
		if err != nil {
			return nil, err
		}
		if verifyED2KShareDirectory(meta, dir.CID, parent, dir.Name) != nil {
			return nil, errFillWorkspace
		}
		indexes, ordered, err := w.matchFiles(dir, files)
		if err != nil {
			if cleanup {
				return nil, errFillWorkspace
			}
			return nil, err
		}
		for i, file := range ordered {
			m := &p.Members[indexes[i]]
			if seen[file.ID] || cleanup && file.ID != m.DriveID {
				return nil, errFillWorkspace
			}
			seen[file.ID] = true
			if !cleanup {
				m.DriveID = file.ID
			}
			if p.Publish.Flat {
				ids = append(ids, file.ID)
			}
		}
	}
	if len(ids) == 0 || len(ids) > 1000 {
		return nil, errFillWorkspace
	}
	return ids, nil
}

func (w *fillPublisher) publishedPageSet(ctx context.Context, share *p115.ShareInfo, cid string, count int) ([]p115.ShareFile, error) {
	files := make([]p115.ShareFile, 0, count)
	seen := map[string]bool{}
	for len(files) < count {
		page, err := w.f.client.List(ctx, share, cid, len(files), w.a.Cookie)
		if err != nil {
			return nil, err
		}
		if page == nil || page.Count < count || len(page.Files) == 0 {
			return nil, p115.ErrShareSnapshotPending
		}
		if page.UnderReview {
			return nil, p115.ErrShareUnderReview
		}
		if page.Count != count || page.Offset != len(files) || len(page.Files) > count-len(files) || page.OwnerID != "" && page.OwnerID != p115.CookieUserID(w.a.Cookie) {
			return nil, errFillWorkspace
		}
		if cid == "0" && page.Offset == 0 && page.OwnerID == "" {
			return nil, errFillWorkspace
		}
		for _, file := range page.Files {
			if file.ID == "0" || !organizeID(file.ID) || seen[file.ID] {
				return nil, errFillWorkspace
			}
			seen[file.ID] = true
			files = append(files, file)
		}
	}
	return files, nil
}

func (w *fillPublisher) readPublished(ctx context.Context, share *p115.ShareInfo) ([]p115.ShareFile, error) {
	p := &w.state
	dirs := slices.Clone(w.directories())
	if p.Publish.Flat {
		dirs[0].CID = "0"
	} else {
		entries, err := w.publishedPageSet(ctx, share, "0", len(dirs))
		if err != nil {
			return nil, err
		}
		byName := map[string]string{}
		for _, entry := range entries {
			if !entry.Directory || byName[entry.Name] != "" {
				return nil, errFillWorkspace
			}
			byName[entry.Name] = entry.ID
		}
		for i := range dirs {
			dirs[i].CID = byName[dirs[i].Name]
			if dirs[i].CID == "" {
				return nil, errFillWorkspace
			}
		}
	}
	out := make([]p115.ShareFile, len(p.Members))
	seen := map[string]bool{}
	for _, dir := range dirs {
		files, err := w.publishedPageSet(ctx, share, dir.CID, len(w.members(dir)))
		if err != nil {
			return nil, err
		}
		indexes, ordered, err := w.matchFiles(dir, files)
		if err != nil {
			return nil, err
		}
		for i, file := range ordered {
			if seen[file.ID] {
				return nil, errFillWorkspace
			}
			seen[file.ID] = true
			out[indexes[i]] = file
		}
	}
	return out, nil
}
