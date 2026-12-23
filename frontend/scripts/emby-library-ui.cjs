const { assertMatchingFields } = require('./select-menu-helpers.cjs')
const path = require('node:path'), os = require('node:os'), fs = require('node:fs'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' })
    await context.addInitScript(() => {
      localStorage.setItem('admin_token', 'mock')
      window.__copies = []
      Object.defineProperty(navigator, 'clipboard', { value: { writeText: async text => window.__copies.push(text) }, configurable: true })
    })
    const page = await context.newPage(), errors = [], writes = []
    page.on('pageerror', error => errors.push(error.message))
    const expectedErrors = []
    page.on('console', message => {
      if (message.type() !== 'error' && !message.text().includes('[Vue warn]')) return
      const status = message.text().match(/^Failed to load resource: .*status of (\d{3})\b/)?.[1]
      const index = expectedErrors.indexOf(status + ' ' + message.location().url)
      if (index >= 0) expectedErrors.splice(index, 1)
      else errors.push(message.text())
    })
    let config = { syncSettings: { enabled: true, intervalDays: 7, time: '03:00' }, url: 'http://emby:8096', configured: true, libraryIds: ['movies', 'tv'], serverId: 'server', serverName: '家庭媒体库', webhookPath: '/api/webhook/emby?token=mock-secret', webhookBaseUrl: 'http://cinema:3002', refreshAfterOrganize: false, refreshPathMappings: '' }
    let status = { status: 'idle', configured: true, count: 134674, scanned: 0, syncedAt: '2026-10-12T13:56:25Z', lastError: '', webhookAt: '2026-10-07T08:43:11Z', webhookEvent: 'library.new', webhookError: '', pending: 0, failed: 8, connected: true, connectionError: '', eventError: '缺少季号或集号', metadataPending: 0, metadataFailed: 8, updatesReady: true, updatesError: '', updatesStatus: 'ready' }
    let libraries = [{ ItemId: 'movies', Name: '电影', CollectionType: 'movies' }, { ItemId: 'tv', Name: '电视剧', CollectionType: 'tvshows' }, { ItemId: 'music', Name: '音乐', CollectionType: 'music' }]
    let failConfig = false, failLibraries = false, failStatus = false, failSave = false, failWebhook = false, failSync = false, statusReads = 0
    let testDelay = 0, saveDelay = 0, statusDelay = 0, holdStatus
    await page.route('**/api/**', async route => {
      const req = route.request(), p = new URL(req.url()).pathname
      let data = {}, code = 200
      if (req.method() === 'POST') writes.push({ p, body: req.postDataJSON() })
      if (p === '/api/auth/me') data = { user: { id: 'admin', username: 'admin', role: 'admin' } }
      else if (p.endsWith('/emby/config')) {
        if (req.method() === 'POST') {
          await new Promise(resolve => setTimeout(resolve, saveDelay))
          if (failSave) { code = 400; data = { error: '模拟保存失败' } }
          else { const input = req.postDataJSON(); config = { ...config, url: input.url, configured: true, libraryIds: input.libraryIds }; data = config }
        } else if (failConfig) { code = 500; data = { error: '模拟配置读取失败' } } else data = config
      } else if (p.endsWith('/emby/sync-settings')) {
        config = { ...config, syncSettings: req.postDataJSON() }; data = config
      } else if (p.endsWith('/emby/refresh-config')) {
        config = { ...config, ...req.postDataJSON() }; data = config
      } else if (p.endsWith('/emby/deep-delete-config')) {
        config = { ...config, deepDeleteEnabled: req.postDataJSON().enabled }; data = config
      } else if (p.endsWith('/emby/test')) {
        await new Promise(resolve => setTimeout(resolve, testDelay))
        if (failLibraries) { code = 400; data = { error: '模拟媒体库读取失败' } }
        else data = { server: { Id: 'server', ServerName: '家庭媒体库', Version: '4.9' }, libraries }
      } else if (p.endsWith('/emby/status')) {
        statusReads++
        const snapshot = { ...status }
        if (holdStatus) await holdStatus
        await new Promise(resolve => setTimeout(resolve, statusDelay))
        if (failStatus) { code = 500; data = { error: '模拟状态读取失败' } } else data = status
        if (!failStatus) data = snapshot
      } else if (p.endsWith('/emby/webhook-config')) {
        if (failWebhook) { code = 400; data = { error: '模拟地址保存失败' } }
        else { config = { ...config, webhookBaseUrl: req.postDataJSON().baseUrl.replace(/\/+$/, '') }; data = config }
      } else if (p.endsWith('/emby/sync')) {
        if (failSync) { code = 400; data = { error: '模拟同步提交失败' } }
        else { status = { ...status, status: 'queued' }; data = { message: '已排队' }; code = 202 }
      }
      if (code >= 400) expectedErrors.push(code + ' ' + req.url())
      await route.fulfill({ status: code, contentType: 'application/json', body: JSON.stringify(data) })
    })
    await page.goto((process.env.CINEMA_URL || 'http://127.0.0.1:5173') + '/emby/library')
    page.setDefaultTimeout(6000)
    const tabs = page.getByRole('navigation', { name: '媒体库设置' })
    const syncTab = tabs.getByRole('button', { name: '同步与校准' })
    const webhookTab = tabs.getByRole('button', { name: 'Webhook 通知' })
    const save = page.locator('.library-save-row button[type=submit]'), sync = page.locator('.library-overview').getByRole('button', { name: '立即全量校准', exact: true })
    const options = page.locator('.library-option'), savedURL = page.getByLabel('已保存的 Webhook 地址', { exact: true })
    await options.last().waitFor()
    assert.equal(await options.count(), 3)
    assert.equal(await options.locator('input:checked').count(), 2)
    assert.equal(await page.locator('#library-connection-fields').count(), 0)
    assert.equal(await syncTab.getAttribute('aria-pressed'), 'true')
    assert.equal(await savedURL.isVisible(), false)
    assert.equal(await save.innerText(), '保存同步范围')
    assert.equal(await save.isDisabled(), true)
    const search = page.getByRole('searchbox', { name: '搜索同步媒体库', exact: true })
    await search.fill('剧集')
    assert.equal(await options.count(), 1)
    await page.getByRole('button', { name: '清除搜索结果', exact: true }).click()
    await search.fill('tvshows')
    await page.getByRole('button', { name: '选择搜索结果', exact: true }).click()
    await search.fill('电影'); await page.getByRole('button', { name: '清除搜索结果', exact: true }).click()
    await search.fill(''); assert.equal(await options.locator('input:checked').count(), 1)
    assert.equal(await sync.isDisabled(), true)
    await page.locator('.library-save-row').getByRole('button', { name: '撤销修改', exact: true }).click()
    assert.equal(await options.locator('input:checked').count(), 2)
    await page.locator('.library-option').filter({ hasText: '音乐' }).locator('input').check()
    await page.locator('#library-sync-time').fill('04:15')
    assert.equal(await page.getByRole('link', { name: '前往 Emby 助手管理连接' }).getAttribute('href'), '/emby/proxy')
    assert.equal(await page.locator('.library-ui input[type=password], .library-ui input[placeholder*="emby-host"]').count(), 0)
    await webhookTab.click()
    await page.getByText('自动生成的回调地址（复制到 Emby 插件，无需手动填写密钥）').waitFor()
    await page.getByText(/地址含随机校验令牌/).waitFor()
    assert(await savedURL.evaluate(el => el.readOnly))
    await page.getByText('同步与校准有未保存修改').waitFor()
    assert.equal((await savedURL.inputValue()).includes('mock-secret'), false)
    await page.getByRole('button', { name: '显示 Webhook 地址' }).click()
    assert.equal(await savedURL.inputValue(), config.webhookBaseUrl + config.webhookPath)
    await page.locator('.library-webhook-edit summary').click()
    const base = page.getByLabel('Emby 能访问的 Cinema115 基础地址', { exact: true })
    await base.fill('http://new-cinema:3002')
    await page.getByRole('button', { name: '复制地址', exact: true }).click()
    assert.equal((await page.evaluate(() => window.__copies)).at(-1), 'http://cinema:3002/api/webhook/emby?token=mock-secret')
    await syncTab.click()
    await page.getByText('Webhook 通知有未保存修改').waitFor()
    assert.equal(await page.locator('#library-sync-time').inputValue(), '04:15')
    await save.click(); await page.getByText('同步范围已保存，后台将自动同步。', { exact: true }).waitFor()
    assert.equal(await page.locator('#library-sync-time').inputValue(), '04:15')
    await page.locator('.library-sync-settings').getByRole('button', { name: '撤销修改' }).click()
    assert.equal(await page.locator('#library-connection-fields').count(), 0, 'scope saves do not expand credentials')
    assert.equal(await base.inputValue(), 'http://new-cinema:3002')
    assert.equal(config.webhookBaseUrl, 'http://cinema:3002')
    assert.equal('webhookBaseUrl' in writes.find(w => w.p.endsWith('/config')).body, false)
    await page.locator('.library-option').filter({ hasText: '电视剧' }).locator('input').uncheck()
    const draftedSelected = await options.locator('input:checked').count()
    await webhookTab.click()
    assert.equal((await savedURL.inputValue()).includes('mock-secret'), false)
    await page.getByRole('button', { name: '保存地址', exact: true }).click()
    await page.getByText('地址已保存。请复制完整地址，并更新 Emby 中的 Webhook 配置。', { exact: true }).waitFor()
    assert.equal(await options.locator('input:checked').count(), draftedSelected)
    assert.equal(await save.isDisabled(), false)
    await page.getByRole('button', { name: '复制地址', exact: true }).click()
    assert.equal((await page.evaluate(() => window.__copies)).at(-1), 'http://new-cinema:3002/api/webhook/emby?token=mock-secret')
    await syncTab.click()
    failSave = true
    await save.click()
    await page.getByText('模拟保存失败', { exact: true }).waitFor()
    assert.equal(await options.locator('input:checked').count(), draftedSelected)
    failSave = false
    await page.locator('.library-save-row').getByRole('button', { name: '撤销修改' }).click()
    libraries = libraries.filter(l => l.ItemId !== 'tv')
    await page.getByRole('button', { name: '刷新列表', exact: true }).click()
    await page.getByRole('button', { name: '移除失效选择', exact: true }).waitFor()
    assert.equal(await page.getByText('已选 3 个', { exact: true }).isVisible(), true)
    assert.equal(await save.isDisabled(), true)
    await page.getByRole('button', { name: '清空', exact: true }).click()
    assert.equal(await page.getByText('已选 0 个', { exact: true }).isVisible(), true, 'clear all includes missing IDs')
    await page.locator('.library-save-row').getByRole('button', { name: '撤销修改', exact: true }).click()
    await page.getByRole('button', { name: '移除失效选择', exact: true }).waitFor()
    await page.getByRole('button', { name: '移除失效选择', exact: true }).click()
    assert.equal(await save.isDisabled(), false)
    saveDelay = 300
    await save.dblclick(); await page.getByText('同步范围已保存，后台将自动同步。', { exact: true }).waitFor()
    assert.equal(writes.filter(w => w.p.endsWith('/config')).length, 3, 'double clicks must submit once')
    saveDelay = 0
    failStatus = true; await page.getByRole('button', { name: '刷新运行状态', exact: true }).click()
    await page.getByText('状态刷新失败，当前显示上次结果：模拟状态读取失败', { exact: true }).waitFor()
    assert.equal(await page.getByText('134,674', { exact: true }).innerText(), '134,674')
    failStatus = false; await page.getByRole('button', { name: '刷新运行状态', exact: true }).click()
    await page.getByText('连接正常', { exact: true }).waitFor()
    await webhookTab.click()
    const webhookWrites = writes.length
    await base.fill('invalid')
    await page.getByRole('button', { name: '保存地址', exact: true }).click()
    assert.equal(writes.length, webhookWrites)
    failWebhook = true; await base.fill('http://retry:3002'); await page.getByRole('button', { name: '保存地址', exact: true }).click()
    await page.getByText('模拟地址保存失败', { exact: true }).waitFor(); assert.equal(await base.inputValue(), 'http://retry:3002')
    failWebhook = false; await page.getByRole('button', { name: '保存地址', exact: true }).click()
    await page.getByText('地址已保存。请复制完整地址，并更新 Emby 中的 Webhook 配置。', { exact: true }).waitFor()
    failSync = true; await sync.click(); await page.getByText('模拟同步提交失败', { exact: true }).waitFor()
    assert.equal(await sync.isDisabled(), false)
    failSync = false; statusDelay = 250
    await page.getByRole('button', { name: '刷新运行状态', exact: true }).click()
    await sync.dblclick(); await page.getByRole('button', { name: '校准进行中', exact: true }).waitFor()
    await page.getByText('等待后台开始', { exact: true }).waitFor(); statusDelay = 0
    assert.equal(writes.filter(w => w.p.endsWith('/sync')).length, 2)
    status = { ...status, status: 'running', scanned: 2350 }
    await page.getByRole('button', { name: '刷新运行状态', exact: true }).click(); await page.getByText('已读取 2,350 条', { exact: true }).waitFor()
    assert.equal(await page.getByRole('progressbar').count(), 0)
    status = { ...status, status: 'idle' }
    await page.getByRole('button', { name: '刷新运行状态', exact: true }).click()
    assert.equal(await page.getByText('8 个条目元数据待补全', { exact: true }).count(), 1)
    await page.locator('.library-warning-link').click(); assert.equal(await page.locator('.library-metadata').evaluate(el => el.open), true)
    await page.reload(); await options.last().waitFor()
    fs.mkdirSync(path.join(__dirname, '../test-results'), { recursive: true })
    for (const theme of ['light', 'dark']) {
      await page.evaluate(theme => document.documentElement.classList.toggle('dark', theme === 'dark'), theme)
      const syncFields = page.locator('.library-sync-fields :is(.select-menu-control, #library-sync-time)')
      const syncSwitch = page.locator('.library-sync-settings .setting-switch')
      await page.mouse.move(0, 0)
      await page.waitForTimeout(220)
      await assertMatchingFields(syncFields)
      await syncSwitch.click()
      assert.equal(await syncFields.count(), 0)
      await page.getByText('保存后将停止定时校准和重试', { exact: false }).waitFor()
      await syncSwitch.click()
      for (const [width, height] of [[1920,1080],[1440,1000],[1024,900],[768,1024],[390,844],[375,812],[320,780],[844,390]]) {
        await page.setViewportSize({ width, height }); await page.evaluate(() => window.scrollTo(0,0))
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, theme + width)
        assert.equal(await page.locator('h1').evaluate(el => el.getBoundingClientRect().height < 40), true)
        const scopeBox = await page.locator('.library-settings').boundingBox(), syncBox = await page.locator('.library-sync').boundingBox()
        if (width < 900) assert.ok(syncBox.y >= scopeBox.y + scopeBox.height)
        else assert.ok(syncBox.x > scopeBox.x && syncBox.y === scopeBox.y)
        if (width >= 1440) assert.equal(await page.locator('main').evaluate(el => getComputedStyle(el).maxWidth), '1600px')
        if (width === 1920) assert.ok(scopeBox.width + syncBox.width > 1400)
        if (theme === 'dark') assert.equal(await page.locator('.library-metric-value').first().evaluate(el => getComputedStyle(el).color), 'rgb(243, 244, 245)')
        await page.screenshot({ path: path.join(__dirname, `../test-results/library-${theme}-${width}.png`), fullPage: true })
        await webhookTab.click()
        await page.locator('.library-webhook-edit summary').click(); await page.locator('.library-webhook-guide summary').click()
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
        await page.evaluate(() => window.scrollTo(0,0))
        await page.screenshot({ path: path.join(__dirname, `../test-results/connection-${theme}-${width}.png`), fullPage: true })
        await page.locator('.library-webhook-edit summary').click(); await page.locator('.library-webhook-guide summary').click()
        await syncTab.click()
      }
    }
    const calibration = page.locator('.library-sync-settings')
    await calibration.locator('.setting-switch').click()
    await calibration.getByRole('button', { name: '保存校准设置' }).click()
    await calibration.getByText('关闭期间仍可手动校准，范围变更后会自动同步。').waitFor()
    assert.equal(config.syncSettings.enabled, false)
    assert.equal(await calibration.locator('input[type=time]').count(), 0)
    // 未配置时两个页签都引导至助手，不展示连接表单或请求远端列表。
    config = { ...config, configured: false, url: '', libraryIds: [], serverName: '', webhookPath: '', webhookBaseUrl: '' }
    const beforeSetup = writes.length
    await page.reload()
    const setup = page.getByRole('link', { name: '前往 Emby 助手连接主 Emby' })
    await setup.waitFor()
    assert.equal(await setup.getAttribute('href'), '/emby/proxy')
    assert(await sync.isDisabled())
    assert.equal(await options.count(), 0)
    assert.equal(await syncTab.getAttribute('aria-pressed'), 'true')
    await webhookTab.click()
    await page.getByText('连接主 Emby 后将自动生成回调地址。').waitFor()
    assert.equal(await setup.getAttribute('href'), '/emby/proxy')
    assert.equal(await page.locator('.library-ui input').count(), 0)
    assert.equal(writes.length, beforeSetup)
    // 主服已连接但同步范围为空时自动读取，用户明确选择并保存后才允许校准。
    config = { ...config, configured: true, url: 'http://first-emby:8096', serverName: '新主服', webhookPath: '/api/webhook/emby?token=mock-secret' }
    await page.reload()
    await options.last().waitFor()
    await page.getByText('已连接主 Emby，请选择需要同步建立索引的媒体库并保存').waitFor()
    await page.getByText('请先选择并保存同步媒体库范围').waitFor()
    await page.getByText('待选择同步范围', { exact: true }).waitFor()
    assert.deepEqual(writes.at(-1), { p: '/api/admin/emby/test', body: { url: config.url, apiKey: '' } })
    assert.equal(await options.locator('input:checked').count(), 0)
    assert(await save.isDisabled())
    assert(await sync.isDisabled())
    await page.getByRole('button', { name: '全选', exact: true }).click()
    assert(await sync.isDisabled())
    // 挂起旧快照，确保保存后会重新请求新范围的索引状态。
    let releaseStatus
    holdStatus = new Promise(resolve => { releaseStatus = resolve })
    const readBeforeSave = statusReads
    await Promise.all([
      page.waitForRequest(req => req.url().endsWith('/emby/status')),
      page.getByRole('button', { name: '刷新运行状态', exact: true }).click(),
    ])
    await save.click()
    await page.getByText('同步范围已保存，后台将自动同步。', { exact: true }).waitFor()
    assert.equal(statusReads, readBeforeSave + 1)
    status = { ...status, count: 4321 }
    holdStatus = undefined
    releaseStatus()
    await page.getByText('4,321', { exact: true }).waitFor()
    assert.equal(statusReads, readBeforeSave + 2)
    assert.deepEqual(writes.at(-1), { p: '/api/admin/emby/config', body: { url: config.url, apiKey: '', libraryIds: libraries.map(lib => lib.ItemId) } })
    await sync.and(page.locator(':enabled')).waitFor()
    // 保存后重试与原有表单互不干扰。
    config = { ...config, configured: true, webhookPath: '/api/webhook/emby?token=mock-secret' }
    failLibraries = true; await page.reload(); await page.getByText('模拟媒体库读取失败', { exact: true }).waitFor()
    assert.equal(await sync.isDisabled(), false)
    failLibraries = false; await page.getByRole('button', { name: '重新读取', exact: true }).click(); await options.last().waitFor()
    // 页面隐藏时暂停轮询，回到前台后保留草稿。
    await webhookTab.click()
    await base.fill('http://keep-draft:3002')
    await page.clock.install()
    await page.evaluate(() => { window.__hidden = true; Object.defineProperty(document, 'hidden', { get: () => window.__hidden, configurable: true }); document.dispatchEvent(new Event('visibilitychange')) })
    const readsWhileHidden = statusReads
    await page.clock.runFor(20000)
    assert.equal(statusReads, readsWhileHidden)
    const visibleRead = page.waitForResponse(response => response.url().endsWith('/emby/status'))
    await page.evaluate(() => { window.__hidden = false; document.dispatchEvent(new Event('visibilitychange')) })
    await visibleRead
    assert.equal(await base.inputValue(), 'http://keep-draft:3002')
    await page.clock.resume()
    failConfig = true; await page.reload(); await page.getByText('模拟配置读取失败', { exact: true }).waitFor()
    assert.equal(await save.count(), 0)
    assert.equal(await sync.isDisabled(), true)
    failConfig = false; await page.getByRole('button', { name: '重试读取', exact: true }).click(); await options.last().waitFor()
    assert.equal(await page.getByRole('checkbox', { name: '整理后通知 Emby', exact: true }).count(), 0)
    // 刷新配置通过首页独立入口保存，不读取媒体库或轮询同步状态。
    await page.goto((process.env.CINEMA_URL || 'http://127.0.0.1:5173') + '/emby')
    await page.locator('a[href="/emby/refresh"]').first().click()
    const refreshSave = page.getByRole('button', { name: '保存设置', exact: true })
    const notify = page.getByRole('switch', { name: '整理后自动刷新 Emby', exact: true })
    const mappingInput = page.getByLabel('路径替换', { exact: true })
    await notify.waitFor()
    assert.equal(await page.getByRole('link', { name: 'Emby 助手', exact: true }).getAttribute('href'), '/emby/proxy')
    assert.equal(await mappingInput.isDisabled(), true)
    const closedHeight = (await page.locator('.refresh-card').boundingBox()).height
    await page.locator('.refresh-card .setting-switch').click()
    assert.equal(await mappingInput.isDisabled(), false)
    assert.ok(Math.abs((await page.locator('.refresh-card').boundingBox()).height - closedHeight) < 2, 'switching must not move the form')
    await page.getByText('有未保存的修改，保存后生效', { exact: true }).waitFor()
    await page.getByLabel('路径替换', { exact: true }).fill('/已整理 => /媒体库')
    await page.getByRole('button', { name: '撤销修改', exact: true }).click()
    assert.equal(await notify.isChecked(), false)
    await page.locator('.refresh-card .setting-switch').click()
    await page.getByLabel('路径替换', { exact: true }).fill('/已整理 => /媒体库')
    const libraryTestsBefore = writes.filter(w => w.p.endsWith('/emby/test')).length
    await refreshSave.click(); await page.getByText('刷新设置已保存。', { exact: true }).waitFor()
    await page.reload(); await notify.waitFor()
    assert.equal(await notify.isChecked(), true)
    assert.equal(await page.getByLabel('路径替换', { exact: true }).inputValue(), '/已整理 => /媒体库')
    assert.equal(writes.filter(w => w.p.endsWith('/emby/test')).length, libraryTestsBefore)
    assert.equal(await refreshSave.isDisabled(), true)
    for (const theme of ['light', 'dark']) {
      await page.evaluate(theme => document.documentElement.classList.toggle('dark', theme === 'dark'), theme)
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: 900 })
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
        await page.screenshot({ path: path.join(__dirname, `../test-results/emby-refresh-${theme}-${width}.png`), fullPage: true })
      }
    }
    // 删除联动只读取配置并保存开关，不额外读取状态或访问媒体库。
    config = { ...config, webhookBaseUrl: 'http://cinema:3002' }
    await page.goto((process.env.CINEMA_URL || 'http://127.0.0.1:5173') + '/emby')
    await page.locator('a[href="/emby/deep-delete"]').first().click()
    const deleteSwitch = page.getByRole('switch', { name: '启用删除联动', exact: true })
    await deleteSwitch.waitFor()
    assert.equal(await page.getByRole('link', { name: 'Emby 助手', exact: true }).getAttribute('href'), '/emby/proxy')
    assert.equal(await page.getByRole('link', { name: '管理 Webhook 通知' }).getAttribute('href'), '/emby/library?tab=webhook')
    assert.equal(await deleteSwitch.isChecked(), false)
    const deleteReads = statusReads
    await page.getByRole('button', { name: '复制地址', exact: true }).click()
    assert.equal((await page.evaluate(() => window.__copies)).at(-1), config.webhookBaseUrl + config.webhookPath)
    assert.equal((await page.getByLabel('Webhook 地址', { exact: true }).inputValue()).includes('mock-secret'), false)
    await page.locator('.delete-page .setting-switch').click()
    await page.getByRole('button', { name: '撤销修改', exact: true }).click()
    assert.equal(await deleteSwitch.isChecked(), false)
    await page.locator('.delete-page .setting-switch').click()
    await page.getByRole('button', { name: '保存设置', exact: true }).click()
    await page.getByText('删除联动设置已保存。', { exact: true }).waitFor()
    await page.reload(); await deleteSwitch.waitFor()
    assert.equal(await deleteSwitch.isChecked(), true)
    assert.equal(statusReads, deleteReads)
    for (const theme of ['light', 'dark']) {
      await page.evaluate(theme => document.documentElement.classList.toggle('dark', theme === 'dark'), theme)
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: 900 })
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
        await page.screenshot({ path: path.join(__dirname, `../test-results/emby-deep-delete-${theme}-${width}.png`), fullPage: true })
      }
    }
    await page.getByRole('link', { name: '管理 Webhook 通知' }).click()
    await savedURL.waitFor()
    assert.equal(await webhookTab.getAttribute('aria-pressed'), 'true')
    assert.equal(writes.some(w => w.p.endsWith('/connection') || w.body.apiKey), false)
    assert.deepEqual(expectedErrors, [])
    assert.ok(statusReads > 5); assert.deepEqual(errors, [])
    console.log('Library mocked UI passed: automatic library loading, scoped selection, independent saves/copy, invalidation, retained missing IDs, validation, retries, no duplicate submits, real sync counts, eight viewports and both themes.')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
