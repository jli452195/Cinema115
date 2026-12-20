package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/model"
)

type manualPoolReader struct {
	summaryCalls, quotaCalls int
	read                     func(context.Context, string, string) (model.P115Summary, bool, error)
}

func (r *manualPoolReader) QuerySummary(ctx context.Context, id, cookie string) (model.P115Summary, bool, error) {
	r.summaryCalls++
	return r.read(ctx, id, cookie)
}

func (r *manualPoolReader) OfflineQuota(context.Context, string) (p115.CloudOfflineQuota, error) {
	r.quotaCalls++
	return p115.CloudOfflineQuota{Known: true, Surplus: 0, Total: 10}, nil
}

func TestPoolManualSummary(t *testing.T) {
	for _, tc := range []string{"ready", "without-quota", "error", "invalid", "changed", "background", "unhealthy"} {
		t.Run(tc, func(t *testing.T) {
			ctx := context.Background()
			s, remote, _ := memberFixture(t)
			id, err := s.accounts.Add("共享")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.accounts.Update(id, 1, "共享", &remote.cookie); err != nil {
				t.Fatal(err)
			}
			if err = s.accounts.UpdatePlaybackDirectory(id, 2, "123"); err != nil {
				t.Fatal(err)
			}
			a, err := s.accounts.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			old := model.P115Summary{VIP: "normal", SpaceKnown: true, RemainingBytes: 10}
			if err = s.accounts.SaveSummary(a, old); err != nil {
				t.Fatal(err)
			}
			fresh := model.P115Summary{VIP: "vip", SpaceKnown: true, RemainingBytes: 42, TotalBytes: 100, CheckedAt: "2026-12-01T12:00:00Z"}
			reader := &manualPoolReader{}
			reader.read = func(ctx context.Context, accountID, cookie string) (model.P115Summary, bool, error) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 4*time.Second || ctx.Err() != nil {
					t.Fatal("资料查询缺少独立短超时")
				}
				if accountID != a.ID || cookie != a.Cookie {
					t.Fatal("资料查询未使用探针的原账号快照")
				}
				switch tc {
				case "error":
					return fresh, true, errors.New("资料查询失败")
				case "invalid":
					return fresh, false, nil
				case "changed":
					// 保持凭据不变，只推进配置版本，验证迟到结果被拒绝。
					if err := s.accounts.Update(id, a.Revision, "新名称", nil); err != nil {
						t.Fatal(err)
					}
				}
				return fresh, true, nil
			}
			s.PoolSummaryClient = reader
			if tc != "without-quota" {
				s.RelayQuotaClient = reader
			}
			remote.valid = tc != "unhealthy"
			if tc == "background" {
				s.refreshPoolHealth(ctx)
			} else if err := s.CheckPoolAccount(ctx, id); err != nil {
				t.Fatal(err)
			}
			view := s.AccountOptions()[0]
			wantState, wantRevision, wantSummary := "ready", a.Revision, old
			switch tc {
			case "ready", "without-quota":
				wantSummary = fresh
			case "changed":
				wantState = "unknown"
				wantRevision++
			case "unhealthy":
				wantState = "invalid_credentials"
			}
			if tc != "without-quota" && tc != "unhealthy" && tc != "background" {
				wantSummary.OfflineQuotaKnown = true
				wantSummary.OfflineQuotaTotal = 10
				wantSummary.OfflineQuotaCheckedAt = view.ED2KRelayQuota.CheckedAt
			}
			if view.ID != id || view.Pool.State != wantState || view.Revision != wantRevision || view.Summary != wantSummary {
				t.Fatalf("状态、版本或资料不匹配 %s %d %+v", view.Pool.State, view.Revision, view.Summary)
			}
			wantCalls := 1
			if tc == "unhealthy" || tc == "background" {
				wantCalls = 0
			}
			if reader.summaryCalls != wantCalls {
				t.Fatalf("资料调用次数 %d", reader.summaryCalls)
			}
			if tc == "without-quota" {
				wantCalls = 0
			}
			q := view.ED2KRelayQuota
			if reader.quotaCalls != wantCalls || q.Known != (wantCalls == 1) || q.Known && (q.Surplus != 0 || q.Total != 10 || q.CheckedAt == 0) {
				t.Fatalf("配额调用次数 %d，结果 %+v", reader.quotaCalls, q)
			}
		})
	}
}
