#!/usr/bin/env node
// 临时工作区验收资料交换。只使用人工构造的文本与本次创建的资料，结束后关闭进程并清理任务和浏览器配置。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-exchange-'))
const children = []
/** verify 无参数，异步验证书目分享、列映射、合并与撤销。任意接口、可见操作或内容隔离断言失败则抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const id = randomUUID()
  const created = await app.api('POST', '/api/practice/materials', { id, material:id, value: { title:'并发参考', subject:'', source:{format:'markdown',edition:'内部版',anchor:'内部章节'}, progress:{state:'reading',resume:'私人停点'} } })
  assert.equal(created.status,200,created.text)
  const tab = await browser.tab(app.base + '/#practice/materials', { width:390,height:844,wait:1200 })
  /** check 接收浏览器表达式，返回异步等待结果。失败附上临时页面文字，便于定位不可用的控件。 */
  async function check(expr) {
    assert.equal(await tab.until(expr,9000),true,expr + '\n' + await tab.eval('document.body.innerText.slice(-1300)'))
  }
  /** click 接收按钮文本，异步点击首个可见且可用的匹配项。找不到控件时报错。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(140)
  }
  /** fill 接收控件名称与新值，返回异步输入任务，持续使用浏览器输入事件，控件未渲染时失败。 */
  async function fill(name, value) {
    const selector = JSON.stringify('[aria-label="' + name + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.focus();el.select()})()`)
    await tab.type(value)
  }

  await check("!!document.querySelector('[aria-label=\"加入路线 并发参考\"]')")
  await tab.eval("document.querySelector('[aria-label=\"加入路线 并发参考\"]').click()")
  await click('导出所选资料')
  await click('生成导出预览')
  await check("!!document.querySelector('[aria-label=资料导出内容]')")
  const original = await tab.eval("document.querySelector('[aria-label=资料导出内容]').value")
  assert.equal(JSON.parse(original).items.length,1)
  assert.doesNotMatch(original,/内部版|内部章节|私人停点/)
  await tab.eval("document.querySelector('[aria-label=\"分享定位 并发参考\"]').click()")
  await click('生成导出预览')
  await check("document.querySelector('[aria-label=资料导出内容]')?.value.includes('内部章节')")
  assert.equal(await tab.eval("document.querySelector('[aria-label=资料导出内容]').value.includes('私人停点')"),false)
  await click('返回资料库')
  await click('导入资料包')
  await fill('资料包文本', original)
  await click('预检资料包')
  await check("document.body.innerText.includes('相同书目 1') && document.body.innerText.includes('将写入 0 项')")
  await click('返回资料库')
  await click('导入资料包')
  /** choose 接收选择框可访问名称与选项值，异步提交真实变更。找不到控件时抛出浏览器错误。 */
  async function choose(name,value) {
    await tab.eval(`(()=>{const s=document.querySelector('[aria-label="'+${JSON.stringify(name)}+'"]');s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}))})()`)
  }
  // 直接使用工作台正式导出的空授权工作簿模拟文件选择。浏览器须上传原始字节，不能将二进制按文本损坏。
  const workbook = await app.api('POST','/api/practice/materials/exchange',{action:'export',format:'xlsx',scope:[{material:id,heads:[id]}]})
  assert.equal(workbook.status,200)
  await tab.eval(`(()=>{
    const input=document.querySelector('[aria-label=选择资料包]')
    const files=new DataTransfer()
    files.items.add(new File([Uint8Array.from(atob(${JSON.stringify(workbook.json.document)}), c=>c.charCodeAt(0))],'books.xlsx'))
    input.files=files.files;input.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
  await check("document.body.innerText.includes('已选择工作簿')")
  await click('预检资料包')
  await check("document.body.innerText.includes('相同书目 1') && document.body.innerText.includes('将写入 0 项')")
  await choose('资料交换格式','md')
  await fill('资料包文本','| title | subject | format |\n| --- | --- | --- |\n| 算法课 | Go | book |')
  await click('预检资料包')
  await check("document.body.innerText.includes('新增 1') && document.body.innerText.includes('将写入 1 项')")
  // 模拟用户换选错误文件，先前已通过预检的文档不能再被确认写入。
  await tab.eval(`(()=>{
    const input=document.querySelector('[aria-label=选择资料包]')
    const files=new DataTransfer()
    files.items.add(new File(['invalid'],'wrong.zip'))
    input.files=files.files;input.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
  await check("document.body.innerText.includes('请选择 1 MiB') && !document.body.innerText.includes('确认导入资料')")
  await choose('资料交换格式','csv')
  const csv = '书名,subject,format,tags,ignored\n并发参考,Go,markdown,通道,去除私有列\n内存模型,Go,book,基础,去除私有列\n内存模型,Go,book,基础,去除私有列'
  await fill('资料包文本',csv)
  await click('预检资料包')
  await check("document.body.innerText.includes('无法映射 3')")
  await choose('映射名称','0')
  await click('预检资料包')
  await check("document.body.innerText.includes('新增 1') && document.body.innerText.includes('可能冲突 1') && document.body.innerText.includes('重复项 1')")
  await choose('第 1 项导入方式',id)
  await check("document.body.innerText.includes('将写入 2 项') && document.body.innerText.includes('将补入') && document.documentElement.scrollWidth<=390")
  await click('确认导入资料')
  await check("document.body.innerText.includes('资料导入成功')")
  await click('查看本次导入')
  await check("document.body.innerText.includes('已找到 2 / 2 份') && document.body.innerText.includes('内存模型')")
  await click('查看全部资料')
  /** shelf 无参数，异步读取独立工作区中的书目列表。异常响应直接触发断言失败。 */
  async function shelf() {return (await app.api('GET','/api/practice/materials')).json.items}
  const after = await shelf()
  assert.equal(after.length,2)
  assert.doesNotMatch(JSON.stringify(after),/去除私有列/)
  const merged = after.find(row=>row.material===id).value
  assert.equal(merged.subject,'Go')
  assert.equal(merged.progress.resume,'私人停点')
  assert.deepEqual(merged.tags,['通道'])
  await click('资料导入记录')
  await click('撤销这批资料')
  await click('确认撤销导入')
  await check("document.body.innerText.includes('已撤销导入')")
  await click('查看这批资料')
  await check("document.body.innerText.includes('已找到 2 / 2 份') && document.body.innerText.includes('查看与恢复资料')")
  await click('查看全部资料')
  await tab.reload(800)
  const undone = await shelf()
  assert.equal(undone.find(r=>r.material!==id).status,'removed')
  assert.equal(undone.find(r=>r.material===id).value.subject,'')
  assert.deepEqual(undone.find(r=>r.material===id).value.tags,[])
  console.log('通过手机分享范围、JSON 往返、Excel 文件选择、Markdown 预检、换错文件清空选择、CSV 映射、逐项合并、忽略重复项和整批撤销')
  browser.close()
}
try { await verify() } finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
