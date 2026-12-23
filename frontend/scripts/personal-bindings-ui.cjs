// 两端共用同一组模拟账号，所有写操作均在浏览器路由中处理。
const assert = require('node:assert/strict')
const path = require('node:path'), os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const button = (root, name) => root.getByRole('button', { name, exact: true })
const serverId = 'server/a'
const member = (id, extra = {}) => ({
  userId: id, embyId: id + '-id', embyName: id, serverId, embyState: 'active', disabled: false,
  source: 'primary', childUsed: 0, childLimit: 0, stage: 'ready', ...extra,
})
// 仅后端可见的待绑定个人网盘也必须提前确认共享影响。
const main = member('Owner', { userId: 'main/user', hasPersonalDrive: true, personalDrive: { connected: false } })
const alias = member('Second', { embyId: 'id/second', bindableAsSecondary: true })
const others = [
  member('Ineligible', { bindableAsSecondary: false }),
  member('OmittedFalse'),
  member('AdminTwo', { administrator: true, bindableAsSecondary: true }),
  member('Admin', { administrator: true }), member('Other', { serverId: 'other' }),
  member('Child', { playbackOnly: true }), member('Parent', { childUsed: 1 }),
  member('Drive', { personalDrive: { uid: '123', connected: false } }),
  member('Pool', { source: 'assigned' }), member('Restricted', { proxyPlaybackDisabled: true }), member('Taken', { boundToMemberId: 'x' }),
  member('Linked', { bindings: [{ embyUserId: 'taken', embyName: 'Taken' }] }),
]
const binding = { serverId, memberId: main.userId, embyName: alias.embyName, embyUserId: alias.embyId, createdAt: 1, updatedAt: 1, loginAllowed: false }
const suffix = '/server%2Fa/id%2Fsecond'
const adminBase = '/api/admin/members/main%2Fuser/bindings', userBase = '/api/me/playback/bindings'
const settings = { enabled: true, libraryIds: [], allowDownload: false }

async function layouts(page) {
  for (const width of [1440, 375]) for (const dark of [false, true]) {
    await page.setViewportSize({ width, height: 850 })
    await page.evaluate(value => document.documentElement.classList.toggle('dark', value), dark)
    await page.evaluate(async () => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      await Promise.all(document.getAnimations().filter(a => Number.isFinite(a.effect?.getComputedTiming().endTime)).map(a => a.finished.catch(() => {})))
    })
    const overflow = await page.evaluate(() => [document.documentElement, ...document.querySelectorAll('dialog[open], .member-dialog-body, [aria-label="关联 Emby 账号"], #personal-emby-binding')]
      .filter(el => el.scrollWidth > el.clientWidth).map(el => [el.tagName, el.className, el.clientWidth, el.scrollWidth]))
    assert.deepEqual(overflow, [], '布局溢出 ' + width + '/' + dark)
  }
}
async function focusRestored(trigger) {
  await trigger.page().waitForFunction(el => el === document.activeElement, await trigger.elementHandle())
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ serviceWorkers: 'block' })
    page.setDefaultTimeout(8000)
    const errors = [], writes = []
    page.on('pageerror', e => errors.push(e.message))
    page.on('console', m => { if (m.type() === 'error') errors.push(m.text()) })
    await page.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
    let admin = true, linked, viaBinding = false, suspended = false, usersRead = 0
    let drive = {}
    const secondaryWrites = []
    await page.route('**/api/**', async route => {
      const req = route.request(), p = new URL(req.url()).pathname, method = req.method()
      const mutation = p.includes('/bindings')
      if (p.endsWith('/member-playback/users')) usersRead++
      if (viaBinding && method !== 'GET' && p.startsWith('/api/me/playback')) secondaryWrites.push([method, p])
      if (mutation) {
        const data = req.postDataJSON()
        writes.push([method, p, data])
        linked = method === 'DELETE' ? undefined : { ...binding, loginAllowed: data.loginAllowed ?? false, note: data.note || '客厅备注' }
      }
      const members = [
        linked ? { ...main, bindings: [linked] } : main,
        linked ? { ...alias, boundToMemberId: main.userId, boundToMemberName: main.embyName, bindingLoginAllowed: linked.loginAllowed } : alias,
        ...others,
      ]
      let json = { settings, members, jobs: [], leases: [], pending: [], proxy: { listening: true } }
      if (p === '/api/auth/me') json = { user: { id: 'test', role: admin ? 'admin' : 'user', username: 'test' } }
      else if (p === '/api/me/playback/children') json = { limit: 5, used: 2, items: [
        { requestId: 'child1', name: 'Family', completed: true, stage: 'ready' },
        { requestId: 'child2', name: 'Pending', completed: false },
      ] }
      else if (p.startsWith('/api/me/playback')) json = {
        enabled: true, source: 'primary', stage: 'ready', embyName: 'Owner', canBindEmby: !suspended,
        canManageBindings: true, suspended, bindings: linked ? [linked] : [], loggedInViaBinding: viaBinding, ...drive,
      }
      // 纯关联账号解绑后暂时不在本地快照中，完整目录仍应显示此账号。
      else if (mutation) json = { binding: linked, settings, members: members.filter(m => method !== 'DELETE' || m.userId !== alias.userId)
        .map(({ embyState, childUsed, ...rest }) => rest) }
      await route.fulfill({ json })
    })

    await require('./member-library-mock.cjs')(page)
    await page.goto(origin + '/users/list')
    const card = name => page.getByRole('article', { name, exact: true })
    const manage = name => button(card(name), '管理用户 ' + name)
    const modal = page.getByRole('dialog')
    const entry = button(modal, '关联账号')
    const add = button(modal, '确认关联')
    const candidates = modal.locator('.candidate input')
    await manage('Admin').click()
    await entry.click()
    assert.equal(await modal.getByLabel('允许登录网页个人中心').count(), 0)
    assert.equal(await modal.getByRole('radio', { name: 'AdminTwo' }).count(), 1)
    await page.keyboard.press('Escape')
    await manage('Owner').click()
    await button(modal, '115 与设置').click()
    await modal.getByRole('spinbutton').fill('2')
    await button(modal, 'Emby 账号与媒体库').click()
    await button(modal, '放弃并切换').click()
    await entry.click()
    assert.equal(await modal.getByRole('navigation', { name: '选择 Emby 服务' }).count(), 0)
    assert.equal(await modal.getByLabel('允许登录网页个人中心').count(), 0)
    await modal.getByText(/普通主成员本人在个人中心自行开启/).waitFor()
    assert.deepEqual(await candidates.evaluateAll(items => items.map(el => el.value)), [alias.embyId])
    await modal.getByRole('radio', { name: alias.embyName }).check()
    assert(await add.isDisabled())
    assert.equal(writes.length, 0)
    await layouts(page)
    await modal.getByRole('checkbox', { name: /我已知晓/ }).check()
    await add.click()
    await modal.getByText('仅播放', { exact: true }).waitFor()
    assert.deepEqual(writes.shift(), ['POST', adminBase, { embyUserId: alias.embyId, confirmPersonalShare: true }])
    assert.equal(await modal.getByRole('switch', { name: /登录/ }).count(), 0)
    assert.equal(await button(modal, '关闭登录').count(), 0)
    await page.keyboard.press('Escape')
    // 模拟主成员本人已在个人中心开启登录。
    linked.loginAllowed = true
    await page.reload()
    await manage('Owner').click()
    await button(modal, 'Second').click()
    await modal.getByText('可登个人中心', { exact: true }).waitFor()
    await button(modal, '关闭登录').click()
    await modal.getByText('仅播放', { exact: true }).waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', adminBase + suffix, { loginAllowed: false }])
    assert.equal(await modal.getByRole('switch', { name: /登录/ }).count(), 0)
    assert.equal(await button(modal, '关闭登录').count(), 0)
    await page.keyboard.press('Escape')
    await focusRestored(manage('Owner'))
    await card('Owner').getByText('主服 2 个').waitFor()
    assert.equal(await card('Second').count(), 0)
    const search = page.getByRole('searchbox')
    for (const term of ['Second', alias.embyId, 'Owner']) {
      await search.fill(term)
      assert(await card('Owner').isVisible() && !await card('Second').count())
    }
    await search.fill('')
    await layouts(page)
    await manage('Owner').click()
    await button(modal, 'Second').click()
    await button(modal, '解除关联').click()
    await modal.getByText(/不会删除 Emby 账号/).waitFor()
    assert.equal(writes.length, 0)
    await layouts(page)
    const beforeDelete = usersRead
    await button(modal, '确认解绑').click()
    await page.locator('article[aria-label="Second"] .account-switch').waitFor()
    assert.equal(usersRead, beforeDelete + 1)
    assert.deepEqual(writes.shift(), ['DELETE', adminBase + suffix, null])
    await page.keyboard.press('Escape')
    await focusRestored(manage('Owner'))
    await card('Second').locator('.account-switch').waitFor()
    assert.equal(await card('Owner').getByText('主服 2 个').count(), 0)

    admin = false
    await page.goto(origin + '/account/playback')
    const section = page.locator('section[aria-label="关联 Emby 账号"]')
    const open = button(section, '添加关联账号')
    const password = modal.getByLabel('Emby 密码')
    const secret = 'test-credential-only'
    await open.click()
    assert.equal(await modal.getByRole('combobox', { name: '目标 Emby 服务器' }).count(), 0)
    assert.equal(await password.getAttribute('autocomplete'), 'off')
    await password.fill(secret)
    await page.keyboard.press('Escape')
    await focusRestored(open)
    await open.click()
    assert.equal(await password.inputValue(), '')
    await modal.getByLabel('Emby 用户名').fill('Second')
    await password.fill(secret)
    assert.equal(await modal.getByRole('checkbox').isChecked(), false)
    await modal.getByRole('checkbox').check()
    await layouts(page)
    await button(modal, '确认关联').click()
    await section.getByText('可登录个人中心', { exact: true }).waitFor()
    await focusRestored(open)
    assert.deepEqual(writes.shift(), ['POST', userBase, { username: 'Second', password: secret, loginAllowed: true }])
    await open.click()
    assert.equal(await password.inputValue(), '')
    assert.equal(await page.evaluate(s => JSON.stringify([localStorage, sessionStorage]).includes(s), secret), false)
    await button(modal, '取消').click()
    await layouts(page)
    // 个人网盘解绑暂停期间禁止新增，仍能关闭关联登录或解绑。
    suspended = true
    await page.reload()
    await section.getByText('可登录个人中心', { exact: true }).waitFor()
    assert.equal(await open.count(), 0)
    await section.locator('.setting-switch').click()
    await section.getByText('客厅备注').first().waitFor()
    await section.getByText('仅播放', { exact: true }).waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', userBase + suffix, { loginAllowed: false }])
    await button(section, '解除关联').click()
    await button(section, '确认解除').click()
    await section.getByText('已解除本地关联。').waitFor()
    assert.deepEqual(writes.shift(), ['DELETE', userBase + suffix, null])

    // 旧版响应未提供管理能力时，未通过关联登录的主成员仍可操作。
    linked = { ...binding }
    drive = { canManageBindings: undefined }
    await page.reload()
    await section.getByText('仅播放', { exact: true }).waitFor()
    await section.locator('.setting-switch').click()
    await section.getByText('可登录个人中心', { exact: true }).waitFor()
    assert.deepEqual(writes.shift(), ['PATCH', userBase + suffix, { loginAllowed: true }])
    drive = { canManageBindings: false }
    await page.reload()
    await section.getByText('可登录个人中心', { exact: true }).waitFor()
    assert.equal(await section.locator('button,input').count(), 0)

    linked = { ...binding, loginAllowed: true, embyName: 'longname'.repeat(20) }
    suspended = false
    viaBinding = true
    // 即使其他能力字段异常返回 true，关联登录标记仍优先禁止所有写操作。
    drive = { source: 'personal', canPreparePersonal: true, uid: '12345', connected: true,
      directoryId: '56', directoryAccount: { uid: '12345', accountId: 'drive', revision: 1, directoryId: '56' } }
    await page.reload()
    await page.getByText(/当前通过关联 Emby 账号登录/).waitFor()
    await section.getByText(linked.embyName).waitFor()
    async function checkReadOnly() {
      await page.getByText('Family', { exact: true }).waitFor()
      await page.getByText('Pending', { exact: true }).waitFor()
      assert.equal(await section.locator('button,input').count(), 0)
      const personal = page.locator('section.pp-card').filter({ has: page.getByRole('heading', { name: '我的个人网盘' }) })
      assert.equal(await personal.locator('button,input').count(), 0)
      const children = page.locator('section.pp-card').filter({ has: page.getByRole('heading', { name: '播放子账号' }) })
      assert.deepEqual(await children.getByRole('button').allTextContents(), ['刷新子账号'])
    }
    await checkReadOnly()
    await button(page, '检查状态').click()
    await page.getByText('检查已完成，请查看当前检查结果').waitFor()
    await button(page, '刷新子账号').click()
    await button(page, '连接信息与下载说明').click()
    await modal.waitFor()
    await page.keyboard.press('Escape')
    await button(page, '播放遇到问题？').click()
    await modal.waitFor()
    await page.keyboard.press('Escape')
    await layouts(page)
    for (const next of [{ ...drive, pendingDrive: true }, { ...drive, source: 'assigned' }, { source: 'personal', canPreparePersonal: true }]) {
      drive = next
      await page.reload()
      await section.waitFor()
      await checkReadOnly()
    }
    assert.deepEqual(secondaryWrites, [['POST', '/api/me/playback/refresh']])
    assert.deepEqual(writes, [])
    assert.deepEqual(errors, [])
    console.log('同服关联回归通过，覆盖管理端共享确认、卡片联动、登录权限、解除关联、自助校验、密码清理、只读保护、焦点及双主题布局')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
