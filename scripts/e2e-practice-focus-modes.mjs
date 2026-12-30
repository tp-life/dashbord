#!/usr/bin/env node
// 在临时工作台验证专注模式、设备布局和中断续学。只向隔离库提交真实时间，长休息的加速观察始终断网。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'focus-modes-'))
const children = []
const modes = ['free', 'timed', 'deep', 'pomodoro']

/** verify 无参数，异步运行四种模式并比较界面与已提交时长；页面、存储或服务端任一结果不符即抛出异常。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  if (!(await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice').enabled)
    assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice/study-day'
  /** agenda 无参数，返回临时库已提交的计划。与浏览器的密文缓存独立，读取失败时立即中断。 */
  async function agenda() {
    const response = await app.api('GET', path + '?device_zone=UTC')
    assert.equal(response.status, 200)
    return response.json.agenda
  }
  const { day } = await agenda()
  const items = [...modes, 'long'].map((title) => ({
    id: '',
    kind: 'manual',
    ref: randomUUID(),
    title,
    minutes: 5,
    reason: '练习',
    locked: false,
  }))
  const created = await app.api('POST', path, {
    id: randomUUID(),
    day,
    plan: { budget: 45, items, reason: '验证专注', allow_over: false },
  })
  assert.equal(created.status, 200, JSON.stringify(created.json))
  const url = app.base + '/#practice/today'
  const t = await browser.tab(url, { width: 1680, height: 1050, wait: 1200 })
  const panel = "document.querySelector('[aria-label=专注学习]')"
  const rail = "document.querySelector('[aria-label=专注任务路线]')"
  const picker = "document.querySelector('[aria-label=专注模式]')"
  const body = 'document.body.innerText'
  /** check 接收页面表达式字符串和可选标签对象，等待返回真值。超时仅报告临时数据页的末尾文本。 */
  async function check(expr, tab = t) {
    if ((await tab.until(expr, 8000)) !== true) throw Error(expr + ' ' + (await tab.eval(body + '.slice(-1000)')))
  }
  /** click 接收可见按钮文字与可选标签，异步等待可点击后触发一次，找不到则报错。 */
  async function click(label, tab = t) {
    await check(
      `[...document.querySelectorAll('button')].some(b=>{if(b.disabled||b.textContent.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
      tab,
    )
    await sleep(180)
  }
  /** start 接收模式名，异步打开真实计划中的下一任务。校验选择成功，失败时由断言报告。 */
  async function start(mode) {
    await check('!!' + picker)
    await t.eval(`(()=>{const s=${picker};s.value='${mode}';s.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await check(picker + `?.value==='${mode}'`)
    await click('开始学习')
    await check(panel + "?.innerText.includes('正在专注')")
  }
  /** drag 接收浏览器标签和期望宽度像素，拖动专注路线边缘。旧版驱动改用滑块，结果不符则失败。 */
  async function drag(tab, width) {
    const [x, y, left] = await tab.eval(
      `(()=>{const nav=${rail};const r=nav.querySelector('[title*=拖动调整]').getBoundingClientRect();return [r.left+r.width/2,r.top+r.height/2,nav.getBoundingClientRect().left]})()`,
    )
    if (tab.drag) await tab.drag(x, y, left + width, y)
    else
      await tab.eval(
        `(()=>{const el=${rail}.querySelector('input');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,${width});el.dispatchEvent(new Event('input',{bubbles:true}))})()`,
      )
    await check(rail + '.offsetWidth===' + width, tab)
  }
  if (process.argv.includes('--handoff')) {
    // 服务端使用同一账号，两台浏览器隔离本机材料。两端各自持有数据库的同步收敛由 TestPracticeResume 核对。
    const material = randomUUID()
    const book = {
      title: '接续手册',
      subject: 'Go',
      source: { format: 'markdown', edition: '第一版' },
      progress: { state: 'new' },
    }
    assert.equal(
      (await app.api('POST', '/api/practice/materials', { id: material, material, value: book })).status,
      200,
    )
    await start('free')
    const session = (await agenda()).sessions[0].id
    await click('保存并退出')
    await check(body + ".includes('累计学习')")
    for (const line of [2, 44, 3]) {
      const point = { session, bookmark: { material, revision: material, line }, note: '笔记第' + line + '行' }
      assert.equal((await app.api('POST', path, { id: randomUUID(), day, point })).status, 200)
    }
    const confirmed = (await app.api('GET', path + '?protect=1')).json.agenda.sessions[0]
    const code = confirmed.resume_version.slice(0, 12)
    const mobile = await browser.tab(url, { isolated: true, width: 390, height: 844, wait: 1300 })
    /** fill 接收输入框名称 label 与字符串 value，异步通过真实输入事件修改临时页面，缺失输入框时失败。 */
    async function fill(label, value) {
      const element = 'document.querySelector("[aria-label=' + label + ']")'
      await check('!!' + element, mobile)
      await mobile.eval(element + '.focus();' + element + '.select()')
      await mobile.type(value)
    }
    /** expand 接收区域标题 label（string），展开匹配的原生详情控件，无业务返回值，未找到则超时。 */
    async function expand(label) {
      await check(
        `[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.startsWith('${label}'))return false;s.parentElement.open=true;return true})`,
        mobile,
      )
    }
    // 只在接收端准备第 2、3 行。历史第 44 行不得回落到第 2 行，也不应把回读写为当前进度。
    await mobile.eval("location.hash='#practice/materials'")
    await click('准备离线阅读', mobile)
    await fill('离线阅读文本', '不在范围内\n上次位置\n最新位置')
    await fill('起始行', '2')
    await fill('结束行', '3')
    await mobile.eval("document.querySelector('[aria-label=允许本机保存选段]').click()")
    await click('加密保存选段', mobile)
    await check("Object.keys(localStorage).some(k=>k.startsWith('practice.reading.v1.'))", mobile)
    await mobile.eval("location.hash='#practice/today'")
    await expand('换设备继续学习')
    await fill('原设备停点版本', code === '000000000000' ? 'ffffffffffff' : '000000000000')
    await check(body + ".includes('未找到相同版本') && !" + body + ".includes('从此停点继续')", mobile)
    await fill('原设备停点版本', code)
    await check(body + ".includes('第 3 行') && document.documentElement.scrollWidth<=innerWidth", mobile)
    // 模拟列表显示后才到达的同短号版本。只改下一次核对的应答，确保界面按完整版本拒绝开启旧会话。
    await mobile.eval(`{
      const send = window.fetch
      /** 接收原始请求参数，返回一次模拟版本冲突的响应。非核对请求及网络错误原样传递。 */
      window.fetch = async (...args) => {
        if (!String(args[0]?.url ?? args[0]).includes('/practice/study-day?protect=1')) return send(...args)
        window.fetch = send
        const response = await send(...args)
        const data = await response.json()
        const target = data.agenda.sessions[0]
        const version = target.resume_version
        target.resume_version = version.slice(0,-1) + (version.endsWith('a') ? 'b' : 'a')
        return Response.json(data)
      }
      true
    }`)
    await click('从此停点继续', mobile)
    await check(body + ".includes('进度或计划已变化') && !" + panel, mobile)
    await click('从此停点继续', mobile)
    const editor = "document.querySelector('textarea[placeholder*=读到]')"
    await check(editor + "?.value==='笔记第3行'", mobile)
    await expand('核对之前的停点笔记')
    await click('追加到当前笔记', mobile)
    await check(editor + ".value==='笔记第3行\\n笔记第44行'", mobile)
    await click('阅读资料', mobile)
    const select = "document.querySelector('[aria-label=专注历史位置]')"
    await check(select + '?.options.length===3', mobile)
    /** choose 接收历史下标 index（number），异步切换预览，超界或实际位置差异由后续断言报告。 */
    async function choose(index) {
      await mobile.eval(
        select + '.selectedIndex=' + index + ';' + select + ".dispatchEvent(new Event('change',{bubbles:true}))",
      )
    }
    await choose(1)
    await check(body + ".includes('版本或选段暂不可用')", mobile)
    await choose(2)
    await click('继续本次专注 · 第 2 行', mobile)
    await check("document.querySelector('[aria-label=\"选中第 2 行\"]')?.getAttribute('aria-pressed')==='true'", mobile)
    await click('保存并退出', mobile)
    await check(body + ".includes('累计学习')", mobile)
    const after = (await app.api('GET', path + '?protect=1')).json.agenda.sessions[0]
    assert.equal(after.id, session)
    assert.equal(after.bookmark.line, 3)
    assert.equal(after.note, '笔记第3行\n笔记第44行')
    assert.notEqual(after.resume_version, confirmed.resume_version)
    await expand('换设备继续学习')
    await fill('原设备停点版本', code)
    await check(body + ".includes('未找到相同版本')", mobile)
    browser.close()
    console.log('通过版本核对、窄屏接续、历史笔记合并、越界保护与原行回读')
    return
  }

  for (const [i, mode] of modes.entries()) {
    await start(mode)
    const session = (await agenda()).sessions.find((s) => !s.done)
    assert.equal(session.mode, mode)
    if (mode === 'deep') await check(panel + ".matches(':popover-open')")
    if (i === 0) {
      await click('沉浸学习')
      await click('任务路线 · 1/5')
      await drag(t, 288)
      // 组合输入与文本编辑都不能触发快捷键。普通页面上的帮助键应可连续打开和收起。
      await t.eval(
        `(()=>{const p=${panel};p.dispatchEvent(new KeyboardEvent('keydown',{key:'?',isComposing:true,bubbles:true}));p.querySelector('textarea').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))})()`,
      )
      await check(panel + ".matches(':popover-open') && !" + body + ".includes('按 ? 显示')")
      for (const open of [true, false]) {
        await t.eval(panel + ".dispatchEvent(new KeyboardEvent('keydown',{key:'?',bubbles:true}))")
        await check(body + ".includes('按 ? 显示')===" + open)
      }
      await check(
        "[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.includes('环境音 ·'))return false;s.parentElement.open=true;return true})",
      )
      await click('雨声')
      await check(body + ".includes('环境音 · 雨声')")
      await click('白噪音')
      await check(body + ".includes('环境音 · 白噪音')")
    }
    await sleep(1300)
    await click('暂停')
    await check(panel + "?.innerText.includes('已暂停')")
    const before = (await agenda()).sessions.find((s) => s.id === session.id)
    assert.ok(before.seconds >= 1)
    if (mode === 'pomodoro') {
      await click('休息 5 分钟')
      await sleep(1550)
      await click('暂停')
      await check(body + ".includes('继续休息 ·')")
      const paused = (await agenda()).sessions.find((s) => s.id === session.id)
      assert.equal(paused.seconds, before.seconds)
      assert.ok(paused.break > 0)
    }
    await click('继续学习')
    await sleep(1150)
    // 通过可见性事件切换前后台。暂停后等待一秒，检查后台空档未被计入。
    await t.eval(
      "Object.defineProperty(document,'hidden',{configurable:true,value:true});document.dispatchEvent(new Event('visibilitychange'))",
    )
    await check(body + ".includes('已切到后台')")
    await sleep(1100)
    await t.eval("delete document.hidden;document.dispatchEvent(new Event('visibilitychange'))")
    await check(panel + "?.innerText.includes('已暂停')")
    await click('保存并退出')
    await check(body + ".includes('累计学习')")
    const saved = (await agenda()).sessions.find((s) => s.id === session.id)
    assert.ok(saved.seconds > before.seconds)
    assert.ok(saved.visible_seconds >= saved.seconds + saved.break - 1)
    if (mode === 'timed') assert.equal(saved.started, session.started)
    await click('继续学习')
    await check(panel + "?.innerText.includes('正在专注')")
    if (i === 0) {
      await check(body + ".includes('环境音 · 未播放')")
      await click('沉浸学习')
      await click('任务路线 · 1/5')
      await check(rail + '.offsetWidth===288')
      await t.offline(true)
      await sleep(2150)
      await click('保存并退出')
      await check(body + ".includes('含待交停点')")
      const preview = await t.eval(body + '.match(/含待交停点 · 学习 ([0-9:]+)/)?.[1]')
      const [min, sec] = preview.split(':').map(Number)
      assert.ok(min * 60 + sec > saved.seconds)
      await click('离线继续学习')
      await check(panel + `?.innerText.includes('已学习 ${preview}')`)
      await t.offline(false)
      await check("!Object.keys(localStorage).some(k=>k.startsWith('practice.point.v1.'))")
      assert.equal((await agenda()).sessions.find((s) => s.id === session.id).seconds, min * 60 + sec)
    }
    await click('完成任务')
    await check(body + ".includes('累计学习') && !" + panel)
    assert.equal((await agenda()).sessions.filter((s) => s.id === session.id && s.done).length, 1)
    console.log(mode, '暂停、切换、接续、完成通过')
  }
  // 独立存储使用同一工作台账号，原标签的宽度不能被另一浏览器覆盖。
  const other = await browser.tab(url, { isolated: true, width: 1680, height: 1050, wait: 1300 })
  // 最后一项在新标签中使用六分钟休息。只替换本页专注启动后创建的秒采样器，保持网络、浏览器事件和其他计时独立。
  await check('!!' + picker, other)
  await other.eval(`(()=>{const s=${picker};s.value='pomodoro';s.dispatchEvent(new Event('change',{bubbles:true}))})()`)
  await check(`!!document.querySelector('input[type=number][max="60"]')`, other)
  await other.eval(`(()=>{
  const input=document.querySelector('input[type=number][max="60"]')
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,6)
  input.dispatchEvent(new Event('input',{bubbles:true}))
  const original=window.setInterval.bind(window)
  window.samples=[]
  window.setInterval=(fn,ms,...args)=>ms===1000?window.samples.push(fn):original(fn,ms,...args)
 })()`)
  await click('开始学习', other)
  await click('沉浸学习', other)
  await click('任务路线 · 5/5', other)
  await check(rail + '.offsetWidth===232', other)
  await drag(other, 208)
  assert.equal(await t.eval("localStorage.getItem('practice.focus.route')"), '288')
  await click('恢复路线宽度', other)
  await check(rail + '.offsetWidth===232', other)
  console.log('独立浏览器路线宽度与恢复通过')
  await other.offline(true)
  await click('暂停', other)
  await click('休息 6 分钟', other)
  // 每秒触发一次观察，不用整段跳时绕过休眠保护。休息持续五分钟后仍须运行，到六分钟准确停下。
  await other.eval(`(()=>{
   let now=Date.now()
   Date.now=()=>now
   window.advance=seconds=>{for(let i=0;i<seconds;i++){now+=1000;for(const sample of window.samples)sample()}}
   window.advance(305)
 })()`)
  await check(panel + "?.innerText.includes('正在休息') && " + body + ".includes('休息 05:05')", other)
  await other.eval('window.advance(60)')
  await check(panel + "?.innerText.includes('休息结束') && " + body + ".includes('休息 06:00')", other)
  await click('继续学习', other)
  await other.eval('const previous=Date.now();Date.now=()=>previous+30000;window.samples.forEach(sample=>sample())')
  await check(body + ".includes('设备挂起')", other)
  console.log('长休息、轮次截止和休眠暂停通过')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
