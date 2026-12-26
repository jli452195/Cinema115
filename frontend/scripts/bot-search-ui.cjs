// 所有数据来自本地模拟接口，不向 Telegram 或网盘发送请求。
const assert = require('node:assert/strict')
const path = require('node:path'), os = require('node:os')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
const origin = process.env.CINEMA_URL || 'http://127.0.0.1:5173'
const button = (root, name) => root.getByRole('button', { name, exact: true })
const url = id => 'https://115cdn.com/s/' + id + '?password=abcd'
const link = (id, label = '链接') => ({ id, label, url: url(id) })
const version = (id, quality, spec, size, links, tmdbId = '42') => ({
  id, groupTitle: '名侦探柯南 (1996)', title: '名侦探柯南 (1996) ' + quality + ' ' + spec, tmdbId, quality, spec, size, links,
})
const episodes = Array.from({ length: 12 }, (_, i) => link('tv' + i, 'E' + String(i + 1).padStart(2, '0')))
const versions = [
  version('single', '2160P', 'WEB-DL HDR10 HEVC', '42 GB', [link('one')]),
  version('multi', '1080P', 'BluRay H.264', '12 GB', [link('two'), link('three')]),
  version('episodes', '4K', 'S01E01-E12 WEB-DL Dolby Vision', '72 GB', episodes),
  version('ed', '1080P', 'WEB-DL', '2 GB', []),
]
const target = { id: 'tv', name: '电视剧', accountId: 'main', targetCID: '123', targetPath: '/电视剧', ready: true }
const files = Array.from({ length: 32 }, (_, i) => {
  const hash = (i + 1).toString(16).padStart(32, '0'), name = 'Conan.S01E' + String(i + 1).padStart(2, '0') + '.1080p.mkv'
  return { id: hash, url: 'ed2k://|file|' + name + '|2147483648|' + hash + '|/', name, hash, sizeBytes: '2147483648', metadata: { resolution: '1080p' } }
})
const ed2kActions = files.map((file, i) => ({ id: 'item' + i, label: 'S1E1221', kind: 'ed2k_item' }))
const ed2kExport = { id: 'export', label: '导出全部 ED2K', count: files.length, kind: 'ed2k_export' }
const base = { versions, items: [], links: [], empty: false, text: '资源列表', remaining: 20, cached: true }
const mixed = { ...base, ed2kActions, ed2kExport, items: [{ id: 'page', title: '下一页', kind: 'page' }] }
const nextPage = {
  ...base, page: 2, allLoaded: true, ed2kExport: { ...ed2kExport, id: 'second', count: 2 },
  ed2kActions: ed2kActions.slice(0, 2).map((item, i) => ({ ...item, id: 'second-' + i, label: '新页资源' + i })),
}

async function layout(page, label) {
  const result = await page.evaluate(async () => {
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    const header = document.querySelector('.bot-header')
    const frame = document.querySelector('.bot-dialog').getBoundingClientRect()
    if (frame.left < 0 || frame.right > document.documentElement.clientWidth + 1) throw new Error('弹窗超出可视宽度')
    const elements = [document.documentElement, ...document.querySelectorAll('.bot-dialog,.bot-layout,.bot-body,.bot-header,.bot-resource,.bot-actions,.bot-choices,.bot-items,.bot-tabs,.ed-workspace,.ed-file,.bot-batch,.tg-batch-actions')]
    return { height: header.getBoundingClientRect().height, overflow: elements.filter(el => el.scrollWidth > el.clientWidth + 1).map(el => [el.className, el.scrollWidth, el.clientWidth]) }
  })
  assert.deepEqual(result.overflow, [], label + ' 发生横向溢出 ' + JSON.stringify(result.overflow))
  assert.ok(result.height <= 72, label + ' 顶栏过高')
}

async function check(browser, width, dark) {
  const page = await browser.newPage({ viewport: { width, height: width === 375 ? 812 : 900 }, serviceWorkers: 'block', permissions: ['clipboard-read', 'clipboard-write'] })
  page.setDefaultTimeout(10000)
  const errors = [], transfers = [], runs = [], resolves = [], imports = [], plans = []
  const label = width + 'px ' + (dark ? '深色' : '浅色')
  page.on('pageerror', e => errors.push(e.message))
  page.on('console', msg => { if (msg.type() === 'error' || msg.text().includes('[Vue warn]')) errors.push(msg.text()) })
  let result = mixed
  // 固定测试页面，避免开发服务的热更新重载模拟场景。
  await page.routeWebSocket('**/?token=*', socket => socket.send(JSON.stringify({ type: 'connected' })))
  await page.route('**/api/**', async route => {
    const req = route.request(), endpoint = new URL(req.url()).pathname.replace('/api/admin/', '')
    const input = req.postDataJSON()
    let json
    if (endpoint === 'telegram-user/config') json = { botConfigured: true, hasSession: true, bot: 'ayclub_bot' }
    else if (endpoint === 'telegram-user/search-stream') return route.fulfill({ contentType: 'text/event-stream', body: 'event: result\ndata: ' + JSON.stringify({ complete: true, result }) + '\n\n' })
    else if (endpoint === 'telegram-user/select' && input.id === 'page') json = nextPage
    else if (endpoint === 'telegram-user/resolve') {
      resolves.push(input)
      const partial = input.id === 'partial'
      const selected = partial || input.kind === 'ed2k_item' ? [files[0]] : input.id === 'second' ? files.slice(0, 2) : files
      json = { ...input, files: selected, ed2kFiles: input.id === 'second' ? files : selected, partial, cached: false,
        message: '已获取 ED2K 资源', warning: partial ? '2 条 ED2K 仅解析出 1 条' : '' }
    } else if (endpoint === 'p115/share-transfer/targets' || endpoint === 'p115/cloud-download/profiles') json = { accountId: 'main', profiles: [target] }
    else if (endpoint === 'p115/share-transfer') {
      transfers.push(input.url)
      json = { receipt: { targetPath: target.targetPath, itemCount: 1, acceptedItems: 1 } }
    } else if (endpoint === 'p115/share/automation-config') json = { settings: { accountId: 'main', generation: { outputDir: '/strm', baseUrl: 'http://mock' } } }
    else if (endpoint.startsWith('p115/share/generation-runs')) {
      if (input) runs.push(input.inputs.map(item => item.url))
      json = { id: input?.id || endpoint.split('/').pop(), status: 'success', items: [{ taskId: 'task', status: 'success', result: { count: 1, directory: '/strm' } }] }
    } else if (endpoint === 'p115/ed2k-strm') json = { settings: { baseUrl: 'http://mock' }, settingsSaved: true, accountReady: true, primaryAccountId: 'main', targets: [{ id: 'tv', name: '电视剧', outputDir: '/strm' }], tasks: [], resources: [] }
    else if (endpoint === 'p115/ed2k-strm/imports') { imports.push(input.links); json = { resources: [], tasks: [] } }
    else if (endpoint.endsWith('/episode-fill/jobs')) json = { jobs: [] }
    else if (endpoint.endsWith('/episode-fill/plan')) {
      plans.push(input)
      json = { plan: { episodes: [], skipped: [], uncovered: [], summary: { missingTotal: 0 }, readiness: { ready: true, issues: [] }, searchIncomplete: input.searchIncomplete } }
    } else { errors.push('未模拟接口 ' + endpoint); json = {} }
    await route.fulfill({ json })
  })

  // 从开发服务读取实际 Vue 依赖地址，保证路由、弹窗和 Toast 使用同一运行时。
  const compiled = await (await page.request.get(origin + '/src/components/ShareTransferDirectory.vue')).text()
  const vue = compiled.match(/from "([^"]*\/vue\.js\?[^"]+)"/)[1]
  const router = compiled.match(/from "([^"]*\/vue-router\.js\?[^"]+)"/)[1]
  const html = [
    '<!doctype html><html class="' + (dark ? 'dark' : '') + '"><head><meta charset="utf-8"><link rel="icon" href="data:,"></head><body><div id="app"></div><script type="module">',
    'import { createApp, h } from "' + vue + '"; import { createRouter, createMemoryHistory } from "' + router + '";',
    'import BotSearchDialog from "/src/components/BotSearchDialog.vue"; import GlobalToast from "/src/components/GlobalToast.vue";',
    'import "/src/style.css"; import "/src/styles/floatingSurface.css"; import "/src/styles/mediaSearchDialog.css";',
    'const router = createRouter({ history: createMemoryHistory(), routes: [{path:"/:pathMatch(.*)*", component:{render:()=>null}}] });',
    'createApp({render:()=>[h(BotSearchDialog,{token:"mock",kind:"tv",tmdbId:"42",title:"名侦探柯南",missingEpisodes:new Map([[1,new Set([1])]])}),h(GlobalToast)]}).use(router).mount("#app");',
    '</script></body></html>',
  ].join('\n')
  await page.route('**/bot-search-fixture', route => route.fulfill({ contentType: 'text/html', body: html }))
  await page.goto(origin + '/bot-search-fixture')
  const dialog = page.locator('.bot-dialog')
  const card = id => dialog.locator('[data-resource-id="' + id + '"]')
  const tabs = dialog.locator('.bot-tabs')
  async function checkPreview(incomplete, count) {
    const before = plans.length
    await button(dialog, '一键补缺集').click()
    await dialog.getByText('当前剧集已无待补的已播正季缺集。').waitFor()
    assert.equal(plans.length, before + 1)
    assert.equal(plans.at(-1).searchIncomplete, incomplete)
    assert.equal(plans.at(-1).candidates.length, count)
    await button(dialog, '返回全部文件').click()
  }
  await card('single').waitFor()
  assert.ok((await dialog.locator('#bot-work-title').innerText()).includes('名侦探柯南'))
  assert.equal(await dialog.locator('.bot-resource').count(), 3)
  assert.equal(await card('single').getByRole('link').getAttribute('href'), url('one'))
  assert.equal(await card('episodes').locator('nav button').count(), 12)
  await layout(page, label)
  await button(card('multi'), '链接 2').click()
  await button(card('multi'), '115 转存').click()
  await button(card('multi'), '已转存').waitFor()
  assert.deepEqual(transfers, [url('three')])
  await button(card('episodes'), 'E12').click()
  await button(card('episodes'), '复制 115 分享链接').click()
  await page.waitForFunction(async value => await navigator.clipboard.readText() === value, url('tv11'))
  await button(card('episodes'), '分享 STRM').click()
  await button(card('episodes'), '已生成').waitFor()
  assert.deepEqual(runs, [[url('tv11')]])
  await button(card('multi'), '全部 2 个链接生成 STRM').click()
  await button(card('multi'), '全部已生成').waitFor()
  assert.deepEqual(runs[1], [url('two'), url('three')])
  await button(tabs, 'ED2K').click()
  assert.equal(await dialog.locator('.bot-items button:visible').count(), 0)
  assert.deepEqual(resolves, [])
  await button(dialog, '导出全部 ED2K（32 项）').click()
  await dialog.locator('.ed-file').last().waitFor()
  assert.equal(await dialog.locator('.ed-file').count(), 32)
  assert.deepEqual(resolves, [{ id: 'export', kind: 'ed2k_export' }])
  await checkPreview(true, 32)
  await dialog.getByRole('checkbox', { name: '选择 S01E01' }).check()
  await dialog.locator('.tg-batch-footer').waitFor()
  await layout(page, label + ' ED2K')
  await button(dialog, '下一页').click()
  await dialog.getByText('翻页后旧页按钮已失效，可刷新或使用已获取文件').waitFor()
  const exportTwo = button(dialog, '导出全部 ED2K（2 项）')
  assert.ok(await exportTwo.isEnabled())
  await dialog.locator('.bot-export summary').click()
  const choices = dialog.locator('.bot-items button')
  assert.ok(await choices.first().isDisabled())
  assert.ok(await choices.last().isEnabled())
  assert.equal(await dialog.locator('.bot-items button:enabled').count(), 2)
  assert.equal(await dialog.locator('.ed-file').count(), 32)
  await button(dialog, '为所选文件生成 ED2K STRM').click()
  await dialog.getByText('已接收', { exact: true }).first().waitFor()
  assert.deepEqual(imports, [[files[0].url]])
  await checkPreview(true, 32)
  await exportTwo.click()
  await button(dialog, '已导出全部 ED2K（2 项）').waitFor()
  assert.deepEqual(resolves.at(-1), { id: 'second', kind: 'ed2k_export' })
  assert.ok(await choices.last().isEnabled(), '整页导出不应把单项按钮标成已取')
  await checkPreview(false, 32)
  result = base
  await button(dialog, '刷新搜索').click()
  await tabs.waitFor({ state: 'detached' })
  await card('episodes').waitFor()
  await layout(page, label + ' 仅 115')
  result = { ...base, versions: [versions[3]], ed2kActions: ed2kActions.slice(0, 2), ed2kExport: { ...ed2kExport, id: 'partial', count: 2 } }
  await button(dialog, '刷新搜索').click()
  await exportTwo.click()
  await page.locator('[data-sonner-toast][data-type="warning"]').filter({ hasText: '2 条 ED2K 仅解析出 1 条' }).waitFor()
  await dialog.locator('.ed-file').waitFor()
  await dialog.locator('.bot-export summary').click()
  await dialog.locator('.bot-items button:enabled').first().waitFor()
  assert.ok(await exportTwo.isEnabled())
  assert.equal(await dialog.locator('.bot-items button:enabled').count(), 2)
  await checkPreview(true, 1)
  await choices.first().click()
  await dialog.locator('.bot-items button:disabled').first().waitFor()
  assert.ok(await choices.last().isEnabled())
  assert.deepEqual(resolves.at(-1), { id: 'item0', kind: 'ed2k_item' })
  assert.equal(await button(tabs, 'ED2K').getAttribute('aria-pressed'), 'true')
  await layout(page, label + ' 仅 ED2K')
  await checkPreview(true, 1)
  assert.deepEqual(errors, [])
  await page.close()
  console.log(label + ' 通过，零横向溢出、零控制台错误')
}

;(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
  try {
    for (const width of [1440, 375]) for (const dark of [false, true]) await check(browser, width, dark)
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
