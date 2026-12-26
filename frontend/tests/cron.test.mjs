import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFile } from 'node:fs/promises'
import ts from 'typescript'

const source = await readFile(new URL('../src/utils/cron.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext },
})
const { cronPresets, validateCron, nextCronRun } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)
const saturday = new Date(2026, 11, 26, 3, 30, 15)

test('四种预设使用本地时间，严格晚于给定时刻', () => {
  const expected = [
    new Date(2026, 11, 26, 4), new Date(2026, 11, 26, 4),
    new Date(2026, 11, 27, 3, 30), new Date(2026, 11, 28, 4),
  ]
  assert.equal(cronPresets.length, expected.length)
  cronPresets.forEach(({ cron }, i) => {
    assert.deepEqual(validateCron(cron, saturday), { error: '', next: expected[i] })
    assert.deepEqual(nextCronRun(cron, saturday), expected[i])
  })
  assert.deepEqual(nextCronRun('*/10 * * * *', new Date(2026, 11, 31, 23, 50)), new Date(2027, 0, 1))
})

test('周日支持 0 和 7，周末支持范围，日与周同时指定时匹配任一项', () => {
  for (const week of ['0', '7', '6-7', '0,6']) {
    assert.deepEqual(nextCronRun(`0 3 * * ${week}`, saturday), new Date(2026, 11, 27, 3))
  }
  assert.deepEqual(nextCronRun('0 4 1 * 1', saturday), new Date(2026, 11, 28, 4))
  assert.deepEqual(nextCronRun('0 4 1 * 1', new Date(2026, 11, 29)), new Date(2027, 0, 1, 4))
})

test('支持列表、范围、步长、重复值及闰年', () => {
  const expr = '  5-55/10,5   8-18/2 * 1,12 1-5  '
  assert.deepEqual(validateCron(expr, saturday).next, new Date(2026, 11, 28, 8, 5))
  assert.deepEqual(nextCronRun(expr, new Date(2026, 11, 28, 8, 55)), new Date(2026, 11, 28, 10, 5))
  assert.deepEqual(nextCronRun('0 0 29 2 *', new Date(2096, 1, 29)), new Date(2104, 1, 29))
  assert.match(validateCron('0 0 29 2 *', new Date(2096, 1, 29)).error, /五年/)
  assert.deepEqual(nextCronRun('0 0 */2 * 1', saturday), new Date(2027, 0, 11))
})

test('拒绝非法格式、越界字段、无效步长和不存在的日期', () => {
  for (const expr of [
    '', '0 0 * *', '0 0 0 * * *', '60 0 * * *', '0 24 * * *', '0 0 0 * *',
    '0 0 32 * *', '0 0 * 13 *', '0 0 * * 8', '0 0 31 2 *', '0 0 * * ?',
    '*/0 * * * *', '1,,2 * * * *', '1-0 * * * *', '*-5 * * * *', '1/2/3 * * * *', '3/10 * * * *',
  ]) {
    assert.ok(validateCron(expr, saturday).error, expr)
    assert.equal(nextCronRun(expr, saturday), null, expr)
  }
})

test('夏令时跳过不存在的时间，保留回拨后的时间并校验实际间隔', () => {
  const previousZone = process.env.TZ
  try {
    process.env.TZ = 'America/New_York'
    const spring = new Date(2026, 2, 8, 1)
    assert.deepEqual(nextCronRun('30 2 * * *', spring), new Date(2026, 2, 9, 2, 30))
    assert.match(validateCron('0,55 1,3 * * *', spring).error, /10 分钟/)
    assert.deepEqual(nextCronRun('30 1 * * *', new Date('2026-11-01T01:40:00-04:00')), new Date('2026-11-01T01:30:00-05:00'))
  } finally {
    if (previousZone === undefined) delete process.env.TZ
    else process.env.TZ = previousZone
  }
})

test('最小间隔精确到相邻的小时和日期，恰好十分钟允许保存', () => {
  for (const expr of ['* * * * *', '*/9 * * * *', '30,39 3 * * *', '*/11 * * * *', '0,55 0,23 * * 5-6', '0,59 0,23 1,31 1,12 *']) {
    assert.match(validateCron(expr, saturday).error, /10 分钟/, expr)
  }
  for (const expr of ['*/10 * * * *', '0,50 0,23 * * *', '0,55 */2 * * *', '0,59 0,23 * * 1']) {
    assert.equal(validateCron(expr, saturday).error, '', expr)
  }
})
