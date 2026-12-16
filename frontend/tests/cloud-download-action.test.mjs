import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import path from 'node:path'
import ts from 'typescript'
import { computed, ref } from 'vue'

const require = createRequire(import.meta.url)
const sonner = await import('vue-sonner')
const modules = new Map()
function load(file) {
  if (modules.has(file)) return modules.get(file).exports
  const module = { exports: {} }
  modules.set(file, module)
  const code = ts.transpileModule(readFileSync(file, 'utf8'), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText
  new Function('require', 'module', 'exports', code)(id => id.startsWith('.') ? load(path.resolve(path.dirname(file), id + '.ts')) : id === 'vue-sonner' ? sonner : require(id), module, module.exports)
  return module.exports
}
const source = name => load(fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url)))
const { useCloudDownloadAction } = source('composables/useCloudDownloadAction')
const { useAnimeResourceActions } = source('composables/useAnimeResourceActions')
const { useMediaResourceActions } = source('composables/useMediaResourceActions')
const { useCloudDownloadBatch } = source('composables/useCloudDownloadBatch')
const { magnetKey } = source('lib/cloud-download-batch')
const { cloudDownloadFeedback } = source('lib/cloud-download')
const magnet = 'magnet:?xt=urn:btih:' + 'a'.repeat(40)
const alias = 'magnet:?xt=urn:btih:' + 'A'.repeat(40) + '&dn=另一个标题'
const target = { profileId: 'download', accountId: 'fixed-main', targetCID: '99', targetPath: '/fixed' }
function targetSelection(initialTarget = target) {
  const selected = ref(initialTarget), reconfirmMessage = ref('')
  return {
    selected,
    snapshot: () => selected.value,
    targets: computed(() => selected.value ? [selected.value] : []),
    reconfirmMessage,
    missingTargetMessage: () => reconfirmMessage.value || '请先新增下载目录',
    handleTargetChanged: (_snapshot, message) => { selected.value = undefined; reconfirmMessage.value = message },
  }
}
const deferred = () => {
  let resolve
  const promise = new Promise(yes => { resolve = yes })
  return { promise, resolve }
}
const flush = () => new Promise(resolve => setImmediate(resolve))
const mockFetch = (t, handler) => t.mock.method(globalThis, 'fetch', handler)

test('同磁力只提交一次，提交期间切换目录不改变本次目标或回执', async t => {
  const selection = targetSelection()
  const receipt = deferred(), posts = []
  mockFetch(t, async (url, init) => {
    assert.equal(url, '/api/admin/p115/cloud-download/tasks')
    posts.push(JSON.parse(init.body))
    return posts.length === 1 ? receipt.promise : Response.json({ accepted: true })
  })
  const action = useCloudDownloadAction('test', new AbortController().signal, undefined, selection)
  const first = action.submit(magnet)
  await flush()
  assert.equal(action.busy.value, true)
  assert.equal(action.pending.value[magnetKey(magnet)], true)
  await action.submit(alias)
  assert.equal(posts.length, 1)
  selection.selected.value = { profileId: 'replacement', accountId: 'new-main', targetCID: '100', targetPath: '/new' }
  receipt.resolve(Response.json({ accepted: true }))
  await first
  const { requestId, ...payload } = posts[0]
  assert.match(requestId, /^[a-f0-9-]{36}$/)
  assert.deepEqual(payload, { profileId: target.profileId, accountId: target.accountId, targetCID: target.targetCID, url: magnet })
  assert.match(action.statuses.value[magnetKey(magnet)].message, /\/fixed/)
  assert.equal(action.busy.value, false)
  await action.submit(alias)
  assert.equal(posts.length, 1)
  await action.submit(magnet.replace('a'.repeat(40), 'b'.repeat(40)))
  assert.equal(posts[1].profileId, 'replacement')
  assert.equal(posts[1].accountId, 'new-main')
  assert.equal(posts[1].targetCID, '100')
})

for (const failure of ['structured', 'network', 'truncated', 'malformed', 'exception', 500, 502, 503, 504, 599]) {
  test(`${failure} 未知回执阻止原磁力和别名自动重发`, async t => {
    const selection = targetSelection()
    let posts = 0
    mockFetch(t, async () => {
      posts++
      if (failure === 'network') throw new TypeError('连接中断')
      if (failure === 'exception') throw new Error('请求状态未知')
      if (typeof failure === 'number') return Response.json({ error: '网关未能获取回执' }, { status: failure })
      if (failure === 'truncated') return new Response('{"accepted":', { status: 202 })
      if (failure === 'malformed') return Response.json({ accepted: 'true' }, { status: 202 })
      return Response.json({ error: '115 接收结果未知，请核对', outcomeUncertain: true }, { status: 504 })
    })
    const action = useCloudDownloadAction('test', new AbortController().signal, undefined, selection)
    const status = await action.submit(magnet)
    assert.equal(status.uncertain, true)
    assert.equal(action.busy.value, false)
    selection.selected.value = { ...target, profileId: 'other', targetCID: '100' }
    await action.submit(magnet); await action.submit(alias)
    assert.equal(posts, 1)
  })
}

test('中转回执展示任务号、目标目录和实际执行方式，未分配时不预告离线或秒传', () => {
  const receipt = { accepted: true, relayed: true, relayJobId: 'relay-001' }
  const pending = cloudDownloadFeedback('/电影', receipt)
  assert.match(pending.message, /已受理.*电影.*relay-001/)
  assert.doesNotMatch(pending.message, /小号|离线|秒传/)
  for (const [executorKind, label] of [['primary', '主账号直下'], ['instant', '零额度秒传'], ['pool', '小号中转']]) {
    const job = { id: 'relay-002', status: 'running', executorKind, primaryTargetPath: '/原目录' }
    const running = cloudDownloadFeedback('/电影', { accepted: true, job })
    assert.match(running.message, /处理中.*原目录.*relay-002/)
    assert.ok(running.message.includes(label))
    for (const [status, kind] of [['completed', 'success'], ['attention', 'warning'], ['failed', 'error'], ['cancelled', 'warning']]) {
      const feedback = cloudDownloadFeedback('/电影', { ...receipt, job: { ...job, id: receipt.relayJobId, status } })
      assert.equal(feedback.kind, kind)
      assert.ok(feedback.message.includes('relay-001') && feedback.message.includes(label))
    }
  }
})

test('未选目录不提交，过期目录明确失败且重新确认后可重试', async t => {
  const selection = targetSelection(null)
  let posts = 0
  mockFetch(t, async () => {
    posts++
    return posts === 1
      ? Response.json({ code: 'cloud_target_changed', error: '目录已变更' }, { status: 409 })
      : Response.json({ accepted: true })
  })
  const action = useCloudDownloadAction('test', new AbortController().signal, undefined, selection)
  const status = await action.submit(magnet)
  assert.equal(status.needsConfig, true)
  assert.equal(posts, 0)
  selection.selected.value = target
  assert.equal((await action.submit(magnet)).uncertain, false)
  assert.equal(selection.selected.value, undefined)
  assert.equal(selection.reconfirmMessage.value, '目录已变更')
  await action.submit(magnet)
  assert.equal(posts, 1)
  selection.selected.value = { ...target, targetCID: '100' }
  selection.reconfirmMessage.value = ''
  assert.equal((await action.submit(magnet)).success, true)
  assert.equal(posts, 2)
})

test('提交前与提交后取消都不写迟到成功', async t => {
  for (const phase of ['before', 'submitted']) {
    await t.test(phase, async t => {
      const lifecycle = new AbortController(), waiting = deferred()
      let posts = 0
      mockFetch(t, async () => {
        posts++; return waiting.promise
      })
      const action = useCloudDownloadAction('test', lifecycle.signal, undefined, targetSelection())
      if (phase === 'before') lifecycle.abort()
      const request = action.submit(magnet)
      await flush()
      lifecycle.abort()
      waiting.resolve(Response.json({ accepted: true }))
      assert.equal(await request, undefined)
      assert.equal(posts, phase === 'submitted' ? 1 : 0)
      assert.equal(action.busy.value, false)
      assert.equal(action.statuses.value[magnetKey(magnet)], undefined)
      await action.submit(alias)
      assert.equal(posts, phase === 'submitted' ? 1 : 0)
    })
  }
})

test('动漫单条未知结果同步批量状态并移除选择，核对后才允许再选', async t => {
  let uncertain = true, posts = 0
  mockFetch(t, async () => {
    posts++
    return uncertain ? Response.json({ error: '结果未知', outcomeUncertain: true }, { status: 504 }) : Response.json({ accepted: true })
  })
  const lifecycle = new AbortController()
  const selection = targetSelection()
  const batch = useCloudDownloadBatch('test', lifecycle.signal, selection)
  const item = { id: 'one', title: '动漫', magnet }
  const actions = useAnimeResourceActions({ token: 'test', title: '动漫', searching: () => false, filtered: () => [item], groups: () => [] }, lifecycle.signal, batch, selection)
  batch.toggle(item)
  await actions.submit(item)
  const key = magnetKey(magnet)
  assert.equal(batch.count.value, 0)
  assert.equal(batch.statuses.value[key].uncertain, true)
  assert.equal(actions.canSelect(item), false)
  await actions.submit({ ...item, magnet: alias })
  assert.equal(posts, 1)
  actions.allowReselectAfterCheck()
  batch.toggle(item)
  assert.equal(batch.count.value, 1)
  uncertain = false
  await actions.submit(item)
  assert.equal(batch.count.value, 0)
  assert.equal(actions.submission(item).success, true)
  assert.equal(actions.canSelect(item), false)
  assert.equal(posts, 2)
})

test('媒体搜索复用同磁力状态，结构化未知回执也会拦截整理和再次下载', async t => {
  let posts = 0
  mockFetch(t, async () => {
    posts++; return Response.json({ error: '后台结果未知', outcomeUncertain: true }, { status: 504 })
  })
  const lifecycle = new AbortController()
  const actions = useMediaResourceActions({ token: 'test', source: 'gying', kind: 'tv', tmdbId: '1' }, lifecycle.signal, () => false, async () => false, targetSelection())
  const item = { id: 'one' }, link = { type: 'magnet', category: 'torrent', url: magnet }
  await actions.cloudDownload(item, link)
  const key = magnetKey(magnet)
  assert.equal(actions.cloudStatuses.value[key].uncertain, true)
  assert.equal(!!actions.downloadBlocked(item, link), true)
  assert.equal(actions.cloudSubmitting.value[key], undefined)
  await actions.cloudDownload({ id: 'other' }, { ...link, url: alias })
  assert.equal(posts, 1)
})
