package service

import (
	"context"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type OfflineQuotaReader interface {
	OfflineQuota(context.Context, string) (p115.CloudOfflineQuota, error)
}

func preserveOfflineQuota(summary *model.P115Summary, current model.P115Summary) {
	if !summary.OfflineQuotaKnown && current.OfflineQuotaKnown {
		copyOfflineQuota(summary, current)
	}
}

func copyOfflineQuota(dst *model.P115Summary, src model.P115Summary) {
	dst.OfflineQuotaKnown = src.OfflineQuotaKnown
	dst.OfflineQuotaSurplus = src.OfflineQuotaSurplus
	dst.OfflineQuotaTotal = src.OfflineQuotaTotal
	dst.OfflineQuotaCheckedAt = src.OfflineQuotaCheckedAt
}

func quotaAdmin(a P115Account) bool {
	return a.Ownership != "member" && a.OwnerUserID == "" && !IsMemberAccount(a.ID) && a.Cookie != ""
}

func (s *P115Accounts) SaveSummary(snapshot P115Account, summary model.P115Summary) error {
	return s.updateSummary(snapshot, true, func(current *model.P115Summary) bool {
		calibrated := summary.OfflineQuotaKnown
		preserveOfflineQuota(&summary, *current)
		*current = summary
		return calibrated
	})
}

// 展示资料须匹配原凭据版本。离线记账允许同一身份改名或续登，清凭据和换号后拒绝旧回执。
func (s *P115Accounts) updateSummary(snapshot P115Account, checkRevision bool, update func(*model.P115Summary) bool) error {
	if !quotaAdmin(snapshot) || !checkRevision && snapshot.UID == "" {
		return ErrAccountInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, current := range s.value.Accounts {
		if current.ID != snapshot.ID {
			continue
		}
		if current.UID != snapshot.UID || current.RelayEpoch != snapshot.RelayEpoch ||
			checkRevision && (current.Revision != snapshot.Revision || current.Cookie != snapshot.Cookie) {
			return ErrAccountChanged
		}
		if !quotaAdmin(current) {
			return ErrAccountInput
		}
		summary := current.Summary
		syncQuota := update(&summary) && current.UID != ""
		changed := current.Summary != summary
		if !changed && !syncQuota {
			return nil
		}
		value := s.copy()
		value.Accounts[i].Summary = summary
		// 配额属于真实 UID，同一事务仅同步已登录管理员配置的四个配额字段。
		if syncQuota {
			for j, other := range value.Accounts {
				if j != i && other.UID == current.UID && quotaAdmin(other) {
					copyOfflineQuota(&value.Accounts[j].Summary, summary)
					changed = changed || value.Accounts[j].Summary != other.Summary
				}
			}
		}
		if !changed {
			return nil
		}
		return s.commit(value)
	}
	return ErrAccountMissing
}

func (s *P115Accounts) SaveOfflineQuota(snapshot P115Account, value p115.CloudOfflineQuota, checkedAt int64) error {
	return s.updateSummary(snapshot, false, func(summary *model.P115Summary) bool {
		if value.Known {
			summary.OfflineQuotaKnown = true
			summary.OfflineQuotaSurplus = max(0, value.Surplus)
			summary.OfflineQuotaTotal = max(0, value.Total)
			summary.OfflineQuotaCheckedAt = checkedAt
		}
		return value.Known
	})
}

func (s *P115Accounts) ConsumeOfflineQuota(snapshot P115Account, count int64) error {
	if count <= 0 {
		return nil
	}
	return s.updateSummary(snapshot, false, func(summary *model.P115Summary) bool {
		// 后登录的配置可能错过上次校准，在同一写锁内从已登录的同 UID 管理员配置取最新余额。
		if !summary.OfflineQuotaKnown {
			for _, other := range s.value.Accounts {
				if other.UID != snapshot.UID || !quotaAdmin(other) || !other.Summary.OfflineQuotaKnown {
					continue
				}
				if !summary.OfflineQuotaKnown || other.Summary.OfflineQuotaCheckedAt > summary.OfflineQuotaCheckedAt {
					copyOfflineQuota(summary, other.Summary)
				}
			}
		}
		if !summary.OfflineQuotaKnown {
			return false
		}
		summary.OfflineQuotaSurplus = max(0, summary.OfflineQuotaSurplus-count)
		return true
	})
}

func (s *P115Accounts) MarkOfflineQuotaExhausted(snapshot P115Account, checkedAt int64) error {
	return s.updateSummary(snapshot, false, func(summary *model.P115Summary) bool {
		summary.OfflineQuotaKnown = true
		summary.OfflineQuotaSurplus = 0
		summary.OfflineQuotaCheckedAt = checkedAt
		return true
	})
}

// 只按提交回执记账，落盘失败不得使已受理的请求被重投。
func (s *P115Accounts) recordPrimarySubmission(a P115Account, accepted int64, err error) {
	if s == nil || !a.Primary {
		return
	}
	if p115.CloudSubmissionCause(err) == p115.ErrCloudQuotaExhausted {
		_ = s.MarkOfflineQuotaExhausted(a, time.Now().UnixMilli())
	} else if err == nil {
		_ = s.ConsumeOfflineQuota(a, accepted)
	}
}
