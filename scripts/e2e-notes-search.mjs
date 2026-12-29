#!/usr/bin/env node
/**
 * 生产构建端到端验收。默认采集万篇库目录、打开、输入、查询及十万篇库查询各 100 次。
 * 每次在全新临时工作区由笔记模块的测试夹具造数，不接触日常数据库。设置 NOTES_SMOKE=1 可快速检查定位与交互。
 * 目录首屏从进入笔记到可点击测量，普通页从点击到可输入测量，检索包含防抖，输入覆盖下一帧合成。
 */
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir, cpus, totalmem, platform, release } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord, startChrome, sleep } from './lib/e2e-harness.mjs'

const smoke = process.env.NOTES_SMOKE === '1'
const runs = smoke ? 3 : 100
// 单场景用于隔离浏览器资源，默认仍执行所有项目。失败不能减少每项的样本量。
const scenario = process.env.NOTES_SCENARIO || 'all'
assert.ok(['all', 'editor', 'search', 'directory', 'large'].includes(scenario))
// 正式验收各场景独占浏览器和新建库，避免连续打开数百个标签后进程回收干扰下一项数据。
// 子进程任意阶段失败均使整轮失败。冒烟运行只需短流程，因此在单个实例中校验整个交互链路。
if (scenario === 'all' && !smoke) {
  for (const name of ['directory', 'editor', 'search', 'large']) {
    execFileSync(process.execPath, [fileURLToPath(import.meta.url)], { env: { ...process.env, NOTES_SCENARIO: name }, stdio: 'inherit' })
  }
  process.exit(0)
}
const work = mkdtempSync(join(tmpdir(), 'notes-search-'))
const children = []
const browser = process.env.CHROME || (platform() === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome
try {
  const server = await startDashbord(resolve(process.env.DASHBORD_BIN || 'bin/dashbord'), work, children)
  console.log(JSON.stringify({ cpu: cpus()[0].model, ram: totalmem(), os: platform() + ' ' + release(), runs, smoke }))
  const body = '正文段落与检索性能验证。'.repeat(70) + '\n\n' + '测试段落。\n\n'.repeat(42)
  let cursor = 0
  /** 将数据量扩至 n（整数），返回完成的 Promise。并发限制为 4，HTTP 失败则整轮失败，禁止把空库误记为成功。 */
  async function seed(n) {
    if (!smoke) {
      writeFileSync(join(work, '.notes-search-fixture'), 'notes-search')
      execFileSync('go', ['test', './modules/notes', '-run', '^TestPhase2SeedWorkspace$', '-count=1'], { env: { ...process.env, NOTES_BROWSER_FIXTURE: work, NOTES_TARGET_SIZE: String(n) }, stdio: 'inherit' })
      cursor = n
    }
    await Promise.all(Array.from({ length: 4 }, async () => {
      while (cursor < n) {
        const index = cursor++
        const result = await server.api('POST', '/api/notes', { title: '预算草案 ' + index, content: body + '复盘定位' + index + '结束' })
        assert.ok(result.json?.id, result.text)
      }
    }))
    const start = performance.now()
    const index = await server.api('POST', '/api/notes/query/rebuild', {})
    assert.ok(index.json?.ready, index.text)
    console.log(JSON.stringify({ n, indexBuildMs: performance.now() - start }))
  }
  /** 将名为 label 的毫秒数数组 values 按最近秩报告 P95。样本数量不足或出现错误即失败。 */
  function report(label, values) {
    assert.equal(values.length, runs)
    assert.ok(values.every((value) => Number.isFinite(value) && value > 0), JSON.stringify(values))
    const ordered = [...values].sort((a, b) => a - b)
    console.log(JSON.stringify({ label, n: cursor, runs, p95Ms: ordered[Math.ceil(runs * 0.95) - 1], firstMs: values[0], maxMs: ordered.at(-1) }))
  }
  /** 在页面 tab 中执行异步表达式 source 并读取单次计时。等待条件和双帧渲染均使用浏览器时钟，超时返回错误。 */
  async function measure(tab, source) {
    const result = await tab.eval(`(async () => {
      const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
      const wait = async (fn) => {
        const deadline = performance.now()+12000
        while(!fn()) { if(performance.now()>deadline) throw new Error('等待超时 ' + document.body.innerText.slice(0,320)); await frame() }
        await frame(); await frame()
      }
      const started = performance.now()
      ${source}
      return performance.now()-started
    })()`)
    assert.equal(typeof result, 'number', JSON.stringify(result))
    return result
  }
  const firstSize = smoke ? 130 : scenario === 'large' ? 100000 : 10000
  await seed(firstSize)
  // 十万篇夹具和索引可能超过 CDP 的空闲超时，造数结束后再打开浏览器并建立会话。
  chrome = await startChrome(browser, work, children, ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'])
  const ready = 'document.querySelector("input[aria-label=搜索笔记]")'
  const directories = [], opens = [], edits = []
  // 每轮使用独立标签载入生产包，避免重载与上一轮 CDP 异步表达式竞争同一个执行上下文。
  // 冷启动首轮和后续缓存轮次单列。目录测量期间没有编辑器、输入法和未完成的自动保存。
  if (scenario === 'all' || scenario === 'directory') {
    for (let i = 0; i < runs; i++) {
      const directoryTab = await chrome.tab(server.base + '/#notes/', { wait: 40 })
      try {
        const directoryTime = await directoryTab.eval(`(async () => {
          while (!document.querySelector('[draggable=true] a[href^="#notes/"]')?.checkVisibility()) {
            if (performance.now() > 12000) throw new Error('目录未就绪')
            await new Promise(resolve => requestAnimationFrame(resolve))
          }
          await new Promise(resolve => requestAnimationFrame(resolve))
          return performance.now()
        })()`)
        assert.equal(typeof directoryTime, 'number', JSON.stringify(directoryTime))
        directories.push(directoryTime)
        if (i % 20 === 0) console.log('目录轮次', i + 1)
      } finally { await directoryTab.close() }
    }
    report('directory', directories)
  }
  const tab = await chrome.tab(server.base + '/#notes/', { wait: 600 })
  assert.equal(await tab.until('!!' + ready, 15000), true)
  console.log(await tab.eval('navigator.userAgent'))
  if (scenario === 'all' || scenario === 'editor') {
    // 正常使用时已进入目录，点击不同页面后立刻输入并撤销。每次都先回到总览，验证编辑器确实卸载。
    for (let i = 0; i < runs; i++) {
      if (i % 20 === 0 || process.env.NOTES_TRACE) console.log('编辑轮次', i + 1)
      opens.push(await measure(tab, `
        while(!document.querySelector('[draggable=true] a[href^="#notes/"]')) {
          if(performance.now()-started>12000) throw new Error('目录项目在刷新后丢失')
          await frame()
        }
        const rows = [...document.querySelectorAll('[draggable=true] a[href^="#notes/"]')].filter(a => a.getBoundingClientRect().bottom < innerHeight)
        rows[${i} % rows.length].click()
        await wait(()=>document.querySelector('.ProseMirror[contenteditable=true]')?.innerText.includes('复盘定位'))
      `))
      if (process.env.NOTES_TRACE) console.log('已打开', opens.at(-1))
      edits.push(await measure(tab, `
        const el=document.querySelector('.ProseMirror[contenteditable=true]')
        el.focus(); getSelection().collapse(el.querySelector('p').firstChild,0)
        document.execCommand('insertText',false,'测')
        await wait(()=>el.innerText.startsWith('测'))
        document.execCommand('undo')
      `))
      if (process.env.NOTES_TRACE) console.log('已编辑', edits.at(-1))
      await tab.eval("location.hash='#notes/'")
      assert.equal(await tab.eval(`(async () => {
        const start = performance.now()
        while (document.querySelector('.ProseMirror')) {
          if (performance.now() - start > 12000) return false
          await new Promise(resolve => requestAnimationFrame(resolve))
        }
        return true
      })()`), true)
    }
    report('open', opens)
    report('input', edits)
  }
  if (scenario === 'all' || scenario === 'search' || scenario === 'large') {
    // 每次输入不同的短语。必须在可见链接中看到完整上下文，旧响应和空结果都不能计作成功。
    const times = []
    const base = scenario === 'large' ? 90000 : 0
    for (let i = 0; i < runs; i++) {
      const needle = '复盘定位' + (base + i) + '结束'
      times.push(await measure(tab, `
        const input = ${ready}
        const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set
        set.call(input,${JSON.stringify(needle)})
        input.dispatchEvent(new Event('input',{bubbles:true}))
        await wait(()=>[...document.querySelectorAll('a[href^="#notes/"]')].some(a=>a.innerText.includes(${JSON.stringify(needle)}) && a.checkVisibility()))
      `))
    }
    report('search', times)
    const last = '复盘定位' + (base + runs - 1) + '结束'
    await tab.eval(`[...document.querySelectorAll('a[href^="#notes/"]')].find(a=>a.innerText.includes('${last}')).click()`)
    assert.equal(await tab.until(`[...document.querySelectorAll('.note-prose p')].some(p=>p.innerText.includes('${last}') && p.getBoundingClientRect().top<innerHeight && p.getBoundingClientRect().bottom>0)`), true)
  }
  await tab.close()
  assert.deepEqual(chrome.errors, [])
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(work, { recursive: true, force: true })
}
