#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证学习目标的离线补交、回执去重与冲突恢复。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-goal-offline-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在临时实例模拟浏览器丢失连接和回执，检查服务端与本机两份状态。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice/goals'
  /** goals 无参数，返回当前临时库的已提交目标。请求出错时停止测试。 */
  async function goals() {
    const r = await app.api('GET', path)
    assert.equal(r.status, 200)
    return r.json.items
  }
  /** remote 接收当前投影与要覆盖的目标字段，模拟另一端提交独立操作，拒绝时报告错误。 */
  async function remote(item, fields) {
    const result = await app.api('POST', path, { id: item.id, version: item.version, operation: randomUUID(), goal: { ...item.goal, ...fields } })
    assert.equal(result.status, 200, JSON.stringify(result.json))
  }
  const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.goal.v1.'))"
  let t = await browser.tab(app.base + '/#practice/goals', { wait: 1800 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.disabled);if(!b)return false;b.click();return true})()`)
    await sleep(220)
  }
  const title = "document.querySelector('input[placeholder*=工作汇报]')"
  /** rename 接收名称字符串，模拟用户替换目标名称。等待加密成功，避免测试依赖固定存储速度。 */
  async function rename(name) {
    await t.eval(title + '.select()')
    await t.type(name)
    await check(title + '?.value===' + JSON.stringify(name) + ' && document.body.innerText.includes("本机草稿已加密保存")')
  }
  await click('掌握 Go 并发')
  await rename('草稿只留本机')
  await check(pending + ".length===1 && " + pending + ".every(k=>!localStorage[k].includes('草稿只留本机'))")
  await t.reload(1100)
  await click('继续编辑草稿')
  await check(title + "?.value==='草稿只留本机'")
  await t.offline(true)
  await click('确认创建')
  await check("document.body.innerText.includes('等待确认回执')")
  assert.deepEqual(await goals(), [])
  await t.offline(false)
  await check(pending + '.length===0 && document.body.innerText.includes("编辑路线")')
  const [first] = await goals()
  assert.equal(first.goal.title, '草稿只留本机')
  console.log('通过加密暂存、刷新恢复、离线确认与重连创建')

  await click('编辑路线')
  await rename('第一次修订')
  await remote(first, { minutes: 55 })
  await check("document.body.innerText.includes('核对目标版本')")
  await click('预览合并独立修改')
  await click('采用合并草案')
  assert.equal((await goals())[0].history.length, 2)
  await click('保存修订')
  await check(pending + '.length===0 && document.body.innerText.includes("编辑路线")')
  const [second] = await goals()
  assert.equal(second.goal.title, '第一次修订')
  assert.equal(second.goal.minutes, 55)
  console.log('通过实时更新、独立修改合并与另行确认')

  await click('编辑路线')
  await rename('采用本机标题')
  await t.offline(true)
  await click('保存修订')
  await remote(second, { title: '另一端标题' })
  await t.offline(false)
  await check("document.body.innerText.includes('待核对')")
  await click('继续编辑草稿')
  await click('预览合并独立修改')
  await check("document.body.innerText.includes('相同字段或目录顺序被同时修改') && !!document.querySelector('input[name=goal-diff-title]')")
  await t.eval("document.querySelector('input[name=goal-diff-title]').click()")
  await click('按选择继续编辑')
  assert.equal((await goals())[0].goal.title, '另一端标题')
  // 模拟写事务成功但响应在客户端丢失。两个新标签同时重试相同操作，最终只能出现一次修订。
  await t.eval(`(()=>{
    const send=window.fetch.bind(window)
    window.fetch=async (url,init)=>{
      const reply=await send(url,init)
      if(init?.method==='POST'&&String(url).endsWith('/goals')&&reply.ok){
        window.lost=true
        throw new Error('测试丢失回执')
      }
      return reply
    }
  })()`)
  await click('保存修订')
  await check('window.lost===true && ' + pending + '.length===1')
  await t.close()
  const pages = await Promise.all([browser.tab(app.base+'/#practice/goals'), browser.tab(app.base+'/#practice/goals')])
  t = pages[0]
  await check(pending + '.length===0 && document.body.innerText.includes("编辑路线")')
  const items = await goals()
  assert.equal(items.length, 1)
  assert.equal(items[0].goal.title, '采用本机标题')
  assert.equal(items[0].history.length, 5)
  console.log('通过同字段冲突、人工核对、回执丢失与多标签去重')
  // 两个标签从同一版本开始编辑，各自暂存后不得相互删除。此时只有已确认的五条修订。
  await click('编辑路线')
  await rename('甲的独立草稿')
  await click('暂存并退出')
  t = pages[1]
  await click('编辑路线')
  await rename('乙的独立草稿')
  await click('暂存并退出')
  t = pages[0]
  await check(pending + '.length===2 && document.body.innerText.includes("甲的独立草稿") && document.body.innerText.includes("乙的独立草稿")')
  assert.equal((await goals())[0].history.length, 5)
  console.log('通过独立暂存与跨标签列表更新')
  // 另一个标签保持原工作区。下载的旧版只能用于继续编辑，重连后需再次核对，清理下载不得删除待交记录。
  t = pages[1]
  const downloads = "Object.keys(localStorage).filter(k=>k.startsWith('practice.route.v1.'))"
  await t.eval("document.querySelector('details summary').click()")
  await click('下载路线')
  await check(downloads + ".length===1 && " + downloads + ".every(k=>!localStorage[k].includes('采用本机标题'))")
  await remote(items[0], { minutes: 37 })
  await check("document.body.innerText.includes('有新版本')")
  await click('打开离线路线')
  await check("document.body.innerText.includes('核对目标版本')")
  await click('取消')
  await click('更新下载')
  await check(downloads + '.length===1')
  await t.offline(true)
  await t.eval("location.hash='#practice/today'")
  await check("!document.querySelector('input[placeholder*=工作汇报]') && !document.body.innerText.includes('本机目标草稿')")
  await t.eval("location.hash='#practice/goals'")
  await check("document.body.innerText.includes('当前离线') && document.body.innerText.includes('打开离线路线')")
  await click('打开离线路线')
  await check("document.querySelector('input[type=number]')?.value==='37'")
  await rename('离线下载续编')
  await click('保存修订')
  await check(pending + '.length===3 && document.body.innerText.includes("等待确认回执")')
  await t.eval("window.confirm=msg=>{window.promptText=msg;return true}")
  await click('清理下载')
  await check("window.promptText.includes('3 份') && " + downloads + '.length===0 && ' + pending + '.length===3')
  await t.offline(false)
  await check(pending + '.length===2 && document.body.innerText.includes("编辑路线")')
  assert.equal((await goals())[0].goal.title, '离线下载续编')
  assert.equal((await goals())[0].history.length, 7)
  console.log('通过按目标加密下载、版本核对、断网切页、独立清理与续编补交')
  // 退出工作区时另一标签仍处于断网状态，不能等下一次 API 请求才撤销明文展示。
  await t.offline(true)
  await pages[0].eval("window.dispatchEvent(new Event('dashbord:logout'))")
  for (const page of pages) {
    t = page
    await check(pending + '.length===2 && document.body.innerText.includes("身份已变化") && !document.body.innerText.includes("甲的独立草稿") && !document.body.innerText.includes("乙的独立草稿")')
  }
  console.log('通过跨标签注销、断网隐藏明文与保留密文')
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
