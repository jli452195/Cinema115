package service

import (
	"context"
	"path"

	"strm115/backend/internal/model"
)

// 预览只保留可选目录的归属和配置指纹，不持有账号凭据。
func (s *ED2KSTRMService) fillTarget(a P115Account, cfg model.ED2KSTRMSettings, dir model.ED2KSTRMTarget) model.EpisodeFillTarget {
	return model.EpisodeFillTarget{TargetID: dir.ID, AccountID: a.ID, UID: a.UID, CredentialScope: ed2kCredentialScope(a), OutputDir: dir.OutputDir,
		SettingsDigest: DirectLinkKey(s.Root, cfg.BaseURL, cfg.CacheAccountID, cfg.CacheCID, cfg.CachePath)}
}

func (s *EpisodeFillService) directTargets(ctx context.Context) map[string]model.EpisodeFillTarget {
	d := s.ED2KSTRM
	if d == nil {
		return nil
	}
	a, err := d.account()
	if err != nil {
		return nil
	}
	cfg, err := d.Store.GetED2KSTRMSettings(ctx)
	if err != nil || validateED2KCacheSettings(cfg, a) != nil {
		return nil
	}
	if _, err := ValidateBaseURL(cfg.BaseURL); err != nil {
		return nil
	}
	targets := make(map[string]model.EpisodeFillTarget)
	for _, dir := range d.Targets() {
		if _, err := ResolveOutputDirectory(d.Root, dir.OutputDir); err == nil && dir.OutputDir != "." {
			targets[dir.ID] = d.fillTarget(a, cfg, dir)
		}
	}
	return targets
}

func (s *EpisodeFillService) cloudTargets() map[string]model.EpisodeFillTarget {
	if s.CloudSettings == nil || s.CloudDownloads == nil {
		return nil
	}
	targets := make(map[string]model.EpisodeFillTarget)
	for _, dir := range s.CloudSettings.Targets() {
		cfg := CloudDownloadConfig{AccountID: dir.AccountID, TargetCID: dir.TargetCID, TargetPath: dir.TargetPath}
		a, err := s.CloudDownloads.snapshot(cfg)
		if err != nil || dir.AccountID == "" || dir.AccountID != a.ID {
			continue
		}
		targets[dir.ID] = model.EpisodeFillTarget{TargetID: dir.ID, AccountID: a.ID, UID: a.UID, CredentialScope: ed2kCredentialScope(a), StagingCID: dir.TargetCID, StagingPath: dir.TargetPath}
	}
	return targets
}

func (in EpisodeFillSelection) validateDelivery() error {
	switch in.Delivery {
	case fillShare:
		if in.ED2KSTRMTargetID == "" && in.CloudDownloadTarget == nil {
			return nil
		}
	case fillDirect:
		if in.ED2KSTRMTargetID == "" {
			return fillError("setup_not_ready", "请选择 ED2K STRM 输出目录")
		}
		if in.CloudDownloadTarget == nil {
			return nil
		}
	case fillCloud:
		v := in.CloudDownloadTarget
		if v == nil || v.ProfileID == "" || v.AccountID == "" || v.TargetCID == "" {
			return fillError("setup_not_ready", "请选择主账号的云下载目标目录")
		}
		if in.ED2KSTRMTargetID == "" {
			return nil
		}
	}
	return fillError("invalid_request", "交付方式或目标参数不正确")
}

func (s *EpisodeFillService) deliveryTarget(ctx context.Context, in EpisodeFillSelection, snapshot fillSnapshot, picks []EpisodeFillPick) (target model.EpisodeFillTarget, dir string, err error) {
	changed := fillError("config_changed", "主账号、目标目录或生成设置已变化，请重新预览")
	switch in.Delivery {
	case fillShare:
		_, settings, prepared, setup := s.shares.prepareTarget("")
		if prepared != snapshot.target {
			return target, "", changed
		}
		ready := fillReadiness(prepared, setup, settings.Generation, picks)
		if !ready.Ready {
			return target, "", fillError("setup_not_ready", ready.SetupMessage)
		}
		return prepared, ready.OutputDir, nil
	case fillDirect:
		key := in.ED2KSTRMTargetID
		target = snapshot.direct[key]
		if target.TargetID == "" {
			return target, "", fillError("setup_not_ready", "请检查主账号、ED2K STRM 服务地址和输出目录，保存后重新预览")
		}
		if s.directTargets(ctx)[key] != target {
			return target, "", changed
		}
		return target, path.Join("/strm", cleanED2KShareOutputDir(target.OutputDir)), nil
	case fillCloud:
		v := *in.CloudDownloadTarget
		target = snapshot.cloud[v.ProfileID]
		if target.TargetID == "" {
			return target, "", fillError("setup_not_ready", "请检查主账号和云下载目标目录，保存后重新预览")
		}
		if s.cloudTargets()[v.ProfileID] != target {
			return target, "", changed
		}
		if _, err := s.CloudSettings.ResolveTarget(v); err != nil {
			return target, "", fillError("setup_not_ready", "云下载目录与保存的主账号或目录编号不一致")
		}
		return target, target.StagingPath, nil
	}
	return target, "", fillError("invalid_request", "无效的交付方式")
}

func fillDeliveryName(delivery string) string {
	switch delivery {
	case fillCloud:
		return "115 云下载"
	case fillDirect:
		return "ED2K STRM"
	default:
		return "分享 STRM"
	}
}
