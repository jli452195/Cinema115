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
    // 只为实际发出的模拟错误响应登记一次，按地址和状态码逐条消耗。
    const expectedFailures = new Map()
    function fail(route, status, error, extra = {}) {
      const key = status + ' ' + route.request().url()
      expectedFailures.set(key, (expectedFailures.get(key) ?? 0) + 1)
      return route.fulfill({ status, json: { error, ...extra } })
    }
    page.on('console', message => {
      const status = message.text().match(/^Failed to load resource: .*status of (\d{3})\b/)?.[1]
      const key = status + ' ' + message.location().url
      const remaining = expectedFailures.get(key)
      if (message.type() === 'error' && remaining) {
        if (remaining === 1) expectedFailures.delete(key)
        else expectedFailures.set(key, remaining - 1)
        return
      }
      if (message.type() === 'error' || message.text().includes('[Vue warn]')) errors.push(message.text())
    })
    page.on('dialog', d => d.type() === 'confirm' ? d.dismiss() : d.accept())
    let debug = false, failDebug = false, holdDebug
    let proxy = { enabled: true, port: 8097, url: 'http://emby:8096', accountId: 'main', directLinkCacheMinutes: 9 }
    let connection = { configured: true, url: proxy.url, serverId: 'current-server', serverName: '家庭媒体库', libraryIds: [] }
    let failConfig = false, failConnection = false, partialConnection = false, occupiedPort
    const savedPublicUrl = 'https://emby.example.com', savedLibraryIds = ['movies']
    const playbackSettings = { allowDownload: false, publicUrl: savedPublicUrl, libraryIds: [...savedLibraryIds] }
    let configured = true, holdArchive, runtimeError = '', stopped = false, failSecondaryRead = false
    let secondaries = [], holdPrimary, holdSecondary
    let policy = { mode: 'heartbeat_takeover', silenceSeconds: 60 }
    let failProxyRead = false, failAccountRead = false, failProxyWrite = false
    const foreignPath = '/api/admin/members/foreign-server'
    const current = { currentServerId: 'current-server', currentUrl: proxy.url }
    const archived = { members: 12, children: 4, bindings: 5, personalDrives: 6, incomplete: 2, invites: 3 }
    const oldServer = { serverId: 'previous-server', embyUrl: 'https://old.example.org/' + 'media'.repeat(25), ...archived }
    const summary = () => hasForeign
      ? { ...current, hasForeign, totalMembers: 12, totalChildren: 4, totalBindings: 5, totalPersonalDrives: 6, totalIncomplete: 2, totalInvites: 3, servers: [oldServer] }
      : { ...current, hasForeign, totalMembers: 0, totalChildren: 0, totalPersonalDrives: 0, totalIncomplete: 0, totalInvites: 0, servers: [] }
    let hasForeign = false, failArchive = false, userPage = false
    let proxyReads = 0, summaryReads = 0, userReads = 0, settingsReads = 0, secondaryReads = 0
    await page.route('**/api/**', async route => {
      const req = route.request(), p = new URL(req.url()).pathname; let data = {}, status = 200
      if (req.method() !== 'GET') writes.push({ p, body: req.postDataJSON() })
      if (p === '/api/auth/me') data = { user: { id: 'admin', username: 'admin', role: 'admin' } }
      else if (p === '/api/admin/emby/config' && req.method() === 'GET') {
        if (failConfig) return fail(route, 500, '模拟连接读取失败')
        data = connection
      } else if (p === '/api/admin/emby/test') {
        data = { server: { Id: 'current-server', ServerName: '家庭媒体库', Version: '4.9' }, libraries: [] }
      } else if (p === '/api/admin/emby/connection') {
        if (partialConnection || (occupiedPort && occupiedPort === proxy.port)) {
          partialConnection = false
          connection = { ...connection, configured: true, url: req.postDataJSON().url }
          current.currentUrl = connection.url
          return fail(route, 400, occupiedPort ? '原监听端口已被占用' : '模拟成员地址同步失败', { connectionSaved: true, config: connection })
        }
        if (failConnection) return fail(route, 400, '模拟密钥无效')
        const { url } = req.postDataJSON()
        if (connection.configured && url !== connection.url) hasForeign = true
        connection = { ...connection, configured: true, url, serverName: hasForeign ? '新主服' : '家庭媒体库', libraryIds: [] }
        current.currentUrl = url
        data = connection
      } else if (p === foreignPath && req.method() === 'GET') {
        summaryReads++
        if (summaryReads === 1) return fail(route, 503, '模拟摘要暂不可用')
        data = summary()
      } else if (p === foreignPath + '/archive' && req.method() === 'POST') {
        if (holdArchive) await holdArchive
        if (failArchive) return fail(route, 400, '当前 Emby 服务已变更，请刷新后重试')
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
      } else if (p === '/api/admin/emby/secondaries') {
        secondaryReads++
        if (holdSecondary) await holdSecondary
        if (failSecondaryRead) return fail(route, 503, '模拟副服读取失败')
        data = { secondaries }
      }
      else if (p === '/api/admin/p115/accounts') {
        if (failAccountRead) return fail(route, 500, '模拟账号读取失败')
        data = { accounts: [{ id: 'main', primary: true, configured, name: '主账号' }, { id: 'pool', primary: false, configured: true, name: '小号 A' }] }
      } else if (p.endsWith('/device-policy')) { if (req.method() === 'POST') policy = req.postDataJSON(); data = policy }
      else if (p.startsWith('/api/admin/member-playback')) {
        memberRequests.push({ p, method: req.method() })
        status = 404
        data = { error: '下载设置应通过反代接口加载和保存' }
      } else if (p === '/api/admin/emby/proxy/debug') {
        if (holdDebug) await holdDebug
        if (failDebug) return fail(route, 500, '模拟调试切换失败')
        debug = req.postDataJSON().debug
        data = { config: { ...proxy, debug }, listening: proxy.enabled, allowDownload: playbackSettings.allowDownload }
      } else if (p.endsWith('/proxy')) {
        if (req.method() === 'POST') {
          const { allowDownload, ...draft } = req.postDataJSON()
          if (draft.enabled && hasForeign) return fail(route, 400, '已有个人账号属于另一 Emby 服务，不能直接更换服务')
          if (failProxyWrite) return fail(route, 500, '模拟反代配置保存失败')
          if (occupiedPort && occupiedPort === draft.port) return fail(route, 400, '原监听端口已被占用')
          runtimeError = ''
          stopped = false
          proxy = draft
          if (typeof allowDownload === 'boolean') playbackSettings.allowDownload = allowDownload
        } else {
          proxyReads++
          if (holdPrimary) await holdPrimary
          if (failProxyRead) return fail(route, 500, '模拟反代读取失败')
        }
        if (status === 200) data = { config: { ...proxy, debug }, listening: proxy.enabled && !runtimeError && !stopped, error: runtimeError, allowDownload: playbackSettings.allowDownload }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    })
    const base = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
    await page.goto(base + '/emby/proxy')
    const proxyStatus = page.getByRole('article', { name: '主 Emby', exact: true })
    const refresh = page.getByRole('button', { name: '刷新状态', exact: true })
    const add = page.getByRole('button', { name: '添加副 Emby', exact: true })
    const waitIdle = () => refresh.and(page.locator(':enabled')).waitFor()
    const saveProxy = proxyStatus.getByRole('button', { name: '保存', exact: true }), port = page.locator('#proxy-port')
    const applyProxy = proxyStatus.getByRole('button', { name: '重新应用', exact: true })
    const enabledSwitch = proxyStatus.getByRole('switch', { name: '启用 302 并接管播放' })
    const noPending = () => page.evaluate(() => window.dispatchEvent(new Event('beforeunload', { cancelable: true })))
    const discard = () => proxyStatus.getByRole('button', { name: '还原', exact: true }).click()
    const downloadSwitch = proxyStatus.getByRole('switch', { name: '允许下载原文件', exact: true })
    const runtimeStatus = page.locator('#proxy-runtime-status')
    const key = page.locator('#proxy-api-key'), urlField = page.locator('#proxy-url')
    const test = proxyStatus.getByRole('button', { name: '测试', exact: true })
    const logSwitch = page.getByRole('switch', { name: '反代调试日志' })
    await proxyStatus.getByText('家庭媒体库').waitFor()
    await waitIdle()
    assert(await saveProxy.isDisabled())
    assert.equal(await logSwitch.count(), 1)
    assert.equal(await key.getAttribute('placeholder'), '已保存，留空保留原密钥')
    assert.equal(await key.getAttribute('type'), 'password')
    assert.equal(await key.getAttribute('autocomplete'), 'new-password')
    assert.equal(await proxyStatus.locator('input[type=url]').count(), 1)
    await test.click()
    const connected = proxyStatus.getByText('连接成功，家庭媒体库（服务 ID current-server）')
    await connected.waitFor()
    assert.deepEqual(writes.shift(), { p: '/api/admin/emby/test', body: { url: proxy.url, apiKey: '' } })
    await key.fill('temporary')
    assert.equal(await connected.count(), 0)
    await key.fill('')
    await runtimeStatus.filter({ hasText: '监听 :' }).waitFor()
    assert.equal(await downloadSwitch.isChecked(), false)
    assert.equal(await page.getByText('部署与工具', { exact: false }).count(), 0)
    assert.equal(await page.getByRole('heading', { name: '访问设置', exact: true }).count(), 0)
    assert.equal(await page.getByLabel('提供给用户的 Emby 连接地址', { exact: false }).count(), 0)
    assert.equal(await proxyStatus.getByRole('button', { name: '保存下载设置', exact: true }).count(), 0)
    const switchLabels = await proxyStatus.getByRole('switch').evaluateAll(switches => switches.map(toggle => toggle.getAttribute('aria-label')))
    assert.deepEqual(switchLabels.slice(0, 2), ['启用 302 并接管播放', '允许下载原文件'])
    const savedProxy = { ...proxy }
    await port.fill('8098')
    await downloadSwitch.press('Space')
    assert.equal(await page.locator('dialog[open]').count(), 0)
    assert(await page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))))
    await page.evaluate(async () => { await document.querySelector('#app').__vue_app__.config.globalProperties.$router.push('/emby') })
    assert.equal(new URL(page.url()).pathname, '/emby/proxy')
    await refresh.click(); await waitIdle()
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    await page.locator('.proxy-server').getByText(':8097', { exact: true }).waitFor()
    failProxyWrite = true
    await saveProxy.click()
    await proxyStatus.getByRole('alert').filter({ hasText: '模拟反代配置保存失败' }).waitFor()
    const combinedWrite = { p: '/api/admin/emby/proxy', body: { ...savedProxy, port: 8098, allowDownload: true } }
    assert.deepEqual(writes, [combinedWrite])
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    assert.deepEqual(proxy, savedProxy)
    assert.deepEqual(playbackSettings, { allowDownload: false, publicUrl: savedPublicUrl, libraryIds: savedLibraryIds })
    failProxyWrite = false
    await saveProxy.click(); await page.getByText('主 Emby 配置已保存。', { exact: true }).waitFor()
    assert.deepEqual(writes, [combinedWrite, combinedWrite])
    assert.deepEqual(playbackSettings, { allowDownload: true, publicUrl: savedPublicUrl, libraryIds: savedLibraryIds })
    assert.deepEqual(proxy, { ...savedProxy, port: 8098 })
    assert.equal(await port.inputValue(), '8098')
    const before = writes.length
    await port.fill('65536'); await saveProxy.click()
    assert.equal(await port.evaluate(el => el.validity.valid), false); assert.equal(writes.length, before)
    await port.fill('8098')
    await page.getByRole('switch', { name: '启用 302 并接管播放', exact: true }).press('Space')
    await page.getByText('待保存后停止入口', { exact: true }).waitFor()
    assert.equal(await runtimeStatus.textContent(), '监听 :8098')
    await page.getByRole('switch', { name: '启用 302 并接管播放', exact: true }).press('Space')
    const upstream = page.getByLabel('Emby 原服务器地址', { exact: false })
    await upstream.fill(''); await saveProxy.click()
    assert.equal(await upstream.evaluate(el => el.validity.valid), false); assert.equal(writes.length, before)
    await upstream.fill('http://emby:8096')
    await port.fill('8100')
    await downloadSwitch.press('Space')
    await proxyStatus.getByRole('button', { name: '还原', exact: true }).click()
    assert.equal(await port.inputValue(), '8098')
    assert.equal(await downloadSwitch.isChecked(), true)
    assert.equal(await proxyStatus.getByRole('button', { name: '还原', exact: true }).count(), 0)
    assert.equal(writes.length, before)
    const cacheMinutes = page.locator('#proxy-cache-minutes')
    assert.equal(await page.getByLabel('Emby 中对应 STRM 根目录的路径', { exact: false }).count(), 0)
    await cacheMinutes.fill('31')
    await saveProxy.click()
    assert.equal(await cacheMinutes.evaluate(el => el.validity.rangeOverflow), true)
    assert.equal(writes.length, before)
    await cacheMinutes.fill('0')
    // 调试日志立即生效，后续保存反代时不覆盖全局开关。
    let finishDebug
    holdDebug = new Promise(resolve => { finishDebug = resolve })
    await logSwitch.press('Space')
    assert(await logSwitch.isDisabled())
    assert(await saveProxy.isDisabled())
    finishDebug()
    const debugHint = '新请求详情仅存内存（非 DEBUG 摘要写入日志文件），隐藏敏感头，主/副 Emby 共用。'
    await page.getByRole('status').filter({ hasText: '已开启全站反代调试日志。' + debugHint }).waitFor()
    assert.equal(await page.locator('.proxy-debug [title]').getAttribute('title'), debugHint)
    assert(await logSwitch.isChecked())
    assert.equal(await cacheMinutes.inputValue(), '0')
    assert.deepEqual(writes.slice(before), [{ p: '/api/admin/emby/proxy/debug', body: { debug: true } }])
    failDebug = true
    await page.locator('.proxy-debug .setting-switch').click()
    await page.getByRole('alert').filter({ hasText: '模拟调试切换失败' }).waitFor()
    assert(await logSwitch.isChecked())
    assert.deepEqual(writes.at(-1), { p: '/api/admin/emby/proxy/debug', body: { debug: false } })
    failDebug = false
    await saveProxy.click(); await waitIdle()
    assert.deepEqual(writes.at(-1).body, { ...savedProxy, port: 8098, directLinkCacheMinutes: 0 })
    assert(await logSwitch.isChecked())
    assert.equal(playbackSettings.allowDownload, true)
    await page.locator('.proxy-debug .setting-switch').click()
    await page.getByRole('status').filter({ hasText: '已关闭全站反代调试日志' }).waitFor()
    assert.equal(await logSwitch.isChecked(), false)
    await port.fill('8100'); await discard()

    await page.mouse.move(0, 0)
    // 检查不同尺寸和主题下的标题和横向溢出。
    fs.mkdirSync(path.join(__dirname, '../test-results'), { recursive: true })
    for (const theme of ['light', 'dark']) {
      await page.evaluate(theme => document.documentElement.classList.toggle('dark', theme === 'dark'), theme)
      for (const [width, height] of [[1440,1000],[1024,900],[768,1024],[390,844],[375,812],[320,740],[844,390]]) {
        await page.setViewportSize({ width, height })
        await page.evaluate(() => window.scrollTo(0, 0))
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, theme + width)
        const title = page.locator(width < 640 ? '.workbench-header .mobile-centered-title' : '.management-heading h1')
        assert.equal(await title.innerText(), 'Emby 助手')
        assert.ok(await title.evaluate(el => el.getBoundingClientRect().width) > 1)
        const proxyCards = await page.locator('.proxy-server-grid > *').evaluateAll(cards => cards.map(card => card.getBoundingClientRect().toJSON()))
        assert.equal(proxyCards.length, 1)
        assert(proxyCards[0].width <= 560)
        assert(await page.locator('.proxy-card,.proxy-fields,.proxy-policy,.proxy-strip').evaluateAll(nodes => nodes.every(el => el.scrollWidth <= el.clientWidth)), '内联配置布局 ' + width)
        await page.screenshot({ path: path.join(__dirname, '../test-results/proxy-page-' + theme + '-' + width + '.png'), fullPage: true })
      }
    }
    // 一侧读取缓慢时，另一侧可以继续编辑。端口回填只更新校验，不覆盖已输入的草稿。
    secondaries = [{ id: 'family', name: '家庭影院', serverName: '家庭 Emby', serverId: 'family-server',
      proxyPort: 9098, url: 'http://family:8096', proxyEnabled: true, listening: true, hasApiKey: true,
      allowDownload: false, defaultSource: 'primary', bindingCount: 0 }]
    const secondary = page.getByRole('article', { name: '家庭影院', exact: true })
    const editSecondary = secondary.getByLabel('监听端口')
    const saveSecondary = secondary.getByRole('button', { name: '保存', exact: true })
    const discardSecondary = () => secondary.getByRole('button', { name: '还原', exact: true }).click()
    let release
    holdPrimary = new Promise(resolve => { release = resolve })
    await refresh.click()
    await secondary.getByText(':9098').waitFor()
    assert(await test.isDisabled())
    assert(await refresh.isDisabled())
    await editSecondary.fill('8098')
    assert(await saveSecondary.isEnabled())
    release()
    holdPrimary = undefined
    await page.getByRole('alert').filter({ hasText: '已由主 302' }).waitFor()
    assert(await saveSecondary.isDisabled())
    assert.equal(await editSecondary.inputValue(), '8098')
    await discardSecondary()
    await waitIdle()
    holdSecondary = new Promise(resolve => { release = resolve })
    await refresh.click()
    await test.and(page.locator(':enabled')).waitFor()
    assert(await editSecondary.isDisabled())
    assert(await refresh.isDisabled())
    await port.fill('9098')
    assert(await saveProxy.isEnabled())
    release()
    holdSecondary = undefined
    await proxyStatus.getByRole('alert').filter({ hasText: '已由副 Emby' }).waitFor()
    assert(await saveProxy.isDisabled())
    assert.equal(await port.inputValue(), '9098')
    await discard()
    await waitIdle()

    // 主服刷新失败时，不以默认端口或陈旧端口阻止副服提交。
    failProxyRead = true
    await refresh.click(); await waitIdle()
    await runtimeStatus.filter({ hasText: '状态未读取' }).waitFor()
    assert(await test.isDisabled())
    for (const value of ['8097', '8098']) {
      await editSecondary.fill(value)
      assert(await saveSecondary.isEnabled())
    }
    await discardSecondary()
    failProxyRead = false
    // 即使接口返回成功，缺少端口也不能凭空占用默认端口。
    const savedPort = proxy.port
    delete proxy.port
    await refresh.click(); await waitIdle()
    await page.getByRole('alert').filter({ hasText: '未返回有效的主 Emby 监听端口' }).waitFor()
    await editSecondary.fill('8097')
    assert(await saveSecondary.isEnabled())
    await discardSecondary()
    proxy.port = savedPort
    runtimeError = '主服端口被占用'
    failSecondaryRead = true
    await refresh.click(); await waitIdle()
    await proxyStatus.getByRole('alert').filter({ hasText: runtimeError }).waitFor()
    await runtimeStatus.filter({ hasText: '运行异常' }).waitFor()
    await proxyStatus.getByText('配置已启用，当前未监听。').waitFor()
    const secondaryError = page.getByRole('alert').filter({ hasText: '模拟副服读取失败' })
    assert(await add.isDisabled())
    assert(await editSecondary.isDisabled())
    await port.fill('9098')
    assert(await saveProxy.isEnabled())
    await discard()
    failSecondaryRead = false
    await secondaryError.getByRole('button', { name: '重试读取' }).click()
    await add.and(page.locator(':enabled')).waitFor()
    // 运行错误本身不会触发离页拦截，允许直接恢复监听。
    assert(await noPending())
    const beforeApply = writes.length
    await applyProxy.click(); await waitIdle()
    await runtimeStatus.filter({ hasText: '监听 :8098' }).waitFor()
    assert.deepEqual(writes.slice(beforeApply), [{ p: '/api/admin/emby/proxy', body: { ...savedProxy, port: 8098, directLinkCacheMinutes: 0 } }])
    assert(await noPending())
    stopped = true
    await refresh.click(); await waitIdle()
    await runtimeStatus.filter({ hasText: '已停止' }).waitFor()
    assert(await noPending())
    await applyProxy.click(); await waitIdle()
    await runtimeStatus.filter({ hasText: '监听 :8098' }).waitFor()
    assert.equal(writes.length, beforeApply + 2)
    assert.deepEqual(writes.at(-1), writes.at(-2))
    secondaries = []
    runtimeError = ''
    configured = false
    await refresh.click(); await waitIdle()
    await page.getByText(/115 主账号尚未登录/).waitFor()
    assert.equal(await page.getByRole('link', { name: '前往配置' }).getAttribute('href'), '/helper115')
    configured = true
    failAccountRead = true
    await page.reload(); await page.getByText('网盘状态读取失败：模拟账号读取失败', { exact: false }).waitFor()
    await waitIdle()
    assert.equal(await test.isDisabled(), false, 'account read failure must not block proxy controls')
    failProxyRead = true; failAccountRead = false
    await page.reload(); await page.getByText('模拟反代读取失败', { exact: false }).waitFor()
    await runtimeStatus.filter({ hasText: '状态未读取' }).waitFor()
    assert(await logSwitch.isDisabled())
    failProxyRead = false; await page.getByRole('button', { name: '重试读取', exact: true }).click()
    await runtimeStatus.filter({ hasText: '监听 :' }).waitFor()
    assert.equal(await saveProxy.isDisabled(), true)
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
      let finish
      if (!userPage) holdArchive = new Promise(resolve => { finish = resolve })
      await confirm.click()
      if (!userPage) {
        await warning.getByText('正在清理…').waitFor()
        for (const control of [test, refresh, add, logSwitch, page.getByRole('button', { name: '多设备并行' })]) assert(await control.isDisabled())
        finish()
        holdArchive = undefined
      }
      await warning.waitFor({ state: 'detached' })
      await page.getByText('已清理旧 Emby 本地记录，现在可以开启 302 或重新选择注册媒体库。').first().waitFor()
      assert.equal(archiveCalls().length, before + 1)
      assert.deepEqual(archiveCalls().at(-1).body, { confirmServerId: current.currentServerId })
    }
    // 连接配置读取失败只锁定主服编辑，重试不重读反代。
    failConfig = true
    await refresh.click(); await waitIdle()
    const configError = page.getByRole('alert').filter({ hasText: '模拟连接读取失败' })
    await configError.waitFor()
    assert(await test.isDisabled())
    assert(await add.isEnabled())
    const readsBeforeRetry = proxyReads
    failConfig = false
    await configError.getByRole('button', { name: '重试读取' }).click()
    await waitIdle()
    assert.equal(proxyReads, readsBeforeRetry)
    // 其他窗口停用主服并更改下载权限和端口，刷新时只保留本地缓存草稿。
    await cacheMinutes.fill('5')
    proxy = { ...proxy, enabled: false, port: 8123 }
    playbackSettings.allowDownload = false
    await refresh.click(); await waitIdle()
    assert.equal(await enabledSwitch.isChecked(), false)
    assert.equal(await downloadSwitch.isChecked(), false)
    assert.equal(await port.inputValue(), '8123')
    assert.equal(await cacheMinutes.inputValue(), '5')
    await saveProxy.click(); await waitIdle()
    assert.deepEqual(writes.at(-1), { p: '/api/admin/emby/proxy', body: { ...savedProxy, enabled: false, port: 8123, directLinkCacheMinutes: 5 } })
    // 保存前读取失败不得退回旧快照提交；重新读取后保留草稿。
    const beforeReadFailure = writes.length
    await cacheMinutes.fill('7')
    failProxyRead = true
    await saveProxy.click(); await waitIdle()
    assert.equal(writes.length, beforeReadFailure)
    failProxyRead = false
    await page.getByRole('alert').filter({ hasText: '模拟反代读取失败' }).getByRole('button', { name: '重试读取' }).click()
    await waitIdle()
    assert.equal(await cacheMinutes.inputValue(), '7')
    await discard()
    // 没有手动刷新时也要在提交前同步远端改动，冲突时不写入。
    await port.fill('8200')
    proxy.port = 8300
    const beforeConflict = writes.length
    await saveProxy.click(); await waitIdle()
    const stale = proxyStatus.getByRole('alert').filter({ hasText: '主服配置已在其他位置变更' })
    await stale.waitFor()
    assert(await saveProxy.isDisabled())
    assert.equal(await port.inputValue(), '8200')
    assert.equal(writes.length, beforeConflict)
    await discard()
    assert.equal(await port.inputValue(), '8300')
    await cacheMinutes.fill('6')
    connection = { ...connection, url: 'http://other:8096', serverId: 'other' }
    await refresh.click(); await waitIdle()
    await stale.waitFor()
    assert(await saveProxy.isDisabled())
    await discard()
    assert.equal(await urlField.inputValue(), connection.url)
    assert(await noPending())
    // 新服已验证但反代地址尚未对齐，未改草稿时仅重发反代设置。
    const beforeAddress = { ...proxy, url: connection.url }
    await applyProxy.click(); await waitIdle()
    assert.deepEqual(writes.slice(beforeConflict), [{ p: '/api/admin/emby/proxy', body: beforeAddress }])
    assert(await saveProxy.isDisabled())
    assert(await noPending())
    connection.serverId = 'current-server'
    // 首次连接：地址、密钥必填，验证失败保留输入，保存后再启用 302。
    connection = { ...connection, configured: false, url: '', serverName: '' }
    proxy = { ...proxy, enabled: false, url: '' }
    await refresh.click(); await waitIdle()
    await runtimeStatus.filter({ hasText: '已停止' }).waitFor()
    await proxyStatus.getByText('未连接').waitFor()
    const beforeSetup = writes.length
    await test.click()
    assert(await urlField.evaluate(el => el.validity.valueMissing))
    await urlField.fill('invalid')
    await test.click()
    assert(await urlField.evaluate(el => el.validity.typeMismatch))
    await urlField.fill('http://emby:8096/')
    await saveProxy.click()
    assert(await key.evaluate(el => el.validity.valueMissing))
    assert.equal(writes.length, beforeSetup)
    await key.fill('first-key')
    await test.click()
    await connected.waitFor()
    const credentials = { url: 'http://emby:8096', apiKey: 'first-key' }
    assert.deepEqual(writes.at(-1), { p: '/api/admin/emby/test', body: credentials })
    await urlField.fill('http://emby:8096')
    assert.equal(await connected.count(), 0)
    failConnection = true
    await saveProxy.click()
    await proxyStatus.getByRole('alert').filter({ hasText: '模拟密钥无效' }).waitFor()
    assert.equal(await key.inputValue(), credentials.apiKey)
    assert.equal(writes.length, beforeSetup + 2)
    failConnection = false
    await proxyStatus.getByRole('switch', { name: '启用 302 并接管播放' }).press('Space')
    await saveProxy.click()
    await runtimeStatus.filter({ hasText: '监听 :' }).waitFor()
    assert.deepEqual(writes.slice(beforeSetup + 2), [
      { p: '/api/admin/emby/connection', body: credentials },
      { p: '/api/admin/emby/proxy', body: { ...proxy, url: credentials.url, enabled: true } },
    ])
    assert.deepEqual(connection.libraryIds, [])
    assert.equal(await key.inputValue(), '')
    // 同服迁址时旧端口被占用，直接用新端口恢复，不能再次请求连接接口。
    const moved = 'http://same-server:8096', beforeMove = writes.length
    occupiedPort = proxy.port
    await urlField.fill(moved)
    await key.fill('move-key')
    await saveProxy.click(); await waitIdle()
    const occupied = proxyStatus.getByRole('alert').filter({ hasText: '原监听端口已被占用' })
    await occupied.waitFor()
    assert.equal(await key.inputValue(), '')
    assert.equal(await noPending(), false)
    const recovered = { ...proxy, url: moved, port: 8500 }
    await port.fill('8500')
    await saveProxy.click(); await waitIdle()
    assert.deepEqual(writes.slice(beforeMove), [
      { p: '/api/admin/emby/connection', body: { url: moved, apiKey: 'move-key' } },
      { p: '/api/admin/emby/proxy', body: recovered },
    ])
    assert.equal(await occupied.count(), 0)
    assert(await saveProxy.isDisabled())
    assert(await noPending())
    occupiedPort = undefined
    // 连接已持久化但成员地址迁移失败时，前端刷新基线并允许无密钥重试。
    const migrationUrl = 'http://migrated:8096'
    await urlField.fill(migrationUrl)
    await key.fill('migration-key')
    partialConnection = true
    const partialWrites = writes.length, readsBeforeMigration = summaryReads
    await saveProxy.click()
    const migrationError = proxyStatus.getByRole('alert').filter({ hasText: '成员地址同步尚未完成：模拟成员地址同步失败' })
    await migrationError.waitFor()
    await waitIdle()
    assert(summaryReads > readsBeforeMigration)
    assert.equal(writes.length, partialWrites + 1)
    assert.equal(await urlField.inputValue(), migrationUrl)
    assert.equal(await key.inputValue(), '')
    assert.equal(await key.evaluate(el => el.required), false)
    assert.equal(await proxyStatus.getByRole('button', { name: '还原' }).count(), 0)
    assert(await page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))))
    await saveProxy.click()
    await waitIdle()
    assert.deepEqual(writes.slice(partialWrites), [
      { p: '/api/admin/emby/connection', body: { url: migrationUrl, apiKey: 'migration-key' } },
      { p: '/api/admin/emby/connection', body: { url: migrationUrl, apiKey: '' } },
      { p: '/api/admin/emby/proxy', body: { ...proxy, url: migrationUrl } },
    ])
    // 还原只撤销草稿，刷新后也能继续重试同步。
    await key.fill('rotate-key')
    partialConnection = true
    await saveProxy.click()
    await migrationError.waitFor()
    await urlField.fill('http://draft:8096')
    await proxyStatus.getByRole('button', { name: '还原' }).click()
    await migrationError.waitFor()
    assert.equal(await urlField.inputValue(), migrationUrl)
    await refresh.click(); await waitIdle()
    await migrationError.waitFor()
    await saveProxy.click()
    await waitIdle()
    assert.deepEqual(writes.at(-2), { p: '/api/admin/emby/connection', body: { url: migrationUrl, apiKey: '' } })
    assert.equal(await proxyStatus.getByText(/成员地址同步未完成/).count(), 0)
    // 同地址换密钥，302 写入失败后重试不再发送凭据。
    await key.fill('second-key')
    failProxyWrite = true
    const beforeKey = writes.length
    await saveProxy.click()
    await proxyStatus.getByRole('alert').filter({ hasText: '主 Emby 连接已保存，但 302 设置尚未生效：模拟反代配置保存失败' }).waitFor()
    assert.equal(await key.inputValue(), '')
    failProxyWrite = false
    await saveProxy.click()
    await waitIdle()
    assert.deepEqual(writes.slice(beforeKey), [
      { p: '/api/admin/emby/connection', body: { url: migrationUrl, apiKey: 'second-key' } },
      { p: '/api/admin/emby/proxy', body: proxy }, { p: '/api/admin/emby/proxy', body: proxy },
    ])
    proxy.enabled = false
    await refresh.click()
    await runtimeStatus.filter({ hasText: '已停止' }).waitFor()
    await proxyStatus.getByRole('switch', { name: '启用 302 并接管播放' }).press('Space')
    await proxyStatus.getByText('待保存后启动入口').waitFor()
    const newUrl = 'http://new-server:8096'
    const beforeChange = writes.length, previousSummary = summaryReads
    await urlField.fill(newUrl)
    await saveProxy.click()
    assert(await key.evaluate(el => el.validity.valueMissing))
    assert.equal(writes.length, beforeChange)
    await key.fill('changed-key')
    await saveProxy.click()
    await proxyStatus.getByRole('alert').filter({ hasText: '主 Emby 连接已保存，但 302 设置尚未生效：已有个人账号属于另一 Emby 服务' }).waitFor()
    assert.equal(await key.inputValue(), '')
    assert.equal(await key.evaluate(el => el.required), false)
    assert.deepEqual(writes.slice(beforeChange), [
      { p: '/api/admin/emby/connection', body: { url: newUrl, apiKey: 'changed-key' } },
      { p: '/api/admin/emby/proxy', body: { ...proxy, enabled: true, url: newUrl } },
    ])
    await discard()
    await proxyStatus.getByText('新主服').waitFor()
    await warning.waitFor()
    assert(summaryReads > previousSummary)
    assert.equal(await urlField.inputValue(), newUrl)
    assert.equal(await key.inputValue(), '')
    await verifyWarning()
    failArchive = true
    await confirm.click()
    await warning.getByRole('alert').filter({ hasText: '当前 Emby 服务已变更' }).waitFor()
    failArchive = false
    current.currentServerId = 'current-server-2'
    await refresh.click()
    await clean.click()
    await warning.getByText(/current-server-2/).waitFor()
    const previousReads = proxyReads
    await confirmArchive(); await waitIdle()
    assert(proxyReads > previousReads)
    assert.equal(await proxyStatus.getByRole('alert').count(), 0)
    await proxyStatus.getByRole('switch', { name: '启用 302 并接管播放' }).press('Space')
    await saveProxy.click()
    await runtimeStatus.filter({ hasText: '监听 :' }).waitFor()
    assert(proxy.enabled)
    assert.equal(proxy.url, newUrl)
    assert.equal(writes.slice(beforeChange).filter(w => w.p.endsWith('/connection')).length, 1)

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
    assert.deepEqual([...expectedFailures], [])
    console.log('Proxy mocked UI passed: combined saves and retry, native validity, preserved settings and drafts, runtime status, seven sizes/light+dark')
  } finally { await browser.close() }
})().catch(e => { console.error(e); process.exitCode = 1 })
