// 所有接口均使用隔离的模拟数据，不连接真实网盘。
const assert = require('node:assert/strict')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const { selectOption, inputValue } = require('./select-menu-helpers.cjs')

const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const poolPath = '/api/admin/member-playback/pool'
const jobsPath = '/api/admin/p115/ed2k-relay/jobs'
const sharedCleanup = '等待共享临时目录统一清理'
const target = { accountId: 'main', id: 'films', ready: true, name: '电影', targetCID: '123', targetPath: '/电影' }
const magnet = 'magnet:?xt=urn:btih:' + 'a'.repeat(40)
const ed2k = 'ed2k://|file|测试影片.mkv|1073741824|' + '1'.repeat(32) + '|/'
const account = {
  id: 'first', name: '共享小号 1', configured: true, uid: '101', revision: 37, playbackParentCid: '42',
  pool: { state: 'ready', mode: 'enabled', sessions: 1 }, ed2kRelayEligible: true, ed2kRelayEnabled: false,
  ed2kRelayQuota: { known: true, surplus: 1200, total: 1500 },
}
const accounts = [
  account,
  { ...account, id: 'second', uid: '102', name: '共享小号 2', ed2kRelayEligible: false, ed2kRelayHint: '与主账号为同一 UID', ed2kRelayQuota: { known: false } },
  { ...account, id: 'third', uid: '103', name: '共享小号 3', ed2kRelayEligible: false, ed2kRelayHint: '小号登录已失效', ed2kRelayEnabled: true, ed2kRelayQuota: { known: true, coolingUntil: Date.now() + 3600000 } },
]
const settings = { maxSessions: 3, maxAttempts: 2, budgetSeconds: 60, leaseMinutes: 10, cooldownSeconds: 60, uidIntervalMs: 250, globalIntervalMs: 50, notificationBotId: 'bot', ed2kRelayMode: '' }
const job = { id: 'a'.repeat(32), sourceModule: 'cloud_download', name: '测试影片.mkv', size: 1073741824, primaryTargetPath: '/电影', status: 'queued', message: '等待可用小号空闲或冷却结束', executorKind: '' }
const jobs = []
const writes = [], reads = [], errors = []
let failRetry = true, failSwitch = false, failList = false
const cleanupPath = poolPath + '/first/ed2k-relay/retry-cleanup'
const cleanupResults = [null, { retried: 1, skipped: 2 }, { retried: 0, skipped: 2 }, { retried: 0, skipped: 0 }, { retried: 2, skipped: 0 }]
const gatewayErrors = [504, 502, 503, 500]
let switchGate, retryGate, cleanupGate, submitGate, interruptBatch = false, uncertainCount = 0
async function mock(route) {
  const request = route.request(), url = new URL(request.url()), p = url.pathname
  const post = request.method() === 'POST', body = request.postDataJSON()
  if (post) writes.push({ p, body })
  let json = {}, status = 200
  if (p === '/api/auth/me') json = { user: { id: 'admin', username: 'admin', role: 'admin' } }
  else if (p.includes('/notifications')) json = { items: [], unread: 0 }
  else if (p.endsWith('/p115/accounts')) json = { accounts: [{ id: 'main', primary: true, configured: true, name: '主账号', revision: 3 }, ...accounts] }
  else if (p === poolPath) {
    if (post) Object.assign(settings, body)
    json = { accounts, settings }
  } else if (p === cleanupPath && post) {
    assert.deepEqual(body, { revision: account.revision })
    await cleanupGate
    const result = cleanupResults.shift()
    if (!result) { status = 409; json = { error: '清理时账号已变更' } }
    else {
      if (result.skipped) account.ed2kRelayCleanupAttention = result.skipped
      else if (result.retried) delete account.ed2kRelayCleanupAttention
      json = { ...result, accounts }
    }
  } else if (p.startsWith(poolPath + '/') && p.endsWith('/ed2k-relay') && post) {
    const item = accounts.find(a => a.id === p.split('/').at(-2))
    assert.deepEqual(body, { enabled: !item.ed2kRelayEnabled, revision: item.revision })
    await switchGate
    if (failSwitch) { status = 409; json = { error: '账号已变更' } }
    else { item.ed2kRelayEnabled = body.enabled; json = { accounts } }
  } else if (p.endsWith('/cloud-download/profiles')) json = { accountId: 'main', profiles: [target] }
  else if (p.endsWith('/share-transfer/profiles')) json = { profiles: [] }
  else if (p.endsWith('/cloud-download/tasks') && post) {
    assert.match(body.requestId, /^[a-f0-9-]{36}$/)
    assert.equal(body.targetCID, '123')
    await submitGate
    if (body.url === ed2k && gatewayErrors.length) {
      const status = gatewayErrors.shift()
      return route.fulfill(status === 504 ? { status, body: '' } : { status, json: { error: '上游服务异常' } })
    }
    status = 202
    if (body.url === magnet) json = { accepted: true }
    else {
      assert.equal(body.url, ed2k)
      if (!jobs.includes(job)) jobs.push(job)
      json = { accepted: true, queued: true, relayed: true, relayJobId: job.id, job }
    }
  } else if (p.endsWith('/cloud-download/tasks/batch') && post) {
    assert.deepEqual(body.urls, [magnet, ed2k])
    assert.match(body.requestId, /^[a-f0-9-]{36}$/)
    if (uncertainCount) {
      const events = [{ type: 'ready' }, { type: 'start', index: 0 }, { type: 'start', index: 1 },
        { type: 'result', index: 1, ...(uncertainCount === 2 ? { outcomeUncertain: true } : { accepted: true, relayed: true, relayJobId: job.id }) },
        { type: 'result', index: 0, outcomeUncertain: true }, { type: 'done' }]
      return route.fulfill({ contentType: 'application/x-ndjson', body: events.map(e => JSON.stringify({ total: 2, ...e })).join('\n') })
    }
    if (interruptBatch) {
      const events = [{ type: 'ready' }, { type: 'start', index: 0 }, { type: 'start', index: 1 },
        { type: 'result', index: 0, error: '磁力链接被拒绝' }]
      return route.fulfill({ contentType: 'application/x-ndjson', body: events.map(e => JSON.stringify({ total: 2, ...e })).join('\n') })
    }
    Object.assign(job, { status: 'running', executorKind: 'pool', executorAccountName: account.name, message: '正在离线下载' })
    jobs.push(
      { ...job, id: 'two', name: '失败文件.mkv', status: 'failed', message: '离线下载失败', executorKind: 'primary' },
      { ...job, id: 'three', name: '分享文件.mkv', sourceModule: 'ed2k_share', status: 'completed', executorKind: 'instant', message: '已秒传', cleanupState: 'attention', cleanupMessage: '请核对临时目录' },
      { ...job, id: 'four', name: '过长'.repeat(50) + '.mkv', primaryTargetPath: '/' + 'X'.repeat(100), sourceModule: 'ed2k_strm', status: 'attention', message: '检查原任务' },
    )
    const events = [{ type: 'ready' }, { type: 'start', index: 0 }, { type: 'start', index: 1 },
      { type: 'result', index: 1, accepted: true, relayed: true, relayJobId: 'two' },
      { type: 'result', index: 0, accepted: true }, { type: 'done' }]
    return route.fulfill({ contentType: 'application/x-ndjson', body: events.map(e => JSON.stringify({ total: 2, ...e })).join('\n') })
  } else if (p === jobsPath && !post) {
    const query = Object.fromEntries(url.searchParams)
    assert(['', 'cloud_download', 'ed2k_share', 'ed2k_strm'].includes(query.sourceModule))
    assert.equal(query.limit, '5')
    reads.push(query)
    if (failList) return route.fulfill({ status: 503, json: { error: '读取转存记录失败' } })
    const filtered = jobs.filter(j => (!query.sourceModule || j.sourceModule === query.sourceModule) && (!query.status || j.status === query.status))
    // 模拟服务端意外混入其他来源的记录，前端也不能展示。
    const others = jobs.filter(j => query.sourceModule && j.sourceModule !== query.sourceModule)
    json = { jobs: [...filtered.slice(+query.offset, +query.offset + +query.limit), ...others], hasMore: filtered.length > +query.offset + +query.limit }
  } else if (p === jobsPath + '/two/retry' && post && jobs[1].cleanupState === 'attention') {
    json = { job: Object.assign(jobs[1], { cleanupState: 'pending', cleanupMessage: '' }) }
  } else if (p === jobsPath + '/two/retry' && post) {
    await retryGate
    if (failRetry) { failRetry = false; status = 409; json = { error: '请核对原任务' } }
    else json = { job: Object.assign(jobs[1], { status: 'completed', message: '已确认交付', cleanupState: 'pending' }) }
  }
  await route.fulfill({ status, json })
}

async function layouts(page, section, prefix) {
  for (const width of [1440, 1024, 768, 390, 375, 320]) {
    await page.setViewportSize({ width, height: 960 })
    for (const dark of [false, true]) {
      await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), prefix + ' 页面溢出 ' + width)
      assert(await section.evaluate(el => el.scrollWidth <= el.clientWidth + 1), prefix + ' 面板溢出 ' + width)
      if (prefix === 'jobs') {
        const hint = section.locator('p.secondary').filter({ hasText: sharedCleanup })
        assert(await hint.isVisible(), '待清理提示未显示 ' + width)
        assert(await hint.evaluate(el => el.scrollWidth <= el.clientWidth), '待清理提示溢出 ' + width)
      }
      if (process.env.SCREENSHOT_DIR && [1440, 390].includes(width)) {
        await section.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, `${prefix}-${width}-${dark}.png`) })
      }
    }
  }
  await page.setViewportSize({ width: 1440, height: 960 })
}

async function testPool(page) {
  await page.goto(origin + '/helper115#pool')
  const pool = page.locator('#pool')
  const switches = pool.getByRole('switch', { name: /ED2K 离线中转/ })
  await switches.first().waitFor()
  assert.equal(await switches.count(), 3)
  assert(await switches.nth(1).isDisabled())
  assert(await switches.nth(2).isEnabled())
  for (const i of [1, 2]) {
    assert.equal(await switches.nth(i).evaluate(el => document.getElementById(el.getAttribute('aria-describedby'))?.textContent), accounts[i].ed2kRelayHint)
  }
  await pool.getByText('与主账号为同一 UID').waitFor()
  const quota = pool.getByText('余量 1,200', { exact: true })
  assert.equal(await quota.getAttribute('title'), '中转后自动扣减，检测账号可手动校准')
  assert(!(await quota.evaluate(el => el.classList.contains('drive-caution'))))
  await pool.locator('.drive-caution').filter({ hasText: '冷却中' }).waitFor()
  const columns = await pool.locator('.account-line').evaluateAll(lines => lines.map(line => [...line.children].map(cell => cell.getBoundingClientRect().left)))
  assert.equal(columns[0].length, 6)
  for (const row of columns.slice(1)) assert.deepEqual(row, columns[0])
  const toggle = async index => {
    await switches.nth(index).focus()
    await page.keyboard.press('Space')
  }
  const row = pool.getByRole('article', { name: account.name })
  const cleanup = row.getByRole('button', { name: '重试清理' })
  assert.equal(await pool.locator('.cleanup-warning').count(), 0)
  account.ed2kRelayCleanupAttention = 3
  Object.assign(account.ed2kRelayQuota, { surplus: 0, checkedAt: Date.parse('2026-10-01T14:35:00+08:00') })
  accounts[1].ed2kRelayCleanupAttention = 0
  let releaseSwitch
  switchGate = new Promise(resolve => { releaseSwitch = resolve })
  await toggle(0)
  await pool.locator('input[role=switch][aria-busy=true]:focus').waitFor({ state: 'attached' })
  await page.keyboard.press('Space')
  releaseSwitch()
  await pool.getByText('已开启 ED2K 离线中转').waitFor()
  const exhausted = row.getByText('余量 0', { exact: true })
  assert(await exhausted.evaluate(el => el.classList.contains('drive-caution')))
  assert.equal(await exhausted.getAttribute('title'), '配额校准于 2026/10/01 14:35（中转后自动扣减，检测账号可手动校准）')
  assert(await switches.first().evaluate(el => el === document.activeElement))
  assert(await switches.first().isChecked())
  await toggle(2)
  await pool.getByText('已关闭 ED2K 离线中转').waitFor()
  assert(!(await switches.nth(2).isChecked()))
  assert(await switches.nth(2).isDisabled())
  assert(await switches.nth(2).evaluate(el => el.closest('.pool-row').querySelector('.drive-more') === document.activeElement))
  failSwitch = true
  await toggle(0)
  await pool.getByText('账号已变更').waitFor()
  assert(await switches.first().isChecked())
  failSwitch = false
  assert.equal(writes.filter(w => w.p.endsWith('/ed2k-relay')).length, 3)
  await row.getByText('有 3 个中转临时目录待清理').waitFor()
  assert.equal(await pool.locator('.cleanup-warning').count(), 1)
  assert.equal(await row.locator('.cleanup-warning svg').count(), 1)
  let releaseCleanup
  cleanupGate = new Promise(resolve => { releaseCleanup = resolve })
  await cleanup.click()
  await row.locator('.cleanup-warning button:disabled').waitFor()
  assert(await pool.getByRole('button', { name: '调度设置' }).isDisabled())
  releaseCleanup()
  await row.getByRole('alert').filter({ hasText: '清理时账号已变更' }).waitFor()
  await cleanup.click()
  await row.getByText('已重新安排 1 项清理，另有 2 项状态已变化未重排。').waitFor()
  await row.getByText('有 2 个中转临时目录待清理').waitFor()
  assert.equal(await row.getByRole('alert').count(), 0)
  await cleanup.click()
  await row.getByText('有 2 项清理状态已变化，暂未重排，已刷新最新状态。').waitFor()
  await cleanup.click()
  await row.getByText('暂无可重排的清理任务，已刷新最新状态。').waitFor()
  const open = pool.getByRole('button', { name: '调度设置' })
  const mode = page.getByRole('combobox', { name: 'ED2K 离线中转策略' })
  const save = page.getByRole('button', { name: '保存', exact: true })
  await open.click()
  assert.equal(await inputValue(mode), 'prefer_pool')
  assert(await save.isDisabled())
  await selectOption(mode, 'pool_only')
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await page.getByRole('button', { name: '放弃修改' }).click()
  await open.click()
  assert.equal(await inputValue(mode), 'prefer_pool')
  await selectOption(mode, 'primary_only')
  await save.click()
  await pool.getByText(/小号 ED2K 中转已暂停/).waitFor()
  const saved = writes.filter(w => w.p === poolPath)
  assert.equal(saved.length, 1)
  assert.equal(saved[0].body.ed2kRelayMode, 'primary_only')
  assert.equal(saved[0].body.notificationBotId, 'bot')
  await layouts(page, pool, 'pool')
  await cleanup.focus()
  await page.keyboard.press('Enter')
  await row.getByText('已重新安排 2 项中转目录清理，后台正在处理。').waitFor()
  assert.equal(await pool.locator('.cleanup-warning').count(), 0)
  await row.locator('.drive-more:focus').waitFor()
  assert.equal(writes.filter(w => w.p === cleanupPath).length, 5)
  await open.click()
  await selectOption(mode, 'prefer_pool')
  settings.ed2kRelayMode = 'pool_only'
  await page.waitForResponse(response => response.url().endsWith(poolPath) && response.request().method() === 'GET', { timeout: 13000 })
  await pool.getByText(/小号 ED2K 中转已暂停/).waitFor({ state: 'detached' })
  await save.click()
  const conflict = page.getByRole('dialog', { name: 'ED2K 中转策略已变更' })
  await conflict.getByText(/仅使用小号池.*优先小号池/).waitFor()
  await conflict.getByRole('button', { name: '取消' }).click()
  assert.equal(writes.filter(w => w.p === poolPath).length, 1)
  await save.click()
  await conflict.getByRole('button', { name: '确认覆盖' }).click()
  await mode.waitFor({ state: 'detached' })
  assert.equal(settings.ed2kRelayMode, 'prefer_pool')
  accounts.splice(0)
  settings.ed2kRelayMode = 'pool_only'
  await page.reload()
  await pool.getByText(/当前 ED2K 中转仅使用小号池/).waitFor()
  await open.click()
  await selectOption(mode, 'primary_only')
  await save.click()
  await mode.waitFor({ state: 'detached' })
  assert.equal(settings.ed2kRelayMode, 'primary_only')
  assert.equal(await pool.getByText(/当前 ED2K 中转仅使用小号池/).count(), 0)
}

async function testCloud(page) {
  await page.clock.install()
  const refresh = () => page.waitForResponse(response => new URL(response.url()).pathname === jobsPath)
  await Promise.all([refresh(), page.goto(origin + '/115/cloud-download')])
  const panel = page.getByRole('region', { name: '近期转存记录' })
  const button = name => panel.getByRole('button', { name, exact: true })
  const submit = async text => {
    await page.locator('#magnet-panel textarea').fill(text)
    await page.getByRole('button', { name: '提交', exact: true }).click()
  }
  await panel.getByText('当前筛选下暂无转存记录。').waitFor()
  assert.equal(await button('云下载').getAttribute('aria-pressed'), 'true')
  assert.deepEqual(reads.at(-1), { sourceModule: 'cloud_download', status: '', limit: '5', offset: '0' })
  const directory = page.getByRole('heading', { name: '磁力/ED2K 转存目录' })
  await directory.waitFor()
  assert(await directory.evaluate(el => el.getBoundingClientRect().bottom <= innerHeight))
  failList = true
  const firstRead = refresh()
  await submit(ed2k)
  await page.getByText(/已移除这条链接/).waitFor()
  await firstRead
  await panel.getByRole('alert').filter({ hasText: '读取转存记录失败' }).waitFor()
  failList = false
  await button('刷新').click()
  const pending = panel.getByText('1 条提交结果待核对，请同时查看 115 云下载。')
  const checkPending = async () => {
    await panel.locator('header button:enabled').waitFor()
    await pending.waitFor()
    assert(await button('刷新').isEnabled())
    assert(await button('已核对').isEnabled())
  }
  await checkPending()
  await panel.locator('h2:focus').waitFor()
  const returnToRecords = async () => {
    await page.locator('#share-tab').click()
    await panel.waitFor({ state: 'detached' })
    await Promise.all([refresh(), page.locator('#magnet-tab').click()])
  }
  await returnToRecords()
  await checkPending()
  const original = writes.at(-1).body.requestId
  for (const status of [...gatewayErrors]) {
    const read = refresh()
    const count = writes.length
    await submit(ed2k)
    await read
    await page.getByRole('alert').filter({ hasText: /尚未确认.*已移除.*近期转存记录.*115 云下载/ }).waitFor()
    await checkPending()
    assert.equal(writes.length, count + 1)
    assert.equal(writes.at(-1).body.requestId, original, '代理 JSON ' + status + ' 后应保留原请求编号')
    assert.equal(await page.locator('#magnet-panel textarea').inputValue(), '')
  }
  await submit(magnet)
  await page.getByText('已提交 1 条（/电影）').waitFor()
  await submit('  ' + ed2k + '\n')
  await page.getByText('转存排队中，目标目录「/电影」。').waitFor()
  await panel.getByText('排队中', { exact: true }).waitFor()
  await panel.getByText(job.message, { exact: true }).waitFor()
  assert.equal(writes.at(-1).body.requestId, original)
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  assert.equal(await panel.getByRole('navigation', { name: '中转来源' }).getByRole('button').count(), 5)
  assert.equal(await panel.getByRole('listitem').getByRole('button').count(), 0)
  assert.doesNotMatch(await page.locator('#magnet-panel').innerText(), /任务号|[a-f0-9]{32}|等待选择账号/)
  await returnToRecords()
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  const input = page.locator('#magnet-panel textarea')
  assert.equal(await pending.count(), 0)
  jobs.length = 0
  interruptBatch = true
  const interruptedRead = refresh()
  await submit(magnet + '\n' + ed2k)
  await page.getByRole('alert').filter({ hasText: /1 条提交结果待核对.*近期转存记录.*115 云下载/ }).waitFor()
  await interruptedRead
  await pending.waitFor()
  await returnToRecords()
  await checkPending()
  // 无关历史记录不能替代用户核对，刷新和切换页签后仍保留提示。
  jobs.push({ ...job, id: 'history', name: '历史文件.mkv', status: 'completed' })
  await button('刷新').click()
  await panel.getByText('历史文件.mkv').waitFor()
  await checkPending()
  await returnToRecords()
  await panel.getByText('历史文件.mkv').waitFor()
  await checkPending()
  jobs.length = 0
  await button('刷新').click()
  await panel.getByText('历史文件.mkv').waitFor({ state: 'detached' })
  await checkPending()
  await button('已核对').click()
  await pending.waitFor({ state: 'detached' })
  await page.locator('#magnet-panel textarea:focus').waitFor()
  jobs.push(job)
  const batchID = writes.at(-1).body.requestId
  assert.equal(await input.inputValue(), magnet)
  const before = writes.length
  await submit(ed2k)
  await page.getByText(/其他请求中待核对/).waitFor()
  assert.equal(await input.inputValue(), '')
  assert.equal(writes.length, before)
  interruptBatch = false
  await submit(magnet)
  await page.getByText('已提交 1 条（/电影）').waitFor()
  await submit(magnet + '\n' + ed2k)
  await page.getByText('已提交 2 条（其中 1 条可在近期转存记录核对）').waitFor()
  assert.equal(writes.at(-1).body.requestId, batchID)
  await panel.locator('li[aria-current=true]').getByText('失败文件.mkv').waitFor()
  await panel.getByText('处理中').waitFor()
  await panel.getByText('1 GiB').first().waitFor()
  await panel.getByText('离线下载失败').waitFor()
  assert.equal(await button('重试 / 核对').count(), 0, '普通失败任务不支持重新核对')
  assert.equal(await panel.getByRole('listitem').count(), 2)
  assert.match(await panel.innerText(), /共享小号 1/)
  assert.doesNotMatch(await panel.getByRole('list').innerText(), /主账号直下|任务号|正在离线下载|分享文件|过长|ED2K 分享|ED2K STRM/)
  await button('需处理').click()
  await panel.getByRole('listitem').getByText('ED2K STRM').waitFor()
  assert.deepEqual(reads.at(-1), { sourceModule: '', status: 'attention', limit: '5', offset: '0' })
  await button('ED2K 分享').click()
  await panel.getByText('分享文件.mkv').waitFor()
  assert.equal(await button('删除记录').count(), 0)
  Object.assign(jobs[1], { status: 'attention', message: '离线结果待核对' })
  await button('云下载').click()
  await panel.getByText('失败文件.mkv').waitFor()
  assert.equal(await button('重试 / 核对').count(), 1)
  let releaseRetry
  retryGate = new Promise(resolve => { releaseRetry = resolve })
  await button('重试 / 核对').click()
  await button('核对中…').waitFor()
  job.status = 'completed'
  await submit(ed2k)
  await page.getByText('已转存至「/电影」。').waitFor()
  releaseRetry()
  const issue = panel.getByRole('alert').filter({ hasText: /失败文件.mkv.*请核对原任务/ })
  await issue.waitFor()
  for (const [state, text] of [['failed', '转存失败'], ['attention', '转存需处理'], ['completed', '已转存至']]) {
    job.status = state
    job.message = state === 'completed' ? '主账号文件已核验' : '需要核对原任务'
    const read = refresh()
    await submit(ed2k)
    await page.getByRole(state === 'completed' ? 'status' : 'alert').filter({ hasText: text }).waitFor()
    await read
    await issue.waitFor()
    await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  }
  await button('重试 / 核对').click()
  await panel.getByText('已转存', { exact: true }).nth(1).waitFor()
  assert.doesNotMatch(await panel.innerText(), /清理临时目录中|已确认交付|主账号文件已核验|任务号|[a-f0-9]{32}/)
  await issue.waitFor({ state: 'detached' })
  await panel.locator('h3:focus').filter({ hasText: '失败文件.mkv' }).waitFor()
  assert.equal(await button('重试 / 核对').count(), 0)
  await Promise.all([refresh(), button('刷新').click()])
  await panel.locator('h2:focus').waitFor()
  // 只剩清理时也要轮询。页面隐藏时暂停，可见时立即核对。
  const hide = hidden => page.evaluate(value => {
    Object.defineProperty(document, 'hidden', { value, configurable: true })
    Object.defineProperty(document, 'visibilityState', { value: value ? 'hidden' : 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  }, hidden)
  await hide(true)
  const hiddenCount = reads.length
  await page.waitForTimeout(4200)
  assert.equal(reads.length, hiddenCount)
  jobs[1].primaryTargetPath = '/页面恢复后刷新'
  await hide(false)
  await panel.getByText('/页面恢复后刷新').waitFor({ timeout: 2000 })
  Object.assign(jobs[1], { cleanupState: 'attention', cleanupMessage: '请核对临时目录' })
  await panel.getByText(/请核对临时目录/).waitFor({ timeout: 6500 })
  const lowFrequency = reads.length
  await page.clock.fastForward(25000)
  assert.equal(reads.length, lowFrequency)
  jobs[1].cleanupMessage = '清理异常低频核对'
  await page.clock.fastForward(5100)
  await panel.getByText(/清理异常低频核对/).waitFor({ timeout: 2000 })
  await hide(true)
  jobs[1].cleanupMessage = '清理异常恢复可见'
  await hide(false)
  await panel.getByText(/清理异常恢复可见/).waitFor({ timeout: 2000 })
  await button('重试 / 核对').click()
  await panel.locator('h3:focus').filter({ hasText: '失败文件.mkv' }).waitFor()
  assert.equal(await panel.locator('.warning').count(), 0)
  const fallbackCleanup = panel.getByText('等待清理小号临时文件', { exact: true })
  await fallbackCleanup.waitFor()
  Object.assign(jobs[1], { cleanupState: 'done', primaryTargetPath: '/归档' })
  await page.clock.fastForward(4100)
  await panel.getByText('/归档').waitFor()
  assert.equal(await fallbackCleanup.count(), 0)
  const doneCount = reads.length
  await page.clock.fastForward(31000)
  assert.equal(reads.length, doneCount)
  jobs.push(
    { ...job, id: 'long', name: '过长'.repeat(50) + '.mkv', primaryTargetPath: '/' + 'X'.repeat(100), status: 'attention', message: '检查原任务' },
    { ...job, id: 'cancel', name: '取消.mkv', status: 'cancelled' },
    { ...job, id: 'done', name: '完成.mkv', status: 'completed', cleanupState: 'pending', cleanupMessage: sharedCleanup },
    { ...job, id: 'done2', name: '已归档.mkv', status: 'completed', cleanupState: 'none' },
  )
  jobs.push(jobs.shift())
  Object.assign(job, { status: 'running', executorKind: 'primary' })
  await submit(ed2k)
  await page.getByText('转存处理中，目标目录「/电影」。').waitFor()
  await panel.getByText(/本次提交未显示在当前页，可翻页或刷新核对/).waitFor()
  assert.equal(await panel.locator('li[aria-current=true]').count(), 0)
  assert.equal(await panel.getByRole('listitem').count(), 5)
  await panel.getByText('已取消').waitFor()
  await panel.getByRole('list').getByText('需处理').waitFor()
  await panel.getByText('检查原任务').waitFor()
  await panel.getByRole('listitem').filter({ hasText: '完成.mkv' }).getByText(sharedCleanup, { exact: true }).waitFor()
  assert.equal(await fallbackCleanup.count(), 0)
  assert.equal(await button('重试 / 核对').count(), 1)
  assert.doesNotMatch(await page.locator('#magnet-panel').innerText(), /切换来源|任务号|[a-f0-9]{32}|主账号直下|主账号文件已核验/)
  await layouts(page, panel, 'jobs')
  await button('下一页').click()
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  await panel.locator('h2:focus').waitFor()
  assert.equal(reads.at(-1).offset, '5')
  assert.equal(await panel.getByRole('listitem').count(), 1)
  assert(await button('下一页').isDisabled())
  jobs.unshift(jobs.pop())
  await button('上一页').click()
  await panel.getByText('处理中').waitFor()
  await panel.locator('h2:focus').waitFor()
  assert(await button('上一页').isDisabled())
  // 同批中已接收的任务编号与另一条未决提示必须并存。
  uncertainCount = 1
  await submit(magnet + '\n' + ed2k)
  await checkPending()
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  await returnToRecords()
  await checkPending()
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  await button('刷新').click()
  await checkPending()
  await button('已核对').click()
  await panel.locator('h2:focus').waitFor()
  assert.equal(await pending.count(), 0)
  assert.equal(await page.getByRole('alert').filter({ hasText: '提交结果待核对' }).count(), 0)
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  // 同批重放时按实际未决条数更新，确认提示不影响原请求编号。
  const mixedID = writes.at(-1).body.requestId
  uncertainCount = 2
  await submit(magnet + '\n' + ed2k)
  await panel.getByText('2 条提交结果待核对，请同时查看 115 云下载。').waitFor()
  assert.equal(writes.at(-1).body.requestId, mixedID)
  uncertainCount = 1
  await submit(magnet + '\n' + ed2k)
  await checkPending()
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  assert.equal(writes.at(-1).body.requestId, mixedID)
  // 回执到达时面板已卸载，返回页签后仍应定位最新任务。
  job.id = 'b'.repeat(32)
  let releaseSubmit
  submitGate = new Promise(resolve => { releaseSubmit = resolve })
  const response = page.waitForResponse(res => res.url().endsWith('/cloud-download/tasks'))
  await submit(ed2k)
  await page.locator('#share-tab').click()
  await panel.waitFor({ state: 'detached' })
  releaseSubmit()
  await (await response).finished()
  await Promise.all([refresh(), page.locator('#magnet-tab').click()])
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  assert.equal(await pending.count(), 0)
  await page.locator('#share-tab').click()
  await panel.waitFor({ state: 'detached' })
  const left = reads.length
  await page.waitForTimeout(4200)
  assert.equal(reads.length, left)
}

async function testShareCleanup(page) {
  const share = '/api/admin/p115/ed2k-share'
  const old = { ...job, id: 'old', name: '阻塞任务.mkv', status: 'attention', sourceModule: 'ed2k_strm', message: '需要核验原任务', executorAccountName: '中转小号' }
  const blocker = { ...old, jobId: old.id, canDismiss: true }
  const task = { id: 'batch', revision: 7, status: 'attention', total: 2, readyCount: 1, canRetry: true, canPublishReady: true, canDelete: true, createdAt: '2026-12-01',
    items: [{ id: 'item', relayJobId: 'current', name: '新任务.mkv', status: 'attention', blocker }, { id: 'ready', name: '已就绪.mkv', status: 'ready' }] }
  const tasks = [task, { ...task, id: 'history', status: 'completed', canRetry: false, canPublishReady: false }]
  const queued = { ...job, id: 'queued', name: '排队中的云下载.mkv', status: 'queued', sourceModule: 'cloud_download', message: '等待旧任务核对' }
  jobs.splice(0, jobs.length, old, ...Array.from({ length: 5 }, (_, i) => ({ ...job, id: 'finished' + i, name: '归档' + i, status: 'completed', cleanupState: 'done' })))
  const legacy = Object.assign(jobs.at(-1), { status: 'cancelled', cleanupState: 'none', canRetryCleanup: true, canDelete: false })
  const actions = []
  let conflict = true
  let retryGate
  await page.route('**/api/admin/p115/ed2k-**/**', async route => {
    const req = route.request(), url = new URL(req.url()), path = url.pathname
    if (req.method() === 'GET') {
      if (path === share + '/tasks/batch') return route.fulfill({ json: { task } })
      return route.fallback()
    }
    actions.push(req.method() + ' ' + path + url.search)
    if (path === jobsPath + '/finished4/retry') {
      Object.assign(legacy, { cleanupState: 'pending', canRetryCleanup: false, cleanupMessage: '旧任务等待清理' })
      return route.fulfill({ json: { job: legacy } })
    }
    if (path === jobsPath + '/old/dismiss') {
      Object.assign(old, { status: 'cancelled', cleanupState: 'pending' })
      delete queued.blocker
      return route.fulfill({ json: { job: old } })
    }
    if (path === share + '/tasks/batch/retry') {
      assert.deepEqual(req.postDataJSON(), { revision: 7 })
      if (retryGate) {
        await retryGate
        delete task.items[0].blocker
        return route.fulfill({ status: 409, json: { error: '模拟重试冲突' } })
      }
      task.revision++
      delete task.items[0].blocker
      return route.fulfill({ json: { task } })
    }
    if (path === jobsPath + '/finished4') jobs.pop()
    else if (path === share + '/tasks/history' && conflict) {
      conflict = false
      tasks[1].revision++
      return route.fulfill({ status: 409, json: { error: '模拟版本冲突' } })
    } else if (path.startsWith(share + '/tasks/')) tasks.splice(tasks.findIndex(item => path.endsWith('/' + item.id)), 1)
    else return route.fallback()
    return route.fulfill({ status: 204 })
  })
  await page.route('**/api/admin/p115/ed2k-share?*', route => route.fulfill({ json: { ready: true, tasks, hasMore: false, maxLinks: 100, defaultOutputDir: '' } }))
  await page.goto(origin + '/115/ed2k-share')
  const panel = page.getByRole('region', { name: '近期转存记录' })
  const history = page.getByRole('region', { name: '批次历史' })
  const click = (element, name) => element.getByRole('button', { name, exact: true }).click()
  const dialog = page.getByRole('dialog')
  await panel.getByText(old.name).waitFor()
  assert.equal(await panel.getByRole('button', { name: '全部' }).getAttribute('aria-pressed'), 'true')
  await click(panel, '下一页')
  await panel.getByText('归档4').waitFor()
  assert.equal(await panel.getByRole('button', { name: '重试 / 核对' }).count(), 0)
  assert.equal(await panel.getByRole('button', { name: '删除记录' }).count(), 0)
  await click(panel, '清理临时残留')
  await dialog.getByText(/临时目录与离线记录.*不会重新提交下载/).waitFor()
  await click(dialog, '取消')
  assert.equal(actions.length, 0)
  await click(panel, '清理临时残留')
  await click(dialog, '清理临时残留')
  await panel.getByText('旧任务等待清理').waitFor()
  assert.equal(actions.pop(), 'POST ' + jobsPath + '/finished4/retry')
  assert.equal(await panel.getByRole('button', { name: '删除记录' }).count(), 0)
  Object.assign(legacy, { cleanupState: 'done', canDelete: true })
  await click(panel, '刷新')
  await click(panel, '删除记录')
  await click(dialog, '删除记录')
  await panel.getByText(old.name).waitFor()
  assert.equal(reads.at(-1).offset, '0')
  assert(await panel.locator('h2:focus, header button:focus').count())
  assert.equal(actions.pop(), 'DELETE ' + jobsPath + '/finished4')
  await click(panel, '放弃并清理')
  await dialog.getByText(/不会删除主账号文件/).waitFor()
  await click(dialog, '取消')
  assert.equal(actions.length, 0)
  await click(history, '只分享已就绪 1 条')
  await dialog.getByText(/主账号下本批次创建的分享工作目录移入回收站/).waitFor()
  await dialog.getByText(/自动取消被排除项的未完成中转任务.*临时目录与离线记录.*不会影响主账号的其他文件/).waitFor()
  await click(dialog, '取消')
  await history.getByText('查看明细').first().click()
  await history.getByText(/旧任务阻塞.*ED2K STRM/).waitFor()
  await history.getByText(/目标目录.*中转小号/).waitFor()
  await click(history, '清理旧阻塞并重试')
  await click(dialog, '清理旧阻塞并重试')
  await page.getByText(/当前批次已提交重试/).waitFor()
  assert.deepEqual(actions, ['POST ' + jobsPath + '/old/dismiss', 'POST ' + share + '/tasks/batch/retry'])
  await panel.getByText('已取消').waitFor()
  assert.equal(await history.getByText(/旧任务阻塞/).count(), 0)
  for (const revision of [7, 8]) {
    await click(history, '删除记录')
    await dialog.getByText(/仅删除本条本地历史记录/).waitFor()
    await click(dialog, '删除记录')
    await page.getByText(revision === 7 ? /模拟版本冲突/ : /已删除本地批次记录/).waitFor()
    assert.equal(actions.at(-1), 'DELETE ' + share + '/tasks/history?revision=' + revision)
  }
  await click(history, '放弃并清理')
  await dialog.getByText(/解除关联中转阻塞/).waitFor()
  await click(dialog, '放弃并清理')
  await history.getByText('暂无分享批次').waitFor()
  assert.equal(actions.at(-1), 'DELETE ' + share + '/tasks/batch?revision=8')
  Object.assign(old, { status: 'attention', cleanupState: 'none' })
  await click(panel, '需处理')
  await click(panel, '放弃并清理')
  await click(dialog, '放弃并清理')
  await panel.getByText('当前筛选下暂无转存记录。').waitFor()
  assert.equal(actions.at(-1), 'POST ' + jobsPath + '/old/dismiss')

  // 当前云下载位于第二页，旧任务属于另一来源且不在此筛选结果内。
  Object.assign(old, { status: 'attention', cleanupState: 'none' })
  queued.blocker = { ...blocker, canDismiss: false, primaryTargetPath: '/旧目录' }
  jobs.push({ ...queued, id: 'filler', name: '占位.mkv', status: 'completed', blocker: undefined }, queued)
  await click(panel, '云下载')
  await click(panel, '下一页')
  await panel.getByText(/旧任务阻塞.*ED2K STRM/).waitFor()
  await panel.getByText(/目标目录.*旧目录.*中转小号/).waitFor()
  await panel.getByText(old.message, { exact: true }).waitFor()
  const unlock = '放弃旧阻塞并清理'
  assert.equal(await panel.getByRole('button', { name: unlock }).count(), 0)
  queued.blocker.canDismiss = true
  await click(panel, '刷新')
  await click(panel, unlock)
  await dialog.getByText(/ED2K STRM.*阻塞任务/).waitFor()
  await dialog.getByText(/保留当前排队任务.*不会删除主账号文件/).waitFor()
  const before = actions.length
  await click(dialog, '取消')
  assert.equal(actions.length, before)
  await click(panel, unlock)
  const refreshed = page.waitForResponse(res => new URL(res.url()).pathname === jobsPath)
  await click(dialog, unlock)
  await refreshed
  await panel.getByText(/旧阻塞已解除/).waitFor()
  await panel.getByText(queued.name, { exact: true }).waitFor()
  assert.equal(await panel.getByText(/旧任务阻塞/).count(), 0)
  assert.deepEqual(actions.slice(before), ['POST ' + jobsPath + '/old/dismiss'])
  assert.deepEqual(reads.at(-1), { sourceModule: 'cloud_download', status: '', limit: '5', offset: '5' })
  await panel.locator('h3:focus').filter({ hasText: queued.name }).waitFor()

  // 解锁成功而批次重试冲突时，保持确认按钮互斥，刷新明细后不再重复清理。
  Object.assign(old, { status: 'attention', cleanupState: 'none' })
  task.revision = 7
  task.items[0].blocker = blocker
  tasks.push(task)
  await click(history, '刷新列表')
  await click(history, '查看明细')
  await click(history, '清理旧阻塞并重试')
  let release
  retryGate = new Promise(resolve => { release = resolve })
  const retryStarted = page.waitForRequest(req => req.url().endsWith('/tasks/batch/retry'))
  const count = actions.length
  await click(dialog, '清理旧阻塞并重试')
  await retryStarted
  assert(await dialog.getByRole('button', { name: '处理中…' }).isDisabled())
  assert(await dialog.getByRole('button', { name: '取消' }).isDisabled())
  release()
  await page.getByRole('alert').filter({ hasText: /旧阻塞已解除.*模拟重试冲突/ }).waitFor()
  assert.deepEqual(actions.slice(count), ['POST ' + jobsPath + '/old/dismiss', 'POST ' + share + '/tasks/batch/retry'])
  assert.equal(await history.getByText(/旧任务阻塞/).count(), 0)
  assert(await history.getByRole('button', { name: '重试', exact: true }).isEnabled())
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 960 }, serviceWorkers: 'block', timezoneId: 'Asia/Shanghai' })
    await context.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    await context.route('**/api/**', mock)
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    page.on('pageerror', error => errors.push(error.message))
    page.on('console', message => { if (message.text().includes('[Vue warn]')) errors.push(message.text()) })
    await testPool(page)
    await testCloud(page)
    await testShareCleanup(page)
    assert.deepEqual(errors, [])
    console.log('ED2K 中转回归通过，覆盖小号开关、版本冲突、调度策略、清理重排、单条与混批提交、来源筛选、批次删除、解锁重试、末页回退、轮询及深浅主题 320–1440px 布局。')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
