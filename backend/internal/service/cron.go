package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 每个字段用数值对应的位表示，周日统一折算为 0。
type cronSchedule struct {
	minute, hour, day, month, weekday uint64
	dayUnion                          bool
}

func parseCron(expr string) (cronSchedule, error) {
	var c cronSchedule
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return c, errors.New("Cron 必须包含分、时、日、月、周五段")
	}
	for i, f := range []struct {
		name   string
		lo, hi int
		mask   *uint64
	}{
		{"分", 0, 59, &c.minute}, {"时", 0, 23, &c.hour}, {"日", 1, 31, &c.day}, {"月", 1, 12, &c.month}, {"周", 0, 7, &c.weekday},
	} {
		for _, item := range strings.Split(fields[i], ",") {
			if !addCronRange(f.mask, item, f.lo, f.hi) {
				return c, fmt.Errorf("Cron 的%s字段无效，范围为 %d 至 %d，步长必须为正整数", f.name, f.lo, f.hi)
			}
		}
	}
	if c.weekday&(1<<7) != 0 {
		c.weekday |= 1
	}
	// Vixie Cron 将以星号开头的步长字段也视为通配字段。
	c.dayUnion = !strings.HasPrefix(fields[2], "*") && !strings.HasPrefix(fields[4], "*")
	return c, nil
}

func cronNumber(s string) (int, bool) {
	n, err := strconv.ParseUint(s, 10, 31)
	return int(n), err == nil
}

func addCronRange(mask *uint64, item string, lo, hi int) bool {
	base, stepText, stepped := strings.Cut(item, "/")
	step := 1
	if stepped {
		n, ok := cronNumber(stepText)
		if !ok || n == 0 {
			return false
		}
		step = n
	}
	start, end := lo, hi
	if base != "*" {
		a, b, ranged := strings.Cut(base, "-")
		n, ok := cronNumber(a)
		if !ok || n < lo || n > hi || stepped && !ranged {
			return false
		}
		start, end = n, n
		if ranged {
			end, ok = cronNumber(b)
			if !ok || end < start || end > hi {
				return false
			}
		}
	}
	for n := start; ; n += step {
		*mask |= 1 << n
		if step > end-n {
			break
		}
	}
	return true
}

func (c cronSchedule) matchesDate(t time.Time) bool {
	if c.month&(1<<t.Month()) == 0 {
		return false
	}
	dom, dow := c.day&(1<<t.Day()) != 0, c.weekday&(1<<t.Weekday()) != 0
	if c.dayUnion {
		return dom || dow
	}
	return dom && dow
}

func (c cronSchedule) matches(t time.Time) bool {
	return c.hour&(1<<t.Hour()) != 0 && c.minute&(1<<t.Minute()) != 0 && c.matchesDate(t)
}

func (c cronSchedule) Next(after time.Time) (time.Time, bool) {
	after = after.In(time.Local)
	limit := after.AddDate(5, 0, 0)
	for t := after.Truncate(time.Minute).Add(time.Minute); !t.After(limit); {
		skip := 1
		switch {
		case !c.matchesDate(t):
			skip = (24-t.Hour())*60 - t.Minute()
		case c.hour&(1<<t.Hour()) == 0:
			skip = 60 - t.Minute()
		case c.minute&(1<<t.Minute()) != 0:
			return t, true
		}
		next := t.Add(time.Duration(skip) * time.Minute)
		// 跨越时区切换点时重新检查本地日期和小时，避免跳过回拨后的触发点。
		if _, end := t.ZoneBounds(); !end.IsZero() && end.After(t) && end.Before(next) {
			next = end
		}
		t = next
	}
	return time.Time{}, false
}

func validateRecycleCron(expr string, now time.Time) error {
	c, err := parseCron(expr)
	if err != nil {
		return err
	}
	if _, ok := c.Next(now); !ok {
		return errors.New("Cron 在未来五年内没有有效触发时间")
	}
	tooOften := errors.New("Cron 相邻两次清空回收站的间隔不能小于 10 分钟")
	// 每个匹配日的时分组合相同，逐个比较可覆盖稀疏计划和跨小时边界。
	first, last := -1, -1
	for m := 0; m < 1440; m++ {
		if c.hour&(1<<(m/60)) == 0 || c.minute&(1<<(m%60)) == 0 {
			continue
		}
		if first < 0 {
			first = m
		} else if m-last < 10 {
			return tooOften
		}
		last = m
	}
	if first+1440-last < 10 {
		// 跨午夜只在两个连续日期都匹配时构成冲突，公历每 400 年重复一次。
		prev := false
		for day := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() <= 2400; day = day.AddDate(0, 0, 1) {
			match := c.matchesDate(day)
			if match && prev {
				return tooOften
			}
			prev = match
		}
	}
	// 夏令时跳变可压缩实际间隔，单独核对切换点前后九分钟。
	now = now.In(time.Local)
	for t, limit := now, now.AddDate(5, 0, 0); t.Before(limit); {
		_, end := t.ZoneBounds()
		if end.IsZero() || !end.After(t) || end.After(limit) {
			break
		}
		var previous time.Time
		for m := -9; m <= 9; m++ {
			at := end.Add(time.Duration(m) * time.Minute)
			if c.matches(at) {
				if !previous.IsZero() && at.Sub(previous) < 10*time.Minute {
					return tooOften
				}
				previous = at
			}
		}
		t = end
	}
	return nil
}
