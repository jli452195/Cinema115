package service

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

// 原请求优先于当前分流规则。即使新内容已改成磁力链接，也不得复用原中转编号直提。
func (s *ED2KRelayService) existingCloud(ctx context.Context, key, raw string, a P115Account, cid string) (*model.ED2KRelayJob, error) {
	if s == nil || key == "" {
		return nil, nil
	}
	j, err := s.store.ED2KRelayByRequest(ctx, DirectLinkKey("ed2k-relay", key))
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, &cloudDirectSubmitError{cause: err, message: "未能核对原中转记录，请稍后重试", uncertain: true}
	}
	claim, err := parseED2KFile(raw)
	if err != nil || j.SourceModule != "cloud_download" || j.PrimaryAccountID != a.ID || j.PrimaryUID != a.UID || j.PrimaryTargetCID != cid || j.ED2KHash != claim.Hash || j.Size != claim.Size || j.Name != claim.Name {
		return nil, storage.ErrED2KRelayConflict
	}
	return &j, nil
}

// 直提与中转共用主账号资源锁。按原始资源哈希和大小核对，异名或不适合中转的声明也不能绕过。
func (s *CloudDownloadService) checkDirectRelay(ctx context.Context, a P115Account, cid, raw string, resource p115.CloudResource) error {
	if s.Relay == nil || resource.Protocol != "ed2k" {
		return nil
	}
	parts := strings.Split(strings.TrimSpace(raw), "|")
	if len(parts) < 6 {
		return p115.ErrCloudInput
	}
	size, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return p115.ErrCloudInput
	}
	pending, err := s.Relay.store.PendingRelay(ctx, a.ID, cid, ed2kResourceKey(resource.Hash, size))
	if err != nil {
		return &cloudDirectSubmitError{cause: err, message: "中转状态暂时无法核对，未提交主账号"}
	}
	if pending {
		return &cloudDirectSubmitError{cause: storage.ErrED2KRelayConflict, message: "请先核对同一目标的未决中转任务，未重复提交主账号"}
	}
	return nil
}
