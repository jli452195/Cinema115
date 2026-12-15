const path = require('node:path')
const os = require('node:os')
const assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' })
    const page = await context.newPage()
    const errors = [], writes = []
    const settings = { libraryIds: ['library-0', 'library-1', 'library-2'], enabled: true }
    const names = ['电视剧', '电影', '动漫', '动漫电影', '豆瓣top250', '国漫', '华语电影', '纪录片', '美剧', '欧美', '日韩剧', '泰剧', '综艺', '有声书', '播放列表', '合集', '4K Ultra HD Remux Collection 名称较长的媒体库']
    const libraries = Array.from({ length: 24 }, (_, index) => ({ ItemId: `library-${index}`, Name: names[index] || `测试媒体库 ${index}`, CollectionType: index % 2 ? 'movies' : 'tvshows' }))
    let records = [], sequence = 0, failSave = false, failGenerate = false, failList = false, failRevoke = false, failSettings = false, failLibraries = false
    page.on('pageerror', error => errors.push(error.message))
    await page.addInitScript(() => {
      localStorage.setItem('admin_token', 'mock')
      if (!localStorage.getItem('invite_site_url')) localStorage.setItem('invite_site_url', 'http://192.168.1.7:3002')
      localStorage.setItem('cinema115-theme', 'light')
      window.__copied = ''
      window.__failCopy = false
      Object.defineProperty(window, 'isSecureContext', { configurable: true, value: false })
      document.execCommand = command => {
        if (command !== 'copy') return false
        window.__copied = document.activeElement?.value || ''
        return !window.__failCopy
      }
    })
    // 所有接口均使用模拟数据，不创建或撤销真实邀请。
    page.setDefaultTimeout(6000)
    await page.route('**/api/**', async route => {
      const req = route.request(), url = new URL(req.url()), p = url.pathname
      let data = {}, status = 200
      if (p === '/api/auth/me') data = { user: { id: 'admin', username: 'admin', role: 'admin' } }
      else if (p.endsWith('/member-playback/settings')) {
        if (failSettings) { status = 503; data = { error: '设置暂时读取失败' } }
        else data = { settings }
      } else if (p.endsWith('/member-playback/libraries')) {
        if (failLibraries) { status = 503; data = { error: '媒体库暂时读取失败' } }
        else data = { libraries }
      } else if (p.endsWith('/member-playback/registration-settings')) {
        writes.push({ path: p, body: req.postDataJSON() })
        if (failSave) { failSave = false; status = 400; data = { error: '保存失败，请重试' } }
        else { settings.libraryIds = req.postDataJSON().libraryIds; data = { settings } }
      } else if (p === '/api/admin/invites') {
        if (req.method() === 'POST') {
          const body = req.postDataJSON()
          writes.push({ path: p, body })
          if (failGenerate) { failGenerate = false; status = 400; data = { error: '生成失败，请重试' } }
          else {
            const now = Math.floor(Date.now() / 1000)
            const generated = Array.from({ length: body.count }, () => {
              sequence++
              return { id: `mock-invite-${sequence}`, note: body.note, playbackSource: body.playbackSource, code: `mock-code-${sequence}`, createdBy: 'admin', createdAt: now, expiresAt: now + body.days * 86400, usedAt: 0, revokedAt: 0 }
            })
            records = [...generated.map(({ code, ...invite }) => invite), ...records]
            data = { invites: generated }
          }
        } else if (failList) { failList = false; status = 503; data = { error: '邀请记录暂不可用' } }
        else {
          const offset = Number(url.searchParams.get('offset') || 0)
          data = { invites: records.slice(offset, offset + 50), hasMore: records.length > offset + 50 }
        }
      } else if (p.endsWith('/revoke')) {
        writes.push({ path: p, body: req.postDataJSON() })
        if (failRevoke) { failRevoke = false; status = 400; data = { error: '撤销失败，请重试' } }
        else { records.find(invite => invite.id === p.split('/').at(-2)).revokedAt = Math.floor(Date.now() / 1000) }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    })

    const base = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
    const summary = page.getByRole('region', { name: '默认媒体库', exact: true })
    const dialog = page.getByRole('dialog', { name: '新账号的默认媒体库', exact: true })
    const generator = page.getByRole('dialog', { name: '生成注册邀请', exact: true })
    const submit = generator.getByRole('button', { name: '生成邀请', exact: true })
    const launch = page.locator('.management-heading').getByRole('button', { name: '生成邀请' })
    const results = page.getByRole('dialog', { name: '请保存新生成的邀请', exact: true })
    const recordsPanel = page.getByRole('region', { name: '邀请记录', exact: true })
    const openEditor = () => summary.getByRole('button', { name: '编辑', exact: true }).click()
    const noOverflow = async () => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
    await page.goto(base + '/users/invites')
    await summary.getByText('已选 3 个媒体库', { exact: true }).waitFor()
    const initialLayout = await page.locator('.invite-workspace').evaluate(element => {
      const settings = element.querySelector('.invite-library-summary').getBoundingClientRect()
      const records = element.querySelector('.invite-records').getBoundingClientRect()
      return settings.bottom < records.top && settings.width === records.width && records.top < innerHeight
    })
    assert.equal(initialLayout, true)
    assert.equal(await generator.count(), 0)
    await recordsPanel.getByRole('button', { name: '生成邀请' }).click()
    await generator.getByRole('button', { name: '取消' }).click()
    await openEditor()
    assert.equal(await dialog.getByRole('button', { name: '关闭媒体库设置' }).evaluate(el => el === document.activeElement), true)
    assert.equal(await dialog.locator('.invite-library-type').first().textContent(), '剧集')
    assert.equal(await dialog.getByRole('button', { name: '保存更改' }).isDisabled(), true)
    const search = dialog.getByLabel('搜索媒体库', { exact: true })
    await search.fill('剧集')
    assert.equal(await dialog.locator('.invite-library-option').count(), 12)
    await dialog.getByRole('button', { name: '选择搜索结果' }).click()
    await search.fill('')
    assert.equal(await dialog.locator('input:checked').count(), 13)
    await search.fill('tvshows')
    await dialog.getByRole('button', { name: '清除搜索结果' }).click()
    await search.fill('')
    assert.deepEqual(await dialog.locator('input:checked').evaluateAll(inputs => inputs.map(input => input.value)), ['library-1'])
    await search.fill('电影')
    assert.equal(await dialog.locator('.invite-library-option').count(), 13)
    await dialog.locator('.invite-library-option').filter({ hasText: '动漫电影' }).click()
    await dialog.getByLabel('搜索媒体库', { exact: true }).fill('没有匹配名称')
    await dialog.getByText('没有匹配的媒体库，试试其他关键词。').waitFor()
    await dialog.getByRole('button', { name: '关闭媒体库设置' }).focus()
    await page.keyboard.press('Escape')
    await dialog.getByText('有未保存的修改，是否放弃？').waitFor()
    assert.equal(await dialog.getByRole('button', { name: '继续编辑' }).evaluate(el => el === document.activeElement), true)
    await page.keyboard.press('Escape')
    assert.equal(await dialog.getByRole('button', { name: '继续编辑' }).count(), 0)
    await dialog.getByRole('button', { name: '关闭媒体库设置' }).click()
    await dialog.getByRole('button', { name: '放弃并关闭' }).click()
    assert.equal(writes.length, 0)
    assert.equal(await summary.getByRole('button', { name: '编辑' }).evaluate(el => el === document.activeElement), true)
    assert.equal(await page.evaluate(() => document.body.style.overflow), '')

    await openEditor()
    await dialog.locator('.invite-library-option').filter({ hasText: '电视剧' }).click()
    failSave = true
    await dialog.getByRole('button', { name: '保存更改' }).click()
    await dialog.getByRole('alert').filter({ hasText: '保存失败' }).waitFor()
    assert.deepEqual(settings.libraryIds, ['library-0', 'library-1', 'library-2'])
    await dialog.getByRole('button', { name: '保存更改' }).click()
    await summary.getByText('已选 2 个媒体库', { exact: true }).waitFor()
    await summary.getByRole('status').waitFor()
    assert.deepEqual(writes.at(-1).body, { libraryIds: ['library-1', 'library-2'] })
    await openEditor()
    await dialog.getByRole('button', { name: '清空', exact: true }).click()
    await dialog.getByRole('button', { name: '保存并暂停注册' }).click()
    await summary.getByText('尚未选择媒体库，邀请注册和新建子账号已暂停。').waitFor()
    await launch.click()
    await page.getByText('尚未选择默认媒体库，受邀人暂时无法注册。').waitFor()
    await page.getByRole('button', { name: '设置媒体库', exact: true }).click()
    await dialog.getByRole('button', { name: '选择当前全部' }).click()
    await dialog.getByRole('button', { name: '保存更改' }).click()
    await summary.getByText('已选 24 个媒体库', { exact: true }).waitFor()

    await launch.click()
    await page.getByRole('button', { name: '使用当前访问地址', exact: true }).click()
    assert.equal(await page.evaluate(() => localStorage.getItem('invite_site_url')), new URL(base).origin)
    await page.getByRole('button', { name: '修改', exact: true }).click()
    for (const address of ['https://cinema.example.com/path', 'http://example.com/a/..', 'https://example.com/?x=1', 'ftp://example.com', 'http://user@example.com']) {
      await page.getByLabel('邀请链接的站点地址', { exact: true }).fill(address)
      assert.equal(await submit.isDisabled(), true)
    }
    await page.getByLabel('邀请链接的站点地址', { exact: true }).fill('https://cinema.example.com')
    await page.getByRole('button', { name: '收起', exact: true }).click()
    await page.locator('.invite-source-choice').filter({ hasText: '管理员共享小号池' }).click()
    assert.equal(await page.getByRole('radio', { name: /管理员共享小号池/ }).isChecked(), true)
    await page.getByLabel('数量', { exact: true }).fill('2')
    const validity = generator.getByRole('navigation', { name: '有效期' })
    assert.equal(await validity.getByRole('button', { name: '7 天' }).getAttribute('aria-pressed'), 'true')
    await validity.getByRole('button', { name: '30 天' }).click()
    await page.getByLabel('备注选填', { exact: true }).fill('批量测试')
    failGenerate = true
    await submit.click()
    await page.getByRole('alert').filter({ hasText: '生成失败' }).waitFor()
    failList = true
    await submit.click()
    await results.waitFor()
    await page.locator('.invite-records [role=alert]').filter({ hasText: '邀请记录暂不可用' }).waitFor()
    assert.deepEqual(writes.at(-1).body, { count: 2, days: 30, note: '批量测试', playbackSource: 'assigned' })
    assert.equal(await results.locator('.invite-generated-row').count(), 2)
    await results.getByRole('button', { name: '复制全部链接', exact: true }).click()
    assert.equal(await page.evaluate(() => window.__copied.split('\n').length), 2)
    assert.equal(await page.evaluate(() => window.__copied.startsWith('https://cinema.example.com/register#invite=')), true)
    const firstLink = results.getByLabel('邀请链接', { exact: true }).first()
    await firstLink.click()
    assert.equal(await firstLink.evaluate(el => el.readOnly && el.tagName === 'INPUT' && el.selectionEnd === el.value.length && el.selectionStart === 0), true)
    await results.getByRole('button', { name: '复制链接', exact: true }).first().click()
    assert.equal(await page.evaluate(() => window.__copied), await firstLink.inputValue())
    await results.getByRole('button', { name: '复制码', exact: true }).first().click()
    assert.equal(await page.evaluate(() => window.__copied.startsWith('mock-code-')), true)
    await page.evaluate(() => { window.__failCopy = true })
    await results.getByRole('button', { name: '复制链接', exact: true }).first().click()
    const manual = page.getByLabel('手动复制内容', { exact: true })
    await manual.waitFor()
    assert.equal(await manual.evaluate(el => el === document.activeElement && el.selectionEnd === el.value.length), true)
    const manualBox = await manual.boundingBox()
    assert.ok(manualBox.y >= 0 && manualBox.y + manualBox.height <= 1000)
    await page.evaluate(() => { window.__failCopy = false })
    assert.equal(await page.evaluate(() => JSON.stringify({ ...localStorage }).includes('mock-code-')), false)
    // 点击关闭、遮罩或按 Esc 均须确认，取消确认后原始邀请码仍可用。
    const keep = results.getByRole('button', { name: '继续查看' })
    for (const dismiss of [
      () => page.keyboard.press('Escape'),
      () => results.getByRole('button', { name: '关闭邀请窗口' }).click(),
      () => page.mouse.click(8, 8),
    ]) {
      await dismiss()
      await results.getByText('确认已保存？关闭后无法重新查看完整邀请码。').waitFor()
      assert.equal(await keep.evaluate(el => el === document.activeElement), true)
      await keep.click()
      assert.equal(await results.locator('code').first().innerText(), 'mock-code-1')
    }
    await results.getByRole('button', { name: '继续生成' }).click()
    await results.getByRole('button', { name: '确认继续生成' }).waitFor()
    await keep.click()
    await page.keyboard.press('Escape')
    await results.getByRole('button', { name: '确认关闭' }).click()
    assert.equal(await page.locator('.invite-generated-row').count(), 0)
    assert.equal(await launch.evaluate(el => el === document.activeElement), true)
    await recordsPanel.getByRole('button', { name: '刷新', exact: true }).click()
    const row = recordsPanel.locator('.invite-record').first()
    await row.waitFor()
    assert.ok((await row.boundingBox()).height < 90)
    await row.getByRole('button', { name: '撤销', exact: true }).click()
    const beforeRevoke = writes.length
    await row.getByRole('button', { name: '取消', exact: true }).click()
    assert.equal(writes.length, beforeRevoke)
    await row.getByRole('button', { name: '撤销', exact: true }).click()
    failRevoke = true
    await row.getByRole('button', { name: '确认撤销', exact: true }).click()
    await recordsPanel.getByRole('alert').filter({ hasText: '撤销失败' }).waitFor()
    await row.getByRole('button', { name: '确认撤销', exact: true }).click()
    await row.getByText('已撤销', { exact: true }).waitFor()
    assert.equal(await results.count(), 0)
    await page.reload()
    await summary.getByText('已选 24 个媒体库', { exact: true }).waitFor()
    assert.equal(await results.count(), 0)

    const usedBy = 'b070d5abcdef0123456789abcdefd988'
    records.push({ ...records[0], id: 'used', usedAt: records[0].createdAt, usedBy, revokedAt: 0 })
    await recordsPanel.getByRole('button', { name: '刷新', exact: true }).click()
    const filter = recordsPanel.getByRole('navigation', { name: '邀请状态' })
    await recordsPanel.locator('.invite-used-id').waitFor()
    for (const name of ['已使用', '未使用', '已失效', '全部']) {
      await filter.getByRole('button', { name, exact: true }).click()
      assert.equal(await recordsPanel.locator('.invite-record').count(), name === '全部' ? 3 : 1)
      if (name === '已使用') {
        assert.equal(await recordsPanel.locator('.invite-used-id').textContent(), 'Emby ID · b070d5…d988')
        assert.equal(await recordsPanel.locator('.invite-used-id').getAttribute('title'), usedBy)
      }
    }
    records.push(...Array.from({ length: 48 }, (_, i) => ({ ...records[1], id: 'later-' + i, note: '分页测试 ' + i })))
    await recordsPanel.getByRole('button', { name: '刷新', exact: true }).click()
    await recordsPanel.getByText('状态筛选仅作用于当前页。').waitFor()
    await filter.getByRole('button', { name: '已使用' }).click()
    await recordsPanel.getByRole('button', { name: '下一页' }).click()
    await recordsPanel.getByText('当前页没有匹配的邀请。').waitFor()
    await filter.getByRole('button', { name: '全部' }).click()
    await recordsPanel.getByText('分页测试 47', { exact: true }).waitFor()
    records.splice(3)
    await recordsPanel.getByRole('button', { name: '上一页' }).click()
    await recordsPanel.locator('.invite-used-id').waitFor()
    // 验证桌面、窄屏、横屏与深浅主题。
    for (const width of [1920, 1440, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 844 })
      for (const dark of [false, true]) {
        await page.evaluate(value => { document.documentElement.classList.toggle('dark', value); scrollTo(0, 0) }, dark)
        await page.mouse.move(0, 0)
        await page.waitForTimeout(220)
        const recordBounds = await recordsPanel.boundingBox()
        assert.ok(recordBounds.y < 844)
        if (width >= 1440) assert.equal(await page.locator('main').evaluate(el => getComputedStyle(el).maxWidth), '1600px')
        if (width === 1920) assert.ok(recordBounds.width > 1400)
        assert.ok(await filter.evaluate(el => el.scrollWidth <= el.clientWidth + 1), '状态选项完整可见 ' + width)
        await noOverflow()
        await page.screenshot({ path: path.join(os.tmpdir(), `cinema-invites-${width}-${dark ? 'dark' : 'light'}.png`), fullPage: true })
        await openEditor()
        await dialog.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)))
        const bounds = await dialog.boundingBox(), footer = await dialog.locator('footer').boundingBox()
        assert.ok(bounds.width <= width && bounds.height < 844)
        assert.ok(footer.y >= 0 && footer.y + footer.height <= 844)
        await noOverflow()
        assert.equal(await dialog.locator('.invite-library-type').first().textContent(), '剧集')
        await page.screenshot({ path: path.join(os.tmpdir(), `cinema-invites-editor-${width}-${dark ? 'dark' : 'light'}.png`) })
        await page.keyboard.press('Escape')
        await dialog.waitFor({ state: 'hidden' })
        await launch.click()
        await generator.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)))
        await noOverflow()
        assert.ok(await generator.evaluate(el => el.scrollWidth <= el.clientWidth && el.querySelector('form').scrollWidth <= el.querySelector('form').clientWidth))
        await page.screenshot({ path: path.join(os.tmpdir(), `cinema-invites-form-${width}-${dark ? 'dark' : 'light'}.png`) })
        await generator.getByRole('spinbutton').fill('1')
        await validity.getByRole('button', { name: '1 天' }).click()
        await submit.click()
        await results.waitFor()
        await page.locator('.invite-records[aria-busy=false]').waitFor()
        assert.equal(writes.at(-1).body.days, 1)
        assert.equal(await results.locator('.invite-generated-row').count(), 1)
        assert.equal(await results.locator('.invite-batch-action').count(), 0)
        assert.ok(await results.evaluate(el => el.scrollWidth <= el.clientWidth && el.querySelector('article').scrollWidth <= el.querySelector('article').clientWidth))
        await page.screenshot({ path: path.join(os.tmpdir(), `cinema-invites-result-${width}-${dark ? 'dark' : 'light'}.png`) })
        if (width === 390 && !dark) {
          await results.getByRole('button', { name: '继续生成' }).click()
          await results.getByRole('button', { name: '确认继续生成' }).click()
          await generator.getByRole('button', { name: '取消' }).click()
          await row.getByRole('button', { name: '撤销', exact: true }).click()
          await noOverflow()
          await row.getByRole('button', { name: '取消', exact: true }).click()
        } else await results.getByRole('button', { name: '我已保存，关闭' }).click()
      }
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
    await page.waitForTimeout(220)
    await page.evaluate(() => scrollTo(0, 0))
    const generateBounds = await page.getByRole('button', { name: '生成邀请', exact: true }).boundingBox()
    assert.ok(generateBounds.y + generateBounds.height <= 844, 'Generate button should fit the 390px mobile first screen')
    await openEditor()
    await page.setViewportSize({ width: 640, height: 360 })
    const landscapeFooter = await dialog.locator('footer').boundingBox()
    assert.ok(landscapeFooter.y >= 0 && landscapeFooter.y + landscapeFooter.height <= 360)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await openEditor()
    assert.equal(await dialog.evaluate(el => getComputedStyle(el).animationName), 'none')
    await page.keyboard.press('Escape')

    // 设置、媒体库读取失败和失效选择均应可恢复。
    failSettings = true
    await page.reload()
    await summary.getByRole('alert').waitFor()
    await launch.click()
    await page.getByText('默认媒体库设置暂未确认，请检查后再分享邀请。').waitFor()
    await page.getByRole('button', { name: '检查设置' }).click()
    failSettings = false
    await dialog.getByRole('button', { name: '重试', exact: true }).click()
    await dialog.getByText('已选 24 / 24', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    failLibraries = true
    await page.reload()
    await summary.getByRole('alert').waitFor()
    await openEditor()
    assert.equal(await dialog.getByRole('button', { name: '保存更改' }).isDisabled(), true)
    failLibraries = false
    await dialog.getByRole('button', { name: '重试', exact: true }).click()
    await dialog.getByText('已选 24 / 24', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    settings.libraryIds = ['missing-library']
    await page.reload()
    await summary.getByText('有 1 个已选媒体库失效，请编辑检查。').waitFor()
    await openEditor()
    assert.equal(await dialog.getByRole('button', { name: '保存更改' }).isDisabled(), true)
    await dialog.getByRole('button', { name: '移除失效选择' }).click()
    await dialog.getByRole('button', { name: '保存并暂停注册' }).waitFor()
    await dialog.getByRole('button', { name: '关闭媒体库设置' }).click()
    await dialog.getByRole('button', { name: '放弃并关闭' }).click()
    assert.deepEqual(settings.libraryIds, ['missing-library'])
    assert.deepEqual(errors, [])
    console.log('Invitations UI passed: responsive layouts, localized types, scoped search, status filters, address warning, focus/discard, save recovery, empty-template warning, source payloads, one-time results, batch copy/fallback, revoke confirmation, themes and load recovery')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
