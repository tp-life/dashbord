#!/usr/bin/env node
/** 实验室分批开放验收。默认只验证编辑器。--images 在已预置镜像的本机执行九种示例与单测，
 * --workshop 单独启用项目实战验证固定入口。两种运行模式都不能将环境不可用报告为通过。
 */
import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { tmpdir } from 'node:os'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-toolchains-'))
const children = []
const workshop = process.argv.includes('--workshop')
const images = process.argv.includes('--images')
const desktop = process.argv.includes('--desktop')
const editor = 'document.querySelector("[aria-label=实验源码]")'
const desktopSize = { width: 1440, height: 960 }
const mobileSize = { width: 390, height: 844 }
const samples = [
  ['Go', 'package main\n\n// 示例入口，无参数、返回值和外部依赖。\nfunc main(){println(5)}', 'func main() {'],
  ['Python', 'total=1+2', 'total = 1 + 2'],
  ['JavaScript', 'const x=1+2', 'const x = 1 + 2'],
  ['TypeScript', 'const x:number=1', 'const x: number = 1'],
  ['Java', '// 核对字段缩进。\nclass Main{int value=1;}', 'int value = 1;'],
  ['C++', '#include "z.h"\n#include "a.h"\nint value=1;', 'int value = 1;'],
  ['Rust', '// 验证局部声明，无参数、返回值或外部访问。\nfn main(){let value=1;}', 'let value = 1;'],
  ['SQL', "select 'x + y' as msg from lab_lines where line_no=1;", 'line_no = 1'],
  ['Shell', 'if [[ "$x" ]];then echo "a  b";fi', 'then echo "a  b"; fi'],
]
try {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root,'data'), children, {
    DASHBORD_PRACTICE_DISABLED: workshop ? 'lab' : 'workshop',
  })
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable',root,children,['--disable-extensions','--disable-gpu','--use-mock-keychain','--disable-background-networking','--disable-renderer-backgrounding','--disable-background-timer-throttling'])
  assert.equal((await app.api('PUT','/api/features/practice',{enabled:true})).status,200)
  const url = app.base + '/#practice/' + (workshop ? 'workshop' : 'lab')
  const tab = await browser.tab(url, { ...(desktop ? desktopSize : mobileSize), wait: 1100 })

  /** check 接收表达式 expr（字符串）和可选时限 ms，等待真实页面状态，无返回内容。超时输出临时页面诊断。 */
  async function check(expr, ms = 10000) {
    if (await tab.until(expr,ms) !== true) {
      assert.fail([expr, ...browser.errors, await tab.eval('document.body.innerText.slice(-1400)')].join('\n'))
    }
  }
  /** click 接收按钮文字 label（字符串），仅在可操作时点击一次。返回完成信号，未找到控件时中止。 */
  async function click(label) {
    await check('Array.from(document.querySelectorAll("button")).some(b=>{if(!b.getClientRects().length||b.matches(":disabled")||b.innerText.trim()!==' +
      JSON.stringify(label) + ')return false;b.click();return true})')
  }
  /** fill 接收字段标签 label 与新文本 value，覆盖临时浏览器输入。缺少字段时失败，不触及已有用户数据。 */
  async function fill(label, value) {
    const field = 'document.querySelector("[aria-label=' + label + ']")'
    await check('!!' + field)
    await tab.eval('(()=>{const el=' + field + ';el.focus();el.select()})()')
    await tab.type(value)
    await check(field + '.value===' + JSON.stringify(value))
  }
  await check('!!'+editor)
  if (images || workshop) {
    // 旁路记录真实响应，只读当前临时服务的运行请求；不改写环境探测、授权或成绩。
    await tab.eval(`(()=>{
      const send=window.fetch.bind(window)
      window.fetch=async(url,opts)=>{
        const r=await send(url,opts)
        if(String(url?.url||url).endsWith('/practice/lab/run')){
          window.lastRun={body:JSON.parse(opts.body),status:r.status,result:await r.clone().json()}
        }
        return r
      }
    })()`)
    const directory = (await app.api('GET','/api/practice/lab')).json
    const expected = workshop ? 1 : 9
    assert.equal(directory.tools.filter(t=>t.version).length, expected, JSON.stringify(directory.tools))
    /** execute 接收预期状态 status 和用例数 count，返回此次真实的运行请求体。失败时报告服务端回执，拒绝历史成绩兜底。 */
    async function execute(status,count) {
      await tab.eval('window.lastRun=null')
      await click('运行全部用例')
      await check('!!window.lastRun',100000)
      const receipt = await tab.eval('window.lastRun')
      const result=receipt.result
      assert.equal(receipt.status,200,JSON.stringify(result))
      assert.equal(result.evidence.status,status,JSON.stringify(result))
      assert.equal(result.evidence.total,count)
      if(status==='passed')assert.equal(result.evidence.passed,count)
      if(!workshop)assert.equal(result.unit?.Status,'')
      assert.ok(result.token && result.peak_kib > 0)
      await check("document.body.innerText.includes('附上当前运行摘要')")
      console.log(receipt.body.source.language,receipt.body.work || '',result.evidence.status,result.evidence.runner,result.peak_kib,'KiB')
      return receipt.body
    }
    /** history 无参数，按本次工作区标识重读临时项目，返回服务端计算的记录与当前版本。缺项或分支异常中止验收。 */
    async function history() {
      const current = (await app.api('GET','/api/practice/lab')).json
      assert.equal(current.scope,directory.scope)
      assert.equal(current.items.length,1)
      const project = current.items[0].project
      const response = await app.api('GET','/api/practice/lab?project='+encodeURIComponent(project),undefined,{'X-Practice-Scope':directory.scope})
      assert.equal(response.status,200)
      const data = response.json
      assert.equal(data.missing,false)
      assert.equal(data.heads.length,1)
      const head = data.rows.find(row=>row.id===data.heads[0])
      assert.ok(head)
      return { ...data, head }
    }
    if (workshop) {
      // 阶段均在保存成功后切换，理论上无需抛弃草稿。出现意外确认框时拒绝并报告，避免无头浏览器一直等待。
      await tab.eval("window.confirmations=[];window.confirm=message=>{window.confirmations.push(message);return false};true")
      const reference = readFileSync(new URL('../modules/practice/infrastructure/testdata/cache_reference.go', import.meta.url),'utf8')
      await fill('实验源码',reference)
      const course=(await app.api('GET','/api/practice/lab/cache',undefined,{'X-Practice-Scope':directory.scope})).json
      assert.equal(course.stages.length,8)
      let seq=0
      // 八个阶段逐一运行并核对模式隔离。只比较界面展示的当前模式，不能将历史通过当成后来版本的成绩。
      for (const mode of ['教程','挑战','独立']) {
        await click(mode+'模式')
        await check("document.body.innerText.includes('已验收 0 / 8 个阶段')")
        for (const [i,stage] of course.stages.entries()) {
          console.log('开始核对',mode,i+1,stage.title)
          await click((i+1)+' · '+stage.title)
          assert.deepEqual(await tab.eval('window.confirmations'),[])
          await check("document.querySelector('button[aria-current=step]')?.innerText.trim()==="+JSON.stringify((i+1)+' · '+stage.title))
          await fill('评阅笔记','核对并发增量与快照')
          await fill('阶段复盘','逐步验证当前契约')
          const body=await execute('passed',i+1)
          assert.deepEqual(body.work,{version:1,stage:i+1,mode})
          await click('保存版本')
          await check("document.body.innerText.includes('已保存第 "+(++seq)+" 版') && document.body.innerText.includes('本阶段已验收')")
          await check("document.body.innerText.includes('已验收 "+(i+1)+" / 8 个阶段')")
        }
      }
      const broken=reference.replace('return r.Value, true','return r.Value, false')
      assert.notEqual(broken,reference)
      await fill('实验源码',broken)
      await execute('failed',8)
      await click('保存版本')
      await check("document.body.innerText.includes('已保存第 25 版') && document.body.innerText.includes('已验收 7 / 8 个阶段')")
      const saved = await history()
      assert.equal(saved.rows.length,25)
      assert.equal(saved.accepted.length,24)
      assert.equal(saved.head.evidence.status,'failed')
      assert.ok(!saved.accepted.includes(saved.head.id))
      assert.equal(saved.head.work.reflection,'逐步验证当前契约')
      console.log('仅开放实战时三档各八阶段通过，追加失败修订后独立模式显示七阶段')
    } else {
      for (const [name] of samples) {
        await click(name)
        await click('添加单测模板')
        await execute('passed',2)
        await click('保存版本')
        await check("document.body.innerText.includes('含本次验证摘要')")
      }
      // 等真实运行请求发出后立即编辑，既要保留迟到结果供查看，也要阻止将其附在新版本上。
      await tab.eval('window.lastRun=null')
      await click('运行全部用例')
      await fill('实验源码','# 本次只保存编辑，不沿用上一运行结果')
      await check("!!window.lastRun && document.body.innerText.includes('结果只保留在运行历史中')",100000)
      await check("!document.body.innerText.includes('附上当前运行摘要')")
      await click('保存版本')
      await check("document.body.innerText.includes('未附运行成绩')")
      const saved = await history()
      assert.equal(saved.rows.length,10)
      assert.equal(saved.head.evidence,undefined)
      assert.equal(new Set(saved.rows.filter(row=>row.evidence?.status==='passed').map(row=>row.source.language)).size,9)
      console.log('迟到运行结果未附在修改后的文件上')
    }
  } else {
    // 每种语言都先撤销整理再保存，避免丢弃草稿的确认弹窗影响下一种语言。
    for (const [name,source,fragment] of samples) {
      await click(name)
      await fill('实验源码',source)
      await click('格式化 '+name)
      await check(editor+'.value.includes('+JSON.stringify(fragment)+')')
      const formatted = await tab.eval(editor+'.value')
      if (name==='C++') assert.ok(formatted.startsWith('#include "z.h"\n#include "a.h"'))
      if (name==='SQL') assert.ok(formatted.includes("'x + y'"))
      await click('撤销整理')
      await check(editor+'.value==='+JSON.stringify(source))
      await click('保存版本')
      await check("document.body.innerText.includes('未附运行成绩')")
      console.log(name,'格式化与撤销通过')
    }
    await fill('实验源码','if true; then')
    await click('格式化 Shell')
    await check("Array.from(document.querySelectorAll('button')).some(b=>b.innerText==='格式化 Shell'&&!b.disabled)")
    await check(editor+".value==='if true; then'&&!document.body.innerText.includes('撤销整理')")
    assert.equal(await tab.eval('document.documentElement.scrollWidth<=innerWidth'),true)
    console.log('语法错误保留原稿通过')
    await click('保存版本')
    await check("document.body.innerText.includes('已保存第 10 版')")
    await click('Go')
    await fill('实验源码',samples[0][1])
    // 暂留真实格式化回执，控制到达顺序。后续手动编辑须优先于已经发出的旧请求。
    await tab.eval(`(()=>{
      const send=window.fetch.bind(window)
      window.fetch=async(url,opts)=>{
        const r=await send(url,opts)
        if(String(url?.url||url).endsWith('/practice/problems/lab/format') && r.ok){
          window.fetch=send
          await new Promise(resolve=>{window.resumeFormat=resolve})
          window.releasedFormat=true
        }
        return r
      }
    })()`)
    await click('格式化 Go')
    await check('!!window.resumeFormat')
    const revised = samples[0][1].replace('println(5)','println(9)')
    await fill('实验源码',revised)
    await tab.eval('window.resumeFormat()')
    await check('window.releasedFormat === true')
    // 给渲染和异步响应留出两个绘制周期，再检查编辑内容与撤销栈。
    await tab.eval('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true))))')
    await check(editor+'.value==='+JSON.stringify(revised)+"&&!document.body.innerText.includes('撤销整理')")
    console.log('迟到的格式化结果未覆盖后续编辑')
  }
  browser.close()
} finally {
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
