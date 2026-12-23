// 管理端全流程仅访问浏览器内的模拟接口，主副服刻意使用相同账号 ID。
const path = require('node:path'), os = require('node:os'), fs = require('node:fs'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const libraryPath = '/api/admin/members/emby-libraries'
const root = '/api/admin/members/owner'
const catalog = ['电影', '动漫', '纪录片', '剧集', '限制级', '音乐会'].map((name, i) => ({ name, id: String(i), guid: 'guid-' + i }))
const access = (...ids) => ({ known: true, all: false, libraries: ids.map(i => catalog[i]), totalCount: catalog.length })
const base = (id, embyName, options) => ({ userId: id, embyId: id, serverId: 'main', embyState: 'active', embyName, source: 'primary', disabled: false,
  driveStatus: { state: 'ready', message: '最近检查通过', checkedAt: '2026-12-01T05:00:00Z' }, libraryAccess: access(0, 1), ...options })
const owner = base('owner', 'lixin', { note: '老李', hasPersonalDrive: true, bindings: [
  { serverId: 'main', embyUserId: 'shared', embyName: 'lixin18', note: '家庭', libraryAccess: access(4), memberId: 'owner', loginAllowed: true },
  { serverId: 'other', isSecondary: true, serverName: '影院4K', embyUserId: 'shared', embyName: 'lixin_4k', libraryAccess: access(3), memberId: 'owner' },
] })
const pool = base('pool', 'pool-user', { source: 'assigned', bindableAsSecondary: true, requiresSourceOverride: true })
const members = [owner, base('shared', 'lixin18', { boundToMemberId: 'owner', embyState: 'disabled', disabled: true, libraryAccess: access(4) }), pool,
  base('blocked', 'blocked', { bindBlockReason: '已有独立限制' }), base('admin', 'admin', { administrator: true }),
  base('orphan', 'orphan', { boundToMemberId: 'missing' })]
const settings = { enabled: true, libraryIds: [], allowDownload: false }
const result = () => ({ members, settings, proxy: { listening: true }, sessions: [], jobs: [], pending: [] })
const button = (root, name) => root.getByRole('button', { name, exact: true })

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 970 }, serviceWorkers: 'block' })
    page.setDefaultTimeout(6500)
    const reads = [], writes = [], errors = []
    let failRead = true, failWrite = '', missingIdentity = false, directoryReads = 0
    await page.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    page.on('pageerror', e => errors.push(e.message))
    page.on('dialog', d => { errors.push(d.message()); void d.dismiss() })
    page.on('console', m => {
      // 只排除本脚本主动模拟的媒体库写入失败。
      if (m.location().url === origin + libraryPath && m.text().includes('503')) return
      if (m.type() === 'error' || m.text().includes('[Vue warn]')) errors.push(m.text())
    })
    await page.route('**/api/**', async route => {
      const req = route.request(), url = new URL(req.url()), p = url.pathname, data = req.postDataJSON()
      let json = result()
      if (req.method() !== 'GET') writes.push([req.method(), p, data])
      if (p === '/api/auth/me') json = { user: { id: 'admin', role: 'admin', username: 'admin' } }
      else if (p.endsWith('/member-playback/users')) directoryReads++
      else if (p === libraryPath) {
        const { embyUserId, serverId } = data || Object.fromEntries(url.searchParams)
        if (!data) reads.push([serverId, embyUserId])
        else {
          assert.equal(req.method(), 'PATCH')
          assert.ok(serverId?.trim())
          if (failWrite === 'http') return route.fulfill({ status: 503, json: { error: '模拟写入失败' } })
        }
        if (failRead) {
          failRead = false
          return route.fulfill({ json: { embyUserId: 'changed', serverId } })
        }
        const target = owner.bindings.find(b => b.serverId === serverId && b.embyUserId === embyUserId) || members.find(m => m.embyId === embyUserId)
        if (data && !failWrite) target.libraryAccess = { known: true, all: data.all, libraries: catalog.filter(l => data.enabledGuids.includes(l.guid)) }
        const { all, libraries } = target.libraryAccess
        json = { serverId: missingIdentity ? ' ' : serverId || 'main', embyUserId, isSecondary: serverId === 'other', administrator: !!target.administrator, all,
          enabledGuids: [...libraries.map(l => l.guid), ...(!data ? ['removed-guid', ''] : [])], libraries: catalog, libraryAccess: target.libraryAccess }
        if (data && failWrite === 'missingServer') Object.assign(json, { serverId: '', all: data.all, libraryAccess: access() })
      } else if (p === root + '/note') {
        owner.note = data.note
        // 本地快照没有实时媒体库和状态，副服名也可能仍为旧值。
        json = { ...result(), userId: owner.userId, note: data.note, members: members.map(({ libraryAccess, embyState, ...m }) => ({
          ...m, bindings: m.bindings?.map(({ libraryAccess, ...b }) => b.isSecondary ? { ...b, embyName: '旧副服账号名' } : b),
        })) }
      } else if (p.endsWith('/blocked/settings')) {
        const target = members.find(m => m.userId === 'blocked')
        target.source = data.source
        delete target.requiresSourceOverride
        delete target.bindBlockReason
        target.bindableAsSecondary = true
        target.libraryAccess = access(5)
        json = { ...result(), members: members.map(({ libraryAccess, embyState, ...m }) => m) }
      } else if (p === root + '/bindings') {
        pool.boundToMemberId = owner.userId
        const binding = { serverId: 'main', embyUserId: data.embyUserId, embyName: pool.embyName, note: data.note, libraryAccess: pool.libraryAccess }
        owner.bindings.push(binding)
        json = { ...result(), binding }
      } else if (p.startsWith(root + '/bindings/')) {
        const [, serverId, id] = p.slice((root + '/bindings').length).split('/')
        const binding = owner.bindings.find(b => b.serverId === serverId && b.embyUserId === id)
        if (data) Object.assign(binding, data)
        else owner.bindings = owner.bindings.filter(b => b !== binding)
        json = { ...result(), binding }
      }
      await route.fulfill({ json })
    })
    await page.goto(origin + '/users/list')
    const row = page.locator('article[aria-label="lixin"]'), dialog = page.locator('dialog.member-dialog[open]')
    const click = name => button(dialog, name).click()
    const search = page.getByRole('searchbox')
    const visible = page.locator('article.user-card:visible')
    const shot = path.join(__dirname, '../test-results/member-accounts')
    fs.mkdirSync(shot, { recursive: true })
    async function layouts(label) {
      for (const width of [375, 1440]) for (const dark of [false, true]) {
        await page.setViewportSize({ width, height: width === 375 ? 812 : 970 })
        await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
        await page.waitForTimeout(360)
        const overflow = await page.evaluate(() => [document.documentElement, ...document.querySelectorAll('.users-list,dialog[open],.member-dialog-body,.member-focus,.account-panel,.member-person,.member-dialog-footer')]
          .filter(el => el.scrollWidth > el.clientWidth).map(el => [el.className, el.scrollWidth, el.clientWidth]))
        assert.deepEqual(overflow, [], label + '/' + width + '/' + dark)
        if (label !== 'rows') {
          assert.equal(await page.locator('dialog[open]').count(), 1)
          const bounds = await dialog.boundingBox()
          assert.ok(Math.abs(bounds.x * 2 + bounds.width - width) <= 6)
          if (width === 1440) assert.equal(bounds.width, 630)
        }
        await page.screenshot({ path: path.join(shot, label + '-' + width + (dark ? '-dark' : '') + '.png') })
      }
    }
    await row.waitFor()
    assert.equal(await visible.count(), 4)
    assert.equal(await page.locator('article[aria-label="lixin18"]').count(), 0)
    await page.getByText('含 2 个关联账号').waitFor()
    await row.getByText('主服 2 个 · 副服 1 个').waitFor()
    assert.equal(await row.locator('details,summary,[aria-expanded]:not(.member-manage-button)').count(), 0)
    await layouts('rows')
    await page.locator('.users-filters label').filter({ hasText: '需关注' }).click()
    assert.equal(await visible.count(), 1)
    assert(await row.isVisible())
    await page.locator('.users-filters label').filter({ hasText: '全部' }).click()
    for (const term of ['老李', '18', '家庭', '限制级', '影院4K', 'lixin_4k', '剧集']) {
      await search.fill(term)
      assert.equal(await visible.count(), 1, term)
      assert(await row.isVisible())
    }
    await search.fill('orphan')
    await button(page, '查看记录 orphan').click()
    assert.equal(await button(dialog, '115 与设置').count(), 0)
    assert.equal(await button(dialog, '编辑本地备注').count(), 0)
    await page.keyboard.press('Escape')
    await search.fill('')
    await row.locator('.member-emby').click()
    await click('重试读取')
    await dialog.getByText('电影', { exact: true }).waitFor()
    await dialog.getByText('可见媒体库（已选 2 / 6）').waitFor()
    assert(await button(dialog, '保存媒体库').isDisabled())
    await layouts('libraries')
    const edit = async (label, value) => {
      await click(label)
      const field = dialog.getByRole('textbox', { name: label })
      assert.equal(await field.getAttribute('maxlength'), '40')
      await field.fill(value)
      await click('保存')
      await field.waitFor({ state: 'detached' })
    }
    const beforeNote = directoryReads
    await edit('编辑本地备注', '')
    assert.deepEqual(writes.shift(), ['PATCH', root + '/note', { note: '' }])
    await row.getByRole('heading', { name: 'lixin' }).waitFor()
    await edit('编辑本地备注', '李先生')
    assert.deepEqual(writes.shift(), ['PATCH', root + '/note', { note: '李先生' }])
    await row.getByText('李先生').waitFor()
    await button(dialog, 'lixin_4k').waitFor()
    await dialog.getByRole('button', { name: 'lixin_4k' }).and(dialog.locator(':enabled')).waitFor()
    assert.equal(directoryReads, beforeNote + 2)
    await click('清空')
    await click('lixin18')
    await click('继续编辑')
    assert.equal(await dialog.locator('.library-grid input:checked').count(), 0)
    await click('115 与设置')
    await click('放弃并切换')
    await click('Emby 账号与媒体库')
    assert.equal(await dialog.locator('.library-grid input:checked').count(), 2)
    await dialog.getByRole('checkbox', { name: '纪录片' }).check()
    await page.evaluate(() => document.querySelector('.users-page-actions a').click())
    await click('继续编辑')
    assert.equal(new URL(page.url()).pathname, '/users/list')
    await page.keyboard.press('Escape')
    await click('继续编辑')
    await click('保存媒体库')
    await dialog.getByText('可见媒体库已保存。').waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'main', embyUserId: 'owner', all: false, enabledGuids: catalog.slice(0, 3).map(l => l.guid) }])
    await click('lixin18')
    await dialog.getByText('可登个人中心').waitFor()
    await edit('编辑关联备注', '客厅')
    assert.deepEqual(writes.shift(), ['PATCH', root + '/bindings/main/shared', { note: '客厅' }])
    await dialog.getByText('可登个人中心').waitFor()
    await click('清空')
    await click('保存媒体库')
    await dialog.getByText('可见媒体库已保存。').waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'main', embyUserId: 'shared', all: false, enabledGuids: [] }])
    await click('lixin_4k')
    await edit('编辑关联备注', '高清')
    assert.deepEqual(writes.shift(), ['PATCH', root + '/bindings/other/shared', { note: '高清' }])
    await dialog.locator('.setting-switch').click()
    await click('保存媒体库')
    await dialog.getByText('可见媒体库已保存。').waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'other', embyUserId: 'shared', all: true, enabledGuids: [] }])
    await click('lixin18')
    assert.equal(await dialog.locator('.library-grid input:checked').count(), 0)
    assert.deepEqual(reads, [['main', 'owner'], ['main', 'owner'], ['main', 'shared'], ['other', 'shared']])
    await page.keyboard.press('Escape')
    await search.fill('全部媒体库')
    assert(await row.isVisible())
    await search.fill('')
    await button(row, '管理用户 lixin').click()
    await click('lixin_4k')
    await dialog.getByText('可见媒体库（已选 6 / 6）').waitFor()
    // 失败和成功状态码下的未确认结果都要淘汰缓存，重新进入必须再次读取。
    for (const mode of ['http', 'unconfirmed', 'missingServer']) {
      failWrite = mode
      const count = reads.filter(([server]) => server === 'other').length
      await dialog.locator('.setting-switch').click()
      await click('保存媒体库')
      await dialog.getByRole('alert').filter({ hasText: mode === 'http' ? '模拟写入失败' : '写入未确认' }).waitFor()
      assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'other', embyUserId: 'shared', all: false, enabledGuids: [] }])
      failWrite = ''
      await click('lixin18')
      await click('放弃并切换')
      await click('lixin_4k')
      await dialog.getByText('可见媒体库（已选 6 / 6）').waitFor()
      assert.equal(reads.filter(([server]) => server === 'other').length, count + 1)
    }
    await click('解除关联')
    assert.equal(await page.locator('dialog[open]').count(), 1)
    await click('确认解绑')
    await button(dialog, 'lixin_4k').waitFor({ state: 'detached' })
    assert.deepEqual(writes.shift(), ['DELETE', root + '/bindings/other/shared', null])
    await click('关联账号')
    await dialog.getByText('当前独立共享池').waitFor()
    await dialog.getByText('媒体库：电影、动漫').waitFor()
    await dialog.locator('summary').click()
    await dialog.getByText(/已有独立限制/).waitFor()
    await dialog.getByRole('radio', { name: pool.embyName }).check()
    await dialog.getByPlaceholder('选填备注').fill('副号')
    const confirm = button(dialog, '确认关联')
    assert(await confirm.isDisabled())
    await dialog.getByRole('checkbox', { name: /独立动态共享池/ }).check()
    assert(await confirm.isDisabled())
    await dialog.getByRole('checkbox', { name: /个人 115 网盘/ }).check()
    await layouts('binding')
    await confirm.click()
    await button(dialog, 'pool-user').waitFor()
    assert.equal(await button(dialog, 'pool-user').getAttribute('aria-pressed'), 'true')
    assert.deepEqual(writes.shift(), ['POST', root + '/bindings', { embyUserId: 'pool', note: '副号', confirmPersonalShare: true, confirmOverrideSource: true }])
    await page.keyboard.press('Escape')
    assert(await button(row, '管理用户 lixin').evaluate(el => el === document.activeElement))
    assert.equal(await page.locator('article[aria-label="pool-user"]').count(), 0)
    assert.equal(await page.locator('.users-toolbar h2 span').innerText(), '3')
    await button(page, '管理用户 blocked').click()
    await click('清空')
    await click('保存媒体库')
    await page.locator('article[aria-label="blocked"]').getByText('未授权媒体库').waitFor()
    await page.keyboard.press('Escape')
    assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'main', embyUserId: 'blocked', all: false, enabledGuids: [] }])
    const blocked = members.find(m => m.userId === 'blocked')
    Object.assign(blocked, { serverId: '', source: 'assigned', bindableAsSecondary: false, requiresSourceOverride: true, libraryAccess: { known: true, all: true, libraries: [] } })
    await page.reload()
    await row.waitFor()
    await search.fill('全部媒体库')
    const blockedRow = page.locator('article[aria-label="blocked"]')
    assert(await blockedRow.isVisible())
    assert(!await row.isVisible())
    await search.fill('')
    missingIdentity = true
    await button(blockedRow, '管理用户 blocked').click()
    await dialog.getByText(/缺少 Emby 服务 ID/).waitFor()
    assert.equal(await button(dialog, '保存媒体库').count(), 0)
    missingIdentity = false
    await click('重试读取')
    await dialog.locator('.setting-switch').click()
    await click('保存媒体库')
    await dialog.getByText('可见媒体库已保存。').waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', libraryPath, { serverId: 'main', embyUserId: 'blocked', all: false, enabledGuids: [] }])
    await click('115 与设置')
    await dialog.locator('.member-source-option').filter({ has: page.getByRole('radio', { name: '主网盘', exact: true }) }).click()
    const beforeSave = directoryReads
    await click('保存更改')
    await dialog.getByText('设置已保存。').waitFor()
    await blockedRow.getByText('音乐会').waitFor()
    assert.equal(directoryReads, beforeSave + 1)
    assert.equal(writes.shift()[1], '/api/admin/member-playback/blocked/settings')
    await page.keyboard.press('Escape')
    await button(row, '管理用户 lixin').click()
    await click('关联账号')
    await dialog.getByRole('radio', { name: 'blocked' }).check()
    assert.equal(await dialog.getByText('当前独立共享池').count(), 0)
    assert.equal(await dialog.getByRole('checkbox', { name: /独立动态共享池/ }).count(), 0)
    assert.equal(await dialog.getByText(/已有独立限制/).count(), 0)
    await dialog.getByText('媒体库：音乐会').waitFor()
    assert.deepEqual(writes, [])
    assert.deepEqual(errors, [])
    console.log('用户聚合搜索、孤儿记录、主副服身份隔离、备注、媒体库缓存和读写、修改保护、解绑与双重确认、响应式布局通过')
  } finally { await browser.close() }
})().catch(e => { console.error(e); process.exitCode = 1 })
