package service

import (
	"strings"
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	for _, tc := range []struct{ expr, after, want string }{
		{"*/10 * * * *", "2026-01-01 00:00:00", "2026-01-01 00:10:00"},
		{"0,20,40 8-16/2 * * 1-5", "2026-01-02 16:40:01", "2026-01-05 08:00:00"},
		{"59 23 31 12 *", "2026-12-31 23:59:00", "2027-12-31 23:59:00"},
		{"0 0 29 2 *", "2024-02-29 00:00:00", "2028-02-29 00:00:00"},
		{"0 0 31 2 *", "2026-01-01 00:00:00", ""},
		{"0 0 31 2 7", "2026-01-01 00:00:00", "2026-02-01 00:00:00"},
		{"0 0 * * 0", "2026-01-01 00:00:00", "2026-01-04 00:00:00"},
		{"0 0 2 * 1", "2026-01-01 00:00:00", "2026-01-02 00:00:00"},
		{"0 0 2 * 1", "2026-01-02 00:00:00", "2026-01-05 00:00:00"},
		{"0 0 */2 * 1", "2026-01-05 00:00:00", "2026-01-19 00:00:00"},
		{"1-58/14 0 * 1,3 6-7", "2026-01-04 00:43:59", "2026-01-04 00:57:00"},
	} {
		c, err := parseCron(tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		after, err := time.ParseInLocation(time.DateTime, tc.after, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := c.Next(after.UTC())
		if ok != (tc.want != "") || ok && (got.Location() != time.Local || got.Format(time.DateTime) != tc.want) {
			t.Errorf("%s after %s: got %v, want %s", tc.expr, tc.after, got, tc.want)
		}
	}
}

func TestCronValidation(t *testing.T) {
	for _, expr := range []string{"", "0 0 0", "0 0 * * * *", "60 * * * *", "0 24 * * *", "0 1 0 * *", "0 1 32 * *", "0 1 1 0 *", "0 1 1 13 *", "0 1 1 * 8", "*/0 * * * *", "5-20/-2 1 * * *", "5//2 * * * *", "0, * * * *", "2-1 * * * *", "*/+10 * * * *", "*/10 1 * JAN *", "0 0 * * -1", "1-2-3 * * * *", "5/20 * * * *"} {
		if _, err := parseCron(expr); err == nil {
			t.Errorf("误接收 %q", expr)
		}
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	for _, expr := range []string{"* * * * *", "*/5 * * * *", "0,5 * * * *", "*/11 * * * *", "0,51 7,8 * * *", "0,55 0,23 31,1 * *", "1,10 10 29 2 *"} {
		if err := validateRecycleCron(expr, now); err == nil || !strings.Contains(err.Error(), "10 分钟") {
			t.Errorf("未拒绝高频计划 %q: %v", expr, err)
		}
	}
	for _, expr := range []string{"*/10 * * * *", "0,55 0,23 * * 1", "0,55 0,12 * * *", "0,50 0,23 * * *", "0 0 29 2 *"} {
		if err := validateRecycleCron(expr, now); err != nil {
			t.Errorf("%q: %v", expr, err)
		}
	}
	if err := validateRecycleCron("0 0 31 2 *", now); err == nil {
		t.Error("应拒绝不存在的日期")
	}
}
