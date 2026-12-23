// 所有 API 请求均使用模拟数据，不读取或修改实际业务数据。
const path = require('node:path'), os = require('node:os'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))

const mobileNav = page => page.getByRole('navigation', { name: '手机主导航', exact: true })
// 待处理徽章的可访问名称可能出现在「追更」之前。
const followEntry = page => mobileNav(page).getByRole('link', { name: /追更$/ })
const followTabs = page => page.getByRole('navigation', { name: '追更导航', exact: true })

async function checkMobileFollowNavigation(page, origin, standalone, setRole) {
  await page.setViewportSize({ width: 320, height: 844 })
  await page.emulateMedia({ reducedMotion: 'reduce' })
  if (standalone) {
    // 独立模式覆盖深色样式；只模拟显示模式，不安装 PWA。
    await page.addInitScript(() => {
      localStorage.setItem('cinema115-theme', 'dark')
      const matchMedia = window.matchMedia.bind(window)
      window.matchMedia = query => {
        const result = matchMedia(query)
        if (query === '(display-mode: standalone)') Object.defineProperty(result, 'matches', { value: true })
        return result
      }
    })
  }
  const go = to => page.goto(origin + to)
  const clickTo = async (link, to) => {
    await link.click()
    await page.waitForURL(url => url.pathname === to)
  }
  const header = page.getByRole('banner')
  const titleRow = page.getByRole('main').locator('.management-heading')
  const launcher = page.getByRole('button', { name: '打开功能导航', exact: true })
  const toolDialog = page.getByRole('dialog', { name: '功能导航', exact: true })
  const tools = toolDialog.getByRole('navigation', { name: '管理工具', exact: true })
  const assertNoOldToolControls = async () => {
    assert.equal(await header.locator('.tool-nav-back, .tool-nav-switcher').count(), 0, '顶栏没有旧工具胶囊')
    assert.equal(await header.getByRole('button', { name: /^(打开功能导航$|切换工具)/ }).count(), 0)
  }
  const openTools = async () => {
    await launcher.first().waitFor()
    assert.equal(await launcher.count(), 1, '右下角 + 是唯一工具面板入口')
    const dialogId = await launcher.getAttribute('aria-controls')
    assert(dialogId, '工具面板入口应通过 aria-controls 指向面板')
    assert.equal(await page.locator(`[aria-controls="${dialogId}"]:visible`).count(), 1)
    const box = await launcher.boundingBox(), viewport = page.viewportSize()
    assert(box && box.x > viewport.width / 2 && box.y > viewport.height / 2, '工具面板入口应位于右下角')
    assert.equal(await launcher.locator('svg').count(), 1)
    assert.equal((await launcher.textContent()).trim(), '')
    assert.equal(await toolDialog.isVisible(), false)
    await launcher.click()
    await toolDialog.waitFor()
    assert.equal(await toolDialog.getAttribute('id'), dialogId)
  }
  const closeTools = async () => {
    await toolDialog.getByRole('button', { name: '关闭功能导航', exact: true }).click()
    await toolDialog.waitFor({ state: 'hidden' })
    assert(await launcher.evaluate(el => el === document.activeElement), '关闭工具面板后焦点回到 +')
  }
  const assertRoundBack = async (name, destination) => {
    const back = header.getByRole('link', { name, exact: true }).and(header.locator('.mobile-nav-back'))
    await back.waitFor()
    assert.equal(await header.locator('.mobile-nav-back').count(), 1, '顶栏只有一个独立返回控件')
    assert.equal(await back.getAttribute('aria-label'), name)
    assert.equal(await back.getAttribute('href'), destination)
    assert.equal(await back.locator('svg').count(), 1)
    assert.equal((await back.textContent()).trim(), '', '圆形返回仅显示图标')
    const round = await back.evaluate(el => {
      const { width, height } = el.getBoundingClientRect(), style = getComputedStyle(el)
      return width >= 40 && Math.abs(width - height) <= 1 && [style.borderTopLeftRadius, style.borderTopRightRadius,
        style.borderBottomLeftRadius, style.borderBottomRightRadius].every(radius =>
        radius.endsWith('%') ? parseFloat(radius) >= 50 : parseFloat(radius) >= width / 2 - 1)
    })
    assert(round, `${name}应为圆形点击区域`)
    const surface = await back.evaluate(el => {
      const style = getComputedStyle(el, '::before')
      return { border: style.borderTopWidth, shadow: style.boxShadow }
    })
    assert.equal(surface.border, '0px')
    assert.notEqual(surface.shadow, 'none', '返回按钮用柔和外阴影和页面区分')
    return back
  }
  const assertBodyTitle = async title => {
    const heading = titleRow.getByRole('heading', { name: title, level: 1, exact: true })
    await heading.waitFor()
    const titleBox = await heading.boundingBox()
    assert(titleBox && titleBox.width > 1 && titleBox.height > 1, `${title}应在正文中显示`)
    const headerBox = await header.isVisible() ? await header.boundingBox() : null
    assert(headerBox && titleBox.y >= headerBox.y + headerBox.height - 1, `${title}应在顶栏下方显示`)
  }
  const assertCenteredToolTitle = async (title, back) => {
    const visualTitle = header.getByText(title, { exact: true })
    await visualTitle.waitFor()
    assert.equal(await visualTitle.getAttribute('aria-hidden'), 'true')
    const heading = titleRow.getByRole('heading', { name: title, level: 1, exact: true })
    const [titleBox, headerBox, backBox, headingBox] = await Promise.all([
      visualTitle.boundingBox(), header.boundingBox(), back.boundingBox(), heading.boundingBox(),
    ])
    assert(titleBox && headerBox && backBox && headingBox)
    assert(headingBox.width <= 1 && headingBox.height <= 1, '正文仍有可访问的一级标题')
    assert(Math.abs(titleBox.x + titleBox.width / 2 - headerBox.x - headerBox.width / 2) <= 1, '标题相对整个顶栏居中')
    assert(Math.abs(titleBox.y + titleBox.height / 2 - backBox.y - backBox.height / 2) <= 1, '标题和返回键垂直居中')
    assert(titleBox.x >= backBox.x + backBox.width, '标题区域不覆盖返回键')
    assert.equal(backBox.width, 46)
    assert.equal(backBox.height, 46)
    assert(await titleRow.locator('.management-description').isVisible())
  }
  const tab = name => followTabs(page).getByRole('link', { name, exact: true })
  const home = mobileNav(page).getByRole('link', { name: '首页', exact: true })
  const updates = mobileNav(page).getByRole('link', { name: '更新', exact: true })
  const follow = followEntry(page)
  const enterFollows = async () => {
    assert.equal(await follow.getAttribute('href'), '/follows', '离开追更区后，底栏入口固定为 /follows')
    await clickTo(follow, '/follows')
    assert.equal(new URL(page.url()).search, '')
    assert.equal(await follow.getAttribute('aria-current'), 'page')
  }
  const assertSelectedTab = async name => {
    assert.equal(await tab(name).getAttribute('aria-current'), 'page')
    assert.equal(await followTabs(page).locator('a[aria-current="page"]').count(), 1)
  }

  const followAction = name => header.getByRole('button', { name, exact: true })
  const assertFollowLayout = async (title, admin = true) => {
    const heading = titleRow.getByRole('heading', { name: title, level: 1, exact: true })
    await heading.waitFor({ state: 'attached' })
    const headingBox = await heading.boundingBox()
    assert(headingBox && headingBox.width <= 1 && headingBox.height <= 1, `${title}的正文一级标题应对辅助技术保留且不占可见空间`)
    await header.waitFor()
    assert.equal(await header.evaluate(el => getComputedStyle(el).position), 'fixed')
    await assertNoOldToolControls()
    assert.equal(await page.locator('.mobile-nav-back:visible').count(), 0, `${title}不应显示返回按钮`)
    assert.equal(await header.getByRole('link', { name: /^返回/ }).count(), 0)
    assert.equal(await header.getByRole('button', { name: /^返回/ }).count(), 0)
    const names = title === '追更管理'
      ? ['追更通知与自动搜资源设置', '刷新订阅申请']
      : ['我的追更说明', '刷新我的追更']
    const actions = names.map(followAction)
    assert.equal(await header.getByRole('button').count(), actions.length)
    for (const action of actions) await action.waitFor()
    for (const name of names) assert.equal(await titleRow.getByRole('button', { name, exact: true }).count(), 0)
    let leading
    if (admin) {
      leading = [tab('我的追更'), tab('追更管理')]
    } else {
      assert.equal(await followTabs(page).count(), 0, '普通用户只有静态标题')
      assert.equal(await header.getByRole('link', { name: title, exact: true }).count(), 0)
      leading = [header.getByText(title, { exact: true })]
    }
    const banner = await header.boundingBox()
    const boxes = await Promise.all([...leading, ...actions].map(el => el.boundingBox()))
    assert(banner && boxes.every(Boolean), '顶栏内的标题或标签及两个动作均可见')
    for (const [index, box] of boxes.entries()) {
      assert(box.x >= banner.x - 1 && box.x + box.width <= banner.x + banner.width + 1)
      assert(Math.abs(box.y + box.height / 2 - boxes[0].y - boxes[0].height / 2) <= 2)
      if (index > 0) assert(box.x >= boxes[index - 1].x + boxes[index - 1].width - 1, '顶栏控件不重叠')
      if (index >= leading.length) assert(box.width >= 44 && box.height >= 44, '动作点击区域至少 44px')
    }
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${title}不产生页面横向溢出`)
  }
  const assertFollowViewportSizes = async (title, admin = true) => {
    for (const width of [375, 430, 320]) {
      await page.setViewportSize({ width, height: 844 })
      await assertFollowLayout(title, admin)
      if (title === '追更管理') {
        const kind = await page.getByRole('navigation', { name: '影视类型筛选', exact: true }).boundingBox()
        const search = await page.getByRole('textbox', { name: '搜索追更申请', exact: true }).boundingBox()
        assert(kind && search, '类型筛选与搜索可见')
        if (width === 320) {
          assert(kind.y + kind.height <= search.y + 1, '320px 管理页让搜索独占下一行')
        } else {
          assert(kind.x + kind.width <= search.x + 1 &&
            Math.abs(kind.y + kind.height / 2 - search.y - search.height / 2) <= 2,
            `${width}px 管理页的类型筛选和搜索应在同一行`)
        }
      }
    }
    const previous = await page.evaluate(() => {
      const style = document.documentElement.style, previous = style.fontSize
      style.fontSize = '125%'
      return previous
    })
    try { await assertFollowLayout(title, admin) }
    finally { await page.evaluate(value => { document.documentElement.style.fontSize = value }, previous) }
  }
  const assertFollowRefresh = async (name, endpoint) => {
    await Promise.all([
      page.waitForRequest(request => {
        const url = new URL(request.url())
        return request.method() === 'GET' && url.pathname === endpoint && !url.searchParams.has('countsOnly')
      }),
      followAction(name).click(),
    ])
  }
  const assertPersonalFollowActions = async () => {
    const info = followAction('我的追更说明')
    await info.click()
    const dialog = page.getByRole('dialog', { name: '我的追更', exact: true })
    await dialog.getByText(/查看你申请的电影和剧集/).waitFor()
    await dialog.getByRole('button', { name: '关闭我的追更', exact: true }).click()
    await dialog.waitFor({ state: 'hidden' })
    assert(await info.evaluate(el => el === document.activeElement), '关闭说明后焦点返回顶栏按钮')
    await assertFollowRefresh('刷新我的追更', '/api/me/follows')
  }
  const assertManagementFollowActions = async () => {
    const settings = followAction('追更通知与自动搜资源设置')
    const panel = page.locator('#follow-notification-settings')
    assert.equal(await settings.getAttribute('aria-controls'), 'follow-notification-settings')
    assert.equal(await settings.getAttribute('aria-expanded'), 'false')
    const main = page.getByRole('main')
    const previous = await main.evaluate(el => {
      const previous = el.style.minHeight
      el.style.minHeight = '1600px'
      window.scrollTo({ top: 400, behavior: 'instant' })
      return previous
    })
    try {
      await page.waitForFunction(() => scrollY >= 350 &&
        getComputedStyle(document.querySelector('.workbench-header'), '::after').opacity === '1')
      await settings.click()
      await panel.getByText('按影视合并用户申请，搜索资源并跟进处理。', { exact: true }).waitFor()
      assert.equal(await settings.getAttribute('aria-expanded'), 'true')
      await page.waitForFunction(() => {
        const panel = document.querySelector('#follow-notification-settings')?.getBoundingClientRect()
        const header = document.querySelector('.workbench-header')?.getBoundingClientRect()
        return panel && header && panel.height > 0 && panel.top >= header.bottom - 1 && panel.top < innerHeight / 2
      })
      await settings.click()
      await panel.waitFor({ state: 'hidden' })
      assert.equal(await settings.getAttribute('aria-expanded'), 'false')
    } finally {
      await main.evaluate((el, value) => {
        el.style.minHeight = value
        window.scrollTo({ top: 0, behavior: 'instant' })
      }, previous)
    }
    await assertFollowRefresh('刷新订阅申请', '/api/admin/follows')
  }

  setRole('admin')
  await go('/movie')
  await page.waitForFunction(dark => document.documentElement.classList.contains('dark') === dark, standalone)
  const homeURL = page.url(), homePath = new URL(homeURL).pathname

  await openTools()
  await clickTo(tools.getByRole('link', { name: '资源配置', exact: true }), '/resources')
  const resourcesBack = await assertRoundBack('返回首页', homePath)
  await assertNoOldToolControls()
  await assertCenteredToolTitle('资源配置', resourcesBack)
  await openTools()
  await closeTools()
  await clickTo(page.getByRole('main').getByRole('link', { name: '字幕', exact: true }), '/resources/subtitles')
  const parentBack = await assertRoundBack('返回资源配置', '/resources')
  await assertNoOldToolControls()
  await assertCenteredToolTitle('字幕', parentBack)
  await openTools()
  await closeTools()
  await clickTo(parentBack, '/resources')
  await clickTo(await assertRoundBack('返回首页', homePath), homePath)

  await go('/resources/subtitles')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.getByRole('navigation', { name: '上级导航' }).getByRole('link', { name: '返回 资源配置', exact: true }).waitFor()
  assert.equal(await page.locator('.mobile-nav-back:visible, .dock-launcher:visible').count(), 0, '桌面保留面包屑而非手机返回和工具入口')
  await assertBodyTitle('字幕')
  await page.setViewportSize({ width: 320, height: 844 })
  await clickTo(await assertRoundBack('返回资源配置', '/resources'), '/resources')
  await clickTo(await assertRoundBack('返回首页', homePath), homePath)

  await enterFollows()
  await assertSelectedTab('我的追更')
  await assertFollowViewportSizes('我的追更')
  await assertPersonalFollowActions()
  assert.deepEqual(await followTabs(page).getByRole('link').evaluateAll(links => links.map(link => [link.textContent.trim(), new URL(link.href).pathname])), [
    ['我的追更', '/follows'], ['追更管理', '/follows/manage'],
  ])
  await clickTo(tab('追更管理'), '/follows/manage')
  await assertSelectedTab('追更管理')
  await assertFollowViewportSizes('追更管理')
  await assertManagementFollowActions()
  assert.equal(await follow.getAttribute('aria-current'), 'page')
  const manageURL = page.url()
  await follow.click()
  // 等待可能的异步路由切换；立即读 URL 会漏掉错误跳转。
  await assert.rejects(page.waitForURL(url => url.href !== manageURL, { timeout: 500 }), { name: 'TimeoutError' })
  await assertSelectedTab('追更管理')
  // 追更本身不显示返回，但从追更打开工具后，应能回到原标签。
  await openTools()
  await clickTo(tools.getByRole('link', { name: '资源配置', exact: true }), '/resources')
  const manageLocation = new URL(manageURL)
  const toolBack = await assertRoundBack('返回追更', manageLocation.pathname + manageLocation.search)
  await toolBack.click()
  await page.waitForURL(manageURL)
  await assertSelectedTab('追更管理')
  await assertFollowLayout('追更管理')

  await clickTo(updates, '/updates')
  await enterFollows()
  await assertSelectedTab('我的追更')
  await assertFollowLayout('我的追更')

  await clickTo(home, homePath)
  const openAnime = async () => {
    await openTools()
    const anime = tools.getByRole('link', { name: '动漫订阅', exact: true })
    assert.equal((await tools.getByRole('link').first().textContent()).trim(), '动漫订阅')
    assert.equal(await anime.getAttribute('href'), '/anime')
    assert.equal(await tools.getByRole('link', { name: '追更管理', exact: true }).count(), 0)
    await clickTo(anime, '/anime')
  }
  await openAnime()
  assert.equal(await follow.getAttribute('aria-current'), null)
  assert.equal(await follow.getAttribute('href'), '/follows')
  assert.equal(await followTabs(page).count(), 0)
  await header.getByRole('link', { name: '返回首页', exact: true }).click()
  await page.waitForURL(homeURL)

  // 用固定季度避免依赖当前日期，切换星期后验证 URL 和可见筛选状态均被恢复。
  await go('/anime?source=mikan&view=calendar&season=2026-07&day=all')
  const provider = page.getByRole('group', { name: '选择订阅站点', exact: true }).getByRole('button', { name: '蜜柑', exact: true })
  const weekday = page.getByRole('navigation', { name: '蜜柑日历分类', exact: true }).getByRole('button', { name: /^周三/ })
  await weekday.click()
  await page.waitForURL(url => url.searchParams.get('day') === '3')
  const catalogURL = page.url()
  const catalogLocation = new URL(catalogURL)
  const assertCatalogFilters = async () => {
    assert.equal(await weekday.getAttribute('aria-pressed'), 'true')
    assert.equal(await provider.getAttribute('aria-pressed'), 'true')
    assert.equal(await follow.getAttribute('aria-current'), null)
  }
  const subscriptionPlans = header.getByRole('link', { name: '订阅计划', exact: true })
  const subscriptionSettings = header.getByRole('link', { name: '动漫订阅设置', exact: true })
  const catalogBack = header.getByRole('link', { name: '返回首页', exact: true })
  const catalogTitle = header.getByText('动漫订阅', { exact: true })
  for (const width of [320, 399]) {
    await page.setViewportSize({ width, height: 844 })
    const [frame, title, back, plans, settings] = await Promise.all(
      [header, catalogTitle, catalogBack, subscriptionPlans, subscriptionSettings].map(el => el.boundingBox())
    )
    assert.equal(await catalogTitle.evaluate(el => el.scrollWidth <= el.clientWidth), true, '手机顶栏标题完整显示')
    assert(Math.abs(title.x + title.width / 2 - frame.x - frame.width / 2) < 1, '标题相对整个顶栏居中')
    assert(title.x >= back.x + back.width && title.x + title.width <= plans.x, '标题与两边控件不重叠')
    for (const action of [back, plans, settings]) {
      assert(action.width >= 44 && action.height >= 44, '三个入口均保留至少 44px 点击范围')
      assert(Math.abs(title.y + title.height / 2 - action.y - action.height / 2) < 1, '标题和控件同一行居中')
    }
  }
  await page.setViewportSize({ width: 320, height: 844 })
  const catalogBackBox = await catalogBack.boundingBox()
  const catalogTrailingAction = await subscriptionSettings.boundingBox()
  for (const [link, to] of [
    [subscriptionPlans, '/anime/subscriptions'],
    [subscriptionSettings, '/anime/settings'],
  ]) {
    await clickTo(link, to)
    assert.equal(new URL(page.url()).searchParams.get('returnTo'), catalogLocation.pathname + catalogLocation.search)
    const back = header.getByRole('button', { name: '返回上一页', exact: true })
    const isPlans = to === '/anime/subscriptions'
    const pageTitle = isPlans ? '动漫订阅计划' : '动漫订阅设置'
    const action = isPlans
      ? header.getByRole('button', { name: '刷新订阅列表', exact: true })
      : header.getByRole('link', { name: '订阅计划', exact: true })
    const [frame, title, left, right] = await Promise.all(
      [header, header.getByText(pageTitle, { exact: true }), back, action].map(el => el.boundingBox())
    )
    assert(Math.abs(title.x + title.width / 2 - frame.x - frame.width / 2) < 1)
    assert(title.x >= left.x + left.width && title.x + title.width <= right.x)
    assert.deepEqual(left, catalogBackBox, '目录、计划和设置的返回控件位置与大小相同')
    assert.deepEqual(right, catalogTrailingAction, '单个操作与目录最右侧操作对齐')
    assert.equal(await header.locator('a[href="/anime/new"]').count(), 0)
    await page.getByRole('heading', { name: pageTitle, level: 1, exact: true }).waitFor({ state: 'attached' })
    if (!isPlans) assert.equal(new URL(await action.getAttribute('href'), origin).searchParams.get('returnTo'), catalogLocation.pathname + catalogLocation.search)
    await back.click()
    await page.waitForURL(catalogURL)
    await assertCatalogFilters()
  }

  // 恢复上次筛选不能覆盖打开 RSS 前的首页历史记录。
  await home.click()
  await page.waitForURL(homeURL)
  await openAnime()
  await page.waitForURL(catalogURL)
  await assertCatalogFilters()
  await page.goBack()
  await page.waitForURL(homeURL)

  setRole('user')
  await go('/movie')
  await home.waitFor()
  assert.equal(await launcher.count(), 0)
  await enterFollows()
  await assertFollowViewportSizes('我的追更', false)
  await assertPersonalFollowActions()
  assert.equal(await followTabs(page).count(), 0)
  assert.equal(await page.getByRole('link', { name: '追更管理', exact: true }).count(), 0)
  assert.equal(await launcher.count(), 0)
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
  const requests = [], errors = [], passed = []
  let role = 'admin'
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, colorScheme: 'light', serviceWorkers: 'block' })
    await context.addInitScript(() => {
      if (!sessionStorage.getItem('account-menu-anonymous')) localStorage.setItem('admin_token', 'mock-account-menu-token')
      localStorage.setItem('cinema115-theme', 'light')
    })
    await context.route('**/api/**', async route => {
      const url = new URL(route.request().url()), endpoint = url.pathname
      requests.push(endpoint)
      let data = { configured: false, accounts: [], items: [], hasMore: false, total: 0, totalPages: 1, genres: [] }
      if (endpoint === '/api/auth/me') data = { user: { id: 'mock', username: 'account-menu-test', role, disabled: false } }
      else if (endpoint.includes('/notifications')) data = { items: [], unread: 3 }
      else if (endpoint === '/api/admin/follows' && url.searchParams.get('countsOnly') === '1') data = { counts: { pending: 2 } }
      else if (/^\/api\/admin\/anime\/catalog\/[^/]+\/seasons$/.test(endpoint)) data = { provider: endpoint.split('/').at(-2), seasons: ['2026-07'], fetchedAt: Date.now(), expiresAt: Date.now() + 60000 }
      else if (/^\/api\/admin\/anime\/catalog\/[^/]+$/.test(endpoint)) data = { provider: endpoint.split('/').at(-1), season: route.request().postDataJSON()?.season || '', days: [], items: [], fetchedAt: Date.now(), expiresAt: Date.now() + 60000 }
      else if (endpoint === '/api/admin/subtitles/config') data = { assrt: { configured: false } }
      else if (endpoint === '/api/admin/anime/rss-settings') data = { revision: 1, pollMinutes: 15, autoArchive: true, inactiveArchiveDays: 60 }
      else if (endpoint === '/api/admin/member-playback/users') data = { members: [], settings: { enabled: true, libraryIds: ['movies'], allowDownload: false } }
      else if (endpoint === '/api/admin/member-playback/settings') data = { settings: { enabled: true, libraryIds: ['movies'], allowDownload: false }, proxy: { listening: true } }
      else if (endpoint === '/api/admin/member-playback/libraries') data = { libraries: [{ ItemId: 'movies', Name: '电影', CollectionType: 'movies' }] }
      else if (endpoint === '/api/admin/invites') data = { invites: [], hasMore: false }
      else if (endpoint.endsWith('/tmdb/browse')) data = {
        items: Array.from({ length: 16 }, (_, index) => ({ id: index + 123, kind: 'movie', title: '测试海报 ' + (index + 1), overview: '', posterUrl: '', date: '2026-01-01', rating: 8.5, votes: 100 })),
        total: 16, totalPages: 1,
      }
      else if (endpoint.includes('/tmdb/detail/')) data = {
        id: 123, kind: 'movie', title: '示例电影', originalTitle: 'Example Film', overview: '账户菜单交互检查。', posterUrl: '', backdropUrl: '',
        date: '2016-07-01', rating: 8.5, votes: 100, tagline: '', status: 'Released', runtime: 106, episodeCount: 0,
        genres: [], countries: [], cast: [], seasons: [], collection: null, imdbId: '', imdbUrl: '', tmdbUrl: '',
      }
      else if (endpoint.includes('/emby/media/')) data = { media: { state: 'absent', kind: 'movie', tmdbId: '123', items: [], episodeCount: 0 }, baseUrl: '', serverId: '' }
      else if (endpoint.includes('recommendations')) data = { items: [], page: 1, totalPages: 1 }
      else if (endpoint.includes('/follows/')) data = { subscribed: false, request: null, libraryState: 'absent', items: [], hasMore: false }
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) })
    })
    for (const standalone of [false, true]) {
      const mobilePage = await context.newPage()
      mobilePage.setDefaultTimeout(8000)
      mobilePage.on('pageerror', error => errors.push(error.message))
      try {
        await checkMobileFollowNavigation(mobilePage, origin, standalone, value => { role = value })
        passed.push(`${standalone ? 'PWA 模拟独立模式' : '手机浏览器'}：工具页圆形返回与唯一 + 入口、追更标签与无返回布局、工具返回追更来源、动漫订阅筛选恢复`)
      } finally { await mobilePage.close() }
    }
    role = 'admin'
    if (process.argv.includes('--mobile-follow-navigation')) {
      assert.deepEqual(errors, [])
      console.log(JSON.stringify({ passed, pageErrors: errors }, null, 2))
      return
    }
    const page = await context.newPage()
    page.setDefaultTimeout(8000)
    page.on('pageerror', error => errors.push(error.message))
    const trigger = () => page.locator('button[aria-controls="header-management"]')
    const menu = () => page.getByRole('navigation', { name: '账户菜单', exact: true })
    const open = async () => {
      if (await trigger().getAttribute('aria-expanded') !== 'true') await trigger().click()
      await page.waitForFunction(() => {
        const element = document.querySelector('#header-management')
        return element && !element.hasAttribute('inert') && !element.dataset.menuMotion
      })
    }
    const close = async () => {
      await page.keyboard.press('Escape')
      await page.locator('#header-management').waitFor({ state: 'detached' })
      assert(await trigger().evaluate(el => document.activeElement === el))
    }
    const go = to => page.goto(origin + to, { waitUntil: 'networkidle' })
    const screenshot = name => page.screenshot({ path: path.join(__dirname, '../test-results', name + '.png') })
    const personalLinks = () => menu().locator('[aria-label="个人"] a')
    const adminDestinations = ['/follows/manage', '/anime', '/media/organize', '/users', '/logs', '/115', '/resources', '/telegram', '/emby']
    const personalMenu = async ordinary => {
      assert.deepEqual(await personalLinks().evaluateAll(links => links.map(link => link.getAttribute('href'))), [...(ordinary ? ['/account/playback'] : []), ...(page.viewportSize().width >= 640 ? ['/follows'] : [])])
      for (const to of adminDestinations) assert.equal(await menu().locator(`a[href="${to}"]`).count(), 0)
      assert.equal(await menu().locator('.account-category, .account-flyout, .account-expand').count(), 0)
      assert.equal(await menu().getByRole('button', { name: '外观设置', exact: true }).count(), 0, '账户菜单不再提供外观设置入口')
      assert.equal(await menu().getByRole('button', { name: '退出登录', exact: true }).count(), 1)
    }

    await go('/movie/123'); await open()
    await personalMenu(false)
    assert.equal(await menu().getByText('account-menu-test', { exact: true }).count(), 1)
    assert.equal(await menu().getByText('管理员', { exact: true }).count(), 1)
    const requestStart = requests.length
    await menu().getByRole('link', { name: '我的追更', exact: true }).hover()
    assert(requests.slice(requestStart).every(endpoint => endpoint === '/api/me/notifications/unread'))
    await screenshot('account-personal-desktop-light')
    await close()
    // Personal links remain native keyboard links; Escape, outside click and focus leaving close the panel.
    await trigger().focus(); await page.keyboard.press('Enter'); await menu().waitFor()
    await page.keyboard.press('Tab')
    assert(await menu().getByRole('link', { name: '我的追更', exact: true }).evaluate(el => el === document.activeElement))
    await page.keyboard.press('Enter'); await page.waitForURL('**/follows')
    await page.locator('#header-management').waitFor({ state: 'detached' })
    await open()
    assert.equal(await menu().getByRole('link', { name: '我的追更', exact: true }).getAttribute('aria-current'), 'page')
    await page.locator('.header-inner').click({ position: { x: 1, y: 1 } })
    await page.locator('#header-management').waitFor({ state: 'detached' })
    await open()
    await page.getByRole('link', { name: '电影', exact: true }).focus()
    await page.locator('#header-management').waitFor({ state: 'detached' })
    passed.push('personal-menu-only-with-keyboard-navigation-escape-outside-and-focus-close')

    // 管理入口按路径核验，追更入口可以携带默认筛选参数。
    await go('/movie/123'); await open()
    const desktopSidebar = page.getByRole('complementary', { name: '功能侧栏', exact: true })
    const drawer = page.getByRole('dialog', { name: '功能导航', exact: true })
    const sidebarPaths = await desktopSidebar.locator('a').evaluateAll(links => links.map(link => new URL(link.href).pathname))
    for (const to of adminDestinations) assert.equal(sidebarPaths.filter(path => path === to).length, 1)
    await desktopSidebar.getByRole('link', { name: '用户与邀请', exact: true }).click()
    await page.waitForURL('**/users'); await drawer.waitFor({ state: 'detached' })
    await page.locator('#header-management').waitFor({ state: 'detached' })
    assert.deepEqual(await page.locator('.navigation-card').evaluateAll(cards => cards.map(card => card.getAttribute('href'))), ['/users/list', '/users/invites'])
    assert.equal(await trigger().evaluate(el => el.classList.contains('selected')), false)
    await open(); await personalMenu(false); await close()
    await page.locator('.navigation-card[href="/users/list"]').click()
    await page.waitForURL('**/users/list')
    assert.equal(await page.getByRole('navigation', { name: '上级导航' }).getByRole('link', { name: '返回 用户与邀请', exact: true }).getAttribute('href'), '/users')
    await page.getByRole('complementary', { name: '功能侧栏', exact: true }).getByRole('link', { name: '用户与邀请', exact: true }).click()
    await page.waitForURL('**/users')
    await page.locator('.navigation-card[href="/users/invites"]').click()
    await page.waitForURL('**/users/invites')
    assert.equal(await page.locator('.management-heading').getByRole('link', { name: '用户管理', exact: true }).getAttribute('href'), '/users/list')
    await go('/emby/users?from=bookmark#users')
    assert.equal(new URL(page.url()).pathname, '/users/list')
    assert.equal(new URL(page.url()).search, '?from=bookmark')
    assert.equal(new URL(page.url()).hash, '#users')
    await go('/emby')
    assert.deepEqual(await page.locator('.navigation-card').evaluateAll(cards => cards.map(card => card.getAttribute('href'))), [
      '/emby/proxy', '/emby/library', '/emby/refresh', '/emby/deep-delete', '/emby/missing', '/emby/cache',
    ])
    await page.locator('.navigation-card[href="/emby/proxy"]').getByText('Emby 助手', { exact: true }).waitFor()
    assert.equal(await page.locator('.navigation-card[href="/users/list"]').count(), 0)
    await go('/follows/manage'); await open()
    assert.equal(await menu().getByRole('link', { name: '我的追更', exact: true }).getAttribute('aria-current'), null)
    await close()
    passed.push('management-links-in-left-sidebar-category-cards-breadcrumbs-and-bookmark-redirect')

    // Responsive menus retain notifications/theme controls on mobile and both themes fit the viewport.
    await go('/movie/123')
    for (const width of [1440, 640, 390, 320]) {
      await page.setViewportSize({ width, height: width === 640 ? 360 : 844 })
      if (width === 390) {
        // 手机详情页只保留返回与搜索，账户菜单集中到首页。
        await page.locator('.detail-nav-back').waitFor()
        assert.equal(await trigger().count(), 0)
        await go('/movie')
      }
      for (const dark of [false, true]) {
        await page.evaluate(async dark => {
          const code = await (await fetch('/src/components/ThemeSwitcher.vue')).text()
          const moduleURL = code.match(/["']([^"']*\/composables\/useTheme\.ts[^"']*)["']/)[1]
          const { useTheme } = await import(moduleURL)
          await useTheme().setTheme(dark ? 'dark' : 'light')
        }, dark)
        await open(); await personalMenu(false)
        const bounds = await menu().locator('.account-surface').boundingBox()
        assert(bounds.x >= 0 && bounds.x + bounds.width <= width)
        assert(bounds.y >= 0 && bounds.y + bounds.height <= page.viewportSize().height)
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
        assert.equal(await menu().getByRole('link', { name: /站内通知/ }).count(), width < 640 ? 1 : 0)
        if (width < 640) {
          const button = await trigger().boundingBox()
          const inner = await page.locator('.header-inner').boundingBox()
          assert(Math.abs(bounds.y - Math.max(inner.y + 12, button.y - 8)) <= 1 && Math.abs(bounds.x + bounds.width - inner.x - inner.width + 12) <= 1, '手机菜单保留安全区内 12px 顶距和右边距')
          assert.equal(await trigger().evaluate(el => document.querySelector('#header-management').contains(document.elementFromPoint(el.getBoundingClientRect().x + el.offsetWidth / 2, el.getBoundingClientRect().y + el.offsetHeight / 2))), true)
          assert.match(await menu().locator('.account-surface').evaluate(el => getComputedStyle(el).backdropFilter), /blur\(/, '菜单复用玻璃材质')
          assert.equal(await menu().locator('.account-content').evaluate(el => getComputedStyle(el).backdropFilter), 'none', '菜单内容不重复采样玻璃')
        }
        if (width === 1440 || width === 390) await screenshot(`account-personal-${width}-${dark ? 'dark' : 'light'}`)
        await close()
      }
    }
    // 确认手机面板按右上角展开，动画只写入透明度和变换属性。
    const expansion = await page.evaluate(async () => {
      document.querySelector('[aria-controls="header-management"]').click()
      await new Promise(requestAnimationFrame)
      const menu = document.querySelector('#header-management'), panel = menu.querySelector('[data-menu-panel]')
      window.accountMotionSamples = menu.getAnimations({ subtree: true })
      const [animation] = accountMotionSamples
      animation.pause()
      const duration = animation.effect.getTiming().duration
      const read = time => {
        animation.currentTime = time
        const { x, y, width, height } = panel.getBoundingClientRect()
        return { x, y, width, height, layoutWidth: panel.offsetWidth, layoutHeight: panel.offsetHeight, opacity: Number(getComputedStyle(panel).opacity) }
      }
      const frames = animation.effect.getKeyframes()
      return { duration, count: accountMotionSamples.length, properties: Object.keys(frames[0]), start: read(0), middle: read(80), end: read(duration) }
    })
    assert.equal(expansion.count, 1)
    assert(expansion.duration <= 310)
    assert.deepEqual(expansion.properties.filter(key => !['offset', 'computedOffset', 'easing', 'composite'].includes(key)).sort(), ['opacity', 'transform'])
    assert.equal(expansion.start.opacity, 0)
    assert(expansion.middle.opacity > .75 && expansion.end.opacity === 1, '文字在动画前段就已可读')
    assert(expansion.start.width < expansion.end.width && expansion.start.y < expansion.end.y, '从右上角平移并放大')
    assert(Math.abs(expansion.start.width / expansion.end.width - expansion.start.height / expansion.end.height) < .005, '面板等比缩放')
    assert.equal(expansion.start.layoutWidth, expansion.end.layoutWidth)
    assert.equal(expansion.start.layoutHeight, expansion.end.layoutHeight)
    await page.evaluate(() => { for (const animation of accountMotionSamples) { try { animation.finish() } catch {} } })
    await open(); await close()
    // 退场中重新打开，旧节点的完成事件不能使新菜单变为 inert 或遗留旧 Promise。
    await trigger().click()
    await page.evaluate(async () => {
      const trigger = document.querySelector('button[aria-controls="header-management"]')
      trigger.click(); await Promise.resolve(); trigger.click()
    })
    await open()
    assert.equal(await menu().getAttribute('inert'), null)
    await close()
    await open()
    const reversal = await page.evaluate(async () => {
      const trigger = document.querySelector('button[aria-controls="header-management"]')
      const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
      const read = menu => {
        const box = menu.querySelector('[data-menu-panel]').getBoundingClientRect()
        return { x: box.x, y: box.y, width: box.width, height: box.height, opacity: Number(getComputedStyle(menu.querySelector('[data-menu-panel]')).opacity) }
      }
      trigger.click(); await frame()
      const leaving = document.querySelector('#header-management')
      const oldAnimations = leaving.getAnimations({ subtree: true })
      for (const animation of oldAnimations) { animation.pause(); animation.currentTime = 100 }
      const before = read(leaving)
      trigger.click(); await frame()
      const entering = document.querySelector('#header-management')
      for (const animation of entering.getAnimations({ subtree: true })) { animation.pause(); animation.currentTime = 0 }
      const after = read(entering)
      const oldStopped = oldAnimations.every(animation => animation.playState === 'idle')
      for (const animation of entering.getAnimations({ subtree: true })) animation.finish()
      return { before, after, oldStopped }
    })
    for (const key of ['x', 'y', 'width', 'height', 'opacity']) assert(Math.abs(reversal.before[key] - reversal.after[key]) < .5, '反向打开承接之前的视觉状态')
    assert(reversal.oldStopped, '旧节点的动画应立即释放')
    await open(); await close()
    await trigger().focus(); await page.keyboard.press('Enter'); await open()
    assert(await menu().getByRole('link', { name: /站内通知/ }).evaluate(el => el === document.activeElement), '手机键盘打开后焦点落在可见菜单项')
    await close()
    await open()
    const contraction = await page.evaluate(async () => {
      document.querySelector('[aria-controls="header-management"]').click()
      await new Promise(requestAnimationFrame)
      const menu = document.querySelector('#header-management')
      const [animation] = menu.getAnimations({ subtree: true })
      const duration = animation.effect.getTiming().duration
      animation.pause(); animation.currentTime = duration
      const opacity = getComputedStyle(menu.querySelector('[data-menu-panel]')).opacity
      animation.finish()
      return { duration, opacity }
    })
    assert(contraction.duration <= 170 && contraction.opacity === '0', '收起快速淡出')
    await page.locator('#header-management').waitFor({ state: 'detached' })
    await open()
    const currentURL = page.url(), back = await followEntry(page).boundingBox()
    await page.mouse.click(back.x + back.width / 2, back.y + back.height / 2)
    await page.locator('#header-management').waitFor({ state: 'detached' })
    assert.equal(page.url(), currentURL, '打开菜单时外部点击只关闭菜单，不触发下方追更入口')
    await trigger().click()
    await page.waitForFunction(() => document.querySelector('#header-management')?.dataset.menuMotion === 'entering')
    const source = await trigger().boundingBox()
    await page.mouse.click(source.x + source.width / 2, source.y + source.height / 2)
    await page.locator('#header-management').waitFor({ state: 'detached' })
    assert.equal(await trigger().getAttribute('aria-expanded'), 'false', '展开时再次点击来源位置关闭菜单')
    await open()
    await page.evaluate(async () => { document.querySelector('button[aria-controls="header-management"]').click(); await new Promise(resolve => requestAnimationFrame(resolve)); for (const animation of document.querySelector('#header-management').getAnimations({ subtree: true })) animation.pause() })
    await page.setViewportSize({ width: 390, height: 800 })
    await page.locator('#header-management').waitFor({ state: 'detached' })
    await open(); await page.setViewportSize({ width: 844, height: 390 })
    await page.locator('#header-management').waitFor({ state: 'detached' })
    await page.setViewportSize({ width: 390, height: 844 })
    passed.push('手机面板只动画透明度和变换，保留快速反向交接')
    passed.push('快速淡出、外部点击不穿透、二次点击关闭及退场 resize 清理')

    await page.setViewportSize({ width: 390, height: 320 })
    await page.evaluate(() => { document.documentElement.style.setProperty('--app-safe-top', '28px'); document.documentElement.style.setProperty('--app-safe-left', '28px'); document.documentElement.style.setProperty('--app-safe-right', '22px'); document.documentElement.style.setProperty('--app-safe-bottom', '24px') })
    await open()
    const shortBounds = await menu().locator('.account-surface').boundingBox(), safeTrigger = await trigger().boundingBox()
    assert(Math.abs(shortBounds.y - Math.max(40, safeTrigger.y - 8)) <= 1 && shortBounds.y >= 40, '菜单避开顶部安全区并保留 12px 顶距')
    assert(shortBounds.y + shortBounds.height <= 296 + 1, '短屏面板避开底部安全区')
    assert.equal(await menu().locator('.account-content').evaluate(el => el.scrollHeight > el.clientHeight), true)
    await screenshot('account-motion-short-safe-area')
    await close()
    await page.setViewportSize({ width: 390, height: 844 })
    await page.evaluate(() => { for (const side of ['top', 'left', 'right', 'bottom']) document.documentElement.style.removeProperty(`--app-safe-${side}`) })
    await go('/notifications')
    assert.equal(await trigger().count(), 0)
    await go('/movie')
    passed.push('短屏内部滚动、非零四侧安全区与通知页隐藏账户入口')
    await open()
    // 主题切换前菜单应彻底移除，快照不能包含退场中的菜单。
    await page.evaluate(async () => {
      const code = await (await fetch('/src/components/ThemeSwitcher.vue')).text()
      const moduleURL = code.match(/["']([^"']*\/composables\/useTheme\.ts[^"']*)["']/)[1]
      const { useTheme } = await import(moduleURL)
      await useTheme().setTheme('light')
      const start = document.startViewTransition.bind(document)
      window.themeSnapshotMenus = []
      window.themeSnapshotOrigins = []
      document.startViewTransition = callback => {
        window.themeSnapshotMenus.push(!!document.querySelector('#header-management'))
        window.themeSnapshotOrigins.push(document.documentElement.style.getPropertyValue('--theme-reveal-origin'))
        return start(callback)
      }
    })
    const touchSession = await context.newCDPSession(page)
    for (const [index, activation] of ['mouse', 'touch', 'keyboard'].entries()) {
      // 第三次从跟随系统切到浅色，先设为系统深色，确保本次确实发生视觉转场。
      if (activation === 'keyboard') await page.emulateMedia({ colorScheme: 'dark' })
      await open()
      const themeButton = menu().locator('.theme-toggle')
      const bounds = await themeButton.boundingBox()
      const offset = activation === 'mouse' ? { x: 20, y: 12 } : activation === 'touch' ? { x: bounds.width - 18, y: bounds.height - 10 } : { x: bounds.width / 2, y: bounds.height / 2 }
      const expected = { x: bounds.x + offset.x, y: bounds.y + offset.y }
      if (activation === 'mouse') await themeButton.click({ position: offset })
      else if (activation === 'touch') {
        // 仅在手机尺寸的触摸用例中开启真实触摸，不改变前面桌面布局检查的输入环境。
        await touchSession.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 })
        await touchSession.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: expected.x, y: expected.y }] })
        await touchSession.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      }
      else { await themeButton.focus(); await themeButton.press('Enter') }
      await page.locator('#header-management').waitFor({ state: 'detached' })
      await page.waitForFunction(count => themeSnapshotMenus.length === count, index + 1)
      assert.deepEqual(await page.evaluate(() => themeSnapshotMenus), Array(index + 1).fill(false))
      assert(await trigger().evaluate(el => document.activeElement === el))
      const [x, y] = (await page.evaluate(() => themeSnapshotOrigins.at(-1))).split(' ').map(parseFloat)
      assert(Math.abs(x - expected.x) < 1 && Math.abs(y - expected.y) < 1, `${activation} 应保留菜单关闭前的触发坐标或按钮中心`)
      await page.waitForFunction(() => !document.documentElement.classList.contains('theme-reveal'))
    }
    await touchSession.send('Emulation.setTouchEmulationEnabled', { enabled: false })
    await touchSession.detach()
    passed.push('theme-menu-mouse-touch-origins-and-keyboard-center-survive-menu-unmount')
    await open()
    await menu().getByRole('link', { name: /站内通知/ }).click()
    await page.waitForURL('**/notifications'); await page.locator('#header-management').waitFor({ state: 'detached' })
    await page.emulateMedia({ reducedMotion: 'reduce' }); await go('/movie'); await open()
    assert.equal(await menu().evaluate(el => el.getAnimations({ subtree: true }).length), 0)
    await close()
    passed.push('desktop-mobile-themes-short-screen-notifications-and-reduced-motion')

    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await go('/movie')
    const posters = page.locator('.media-poster-card')
    await posters.first().waitFor()
    const touch = await context.newCDPSession(page)
    await touch.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 })
    const tap = async ({ x, y }) => {
      await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] })
      await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    }
    const center = ({ x, y, width, height }) => ({ x: x + width / 2, y: y + height / 2 })
    const logo = center(await page.locator('.workspace-brand').boundingBox())
    await posters.first().evaluate((poster, y) => window.scrollBy({ top: poster.getBoundingClientRect().top - y + 12, behavior: 'instant' }), logo.y)
    const hasPosterBehind = point => page.evaluate(({ x, y }) => document.elementsFromPoint(x, y).some(el => el.closest('.media-poster-card')), point)
    const movieURL = page.url()
    assert(await hasPosterBehind(logo), '徽标下方应有一张可点击的海报')
    await tap(logo)
    assert.equal(page.url(), movieURL, '点击徽标不会打开下层海报')
    await open()
    const themePoint = center(await menu().locator('.theme-toggle').boundingBox())
    const logoutPoint = center(await menu().getByRole('button', { name: '退出登录', exact: true }).boundingBox())
    assert(await hasPosterBehind(themePoint), '主题按钮下方应有一张可点击的海报')
    await close()

    const pauseMotion = (phase, time) => page.evaluate(async ({ phase, time }) => {
      await new Promise(requestAnimationFrame)
      const menu = document.querySelector('#header-management')
      if (menu?.dataset.menuMotion !== phase) throw Error('账户菜单动画阶段不符：' + phase)
      window.accountMotionSamples = menu.getAnimations({ subtree: true })
      for (const animation of accountMotionSamples) { animation.pause(); animation.currentTime = time }
    }, { phase, time })
    const finishMotion = () => page.evaluate(() => { for (const animation of accountMotionSamples) animation.finish() })
    await trigger().evaluate(el => el.click())
    await pauseMotion('entering', 0)
    await tap(logoutPoint)
    await page.waitForFunction(() => !document.querySelector('#header-management')?.dataset.menuMotion)
    assert.equal(await trigger().getAttribute('aria-expanded'), 'true', '提前点到尚未显示的退出登录，只展开菜单')
    assert.equal(await page.evaluate(() => localStorage.getItem('admin_token')), 'mock-account-menu-token')
    await open()
    await page.keyboard.press('Escape')
    await pauseMotion('leaving', 75)
    assert(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.hasAttribute('data-menu-scrim'), themePoint), '退场中由遮罩接住原主题按钮位置的点击')
    await tap(themePoint)
    assert.equal(page.url(), movieURL, '收起动画时点按不会打开海报')
    await finishMotion()
    await page.locator('#header-management').waitFor({ state: 'detached' })

    await trigger().evaluate(el => el.click())
    await pauseMotion('entering', 0)
    assert.equal(await menu().locator('[data-menu-panel]').evaluate(el => getComputedStyle(el).opacity), '0', '验证主题按钮在尚未露出时的点按')
    await tap(themePoint)
    await page.waitForFunction(() => document.documentElement.classList.contains('theme-reveal'))
    await page.waitForFunction(() => localStorage.getItem('cinema115-theme') === 'dark', null, { timeout: 2000 })
    assert.equal(await trigger().getAttribute('aria-expanded'), 'false')
    const [themeX, themeY] = (await page.evaluate(() => document.documentElement.style.getPropertyValue('--theme-reveal-origin'))).split(' ').map(parseFloat)
    assert(Math.abs(themeX - themePoint.x) < 1 && Math.abs(themeY - themePoint.y) < 1, '提前点按仍用真实触点播放主题动效')
    await tap(themePoint)
    await page.waitForFunction(() => !document.documentElement.classList.contains('theme-reveal'))
    assert.equal(page.url(), movieURL, '主题转场中再次点按不会打开海报')
    assert.equal(await page.locator('#header-management').count(), 0)
    const posterHref = await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.closest('.media-poster-card')?.href, themePoint)
    assert(posterHref, '转场结束后应恢复下层海报的点击')
    await tap(themePoint)
    await page.waitForURL(posterHref)
    await touch.send('Emulation.setTouchEmulationEnabled', { enabled: false })
    await touch.detach()
    await page.emulateMedia({ reducedMotion: 'reduce' })
    passed.push('手机首页徽标和菜单退场不穿透，展开早期一次点按即切换主题，转场结束后恢复海报点击')

    role = 'user'
    await page.setViewportSize({ width: 1440, height: 900 })
    await go('/movie/123'); await open(); await personalMenu(true)
    assert.equal(await menu().getByText('普通用户', { exact: true }).count(), 1)
    assert.equal(await menu().locator('.account-row:visible').count(), 3)
    await close()
    // 手机首页的账户菜单只提供个人播放，追更由底栏进入。
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.detail-nav-back').click(); await page.waitForURL('**/movie')
    await open()
    assert.deepEqual(await personalLinks().evaluateAll(links => links.map(link => link.getAttribute('href'))), ['/account/playback'])
    await close()
    await followEntry(page).click(); await page.waitForURL('**/follows')
    assert.equal(await followEntry(page).getAttribute('aria-current'), 'page')
    await go('/tv')
    const ordinaryStart = requests.length
    for (const destination of ['/users', '/users/list', '/users/invites', '/emby/users']) {
      await go(destination)
      assert.equal(new URL(page.url()).pathname, '/tv')
      assert.equal(await page.getByRole('heading', { name: '用户与邀请', exact: true }).count(), 0)
    }
    assert(requests.slice(ordinaryStart).every(endpoint => !endpoint.startsWith('/api/admin/')))
    await open(); await menu().getByRole('button', { name: '退出登录', exact: true }).click()
    await page.waitForURL('**/login')
    assert.equal(await page.evaluate(() => localStorage.getItem('admin_token')), null)
    role = 'admin'; await go('/movie'); await open()
    await menu().getByRole('button', { name: '退出登录', exact: true }).click()
    await page.waitForURL('**/admin/login')
    assert.equal(await page.evaluate(() => localStorage.getItem('admin_token')), null)
    await page.evaluate(() => sessionStorage.setItem('account-menu-anonymous', 'true'))
    for (const destination of ['/users', '/users/list', '/users/invites']) {
      await go(destination)
      assert.equal(new URL(page.url()).pathname, '/admin/login')
      assert.equal(new URL(page.url()).searchParams.get('redirect'), destination)
    }
    assert.deepEqual(errors, [])
    passed.push('ordinary-user-role-scope-access-denied-and-both-role-logout-destinations')
    console.log(JSON.stringify({ passed, pageErrors: errors }, null, 2))
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
