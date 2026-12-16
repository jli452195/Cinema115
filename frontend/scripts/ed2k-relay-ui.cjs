// 所有接口均使用隔离的模拟数据，不连接真实网盘。
const assert = require('node:assert/strict')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const { selectOption, inputValue } = require('./select-menu-helpers.cjs')

const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const poolPath = '/api/admin/member-playback/pool'
const jobsPath = '/api/admin/p115/ed2k-relay/jobs'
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
const job = { id: 'one', sourceModule: 'cloud_download', name: '测试影片.mkv', size: 1073741824, primaryTargetPath: '/电影', status: 'queued', message: '等待选择账号', executorKind: '' }
const jobs = []
const writes = [], reads = [], errors = []
let failRetry = true, failSwitch = false
const gatewayErrors = [504, 502, 503, 500]
let switchGate, retryGate, interruptBatch = false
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
    reads.push(query)
    const filtered = jobs.filter(j => !query.sourceModule || j.sourceModule === query.sourceModule)
    json = { jobs: filtered.slice(+query.offset, +query.offset + +query.limit), hasMore: filtered.length > +query.offset + +query.limit }
  } else if (p === jobsPath + '/two/retry' && post) {
    await retryGate
    if (failRetry) { failRetry = false; status = 409; json = { error: '请核对原任务' } }
    else json = { job: Object.assign(jobs[1], { status: 'completed', message: '已确认交付', cleanupState: 'pending' }) }
  }
  await route.fulfill({ status, json })
}

async function layouts(page, section, prefix) {
  for (const width of [1440, 1024, 768, 390, 320]) {
    await page.setViewportSize({ width, height: 960 })
    for (const dark of [false, true]) {
      await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), prefix + ' 页面溢出 ' + width)
      assert(await section.evaluate(el => el.scrollWidth <= el.clientWidth + 1), prefix + ' 面板溢出 ' + width)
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
  await pool.getByText('余量 1,200').waitFor()
  await pool.getByText('冷却中').waitFor()
  const columns = await pool.locator('.account-line').evaluateAll(lines => lines.map(line => [...line.children].map(cell => cell.getBoundingClientRect().left)))
  assert.equal(columns[0].length, 6)
  for (const row of columns.slice(1)) assert.deepEqual(row, columns[0])
  const toggle = async index => {
    await switches.nth(index).focus()
    await page.keyboard.press('Space')
  }
  let releaseSwitch
  switchGate = new Promise(resolve => { releaseSwitch = resolve })
  await toggle(0)
  await pool.locator('input[role=switch][aria-busy=true]:focus').waitFor({ state: 'attached' })
  await page.keyboard.press('Space')
  releaseSwitch()
  await pool.getByText('已开启 ED2K 离线中转').waitFor()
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
  await page.goto(origin + '/115/cloud-download')
  const panel = page.getByRole('region', { name: 'ED2K 中转进度' })
  const button = name => panel.getByRole('button', { name, exact: true })
  const submit = async text => {
    await page.locator('#magnet-panel textarea').fill(text)
    await page.getByRole('button', { name: '提交', exact: true }).click()
  }
  await panel.getByText(/暂无云转存中转记录/).waitFor()
  assert.deepEqual(reads.at(-1), { sourceModule: 'cloud_download', status: '', limit: '20', offset: '0' })
  assert.equal(await panel.getByRole('link').getAttribute('href'), '/helper115#pool')
  const refresh = () => page.waitForResponse(response => new URL(response.url()).pathname === jobsPath)
  const firstRead = refresh()
  await submit(ed2k)
  await page.getByText(/已移除这条链接/).waitFor()
  await firstRead
  const original = writes.at(-1).body.requestId
  for (const status of [...gatewayErrors]) {
    const read = refresh()
    const count = writes.length
    await submit(ed2k)
    await read
    await page.getByRole('alert').filter({ hasText: /尚未确认.*已移除.*ED2K 中转进度.*115 云下载/ }).waitFor()
    assert.equal(writes.length, count + 1)
    assert.equal(writes.at(-1).body.requestId, original, '代理 JSON ' + status + ' 后应保留原请求编号')
    assert.equal(await page.locator('#magnet-panel textarea').inputValue(), '')
  }
  await submit(magnet)
  await page.getByText('已提交 1 条（/电影）').waitFor()
  await submit('  ' + ed2k + '\n')
  await page.getByText('ED2K 中转排队中，目标目录「/电影」。任务号 one。').waitFor()
  await panel.getByText('排队中', { exact: true }).waitFor()
  assert.equal(writes.at(-1).body.requestId, original)
  await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  const input = page.locator('#magnet-panel textarea')
  interruptBatch = true
  const interruptedRead = refresh()
  await submit(magnet + '\n' + ed2k)
  await page.getByRole('alert').filter({ hasText: /1 条提交结果待核对.*ED2K 中转进度.*115 云下载/ }).waitFor()
  await interruptedRead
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
  await page.getByText('已提交 2 条（其中 1 条已加入 ED2K 中转队列）').waitFor()
  assert.equal(writes.at(-1).body.requestId, batchID)
  await panel.locator('li[aria-current=true]').getByText('失败文件.mkv').waitFor()
  await panel.getByText('中转中').waitFor()
  await panel.getByText('1 GiB').first().waitFor()
  await panel.getByText(/小号中转.*共享小号 1/).waitFor()
  await panel.getByText('主账号直下').waitFor()
  assert.equal(await button('重试 / 核对').count(), 1)
  let releaseRetry
  retryGate = new Promise(resolve => { releaseRetry = resolve })
  await button('重试 / 核对').click()
  await button('核对中…').waitFor()
  job.status = 'completed'
  await submit(ed2k)
  await page.getByText('ED2K 中转已交付至「/电影」。任务号 one，小号中转。').waitFor()
  releaseRetry()
  const issue = panel.getByRole('alert').filter({ hasText: /失败文件.mkv.*two.*请核对原任务/ })
  await issue.waitFor()
  for (const [state, text] of [['failed', 'ED2K 中转失败'], ['attention', 'ED2K 中转需处理'], ['completed', 'ED2K 中转已交付至']]) {
    job.status = state
    const read = refresh()
    await submit(ed2k)
    await page.getByRole(state === 'completed' ? 'status' : 'alert').filter({ hasText: text }).waitFor()
    await read
    await issue.waitFor()
    await panel.locator('li[aria-current=true]').getByText(job.name).waitFor()
  }
  await button('重试 / 核对').click()
  await panel.getByText('清理临时目录中').waitFor()
  await issue.waitFor({ state: 'detached' })
  await panel.locator('h3:focus').filter({ hasText: '失败文件.mkv' }).waitFor()
  assert.equal(await button('重试 / 核对').count(), 0)
  Object.assign(job, { status: 'completed', message: '已交付第一条' })
  await button('刷新').click()
  await panel.getByText('已交付第一条').waitFor()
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
  jobs[1].message = '页面恢复后刷新'
  await hide(false)
  await panel.getByText('页面恢复后刷新').waitFor({ timeout: 2000 })
  Object.assign(jobs[1], { cleanupState: 'done', message: '清理已完成' })
  await panel.getByText('清理已完成').waitFor({ timeout: 6500 })
  const doneCount = reads.length
  await page.waitForTimeout(4200)
  assert.equal(reads.length, doneCount)
  await button('ED2K 分享').click()
  await panel.getByText('零额度秒传').waitFor()
  await panel.getByText(/请核对临时目录/).waitFor()
  const lowFrequency = reads.length
  await page.clock.fastForward(25000)
  assert.equal(reads.length, lowFrequency)
  jobs[2].message = '清理异常低频核对'
  await page.clock.fastForward(5100)
  await panel.getByText('清理异常低频核对').waitFor({ timeout: 2000 })
  await hide(true)
  jobs[2].message = '清理异常恢复可见'
  await hide(false)
  await panel.getByText('清理异常恢复可见').waitFor({ timeout: 2000 })
  assert.equal(await button('重试 / 核对').count(), 1)
  await button('ED2K STRM').click()
  await panel.getByText('需处理').waitFor()
  assert.equal(reads.at(-1).sourceModule, 'ed2k_strm')
  await button('全部').click()
  await panel.getByText('分享文件.mkv').waitFor()
  assert.equal(reads.at(-1).sourceModule, '')
  assert.equal(await panel.getByRole('listitem').count(), 4)
  await layouts(page, panel, 'jobs')
  for (let i = 5; i <= 21; i++) jobs.push({ ...job, id: String(i), name: '电影' + i + '.mkv' })
  // 旧任务重放时可能已排在第二页，首屏仍要提供任务号以供核对。
  jobs.push(jobs.shift())
  Object.assign(job, { status: 'running', executorKind: 'primary' })
  await submit(ed2k)
  await page.getByText('ED2K 中转处理中，目标目录「/电影」。任务号 one，主账号直下。').waitFor()
  await panel.getByText(/任务号 one 未显示在当前页/).waitFor()
  assert.equal(await panel.locator('li[aria-current=true]').count(), 0)
  await button('下一页').click()
  await panel.locator('li[aria-current=true]').getByText('任务号 one').waitFor()
  await panel.locator('h2:focus').waitFor()
  assert.equal(reads.at(-1).offset, '20')
  assert(await button('下一页').isDisabled())
  jobs.unshift(jobs.pop())
  await button('上一页').click()
  await panel.getByText('中转中').waitFor()
  await panel.locator('h2:focus').waitFor()
  assert(await button('上一页').isDisabled())
  await page.locator('#share-tab').click()
  await panel.waitFor({ state: 'detached' })
  const left = reads.length
  await page.waitForTimeout(4200)
  assert.equal(reads.length, left)
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 960 }, serviceWorkers: 'block' })
    await context.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    await context.route('**/api/**', mock)
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    page.on('pageerror', error => errors.push(error.message))
    page.on('console', message => { if (message.text().includes('[Vue warn]')) errors.push(message.text()) })
    await testPool(page)
    await testCloud(page)
    assert.deepEqual(errors, [])
    console.log('ED2K 中转回归通过，覆盖小号开关、版本冲突、调度策略、单条与混批提交、来源、重试、分页、轮询及深浅主题 320–1440px 布局。')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
