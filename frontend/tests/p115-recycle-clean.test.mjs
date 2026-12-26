import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'

const require = createRequire(import.meta.url)
const { createRenderer } = require('vue')
function load(url) {
  const source = readFileSync(url, 'utf8')
  const code = url.pathname.endsWith('.vue')
    ? compileScript(parse(source).descriptor, { id: 'recycle-clean-test' }).content
    : source
  const { outputText } = ts.transpileModule(code, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  })
  const module = { exports: {} }
  const resolve = id => id.endsWith('.vue') ? { default: {} } : id.startsWith('.') ? load(new URL(id + '.ts', url)) : require(id)
  new Function('require', 'module', 'exports', outputText)(resolve, module, module.exports)
  return module.exports
}

const Dialog = load(new URL('../src/components/P115RecycleCleanDialog.vue', import.meta.url)).default
Dialog.render = () => null
const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })

function mount(t, view, reply) {
  const requests = [], events = []
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    requests.push({ path, method: init.method, body: JSON.parse(init.body) })
    return reply()
  })
  const app = renderer.createApp(Dialog, {
    token: 'mock', accountName: '主账号', loggedIn: true,
    account: { id: 'main', configured: true, revision: 14, recycleClean: view },
    onSaved: () => events.push('saved'), onChanged: () => events.push('changed'),
    onStale: () => events.push('stale'), onClose: () => events.push('close'),
  })
  const state = app.mount({}).$.setupState
  t.after(() => app.unmount())
  return { state, requests, events }
}

for (const revision of [undefined, 3]) {
  test(`保存时分开提交账号版本与回收站版本（${revision ?? '首次配置'}）`, async t => {
    const view = revision === undefined ? undefined : { revision, enabled: true, cron: '0 2 * * *', passwordSet: true }
    const { state, requests, events } = mount(t, view, () => Response.json({ recycleClean: { revision: (revision ?? 0) + 1 }, accounts: [] }))
    if (view) view.revision++
    state.enabled = true
    state.cron = '0 5 * * *'
    await state.submit('save')
    assert.deepEqual(requests, [{
      method: 'PUT', path: '/api/admin/p115/accounts/main/recycle-clean',
      body: { revision: 14, recycleRevision: revision ?? 0, enabled: true, cron: '0 5 * * *' },
    }])
    assert.deepEqual(events, ['saved'])
  })
}

test('手动清空遇忙碌冲突保留编辑内容，账号缺失和版本冲突才通知刷新', async t => {
  let status = 409, code = 'recycle_clean_busy'
  const { state, requests, events } = mount(t, undefined, () => Response.json({ code, error: '正在清空，请稍后再试' }, { status }))
  state.cron = '0 6 * * 1'
  await state.confirmRun(true)
  await state.submit('run')
  assert.deepEqual(requests, [{ method: 'POST', path: '/api/admin/p115/accounts/main/recycle-clean/run', body: { revision: 14 } }])
  assert.deepEqual(events, [])
  assert.equal(state.cron, '0 6 * * 1')
  assert.equal(state.error, '正在清空，请稍后再试')
  assert.equal(state.confirming, false)
  assert.equal(state.canSave, true)
  code = undefined
  await state.submit('save')
  status = 404
  await state.confirmRun(true)
  await state.submit('run')
  assert.deepEqual(events, ['stale', 'stale'])
})

test('已保存表达式沿用服务端时间，编辑时切换到本地预览', t => {
  const { state } = mount(t, {
    cron: '30 3 * * *', timezone: 'UTC+08:00', nextRunAt: '2030-01-01T03:30:00+08:00',
    enabled: true, passwordSet: false,
  })
  assert.equal(state.timezone, 'UTC+08:00')
  assert.equal(state.serverNext, '2030/01/01 03:30')
  state.cron = '0 6 * * *'
  assert.equal(state.serverNext, '')
  assert.equal(state.preview.next.getHours(), 6)
  state.cron = '*/5 * * * *'
  assert.equal(state.canSave, false)
  state.cron = ' 30 3 * * * '
  assert.equal(state.serverNext, '2030/01/01 03:30')
})
