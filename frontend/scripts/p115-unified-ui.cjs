// 账号操作全部使用模拟接口，不修改真实凭据。
const path = require('node:path'), os = require('node:os'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
  const browser = await chromium.launch({ executablePath: 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block', timezoneId: 'Asia/Shanghai' })
    await page.addInitScript(() => {
      localStorage.setItem('admin_token', 'mock')
      const schedule = window.setInterval.bind(window), cancel = window.clearInterval.bind(window)
      const polls = new Set()
      window.p115Polls = polls
      window.setInterval = (handler, delay, ...args) => {
        const timer = schedule(handler, delay, ...args)
        if (delay === 10000) polls.add(timer)
        return timer
      }
      window.clearInterval = timer => { polls.delete(timer); cancel(timer) }
    })
    page.setDefaultTimeout(10000)
    const errors = [], writes = [], reads = [], passed = []
    page.on('pageerror', e => errors.push(e.message))
    let primary = { id: 'main', name: '历史名称', uid: '2461229', primary: true, configured: true, revision: 1, loginClient: 'tv', summary: {vip:'vip',spaceKnown:true,remainingBytes:1099511627776,checkedAt:'2026-10-01T00:00:00Z'} }
    const pool = Array.from({ length: 6 }, (_, i) => ({ id: 'pool-' + i, name: '小号-' + (i + 1), uid: '121843' + i, primary: false, configured: true, revision: 1, loginClient: '115ipad', playbackParentCid: '3526857162909576292', pool: { state:i === 5 ? 'invalid_credentials' : 'ready', mode:'enabled', sessions:0 } }))
    const accountsPath = '/api/admin/p115/accounts', poolPath = '/api/admin/member-playback/pool', drivesPath = '/api/admin/member-playback/personal-drives'
    const sectionReads = () => reads.filter(p => [accountsPath, poolPath, drivesPath].includes(p))
    const drives = [{ userId: 'viewer', username: '测试用户', driveStatus: { state: 'ready', message: '最近检查通过' }, vip: 'vip' }]
    drives.push(
      { userId:'waiting', username:'待检查用户', driveStatus:{state:'pending', message:'等待检查'} },
      { userId:'invalid', username:'异常用户', driveStatus:{state:'invalid_login', message:'登录已失效，请重新登录'} },
    )
    let rejectCookie = true, rejectDelete = false, rejectPool = false, rejectAccounts = false, statusResult = 'ready'
    await page.route('**/api/**', async route => {
      const req = route.request(), p = new URL(req.url()).pathname, method = req.method()
      const body = req.postData() ? req.postDataJSON() : null
      if (method === 'GET') reads.push(p); else writes.push({ path: p, method, body })
      let data = {}, status = 200
      if (p === '/api/auth/me') data = { user: { id: 'admin', role: 'admin', username: 'admin' } }
      else if (p === poolPath) {
        if (rejectPool) { status = 502; data = { error: '小号池读取失败' } }
        else data = { accounts: pool, settings: { maxSessions: 3 } }
      } else if (p === drivesPath || p === drivesPath + '/viewer/check') data = { drives }
      else if (p === accountsPath) {
        if (method === 'POST') {
          if (body.primary) primary = { id: 'created-main', name: '主账号', primary: true, configured: false, uid: '', revision: 1, loginClient: '' }
          else pool.push({ ...pool[0], id: 'added-pool', name: body.name, configured: false, uid: '', playbackParentCid: '', users: [], userCount: 0 })
        }
        if (rejectAccounts && method === 'GET') { status = 502; data = { error: '读取主账号失败' } }
        else data = { accounts: [...(primary ? [primary] : []), ...pool] }
      } else if (p.endsWith('/qrcode') && method === 'POST') {
        data = { qrId: 'mock-id', sessionId: 'mock-session', qrcode: 'mock-qr', expiresAt: new Date(Date.now() + 60000).toISOString() }
      } else if (p.endsWith('/replacement') && method === 'DELETE') { status = 204 }
      else if (p.endsWith('/status')) {
        if (statusResult === 'unavailable') { status = 502; data = { error: '暂时无法验证 Cookie，请重试' } }
        else {
          if (statusResult === 'ready') Object.assign(primary.summary, {
            offlineQuotaKnown: true, offlineQuotaSurplus: 2450, offlineQuotaTotal: 3500,
            offlineQuotaCheckedAt: Date.parse('2026-10-01T14:35:00+08:00'),
          })
          data = { connected: statusResult === 'ready', configured: true, loginClient: primary.loginClient, summary: primary.summary }
        }
      }
      else if (method === 'PUT') {
        if (rejectCookie) { status = 422; data = { error: 'Cookie 无效，原配置未修改' } }
        else {
          primary = { ...primary, id: 'rotated-main', uid: '999', revision: primary.revision + 1, loginClient: '', configured: true, summary: {vip:'normal',spaceKnown:true,remainingBytes:0,checkedAt:'2026-10-01T00:00:00Z'} }
          data = { status: 'success', connected: true, configured: true }
        }
      } else if (method === 'DELETE' && p.endsWith('/login')) { primary.configured = false; primary.revision++; primary.loginClient = ''; primary.uid = ''; status = 204 }
      else if (method === 'DELETE') {
        if (rejectDelete) { status = 500; data = { error: '删除失败，请重试' } } else primary = undefined
      }
      await route.fulfill({ status, contentType: 'application/json', body: status === 204 ? undefined : JSON.stringify(data) })
    })
    const base = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
    await page.goto(base + '/helper115')
    const main = page.getByRole('region', { name: '主账号配置' }), shared = page.getByRole('region', { name: '共享小号池', exact: true })
    const personal = page.getByRole('region', { name: '个人网盘状态', exact: true })
    const navigation = page.getByRole('navigation', { name: '115 助手导航' })
    const tab = name => navigation.getByRole('link', { name, exact: true })
    const refresh = page.getByRole('button', { name: '刷新状态', exact: true })
    const profile = main.getByRole('region', { name: '账号资料' })
    const quota = profile.locator('.storage').filter({ hasText: '离线配额' })
    const quotaValue = quota.locator('p')
    const connection = main.getByRole('status').filter({ has: page.locator('.primary-status') })
    const checkButton = main.getByRole('button', { name: '检测登录状态', exact: true })
    const loginButton = main.getByRole('button', { name: '重新登录', exact: true })
    async function active(name) {
      await page.locator('.p115-tabs [aria-current="page"]').filter({ hasText: name }).waitFor()
      assert.equal(await navigation.locator('[aria-current="page"]').count(), 1)
      assert.equal(await tab(name).getAttribute('aria-current'), 'page')
      assert.equal(await page.evaluate(() => window.p115Polls.size), name === '小号池' ? 1 : 0)
    }
    async function refreshOnly(pathname) {
      const before = sectionReads().length
      await page.waitForFunction(() => Array.from(document.querySelectorAll('[aria-label="刷新状态"]')).filter(el => el.getClientRects().length).length === 1)
      await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname === pathname), refresh.click()])
      await refresh.waitFor()
      assert.deepEqual(sectionReads().slice(before), [pathname])
    }
    await main.getByRole('heading', { name: '主账号', exact: true }).waitFor()
    await active('主账号')
    assert.deepEqual(sectionReads(), [accountsPath])
    await refreshOnly(accountsPath)
    await connection.getByText('尚未检测', {exact:true}).waitFor()
    assert.equal(await profile.locator('progress').count(), 0)
    await quota.getByText('暂未获取', { exact: true }).waitFor()
    Object.assign(primary.summary, { offlineQuotaKnown: true, offlineQuotaSurplus: 0, offlineQuotaTotal: 0 })
    primary.summary.totalBytes = 2199023255552
    await refreshOnly(accountsPath)
    await profile.getByText('50%', {exact:true}).waitFor()
    await profile.getByText('VIP', {exact:true}).waitFor()
    await profile.getByText('1 TB', { exact: true }).waitFor()
    assert.equal(await quotaValue.innerText(), '剩余 0')
    assert.equal(await quotaValue.locator('strong.drive-caution').innerText(), '0')
    assert.equal(await quotaValue.getAttribute('title'), '离线提交后自动扣减，检测登录状态可手动校准')
    assert.equal(await profile.locator('time').count(), 0)
    assert.equal(reads.filter(p=>p.endsWith('/status')).length,0)
    assert.equal(await shared.count(), 0)
    assert.equal(await personal.count(), 0)
    assert.equal(await main.locator('select,input').count(), 0)
    assert.equal(await main.getByText(/秒传目录/).count(), 0)
    assert.equal(await main.getByRole('button', { name: /人使用/ }).count(), 0)
    await checkButton.click()
    await connection.getByText('本次检测通过', { exact: true }).waitFor()
    await quota.getByText('剩余 2,450 / 3,500', { exact: true }).waitFor()
    assert.equal(await quotaValue.locator('.drive-caution').count(), 0)
    assert.equal(await quotaValue.getAttribute('title'), '配额校准于 2026/10/01 14:35（离线提交后自动扣减，检测登录状态可手动校准）')
    assert.equal(await connection.locator('time').count(), 1)
    statusResult = 'unavailable'
    await checkButton.click()
    await main.getByRole('alert').getByText('暂时无法验证 Cookie，请重试').waitFor()
    await connection.getByText('暂时无法验证', { exact: true }).waitFor()
    await quota.getByText('（上次记录）').waitFor()
    assert.equal(await connection.locator('time').count(), 1)
    assert(await checkButton.evaluate(el => el.classList.contains('primary-button-accent')))
    statusResult = 'invalid'
    await checkButton.click()
    await connection.getByText('登录失效', { exact: true }).waitFor()
    await quota.getByText('（上次记录）').waitFor()
    assert(await loginButton.evaluate(el => el.classList.contains('primary-button-accent')))
    statusResult = 'ready'
    await checkButton.click()
    await connection.getByText('本次检测通过', { exact: true }).waitFor()
    // 刷新后的服务器记录优先于浏览器上次检测结果，资料时间保持独立。
    primary.summary.loginState = 'invalid'
    primary.summary.loginCheckedAt = new Date(Date.now() - 60000).toISOString()
    await refreshOnly(accountsPath)
    await connection.getByText('登录失效', { exact: true }).waitFor()
    assert.equal(await connection.locator('time').getAttribute('datetime'), primary.summary.loginCheckedAt)
    primary.summary.loginState = 'ready'
    primary.summary.loginCheckedAt = new Date().toISOString()
    await refreshOnly(accountsPath)
    await connection.getByText('最近检测通过', { exact: true }).waitFor()
    assert.equal(await quota.getByText('（上次记录）').count(), 0)
    assert.equal(await profile.locator('time').getAttribute('datetime'), primary.summary.loginCheckedAt)
    passed.push('probe-results-control-recovery-action-and-timestamp')
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 844 })
      for (const dark of [false, true]) {
        await page.evaluate(d => document.documentElement.classList.toggle('dark', d), dark)
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
        assert(await quota.evaluate(el => el.scrollWidth <= el.clientWidth + 1), '离线配额溢出 ' + width)
        assert(await quota.getByText('剩余 2,450 / 3,500', { exact: true }).isVisible())
        assert(await navigation.evaluate(el => el.scrollWidth <= el.clientWidth + 1), '三个标签应同时可见')
        assert.equal(await navigation.getByRole('link').count(), 3)
        await page.waitForFunction(() => Array.from(document.querySelectorAll('[aria-label="刷新状态"]')).filter(el => el.getClientRects().length).length === 1)
        assert((await refresh.boundingBox()).width >= 40)
        assert.equal(await main.getByText(/常用功能|运行详情/).count(), 0)
        await page.screenshot({ path: path.join(os.tmpdir(), `cinema115-unified-${width}-${dark}.png`), fullPage: false })
      }
    }
    await page.setViewportSize({ width: 1440, height: 900 })
    // 局域网 HTTP 访问不一定提供 Clipboard API。
    await page.evaluate(() => {
      Object.defineProperty(navigator,'clipboard',{configurable:true,value:undefined})
      document.execCommand = command => { window.copiedUID = document.querySelector('textarea')?.value; return command === 'copy' }
    })
    await profile.getByRole('button',{ name:'复制 UID 2461229' }).click()
    assert.equal(await page.evaluate(()=>window.copiedUID), primary.uid)
    await tab('小号池').click()
    await shared.getByRole('heading', { name: '小号-1', exact: true }).waitFor()
    await active('小号池')
    assert.equal(new URL(page.url()).hash, '#pool')
    assert.equal(await main.count(), 0)
    assert.equal(await shared.getByText(/会员未知|运行详情|链接数/).count(), 0)
    assert.equal(await shared.locator('article').count(), 6)
    await shared.getByRole('searchbox').fill('1218432')
    assert.equal(await shared.locator('article').count(), 1)
    await shared.getByRole('searchbox').clear()
    await refreshOnly(poolPath)
    await shared.getByText('还可分配 15 个名额').waitFor()
    await shared.getByRole('button', { name: '只看异常 (1)' }).click()
    assert.equal(await shared.locator('article').count(), 1)
    await shared.getByText('登录失效').waitFor()
    await tab('个人网盘').click()
    await active('个人网盘')
    assert.equal(new URL(page.url()).hash, '#personal-drives')
    assert.equal(await shared.count(), 0)
    await personal.getByText('测试用户', { exact: true }).waitFor()
    await personal.getByText('VIP', { exact: true }).waitFor()
    await personal.getByText('已绑定 3 位用户').waitFor()
    assert.equal(await personal.getByRole('searchbox').count(), 0)
    assert.equal(await personal.getByText(/已签发|链接数|绑定编号/).count(), 0)
    await page.setViewportSize({ width: 320, height: 900 })
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    assert(await navigation.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
    assert.equal(await personal.getByRole('listitem').count(), 3)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
    await page.getByText('已绑定 3 位用户').click()
    await page.screenshot({ path: path.join(os.tmpdir(), 'cinema115-personal-mobile.png') })
    await personal.getByRole('button', { name:'只看异常 (1)' }).click()
    await personal.getByText('异常用户', {exact:true}).waitFor()
    assert.equal(await personal.getByRole('listitem').count(), 1)
    await personal.getByRole('button', { name:'显示全部' }).click()
    await personal.getByText('待检查用户', {exact:true}).waitFor()
    passed.push('personal-drive-filter-excludes-pending')
    await page.setViewportSize({ width: 1440, height: 900 })
    drives.push(...[1,2,3].map(i => ({userId:'user'+i,username:'用户'+i,driveStatus:{state:'ready'}})))
    await refreshOnly(drivesPath)
    await personal.getByRole('searchbox').fill('不存在')
    await personal.getByText('没有匹配的个人网盘').waitFor()
    await personal.getByRole('button', {name:'清除筛选'}).click()
    await refreshOnly(drivesPath)
    const check = page.waitForResponse(response => new URL(response.url()).pathname === drivesPath + '/viewer/check')
    await personal.getByRole('button', { name: '检查 测试用户 的个人网盘' }).click()
    await check
    assert.equal(writes.at(-1).path, drivesPath + '/viewer/check')
    await page.goBack()
    await active('小号池')
    await tab('主账号').click()
    await active('主账号')
    passed.push('three-visible-tabs-and-scoped-refresh')
    await loginButton.click()
    await page.getByRole('button', { name: '改用手动 Cookie 登录' }).click()
    await page.getByRole('dialog').getByText(/重新登录同一 UID/).waitFor()
    await page.getByLabel('Cookie', { exact: true }).fill('UID=999_A; SEID=mock')
    await page.getByRole('button', { name: '验证并继续' }).click()
    await page.getByRole('alert').getByText('Cookie 无效，原配置未修改').waitFor()
    assert.equal(primary.uid, '2461229')
    rejectCookie = false
    await page.getByRole('button', { name: '验证并继续' }).click()
    await page.getByRole('dialog').waitFor({ state: 'detached' })
    await profile.getByText('999', { exact: true }).waitFor()
    await profile.getByText('普通用户',{exact:true}).waitFor()
    await profile.getByText('0 B', { exact: true }).waitFor()
    await checkButton.click()
    await connection.getByText('本次检测通过', { exact: true }).waitFor()
    assert(reads.includes('/api/admin/p115/accounts/rotated-main/status'))
    assert.equal(pool[0].uid, '1218430')
    passed.push('cookie-failure-preserves-account-and-uid-change-refreshes-id')
    const more = main.getByRole('button', { name: '主账号更多操作' })
    await more.click()
    await main.getByRole('button', { name: '清除登录信息' }).click()
    const before = writes.length
    await page.getByRole('dialog').getByText(/资源管理与使用主网盘/).waitFor()
    await page.getByRole('button', { name: '取消', exact: true }).click()
    assert.equal(writes.length, before)
    assert.equal(await main.getByRole('group', { name:'账号操作' }).count(), 0)
    await more.click()
    await main.getByRole('button', { name: '清除登录信息' }).click()
    await page.getByRole('button', { name: '确认清除' }).click()
    await connection.getByText('未登录', { exact: true }).waitFor()
    assert.equal(await profile.getByText(/999|存储空间|离线配额/).count(), 0)
    passed.push('offline-quota-refresh-warning-layout-and-logout')
    assert.equal(await checkButton.count(), 0)
    assert(pool.every(a => a.configured))
    await more.click()
    await main.getByRole('button', { name: '删除主账号配置' }).click()
    rejectDelete = true
    await page.getByRole('button', { name: '确认删除' }).click()
    await page.getByRole('dialog').getByText('删除失败，请重试', { exact: true }).waitFor()
    rejectDelete = false
    await page.getByRole('button', { name: '确认删除' }).click()
    await main.getByRole('heading', { name: '主账号未配置' }).waitFor()
    assert.equal(await shared.count(), 0)
    await page.getByRole('button', { name: '配置主账号', exact: true }).click()
    await main.getByRole('heading', { name: '主账号', exact: true }).waitFor()
    assert.equal(writes.at(-1).body.primary, true)
    await tab('小号池').click()
    await shared.getByRole('button', { name: '添加共享小号', exact: true }).click()
    await shared.getByRole('heading', { name: '共享小号 7', exact: true }).waitFor()
    assert.equal(writes.at(-1).body.primary, false)
    passed.push('confirm-cancel-error-retry-and-explicit-account-creation')
    await page.goto(base + '/115/pool')
    await shared.getByRole('heading', { name: '共享小号 7', exact: true }).waitFor()
    assert.equal(new URL(page.url()).pathname, '/helper115'); assert.equal(new URL(page.url()).hash, '#pool')
    await active('小号池')
    assert(await navigation.evaluate(el => el.getBoundingClientRect().top >= 0))
    await page.goto(base + '/helper115#personal-drives')
    await active('个人网盘')
    await personal.getByText('VIP', { exact: true }).waitFor()
    await tab('小号池').click()
    rejectPool = true
    await page.reload()
    await shared.getByRole('alert').filter({ hasText: '小号池读取失败' }).waitFor()
    assert.equal(await main.count(), 0)
    assert.equal(await page.getByText(/尚未添加共享小号/).count(), 0)
    assert.equal(await page.getByRole('button', { name: '添加共享小号' }).isDisabled(), true)
    rejectAccounts = true
    await tab('主账号').click()
    await main.getByRole('alert').getByText('读取主账号失败', { exact: true }).waitFor()
    rejectAccounts = false
    await main.getByRole('button', { name: '重试', exact: true }).click()
    await main.getByRole('heading', { name: '主账号', exact: true }).waitFor()
    passed.push('direct-links-and-independent-load-errors')
    assert.deepEqual(errors, [])
    console.log(JSON.stringify({ passed, pageErrors: errors }))
  } finally { await browser.close() }
})().catch(e => { console.error(e); process.exit(1) })
