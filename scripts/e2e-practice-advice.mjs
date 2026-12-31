#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证学习提醒设置与静默模式。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-advice-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在一次性实例中检查偏好、单独授权与手动查看。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const t = await browser.tab(app.base + '/#practice/settings', { wait: 1800 })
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
    await sleep(400)
  }

  await check("document.body.innerText.includes('主动学习建议')")
  // 本机许可差异仅供预览，点击两次恢复原状不得写盘。随后模拟另一标签页修改同一配置，验证过期提交被拒。
  const settingsPath = '/api/practice/settings'
  const local = (await app.api('GET',settingsPath)).json.local
  const toggle = "(()=>{const el=document.querySelector('[aria-label=允许同步模拟面试]');if(!el)return false;el.click();return true})()"
  await check(toggle)
  await check("document.body.innerText.includes('新增许可 · 同步模拟面试')")
  await check(toggle)
  await check("!document.body.innerText.includes('新增许可 · 同步模拟面试')")
  assert.deepEqual((await app.api('GET',settingsPath)).json.local,local)
  const backup = {...local,interview_backup:true}
  assert.equal((await app.api('PUT',settingsPath,{local_base:local,local:backup})).status,200)
  assert.equal((await app.api('PUT',settingsPath,{local_base:local,local:{...local,interview_sync:true}})).status,409)
  assert.deepEqual((await app.api('GET',settingsPath)).json.local,backup)
  assert.equal((await app.api('PUT',settingsPath,{local_base:backup,local})).status,200)
  console.log('通过面试授权变更预览与旧页面冲突保护')
  /** level 接收档位，更新提醒选项并等待保存。无法找到控件或服务端未确认时抛错，不操作真实通知服务。 */
  async function level(value) {
    await check(`(()=>{const el=[...document.querySelectorAll('select')].find(x=>x.querySelector('option[value="silent"]'));if(!el)return false;el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}));return true})()`)
    await click('保存提醒偏好')
    await check("document.body.innerText.includes('提醒偏好已保存')")
    assert.equal((await app.api('GET','/api/practice/tutor/advice?place=settings')).json.policy.level, value)
  }
  // 只设置偏好，不开启本次辅导，验证设置保存后能够读回且不会启动模型。
  await check(`(()=>{const el=[...document.querySelectorAll('select')].find(x=>x.querySelector('option[value="feynman"]'));if(!el)return false;el.value='feynman';el.dispatchEvent(new Event('change',{bubbles:true}));return true})()`)
  await level('active')
  const settings = (await app.api('GET','/api/practice/tutor/advice?place=settings')).json
  assert.equal(settings.granted, false)
  assert.equal(settings.policy.choices[0].mode, 'feynman')
  if (settings.available) {
    await click('授权本机发送学习通知')
    await click('撤销本机通知')
    assert.equal((await app.api('GET','/api/practice/tutor/advice?place=settings')).json.granted,false)
  }
  await level('silent')
  await t.eval("location.hash='practice/tutor';location.reload()").catch(()=>{})
  await sleep(1500)
  await click('查看本地学习建议')
  await check("document.body.innerText.includes('暂时没有需要处理的学习建议')")
  assert.equal((await app.api('GET','/api/practice/tutor')).json.calls?.length ?? 0,0)
  console.log('通过学习提醒档位、独立许可和静默下手动查询，通知服务可用',settings.available)
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
