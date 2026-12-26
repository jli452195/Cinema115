// 所有 API 由浏览器拦截，不连接外部实例、不消耗真实积分。
const assert = require('node:assert/strict')
const path = require('node:path')
const os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const { selectOption } = require('./select-menu-helpers.cjs')
const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const button = (root, name) => root.getByRole('button', { name, exact: true })
const blank = () => ({ configured: false, authMode: 'password', baseUrl: '', username: '', autoLogin: false, hasToken: false, session: { ok: false }, re0: { ok: false } })
const target = { id: 'movies', name: '电影', targetPath: '/电影', targetCID: '123', accountId: 'primary' }
const url = slug => 'https://115cdn.com/s/' + slug + '?password=1234'
const receipt = slug => ({ shareUrl: url(slug), unlockedAt: new Date().toISOString() })
const items = [['paid', 10], ['transfer', 5], ['strm', 8], ['unknown', null], ['free', 0], ['unlocked', null], ['cached', 4]].map(([slug, unlock_points]) => ({
  slug, key: slug, name: '测试资源 ' + slug, pan_type: '115', video_resolution: ['4K'], resource_sources: ['WEB-DL'],
  share_size: '2 GB', subtitle_language: ['简中'], unlock_points, is_unlocked: slug === 'unlocked', validate_status: 'valid',
}))
let config = blank(), nan = true, verifies = 0, tests = [], targets = 0
const errors = [], saves = [], searches = [], unlocks = [], transfers = [], runs = [], links = { cached: receipt('cached') }
async function mock(route) {
  const req = route.request(), endpoint = new URL(req.url()).pathname.replace('/api/admin/', '')
  const input = req.postDataJSON()
  let data = {}, status = 200
  if (endpoint === '/api/auth/me') data = { user: { id: 'mock', username: 'mock', role: 'admin', disabled: false } }
  else if (endpoint === 'nanshare/config' || endpoint === 'nanshare/verify') data = { ...blank(), configured: nan, share: { ok: true } }
  else if (endpoint === 'tgtodrive/config') {
    if (req.method() === 'POST') {
      saves.push(input)
      config = { configured: true, baseUrl: input.baseUrl, authMode: input.authMode, hasToken: input.authMode === 'token', username: input.username || '', autoLogin: !!input.autoLogin,
        session: { ok: true, message: '会话正常' }, re0: { ok: true, message: '授权有效', username: 're0-user', nickname: '测试账号', points: 0, checkedInToday: true } }
    }
    if (req.method() === 'DELETE') config = blank()
    data = config
  } else if (endpoint === 'tgtodrive/verify') { verifies++; data = config }
  else if (endpoint === 'tgtodrive/search-test') { tests.push(input); data = { count: items.length, items } }
  else if (endpoint.includes('/tmdb/detail/') || endpoint.startsWith('tmdb/detail/')) {
    data = { id: 106449, kind: 'tv', title: '凡人修仙传', originalTitle: '凡人修仙传', overview: '', date: '2020-07-25', rating: 8, runtime: 24, episodeCount: 192, genres: [], countries: [], cast: [], seasons: [] }
  } else if (endpoint.endsWith('/emby/media/106449') || endpoint.includes('emby/media/')) data = { media: { state: 'unknown', items: [] } }
  else if (endpoint.includes('recommendations')) data = { items: [], page: 1, totalPages: 1 }
  else if (endpoint.includes('follows/')) data = { subscribed: false, libraryState: 'unknown' }
  else if (endpoint === 'nanshare/search') {
    searches.push(endpoint)
    data = { id: 'nan', items: [items[0]], submissions: {}, transfers: {} }
  } else if (endpoint === 'tgtodrive/search') {
    searches.push(endpoint)
    data = { id: 'drive', items, links, re0Points: 100 }
  } else if (endpoint === 'tgtodrive/unlock') {
    unlocks.push(input)
    links[input.slug] = receipt(input.slug)
    data = { ...links[input.slug], slug: input.slug, cached: false }
  } else if (endpoint === 'p115/share-transfer/targets') {
    targets++
    data = { accountId: target.accountId, profiles: [target] }
  } else if (endpoint === 'p115/share-transfer') {
    transfers.push(input)
    if (transfers.length === 1) { status = 400; data = { error: '模拟转存失败', outcomeUncertain: false } }
    else data = { receipt: { targetPath: target.targetPath, itemCount: 1, acceptedItems: 1 } }
  } else if (endpoint === 'p115/share/automation-config') {
    data = { settings: { accountId: target.accountId, generation: { outputDir: '/strm', baseUrl: 'http://mock' } } }
  } else if (endpoint === 'p115/share/generation-runs') {
    runs.push(input)
    data = { id: input.id, items: [], status: 'queued' }
  } else if (endpoint.startsWith('p115/share/generation-runs/')) {
    const failed = runs.length === 1
    const state = failed ? 'failed' : 'success'
    data = { id: endpoint.split('/').pop(), status: state, items: [{ taskId: 'mock', status: state, error: failed ? '模拟生成失败' : '', result: { count: failed ? 0 : 1, directory: '/strm' } }] }
  } else if (endpoint.includes('notifications')) data = { items: [], unread: 0 }
  await route.fulfill({ status, json: data })
}

async function checkLayout(page) {
  for (const width of [375, 1440]) {
    await page.setViewportSize({ width, height: width === 375 ? 812 : 900 })
    for (const dark of [true, false]) {
      const overflow = await page.evaluate(async dark => {
        document.documentElement.classList.toggle('dark', dark)
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
        return [document.documentElement, ...document.querySelectorAll('.settings-card, dialog[open], .re0-body, .re0-resource, .re0-providers')]
          .filter(el => el.scrollWidth > el.clientWidth).map(el => [el.className, el.scrollWidth, el.clientWidth])
      }, dark)
      assert.deepEqual(overflow, [], `${width}px ${dark ? '深色' : '浅色'}主题溢出 ${JSON.stringify(overflow)}`)
    }
  }
}

async function testConfig(page) {
  await page.goto(origin + '/nanshare')
  await page.getByRole('heading', { name: 'NanShare 账号' }).waitFor()
  const card = page.getByRole('region', { name: 'TgtoDrive（RE0）' })
  const address = card.getByLabel('TgtoDrive 地址')
  const baseUrl = 'http://mock.local:12366'
  await address.fill(baseUrl)
  await card.getByLabel('管理账号').fill('admin')
  const password = card.getByLabel('管理密码')
  await password.fill('test-password')
  await button(card, '保存并验证').click()
  await card.getByText('0 · 今日已签到').waitFor()
  await card.getByText('测试账号 · re0-user').waitFor()
  assert.deepEqual(saves[0], { baseUrl, authMode: 'password', username: 'admin', password: 'test-password', autoLogin: true })
  assert.equal(await password.inputValue(), '')
  assert.equal(await password.evaluate(el => el.required), false)
  await card.getByLabel('管理账号').fill('another')
  assert.equal(await password.evaluate(el => el.required), true)
  await card.getByLabel('管理账号').fill('admin')
  await button(card, '重新检测').click()
  await selectOption(card.getByLabel('影视类型', { exact: true }), 'movie')
  await card.getByLabel('TMDB 编号').fill('123')
  await button(card, '测试搜索').click()
  await card.getByText('电影 123，命中 7 条资源。').waitFor()
  assert.deepEqual(tests, [{ kind: 'movie', tmdbId: 123 }])
  assert.equal(verifies, 1)
  await button(card, 'OpenAPI 令牌').click()
  const token = card.getByLabel('Bearer Token')
  await token.fill('test-token')
  await button(card, '保存并验证').click()
  await card.getByPlaceholder('留空保留原令牌').waitFor()
  assert.deepEqual(saves[1], { baseUrl, authMode: 'token', token: 'test-token' })
  assert.equal(await token.inputValue(), '')
  await address.fill('http://other.local')
  assert.equal(await token.evaluate(el => el.required), true)
  await address.fill(baseUrl)
  await checkLayout(page)
  await button(card, '清空配置').click()
  await button(card, '确认清空').click()
  await card.getByText('未配置', { exact: true }).waitFor()
  assert.equal(config.configured, false)
  await button(card, 'OpenAPI 令牌').click()
  await address.fill(baseUrl)
  await token.fill('test-token')
  await button(card, '保存并验证').click()
  await card.getByPlaceholder('留空保留原令牌').waitFor()
  await page.goto(origin + '/resources')
  await page.getByText('已配置来源：NanShare · TgtoDrive').waitFor()
}

async function testSearch(page) {
  await page.goto(origin + '/tv/106449')
  const open = () => button(page, 'RE0 搜索').click()
  const dialog = page.getByRole('dialog', { name: 'RE0 资源搜索' })
  const row = slug => dialog.locator('[data-resource-slug="' + slug + '"]')
  const toasts = page.locator('[data-sonner-toaster] [data-sonner-toast]')
  const height = el => el.evaluate(node => node.getBoundingClientRect().height)
  const assertStableHeight = async (el, expected, stage) => {
    const actual = await height(el)
    assert.ok(Math.abs(actual - expected) <= 1, `${stage}不应撑高资源卡片（期望 ${expected}，实际 ${actual}）`)
  }
  await open()
  await button(dialog, '一键转存').waitFor()
  assert.deepEqual(searches, ['nanshare/search'])
  assert.equal(targets, 0)
  await button(dialog, 'TgtoDrive').click()
  await dialog.getByText('RE0 积分 100', { exact: false }).waitFor()
  await button(row('cached'), '复制 115 链接').waitFor()
  assert.deepEqual(searches, ['nanshare/search', 'tgtodrive/search'])
  await button(dialog, '关闭 RE0 搜索').click()
  await open()
  await button(row('paid'), '获取 115 链接').waitFor()
  assert.deepEqual(searches, ['nanshare/search', 'tgtodrive/search', 'tgtodrive/search'])
  const unknown = row('unknown')
  const unknownHeight = await height(unknown)
  await button(unknown, '获取 115 链接').click()
  await unknown.getByText('所需 RE0 积分未知', { exact: false }).waitFor()
  await assertStableHeight(unknown, unknownHeight, '未知积分原地确认')
  assert.equal(unlocks.length, 0)
  await button(unknown, '确认解锁').click()
  await page.waitForFunction(expected => window.copied === expected, url('unknown'))
  await assertStableHeight(unknown, unknownHeight, '未知积分解锁并复制后')
  assert.deepEqual(unlocks[0], { requestId: unlocks[0].requestId, searchId: 'drive', slug: 'unknown', confirmPaid: true })
  await button(row('cached'), '复制 115 链接').click()
  await page.waitForFunction(expected => window.copied === expected, url('cached'))
  const paid = row('paid')
  const paidHeight = await height(paid)
  await button(paid, '获取 115 链接').click()
  await paid.getByText('预计消耗 10 RE0 积分 · 仅复制链接').waitFor()
  await assertStableHeight(paid, paidHeight, '扣分原地确认')
  await checkLayout(page)
  await button(paid, '取消').click()
  await assertStableHeight(paid, paidHeight, '取消原地确认')
  assert.equal(unlocks.length, 1)
  await button(paid, '获取 115 链接').click()
  await button(paid, '确认解锁').click()
  await page.waitForFunction(expected => window.copied === expected, url('paid'))
  await assertStableHeight(paid, paidHeight, '扣分解锁并复制后')
  assert.equal(await dialog.locator('details.drive-link').count(), 0, '解锁后不应在卡片内插入折叠链接区')
  assert.match(unlocks[1].requestId, /^[a-f0-9]{32}$/)
  assert.deepEqual(unlocks[1], { requestId: unlocks[1].requestId, searchId: 'drive', slug: 'paid', confirmPaid: true, expectedPoints: 10 })
  await button(paid, '复制 115 链接').click()
  await button(paid, '转存到 115').click()
  await button(paid, '重试转存').waitFor()
  await assertStableHeight(paid, paidHeight, '转存失败后')
  await button(paid, '重试转存').click()
  await button(paid, '已转存').waitFor()
  await assertStableHeight(paid, paidHeight, '转存成功后')
  assert.deepEqual(transfers, [1, 2].map(() => ({ target, url: url('paid') })))
  await button(paid, '生成 STRM').click()
  await toasts.filter({ hasText: /模拟生成失败/ }).waitFor()
  await assertStableHeight(paid, paidHeight, 'STRM 生成失败后')
  await button(paid, '生成 STRM').click()
  await button(paid, '已生成 STRM').waitFor()
  await assertStableHeight(paid, paidHeight, 'STRM 生成成功后')
  assert.deepEqual(runs.map(run => run.inputs[0].url), [url('paid'), url('paid')])
  assert.equal(unlocks.length, 2)
  await checkLayout(page)
  for (const [slug, action, cost, expectHint] of [['transfer', '转存到 115', 5, '转存到 /电影'], ['strm', '生成 STRM', 8, '生成 STRM']]) {
    const count = unlocks.length
    const card = row(slug)
    const before = await height(card)
    await button(card, action).click()
    await card.getByText(expectHint, { exact: false }).waitFor()
    await assertStableHeight(card, before, `${slug} 原地确认`)
    assert.equal(unlocks.length, count)
    await button(card, '确认解锁').click()
    await button(card, slug === 'transfer' ? '已转存' : '已生成 STRM').waitFor()
    await assertStableHeight(card, before, `${slug} 完成后`)
    assert.equal(unlocks.at(-1).expectedPoints, cost)
    assert.equal(unlocks.at(-1).confirmPaid, true)
  }
  for (const slug of ['free', 'unlocked']) {
    await button(row(slug), '获取 115 链接').click()
    await button(row(slug), '复制 115 链接').waitFor()
    assert.equal(unlocks.at(-1).confirmPaid, false)
  }
  assert.equal(unlocks.length, 6)
  assert(!/test-token|test-password|115cdn/.test(await page.evaluate(() => JSON.stringify(localStorage))))
  await button(dialog, 'NanShare').click()
  await button(dialog, '一键转存').waitFor()
  assert.equal(await dialog.locator('details').count(), 0)
  nan = false
  await page.reload()
  await open()
  await button(row('paid'), '复制 115 链接').waitFor()
  assert.equal(await button(dialog, 'NanShare').count(), 0)
  assert.equal(await button(dialog, 'TgtoDrive').count(), 0)
  config = blank()
  await page.reload()
  await page.locator('h1').filter({ hasText: '凡人修仙传' }).waitFor()
  assert.equal(await button(page, 'RE0 搜索').count(), 0)
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: 'block' })
    page.setDefaultTimeout(10000)
    page.on('pageerror', error => errors.push(error.message))
    await page.addInitScript(() => {
      localStorage.setItem('admin_token', 'mock')
      Object.defineProperty(navigator, 'clipboard', { value: { writeText: async text => { window.copied = text } } })
    })
    await page.route('**/api/**', mock)
    await testConfig(page)
    await testSearch(page)
    assert.deepEqual(errors, [])
    console.log('TgtoDrive RE0 回归通过，覆盖双鉴权、来源切换、积分确认、缓存复用、原生转存与 STRM 重试、1440px 和 375px 深浅主题。')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
