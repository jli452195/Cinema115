import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

function load(name, dependencies = {}) {
  const source = readFileSync(new URL('../src/' + name + '.ts', import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } })
  const exports = {}
  new Function('require', 'exports', outputText)(id => dependencies[id], exports)
  return exports
}

const api = load('lib/episode-fill-api')
const utils = load('utils/episodeFill')
const partial = { id: 'job/1', source: 'ed2k', status: 'partial', stage: 'completed', failedCount: 0, excludedCount: 1 }

function setup() {
  const errors = [], cleared = []
  const { useEpisodeFill } = load('composables/useEpisodeFill', {
    vue: { ...vue, onBeforeUnmount() {} },
    '../utils/episodeFill': utils,
    '../lib/episode-fill-api': api,
    './usePortalAuth': { clearPortalSession: token => cleared.push(token) },
    './useToast': { useToast: () => ({ error: message => errors.push(message) }) },
  })
  const fill = useEpisodeFill({ token: 'mock', signal: new AbortController().signal, tmdbId: '123', kind: 'tv' })
  return { fill, errors, cleared }
}

test('仅排除时部分完成使用中性样式，真正的失败和需核查任务保留警告', () => {
  assert.equal(utils.episodeFillStageLabel('completed', 'partial'), '部分完成')
  assert.equal(utils.episodeFillStatusTone('partial', 'completed', 0), 'info')
  assert.equal(utils.episodeFillStatusTone('partial', 'completed', 1), 'warning')
  assert.equal(utils.episodeFillStageLabel('attention', 'partial'), '需人工核查')
  assert.equal(utils.episodeFillStatusTone('partial', 'attention', 0), 'warning')
})

test('过滤已关闭提示，连续关闭只提交一次，重新打开时不会恢复已关闭任务', async t => {
  let dismissed = false
  const writes = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (init.method === 'GET') return Response.json({ jobs: [{ ...partial, id: 'old', dismissed: true }, { ...partial, dismissed }] })
    writes.push([init.method, url])
    dismissed = true
    return Response.json({ job: { ...partial, dismissed } })
  })
  const { fill } = setup()
  await fill.loadRecentJobs()
  assert.equal(fill.visibleJob.value.id, partial.id)
  await Promise.all([fill.dismissJob(), fill.dismissJob()])
  assert.deepEqual(writes, [['POST', '/api/admin/episode-fill/jobs/job%2F1/dismiss']])
  assert.equal(fill.visibleJob.value, undefined)
  const next = setup().fill
  await next.loadRecentJobs()
  assert.equal(next.visibleJob.value, undefined)
})

test('运行中只临时收起，关闭失败保留横幅，登录失效时清理原会话', async t => {
  const { fill, errors, cleared } = setup()
  const request = t.mock.method(globalThis, 'fetch', async () => Response.json({}, { status: 401 }))
  fill.activeJob.value = partial
  await fill.dismissJob()
  assert.deepEqual(cleared, ['mock'])
  assert.equal(errors.length, 1)
  assert.equal(fill.visibleJob.value.id, partial.id)
  assert.equal(fill.dismissingJob.value, false)
  fill.activeJob.value = { ...partial, status: 'running', stage: 'preparing' }
  await fill.dismissJob()
  assert.equal(fill.visibleJob.value, undefined)
  assert.equal(request.mock.callCount(), 1)
})
