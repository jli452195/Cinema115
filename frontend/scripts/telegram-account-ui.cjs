// 只允许加载本地前端资源，所有 API 请求由测试模拟。
const assert = require('node:assert/strict'), path = require('node:path'), os = require('node:os'), fs = require('node:fs/promises')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
    const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: 'block' })
    assert.ok(['127.0.0.1', 'localhost', '[::1]'].includes(new URL(origin).hostname))
    await context.addInitScript(() => { localStorage.setItem('admin_token', 'mock'); localStorage.setItem('cinema115-theme', 'light') })
    const page = await context.newPage(), calls = [], errors = [], passed = [], held = new Map()
    page.setDefaultTimeout(8000); page.on('pageerror', error => errors.push(error.message))
    const avatar = await page.evaluate(() => {
      const canvas = document.createElement('canvas'); canvas.width = canvas.height = 160
      const brush = canvas.getContext('2d'); brush.fillStyle = '#dbeafe'; brush.fillRect(0, 0, 160, 160)
      brush.fillStyle = '#2563eb'; brush.beginPath(); brush.arc(80, 59, 28, 0, Math.PI * 2); brush.fill(); brush.fillRect(35, 104, 90, 56)
      return canvas.toDataURL('image/png')
    })
    const avatarBytes = Buffer.from(avatar.split(',')[1], 'base64')
    const bot = 'keep_resource_bot'
    let state = { apiId: 0, configured: false, botConfigured: false, hasSession: false, authorized: false, name: '', username: '', stage: 'idle', bot }
    let failRead = true, failConfig = false, failSend = false, failSign = false, failCheck = false, failDisconnect = false
    let qrSequence = 0, qrResult = 'pending', needPassword = true, restoreSession = false
    const resetAccount = () => {
      state = { apiId: 1234, configured: true, botConfigured: true, bot, authorized: false, hasSession: false, stage: 'idle', name: '', username: '' }
      qrResult = 'pending'
    }
    const authorized = () => ({ ...state, authorized: true, hasSession: true, stage: 'idle', name: '测试账号', username: 'cinema_test', avatarId: '888' })
    const passwordStage = () => ({ ...state, stage: 'password', hasSession: true, passwordHint: '官方密码提示' })
    const holdNext = key => {
      let release, started
      const item = { wait: new Promise(resolve => { release = resolve }), started: new Promise(resolve => { started = resolve }), release: () => release(), signal: () => started() }
      held.set(key, item); return item
    }
    const pause = async key => { const item = held.get(key); if (item) { held.delete(key); item.signal(); await item.wait } }
    await context.route('**/*', async route => {
      const request = route.request(), url = new URL(request.url()), endpoint = url.pathname, method = request.method()
      if (url.origin !== origin) return route.abort()
      if (!endpoint.startsWith('/api/')) return route.continue()
      const body = request.postDataJSON() || {}
      calls.push({ endpoint, method, body, qrId: url.searchParams.get('qrId') })
      if (endpoint.includes('/telegram-relay/avatars/')) {
        await route.fulfill({ status: 200, contentType: 'image/png', body: avatarBytes }).catch(() => {}); return
      }
      let data = { items: [], channels: [], accounts: [], configured: false }, status = 200, waitKey = ''
      if (endpoint === '/api/auth/me') data = { user: { id: 'admin', username: 'mock', role: 'admin' } }
      else if (endpoint.startsWith('/api/admin/telegram-user/')) {
        const action = endpoint.split('/').at(-1); waitKey = action === 'config' && method === 'GET' ? 'read' : action
        if (action === 'config' && method === 'GET') {
          if (failRead) { status = 502; data = { error: '模拟配置读取失败' } }
          else data = { ...state }
        } else if (action === 'config') {
          if (failConfig) { status = 400; data = { error: '模拟凭据保存失败' } }
          else if (state.hasSession && (body.apiId !== state.apiId || body.apiHash)) { status = 409; data = { error: '更换 API 凭据前，请先退出当前 Telegram 用户账号' } }
          else { state = { ...state, apiId: body.apiId, configured: true, bot: body.bot, botConfigured: !!body.bot }; data = { ...state } }
        } else if (action === 'qr-start' || action === 'qr-status') {
          const start = action === 'qr-start'
          const qrId = start ? 'mock-' + (++qrSequence) : url.searchParams.get('qrId')
          const result = start ? 'pending' : qrResult
          if (result === 'authorized') state = authorized()
          if (result === 'password') state = passwordStage()
          data = { qrId, status: result, account: { ...state } }
          if (result === 'pending') {
            data.url = 'tg://login?token=' + qrId + (start ? '-first' : '-rotated')
            data.expiresAt = Date.now() + 30000
          } else if (result === 'failed') data.error = '模拟扫码失败'
        } else if (action === 'qr-cancel') {
          data = { ok: true }
        } else if (action === 'send-code' || action === 'resend-code') {
          if (failSend) { status = 429; data = { error: '模拟发送失败，请稍后再试' } }
          else {
            const resend = action === 'resend-code'
            state = { ...state, stage: 'code', hasSession: true, maskedPhone: '+86 138****0000', codeLength: resend ? 6 : 5, codeDelivery: resend ? 'sms' : 'app', resendAfterSec: resend ? 30 : 3 }
            data = { ...state }
          }
        } else if (action === 'sign-in') {
          if (failSign) { status = 400; data = { error: state.stage === 'password' ? '模拟二步验证密码错误' : '模拟验证码错误' } }
          else {
            state = state.stage === 'code' && needPassword ? passwordStage() : authorized()
            data = { ...state }
          }
        } else if (action === 'check') {
          if (failCheck) { status = 502; data = { error: '模拟连接失败' } }
          else { if (restoreSession) state = authorized(); data = { ...state } }
        } else if (action === 'disconnect') {
          if (failDisconnect) { status = 502; data = { error: '模拟退出失败' } }
          else { resetAccount(); data = { ...state } }
        } else errors.push('未模拟接口 ' + endpoint)
      }
      await pause(waitKey)
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) }).catch(() => {})
    })
    const dialog = page.getByRole('dialog', { name: '登录 Telegram', exact: true })
    const exitDialog = page.getByRole('dialog', { name: '退出 Telegram 用户账号？', exact: true })
    const requests = (action, method = 'POST') => calls.filter(call => call.endpoint === '/api/admin/telegram-user/' + action && call.method === method)
    const button = (name, root = page) => root.getByRole('button', { name, exact: true })
    const click = (name, root) => button(name, root).click()
    const label = name => page.getByLabel(name, { exact: true })
    const alert = text => page.getByRole('alert').filter({ hasText: text }).waitFor()
    const toast = async (text, type = 'success') => {
      const notice = page.locator('[data-sonner-toast][data-type="' + type + '"]:not([data-removed=true])').filter({ hasText: text }).first()
      await notice.waitFor()
      return notice
    }
    const loggedIn = async () => {
      await dialog.waitFor({ state: 'detached' })
      await page.getByText('已连接', { exact: true }).waitFor()
      const notice = await toast('Telegram 验证已通过')
      assert.match(await notice.textContent(), /已登录账号：测试账号（@cinema_test）/)
    }
    const open = async () => { await click(/^(登录账号|继续登录)$/); await dialog.waitFor() }
    const close = async () => { await click('关闭 Telegram 登录'); await dialog.waitFor({ state: 'detached' }) }
    const logout = async () => {
      await click('退出账号')
      await click('确认退出', exitDialog)
      await exitDialog.waitFor({ state: 'detached' })
      await toast('已退出当前 Telegram 用户会话', 'info')
    }
    const qr = dialog.getByAltText('Telegram 登录二维码')
    const phone = label('手机号'), password = label('二步验证密码')
    const digits = dialog.locator('.otp input')
    const paste = async (locator, text) => {
      await locator.focus()
      await locator.evaluate((el, text) => {
        const clipboardData = new DataTransfer()
        clipboardData.setData('text/plain', text)
        const event = new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true })
        if (el.dispatchEvent(event)) {
          el.select()
          document.execCommand('insertText', false, text)
        }
      }, text)
    }
    const artifact = path.resolve(__dirname, '../test-results')
    await fs.mkdir(artifact, { recursive: true })
    const capture = async name => {
      await page.screenshot({ path: path.join(artifact, 'telegram-account-' + name + '.png'), fullPage: true })
    }
    await page.goto(origin + '/telegram/user')
    await alert('模拟配置读取失败')
    failRead = false
    await click('重新读取')
    await page.getByRole('heading', { name: '配置 API 凭据' }).waitFor()
    assert.equal(await page.getByRole('textbox', { name: /Bot/ }).count(), 0)
    assert.equal(await button('登录账号').count(), 0)
    const guide = page.getByRole('list', { name: '申请 API 凭据的三个步骤' })
    assert.equal(await guide.count(), 0)
    await click('如何获取 API 凭据？')
    assert.equal(await guide.getByRole('listitem').count(), 3)
    assert.equal(await guide.getByRole('link').getAttribute('href'), 'https://my.telegram.org/apps')
    await capture('guide')
    await click('如何获取 API 凭据？')
    assert.equal(await guide.count(), 0)
    await label('API ID').fill(' 1234 ')
    await label('API Hash').fill(' a ')
    assert.ok(await button('保存 API').isDisabled())
    await label('API Hash').fill(' ' + 'a'.repeat(32) + ' ')
    failConfig = true
    await click('保存 API')
    await alert('模拟凭据保存失败')
    assert.equal((await label('API Hash').inputValue()).trim(), 'a'.repeat(32))
    failConfig = false
    const saving = holdNext('config')
    await click('保存 API')
    await saving.started
    assert.ok(await label('API ID').isDisabled())
    saving.release()
    await toast('Telegram API 凭据已保存')
    assert.equal(await label('API ID').count(), 0)
    assert.deepEqual(requests('config').at(-1).body, { apiId: 1234, apiHash: 'a'.repeat(32), bot })
    await click('修改')
    assert.equal(await label('API Hash').inputValue(), '')
    await click('保存 API')
    await button('修改').waitFor()
    assert.equal(requests('config').at(-1).body.apiHash, '')
    assert.equal(requests('qr-start').length, 0)
    passed.push('首次读取重试、三步指引、凭据校验与去空格、保留 Bot、保存吐司及折叠')

    await open()
    await qr.waitFor()
    const initial = await qr.getAttribute('src')
    assert.match(initial, /^data:image\/svg\+xml/)
    assert.deepEqual(requests('qr-start').at(-1).body, {})
    const countdown = dialog.locator('.qr-time')
    const before = await countdown.innerText()
    await page.waitForFunction(before => document.querySelector('.qr-time').innerText !== before, before)
    await page.waitForFunction(initial => document.querySelector('.qr-frame img').src !== initial, initial)
    assert.equal(requests('qr-status', 'GET').at(-1).qrId, 'mock-1')
    await click('手机号登录')
    await phone.waitFor()
    assert.deepEqual(requests('qr-cancel').at(-1).body, { qrId: 'mock-1' })
    const dial = dialog.getByLabel('国家或地区区号', { exact: true })
    await click('+44 英国')
    assert.equal(await dial.inputValue(), '44')
    await dialog.locator('.phone-region').filter({ hasText: '英国' }).waitFor()
    await dial.focus()
    assert.equal(await dialog.getByRole('alert').count(), 0)
    await dial.fill('01')
    await dial.blur()
    await alert('不能以 0 开头')
    await paste(phone, '+49 (123) 456-7890')
    assert.equal(await dial.inputValue(), '49')
    assert.equal(await phone.inputValue(), '1234567890')
    await dialog.locator('.phone-region').filter({ hasText: '德国' }).waitFor()
    await paste(phone, '+86 138 0000 0000')
    assert.equal(await dial.inputValue(), '86')
    assert.equal(await phone.inputValue(), '13800000000')
    await dialog.locator('.phone-region').filter({ hasText: '中国' }).waitFor()
    await dialog.getByText('将发送至 +8613800000000').waitFor()
    for (const [invalid, reason] of [['1380000000', '11 位'], ['11234567890', '13 至 19'], ['138a0000000', '手机号仅支持数字与区号']]) {
      await phone.fill(invalid)
      await phone.blur()
      await alert(reason)
      assert.ok(await button('发送验证码').isDisabled())
    }
    await phone.fill('138-0000-0000')
    failSend = true
    await click('发送验证码')
    await alert('模拟发送失败')
    failSend = false
    await click('发送验证码')
    await digits.first().waitFor()
    assert.deepEqual(requests('send-code').at(-1).body, { phone: '+8613800000000' })
    await dialog.getByText('Telegram 应用内消息').waitFor()
    await dialog.getByText(/138\*\*\*\*0000/).waitFor()
    assert.ok(await button(/秒后可重新发送/).isDisabled())
    passed.push('二维码本地绘制、倒计时、轮询换码、切换时取消、区号选择及号码粘贴与校验')

    assert.equal(await digits.count(), 5)
    assert.equal(await digits.first().getAttribute('autocomplete'), 'one-time-code')
    const focused = index => digits.nth(index).evaluate(el => el === document.activeElement)
    await digits.first().press('1')
    assert.ok(await focused(1))
    await page.keyboard.press('2')
    assert.ok(await focused(2))
    await page.keyboard.press('Backspace')
    assert.ok(await focused(1))
    assert.equal(await digits.nth(1).inputValue(), '')
    await page.keyboard.press('ArrowLeft')
    assert.ok(await focused(0))
    await page.keyboard.press('ArrowRight')
    assert.ok(await focused(1))
    failSign = true
    const signing = holdNext('sign-in')
    await paste(digits.nth(1), 'Login code: 12345')
    await signing.started
    assert.deepEqual(requests('sign-in').at(-1).body, { code: '12345', password: '' })
    assert.equal(requests('sign-in').length, 1)
    assert.ok(await digits.first().isDisabled())
    assert.ok(await button('正在验证').isDisabled())
    signing.release()
    await alert('模拟验证码错误')
    assert.ok(await digits.evaluateAll(fields => fields.every(el => el.value === '' && el.getAttribute('aria-invalid') === 'true')))
    assert.ok(await focused(0))
    assert.equal(requests('resend-code').length, 0)
    await click('重新发送验证码')
    await dialog.getByText('手机短信').waitFor()
    await toast('已重新发送登录验证码', 'info')
    assert.deepEqual(requests('resend-code').at(-1).body, {})
    assert.equal(await digits.count(), 6)
    assert.equal(await dialog.locator('.otp-divider').count(), 1)
    assert.ok(await button(/秒后可重新发送/).isDisabled())
    failSign = false
    await paste(digits.last(), 'Login code: 123456')
    await password.waitFor()
    assert.deepEqual(requests('sign-in').at(-1).body, { code: '123456', password: '' })
    await dialog.getByText('密码提示：官方密码提示').waitFor()
    await password.fill('mock')
    await click('显示密码')
    assert.equal(await password.getAttribute('type'), 'text')
    await click('隐藏密码')
    assert.equal(await password.getAttribute('type'), 'password')
    failSign = true
    await click('完成登录')
    await alert('模拟二步验证密码错误')
    assert.equal(await password.inputValue(), '')
    await password.fill('clear-on-close')
    await close()
    await open()
    assert.equal(await password.inputValue(), '')
    failSign = false
    await password.fill('mock-password')
    await click('完成登录')
    await loggedIn()
    assert.deepEqual(requests('sign-in').at(-1).body, { code: '', password: 'mock-password' })
    await page.locator('.tg-avatar img').evaluate(image => image.decode())
    passed.push('分格输入、退格与方向键、粘贴自动提交、防重复、错码清空聚焦、重发换渠道、二步验证提示与密码显隐')

    await click('修改')
    await label('API ID').fill('1235')
    await click('保存 API')
    await alert('更换 API 凭据前')
    assert.equal(requests('disconnect').length, 0)
    await click('收起', page.locator('.tg-api-card'))
    failCheck = true
    await click('检查连接')
    await alert('模拟连接失败')
    failCheck = false
    await click('检查连接')
    await toast('Telegram 连接正常，可正常使用频道搜索与转发')
    await click('退出账号')
    await click('保留登录', exitDialog)
    assert.equal(requests('disconnect').length, 0)
    await click('退出账号')
    failDisconnect = true
    await click('确认退出', exitDialog)
    await alert('模拟退出失败')
    failDisconnect = false
    await click('确认退出', exitDialog)
    await toast('已退出当前 Telegram 用户会话', 'info')
    assert.equal(state.bot, bot)
    assert.ok(state.configured)

    state.hasSession = true
    await page.reload()
    restoreSession = true
    const sends = requests('send-code').length
    await click('恢复会话')
    await toast('Telegram 连接正常，可正常使用频道搜索与转发')
    assert.equal(requests('send-code').length, sends)
    restoreSession = false
    await logout()
    passed.push('更换凭据保护、检查与恢复会话、退出确认和失败重试')

    qrResult = 'failed'
    await open()
    await alert('模拟扫码失败')
    qrResult = 'cancelled'
    await click('重新生成二维码')
    await alert('扫码登录已取消')
    qrResult = 'authorized'
    const beforeQrSign = requests('sign-in').length
    await click('重新生成二维码')
    await qr.waitFor()
    await loggedIn()
    assert.equal(requests('sign-in').length, beforeQrSign)
    await logout()

    qrResult = 'password'
    await open()
    await password.waitFor()
    await dialog.getByText('密码提示：官方密码提示').waitFor()
    await password.fill('qr-password')
    await click('完成登录')
    await loggedIn()
    await logout()
    passed.push('扫码失败与取消可重试、免二步验证直接连接、扫码触发二步验证并完成登录')

    const delayedQr = holdNext('qr-start')
    await open()
    await delayedQr.started
    const oldQr = 'mock-' + qrSequence
    await close()
    await open()
    await qr.waitFor()
    const activeImage = await qr.getAttribute('src')
    const cancelled = page.waitForRequest(req => req.url().endsWith('/qr-cancel') && req.postDataJSON().qrId === oldQr)
    delayedQr.release()
    await cancelled
    assert.equal(await qr.getAttribute('src'), activeImage)
    const activeId = 'mock-' + qrSequence
    await close()
    assert.equal(requests('qr-cancel').at(-1).body.qrId, activeId)

    state = { ...state, hasSession: true, stage: 'code', codeDelivery: 'email', codeLength: 8 }
    await page.reload()
    await open()
    await dialog.getByText('邮箱验证码').waitFor()
    assert.equal(await digits.count(), 8)
    // 模拟切后台导致标签页重载：进行中的验证码阶段应自动恢复打开弹窗。
    await page.reload()
    await dialog.waitFor()
    await dialog.getByText('邮箱验证码').waitFor()
    await click('重新发送验证码')
    await dialog.getByText('手机短信').waitFor()
    await click('修改手机号')
    assert.equal(await phone.inputValue(), '')
    await phone.fill('13800000000')
    const delayedSend = holdNext('send-code')
    await click('发送验证码')
    await delayedSend.started
    state = passwordStage()
    await close()
    // 主动关闭后不应在刷新时自动重开弹窗。
    await page.reload()
    await button('继续登录').waitFor()
    assert.equal(await dialog.count(), 0)
    await open()
    await password.waitFor()
    delayedSend.release()
    await password.fill('keep-this-input')
    assert.equal(await digits.count(), 0)
    assert.equal(await password.inputValue(), 'keep-this-input')
    const delayedSign = holdNext('sign-in')
    await click('完成登录')
    await delayedSign.started
    await close()
    await page.getByText('已连接', { exact: true }).waitFor()
    delayedSign.release()
    assert.equal(await dialog.count(), 0)
    await logout()
    passed.push('过期二维码响应仅取消原编号，切后台重载自动续接验证码，主动关闭不重开，关闭后忽略旧响应')

    const dimensions = {}
    const noOverflow = async () => {
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
      assert.ok(await page.locator('.tg-account-page, dialog[open], .floating-dialog-body, .tg-login-stage, .otp').evaluateAll(elements => elements.every(element => {
        const rect = element.getBoundingClientRect()
        return rect.left >= -1 && rect.right <= innerWidth + 1 && element.scrollWidth <= element.clientWidth + 1
      })))
    }
    const themeMode = theme => page.evaluate(mode => document.documentElement.classList.toggle('dark', mode === 'dark'), theme)
    for (const [width, theme] of [[1440, 'light'], [375, 'light'], [375, 'dark']]) {
      await page.setViewportSize({ width, height: 900 })
      state = authorized()
      await page.reload()
      await page.getByText('已连接', { exact: true }).waitFor()
      await themeMode(theme)
      await noOverflow()
      const suffix = width + '-' + theme
      await capture(suffix)
      resetAccount()
      await page.reload()
      await button('登录账号').waitFor()
      await themeMode(theme)
      await open()
      const stages = width < 640 ? ['phone', 'qr', 'code', 'password'] : ['qr', 'phone', 'code', 'password']
      if (width < 640) {
        // 移动端使用居中稳态弹窗，非底部抽屉，点击遮罩不误关。
        assert.equal(await dialog.evaluate(el => el.classList.contains('bottom-sheet-dialog-mobile')), false)
        await phone.waitFor()
        await page.mouse.click(8, 8)
        await page.waitForTimeout(120)
        assert.equal(await dialog.count(), 1)
      } else {
        await qr.waitFor()
      }
      for (const stage of stages) {
        if (width < 640 && stage === 'code') {
          await click('手机号登录')
          await phone.fill('13800000000')
          await click('发送验证码')
        }
        await dialog.locator('[data-stage="' + stage + '"]').waitFor()
        await dialog.evaluate(el => Promise.all(el.getAnimations().map(anim => anim.finished)))
        await noOverflow()
        const box = await dialog.boundingBox()
        assert.ok(box.y >= -1 && box.y + box.height <= 901)
        if (width === 1440) dimensions[stage] = { width: box.width, height: box.height }
        await capture(stage + '-' + suffix)
        if (stage === 'qr') {
          assert.equal(await qr.evaluate(el => getComputedStyle(el).backgroundColor), 'rgb(255, 255, 255)')
          if (width >= 640) await click('手机号登录')
        } else if (stage === 'phone') {
          if (width < 640) {
            await click('扫码登录')
            await qr.waitFor()
          } else {
            await phone.fill('13800000000')
            await click('发送验证码')
          }
        } else if (stage === 'code') await paste(digits.first(), '12345')
      }
      await close()
    }
    const heights = Object.values(dimensions).map(box => box.height)
    assert.ok(Object.values(dimensions).every(box => box.width === 440), JSON.stringify(dimensions))
    assert.ok(Math.max(...heights) - Math.min(...heights) <= 16, JSON.stringify(dimensions))
    passed.push('桌面四个视图等宽且高度差不超过 16px，1440px 浅色、375px 浅色及深色均无横向溢出')
    assert.deepEqual(errors, [])
    assert.ok(requests('config').every(call => call.body.bot === bot))
    assert.ok(requests('disconnect').every(call => Object.keys(call.body).length === 0))
    console.log(JSON.stringify({ passed, dimensions, artifact, mockedTelegramRequests: calls.filter(call => call.endpoint.includes('/telegram-user/')).length }, null, 2))
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
