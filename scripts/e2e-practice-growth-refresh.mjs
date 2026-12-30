#!/usr/bin/env node
// 仅使用临时工作区。让档案查询、移除回执和真实学习变更通知交错，验证页面不会回跳年份、丢失筛选或重复写入。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-growth-refresh-'))
const children = []
try {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  /** add 无参数，异步写入一条临时普通作答以触发真实刷新，返回值为空，提交失败时抛出断言。 */
  async function add() {
    const res = await app.api('POST', '/api/practice/problems/trapping-rain-water/attempts', { grade: 'again', code: 'sample' })
    assert.ok(res.json.id, res.text)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/growth', { width: desktop ? 1440 : 390, height: 900, wait: 1400 })
  /** check 接收浏览器表达式 expr（字符串），返回等待条件的异步任务，超时附上页面内容。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 9000), expr + '\n' + (await tab.eval('document.body.innerText.slice(-600)')))
  }
  /** click 接收按钮名 label（字符串），返回点击任务。父表单禁用时继续等待，按钮始终不可用则超时失败。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button:not(:disabled)')].some(b=>{if(!b.getClientRects().length||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
  }
  const date = "document.querySelector('input[type=date]')?.value"
  await check(date)
  const year = Number((await tab.eval(date)).slice(0, 4))
  // 首次跨年查询等到变更通知发起第二次查询才放行。移除只延迟响应，不拦截请求或伪造成功。
  await tab.eval(`(()=>{
   const send=window.fetch
   window.reads=[];window.removes=0
   window.fetch=async(...args)=>{
     if(!String(args[0]).includes('/practice/growth')||!args[1]?.body)return send(...args)
     const cmd=JSON.parse(args[1].body)
     if(cmd.action==='query'){
       reads.push(cmd.filter.from)
       if(reads.length===1)await new Promise(resolve=>{window.resumeQuery=resolve})
     }
     if(cmd.action==='remove'){
       window.removes++
       const reply=await send(...args)
       await new Promise(resolve=>setTimeout(resolve,500))
       window.cancelled=args[1].signal?.aborted
       return reply
     }
     return send(...args)
   }
 })()`)
  await click('上一年')
  await check("typeof window.resumeQuery==='function'")
  await add()
  await check('reads.length>=2')
  await tab.eval('resumeQuery()')
  const previous = String(year - 1) + '-01-01'
  await check(date + "==='" + previous + "'")
  assert.deepEqual(await tab.eval('reads.slice(0,2)'), [previous, previous])
  await click('今年')
  await check(date + "==='" + year + "-01-01' && !document.querySelector('fieldset:disabled')")
  // 暂存未应用的活动类型。刷新只重读已提交的范围，用户选择不能消失，也不能提前生效。
  await tab.eval(
    `(()=>{const el=[...document.querySelectorAll('select')].find(s=>s.querySelector('option[value=attempt]'));el.value='attempt';el.dispatchEvent(new Event('change',{bubbles:true}));window.before=reads.length})()`,
  )
  await add()
  await check(
    "reads.length>before && !document.querySelector('fieldset:disabled') && document.body.innerText.includes('筛选已变更')",
  )
  await click('应用筛选')
  // 填满一页后再跨页。删除末页仅有的一条，服务端应切回包含剩余记录的第一页。
  for (let n = 2; n < 41; n++) await add()
  await check("document.body.innerText.includes('1–40 / 41')")
  await click('下一页')
  await check("document.body.innerText.includes('41–41 / 41')")
  await click('刷新档案')
  await check("!document.querySelector('fieldset:disabled') && document.body.innerText.includes('41–41 / 41')")
  await click('移除此条')
  await click('确认从档案移除')
  await check(
    "window.cancelled!==undefined && !document.querySelector('fieldset:disabled') && document.querySelectorAll('button[aria-label^=预览移除]').length===40",
  )
  assert.equal(await tab.eval('window.removes'), 1)
  assert.equal(await tab.eval('window.cancelled'), false)
  console.log('通过跨年并发刷新、待应用筛选、末页回退和单次移除')
  // 内容库与档案共用工作区通知。在一次真实收藏后让首个回读故意返回旧目录，必须重新核对且不能重复写版本。
  await tab.eval("location.hash='#practice/library'")
  await check("document.querySelector('[aria-label=新内容类型]')?.options.length===10")
  await tab.eval(
    `(()=>{const el=document.querySelector('[aria-label=新内容类型]');el.selectedIndex=8;el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
  )
  await click('手动新建')
  for (const label of ['内容标题', '回忆问题', '参考内容']) {
    await check(`!!document.querySelector('[aria-label="${label}"]')`)
    await tab.eval(`document.querySelector('[aria-label="${label}"]').focus()`)
    await tab.type(label + '示例')
  }
  await click('确认存入内容库')
  await check("document.querySelector('[aria-label=内容版本]')?.options.length===1")
  await tab.eval(`(async()=>{
    const send=window.fetch
    const old=await (await send('/api/practice/library')).text()
    window.writes=0;window.afterSave=0;window.saved=false
    window.fetch=async(...args)=>{
      if(!String(args[0]).includes('/practice/library'))return send(...args)
      if(args[1]?.method==='POST'){
        writes++
        const reply=await send(...args)
        window.saved=true
        return reply
      }
      if(window.saved&&++window.afterSave===1)return new Response(old,{headers:{'Content-Type':'application/json'}})
      return send(...args)
    }
  })()`)
  await click('收藏')
  await check("window.afterSave>=2 && document.body.innerText.includes('取消收藏')")
  for (let n = 1; n < 12; n++) {
    await click(n % 2 === 1 ? '取消收藏' : '收藏')
    await check("document.querySelector('[aria-label=内容版本]')?.options.length===" + (n + 2))
  }
  assert.equal(await tab.eval('window.writes'), 12)
  const records = (await app.api('GET', '/api/practice/library')).json.records
  assert.equal(records.length, 13)
  assert.equal(new Set(records.map((r) => r.id)).size, 13)
  console.log('通过收藏回执、旧目录重读及连续修订检查')
  browser.close()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
