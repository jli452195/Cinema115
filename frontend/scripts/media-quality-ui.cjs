// 接口全部由浏览器拦截，不访问真实 Emby 或网盘。
const assert = require('node:assert/strict')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const { selectOption } = require('./select-menu-helpers.cjs')
const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const base = '/api/admin/media-quality'
const dimensions = [
  ['resolution', '分辨率', 5, [['2160p', '2160p', 10], ['1080p', '1080p', 8]]],
  ['source', '片源', 5, [['remux', 'REMUX', 10], ['bluray', 'BluRay', 9], ['bdrip', 'BDRip', 8], ['bd', 'BD（形式未标）', 8], ['webdl', 'WEB-DL', 7], ['webrip', 'WEBRip', 5], ['hdtv', 'HDTV', 4], ['dvdrip', 'DVDRip', 3]]],
  ['videoCodec', '视频编码', 2, [['hevc', 'HEVC', 8], ['h264', 'H.264', 6]]],
  ['bitDepth', '位深', 1, [['10bit', '10 bit', 6]]],
  ['audio', '音轨', 2, [['mandarin', '国语音轨', 4]]],
  ['subtitles', '字幕', 2, [['zh-styled-ass', '中文 ASS 特效字幕', 10]]],
  ['fileSize', '文件大小', 2, [['low', '偏小', -4]]],
  ['videoBitrate', '视频码率', 2, [['standard', '标准', 0]]],
]
const catalog = dimensions.map(([id, label, , items]) => ({ id, label, items: items.map(([id, label]) => ({ id, label })) }))
const groups = dimensions.map(([id, , weight, items]) => ({ id, weight, items: items.map(([id, , points]) => ({ id, points })) }))
const slots = ['dv', 'hdr', 'sdr'].map(id => ({ id, capacity: 1 }))
const rules = slots.map((slot, i) => ({ ...slot, label: ['杜比视界', '高动态范围', '标准动态范围'][i], match: { dynamicRanges: [slot.id] }, enabled: true }))
const defaults = { groups, slots, retention: { mode: 'slots', slots: rules, priorities: rules, fallbackEnabled: true, preserve: ['zh'] } }
let policy = structuredClone(defaults), revision = 5, conflict = false
const saves = [], previews = [], errors = []
async function mock(route) {
  const req = route.request(), url = new URL(req.url()).pathname
  let json = {}
  if (url === '/api/auth/me') json = { user: { id: 'admin', username: 'admin', role: 'admin' } }
  else if (url.includes('/notifications')) json = { items: [], unread: 0 }
  else if (url === base) {
    if (req.method() === 'PUT') {
      const data = req.postDataJSON()
      saves.push(data)
      if (conflict) {
        conflict = false
        revision++
        policy.retention.allowedRanges = ['dv']
        return route.fulfill({ status: 409, json: { error: '版本冲突' } })
      }
      policy = data.policy
      revision++
    }
    json = { revision, policy, defaults, catalog }
  } else if (url === base + '/preview') {
    const body = req.postDataJSON()
    previews.push(body)
    const candidates = body.candidates.map((entry, index) => ({
      ...entry, score: 50 - index, status: 'ranked', slotId: 'dv', dynamicRange: 'dv', unknown: [], conflicts: [],
      breakdown: [{ groupId: 'source', itemId: 'remux', points: 10, weight: 5, score: 50 }],
    }))
    json = { revision: String(revision), mode: 'slots', candidates, libraryStatus: body.work ? 'empty' : undefined,
      slots: [{ id: 'dv', label: '杜比视界', status: 'selected', candidateIds: [candidates[0].id], rankedCandidateIds: candidates.map(c => c.id) }] }
  } else if (url === '/api/admin/p115/share/files') {
    json = { count: 1, offset: 0, files: [{ id: '1', name: 'Dune.2160p.mkv', size: 10485760, directory: false }] }
  }
  await route.fulfill({ json })
}

const sizes = [[1440, 900], [768, 1024], [375, 812], [390, 844]]
const button = (scope, name) => scope.getByRole('button', { name, exact: true })
const pressed = async (scope, name) => assert.equal(await button(scope, name).getAttribute('aria-pressed'), 'true', name)
const settle = page => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
async function capture(page, name) {
  if (process.env.SCREENSHOT_DIR) await page.screenshot({ path: path.join(process.env.SCREENSHOT_DIR, name + '.png'), fullPage: true })
}

async function checkLayout(page, width, height, dark) {
  const name = width + '-' + (dark ? 'dark' : 'light')
  await page.setViewportSize({ width, height })
  await page.evaluate(dark => { document.documentElement.classList.toggle('dark', dark); window.scrollTo(0, 0) }, dark)
  await settle(page)
  // 侧栏切换会触发尺寸观察器重排，等分段控件的选中指示器跟随到位。
  await page.waitForFunction(() => [...document.querySelectorAll('.mq-head nav')].every(nav => {
    const selected = nav.querySelector('[aria-pressed=true]')
    const indicator = nav.querySelector('.segmented-control-indicator')
    return selected.offsetLeft === indicator.offsetLeft && selected.offsetWidth === indicator.offsetWidth
  }))
  const layout = await page.evaluate(() => {
    const zero = document.querySelector('.muted .weight-number')
    const range = document.createRange()
    range.selectNodeContents(zero)
    return {
      overflow: document.documentElement.scrollWidth - innerWidth,
      clipped: [...document.querySelectorAll('.mq-toolbar,.mq-panel,.mq-head nav,.weight-row,.tier-grid,.rule-row,.guard')].filter(el => el.scrollWidth > el.clientWidth).map(el => el.className),
      zero: zero.innerText, lines: range.getClientRects().length,
      singleLineCapacity: [...document.querySelectorAll('.capacity .select-menu-label')].every(el => {
        range.selectNodeContents(el)
        return range.getClientRects().length === 1
      }),
      buttonHeight: Math.min(...[...document.querySelectorAll('.mq-actions button')].map(el => el.offsetHeight)),
      fontSize: getComputedStyle(document.querySelector('.tier input')).fontSize,
      columns: getComputedStyle(document.querySelector('.tier-grid')).gridTemplateColumns.split(' ').length,
      sliders: document.querySelectorAll('.dimension .icon-tile svg').length,
    }
  })
  assert(layout.overflow <= 0, name + ' 页面溢出')
  assert.deepEqual(layout.clipped, [], name + ' 控件溢出')
  assert.equal(layout.zero, '不计分')
  assert.equal(layout.lines, 1)
  assert(layout.singleLineCapacity, name + ' 保留份数换行')
  assert.equal(layout.sliders, 8)
  assert.equal(layout.columns, width < 640 ? 1 : 2)
  if (width < 640) {
    assert(layout.buttonHeight >= 40)
    assert.equal(layout.fontSize, '16px')
  }
  await capture(page, name)
}

async function testEditor(page) {
  const save = button(page, '保存配置')
  await page.getByText('当前侧重：分辨率 · 片源').waitFor()
  assert(await save.isDisabled())
  await pressed(page, '画质优先')
  await button(page, '均衡实用').click()
  assert.equal(await page.getByRole('slider', { name: '文件大小权重' }).inputValue(), '0')
  await button(page, '国语中字优先').click()
  await page.getByText('当前侧重：音轨 · 字幕').waitFor()
  await button(page, '细调音轨').click()
  assert.equal(await page.getByLabel('音轨 国语音轨 基础分').inputValue(), '10')
  await button(page, '细调片源').click()
  await page.getByLabel('音轨 国语音轨 基础分').waitFor({ state: 'detached' })
  const slider = page.getByRole('slider', { name: '片源权重' })
  const box = await slider.boundingBox()
  await page.mouse.move(box.x + 8 + (box.width - 16) * .3, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2, { steps: 5 })
  await page.mouse.up()
  assert.equal(await slider.inputValue(), '5')
  await pressed(page, '自定义')
  const score = page.getByLabel('片源 REMUX 基础分')
  const tier = page.locator('.tier').filter({ has: score })
  await tier.getByText('+50').waitFor()
  await score.fill('101')
  assert.equal(await score.getAttribute('aria-invalid'), 'true')
  assert(await save.isDisabled())
  await score.fill('-2')
  await tier.getByText('-10', { exact: true }).waitFor()
  await slider.press('ArrowLeft')
  await tier.getByText('-8', { exact: true }).waitFor()
  await slider.press('ArrowRight')
  await score.fill('10')
  assert(await save.isEnabled())
  for (const [width, height] of sizes) {
    for (const dark of [false, true]) await checkLayout(page, width, height, dark)
  }
}

// 走浏览器触摸事件，确认横拖滑块不会触发工作区的左右滑动换页。
async function testTouch(page) {
  const session = await page.context().newCDPSession(page)
  const slider = page.getByRole('slider', { name: '分辨率权重' })
  for (const [width, height] of sizes.slice(2)) {
    await page.setViewportSize({ width, height })
    await button(page, '画质优先').click()
    await settle(page)
    const box = await slider.boundingBox()
    const drag = (type, x) => session.send('Input.dispatchTouchEvent', {
      type, touchPoints: type === 'touchEnd' ? [] : [{ x: box.x + 8 + x * (box.width - 16), y: box.y + box.height / 2 }],
    })
    await drag('touchStart', .5)
    for (const point of [.4, .3, .2, .1, 0]) await drag('touchMove', point)
    await drag('touchEnd')
    assert.equal(await slider.inputValue(), '0')
    await pressed(page, '自定义')
    assert.equal(new URL(page.url()).pathname, '/media/organize/quality')
  }
  await session.detach()
}

async function testRetention(page) {
  const list = page.getByRole('list', { name: '槽位规则列表' })
  assert.equal(await page.getByText('已限定动态范围').count(), 0)
  await button(page, '按顺位只留一份').click()
  assert.equal(await page.getByText('留 1 份', { exact: true }).count(), 3)
  await button(page, '按槽保留多份').click()
  await button(page, '新增规则').click()
  const name = page.getByLabel('第 4 条规则名称')
  await name.fill('国语优先')
  assert(await page.locator('.edit-rule').evaluate(el => el.scrollWidth <= el.clientWidth))
  assert(await button(page, '保存配置').isDisabled())
  await button(page.getByRole('group', { name: '国语优先 音轨条件' }), '国语音轨').click()
  assert(await button(page, '保存配置').isEnabled())
  await button(list, '国语优先').click()
  await name.waitFor({ state: 'detached' })
  await button(list, '音轨：国语音轨').click()
  await name.waitFor()
  await button(list, '编辑 国语优先 规格条件').click()
  await name.waitFor({ state: 'detached' })
  const enabled = page.getByRole('switch', { name: '启用 国语优先' })
  await enabled.press('Space')
  assert(!(await enabled.isChecked()))
  await enabled.press('Space')
  await list.getByRole('button', { name: /调整 国语优先 顺序/ }).press('ArrowUp')
  assert.match(await list.getByRole('listitem').nth(2).innerText(), /国语优先/)
  await button(list, '删除 国语优先').click()
  assert.equal(await list.getByRole('listitem').count(), 3)
  await selectOption(page.getByRole('combobox', { name: '杜比视界 保留名额' }), '2')
  await selectOption(page.getByRole('combobox', { name: '最低分辨率门槛' }), '1080p')
  await button(page, '已有国语').click()
  await pressed(page, '已有国语')
  await page.getByRole('switch', { name: '兜底保留' }).press('Space')
  await button(page, '均衡实用').click()
  await pressed(page, '已有国语')
}

async function testPreview(page) {
  const open = button(page, '试算预览')
  const drawer = page.getByRole('dialog', { name: '版本对比与保留预览' })
  await open.click()
  await drawer.waitFor()
  const advanced = drawer.locator('details.mq-emby-box')
  assert.equal(await advanced.getAttribute('open'), null)
  await advanced.locator('summary').click()
  await drawer.getByText('同作品对比范围（可选）').waitFor()
  await advanced.locator('summary').click()
  await button(drawer, '填入示例').click()
  await pressed(drawer, '同部电影')
  assert.equal(await drawer.getByText(/1024B|4096B/).count(), 0)
  const picker = page.getByRole('dialog', { name: '从 115 分享选择单个视频' })
  const choose = button(drawer, '从 115 分享选文件')
  await choose.click()
  await picker.waitFor()
  assert.equal(await page.locator('dialog:modal').count(), 2)
  await picker.getByLabel('115 分享链接').fill('https://115.com/s/mock')
  await button(picker, '读取目录').click()
  await button(picker, '加入对比').click()
  await button(picker, '已加入').waitFor()
  await page.keyboard.press('Escape')
  await picker.waitFor({ state: 'detached' })
  assert(await choose.evaluate(el => document.activeElement === el))
  await drawer.getByText('Dune.2160p.mkv', { exact: true }).waitFor()
  await drawer.getByRole('switch', { name: '对比 Emby 在库版本' }).press('Space')
  await drawer.getByLabel('TMDB ID').fill('693134')
  await button(drawer, '评估排名与保留结果').click()
  await drawer.getByText('基于未保存草稿评估').waitFor()
  await drawer.getByText('Emby 中暂无该作品的在库版本').waitFor()
  assert.equal(previews[0].policy.retention.slots[0].capacity, 2)
  assert.equal(previews[0].comparisonKind, 'movie')
  assert.equal(previews[0].work.tmdbId, 693134)
  assert.equal(previews[0].candidates.length, 6)
  const ranked = drawer.locator('ol .mq-cand-score')
  assert.equal(await ranked.first().innerText(), '+50')
  assert.equal(await ranked.count(), 6)
  await drawer.locator('.mq-cand-details summary').first().click()
  await drawer.locator('.mq-cand-details[open]').waitFor()
  for (const [width, height] of sizes) {
    await page.setViewportSize({ width, height })
    for (const dark of [false, true]) {
      await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
      await settle(page)
      const box = await drawer.boundingBox()
      assert.equal(box.width, width < 640 ? width : 720)
      assert.equal(box.height, height)
      assert(await drawer.locator('[data-auto-scrollbar]').evaluate(el => el.scrollWidth <= el.clientWidth), '试算抽屉溢出 ' + width)
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    }
  }
  await page.keyboard.press('Escape')
  await drawer.waitFor({ state: 'detached' })
  assert(await open.evaluate(el => document.activeElement === el))
  await page.setViewportSize({ width: 1440, height: 900 })
  await button(page, '画质优先').click()
  await open.click()
  await drawer.getByText('输入已修改，重新评估后更新').waitFor()
  await drawer.getByLabel('TMDB ID').waitFor()
  await button(drawer, '清空').click()
  assert.equal(await drawer.locator('textarea').inputValue(), '')
  await page.mouse.click(100, 200)
  await drawer.waitFor({ state: 'detached' })
}

async function testSave(page) {
  const save = button(page, '保存配置')
  await save.click()
  await page.getByText('版本评分配置已保存').waitFor({ state: 'attached' })
  assert(await save.isDisabled())
  assert.equal(saves[0].expectedRevision, 5)
  assert.equal(policy.retention.minResolution, '1080p')
  assert.equal(policy.slots[0].capacity, 2)
  assert.equal(policy.retention.fallbackEnabled, false)
  assert.deepEqual(policy.retention.preserve, ['zh', 'mandarin'])
  conflict = true
  await button(page, '均衡实用').click()
  await save.click()
  await page.getByText('版本冲突', { exact: true }).waitFor()
  await page.getByRole('alert').filter({ hasText: '当前草稿已保留' }).waitFor()
  await pressed(page, '均衡实用')
  await button(page, '重新读取最新配置').click()
  const dialog = page.getByRole('dialog')
  await button(dialog, '重新读取').click()
  await page.getByText('已限定动态范围').waitFor()
  await pressed(page, '画质优先')
  const ranges = page.getByRole('group', { name: '允许动态范围' })
  await button(ranges, 'HDR').click()
  await button(ranges, 'DV').click()
  await pressed(ranges, 'HDR')
  await button(ranges, 'HDR').click()
  await save.click()
  await ranges.waitFor({ state: 'detached' })
  assert.equal(policy.retention.allowedRanges, undefined)
  await button(page, '恢复默认').click()
  await button(dialog, '取消').click()
  assert(await save.isDisabled())
  await button(page, '恢复默认').click()
  await button(dialog, '恢复默认草稿').click()
  assert(await save.isEnabled())
  assert(await page.getByRole('switch', { name: '兜底保留' }).isChecked())
  assert.equal(saves.length, 3)
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: 'block' })
    page.setDefaultTimeout(8000)
    page.on('pageerror', error => errors.push(error.message))
    page.on('console', message => { if (message.text().includes('[Vue warn]')) errors.push(message.text()) })
    await page.addInitScript(() => {
      localStorage.setItem('admin_token', 'mock')
      localStorage.setItem('cinema115-theme', 'light')
    })
    await page.route('**/api/**', mock)
    await page.goto(origin + '/media/organize/quality')
    await testEditor(page)
    await testTouch(page)
    await testRetention(page)
    await testPreview(page)
    await testSave(page)
    assert.deepEqual(errors, [])
    console.log('版本评分回归通过，覆盖 1440、768、375、390px 深浅主题、预设与细调、保留规则、嵌套预览、保存冲突及恢复默认。')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
