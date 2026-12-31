#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证专项训练的辅助、接续与复测。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-training-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在一次性实例中完成起点诊断的首题，另开严格训练检查限制和独立复测。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const t = await browser.tab(app.base + '/#practice/training', { wait: 1800 })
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
  await click('开始诊断')
  await check("document.body.innerText.includes('1 / 4')")
  await check("!document.body.innerText.includes('看提示') && !document.body.innerText.includes('参考答案')")
  await t.eval("document.querySelectorAll('input[type=radio]')[1].click()")
  await click('保存并暂停')
  await check("document.body.innerText.includes('已暂停')")
  await t.eval('location.reload()').catch(()=>{})
  await sleep(1700)
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.textContent.includes('已暂停'))return false;b.click();return true})")
  await click('恢复训练')
  await check("document.querySelectorAll('input[type=radio]')[1]?.checked===true")
  await click('轻松')
  // 组合输入期间与长按重复事件不能提交。随后单次快捷键与点击按钮共用保存互斥及原有答题规则。
  await t.eval(`(() => {
    const choice=document.querySelector('input[type=radio]:checked')
    choice.focus()
    for(const flags of [{isComposing:true},{repeat:true}]) choice.dispatchEvent(new KeyboardEvent('keydown',{bubbles:true,key:'Enter',ctrlKey:true,...flags}))
  })()`)
  await sleep(300)
  await check("document.body.innerText.includes('1 / 4')")
  await t.combo('Enter', 2)
  await check("document.body.innerText.includes('独立通过')&&document.body.innerText.includes('2 / 4')")
  await click('返回训练列表')
  await check("!!document.querySelector('input[type=checkbox]')")
  await t.eval("document.querySelector('input[type=checkbox]').click()")
  await click('开始训练 · 1 题')
  await check("[...document.querySelectorAll('button')].some(b=>b.textContent==='看提示'&&b.disabled)")
  await t.eval("document.querySelectorAll('input[type=radio]')[1].click()")
  await click('看提示')
  // 先确认推荐入口没有自动外发，再手动选择方法。暂停后必须保留已完成阶段和当前回答。
  await check("document.body.innerText.includes('导师推荐提示')&&!document.body.innerText.includes('参考 ·')")
  await click('导师推荐提示')
  await check("!!document.querySelector('textarea[aria-label=本次提示材料]') && !document.querySelector('textarea[aria-label=本次提示材料]').value.includes('参考答案')")
  await click('关闭')
  await click('逐步推演')
  await check("document.body.innerText.includes('找思路 · 逐步推演')&&!document.body.innerText.includes('参考 ·')")
  await click('保存并暂停')
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.textContent.includes('已暂停'))return false;b.click();return true})")
  await click('恢复训练')
  await check("document.querySelectorAll('input[type=radio]')[1]?.checked===true && document.body.innerText.includes('逐步推演')")
  await click('寻找反例')
  await check("document.body.innerText.includes('验证推理 · 寻找反例')&&!document.body.innerText.includes('导师推荐提示')&&!document.body.innerText.includes('参考 ·')")
  await click('看答案')
  await click('轻松')
  await click('提交回答')
  await check("document.body.innerText.includes('有效 没想起来')")
  await check("document.body.innerText.includes('用过的引导 · 逐步推演、寻找反例')")
  // 标准模式完成训练才展示一次建议。重复查看和提取答案不得自动发起模型请求。
  await check("document.body.innerText.includes('本轮还有未解决的作答')")
  await click('独立复测')
  await check("!!document.querySelector('input[type=radio]')")
  await t.eval("document.querySelectorAll('input[type=radio]')[1].click()")
  await click('轻松')
  await click('提交回答')
  await check("document.body.innerText.includes('独立通过')")
  await click('返回训练列表')
  await check("document.body.innerText.includes('错题补弱 · 0')")
  console.log('通过诊断、保存暂停、刷新、恢复、分级引导、严格辅助降级与复测')
  // 刷新移除之前的勾选，避免把首轮复测选项误认为是新导入题目。
  await t.eval('location.reload()').catch(()=>{})
  await sleep(1400)
  /** previewPack 无参数，使用页面示例生成浏览器本地文件，返回预览完成信号。无法选择文件或展示结果时失败。 */
  async function previewPack() {
    await click('批量导入题目')
    await t.eval(`(() => {
      const input = document.querySelector('input[type=file][aria-label="选择 JSON 题包"]')
      const raw = document.querySelector('a[download="practice-exercises.json"]').href.split(',')[1]
      const files = new DataTransfer()
      files.items.add(new File([decodeURIComponent(raw)], 'sample.json', {type: 'application/json'}))
      input.files = files.files
      input.dispatchEvent(new Event('change', {bubbles:true}))
    })()`)
    await click('预览题包')
    await check("document.body.innerText.includes('共 2 题')")
  }
  await previewPack()
  await click('取消导入')
  await check("!document.body.innerText.includes('下列哪个数是偶数')")
  await previewPack()
  await click('确认导入 2 题')
  await click('加入本次组卷')
  await check("document.body.innerText.includes('开始训练 · 2 题') && document.body.innerText.includes('一周有几天')")
  await previewPack()
  await check("document.body.innerText.includes('已选 0 题') && document.body.innerText.includes('内容重复，跳过')")
  await click('取消导入')
  await click('开始训练 · 2 题')
  await check("document.body.innerText.includes('下列哪个数是偶数') && !document.body.innerText.includes('余数为 0')")
  await click('保存并暂停')
  // 先撤销再刷新。通过选题标签判断可见性，避免把导入历史中仍然可核对的题面算成可选题。
  await check("[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.includes('导入记录与撤销'))return false;s.click();return true})")
  await check("[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.includes('已导入 · 2 题'))return false;s.click();return true})")
  await click('撤销这批导入')
  await check("document.body.innerText.includes('已撤销 · 2 题') && ![...document.querySelectorAll('label')].some(l=>l.textContent.includes('一周有几天'))")
  await t.eval('location.reload()').catch(()=>{})
  await sleep(1400)
  await check("[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.includes('导入记录与撤销'))return false;s.click();return true})")
  await check("[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.includes('已撤销 · 2 题'))return false;s.click();return true})")
  await click('恢复这批题目')
  await check("[...document.querySelectorAll('label')].some(l=>l.textContent.includes('一周有几天'))")
  console.log('通过题包预览、取消、导入、重复识别、按文件顺序组卷、撤销与刷新恢复')
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
