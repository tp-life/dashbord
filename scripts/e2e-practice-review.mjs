#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证学习工作台组件、快速复习的真实接口、本机待提交记录及编辑布局保存。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-quick-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')
const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.rating.v1.'))"

/** verify 无参数，在一次性实例中创建两张卡，按实际页面操作并读取服务端布局。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  let browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  for (const front of ['验证卡甲', '验证卡乙']) {
    const result = await app.api('POST', '/api/practice/cards', { front, back: '离线答案', kind: 'qa', status: 'active' })
    assert.ok(result.status < 300, result.text)
  }
  let t = await browser.tab(app.base + '/#home', { wait: 1800 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** reveal 接收组件名称，滚动到当前懒加载块。已加载时直接返回，无法进入视口由后续内容断言报错。 */
  async function reveal(title) {
    await t.eval(`document.querySelector('[aria-label="正在加载${title}"]')?.scrollIntoView({block:'center'})`)
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.disabled);if(!b)return false;b.click();return true})()`)
    await sleep(400)
  }
  /** layout 无参数，从真实持久层读取布局对象。接口错误时后续断言失败。 */
  async function layout() { return (await app.api('GET', '/api/workspace/layout')).json }
  /** edit 无参数，进入编辑模式，等待组件可拖动。超时由 check 报错。 */
  async function edit() {
    await click('编辑布局')
    await check('!!document.querySelector("[data-flip-id]")')
  }
  /** save 无参数，保存后重新加载，返回服务端当前布局。等到编辑按钮恢复，防止以编辑态替代持久化结果。 */
  async function save() {
    await click('保存布局')
    await check("!document.querySelector('[data-flip-id]')")
    await t.reload(850)
    await check("document.body.innerText.includes('编辑布局')")
    return layout()
  }
  /** checkBlock 接收组件标识 block、显示标题 title 和是否默认隐藏 optional。异步完成所有编辑操作，每步保存后刷新核对，不一致时失败。 */
  async function checkBlock(block, title, optional = false) {
    const selector = `[data-flip-id="${block}"]`
    if (optional) {
      assert.ok((await layout()).hidden.includes(block))
      await edit()
      await check(`!document.querySelector('${selector}')`)
      await click(title)
      assert.ok(!(await save()).hidden.includes(block))
    }
    // 今日学习本身要拖到另一个稳定的默认块前，避免拖到自身而没有检验顺序持久化。
    const anchor = block === 'practice-today' ? 'practice-quick-review' : 'practice-today'
    /** drag 接收布尔值 side，向右栏或主区锚点前方拖动。复用浏览器 DataTransfer，跨区后在目标位置释放。 */
    async function drag(side) {
      await check(`(async()=>{
        const a=document.querySelector('${selector}'), b=${side ? "[...document.querySelectorAll('[data-flip-id]')].find(x=>x.ariaLabel.includes('右侧栏'))" : "document.querySelector('[data-flip-id=" + anchor + "]')"}
        if(!a||!b)return false
        const d=new DataTransfer(), r=b.getBoundingClientRect()
        const dispatch=(node,type)=>node.dispatchEvent(new DragEvent(type,{bubbles:true,cancelable:true,dataTransfer:d,clientX:r.left+5,clientY:r.top+5}))
        dispatch(a,'dragstart');await new Promise(r=>setTimeout(r,60))
        dispatch(b,'dragover');await new Promise(r=>setTimeout(r,150))
        dispatch(b,'drop');dispatch(a,'dragend')
        return true
      })()`)
      await sleep(450)
    }
    await edit()
    await drag(false)
    const moved = await save()
    assert.ok(moved.order.includes(block) && moved.order.indexOf(block) < moved.order.indexOf(anchor))
    await edit()
    await drag(true)
    assert.ok((await save()).side.includes(block))
    await edit()
    await check(`document.querySelector('${selector}').ariaLabel.includes('右侧栏')`)
    await drag(false)
    assert.ok(!(await save()).side.includes(block))
    await edit()
    await check(`document.querySelector('${selector}').ariaLabel.includes('主区域')`)
    const width = await t.eval(`(()=>{const b=[...document.querySelectorAll('[aria-label="${title} 宽度"] button')].find(b=>!b.className.includes('bg-primary'));b.click();return b.title})()`)
    assert.ok(typeof width === 'string' && width)
    assert.notEqual((await save()).spans?.[block], moved.spans?.[block])
    await edit()
    assert.equal(await t.eval(`[...document.querySelectorAll('[aria-label="${title} 宽度"] button')].find(b=>b.className.includes('bg-primary')).title`), width)
    await check(`(()=>{const b=document.querySelector('[aria-label="隐藏 ${title}"]');if(!b)return false;b.click();return true})()`)
    assert.ok((await save()).hidden.includes(block))
    await edit()
    await check(`!document.querySelector('${selector}')`)
    await click(title)
    assert.ok(!(await save()).hidden.includes(block))
    console.log('通过布局保存刷新', title)
  }
  try {
    // 独立验收可选组件，便于在空库中复现首次启用与布局往返，避免评分改变知识和热力图数据。
    const widgets = [["goals","学习目标"],["daily","每日一题"],["knowledge","知识回顾"],["heatmap","学习热力图"],["reports","学习报告"]]
    if (process.argv.includes('--widget-content')) {
      /** call 接收模块内地址和可选请求体，返回已确认的 JSON。仅在临时库中建立学习记录，失败立即停止后续断言。 */
      async function call(path, body) {
        const result = await app.api(body ? 'POST' : 'GET', '/api/practice/' + path, body)
        assert.ok(result.status >= 200 && result.status < 300, path + ' ' + JSON.stringify(result.json))
        return result.json
      }
      const goal = randomUUID(), node = randomUUID(), concept = randomUUID(), session = randomUUID()
      await call('goals', { id:goal, operation:goal, goal:{
        title:'工作台路线', subject:'Go', status:'active', minutes:45, criteria:'理解并发',
        nodes:[{ id:node, title:'工作台起点', minutes:10, concept_id:concept, concept:'并发通道', source:'私有资料位置' }]
      } })
      const snapshot = await call('study-day?device_zone=Asia%2FShanghai&budget=45')
      const day = snapshot.agenda.day
      const route = snapshot.proposal.plan.items.find(item => item.kind === 'route' && item.ref === node)
      assert.ok(route)
      await call('study-day',{id:randomUUID(),day,plan:{budget:45,reason:'回顾',items:[route],allow_over:false}})
      await call('study-day',{id:session,day,focus:{task:route,mode:'free',work:10,rest:5,started:0}})
      await call('study-day',{id:randomUUID(),day,point:{session,note:'私有笔记',done:true,spans:[]}})
      await call('problems/two-sum/attempts',{grade:'hard',code:'私有作答'})
      const scope = {kind:'daily',day}
      const {report} = await call('reports',{action:'preview',scope})
      await call('reports',{action:'save',scope,id:report.id})
      const saved = await layout()
      const keys = widgets.map(([id]) => 'practice-'+id)
      const next = { ...saved, order:[...keys, ...saved.order.filter(k=>!keys.includes(k))], hidden:saved.hidden.filter(k=>!keys.includes(k)) }
      assert.equal((await app.api('PUT','/api/workspace/layout',next)).status,200)
      for (const [part] of widgets) {
        if (part === 'daily') continue
        const result = await call('home?zone=Asia%2FShanghai&part='+part)
        assert.ok(result.items.length && result.refresh_after>0, JSON.stringify(result))
        assert.doesNotMatch(JSON.stringify(result),/私有|heads|markdown|lines|criteria/)
        if (part === 'goals') assert.equal(result.items[0].done,1)
        if (part === 'knowledge') assert.equal(result.items[0].id,concept)
        if (part === 'reports') assert.equal(result.items[0].id,report.id)
        if (part === 'heatmap') assert.ok(result.items.at(-1).count>0)
      }
      await t.reload(1100)
      /** follow 接收地址后缀和落地核对表达式，点击首页入口再返回。组件未挂载、内容错误或地址被重写时超时失败。 */
      async function follow(suffix, expr) {
        const hash = '#practice/'+suffix
        await check(`(()=>{const a=document.querySelector('a[href="${hash}"]');if(!a)return false;a.click();return true})()`)
        await check(`location.hash==='${hash}' && (${expr})`)
        await t.eval("location.hash='#home'")
        await check("document.body.innerText.includes('编辑布局')")
      }
      await check("document.body.innerText.includes('并发通道') && document.body.innerText.includes('工作台路线')")
      await check("(()=>{const d=[...document.querySelectorAll('summary')].find(x=>x.textContent.includes('回想后'));if(!d)return false;d.click();return true})()")
      await check("document.body.innerText.includes('工作台起点')")
      await follow('knowledge:'+concept,"document.body.innerText.includes('并发通道')")
      await follow('goals:'+goal,"document.body.innerText.includes('工作台路线')")
      await follow('report:'+report.id,"document.body.innerText.includes('已存档')")
      // 特意选取昨天的格子，即使没有记录，两侧筛选边界也必须准确定位到所选日期。
      await check("document.querySelectorAll('button[aria-label$=\"次活动\"]').length>=64")
      const previous = await t.eval(`(()=>{const b=[...document.querySelectorAll('button[aria-label$="次活动"]')].at(-2);b.click();return b.ariaLabel.slice(0,10)})()`)
      await follow('growth:'+previous,`[...document.querySelectorAll('input[type=date]')].filter(i=>i.value==='${previous}').length>=2`)
      const daily = (await call('today')).items?.[0]
      if (daily) await follow('daily:'+daily.slug, "document.body.innerText.includes('题库')")
      else await check("document.body.innerText.includes('今天没有可派发的题目')")
      await check("document.body.innerText.includes('工作台路线')")
      // 不刷新页面，等待工作台收到学习变更事件。报告回收必须撤下旧链接，休假后今日两个组件都不得保留派题。
      await call('reports',{action:'edit',edit:{field:'visibility',value:'trash',report:report.id,parents:[]}})
      await check(`!document.querySelector('a[href="#practice/report:${report.id}"]') && document.body.innerText.includes('还没有已保存的报告')`)
      await call('review/break',{id:randomUUID(),mode:'pause',zone:day.zone,parents:[],cards:2,problems:1})
      await check(`!document.querySelector('a[href^="#practice/daily:"]') && document.body.innerText.includes('复习派题已暂停')`)
      await t.eval("window.dispatchEvent(new Event('practice:lock-goals-v1'))")
      await check("!document.body.innerText.includes('工作台路线') && !document.body.innerText.includes('并发通道')")
      console.log('通过学习摘要、提示揭晓、工作台定位、同步回收、休假撤题与锁定清理', daily ? '今日选题' : '空题库')
      return
    }
    if (process.argv.includes('--today')) {
      // 先模拟保留旧布局的用户，把今日学习放在快速复习之后。默认次序已经在前面，直接向前拖动无法发现排序未写入的问题。
      const stored = await layout()
      const order = stored.order.filter(k => !k.startsWith('practice-'))
      order.unshift('practice-quick-review','practice-today')
      const legacy = { order, hidden:['practice-advice'], spans:{'practice-today':8}, side:['tasks'] }
      assert.equal((await app.api('PUT','/api/workspace/layout',legacy)).status,200)
      await t.reload(900)
      const loaded = await layout()
      assert.ok(loaded.order.indexOf('practice-today') > loaded.order.indexOf('practice-quick-review'))
      assert.equal(loaded.spans['practice-today'],8)
      for (const [id] of widgets) assert.ok(loaded.hidden.includes('practice-' + id))
      await checkBlock('practice-today', '今日学习')
      // 再模拟当前客户端主动显示目标并放入侧栏。旧客户端随后保存，不能撤回另一端已经确认的选择。
      const visible = await layout()
      visible.hidden = visible.hidden.filter(k => k !== 'practice-goals')
      visible.side = [...(visible.side ?? []),'practice-goals']
      visible.spans = {...visible.spans,'practice-goals':4}
      assert.equal((await app.api('PUT','/api/workspace/layout',visible)).status,200)
      assert.equal((await app.api('PUT','/api/workspace/layout',legacy)).status,200)
      await t.reload(900)
      const restored = await layout()
      assert.ok(!restored.hidden.includes('practice-goals') && restored.side.includes('practice-goals'))
      assert.equal(restored.spans['practice-goals'],4)
      assert.ok(restored.hidden.includes('practice-daily'))
      console.log('通过旧版布局再次保存、保留新组件显隐及侧栏宽度')
      return
    }
    const selection = process.argv.find(value => value.startsWith('--widgets='))
    if (selection) {
      const keys = selection.slice('--widgets='.length).split(',')
      for (const key of keys) {
        const row = widgets.find(([id]) => key === id)
        assert.ok(row, '未知组件 ' + key)
        await checkBlock('practice-' + key, row[1], true)
      }
      return
    }
    await reveal('快速复习')
    await check("document.body.innerText.includes('快速复习') && document.body.innerText.includes('验证卡')")
    await click('显示答案')
    await t.offline(true)
    await click('想起')
    await check(pending + '.length===1')
    await check(pending + ".every(k=>!localStorage[k].includes('good')&&!localStorage[k].includes('离线答案'))")
    await click('撤销上一步')
    await check(pending + '.length===2')
    await t.offline(false)
    await check(pending + '.length===0')
    assert.equal((await app.api('GET', '/api/practice/review')).json.cards.length, 2)
    console.log('通过：断网评分、撤销、加密副本与重连补交')
    await t.navigate(app.base + '/#practice/review:cards', 1200)
    await click('显示答案（空格）')
    await t.offline(true)
    await click('3想起')
    await check(pending + '.length===1')
    await t.close()
    const next = await browser.tab(app.base + '/#home', { wait: 1800 })
    t = next
    await reveal('快速复习')
    await check(pending + '.length===0')
    assert.equal((await app.api('GET', '/api/practice/review')).json.cards.length, 1)
    console.log('通过：复习页离线评分后关闭标签，工作台找回并确认')
    await checkBlock('practice-quick-review', '快速复习')
    // 用新的浏览器配置读取同一工作台。只允许服务端持久化布局生效，不能借用上一页的编辑状态。
    await t.close()
    browser.close()
    browser = await startChrome(chrome, join(root, 'advice'), children)
    t = await browser.tab(app.base + '/#home', { wait: 1400 })
    await checkBlock('practice-advice', '导师建议', true)
    await reveal('导师建议')
    await check("document.body.innerText.includes('当前没有需要处理的建议')")
    // 模拟另一设备同步后产生一条需要复测的记录。工作台应直接显示规则建议，不能主动发送给模型。
    const path = '/api/practice/training'
    const seed = (await app.api('GET', path)).json.starter[0]
    const session = randomUUID()
    assert.equal((await app.api('POST', path, { id: session, action: 'start', set: { title: '首页建议', scene: 'Go', mode: 'strict', items: [seed] } })).status, 200)
    assert.equal((await app.api('POST', path, { id: randomUUID(), action: 'submit', base: session, answer: 'A', raw: 'hard' })).status, 200)
    await check(`document.body.innerText.includes('本轮还有未解决的作答') && !!document.querySelector('a[href^="#practice/weak:"]')`)
    const policy = { id: randomUUID(), parents: [], level: 'silent', personalized: true, limit: 2 }
    assert.equal((await app.api('POST', '/api/practice/tutor/advice', { action: 'save', rule: policy })).status, 200)
    await check("document.body.innerText.includes('已开启静默模式') && !document.body.innerText.includes('本轮还有未解决的作答')")
    assert.equal((await app.api('GET', '/api/practice/tutor')).json.calls?.length ?? 0, 0)
    console.log('通过工作台建议、学习变更刷新与静默撤下')
    await reveal('快速复习')
    await check("document.body.innerText.includes('快速复习') && document.body.innerText.includes('验证卡')")
    console.log('通过：换位、拖入和拖出右侧栏、调整宽度、隐藏与恢复，每步保存后刷新')
    // 模拟服务端已提交但 HTTP 应答没有送达。第二次冷启动让两个标签同时读到相同操作号。
    await check(`(()=>{
      const fetchOriginal=window.fetch.bind(window)
      window.fetch=async (url,init)=>{
        const reply=await fetchOriginal(url,init)
        if (init?.method==='POST' && String(url).endsWith('/review') && reply.ok) {
          window.receiptLost=true
          throw new Error('测试丢失评分回执')
        }
        return reply
      }
      return true
    })()`)
    await click('显示答案')
    await click('想起')
    await check('window.receiptLost===true && ' + pending + '.length===1')
    await t.close()
    const [first, other] = await Promise.all([browser.tab(app.base + '/#home'), browser.tab(app.base + '/#practice/review:cards')])
    t = first
    await check(pending + '.length===0')
    assert.equal((await app.api('GET','/api/practice/stats')).json.total_card_revs, 2)
    await other.close()
    await t.close()
    browser.close()
    console.log('通过：丢失回执后双标签打开，原评分只计一次')
    // 断网期间另一端编辑卡面。旧版本不得作为新问题成绩，用户确认新内容后才能用新操作号重新评分。
    const fresh = (await app.api('POST','/api/practice/cards', { front: '核对旧版', back: '旧答案', kind: 'qa', status: 'active' })).json
    // 另起一个临时浏览器配置，确保冲突恢复完全依靠本次操作，不能借用先前标签页的本机副本。
    browser = await startChrome(chrome, join(root, 'conflict'), children)
    t = await browser.tab(app.base + '/#home', { wait: 1600 })
    await reveal('快速复习')
    await check("document.body.innerText.includes('核对旧版')")
    await click('显示答案')
    await t.offline(true)
    await click('想起')
    await check(pending + '.length===1')
    const changed = await app.api('PUT', '/api/practice/cards/' + fresh.id, { ...fresh, front: '核对新版', back: '新答案' })
    assert.equal(changed.status,200)
    await t.offline(false)
    await click('核对当前卡片并重新评分')
    await check("document.body.innerText.includes('核对新版')")
    assert.equal((await app.api('GET','/api/practice/stats')).json.total_card_revs, 2)
    await click('显示答案')
    await click('秒答')
    await check(pending + '.length===0')
    assert.equal((await app.api('GET','/api/practice/stats')).json.total_card_revs, 3)
    console.log('通过：卡面版本冲突后保留副本，核对新版后重新作答')
  } finally { browser.close() }
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
