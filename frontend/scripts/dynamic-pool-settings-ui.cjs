const { inputValue } = require('./select-menu-helpers.cjs')
const path = require('node:path'), os = require('node:os'), assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || path.join(os.homedir(), '.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright'))
;(async () => {
 const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe', headless: true })
 try {
  const context = await browser.newContext({ viewport: { width: 1280, height: 1000 }, serviceWorkers: 'block' })
  await context.addInitScript(() => localStorage.setItem('admin_token', 'mock'))
  const page = await context.newPage(), errors = [], writes = [], modeWrites = [], checkWrites = []
  page.setDefaultTimeout(10000)
  page.on('pageerror', e => errors.push(e.message))
  const pool = [{id:'pool',name:'小号 A',uid:'501',primary:false,configured:true,revision:1,playbackParentCid:'123',pool:{state:'ready',mode:'enabled',sessions:3,retryAt:0,checkedAt:Date.now()}}, {id:'duplicate',name:'同 UID 配置',uid:'501',primary:false,configured:true,revision:1,playbackParentCid:'456',pool:{state:'ready',mode:'enabled',sessions:3,retryAt:0,checkedAt:Date.now()}}]
  let settings={maxSessions:3,maxAttempts:3,budgetSeconds:90,leaseMinutes:5,cooldownSeconds:30,uidIntervalMs:250,globalIntervalMs:50,notificationBotId:'bot'}
  let reads=0, failRead=false, failSave=false, failMode=false, checkState='invalid_directory'
  await page.route('**/api/**', async route => {
   const req=route.request(), p=new URL(req.url()).pathname; let data={},status=200
   if (p==='/api/auth/me') data={user:{id:'admin',username:'admin',role:'admin'}}
   else if(p==='/api/admin/p115/accounts') data={accounts:[{id:'main',name:'主账号',primary:true,configured:true,revision:1},...pool]}
   else if(p==='/api/admin/member-playback/accounts') data={accounts:pool}
   else if(p==='/api/admin/member-playback/pool') {
    if(req.method()==='POST'){writes.push(req.postDataJSON());if(failSave){status=422;data={error:'保存失败，设置未修改'}}else {Object.assign(settings,req.postDataJSON());data={settings}}}
    else {reads++;if(failRead){status=502;data={error:'模拟刷新失败'}}else data={settings,accounts:pool}}
   }
   else if(p==='/api/admin/member-playback/pool/pool'){modeWrites.push(req.postDataJSON());if(failMode){status=500;data={error:'模式保存失败'}}else {pool[0].pool.mode=req.postDataJSON().mode;data={accounts:pool}}}
   else if(p==='/api/admin/member-playback/pool/pool/check'){checkWrites.push(p);pool[0].pool.state=checkState;data={accounts:pool}}
   await route.fulfill({status,contentType:'application/json',body:JSON.stringify(data)})
  })
  await page.goto((process.env.CINEMA_URL || 'http://127.0.0.1:5173')+'/helper115#pool')
  await page.getByText('播放名额已满').waitFor()
  const card=page.getByRole('article',{name:'小号 A',exact:true})
  async function action(name) {
   await card.getByRole('button',{name:'更多操作'}).click()
   await page.getByRole('group',{name:'账号操作'}).getByRole('button',{name,exact:true}).click()
  }
  assert.equal(await page.getByTitle('同一 UID 的 2 份配置共用播放名额',{exact:true}).count(),2)
  assert.equal(await page.getByRole('searchbox').count(),0)
  assert.equal(await page.getByText(/运行详情|取链成功率|暂无样本/).count(),0)
  const advanced = page.getByRole('button',{name:'高级设置'})
  await page.getByRole('button',{name:'调度设置',exact:true}).click()
  await page.getByLabel('每个账号最大播放名额',{exact:true}).fill('2')
  const before=reads
  settings.ed2kRelayMode='pool_only'
  await page.waitForTimeout(10500)
  assert.equal(await inputValue(page.getByRole('combobox',{name:'ED2K 离线中转策略'})),'pool_only')
  assert.ok(reads>before,'pool was not refreshed')
  assert.equal(await inputValue(page.getByLabel('每个账号最大播放名额',{exact:true})),'2','polling overwrote unsaved settings')
  assert.equal(await advanced.getAttribute('aria-expanded'),'false')
  await advanced.click()
  await page.getByLabel('全局请求间隔（毫秒）',{exact:true}).fill('500')
  await advanced.click()
  await page.getByRole('button',{name:'保存',exact:true}).click()
  await page.getByText('全局请求间隔不能大于单账号请求间隔',{exact:true}).waitFor()
  assert.equal(writes.length,0)
  await page.getByLabel('全局请求间隔（毫秒）',{exact:true}).fill('50')
  const scheduling=page.getByRole('dialog',{name:'调度设置',exact:true})
  assert.equal(await scheduling.getByText(/Bot/).count(),0)
  failSave=true
  await page.getByRole('button',{name:'保存',exact:true}).click()
  await page.getByRole('alert').getByText('保存失败，设置未修改',{exact:true}).waitFor()
  assert.equal(await inputValue(page.getByLabel('每个账号最大播放名额',{exact:true})),'2')
  failSave=false
  await page.getByRole('button',{name:'保存',exact:true}).click()
  await page.getByText('池设置已保存',{exact:true}).waitFor()
  assert.equal(writes.at(-1).maxSessions,2)
  assert(writes.every(body=>!Object.hasOwn(body,'ed2kRelayMode')),'仅修改名额时不能写回策略')
  assert.equal(settings.ed2kRelayMode,'pool_only')
  assert.equal(writes.at(-1).notificationBotId,'bot','调度设置保存须保留原通知分配')
  await card.getByText('超过当前上限，已有会话保留',{exact:true}).waitFor()
  await page.getByRole('button',{name:'调度设置',exact:true}).click()
  assert(await page.getByRole('button',{name:'保存',exact:true}).isDisabled())
  await advanced.click()
  await page.getByLabel('获取链接超时时间（秒）',{exact:true}).fill('60')
  await page.getByRole('button',{name:'关闭调度设置',exact:true}).click()
  await page.getByRole('dialog',{name:'放弃未保存的修改？',exact:true}).waitFor()
  await page.getByRole('button',{name:'继续编辑',exact:true}).click()
  assert.equal(await inputValue(page.getByLabel('获取链接超时时间（秒）',{exact:true})),'60')
  await page.getByRole('button',{name:'关闭调度设置',exact:true}).click()
  await page.getByRole('button',{name:'放弃修改',exact:true}).click()
  await page.getByRole('dialog').waitFor({state:'detached'})
  assert.equal(await page.evaluate(()=>document.body.style.overflow),'')
  await action('暂停新分配')
  await card.getByText('已暂停新分配，已有播放不受影响。',{exact:true}).waitFor()
  const count=modeWrites.length
  await action('禁用账号')
  await page.getByRole('dialog').getByText('禁用后拒绝使用此配置的后续取链。已签发的直链无法立即撤回。',{exact:true}).waitFor()
  assert.equal(modeWrites.length,count)
  await page.getByRole('button',{name:'取消',exact:true}).click()
  await card.getByText('已暂停新分配',{exact:true}).waitFor()
  failMode=true
  await action('禁用账号')
  await page.getByRole('button',{name:'确认禁用',exact:true}).click()
  await card.getByRole('alert').getByText('模式保存失败',{exact:true}).waitFor()
  await card.getByText('已暂停新分配',{exact:true}).waitFor()
  failMode=false
  await action('恢复分配')
  await card.getByRole('status').getByText('已恢复分配。',{exact:true}).waitFor()
  await action('检测账号')
  await card.getByText('检查结果：目录失效',{exact:true}).waitFor()
  assert(await card.getByRole('button',{name:'修改目录'}).isEnabled())
  assert.equal(checkWrites.length,1)
  // Unknown health does not imply failure or unusability.
  pool.forEach(a=>a.pool.state='unknown')
  await page.getByRole('button',{name:'刷新状态',exact:true}).click()
  await page.getByText('等待账号检查').waitFor()
  await card.getByText('待检查',{exact:true}).waitFor()
  assert.equal(await card.getByRole('alert').count(),0)
  failRead=true
  await page.getByRole('button',{name:'刷新状态',exact:true}).click()
  await page.getByRole('alert').getByText(/状态刷新失败，显示上次成功更新的数据/).waitFor()
  assert.equal(await page.getByRole('region',{name:'共享小号池',exact:true}).locator('article').count(),2)
  failRead=false
  await page.getByRole('button',{name:'重试',exact:true}).click()
  await page.getByRole('alert').filter({hasText:'状态刷新失败'}).waitFor({state:'detached'})
  const duplicate=pool.pop()
  const example=(name,uid,state,sessions,gb)=>({...pool[0],id:uid,name,uid,summary:{spaceKnown:true,remainingBytes:gb*2**30},pool:{state,sessions,mode:'enabled'}})
  pool.push(example('小号 B','502','ready',0,882),example('小号 C','503','invalid_credentials',0,342))
  Object.assign(pool[0],{summary:{spaceKnown:true,remainingBytes:2**40},pool:{state:'ready',sessions:1,mode:'enabled'}})
  await page.getByRole('button',{name:'刷新状态',exact:true}).click()
  await page.getByText('还可分配 3 个名额').waitFor()
  await page.getByText('池设置已保存',{exact:true}).waitFor({state:'hidden'})
  for(const width of [1440,768,640,390,320]) for(const dark of [false,true]) {
   await page.setViewportSize({width,height:844})
   await page.evaluate(d=>document.documentElement.classList.toggle('dark',d),dark)
   assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),JSON.stringify(await page.evaluate(()=>({width:innerWidth,scrollWidth:document.documentElement.scrollWidth,overflow:[...document.querySelectorAll('main *')].map(e=>({tag:e.tagName,class:e.className,x:e.getBoundingClientRect().x,right:e.getBoundingClientRect().right})).filter(e=>e.right>innerWidth+1).slice(0,8)}))))
   await page.getByRole('button',{name:'调度设置',exact:true}).click()
   const panel=page.getByRole('dialog',{name:'调度设置',exact:true}), bounds=await panel.boundingBox()
   assert(bounds.x>=-1 && bounds.x+bounds.width<=width+1)
   assert(await panel.evaluate(e=>e.scrollWidth<=e.clientWidth+1))
   const footer=await panel.locator('footer').boundingBox();assert(footer.y+footer.height<=844+1)
   await page.keyboard.press('Escape');await panel.waitFor({state:'detached'})
   assert.equal(await page.evaluate(()=>document.body.style.overflow),'')
   assert.equal(await page.evaluate(()=>document.activeElement.getAttribute('aria-label')),'调度设置')
   await page.getByText('还可分配 3 个名额').click()
   await page.screenshot({path:path.join(os.tmpdir(),`cinema115-helper-pool-${width}-${dark?'dark':'light'}.png`),fullPage:false})
  }
  // 同 UID 共享占用；冷却和停止分配的账号不贡献空闲名额，但仍计入已有会话。
  pool.splice(1,2,duplicate)
  pool.forEach(a=>Object.assign(a.pool,{state:'ready',sessions:1}))
  pool.push(
   {...pool[0],id:'cooling',name:'冷却账号',uid:'502',pool:{...pool[0].pool,state:'cooldown',sessions:0}},
   {...pool[0],id:'draining',name:'暂停账号',uid:'503',pool:{...pool[0].pool,mode:'draining'}}
  )
  await page.getByRole('button',{name:'刷新状态',exact:true}).click()
  await page.getByText('还可分配 1 个名额').waitFor()
  await page.getByText('暂时不可用',{exact:true}).waitFor()
  await page.getByText('已暂停新分配',{exact:true}).waitFor()
  assert.equal(await page.locator('.pool-accounts article').count(),4)
  pool.splice(0,pool.length)
  await page.getByRole('button',{name:'刷新状态',exact:true}).click()
  await page.getByText('共享池还没有小号',{exact:true}).waitFor()
  await page.getByText(/当前 ED2K 中转仅使用小号池/).waitFor()
  await page.getByRole('button',{name:'调度设置',exact:true}).click()
  await scheduling.waitFor()
  await page.getByRole('button',{name:'关闭调度设置',exact:true}).click()
  await scheduling.waitFor({state:'detached'})
  assert(await page.getByRole('button',{name:'添加共享小号',exact:true}).isEnabled())
  assert.equal(checkWrites.length,1,'passive refresh must not probe 115')
  assert.deepEqual(errors,[])
  console.log('Dynamic pool UI passed: UID deduplication, draft polling, save failures, interval validation, nested discard, mode confirmation and failures, check health result, unknown health, stale-data recovery, light/dark 320/390/640/768/1440 layouts, focus restore, empty pool')
 } finally {await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1})
