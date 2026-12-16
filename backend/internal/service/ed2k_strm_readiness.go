package service

import (
	"context"
	"errors"
	"fmt"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

// CheckImportReady 仅检查本地服务配置与主账号，不读取网盘或建立离线、输出任务。
func (s *ED2KSTRMService) CheckImportReady(ctx context.Context) error {
	_, err := s.botImportTarget(ctx, model.ED2KSTRMTarget{})
	return err
}

// Bot 只保存主账号和缓存配置的摘要，避免锁定期间换号后沿用原选择。
func (s *ED2KSTRMService) BotImportScope(ctx context.Context) (string, error) {
	target, err := s.botImportTarget(ctx, model.ED2KSTRMTarget{})
	if err != nil {
		return "", err
	}
	return botImportScope(target), nil
}

func botImportScope(t model.EpisodeFillTarget) string {
	return DirectLinkKey(t.AccountID, t.CredentialScope, t.SettingsDigest)
}

func (s *ED2KSTRMService) botImportTarget(ctx context.Context, dir model.ED2KSTRMTarget) (model.EpisodeFillTarget, error) {
	var empty model.EpisodeFillTarget
	if s.Store == nil || s.Accounts == nil {
		return empty, generationInputError("ED2K STRM 模块尚未就绪")
	}
	settings, err := s.Store.GetED2KSTRMSettings(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		return empty, generationInputError("请先保存 ED2K STRM 服务地址")
	}
	if err != nil {
		return empty, fmt.Errorf("检查 ED2K STRM 服务配置: %w", err)
	}
	if _, err := ValidateBaseURL(settings.BaseURL); err != nil {
		return empty, generationInputError("请先保存有效的 ED2K STRM 服务地址")
	}
	a, err := s.account()
	if err != nil {
		return empty, err
	}
	if err := validateED2KCacheSettings(settings, a); err != nil {
		return empty, err
	}
	return s.fillTarget(a, settings, dir), nil
}

// 延迟执行时再核对一次，并由导入入口在写入前复核同一快照。
func (s *ED2KSTRMService) ImportToBoundTarget(ctx context.Context, dir model.ED2KSTRMTarget, links []string, requestID, scope string) (model.ED2KSTRMImportResult, error) {
	target, err := s.botImportTarget(ctx, dir)
	if err != nil {
		return model.ED2KSTRMImportResult{}, err
	}
	if botImportScope(target) != scope {
		return model.ED2KSTRMImportResult{}, generationInputError("主账号或 ED2K 缓存配置已变化，请重新选择")
	}
	return s.importTo(ctx, dir.ID, &dir, links, requestID, &target)
}
