package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func (s *ED2KSTRMService) advanceSTRMRelay(ctx context.Context, v *model.ED2KSTRMResource, a P115Account) error {
	if s.Relay == nil {
		return generationInputError("中转服务尚未就绪")
	}
	if v.Stage == "relay_submit" && v.RelayJobID == "" {
		base := v.CacheTargetPath
		if base == "" {
			base = "/" + ed2kSTRMCacheDirectoryName
		}
		target := path.Join(base, fmt.Sprintf("ed2k-%s-%d", v.Hash, v.Size))
		job, err := s.Relay.Submit(ctx, ED2KRelayInput{SourceModule: "ed2k_strm", ExpectedSHA1: v.SHA1, RequestKey: strmRelayKey(*v), RawURL: ed2kLink(*v), PrimaryAccountID: a.ID, PrimaryRevision: a.Revision, PrimaryTargetCID: v.CacheCID, PrimaryTargetPath: target})
		if err != nil {
			return ed2kStepFailure("提交中转", err)
		}
		v.Stage, v.RelayJobID = "relay_wait", job.ID
	}
	j, err := s.Relay.Get(ctx, v.RelayJobID)
	if err != nil {
		return ed2kStepFailure("核对原中转任务", err)
	}
	v.Message = relayProgress(j)
	switch j.Status {
	case "queued", "running":
		v.Status, v.NextRunAt = "downloading", time.Now().UTC().Add(3*time.Second)
	case "completed":
		if !verifiedRelayDelivery(j, "ed2k_strm", v.Hash, v.Size, a.ID, a.UID, v.CacheCID) || j.Name != v.Name {
			v.Status = "blocked"
			return generationInputError("中转交付与原缓存资源不一致")
		}
		return s.ready(ctx, v, a, p115.DrivePlaybackFile{ID: j.DeliveredFileID, CID: v.CacheCID, PickCode: j.DeliveredPickCode, SHA1: j.DeliveredSHA1, Size: v.Size, Name: j.DeliveredName})
	default:
		v.Status, v.NextRunAt = "failed", time.Time{}
	}
	return s.save(ctx, *v)
}

func strmRelayKey(v model.ED2KSTRMResource) string {
	return fmt.Sprintf("ed2k-strm:%s:%d:%d", ed2kResourceKey(v.Hash, v.Size), v.AccountRevision, v.RelayAttempt)
}

// 更新凭据前先按旧版本找回可能已经落盘的任务，避免更换幂等键后重复写入。
func (s *ED2KSTRMService) reconcileRelayIntent(ctx context.Context, v *model.ED2KSTRMResource) error {
	if v.Stage != "relay_submit" || v.RelayJobID != "" {
		return nil
	}
	if s.Relay == nil {
		return generationInputError("中转服务尚未就绪")
	}
	j, err := s.Relay.store.ED2KRelayByRequest(ctx, DirectLinkKey("ed2k-relay", strmRelayKey(*v)))
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if j.PrimaryAccountID != v.AccountID || j.PrimaryUID != v.UID || j.PrimaryTargetCID != v.CacheCID || j.ED2KHash != v.Hash || j.Size != v.Size || j.SourceModule != "ed2k_strm" {
		return generationInputError("中转任务归属不符")
	}
	v.Stage, v.RelayJobID = "relay_wait", j.ID
	return nil
}
