// 模拟主服与副服使用相同用户 ID，检查每次操作都带正确服务身份。
const assert = require('node:assert/strict'), path = require('node:path'), os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const { inputValue, selectOption } = require('./select-menu-helpers.cjs')
const base = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const api = '/api/admin/emby/secondaries'
const adminBindings = '/api/admin/members/owner/bindings', selfBindings = '/api/me/playback/bindings'
const server = { id: 'family', name: '家庭影院', serverId: 'server-2', serverName: '家庭 Emby' }
const identity = { serverId: server.serverId, serverName: server.serverName }
const same = { serverId: 'main', memberId: 'owner', embyUserId: '42', embyName: '常用账号', loginAllowed: false }
const cross = { ...same, ...identity, serverName: server.name, isSecondary: true, embyName: '客厅账号' }
const button = (root, name) => root.getByRole('button', { name, exact: true })
const menu = (root, name) => root.getByRole('combobox', { name, exact: true })
async function focusBack(trigger) {
  await trigger.page().waitForFunction(e => e === document.activeElement, await trigger.elementHandle())
}
async function layouts(page) {
  for (const width of [375, 1440]) for (const dark of [false, true]) {
    await page.setViewportSize({ width, height: width === 375 ? 812 : 960 })
    await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
    await page.evaluate(async () => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      // 响应式侧栏可能暂停屏外动画，只等待当前可见布局的过渡。
      const transitions = document.getAnimations().filter(a => a.playState === 'running' && Number.isFinite(a.effect?.getComputedTiming().endTime))
      await Promise.race([Promise.allSettled(transitions.map(a => a.finished)), new Promise(resolve => setTimeout(resolve, 550))])
    })
    const overflow = await page.evaluate(() => [document.documentElement,
      ...document.querySelectorAll('.proxy-card,dialog[open],.secondary-editor fieldset,.member-dialog-body,[aria-label="关联 Emby 账号"],#personal-emby-binding')]
      .filter(e => e.scrollWidth > e.clientWidth).map(e => [e.tagName, e.className, e.clientWidth, e.scrollWidth]))
    assert.deepEqual(overflow, [], '布局溢出 ' + width + '/' + dark)
    assert(await page.locator('dialog[open] footer').evaluateAll(footers => footers.every(el => el.getBoundingClientRect().bottom <= innerHeight)))
  }
}
;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 }, serviceWorkers: 'block' })
    page.setDefaultTimeout(10000)
    await page.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    const errors = [], writes = []
    page.on('pageerror', e => errors.push(e.message))
    page.on('console', e => {
      if (e.type() !== 'error') return
      // 只排除下方主动模拟的路径校验请求 400。
      if (e.location().url === base + target && e.text().startsWith('Failed to load resource:') && e.text().includes('400')) return
      errors.push(e.text())
    })
    let admin = true, secondaries = [], linked = false, userReads = 0, failUsers = true, viaBinding = false
    const settings = { enabled: true, libraryIds: [], allowDownload: false }
    const target = api + '/family'
    const expectWrite = (method, url, body = null) => assert.deepEqual(writes.shift(), { method, url, body })
    await page.route('**/api/**', async route => {
      const req = route.request(), url = new URL(req.url()).pathname, method = req.method(), body = req.postDataJSON()
      if (method !== 'GET') writes.push({ method, url, body })
      let json = {}
      if (url === '/api/auth/me') json = { user: { id: 'owner', role: admin ? 'admin' : 'user', username: 'owner' } }
      else if (url.endsWith('/accounts')) json = { accounts: [] }
      else if (url.endsWith('/device-policy')) json = { mode: 'parallel', silenceSeconds: 60 }
      else if (url.endsWith('/proxy')) json = { config: { enabled: true, port: 8097, url: 'http://main:8096' }, listening: true }
      else if (url === api + '/test') json = identity
      else if (url === target + '/direct-links') json = { secondaries }
      else if (url === target + '/users') {
        userReads++
        if (failUsers) { failUsers = false; json = { serverId: 'changed', users: [] } }
        else json = { ...identity, users: [
          { embyName: '客厅账号', embyUserId: '42', bindableAsSecondary: !linked },
          { embyName: '不可关联', embyUserId: '43', bindableAsSecondary: false },
          { embyName: '管理员', embyUserId: '44', bindableAsSecondary: true, administrator: true },
        ] }
      } else if (url === api || url === target) {
        if (method === 'PATCH' && body.refreshPathMappings === 'invalid') {
          return route.fulfill({ status: 400, json: { error: '路径替换第 1 行应为：整理路径 => Emby 路径，两端须为绝对路径' } })
        }
        if (method === 'DELETE') secondaries = []
        if (method === 'PATCH' || method === 'POST') {
          const { apiKey, ...draft } = body
          secondaries = [{ ...server, ...draft, hasApiKey: true, listening: draft.proxyEnabled, bindingCount: 2, error: '' }]
        }
        json = { secondary: secondaries[0], secondaries }
      } else {
        if (url.includes('/bindings')) linked = method === 'POST'
        const bindings = linked ? [same, cross] : [same]
        if (url.startsWith('/api/admin/member-playback') || url.startsWith(adminBindings)) {
          const main = { userId: 'owner', embyId: '1', embyName: '主成员', serverId: 'main', embyState: 'active', source: 'primary', hasPersonalDrive: true, bindings }
          json = { members: [main], settings, jobs: [], leases: [], sessions: [], pending: [], proxy: { listening: true } }
        } else if (url === '/api/me/playback/children') json = { limit: 0, used: 0, items: [] }
        else if (url.startsWith('/api/me/playback')) json = {
          enabled: true, source: 'primary', stage: 'ready', embyName: '主成员', canBindEmby: true,
          canManageBindings: true, loggedInViaBinding: viaBinding, bindings, secondaryServers: [{ serverId: server.serverId, name: server.name }],
        }
      }
      await route.fulfill({ json })
    })

    await require('./member-library-mock.cjs')(page)
    await page.goto(base + '/emby/proxy')
    const panel = page.getByRole('region', { name: '副 Emby 302 服务' })
    const add = button(panel, '添加副 Emby'), dialog = page.getByRole('dialog')
    await add.click()
    await dialog.getByLabel('名称（别名）').fill('草稿')
    await page.keyboard.press('Escape')
    await button(dialog, '继续编辑').click()
    assert.equal(await dialog.getByLabel('名称（别名）').inputValue(), '草稿')
    await page.keyboard.press('Escape')
    await button(dialog, '放弃并关闭').click()
    await focusBack(add)
    await add.click()
    const name = dialog.getByLabel('名称（别名）'), key = dialog.getByLabel('API Key')
    const save = button(dialog, '保存副 Emby'), url = 'http://family.local:8096'
    const mapping = '/media/movies => /movies\n/media/tv => /tv'
    assert.equal(await inputValue(menu(dialog, '未关联用户默认来源')), 'primary')
    await name.fill(server.name)
    await dialog.getByLabel('Emby 原服务器地址').fill('ftp://family.local')
    await key.fill('test-key')
    await button(dialog, '测试连接').click()
    await dialog.getByRole('alert').waitFor()
    assert.equal(await key.inputValue(), 'test-key')
    assert.equal(writes.length, 0)
    await dialog.getByLabel('Emby 原服务器地址').fill(url)
    await button(dialog, '测试连接').click()
    await dialog.getByText(/家庭 Emby.*server-2/).waitFor()
    expectWrite('POST', api + '/test', { url, apiKey: 'test-key' })
    const toggle = async label => dialog.locator('.setting-switch').filter({ hasText: label }).click()
    await toggle('启用独立 302')
    const port = dialog.getByLabel('反代监听端口')
    await port.fill('8097')
    assert(await save.isDisabled())
    await port.fill('1023')
    assert.equal(await port.evaluate(e => e.validity.rangeUnderflow), true)
    await port.fill('9098')
    await toggle('允许下载原文件')
    await selectOption(menu(dialog, '未关联用户默认来源'), 'assigned')
    await dialog.locator('summary').click()
    const cache = dialog.getByLabel('直链缓存时间（分钟）')
    assert.equal(await cache.inputValue(), '9')
    await cache.fill('31')
    assert.equal(await cache.evaluate(e => e.validity.rangeOverflow), true)
    await cache.fill('12')
    await toggle('启用调试日志')
    await toggle('媒体整理完成后通知刷新此副 Emby')
    await dialog.getByLabel('路径替换').fill(mapping)
    await layouts(page)
    await save.click()
    await panel.getByText('监听端口 9098').waitFor()
    await focusBack(add)
    const draft = { name: server.name, url, proxyPort: 9098, proxyEnabled: true, allowDownload: true, debug: true,
      directLinkCacheMinutes: 12, defaultSource: 'assigned', refreshAfterOrganize: true, refreshPathMappings: mapping }
    expectWrite('POST', api, { ...draft, apiKey: 'test-key' })
    await panel.getByText('未关联走共享池').waitFor()
    await panel.getByText('已关联 2 个账号').waitFor()
    await layouts(page)
    const edit = button(panel, '编辑')
    await edit.click()
    assert.equal(await key.inputValue(), '')
    await button(dialog, '测试连接').click()
    await dialog.getByText(/连接成功/).waitFor()
    expectWrite('POST', api + '/test', { id: server.id, url })
    await selectOption(menu(dialog, '未关联用户默认来源'), 'deny')
    await dialog.locator('summary').click()
    await dialog.getByLabel('路径替换').fill('invalid')
    await toggle('媒体整理完成后通知刷新此副 Emby')
    await dialog.getByText(/仍会校验这些路径/).waitFor()
    assert.equal(await dialog.getByLabel('路径替换').inputValue(), 'invalid')
    await dialog.locator('summary').click()
    assert(await dialog.getByLabel('路径替换').isHidden())
    await save.click()
    await dialog.getByRole('alert').filter({ hasText: '路径替换第 1 行' }).waitFor()
    await focusBack(dialog.getByLabel('路径替换'))
    assert.equal(await dialog.getByLabel('路径替换').inputValue(), 'invalid')
    assert.equal(await dialog.getByRole('switch', { name: '媒体整理完成后通知刷新此副 Emby' }).isChecked(), false)
    expectWrite('PATCH', target, { ...draft, defaultSource: 'deny', refreshAfterOrganize: false, refreshPathMappings: 'invalid' })
    await layouts(page)
    await dialog.getByLabel('路径替换').fill(mapping)
    await save.click()
    await panel.getByText('仅限已关联用户').waitFor()
    await focusBack(edit)
    expectWrite('PATCH', target, { ...draft, defaultSource: 'deny', refreshAfterOrganize: false })
    await edit.click()
    await dialog.getByLabel('路径替换').waitFor()
    assert.equal(await dialog.getByLabel('路径替换').inputValue(), mapping)
    await page.keyboard.press('Escape')
    await focusBack(edit)
    await button(panel, '清空直链缓存').click()
    await panel.getByText(/已清空/).waitFor()
    expectWrite('DELETE', target + '/direct-links')
    await button(panel, '删除').click()
    await panel.getByText(/同步解除 2 个本地跨服关联并停止 302 监听，不会删除/).waitFor()
    assert.equal(writes.length, 0)
    await layouts(page)
    await button(panel, '取消').click()
    await focusBack(button(panel, '删除'))
    // 停止与运行异常两种状态均不能提交清缓存。
    const running = secondaries[0]
    secondaries = [{ ...running, proxyEnabled: false, listening: false }]
    await button(page, '刷新状态').click()
    await panel.getByText('已停止', { exact: true }).waitFor()
    assert(await button(panel, '清空直链缓存').isDisabled())
    secondaries = [{ ...running, listening: false, error: '副服端口已被占用' }]
    await button(page, '刷新状态').click()
    await panel.getByText('运行异常', { exact: true }).waitFor()
    await panel.getByRole('alert').filter({ hasText: '副服端口已被占用' }).waitFor()
    assert(await button(panel, '清空直链缓存').isDisabled())
    secondaries = [running]

    await page.goto(base + '/users/list')
    const manage = button(page, '管理用户 主成员')
    await manage.click()
    await button(dialog, '关联账号').click()
    const picker = dialog.getByRole('navigation', { name: '选择 Emby 服务' })
    assert.equal(userReads, 0)
    await button(picker, server.name).click()
    await dialog.getByText(/服务身份已变更/).waitFor()
    await button(dialog, '重试读取').click()
    const candidates = dialog.locator('.candidate input')
    await candidates.first().waitFor()
    assert.deepEqual(await candidates.evaluateAll(items => items.map(el => el.value)), ['42'])
    await dialog.getByRole('radio', { name: '客厅账号' }).check()
    const bind = button(dialog, '确认关联')
    assert(await bind.isDisabled())
    await dialog.getByRole('checkbox', { name: /我已知晓/ }).check()
    await layouts(page)
    await bind.click()
    await dialog.getByText('跨服仅播放').waitFor()
    assert.equal(userReads, 2)
    expectWrite('POST', adminBindings, { serverId: server.serverId, embyUserId: '42', confirmPersonalShare: true })
    const row = root => root.getByRole('group', { name: '客厅账号', exact: true })
    async function checkRow(root) {
      await row(root).getByText('副服 家庭影院').waitFor()
      await row(root).getByText('跨服仅播放').waitFor()
      assert.equal(await row(root).getByRole('switch').count(), 0)
      assert.equal(await button(row(root), '关闭登录').count(), 0)
      await root.getByText('常用账号', { exact: true }).waitFor()
    }
    await dialog.getByText('副服 · 家庭影院', { exact: true }).last().waitFor()
    assert.equal(await button(dialog, '关闭登录').count(), 0)
    await button(dialog, '解除关联').click()
    assert.equal(await page.locator('dialog[open]').count(), 1)
    await button(dialog, '确认解绑').click()
    await button(dialog, '客厅账号').waitFor({ state: 'detached' })
    await button(dialog, '关联账号').click()
    await button(picker, server.name).click()
    await candidates.waitFor()
    assert.equal(userReads, 3)
    expectWrite('DELETE', adminBindings + '/server-2/42')
    await page.keyboard.press('Escape')
    await focusBack(manage)

    admin = false
    await page.goto(base + '/account/playback')
    const section = page.getByRole('region', { name: '关联 Emby 账号' })
    const open = button(section, '添加关联账号')
    await open.click()
    const password = dialog.getByLabel('Emby 密码')
    const login = dialog.getByRole('checkbox')
    await login.check()
    await password.fill('previous-password')
    await selectOption(menu(dialog, '目标 Emby 服务器'), server.serverId)
    assert(await login.isDisabled())
    assert.equal(await login.isChecked(), false)
    assert.equal(await password.inputValue(), '')
    await dialog.getByLabel('Emby 用户名').fill('客厅账号')
    await password.fill('mock-secret')
    await layouts(page)
    await button(dialog, '确认关联').click()
    await checkRow(section)
    await focusBack(open)
    expectWrite('POST', selfBindings, { username: '客厅账号', password: 'mock-secret', serverId: server.serverId, loginAllowed: false })
    await open.click()
    assert.equal(await password.inputValue(), '')
    assert(await login.isEnabled())
    await page.keyboard.press('Escape')
    await layouts(page)
    // 兼容仅带服务名称的条目，异常登录位也不能让跨服条目出现登录开关。
    delete cross.isSecondary
    cross.loginAllowed = true
    await page.reload()
    await checkRow(section)
    viaBinding = true
    await page.reload()
    await checkRow(section)
    assert.equal(await section.locator('button,input').count(), 0)
    viaBinding = false
    await page.reload()
    await button(row(section), '解除关联').click()
    await button(row(section), '确认解除').click()
    await section.getByText('已解除本地关联。').waitFor()
    expectWrite('DELETE', selfBindings + '/server-2/42')

    admin = true
    await page.goto(base + '/emby/proxy')
    await button(panel, '删除').click()
    await button(panel, '确认删除').click()
    await panel.getByText('已删除副 Emby 配置。').waitFor()
    expectWrite('DELETE', target)
    assert.equal(await panel.getByRole('article').count(), 0)
    assert.deepEqual(writes, [])
    assert.deepEqual(errors, [])
    console.log('副 Emby 配置、草稿、独立端口、清缓存、删除确认、管理端与个人中心跨服关联、同 ID 隔离、只读保护、焦点与双主题布局通过')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
