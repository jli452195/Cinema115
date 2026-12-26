import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import ts from 'typescript'

const source = await readFile(new URL('../src/types/telegramUser.ts', import.meta.url), 'utf8')
const compiled = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText
const { telegramChannelSearch, telegramUserSearchStream, telegramUserRequest, TelegramSearchError } = await import(`data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}`)
const result = { text: '资源列表', items: [], links: ['https://115cdn.com/s/test'], empty: false }
const event = (name, value) => `event:${name}\ndata:${JSON.stringify(value)}\n\n`

test('stream reports queue, partial results and completion across fragmented UTF-8', async t => {
  const events = event('status', { stage: 'queued', position: 2 }) + event('status', { stage: 'collecting' }) + event('result', { complete: false, result }) + event('result', { complete: true, result })
  const bytes = new TextEncoder().encode(events)
  let canceled = false
  t.mock.method(globalThis, 'fetch', async () => new Response(new ReadableStream({
    start(controller) { for (let i = 0; i < bytes.length; i += 7) controller.enqueue(bytes.slice(i, i + 7)) },
    cancel() { canceled = true },
  })))
  const progress = [], updates = []
  await telegramUserSearchStream('test', new AbortController().signal, {}, value => updates.push(value), value => progress.push(value))
  assert.deepEqual(progress, [{ stage: 'queued', position: 2 }, { stage: 'collecting' }])
  assert.equal(updates.length, 2)
  assert.equal(updates[0].result.text, '资源列表')
  assert.equal(updates[1].complete, true)
  assert.equal(canceled, true, 'complete event releases reader even if server socket stays open')
})

test('cooldown error preserves deadline and partial results', async t => {
  const retryAt = new Date(Date.now() + 60000).toISOString()
  const partial = { ...result, partial: true, warning: '后续回复未完整收集' }
  t.mock.method(globalThis, 'fetch', async () => new Response(event('result', { complete: false, result: partial }) + event('error', { code: 'partial_result', error: '已保留部分结果', retryAt })))
  const updates = []
  await assert.rejects(telegramUserSearchStream('test', new AbortController().signal, {}, value => updates.push(value)), error => {
    assert.ok(error instanceof TelegramSearchError)
    assert.equal(error.code, 'partial_result')
    assert.equal(error.retryAt, retryAt)
    return true
  })
  assert.equal(updates[0].result.partial, true)
})

test('stream EOF without complete is not silently reported as success', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response(event('result', { complete: false, result })))
  await assert.rejects(telegramUserSearchStream('test', new AbortController().signal, {}, () => {}), error => error.code === 'stream_interrupted')
})

test('频道搜索同一请求内接收补查进度，断流和流内错误都不能当作空结果', async t => {
  const status = event('status', { stage: 'id' })
  const streams = [status + event('result', { complete: true, result: { items: [] } }), status, status + event('error', { code: 'channel_search_expired', error: '已过期' })]
  t.mock.method(globalThis, 'fetch', async () => new Response(streams.shift(), { headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } }))
  const stages = []
  const search = () => telegramChannelSearch('test', new AbortController().signal, {}, progress => stages.push(progress.stage))
  assert.deepEqual(await search(), { items: [] })
  assert.deepEqual(stages, ['id'])
  await assert.rejects(search(), error => error.code === 'stream_interrupted')
  await assert.rejects(search(), error => error.code === 'channel_search_expired')
})

test('select uses the same structured cooldown error', async t => {
  const retryAt = new Date(Date.now() + 60000).toISOString()
  t.mock.method(globalThis, 'fetch', async () => Response.json({ error: '等待迟到回复', code: 'cooldown', retryAt }, { status: 409 }))
  await assert.rejects(telegramUserRequest('test', 'select', new AbortController().signal, { id: 'a' }), error => error.code === 'cooldown' && error.retryAt === retryAt)
})

async function compileUtility(name, imports = {}) {
  const source = await readFile(new URL('../src/utils/' + name + '.ts', import.meta.url), 'utf8')
  const code = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText
  const exports = {}
  new Function('exports', 'require', code)(exports, path => imports[path])
  return exports
}
const telegram = await compileUtility('telegramFiles')
const { botVersionsFromResult, botVersionDetails, orderBotVersions, filterBotVersions, botED2KFilesToTelegramRecords, botActionComplete, botED2KIncomplete, mergeBotPage } =
  await compileUtility('botSearch', { './shareLink': await compileUtility('shareLink'), './telegramFiles': telegram })
const version = (id, links) => ({
  id, groupTitle: '长夜', title: '长夜 2160P WEB-DL HDR', quality: '2160P', spec: 'WEB-DL HDR', size: '42 GB',
  metadata: { specs: ['2160p', 'HDR'] }, links,
})

test('版本优先于扁平结果，保留单链、同名多链和完整的分集顺序', () => {
  const episodes = Array.from({ length: 12 }, (_, index) => ({ id: 'episode' + index, label: 'E' + String(index + 1).padStart(2, '0') }))
  const versions = [
    version('single', [{ id: 'one', label: '链接', url: 'https://115.com/s/test?password=abcd' }]),
    version('multi', [{ id: 'two', label: '链接' }, { id: 'three', label: '' }]),
    version('tv', episodes), version('ed2k', []),
  ]
  const rows = botVersionsFromResult({ ...result, versions }, '备用名')
  assert.equal(rows.length, 4)
  assert.equal(rows[0].links[0].url, 'https://115cdn.com/s/test?password=abcd')
  assert.deepEqual(rows[1].links.map(link => link.label), ['链接 1', '链接 2'])
  assert.deepEqual(rows[2].links, episodes)
  assert.deepEqual(botVersionDetails(rows[0]), { heading: '长夜', quality: '2160P', size: '42 GB', details: ['WEB-DL HDR'] })
  assert.equal(orderBotVersions(rows, '42', []).length, 3)
  assert.equal(versions[1].links[0].label, '链接')
})

test('旧结果先用资源编号 select，裸链过滤非 115 链接并保留提取码', () => {
  const old = { ...result, items: [{ id: 'next', title: '下一页', kind: 'page' }, { id: 'a', title: '旧条目', kind: 'resource', size: '5 GB' }] }
  const [row] = botVersionsFromResult(old, '作品')
  assert.equal(row.groupTitle, '旧条目')
  assert.deepEqual(row.links, [{ id: 'a', label: '链接' }])
  const links = botVersionsFromResult({ ...result, links: ['https://example.com/s/test', 'https://anxia.com/s/file?password=abcd'] }, '作品')
  assert.equal(links.length, 1)
  assert.equal(links[0].groupTitle, '作品')
  assert.equal(links[0].links[0].url, 'https://115cdn.com/s/file?password=abcd')
})

test('当前作品优先，交互锁定后新批次追加，组合筛选命中完整规格', () => {
  const rows = ['a', 'b', 'c'].map(id => ({ ...version(id, [{ id, label: '链接' }]), tmdbId: id === 'b' ? '42' : '10' }))
  assert.deepEqual(orderBotVersions(rows, '42', []).map(row => row.id), ['b', 'a', 'c'])
  assert.deepEqual(orderBotVersions(rows, '42', ['c', 'a']).map(row => row.id), ['c', 'a', 'b'])
  assert.deepEqual(filterBotVersions(rows, '长夜 2160p web-dl 42 GB 10'), [rows[0], rows[2]])
})

const edFile = (id, episode) => {
  const hash = id.repeat(32), sizeBytes = '9007199254740993', name = 'Show.S01E' + episode + '.mkv'
  return { id, hash, sizeBytes, name, url: 'ed2k://|file|' + name + '|' + sizeBytes + '|' + hash + '|/', metadata: { specs: ['1080p', 'HDR'] } }
}
test('Bot 文件沿用频道的哈希去重、精确大小、季集解析与规格筛选', () => {
  const file = edFile('a', '1221')
  const rows = botED2KFilesToTelegramRecords([file, file, { ...file, url: 'invalid' }], '长夜')
  assert.equal(rows.length, 1)
  assert.equal(rows[0].id, file.hash + ':' + file.sizeBytes)
  assert.equal(rows[0].sources[0].title, '长夜')
  assert.equal(rows[0].season, 1)
  assert.equal(rows[0].episodeNumber, 1221)
  assert.equal(rows[0].url, file.url)
  assert.equal(telegram.filterTelegramFiles(rows, { season: 1, resolution: '1080p', dynamicRange: 'HDR', query: 'S01E1221' }).length, 1)
})

test('翻页使旧回调失效，新页和已获取的文件均保留，不污染旧缓存', () => {
  const one = edFile('a', '01'), two = edFile('b', '02')
  const item = { kind: 'ed2k_item', id: 'one', label: 'S01E01' }
  const old = { ...result, ed2kExport: { kind: 'ed2k_export', id: 'export', label: '导出' }, ed2kActions: [item], ed2kFiles: [one] }
  const page = mergeBotPage(old, { ...result, ed2kActions: [{ ...item, id: 'two' }], ed2kFiles: [one, two] })
  assert.equal(page.ed2kExport.expired, true)
  assert.deepEqual(page.ed2kActions.map(item => item.expired), [true, false])
  assert.deepEqual(page.ed2kFiles, [one, two])
  assert.equal(old.ed2kActions[0].expired, undefined)
  assert.deepEqual(mergeBotPage(old, result).ed2kFiles, [one])
})

test('导出只用本次回调文件确认完整性，部分、警告、短缺与空结果均允许补取', () => {
  const action = { kind: 'ed2k_export', id: 'export', count: 2 }
  const files = [edFile('a', '01'), edFile('b', '02')]
  const response = { ...action, partial: false, warning: '', files, ed2kFiles: files }
  assert.equal(botActionComplete(action, response), true)
  assert.equal(botActionComplete(action, { ...response, partial: true, files: files.slice(0, 1) }), false)
  assert.equal(botActionComplete(action, { ...response, files: files.slice(0, 1) }), false)
  assert.equal(botActionComplete(action, { ...response, warning: '存在未解析条目' }), false)
  assert.equal(botActionComplete(action, { ...response, id: 'other' }), false)
  const item = { kind: 'ed2k_item', id: 'one' }
  const single = { ...response, ...item, files: files.slice(0, 1) }
  assert.equal(botActionComplete(item, single), true)
  assert.equal(botActionComplete(item, { ...single, partial: true }), false)
  assert.equal(botActionComplete(item, { ...single, files: [] }), false)
})

test('缺集预览按当前页动作 ID 判断，未加载下页和重开缓存均不能用累计文件推断完成', () => {
  const ed2kExport = { kind: 'ed2k_export', id: 'page1', count: 2 }
  const ed2kActions = [{ kind: 'ed2k_item', id: 'a' }, { kind: 'ed2k_item', id: 'b' }]
  const page = { ...result, ed2kExport, ed2kActions, ed2kFiles: [edFile('a', '01'), edFile('b', '02')] }
  const obtained = new Set()
  assert.equal(botED2KIncomplete(page, obtained), true)
  obtained.add('page1')
  assert.equal(botED2KIncomplete(page, obtained), false)
  assert.equal(botED2KIncomplete({ ...page, items: [{ kind: 'page', title: '下一页' }] }, obtained), true)
  const next = mergeBotPage(page, { ...result, ed2kExport: { ...ed2kExport, id: 'page2' }, ed2kActions: [{ kind: 'ed2k_item', id: 'c' }] })
  assert.deepEqual(next.ed2kFiles, page.ed2kFiles)
  assert.equal(botED2KIncomplete(next, obtained), true)
  const itemsOnly = mergeBotPage(page, { ...result, ed2kActions: [{ kind: 'ed2k_item', id: 'c' }] })
  assert.equal(botED2KIncomplete(itemsOnly, obtained), true)
  obtained.add('c')
  assert.equal(botED2KIncomplete(itemsOnly, obtained), false)
  assert.equal(botED2KIncomplete(next, obtained), true)
  obtained.add('page2')
  assert.equal(botED2KIncomplete(next, obtained), false)
})

test('resolve 仅提交回调编号和类型，沿用长超时', async t => {
  const action = { id: 'all', kind: 'ed2k_export' }
  t.mock.method(AbortSignal, 'timeout', timeout => {
    assert.equal(timeout, 140000)
    return new AbortController().signal
  })
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    assert.equal(url, '/api/admin/telegram-user/resolve')
    assert.equal(init.method, 'POST')
    assert.deepEqual(JSON.parse(init.body), action)
    return Response.json({ ...action, files: [], ed2kFiles: [] })
  })
  await telegramUserRequest('test', 'resolve', new AbortController().signal, action)
})
