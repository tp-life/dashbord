#!/usr/bin/env node
// 在独立临时实例和窄屏浏览器中验证标疑、断网重开、评分撤销和解决，不读写用户的学习资料。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord, sleep } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-doubts-'))
const children = []
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，异步验证真实浏览器存储和服务端待核对清单。操作超时或数据差异抛出断言错误。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const card = await app.api('POST', '/api/practice/cards', { front: '专用疑问题面', back: '隐藏的测试答案', kind: 'qa', status: 'active' })
  assert.ok(card.status < 300, card.text)
  const tab = await browser.tab(app.base + '/#practice/today', { width: 390, height: 844, wait: 1500 })
  /** check 接收页面表达式 expr（string），异步等待真值。超时只报告隔离实例的可见内容。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 9000), true, expr + ' ' + await tab.eval('document.body.innerText.slice(-720)'))
  }
  /** click 接收按钮或折叠标题 label（string），异步等待首次可用并触发。未发现可用入口则失败。 */
  async function click(label) {
    await check("(()=>{const b=[...document.querySelectorAll('button,summary,a')].find(x=>!x.disabled && (x.tagName==='SUMMARY'?x.textContent.startsWith(" +
      JSON.stringify(label) + "):x.textContent.trim()===" + JSON.stringify(label) + "));if(!b)return false;b.click();return true})()")
    await sleep(200)
  }
  const password = randomUUID()
  /** fill 接收密码框名称 label（string），输入本次生成的临时口令，异步完成。元素缺失时失败。 */
  async function fill(label) {
    const input = "document.querySelector('input[aria-label=" + label + "]')"
    await check('!!' + input)
    await tab.eval(input + '.select()')
    await tab.type(password)
  }
  const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.rating.v1.'))"
  await check('!!navigator.serviceWorker.controller')
  await click('离线复习卡')
  await click('下载复习卡')
  await check("document.body.innerText.includes('已加密下载 1 个复习单元')")
  await click('离线启动')
  await fill('设置离线口令')
  await fill('确认离线口令')
  await click('开启离线启动')
  await check("!!localStorage.getItem('practice.unlock.v1') && document.body.innerText.includes('已准备好')")
  await tab.offline(true)
  await tab.reload(900)
  await fill('离线口令')
  await click('解锁学习内容')
  await click('标疑')
  await check("document.body.innerText.includes('待补交疑问 1 条') && !document.body.innerText.includes('隐藏的测试答案')")
  await tab.eval("(()=>{const el=document.querySelector('[aria-label=疑问原因]');el.value='source';el.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await click('标疑')
  await click('显示答案')
  await click('想起')
  await click('撤销上次评分')
  await check(pending + ".length===4 && document.body.innerText.includes('专用疑问题面')")
  await check(pending + ".every(k=>!/(explain|source|专用疑问题面|隐藏的测试答案)/.test(localStorage[k]))")
  await tab.reload(900)
  await fill('离线口令')
  await click('解锁学习内容')
  await check("document.body.innerText.includes('待补交疑问 2 条') && document.body.innerText.includes('专用疑问题面')")
  await tab.offline(false)
  await check(pending + ".length===0 && document.body.innerText.includes('原工作区已核对')")
  const result = (await app.api('GET', '/api/practice/review')).json
  assert.deepEqual(result.doubts.map(d => d.reason), ['explain', 'source'])
  assert.equal(result.cards.length, 1)
  await tab.eval("location.hash='#practice/review:cards'")
  await tab.reload(900)
  await click('复习疑问')
  await check("document.body.innerText.includes('需要查证来源') && document.body.innerText.includes('还讲不清')")
  await click('标为已解决')
  await check("document.body.innerText.includes('复习疑问 · 1 条待核对')")
  const remaining = (await app.api('GET', '/api/practice/review')).json.doubts
  assert.deepEqual(remaining.map(d => d.id), [result.doubts[1].id])
  await check("(()=>{const a=[...document.querySelectorAll('details a')].find(a=>a.textContent.includes('专用疑问题面'));if(!a)return false;a.click();return true})()")
  await check("document.body.innerText.includes('关联的知识卡片') && !document.body.innerText.includes('隐藏的测试答案')")
  await click('返回复习')
  await check("document.body.innerText.includes('复习疑问 · 1 条待核对')")
  console.log('通过窄屏离线标疑、评分撤销、二次解锁、重连、独立解决与原卡定位')
  browser.close()
}

try { await verify() }
finally {
  // 仅清理本次启动的浏览器和服务，等待文件句柄关闭，避免误删真实工作目录。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
