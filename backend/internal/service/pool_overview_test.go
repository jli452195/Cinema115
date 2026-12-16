package service

import (
	"context"

	"testing"
	"time"

	"strm115/backend/internal/model"
)

func TestTelegramPoolOverviewOnlySharedAccountsAndUniqueSlots(t *testing.T) {
	p, _ := poolTest(t)
	now := time.Now()
	p.now = func() time.Time { return now }
	p.doc.Settings.NotificationBotID = "bot"
	p.doc.Leases["k"] = model.PlaybackPoolLease{UID: "1", Key: "k", Issued: true, ExpiresAt: now.Add(time.Minute).UnixMilli()}
	p.doc.Health["a"] = model.PlaybackPoolHealth{State: "ready", Revision: 1}
	p.doc.Health["b"] = model.PlaybackPoolHealth{State: "throttled", UID: "2", Revision: 1, Until: now.Add(time.Minute).UnixMilli()}
	accounts := []P115Account{poolTestAccount("a", "1"), poolTestAccount("copy", "1"), poolTestAccount("b", "2"), {Primary: true, Name: "主账号"}, {ID: "member_1", Name: "个人"}, {Ownership: "member", Name: "个人"}, {OwnerUserID: "u", Name: "个人"}}
	s := &MemberPlaybackService{Pool: p, accounts: &P115Accounts{value: accountDocument{Accounts: accounts}}}
	if _, err := s.PoolOverview(context.Background(), "other"); err == nil {
		t.Fatal("未授权 Bot 读取池状态")
	}
	v, err := s.PoolOverview(context.Background(), "bot")
	if err != nil || v.Total != 3 || v.Healthy != 1 || v.Unavailable != 1 || v.Cooling != 1 || v.Occupied != 1 || v.Capacity != 6 || len(v.Accounts) != 3 || v.Accounts[2].Remaining != time.Minute {
		t.Fatal(v, err)
	}
	for _, a := range v.Accounts {
		if a.Name != "" {
			t.Fatal("混入非池账号")
		}
	}
}
