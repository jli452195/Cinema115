const path = require('node:path'), os = require('node:os'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
 const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
 try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 1000 }, serviceWorkers: 'block' })
  await page.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
  let policy = { mode: 'heartbeat_takeover', silenceSeconds: 60 }, failRead = true, failWrite = false
  const writes = [], errors = []
  page.on('pageerror', e => errors.push(e.message))
  let expectedErrors = 0
  page.on('console', e => {
   if (e.type() !== 'error' && !e.text().includes('[Vue warn]')) return
   if (expectedErrors && e.location().url.endsWith('/device-policy') && e.text().startsWith('Failed to load resource:') && e.text().includes('500')) {
    expectedErrors--
    return
   }
   errors.push(e.text())
  })
  await page.route('**/api/**', async route => {
   const req = route.request(), p = new URL(req.url()).pathname
   let data = {}, status = 200
   if (p === '/api/auth/me') data = { user: { id: 'admin', username: 'admin', role: 'admin' } }
   else if (p.endsWith('/device-policy')) {
    if (req.method() === 'POST') { writes.push(req.postDataJSON()); if (failWrite) { status = 500; data = { error: '模拟保存失败' } } else { policy = req.postDataJSON(); data = policy } }
    else if (failRead) { status = 500; data = { error: '模拟读取失败' } } else data = policy
   } else if (p === '/api/admin/emby/config') {
    data = { configured: true, url: 'http://emby', libraryIds: [] }
   } else if (p.endsWith('/proxy')) data = { config: { enabled: false, port: 8097, url: 'http://emby', accountId: '', directLinkCacheMinutes: 9 }, listening: false }
   else if (p.endsWith('/instant-upload')) data = { config: {}, records: [], running: false }
   else if (p.endsWith('/playback-cache/users')) data = { users: [], members: [] }
   else if (p.endsWith('/playback-sessions')) data = { sessions: [], devicePolicy: policy }
   else if (p.endsWith('/accounts')) data = { accounts: [] }
   else data = { members: [], settings: { enabled: true, libraryIds: [], allowDownload: false }, proxy: { listening: true } }
   if (status === 500) expectedErrors++
   await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
  })
  const url = (process.env.CINEMA_URL || 'http://127.0.0.1:5173') + '/emby/proxy'
  await page.goto(url)
  page.setDefaultTimeout(8000)
  const save = page.getByRole('button', { name: '保存策略', exact: true })
  await page.getByText('模拟读取失败', { exact: false }).waitFor()
  assert.equal(await save.count(), 0)
  failRead = false; await page.getByRole('button', { name: '重试读取', exact: true }).click()
  const seconds = page.getByLabel('心跳静默时间（秒）', { exact: true })
  await seconds.waitFor(); assert.equal(await seconds.inputValue(), '60')
  assert.equal(await save.count(), 0)
  assert(await seconds.evaluate(el => document.getElementById(el.getAttribute('aria-describedby')).textContent.includes('30 至 180 秒')))
  const rules = page.locator('.proxy-rule-drawer')
  assert(await rules.isHidden())
  await page.getByRole('button', { name: '接替规则' }).click()
  await rules.getByText('默认 60 秒，可设为 30 至 180 秒。', { exact: false }).waitFor()
  await page.getByText(/逻辑名额不代表真实视频连接数/).waitFor()
  await page.getByRole('button', { name: '收起规则' }).click()
  await rules.waitFor({ state: 'hidden' })
  const refresh = async () => {
   const button = page.getByRole('button', { name: '刷新状态' })
   await button.click()
   await button.and(page.locator(':enabled')).waitFor()
  }
  policy.silenceSeconds = 70
  await refresh()
  assert.equal(await seconds.inputValue(), '70')
  await seconds.fill('75')
  assert(await page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))))
  policy.silenceSeconds = 60
  await refresh()
  assert.equal(await seconds.inputValue(), '75')
  await page.getByRole('button', { name: '还原' }).click()
  await refresh()
  assert.equal(await seconds.inputValue(), '60')
  for (const invalid of ['29', '181']) { await seconds.fill(invalid); await save.click(); assert.equal(await seconds.evaluate(el => el.validity.valid), false) }
  assert.equal(writes.length, 0)
  failWrite = true; await seconds.fill('30'); await save.click()
  await page.getByText('模拟保存失败', { exact: true }).waitFor()
  assert.equal(await seconds.inputValue(), '30'); assert.equal(policy.silenceSeconds, 60)
  failWrite = false
  for (const value of ['30', '180', '60']) {
   await seconds.fill(value)
   await Promise.all([page.waitForResponse(r => r.url().endsWith('/device-policy') && r.request().method() === 'POST'), save.click()])
   await page.reload(); await seconds.waitFor(); assert.equal(await seconds.inputValue(), value)
  }
  const heartbeat = page.getByRole('button', { name: '单设备心跳熔断', exact: true })
  const parallel = page.getByRole('button', { name: '多设备并行', exact: true })
  const restore = page.getByRole('button', { name: '还原', exact: true })
  const beforeRestore = writes.length
  async function chooseParallel() {
   await heartbeat.focus()
   await page.keyboard.press('ArrowLeft')
   assert(await parallel.evaluate(el => el === document.activeElement))
   assert.equal(await heartbeat.getAttribute('aria-pressed'), 'true')
   assert.equal(await parallel.getAttribute('aria-pressed'), 'false')
   assert(await seconds.isVisible())
   await page.keyboard.press('Enter')
   assert.equal(await parallel.getAttribute('aria-pressed'), 'true')
   assert.equal(await seconds.count(), 0)
   assert.equal(writes.length, beforeRestore)
  }
  await seconds.fill('90')
  await chooseParallel()
  await restore.click()
  assert.equal(await heartbeat.getAttribute('aria-pressed'), 'true')
  assert.equal(await seconds.inputValue(), '60')
  assert.equal(await restore.count(), 0)
  assert.equal(writes.length, beforeRestore)
  await chooseParallel()
  for (const target of [heartbeat, restore, save]) {
   await page.keyboard.press('Tab')
   assert(await target.evaluate(el => el === document.activeElement))
  }
  await page.keyboard.press('Enter')
  await page.getByText('设备策略已保存，对后续取链请求生效。', { exact: true }).waitFor()
  assert.deepEqual(writes.slice(beforeRestore), [{ mode: 'parallel', silenceSeconds: 60 }])
  await page.reload(); await page.getByText('已同步', { exact: true }).waitFor(); assert.equal(await seconds.count(), 0)
  assert.equal(policy.mode, 'parallel')
  await page.getByText(/各设备独立占位，关联账号共用同一池分配/).waitFor()
  await heartbeat.click()
  await seconds.fill('29')
  await parallel.click()
  assert.equal(await save.count(), 0)
  await heartbeat.click()
  await seconds.fill('90')
  await page.getByRole('button', { name: '接替规则' }).click()
  await rules.waitFor()
  for (const width of [375, 1440]) for (const dark of [false, true]) {
   await page.setViewportSize({ width, height: width === 375 ? 812 : 960 })
   await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
   await page.waitForFunction(() => [document.documentElement, ...document.querySelectorAll('.proxy-strip,.proxy-rule-drawer')].every(el => el.scrollWidth <= el.clientWidth))
  }
  assert.equal(expectedErrors, 0)
  assert.deepEqual(errors, [])
  console.log('Device policy mocked UI passed: read/write failures, 30/60/180, invalid bounds, mode switch, reload persistence, mobile')
 } finally { await browser.close() }
})().catch(e => { console.error(e); process.exitCode = 1 })
