import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

function load(name, dependencies = {}, globals = {}) {
  const source = readFileSync(new URL('../src/' + name + '.ts', import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } })
  const exports = {}
  new Function('require', 'exports', ...Object.keys(globals), outputText)(id => dependencies[id], exports, ...Object.values(globals))
  return exports
}

const utils = load('utils/ed2kRelay')
const blocker = { jobId: 'old', sourceModule: 'ed2k_strm', name: '旧任务', canDismiss: true }
const queued = { id: 'new', sourceModule: 'cloud_download', name: '当前任务', status: 'queued', blocker }
const legacy = { id: 'legacy', status: 'cancelled', cleanupState: 'none', canRetryCleanup: true }

test('删除优先使用服务端标志，旧版回退排除待补清理任务和未终态任务', () => {
  assert.equal(utils.canDeleteRelay(legacy), false)
  assert.equal(utils.canDeleteRelay({ ...legacy, canRetryCleanup: false }), true)
  assert.equal(utils.canDeleteRelay({ status: 'completed', cleanupState: 'done', canDelete: false }), false)
  assert.equal(utils.canDeleteRelay({ status: 'cancelled', cleanupState: 'pending', canDelete: true }), true)
  assert.equal(utils.canDeleteRelay({ status: 'failed', cleanupState: 'none' }), true)
  assert.equal(utils.canDeleteRelay({ status: 'running', cleanupState: 'none' }), false)
  assert.equal(utils.canDeleteRelay({ status: 'completed', cleanupState: 'pending' }), false)
})

test('普通核对仅支持待处理任务和可核对的清理异常，不绕过补清理确认', () => {
  assert.equal(utils.canRetryRelay({ status: 'attention' }), true)
  assert.equal(utils.canRetryRelay({ status: 'completed', cleanupState: 'attention' }), true)
  assert.equal(utils.canRetryRelay({ status: 'failed', cleanupState: 'none' }), false)
  assert.equal(utils.canRetryRelay({ status: 'failed', cleanupState: 'attention' }), false)
  assert.equal(utils.canRetryRelay(legacy), false)
  assert.equal(utils.canRetryRelay({ ...legacy, cleanupState: 'attention' }), false)
})

async function setup() {
  const document = new EventTarget()
  document.visibilityState = 'visible'
  const timers = new Set(), cleared = [], requests = []
  let mount
  const api = {
    async listRelayJobs() {
      requests.push('list')
      if (requests.length > 1) throw { status: 401 }
      return { jobs: [queued, { id: 'stuck', status: 'attention' }, { id: 'done', status: 'completed', cleanupState: 'done' }, legacy], hasMore: false }
    },
    async runRelayJobAction(_token, id, _source, action) {
      requests.push([action, id])
      throw { status: 401 }
    },
    async deleteRelayJob(_token, id) {
      requests.push(['delete', id])
      throw { status: 401 }
    },
  }
  const { useED2KRelayJobs } = load('composables/useED2KRelayJobs', {
    vue: { ...vue, onMounted(fn) { mount = fn }, onBeforeUnmount() {} },
    '../lib/ed2k-relay-api': api,
    '../utils/ed2kRelay': utils,
    './usePortalAuth': { clearPortalSession: token => cleared.push(token) },
  }, {
    document,
    setTimeout(fn) { timers.add(fn); return fn },
    clearTimeout(fn) { timers.delete(fn) },
  })
  const panel = useED2KRelayJobs('original-session')
  mount()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(timers.size, 1)
  return { panel, document, timers, cleared, requests }
}

for (const [action, index, expected] of [
  ['list', 0, 'list'],
  ['retry', 1, ['retry', 'stuck']],
  ['cleanup', 3, ['retry', 'legacy']],
  ['dismiss', 1, ['dismiss', 'stuck']],
  ['delete', 2, ['delete', 'done']],
  ['unlock', 0, ['dismiss', 'old']],
]) {
  test(`中转 ${action} 返回 401 时清除原会话，停止轮询并丢弃排队的刷新`, async () => {
    const { panel, document, timers, cleared, requests } = await setup()
    if (action === 'list') await panel.refresh()
    else {
      const write = panel.runAction(panel.jobs.value[index], action)
      await panel.refresh()
      await write
    }
    assert.deepEqual(cleared, ['original-session'])
    assert.equal(panel.jobs.value.length, 0)
    assert.equal(panel.busyJobId.value, '')
    assert.equal(panel.loading.value, false)
    document.dispatchEvent(new Event('visibilitychange'))
    await panel.refresh()
    assert.equal(timers.size, 0)
    assert.deepEqual(requests, ['list', expected])
  })
}

test('待补清理记录不能直接删除或普通重试，确认时资格已变化也不提交', async () => {
  const { panel, requests } = await setup()
  await panel.runAction(legacy, 'retry')
  await panel.runAction(legacy, 'delete')
  panel.jobs.value = [{ ...legacy, canRetryCleanup: false, canDelete: true, cleanupState: 'done' }]
  await panel.runAction(legacy, 'cleanup')
  assert.deepEqual(requests, ['list'])
})

test('确认期间旧阻塞已更换、撤销授权或指向当前任务时不发起清理', async () => {
  const { panel, requests } = await setup()
  const snapshot = { ...queued }
  panel.jobs.value = [{ ...queued, blocker: { ...blocker, jobId: 'replacement' } }]
  await panel.runAction(snapshot, 'unlock')
  assert.match(panel.loadError.value, /旧阻塞已变化/)
  panel.jobs.value = [{ ...queued, blocker: { ...blocker, canDismiss: false } }]
  await panel.runAction(snapshot, 'unlock')
  panel.jobs.value = [{ ...queued, blocker: { ...blocker, jobId: queued.id } }]
  await panel.runAction(panel.jobs.value[0], 'unlock')
  assert.deepEqual(requests, ['list'])
})
