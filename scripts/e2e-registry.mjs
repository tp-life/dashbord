#!/usr/bin/env node
// Browser end-to-end check of the service-registry rework (docs/plans/service-registry-architecture.md
// Phase 1, notes ↔ rss): modules reach each other only through capabilities and slots.
//
//  - rss verifies push-feed tokens with the kernel token service (host.Context.Tokens);
//  - rss saves an article as a note through notes.create.v1 (backend);
//  - 笔记's slash menu shows 阅读's article references (notes.editor.slash), they insert into the note,
//    and they disappear when 阅读 is switched off;
//  - 阅读's "引用到笔记" opens 笔记's own picker (frontend capability notes.pick_and_append.v1).
//
//   node scripts/e2e-registry.mjs [--bin bin/dashbord] [--chrome google-chrome-stable] [--projects-only]

import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`)
  return i > 0 ? process.argv[i + 1] : def
}
const BIN = resolve(arg('bin', 'bin/dashbord'))
const CHROME = arg('chrome', process.env.CHROME || 'google-chrome-stable')
const work = mkdtempSync(join(tmpdir(), 'dashbord-e2e-registry-'))
const children = []
let failures = 0
let total = 0

// Frontend capabilities that replaced web/src/integrations wiring (docs/plans/service-registry-execution.md Phase 6 B2).
const PHASE6_FRONTEND_CAPS = [
  'projects.mark_deployable.v1',
  'deploy.open_hosts.v1',
  'frp.quick_expose.v1',
  'codelab.list_repos.v1',
  'practice.generate_cards.v1',
  'assets.save_from_collect.v1',
  'rss.open_article.v1',
  'rss.study_collect_item.v1',
  'rss.open_collect_book.v1',
  'rss.reader_prefs.v1',
  'collect.open_item.v1',
  'collect.lookup_rss.v1',
  'collect.toggle_rss_article.v1',
  'collect.save_excerpt.v1',
]

function check(name, ok, got) {
  total++
  if (ok) console.log(`ok    ${name}`)
  else {
    failures++
    console.log(`FAIL  ${name}`, got === undefined ? '' : JSON.stringify(got))
  }
}

const SLASH_OPTIONS = `[...document.querySelectorAll('[role=listbox] [role=option]')].map(o=>o.textContent)`
const clickOption = (text) => `(()=>{const o=[...document.querySelectorAll('[role=option]')].find(o=>o.textContent.includes(${JSON.stringify(text)})); if(!o) return false; o.click(); return true})()`
const clickText = (text) => `(()=>{const b=[...document.querySelectorAll('button')].find(b=>b.textContent.includes(${JSON.stringify(text)})); if(!b) return false; b.click(); return true})()`
/** Puts the caret at the end of the note editor. */
const FOCUS_EDITOR = `(()=>{const e=document.querySelector('.note-prose'); if(!e) return false; e.focus(); const r=document.createRange(); r.selectNodeContents(e); r.collapse(false); const s=getSelection(); s.removeAllRanges(); s.addRange(r); return true})()`

async function main() {
  const A = await startDashbord(BIN, join(work, 'A'), children)
  const chrome = await startChrome(CHROME, work, children)
  try {
    for (const f of (await A.api('GET', '/api/features')).json) if (!f.enabled && !f.locked) await A.api('PUT', `/api/features/${f.id}`, { enabled: true })

    // 单独运行项目场景仍使用相同的功能开关和浏览器错误检查，便于整阶段编译后复用程序。
    if (process.argv.includes('--projects-only')) {
      await checkProjectPanels()
      await checkProjectSections()
      check('no console errors or uncaught exceptions', chrome.errors.length === 0, chrome.errors)
      return
    }

    // ---------------------------------------------------------------- backend: tokens + notes.create.v1
    const feed = await A.api('POST', '/api/rss/feeds', { kind: 'push', url: 'e2e-registry', title: 'E2E 推送' })
    check('rss creates a push feed', feed.status === 200, feed.text)
    const tok = await A.api('POST', '/api/api-tokens', { name: 'e2e', scopes: ['inbound:e2e-registry'] })
    check('token with the push scope', tok.status === 200 && tok.json?.secret, tok.text)
    const push = (bearer, body) => A.api('POST', '/api/inbound/v1/feeds/e2e-registry/items', body, { Authorization: `Bearer ${bearer}` })
    const item = { external_id: 'e1', title: '契约之路', url: 'https://example.com/e1', content: '模块只经**契约**通信，彼此不直接引用。\n\n第二段落。' }
    check('bogus token is rejected (401)', (await push('dbt_bogus', item)).status === 401)
    const pushed = await push(tok.json.secret, item)
    check('scoped token pushes an article (kernel token service)', pushed.status === 200, pushed.text)
    const articleId = pushed.json?.results?.[0]?.id
    const toNote = await A.api('POST', `/api/rss/articles/${articleId}/to-note`, {})
    check('rss → notes.create.v1 saves the article as a note', toNote.status === 200 && toNote.json?.id, toNote.text)
    const saved = (await A.api('GET', `/api/notes/${toNote.json?.id}`)).json
    check('the note carries the article body and source', saved?.title === '契约之路' && saved?.content?.includes('**契约**') && saved?.content?.includes('example.com/e1'), saved)

    // ---------------------------------------------------------------- notes.editor.slash ← rss
    const note = (await A.api('POST', '/api/notes', { title: 'e2e 斜杠' })).json
    const t = await chrome.tab(`${A.base}/#notes/${note.id}`, { wait: 4500 })
    check('note editor renders', (await t.until(`!!document.querySelector('.note-prose')`, 8000)) === true)
    await t.eval(FOCUS_EDITOR)
    await t.type('/')
    await t.type('引用文')
    const opts = await t.until(`(${SLASH_OPTIONS}).join('|') || ''`, 4000)
    check('slash menu lists 阅读\'s 引用文章 (notes.editor.slash)', String(opts).includes('引用文章'), opts)
    await t.key('Enter', 900)
    check('the article picker opens at the caret', (await t.until(`!!document.querySelector('input[placeholder="搜索阅读里的文章…"]')`, 4000)) === true)
    check('the picker lists the pushed article', (await t.until(clickOption('契约之路'), 5000)) === true)
    let content = ''
    for (let i = 0; i < 40 && !content.includes('example.com/e1'); i++) {
      await sleep(250)
      content = (await A.api('GET', `/api/notes/${note.id}`)).json?.content || ''
    }
    check('the quote card is inserted and saved into the note', content.includes('example.com/e1') && content.includes('契约之路'), content)

    // ---------------------------------------------------------------- notes.pick_and_append.v1 ← rss
    const r = await chrome.tab(`${A.base}/#rss/all/${articleId}`, { wait: 4500 })
    const selected = await r.until(
      `(()=>{const body=document.querySelector('.rss-prose'); if(!body) return false; const w=document.createTreeWalker(body, NodeFilter.SHOW_TEXT); let n; while((n=w.nextNode())) { if(n.textContent.includes('彼此不直接引用')) { const rg=document.createRange(); const i=n.textContent.indexOf('彼此'); rg.setStart(n,i); rg.setEnd(n,i+7); const s=getSelection(); s.removeAllRanges(); s.addRange(rg); n.parentElement.dispatchEvent(new PointerEvent('pointerup',{bubbles:true})); return true } } return false})()`,
      8000,
    )
    check('article body renders in the reader', selected === true)
    check('selection toolbar offers 引用到笔记', (await r.until(clickText('引用到笔记'), 4000)) === true)
    check('笔记\'s own picker opens (frontend capability)', (await r.until(`!!document.querySelector('input[placeholder="搜索笔记…"]')`, 4000)) === true)
    const before = ((await A.api('GET', '/api/notes')).json?.notes || []).filter((n) => n.title === '契约之路').length
    check('the picker offers a new note titled after the article', (await r.until(clickText('新建笔记「契约之路」'), 4000)) === true)
    let after = before
    for (let i = 0; i < 20 && after === before; i++) {
      await sleep(250)
      after = ((await A.api('GET', '/api/notes')).json?.notes || []).filter((n) => n.title === '契约之路').length
    }
    check('the quote lands in a new note', after === before + 1, { before, after })
    check('the picker closes after picking', (await r.until(`!document.querySelector('input[placeholder="搜索笔记…"]')`, 3000)) === true)

    // ---------------------------------------------------------------- rss off → its slash items go
    await A.api('PUT', '/api/features/rss', { enabled: false })
    await t.reload(4500)
    await t.until(`!!document.querySelector('.note-prose')`, 8000)
    await t.eval(FOCUS_EDITOR)
    await t.type('/')
    await t.type('引用文')
    await sleep(600)
    const off = (await t.eval(SLASH_OPTIONS)) || []
    check('with 阅读 off the slash menu has no 引用文章', !off.join('|').includes('引用文章'), off)

    // ---------------------------------------------------------------- notes.content.block: round trips, lossless when off
    // Blocks other modules contribute (收藏 / 行情 / 警示), a plugin block of a plugin that is not installed and a block
    // type nobody contributes must come back byte for byte after an edit, also while their modules (收藏, 行情) are off.
    const cres = await A.api('POST', '/api/collect/items', { kind: 'text', content: '契约摘抄一则', source: 'manual', source_label: 'e2e', allow_dup: true })
    const ci = cres.json?.item
    const wr = (await A.api('POST', '/api/warnings', { text: '不要跨模块直接导入', level: 'warning' })).json
    check('collect item and warning for the block note', !!ci?.id && !!wr?.id, { collect: cres.text, wr })
    const blocksMd = (tail) =>
      [
        '开头段落',
        `<div data-collect="${ci?.id}"></div>`,
        '<div data-market="cn:sh600519" data-period="1d"></div>',
        `<div data-warning="${wr?.id}"></div>`,
        '<div data-plugin-block="e2e-plugin:card" data-ref="r1"></div>',
        '<div data-future-block="x1" data-extra="a&amp;b"></div>',
        '<div data-calendar="week"></div>',
        `结尾段落${tail}`,
      ].join('\n\n')
    const bnote = (await A.api('POST', '/api/notes', { title: 'e2e 区块', content: blocksMd('') })).json
    /** Opens the block note, types `text` at the end and returns the saved content once it changed. */
    const editBlocks = async (text) => {
      const prev = (await A.api('GET', `/api/notes/${bnote.id}`)).json?.content || ''
      const b = await chrome.tab(`${A.base}/#notes/${bnote.id}`, { wait: 4500 })
      await b.until(`!!document.querySelector('.note-prose')`, 8000)
      await sleep(800)
      await b.eval(FOCUS_EDITOR)
      await b.type(text)
      let got = prev
      for (let i = 0; i < 40 && got === prev; i++) {
        await sleep(250)
        got = (await A.api('GET', `/api/notes/${bnote.id}`)).json?.content || ''
      }
      return { tab: b, got }
    }
    const scratch = (await A.api('POST', '/api/notes', { title: 'e2e 斜杠草稿' })).json
    /** The slash menu's options for each query, typed in a scratch note. */
    const slashFor = async (...qs) => {
      const b = await chrome.tab(`${A.base}/#notes/${scratch.id}`, { wait: 4500 })
      await b.until(`!!document.querySelector('.note-prose')`, 8000)
      const out = []
      for (const q of qs) {
        await b.eval(FOCUS_EDITOR)
        await b.type('/' + q)
        await sleep(600)
        out.push(...((await b.eval(SLASH_OPTIONS)) || []))
        await b.key('Escape')
        await b.key('Enter')
      }
      await b.close()
      return out.join('|')
    }
    {
      const { tab: b, got } = await editBlocks('甲')
      check('editing keeps every embedded block byte for byte', got.replace(/\n+$/, '') === blocksMd('甲'), got)
      const shown = await b.eval(`document.querySelector('.note-prose')?.innerText || ''`)
      check('the editor renders the collect and warning blocks', String(shown).includes('契约摘抄一则') && String(shown).includes('不要跨模块直接导入'), shown)
      check('日程 renders the calendar block (notes.content.block)', String(shown).includes('本周'), shown)
      await b.close()
      const slash = await slashFor('行情', '收藏', '日历')
      check('the slash menu offers 行情走势, 收藏 and 日历 (contributed)', slash.includes('行情走势') && slash.includes('嵌入为卡片') && slash.includes('日历 · 本周'), slash)
    }
    for (const f of ['collect', 'market', 'schedule']) await A.api('PUT', `/api/features/${f}`, { enabled: false })
    {
      const { tab: b, got } = await editBlocks('乙')
      check('with 收藏 / 行情 / 日程 off an edit keeps their blocks byte for byte', got.replace(/\n+$/, '') === blocksMd('甲乙'), got)
      const shown = await b.eval(`document.querySelector('.note-prose')?.innerText || ''`)
      check('switched-off blocks do not render their cards', !String(shown).includes('契约摘抄一则'), shown)
      await b.close()
      const slash = await slashFor('行情', '收藏')
      check('with 收藏 / 行情 off their slash items are gone', !slash.includes('行情走势') && !slash.includes('嵌入为卡片'), slash)
      const cal = await slashFor('日历')
      check('with 日程 off the calendar slash items are gone', !cal.includes('日历 · 本周'), cal)
    }
    for (const f of ['collect', 'market', 'schedule']) await A.api('PUT', `/api/features/${f}`, { enabled: true })
    {
      const p = await chrome.tab(`${A.base}/#notes/${bnote.id}`, { wait: 4500 })
      await p.until(`!!document.querySelector('.note-prose')`, 8000)
      const back = await p.until(`(document.querySelector('.note-prose')?.innerText||'').includes('契约摘抄一则')`, 6000)
      check('switched back on, the blocks render again', back === true)
      await p.close()
    }

    // ---------------------------------------------------------------- 日程 capabilities: "@" quick add, project panels
    {
      const enote = (await A.api('POST', '/api/notes', { title: 'e2e 日程' })).json
      const b = await chrome.tab(`${A.base}/#notes/${enote.id}`, { wait: 4500 })
      await b.until(`!!document.querySelector('.note-prose')`, 8000)
      await sleep(800)
      await b.eval(FOCUS_EDITOR)
      await b.type('@明天 15:00 契约评审')
      await sleep(700)
      const opts = (await b.eval(SLASH_OPTIONS)) || []
      check('the "@" menu offers to create the event (schedule.quick_create_event.v1)', opts.join('|').includes('创建日程：契约评审'), opts)
      await b.key('Enter', 1500)
      let content = ''
      for (let i = 0; i < 30 && !content.includes('data-event='); i++) {
        await sleep(250)
        content = (await A.api('GET', `/api/notes/${enote.id}`)).json?.content || ''
      }
      check('the event chip lands in the note', /<span data-event="[^"]+">📅 契约评审/.test(content), content)
      const evId = /data-event="([^"]+)"/.exec(content)?.[1]
      const ev = evId ? (await A.api('GET', `/api/schedule/events/${evId}`)).json : null
      check('the event is created in 日程, linked to the note', ev?.title === '契约评审' && ev?.note_id === enote.id, ev)
      // The chip's 编辑日程 opens 日程's own editor (schedule.open_event_editor.v1, a ctx.ui modal).
      await b.eval(`document.querySelector('button.note-event')?.click()`)
      await b.until(`[...document.querySelectorAll('button')].some(e=>e.textContent.includes('编辑日程'))`, 5000)
      await b.eval(clickText('编辑日程'))
      check('编辑日程 opens 日程\'s event editor', (await b.until(`[...document.querySelectorAll('textarea, input')].some(i=>i.value==='契约评审')`, 8000)) === true)
      await b.close()
    }

    await checkProjectPanels()
    await checkProjectSections()

    /** 接收 page（浏览器标签）、nav（导航栏名）与 label（按钮名），返回切换完成信号，目标不可用时抛错。
     * 限定到当前项目，避免误点侧栏、快捷操作或同名的另一层导航。 */
    async function openSection(page, nav, label) {
      const target = `[...document.querySelectorAll('nav[aria-label="${nav}"] button')].find(e=>e.textContent.trim()===${JSON.stringify(label)})`
      if (await page.until(`!!(${target})`) !== true) throw new Error('未找到项目导航 ' + label)
      await page.eval(target + '.click()')
    }

    /** 无参数，异步核对日程在概览和计划中的贡献及停用行为。断言失败计入总数，网络或导航错误向外抛出。 */
    async function checkProjectPanels() {
      const imp = (await A.api('POST', '/api/projects-hub/remote/import', {
        mode: 'reference',
        items: [{ name: 'e2e-contract', repo_url: 'https://example.com/e2e/contract.git', github_repo: '', default_branch: 'main', description: '' }],
      })).json
      const proj = imp?.results?.[0]?.project
      check('a reference project for the panel checks', !!proj?.id, imp)
      /** 无参数，返回日程卡片是否在项目概览出现。禁用日程时也须确认概览已加载，防止空白页面误过。导航失败直接抛错。 */
      const panelShown = async () => {
        const p = await chrome.tab(`${A.base}/#projects/${proj.id}`, { wait: 1500, isolated: true })
        await openSection(p, '项目区域', '概览')
        check('项目概览已加载', await p.until(`document.body.innerText.includes('项目资料')`) === true)
        const ok = await p.until(`[...document.querySelectorAll('h2,h3,div')].some(e=>e.textContent.trim()==='近期安排')`, 5000)
        await p.close()
        return ok === true
      }
      check('日程 adds 近期安排 to the project overview (projects.detail.cards)', await panelShown())
      const todo = (await A.api('POST', '/api/schedule/todos', { title: 'e2e 关联待办', project_id: proj.id })).json
      check('a personal todo linked to the project', !!todo?.id, todo)
      {
        const p = await chrome.tab(`${A.base}/#projects/${proj.id}`, { wait: 1500, isolated: true })
        await openSection(p, '项目区域', '计划')
        // 贡献区在看板之后惰性装配。布局变化可能把占位推回视口外，直到当前计划确实显示这条待办才算成功。
        const shown = await p.until(`(() => {
          const section = document.querySelector('[data-task-board]')?.nextElementSibling
          section?.scrollIntoView({ block: 'center' })
          return section?.innerText.includes('关联的个人待办') && section.innerText.includes('e2e 关联待办')
        })()`, 6000)
        check('日程 adds the linked todos under the plan (projects.plan.sections)', shown === true)
        await p.close()
      }
      await A.api('PUT', '/api/features/schedule', { enabled: false })
      check('with 日程 off the panel is gone', !(await panelShown()))
      await A.api('PUT', '/api/features/schedule', { enabled: true })
    }

    /** 无参数，异步检查运维、素材和日程公开入口。失败计入总数，文件、网络或导航异常中止演练。 */
    async function checkProjectSections() {
      const texts = `[...document.querySelectorAll('nav button, aside button')].map(b=>b.textContent.trim())`
      const p = await chrome.tab(`${A.base}/#projects`, { wait: 1500, isolated: true })
      await p.until(`${texts}.some(t=>t.startsWith('本机'))`, 8000)
      const nav = (await p.eval(texts)) || []
      const at = (label) => nav.findIndex((t) => t.startsWith(label))
      check('研发概览默认打开，部署概览保留在运维分区', at('研发概览') >= 0 && at('研发概览') < at('全部项目') && at('部署概览') > at('全部项目') && (await p.eval("location.hash.includes('development')")) && at('机器') > at('全部项目') && at('部署实例') >= 0, nav)
      check('本机服务 adds 本机 right after 机器', nav.indexOf('机器') >= 0 && nav.indexOf('本机') === nav.indexOf('机器') + 1, nav)
      check('the 快速部署 action is contributed', nav.includes('快速部署'), nav)
      await p.eval(`location.hash='#projects/local-services'`)
      check('the 本机 · 服务列表 page renders', (await p.until(`document.body.innerText.includes('服务列表')`, 8000)) === true)
      await p.close()

      const dir = join(work, 'e2e-local-app')
      mkdirSync(dir, { recursive: true })
      writeFileSync(join(dir, 'package.json'), JSON.stringify({ name: 'e2e-local-app', scripts: { dev: 'node server.js' } }))
      writeFileSync(join(dir, 'server.js'), '')
      const imp = (await A.api('POST', '/api/projects-hub/import-local', { path: dir, name: 'e2e-local-app' })).json
      const lp = imp?.project
      check('a local project for the detail checks', !!lp?.id, imp)
      const due = new Date(Date.now() + 3 * 86400_000).toISOString()
      await A.api('POST', `/api/projects-hub/${lp.id}/milestones`, { title: 'e2e 里程碑', description: '', done: false, remind_minutes: -1, due_at: due })
      {
        // 从研发入口定位真实里程碑，再验证旧部署书签仍由运维分区处理。
        const o = await chrome.tab(`${A.base}/#projects/development`, { wait: 1500, isolated: true })
        check('研发概览显示项目里程碑', (await o.until(`document.body.innerText.includes('继续工作') && document.body.innerText.includes('e2e 里程碑')`, 8000)) === true)
        await o.eval(clickText('e2e 里程碑'))
        check('里程碑定位到对应项目的编辑窗口', (await o.until(`[...document.querySelectorAll('input')].some(i=>i.value==='e2e 里程碑')`, 8000)) === true)
        await o.navigate(`${A.base}/#deploy/overview`)
        check('旧部署书签打开部署巡检', (await o.until(`document.body.innerText.includes('巡检机器和服务状态')`, 8000)) === true)
        await o.close()
      }
      const d = await chrome.tab(`${A.base}/#projects/${lp.id}`, { wait: 1500, isolated: true })
      await openSection(d, '项目区域', '发布')
      await openSection(d, '发布子页面', '部署')
      check('部署 renders the project\'s 部署 tab', (await d.until(`document.body.innerText.includes('部署配置')`, 8000)) === true)
      await openSection(d, '项目区域', '概览')
      check('素材 adds its panel (projects.detail.panels)', (await d.until(`document.body.innerText.includes('关联素材包')`, 8000)) === true)
      // 本机运行卡片已移到运行区，弹窗通过公开能力读取当前项目脚本，不启动进程。
      await openSection(d, '项目区域', '运行')
      await openSection(d, '运行子页面', '本机服务')
      check('本机服务展示本机运行卡片', (await d.until(`[...document.querySelectorAll('h2,h3,div')].some(e=>e.textContent.trim()==='本机运行')`, 8000)) === true)
      await d.eval(clickText('配置本机运行'))
      const scripts = await d.until(`[...document.querySelectorAll('option')].some(o=>o.textContent.includes('dev'))`, 8000)
      check('本机服务 lists the project scripts via projects.list_scripts.v1', scripts === true, await d.eval(`[...document.querySelectorAll('option')].map(o=>o.textContent)`))
      await d.close()

      // 日程 edits a project task in 项目's own editor (projects.open_task_editor.v1, from projects' setup).
      const t = await chrome.tab(`${A.base}/#schedule/todos`, { wait: 1500, isolated: true })
      // Created with the page open: 日程 picks it up from the live event.
      const task = (await A.api('POST', `/api/projects-hub/${lp.id}/tasks`, { title: 'e2e 项目任务', description: '', status: 'todo', priority: 0, milestone_id: '', due_at: new Date().toISOString(), all_day: true, remind_minutes: -1 })).json
      check('a project task for the editor check', !!task?.id, task)
      await sleep(1500)
      await t.eval(`[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='今天' && !b.closest('nav'))?.click()`)
      await t.until(`[...document.querySelectorAll('[role=button]')].some(e=>e.textContent.includes('e2e 项目任务'))`, 8000)
      await t.eval(`[...document.querySelectorAll('[role=button]')].find(e=>e.textContent.includes('e2e 项目任务'))?.click()`)
      check('日程 opens 项目\'s task editor (projects.open_task_editor.v1, with 里程碑)', (await t.until(`document.body.innerText.includes('里程碑') && [...document.querySelectorAll('input')].some(i=>i.value==='e2e 项目任务')`, 8000)) === true)
      await t.close()
    }

    // ---------------------------------------------------------------- Phase 6 B2: wiring between modules as frontend capabilities
    {
      // 源码 (off by default) renders its views inside 学习 through practice.codelab.views.
      await A.api('PUT', '/api/features/codelab', { enabled: true })
      const pr = await chrome.tab(`${A.base}/#practice/repos`, { wait: 4500 })
      check('源码 renders its repos view inside 学习 (practice.codelab.views)', (await pr.until(`document.body.innerText.includes('克隆任意 Go 项目')`, 8000)) === true, await pr.eval('document.body.innerText.slice(0, 300)'))
      await pr.close()

      await A.api('PUT', '/api/features/rss', { enabled: true })
      // 收藏 inside 阅读: the toolbar button (rss.reader.actions), the list mark (rss.article.marks)
      // and the 收藏 view's list (rss.collected.list) are collect's contributions.
      const rd = await chrome.tab(`${A.base}/#rss/all/${articleId}`, { wait: 4500 })
      const collectBtn = `[...document.querySelectorAll('button[aria-label=收藏]')].find(b=>b.closest('article,main,section'))`
      check('阅读\'s toolbar shows 收藏\'s button (rss.reader.actions)', (await rd.until(`!!${collectBtn}`, 8000)) === true, await rd.eval('document.body.innerText.slice(0, 300)'))
      await rd.eval(`${collectBtn}?.click()`)
      const lookedUp = await (async () => {
        for (let i = 0; i < 20; i++) {
          const r = await A.api('POST', '/api/collect/lookup/rss', { article_ids: [articleId] })
          if (r.json?.found?.[articleId]) return r.json.found[articleId]
          await sleep(250)
        }
        return ''
      })()
      check('the button collects the article (collect.from-rss)', !!lookedUp)
      // The reader's AI companion is the kernel's (@workbench/shell/reading), with the article's quick prompts.
      await rd.eval(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true }))`)
      check('阅读 opens the kernel\'s AI companion (AICompanionPanel)', (await rd.until(`!!document.querySelector('aside[aria-label="AI 伴读"]') && document.querySelector('aside[aria-label="AI 伴读"]').innerText.includes('概括要点')`, 8000)) === true)
      // The article was read by opening it: list all articles, not only unread ones.
      await rd.eval(`[...document.querySelectorAll('section[aria-label=文章列表] [role=tab]')].find(t=>t.textContent.trim()==='全部')?.click()`)
      check('the list marks it collected (rss.article.marks)', (await rd.until(`!!document.querySelector('section[aria-label=文章列表] [aria-label=已收藏]')`, 8000)) === true)
      await rd.close()
      const sv = await chrome.tab(`${A.base}/#rss/starred`, { wait: 4500 })
      check('阅读 › 收藏 lists 收藏\'s items (rss.collected.list)', (await sv.until(`!!document.querySelector('section[aria-label=收藏列表]') && document.querySelector('section[aria-label=收藏列表]').innerText.includes('契约之路')`, 8000)) === true)
      await sv.eval(`[...document.querySelectorAll('section[aria-label=收藏列表] li button, section[aria-label=收藏列表] li [role=button]')].find(e=>e.textContent.includes('契约之路'))?.click()`)
      check('opening an item opens its article in the reader', (await sv.until(`location.hash.includes(${JSON.stringify(articleId)}) || document.querySelectorAll('h1').length > 0 && [...document.querySelectorAll('h1')].some(h=>h.textContent.includes('契约之路'))`, 8000)) === true, await sv.eval('location.hash'))
      await sv.eval(`document.querySelector('section[aria-label=收藏列表] button[aria-label=编辑收藏]')?.click()`)
      await sv.until(`[...document.querySelectorAll('button')].some(b=>b.textContent.includes('转存到素材中心'))`, 8000)
      await sv.eval(clickText('转存到素材中心'))
      check('收藏 opens 素材\'s dialog (assets.save_from_collect.v1)', (await sv.until(`document.body.innerText.includes('将收藏的文件或媒体链接转存到素材中心') || document.body.innerText.includes('条目：契约之路')`, 8000)) === true)
      await sv.close()

      const b = await chrome.tab(`${A.base}/#projects`, { wait: 4500 })
      await b.eval(`window.dispatchEvent(new CustomEvent('dashbord:open-connectors', { detail: 'bus' }))`)
      const ids = PHASE6_FRONTEND_CAPS
      const listed = await b.until(`${JSON.stringify(ids)}.every((id) => document.body.innerText.includes(id))`, 8000)
      check('modules register the frontend capabilities that replaced host wiring', listed === true, ids)
      await b.close()
    }

    check('no console errors or uncaught exceptions', chrome.errors.length === 0, chrome.errors)
  } finally {
    chrome.close()
  }
}

main()
  .catch((e) => {
    failures++
    console.error('FAIL  run aborted:', e)
  })
  .finally(() => {
    for (const c of children) c.kill()
    setTimeout(() => {
      rmSync(work, { recursive: true, force: true })
      console.log(`\n${total - failures}/${total} checks passed`)
      process.exit(failures ? 1 : 0)
    }, 500)
  })
