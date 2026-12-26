export const cronPresets = [
  { label: '每30分钟', cron: '*/30 * * * *' },
  { label: '每2小时', cron: '0 */2 * * *' },
  { label: '每天 03:30', cron: '30 3 * * *' },
  { label: '每周一 04:00', cron: '0 4 * * 1' },
] as const

function parseField(field: string, min: number, max: number) {
  const values = new Set<number>()
  for (const part of field.split(',')) {
    const match = /^(\*|\d+)(?:-(\d+))?(?:\/(\d+))?$/.exec(part)
    if (!match) return
    // 步长只能跟在通配符或范围后面。
    if (match[1] === '*' ? match[2] : match[3] && !match[2]) return
    const start = match[1] === '*' ? min : Number(match[1])
    const end = match[2] ? Number(match[2]) : match[1] === '*' ? max : start
    const step = Number(match[3] ?? 1)
    if (start < min || end > max || start > end || step > 0x7fffffff || step < 1) return
    for (let value = start; value <= end; value += step) values.add(value)
  }
  return [...values].sort((a, b) => a - b)
}

function parseCron(expr: string) {
  const fields = expr.trim().split(/\s+/)
  if (fields.length !== 5) return
  const minutes = parseField(fields[0], 0, 59)
  const hours = parseField(fields[1], 0, 23)
  const days = parseField(fields[2], 1, 31)
  const months = parseField(fields[3], 1, 12)
  const weekdays = parseField(fields[4], 0, 7)?.map(day => day % 7)
  if (!minutes || !hours || !days || !months || !weekdays) return

  // 日和周都指定时匹配任意一项，否则按通配字段与另一项的交集匹配。
  const either = !fields[2].startsWith('*') && !fields[4].startsWith('*')
  const matchesDate = (month: number, day: number, weekday: number) => {
    if (!months.includes(month)) return false
    const byDay = days.includes(day), byWeek = weekdays.includes(weekday)
    return either ? byDay || byWeek : byDay && byWeek
  }
  return { minutes, hours, matchesDate }
}

type Schedule = NonNullable<ReturnType<typeof parseCron>>

function hasConsecutiveDays({ matchesDate }: Schedule) {
  // 这 28 年涵盖平年、闰年的所有起始星期，包含跨年相邻日期。
  let previous = false
  const date = new Date(Date.UTC(2000, 0, 1))
  for (; date.getTime() <= Date.UTC(2028, 0, 1); date.setUTCDate(date.getUTCDate() + 1)) {
    const current = matchesDate(date.getUTCMonth() + 1, date.getUTCDate(), date.getUTCDay())
    if (current && previous) return true
    previous = current
  }
  return false
}

function tooFrequent(schedule: Schedule) {
  const { minutes, hours } = schedule
  if (minutes.some((minute, i) => i > 0 && minute - minutes[i - 1] < 10)) return true
  if (60 + minutes[0] - minutes[minutes.length - 1] >= 10) return false
  if (hours.some((hour, i) => i > 0 && hour === hours[i - 1] + 1)) return true
  return hours.includes(0) && hours.includes(23) && hasConsecutiveDays(schedule)
}

function tooCloseAtClockChange({ matchesDate, minutes, hours }: Schedule, after: Date, limit: Date) {
  // 常规日期已按时分组合校验。仅在时区偏移发生变化的日期按实际分钟核对。
  const date = new Date(after)
  date.setSeconds(0, 0)
  let offset = date.getTimezoneOffset()
  while (date < limit) {
    const start = date.getTime()
    date.setTime(start + 86400000)
    if (offset === date.getTimezoneOffset()) continue
    offset = date.getTimezoneOffset()
    let previous = -Infinity
    for (let time = start - 9 * 60000; time < date.getTime() + 9 * 60000; time += 60000) {
      const local = new Date(time)
      if (!minutes.includes(local.getMinutes()) || !hours.includes(local.getHours())) continue
      if (!matchesDate(local.getMonth() + 1, local.getDate(), local.getDay())) continue
      if (time - previous < 10 * 60000) return true
      previous = time
    }
  }
  return false
}

function nextRun({ matchesDate, minutes, hours }: Schedule, after: Date, endYear: number) {
  const start = new Date(after)
  start.setHours(0, 0, 0, 0)
  while (start.getFullYear() <= endYear) {
    const next = new Date(start)
    next.setDate(next.getDate() + 1)
    next.setHours(0, 0, 0, 0)
    if (matchesDate(start.getMonth() + 1, start.getDate(), start.getDay())) {
      // 只在匹配日按实际时间前进，跳过夏令时缺失的分钟并保留回拨时段。
      const first = Math.max(start.getTime(), (Math.floor(after.getTime() / 60000) + 1) * 60000)
      for (let time = first; time < next.getTime(); time += 60000) {
        const date = new Date(time)
        if (hours.includes(date.getHours()) && minutes.includes(date.getMinutes())) return date
      }
    }
    start.setTime(next.getTime())
  }
  return null
}

export function nextCronRun(expr: string, after = new Date()) {
  const schedule = parseCron(expr)
  // 日与周的通配步长可能同时受限，完整公历周期内仍无匹配则不可执行。
  return schedule ? nextRun(schedule, after, after.getFullYear() + 400) : null
}

export function validateCron(expr: string, after = new Date()) {
  const schedule = parseCron(expr)
  if (!schedule) return { error: '请输入有效的五段 Cron 表达式', next: null }
  const limit = new Date(after)
  limit.setFullYear(limit.getFullYear() + 5)
  if (tooFrequent(schedule) || tooCloseAtClockChange(schedule, after, limit)) {
    return { error: '相邻两次执行的间隔不能少于 10 分钟', next: null }
  }
  const next = nextRun(schedule, after, limit.getFullYear())
  if (!next || next > limit) return { error: '未来五年内没有可执行的日期', next: null }
  return { error: '', next }
}
