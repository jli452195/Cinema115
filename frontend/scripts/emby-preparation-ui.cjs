const path = require('node:path'), os = require('node:os'), assert = require('node:assert/strict'), fs = require('node:fs')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' })
    await context.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    const page = await context.newPage(), errors = [], writes = [], memberRequests = []
    page.setDefaultTimeout(10000)
    page.on('pageerror', e => errors.push(e.message))
    page.on('dialog', d => d.accept())
    let proxy = { enabled: true, debug: false, port: 8097, url: 'http://emby:8096', accountId: 'main', directLinkCacheMinutes: 9 }
    const savedPublicUrl = 'https://emby.example.com', savedLibraryIds = ['movies']
    const playbackSettings = { allowDownload: false, publicUrl: savedPublicUrl, libraryIds: [...savedLibraryIds] }
    let policy = { mode: 'heartbeat_takeover', silenceSeconds: 60 }
    let failProxyRead = false, failAccountRead = false, failProxyWrite = false
    const foreignPath = '/api/admin/members/foreign-server'
    const current = { currentServerId: 'current-server', currentUrl: proxy.url }
    const archived = { members: 12, children: 4, bindings: 5, personalDrives: 6, incomplete: 2, invites: 3 }
    const oldServer = { serverId: 'previous-server', embyUrl: 'https://old.example.org/' + 'media'.repeat(25), ...archived }
    const summary = () => hasForeign
      ? { ...current, hasForeign, totalMembers: 12, totalChildren: 4, totalBindings: 5, totalPersonalDrives: 6, totalIncomplete: 2, totalInvites: 3, servers: [oldServer] }
      : { ...current, hasForeign, totalMembers: 0, totalChildren: 0, totalPersonalDrives: 0, totalIncomplete: 0, totalInvites: 0, servers: [] }
    let hasForeign = false, failSummary = true, failArchive = false, userPage = false
    let proxyReads = 0, summaryReads = 0, userReads = 0, settingsReads = 0, secondaryReads = 0
    await page.route('**/api/**', async route => {
      const req = route.request(), p = new URL(req.url()).pathname; let data = {}, status = 200
      if (req.method() !== 'GET') writes.push({ p, body: req.postDataJSON() })
      if (p === '/api/auth/me') data = { user: { id: 'admin', username: 'admin', role: 'admin' } }
      else if (p === foreignPath && req.method() === 'GET') {
        summaryReads++
        if (failSummary) return route.fulfill({ status: 503, json: { error: '模拟摘要暂不可用' } })
        data = summary()
      } else if (p === foreignPath + '/archive' && req.method() === 'POST') {
        if (failArchive) return route.fulfill({ status: 400, json: { error: '当前 Emby 服务已变更，请刷新后重试' } })
        if (req.postDataJSON().confirmServerId !== current.currentServerId) return route.fulfill({ status: 400, json: { error: '服务 ID 不匹配' } })
        hasForeign = false
        playbackSettings.libraryIds = []
        data = { archived, settings: playbackSettings, foreignServer: summary() }
      } else if (userPage && p.startsWith('/api/admin/member-playback/')) {
        if (p.endsWith('/users')) userReads++
        if (p.endsWith('/settings')) settingsReads++
        const members = hasForeign ? [{ userId: 'old-user', embyId: 'old-id', embyName: '旧用户', embyState: 'other_server', source: 'primary' }] : []
        const pending = p.endsWith('/deletions') && hasForeign ? [{ key: 'old-pending', name: '旧服务未完成创建' }] : []
        data = { members, settings: playbackSettings, proxy: { listening: proxy.enabled }, pending, jobs: [], sessions: [] }
      } else if (p === '/api/admin/emby/secondaries') { secondaryReads++; data = { secondaries: [] } }
      else if (p === '/api/admin/p115/accounts') {
        if (failAccountRead) { status = 500; data = { error: '模拟账号读取失败' } }
        else data = { accounts: [{ id: 'main', primary: true, configured: true, name: '主账号' }, { id: 'pool', primary: false, configured: true, name: '小号 A' }] }
      } else if (p.endsWith('/device-policy')) { if (req.method() === 'POST') policy = req.postDataJSON(); data = policy }
      else if (p.startsWith('/api/admin/member-playback')) {
        memberRequests.push({ p, method: req.method() })
        status = 404
        data = { error: '下载设置应通过反代接口加载和保存' }
      } else if (p.endsWith('/proxy')) {
        if (req.method() === 'POST') {
          const { allowDownload, ...draft } = req.postDataJSON()
          if (draft.enabled && hasForeign) return route.fulfill({ status: 400, json: { error: '已有个人账号属于另一 Emby 服务，不能直接更换服务' } })
          if (failProxyWrite) {
            status = 500
            data = { error: '模拟反代配置保存失败' }
          } else {
            proxy = draft
            if (typeof allowDownload === 'boolean') playbackSettings.allowDownload = allowDownload
          }
        } else {
          proxyReads++
          if (failProxyRead) { status = 500; data = { error: '模拟反代读取失败' } }
        }
        if (status === 200) data = { config: proxy, listening: proxy.enabled, error: '', allowDownload: playbackSettings.allowDownload }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    })
    const base = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
    await page.goto(base + '/emby/proxy')
    const proxyStatus = page.getByRole('region', { name: '反代服务', exact: true })
    const proxySettings = page.getByRole('region', { name: '反代设置', exact: true })
    const saveProxy = proxySettings.getByRole('button', { name: '保存反代配置', exact: true }), port = page.getByLabel('反代监听端口', { exact: false })
    const downloadSwitch = proxySettings.getByRole('switch', { name: '允许下载原文件', exact: true })
    const runtimeStatus = page.locator('#proxy-runtime-status')
    await saveProxy.waitFor()
    await page.getByText('反代正在监听', { exact: true }).and(runtimeStatus).waitFor()
    assert.equal(await downloadSwitch.isChecked(), false)
    assert.equal(await page.getByText('部署与工具', { exact: false }).count(), 0)
    assert.equal(await page.getByRole('heading', { name: '访问设置', exact: true }).count(), 0)
    assert.equal(await page.getByLabel('提供给用户的 Emby 连接地址', { exact: false }).count(), 0)
    assert.equal(await proxySettings.getByRole('button', { name: '保存下载设置', exact: true }).count(), 0)
    const switchLabels = await proxySettings.getByRole('switch').evaluateAll(switches => switches.map(toggle => toggle.getAttribute('aria-label')))
    assert.deepEqual(switchLabels.slice(0, 2), ['启用 302 并接管播放', '允许下载原文件'])
    const savedProxy = { ...proxy }
    await port.fill('8098')
    await downloadSwitch.press('Space')
    await page.getByRole('button', { name: '刷新状态', exact: true }).click()
    await page.getByRole('button', { name: '刷新状态', exact: true }).and(page.locator(':enabled')).waitFor()
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    await proxyStatus.getByText('监听端口 8097', { exact: true }).waitFor()
    failProxyWrite = true
    await saveProxy.click()
    await proxySettings.getByRole('alert').filter({ hasText: '模拟反代配置保存失败' }).waitFor()
    const combinedWrite = { p: '/api/admin/emby/proxy', body: { ...savedProxy, port: 8098, allowDownload: true } }
    assert.deepEqual(writes, [combinedWrite])
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    assert.deepEqual(proxy, savedProxy)
    assert.deepEqual(playbackSettings, { allowDownload: false, publicUrl: savedPublicUrl, libraryIds: savedLibraryIds })
    failProxyWrite = false
    await saveProxy.click(); await proxySettings.getByText('反代配置已保存。', { exact: true }).waitFor()
    assert.deepEqual(writes, [combinedWrite, combinedWrite])
    assert.deepEqual(playbackSettings, { allowDownload: true, publicUrl: savedPublicUrl, libraryIds: savedLibraryIds })
    assert.deepEqual(proxy, { ...savedProxy, port: 8098 })
    assert.equal(await port.inputValue(), '8098')
    const before = writes.length
    await port.fill('65536'); await saveProxy.click()
    assert.equal(await port.evaluate(el => el.validity.valid), false); assert.equal(writes.length, before)
    await port.fill('8098')
    await page.getByRole('switch', { name: '启用 302 并接管播放', exact: true }).uncheck({ force: true })
    await page.getByText('待保存后停止入口', { exact: true }).waitFor()
    assert.equal(await runtimeStatus.innerText(), '反代正在监听')
    await page.getByRole('switch', { name: '启用 302 并接管播放', exact: true }).check({ force: true })
    const upstream = page.getByLabel('Emby 原服务器地址', { exact: false })
    await upstream.fill(''); await saveProxy.click()
    assert.equal(await upstream.evaluate(el => el.validity.valid), false); assert.equal(writes.length, before)
    await upstream.fill('http://emby:8096')
    await port.fill('8100')
    await downloadSwitch.press('Space')
    await proxySettings.getByRole('button', { name: '还原修改', exact: true }).click()
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    assert.equal(await proxySettings.getByRole('button', { name: '还原修改', exact: true }).count(), 0)
    assert.equal(writes.length, before)
    const advancedSummary = page.locator('.proxy-advanced > summary')
    await advancedSummary.hover()
    assert.equal(await advancedSummary.evaluate(el => {
      const summary = getComputedStyle(el), details = getComputedStyle(el.parentElement)
      return Number.parseFloat(summary.borderTopLeftRadius) > 0 && summary.borderRadius === details.borderRadius
    }), true, 'advanced hover surface must match the disclosure radius')
    await advancedSummary.click()
    const cacheMinutes = page.getByLabel('直链缓存时间（分钟）', { exact: false })
    assert.equal(await page.getByLabel('Emby 中对应 STRM 根目录的路径', { exact: false }).count(), 0)
    await cacheMinutes.fill('31')
    await advancedSummary.click()
    await saveProxy.click()
    assert.equal(await page.locator('.proxy-advanced').evaluate(el => el.open), true, 'invalid advanced fields must be revealed')
    assert.equal(writes.length, before)
    await cacheMinutes.fill('9')
    await advancedSummary.click()
    await page.mouse.move(0, 0)
    // 检查不同尺寸和主题下的标题和横向溢出。
    fs.mkdirSync(path.join(__dirname, '../test-results'), { recursive: true })
    for (const theme of ['light', 'dark']) {
      await page.evaluate(theme => document.documentElement.classList.toggle('dark', theme === 'dark'), theme)
      for (const [width, height] of [[1440,1000],[1024,900],[768,1024],[390,844],[320,740],[844,390]]) {
        await page.setViewportSize({ width, height })
        await page.evaluate(() => window.scrollTo(0, 0))
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, theme + width)
        const title = page.locator(width < 640 ? '.workbench-header .mobile-centered-title' : '.management-heading h1')
        assert.equal(await title.innerText(), 'Emby 302 与媒体访问')
        assert.ok(await title.evaluate(el => el.getBoundingClientRect().width) > 1)
        const proxyCards = await page.locator('.proxy-page > .proxy-card').evaluateAll(cards => cards.map(card => {
          const { left, top, width } = card.getBoundingClientRect()
          return { left, top, width }
        }))
        assert.equal(proxyCards.length, 4)
        assert.ok(proxyCards.every(({ left, width }) => left === proxyCards[0].left && width === proxyCards[0].width && width <= 920))
        assert.ok(proxyCards.every((card, index) => !index || card.top > proxyCards[index - 1].top))
        await page.screenshot({ path: path.join(__dirname, '../test-results/proxy-page-' + theme + '-' + width + '.png'), fullPage: true })
      }
    }
    failAccountRead = true
    await page.reload(); await page.getByText('网盘状态读取失败：模拟账号读取失败', { exact: false }).waitFor()
    assert.equal(await saveProxy.isDisabled(), false, 'account read failure must not block proxy controls')
    failProxyRead = true; failAccountRead = false
    await page.reload(); await page.getByText('模拟反代读取失败', { exact: false }).waitFor()
    assert.equal(await saveProxy.isDisabled(), true)
    failProxyRead = false; await proxyStatus.getByRole('button', { name: '重试读取', exact: true }).click()
    await page.getByText('反代正在监听', { exact: true }).and(runtimeStatus).waitFor()
    assert.equal(await saveProxy.isDisabled(), false)
    assert.equal(await downloadSwitch.isChecked(), true)
    assert.deepEqual(memberRequests, [])
    assert(summaryReads > 0)
    assert.equal(await page.getByText('模拟摘要暂不可用').count(), 0)

    const warning = page.getByRole('region', { name: '检测到属于旧 Emby 服务的本地账号记录' })
    const clean = warning.getByRole('button', { name: '清理旧 Emby 本地记录' })
    const confirm = warning.getByRole('button', { name: '确认清理并切换' })
    const archiveCalls = () => writes.filter(w => w.p === foreignPath + '/archive')
    async function verifyWarning() {
      await warning.waitFor()
      for (const text of ['本地成员 12', '子账号 4', '关联账号 5', '个人 115 绑定 6', '未完成创建 2', '邀请 3', oldServer.serverId, oldServer.embyUrl,
        '同时清理旧服务对应的追更与站内通知记录', '不会连接旧 Emby 删除账号', '不会删除 115 网盘文件', '管理员主账号和小号池不受影响']) await warning.getByText(text).waitFor()
      const before = archiveCalls().length
      await clean.click()
      await warning.getByText(/current-server/).waitFor()
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
        for (const dark of [false, true]) {
          const fits = await warning.evaluate(async (card, dark) => {
            document.documentElement.classList.toggle('dark', dark)
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
            return document.documentElement.scrollWidth <= innerWidth && [card, ...card.querySelectorAll('li, .confirm-card, button')].every(el => el.scrollWidth <= el.clientWidth)
          }, dark)
          assert(fits, `旧服务卡片溢出：${width}px，深色=${dark}`)
        }
      }
      await warning.getByRole('button', { name: '取消' }).click()
      assert.equal(archiveCalls().length, before)
      await clean.click()
      assert.equal(archiveCalls().length, before)
    }
    async function confirmArchive() {
      const before = archiveCalls().length
      await confirm.click()
      await warning.waitFor({ state: 'detached' })
      await page.getByText('已清理旧 Emby 本地记录，现在可以开启 302 或重新选择注册媒体库。').first().waitFor()
      assert.equal(archiveCalls().length, before + 1)
      assert.deepEqual(archiveCalls().at(-1).body, { confirmServerId: current.currentServerId })
    }
    failSummary = false
    proxy.enabled = false
    hasForeign = true
    await proxyStatus.getByRole('button', { name: '刷新状态' }).click()
    await runtimeStatus.filter({ hasText: '反代已停止' }).waitFor()
    await proxySettings.getByRole('switch', { name: '启用 302 并接管播放' }).press('Space')
    await saveProxy.click()
    await proxySettings.getByRole('alert').filter({ hasText: '已有个人账号属于另一 Emby 服务' }).waitFor()
    await verifyWarning()
    failArchive = true
    await confirm.click()
    await warning.getByRole('alert').filter({ hasText: '当前 Emby 服务已变更' }).waitFor()
    failArchive = false
    current.currentServerId = 'current-server-2'
    await proxyStatus.getByRole('button', { name: '刷新状态' }).click()
    await clean.click()
    await warning.getByText(/current-server-2/).waitFor()
    const previousReads = proxyReads
    await confirmArchive()
    await saveProxy.and(page.locator(':enabled')).waitFor()
    assert(proxyReads > previousReads)
    assert.equal(await proxySettings.getByRole('alert').count(), 0)
    assert(await proxySettings.getByRole('switch', { name: '启用 302 并接管播放' }).isChecked())
    await saveProxy.click()
    await runtimeStatus.filter({ hasText: '反代正在监听' }).waitFor()
    assert(proxy.enabled)

    userPage = true
    hasForeign = true
    await page.goto(base + '/users/list')
    const review = page.locator('summary').filter({ hasText: '待核实 / 待清理记录' })
    await review.waitFor()
    await review.click()
    await page.getByRole('button', { name: '查看记录 旧用户' }).click()
    const record = page.locator('.member-dialog[open]')
    await record.getByText(/此记录属于其他 Emby 服务/).waitFor()
    assert.equal(await record.getByRole('button', { name: '115 与设置' }).count(), 0)
    await page.keyboard.press('Escape')
    await record.waitFor({ state: 'detached' })
    const cleanup = page.getByRole('button', { name: /账号清理/ })
    await cleanup.getByLabel('1 项待处理').waitFor()
    await verifyWarning()
    const previousUsers = userReads, previousSettings = settingsReads, previousSecondaries = secondaryReads
    const taskRefresh = page.waitForResponse(response => response.url().endsWith('/member-playback/deletions') && response.request().method() === 'GET')
    await confirmArchive()
    assert((await taskRefresh).ok())
    await cleanup.locator('.cleanup-badge').waitFor({ state: 'detached' })
    assert(await cleanup.isVisible())
    await review.waitFor({ state: 'detached' })
    assert(userReads > previousUsers && settingsReads > previousSettings && secondaryReads > previousSecondaries)
    assert.equal(writes.some(w => w.p.includes('/deletions')), false)
    console.log('旧服务本地清理回归通过，覆盖双入口、清理范围、摘要降级、取消、服务变更、清理任务角标刷新、302 启用及 1440px 和 375px 双主题布局')
    assert.deepEqual(errors, [])
    console.log('Proxy mocked UI passed: combined saves and retry, native validity, preserved settings and drafts, runtime status, six sizes/light+dark')
  } finally { await browser.close() }
})().catch(e => { console.error(e); process.exitCode = 1 })
