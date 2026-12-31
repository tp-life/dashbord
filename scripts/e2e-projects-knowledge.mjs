#!/usr/bin/env node
/** 项目资料联验。只在临时工作台使用公开页面、项目接口和宿主功能设置，报告不记录笔记、请求体或浏览器身份。
 * 追加 --recovery 时另起两个独立工作台，分别核对按模块恢复与同步。
 * --permissions 用两个临时工作台核对上级页面排除、加密与跨端撤权。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'
import { changeReference, recoverKnowledge } from './lib/project-knowledge-recovery.mjs'
import { checkKnowledgePermissions } from './lib/project-knowledge-permissions.mjs'

/** 接收 id（合成项目标识字符串），在页面启动前安装观察器，无返回值。只延后一次真实回执，不改动服务端响应。 */
function observe(id) {
  const p = window.knowledgeProbe = { reads: 0, writes: 0, title: '权限样本手册' }
  const base = '/api/projects-hub/' + encodeURIComponent(id)
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）及 init（可选请求参数），返回原响应。宿主错误直接传播，页面关闭时放弃等待。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const method = init?.method || input.method || 'GET'
    if (url.origin === location.origin && url.pathname === base + '/note-tree' && method === 'GET') p.reads++
    if (url.origin !== location.origin || url.pathname !== base + '/knowledge/create' || method !== 'POST') return send(input, init)
    p.writes++
    const result = await send(input, init)
    if (result.ok && p.writes === 1) {
      // 服务端先完成创建，浏览器随后切网并重新核对同一个根。控制端最后放行回执以验证不会自动导航。
      await result.clone().arrayBuffer()
      await new Promise(resolve => { p.release = resolve })
    }
    return result
  }
  /** 接收 label（按钮标题字符串），返回可操作的同名按钮，找不到时返回未定义。 */
  p.button = label => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.matches(':disabled') && node.innerText.trim() === label)
  /** 接收 label（输入框名称字符串），返回对应元素或空值。 */
  p.input = label => document.querySelector('input[aria-label="' + label + '"]')
  /** 接收 label、value（输入框名称及合成文本），通过原生输入事件填写受控表单，无返回值。缺少控件时抛错。 */
  p.fill = (label, value) => {
    const node = p.input(label)
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(node, value)
    node.dispatchEvent(new Event('input', { bubbles: true }))
  }
  /** 无参数，返回同时命中样本标题的可见按钮数。目录和检索结果各自需要一个独立入口。 */
  p.matches = () => Array.from(document.querySelectorAll('button')).filter(node =>
    node.getClientRects().length && node.innerText.includes(p.title)).length
  /** 无参数，返回带笔记来源和时间的检索项是否可见。不能将目录或通知中的重复标题视为检索命中。 */
  p.noteResult = () => Array.from(document.querySelectorAll('button time')).some(time => {
    const row = time.closest('button')
    return row.getClientRects().length && row.innerText.trim().startsWith('笔记') && row.innerText.includes(p.title)
  })
  /** 无参数，返回是否仍在原项目且可见页面已撤下目录和检索标题，防止整个页面退出导致假通过。 */
  p.cleared = () => location.hash === '#projects/' + id && !!p.input('检索词') &&
    !document.body.innerText.includes(p.title) && !document.body.innerText.includes('资料核验 · 项目文档')
  /** 无参数，返回用户能编辑的原文控件，阅读模式下为空。 */
  p.source = () => document.querySelector('[aria-label="Markdown 源码"]')
  /** 无参数，返回同时匹配当前标题与稳定任务标识的入口。停用项目时应消失，异机改名后只接受新标题。 */
  p.task = () => [...document.querySelectorAll('button:enabled')].find(node =>
    node.getClientRects().length && node.innerText.includes((p.taskTitle || '核对目录范围') + ' · ' + p.taskID.slice(0, 8)))
  /** 无参数，返回当前草稿的前序决策选择器，已采纳页面没有该控件。 */
  p.previous = () => document.querySelector('select[aria-label="替代的决策"]')
  /** 无参数，返回阅读视图中指向原记录的可见链接。不能用左侧目录中同名记录代替正文追溯。 */
  p.historyLink = () => [...document.querySelectorAll('a')].find(link =>
    link.getClientRects().length && link.innerText.trim() === '替代的决策' && link.hash === '#notes/' + p.first)
}

/** 接收 tab（隔离标签）和 checks（布尔结果表），返回各工作台共用的页面操作与检查方法。
 * 每个写入只发起一次。等待期间只检查页面状态，不重试写入或使用私有存储判断权限。 */
function pageControls(tab, checks) {
  /** 接收 name（检查名）与 expression（只读表达式字符串），返回完成信号。超时或异常以检查名中止。 */
  async function check(name, expression) {
    checks[name] = await tab.until('((p) => !!p && !!(' + expression + '))(window.knowledgeProbe)', 8000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 code（页面操作字符串），返回完成信号。动作抛错后停止，避免重复创建。 */
  async function act(code) {
    if (await tab.eval('((p) => { ' + code + '; return true })(window.knowledgeProbe)') !== true) throw new Error('action')
  }
  return { act, check }
}

/** 接收 controls（隔离标签及操作函数）、api（控制端请求函数）、path（项目路径字符串）和 checks（布尔结果表），
 * 返回完成信号。目录权限或模板回执不符时停止，不再创建后续样本。 */
async function exercise({ tab, act, check }, api, path, checks) {
  /** 接收 name（场景名称字符串），按默认全部来源搜索，返回完成信号。只命中目录时判为失败。 */
  async function search(name) {
    await act('p.fill("检索词", "权限样本")')
    await check(name + 'Ready', 'p.button("检索") && document.querySelector(\'select[aria-label="来源"]\').value === "all"')
    await act('p.input("检索词").form.requestSubmit()')
    await check(name, 'p.matches() >= 2 && p.noteResult()')
  }
  // 无仓库项目默认打开计划。先通过区域导航进入概览，再验证概览卡片能进入资料页。
  await check('navigation', 'p.button("概览")?.closest("nav")')
  await act('p.button("概览").click()')
  await check('overview', 'p.button("查看资料")')
  await act('p.button("查看资料").click()')
  await check('unlinked', 'p.button("新建项目文档")')
  await act('p.button("新建项目文档").click()')
  await check('linked', 'p.button("新建子笔记") && p.input("资料标题") && p.input("检索词")')
  const initial = await request(api, 'GET', path + '/note-tree')
  checks.root = initial.status === 'linked' && !!initial.note_id && initial.note_id === initial.root?.id && !initial.children.length
  if (!checks.root) throw new Error('root')

  // 先只投递网络通知，临时宿主保持可达。主目录核权后应保留人工输入，且不自动提交。
  await act('p.fill("资料标题", p.title)')
  await check('draft', 'p.button("从模板新建")')
  await act('p.before = p.reads; window.dispatchEvent(new Event("offline"))')
  await check('local', 'p.reads > p.before && p.input("资料标题")?.value === p.title && !p.writes')
  await act('p.button("从模板新建").click()')
  await check('held', 'p.release && p.writes === 1')
  await act('p.before = p.reads; window.dispatchEvent(new Event("online"))')
  await check('rechecked', 'p.reads > p.before && p.matches() === 1 && p.input("资料标题")?.disabled')
  await act('p.release()')
  await check('noRedirect', 'p.input("资料标题")?.value === "" && !p.input("资料标题").disabled && p.matches() === 1')
  await search('combined')

  // 再切断标签网络，控制端不受影响。重连可能触发重新建立会话，因此显式重查后才停用提供方。
  await tab.offline(true)
  await check('offline', '!navigator.onLine && p.cleared() && document.body.innerText.includes("暂时无法核对笔记关联")')
  await tab.offline(false)
  await check('recovered', 'navigator.onLine && p.button("新建子笔记") && p.matches() >= 1')
  await search('beforeDisable')
  await request(api, 'PUT', '/api/features/notes', { enabled: false })
  await check('disabled', 'p.cleared() && document.body.innerText.includes("笔记模块未启用")')
  const unavailable = await request(api, 'GET', path + '/note-tree')
  // 能力未注册和显式拒绝都必须撤下全部标题，不能把停用误报为已删除或未关联。
  checks.hidden = unavailable.note_id === initial.note_id && ['unavailable', 'denied'].includes(unavailable.status) && !unavailable.root && !unavailable.children.length
  await request(api, 'PUT', '/api/features/notes', { enabled: true })
  await check('enabled', 'p.button("新建子笔记") && p.matches() === 1 && !p.input("检索词").value && p.writes === 1')
  const restored = await request(api, 'GET', path + '/note-tree')
  checks.preserved = restored.status === 'linked' && restored.root?.id === initial.note_id && restored.children.length === 1 &&
    restored.children[0].title === '权限样本手册'
}

/** 接收 api（临时宿主请求函数）、base（项目接口前缀）、project（原项目标识）和 checks（布尔检查表）。
 * 返回草稿及再次创建方法。只通过项目能力创建带任务引用的决策草稿，跨项目重选和解除均不操作笔记私有数据。异常终止，不自动重试。
 */
async function sharedDecision(api, base, project, checks) {
  const original = base + encodeURIComponent(project)
  const peer = await request(api, 'POST', base + 'empty', { name: '共享资料核验', operation_id: randomUUID() })
  const other = base + encodeURIComponent(peer.id)
  const task = await request(api, 'POST', original + '/tasks', {
    title: '核对目录范围', status: 'todo', priority: 1, remind_minutes: -1, operation_id: randomUUID(),
  })
  const tree = await request(api, 'GET', original + '/note-tree')
  const selection = await request(api, 'POST', original + '/activity/query', { source: 'task', scope: 'project', query: task.title })
  const pick = selection.items.find(item => item.id === task.id && item.project === project)
  checks.candidate = !!pick?.at && !!tree.root?.updated_at
  if (!checks.candidate) throw new Error('candidate')
  /** 接收 title（新草稿标题字符串），返回本次项目模板回执。重新读取目录版本，改绑或丢失时停止。 */
  async function create(title) {
    const current = await request(api, 'GET', original + '/note-tree')
    if (current.root?.id !== tree.root.id) throw new Error('root')
    return request(api, 'POST', original + '/knowledge/create', {
      kind: 'adr', title, parent_id: tree.root.id, parent_version: current.root.updated_at,
      operation: randomUUID(), tasks: [{ id: pick.id, at: pick.at }],
    })
  }
  const draft = await create('资料决策核验')
  checks.decision = !!draft.id && draft.parent_id === tree.root.id && draft.id !== tree.root.id
  if (!checks.decision) throw new Error('decision')

  /** 接收 add、remove（页面标识或空串），返回同一项目变更后的关联列表。只使用刚读取的版本，写入失败不重放。 */
  const change = (add, remove) => changeReference(api, other, add, remove)
  /** 接收 scope（项目范围字符串），返回笔记来源的首屏。失败中止，不能把来源缺失视为没有命中。 */
  async function notes(scope) {
    return (await request(api, 'POST', other + '/activity/query', { source: 'note', scope, query: '', merged: true })).items
  }
  // 另一项目仅引用目录页面，应只命中该页。改为引用草稿后，跨项目汇总仍只能出现一次。
  const linked = await change(tree.root.id, '')
  const rootOnly = await notes('project')
  checks.singlePage = linked.length === 1 && linked[0].header?.id === tree.root.id &&
    rootOnly.length === 1 && rootOnly[0].id === tree.root.id
  const replaced = await change(draft.id, tree.root.id)
  const shared = await notes('project')
  const all = await notes('all')
  checks.replaced = replaced.length === 1 && replaced[0].header?.id === draft.id && shared.length === 1 &&
    shared[0].id === draft.id && all.filter(item => item.id === draft.id).length === 1
  const cleared = await change('', draft.id)
  const remaining = await notes('project')
  const after = await request(api, 'GET', original + '/note-tree')
  checks.detached = !cleared.length && !remaining.length && after.root?.id === tree.root.id &&
    after.children.filter(item => item.id === draft.id && item.title === '资料决策核验').length === 1
  return { draft, create, task, original, other }
}

/** 接收 tab（隔离标签）、api（临时宿主请求）、controls（页面操作和检查函数）和 sample（决策样本）。
 * 返回两份已确认记录的标识和原文。仅通过工作台导航、编辑器与人工确认操作笔记，任一步超时或出现非预期记录即停止。 */
async function decisions(tab, api, { act, check }, { draft, create, task, original }) {
  await act('p.taskID = ' + JSON.stringify(task.id))
  /** 接收 page（草稿）、label（用例名前缀）和 text（本轮结论），返回已保存的编辑状态。保留模板原有的任务引用。 */
  async function write(page, label, text) {
    await act('p.draft = ' + JSON.stringify(page.id) + '; location.hash = "#notes/" + p.draft')
    await check(label + 'Draft', 'location.hash === "#notes/" + p.draft && p.task() && p.previous() && p.button("Markdown")')
    await act('p.button("Markdown").click()')
    await check(label + 'Source', 'p.source()?.value.startsWith("# 架构决策草稿") && p.source().value.includes("/" + p.taskID)')
    const content = await tab.eval('knowledgeProbe.source().value')
    const filled = content.replace(/^## (背景|约束|备选方案|取舍|结论|后果)$/gm, '## $1\n\n' + text + '的$1')
    await act('p.source().focus(); p.source().select()')
    await tab.type(filled)
    await check(label + 'Saved', 'p.source()?.value === ' + JSON.stringify(filled) + ' && p.task() && p.button("采纳决策…")')
  }
  /** 接收 label（用例名前缀）和 previous（是否替代上次记录），返回已采纳页面标识。先在对话框停留并复查目录，
   * 保证只打开确认框不会写入，点击确认后再由页面导航和原文核对结果。 */
  async function adopt(label, previous) {
    await act('p.button("采纳决策…").click()')
    await check(label + 'Confirm', 'p.button("确认采纳") && document.body.innerText.includes("请确认已经核对全部章节")')
    if (previous) {
      await check('confirmOld', 'document.body.innerText.includes("替代「ADR · 资料决策核验」")')
    } else {
      // 首次明确取消，再次打开时仍须人工确认。下面读取目录以检查两次打开对话框均未写入。
      await act('p.button("取消").click()')
      await check('cancelled', '!p.button("确认采纳") && p.button("采纳决策…") && p.source()?.value.includes("初版的结论")')
      await act('p.button("采纳决策…").click()')
      await check('reopened', 'p.button("确认采纳")')
    }
    const tree = await request(api, 'GET', original + '/note-tree')
    const accepted = tree.children.filter(item => item.title.startsWith('ADR · '))
    if (accepted.length !== Number(previous)) throw new Error('提前写入决策')
    await act('p.button("确认采纳").click()')
    await check(label + 'Adopted', 'p.source()?.value.startsWith("# 架构决策 · 已采纳") && p.source().value.includes("[原始草稿](#notes/" + p.draft + ")") && !p.previous() && p.task()')
    return tab.eval('location.hash.slice("#notes/".length)')
  }
  await write(draft, 'first', '初版')
  // 关闭任务提供方后保留用户原文，但不再展示可跳转的标题，恢复后需要重新查询。
  await request(api, 'PUT', '/api/features/projects', { enabled: false })
  await check('taskHidden', 'document.body.innerText.includes("项目功能已停用") && !p.task() && !p.button("采纳决策…") && p.source()?.value.includes(p.taskID)')
  await request(api, 'PUT', '/api/features/projects', { enabled: true })
  await check('taskRestored', 'p.task() && p.button("采纳决策…")')
  const first = await adopt('first', false)
  await act('p.first = ' + JSON.stringify(first) + '; p.original = p.source().value')
  const replacement = await create('资料决策修订')
  await write(replacement, 'next', '修订版')
  await check('candidateOld', '[...p.previous().options].some(option => option.value === p.first)')
  await act('p.previous().value = p.first; p.previous().dispatchEvent(new Event("change", {bubbles:true}))')
  await check('chosenOld', 'p.previous().value === p.first')
  const second = await adopt('next', true)
  await check('superseded', 'p.source().value.includes("[替代的决策](#notes/" + p.first + ")") && p.source().value.includes("修订版的结论")')
  const current = await tab.eval('knowledgeProbe.source().value')
  const final = await request(api, 'GET', original + '/note-tree')
  const ids = new Set([draft.id, replacement.id, first, second])
  if (ids.size !== 4 || final.children.filter(row => ids.has(row.id)).length !== 4) throw new Error('目录记录不完整')
  await act('p.button("阅读").click()')
  await check('historyLink', 'p.historyLink()')
  await act('p.historyLink().click()')
  await check('historyOpened', 'location.hash === "#notes/" + p.first && p.task() && p.button("Markdown")')
  await act('p.button("Markdown").click()')
  await check('originalIntact', 'p.source()?.value === p.original && p.original.includes("初版的结论") && p.task()')
  await act('p.task().click()')
  await check('openTask', 'location.hash.startsWith("#projects/") && document.querySelector("[role=dialog] input[data-autofocus]")?.value === "核对目录范围"')
  return { first, second, current, prior: await tab.eval('knowledgeProbe.original') }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const recovery = process.argv[3] === '--recovery'
const permissions = process.argv[3] === '--permissions'
if (process.argv.length > 4 || (process.argv[3] && !recovery && !permissions)) throw new Error('未知资料联验选项')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-knowledge-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const base = await emptyWorkspace(app.api)
  const notes = (await request(app.api, 'GET', '/api/features')).find(item => item.id === 'notes')
  if (!notes?.enabled) await request(app.api, 'PUT', '/api/features/notes', { enabled: true })
  const project = await request(app.api, 'POST', base + 'empty', { name: '资料核验', operation_id: randomUUID() })
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  /** 接收 host（本轮宿主对象）和 hash（公开导航路径字符串），返回独立浏览器标签。创建失败时由外层统一清理。 */
  async function open(host, hash) {
    const tab = await browser.tab(host.base + '/#' + hash, {
      wait: 0, isolated: true, before: '(' + observe.toString() + ')(' + JSON.stringify(project.id) + ')',
    })
    return { tab, ...pageControls(tab, report.checks) }
  }
  const controls = await open(app, 'projects/' + project.id)
  const { tab } = controls
  try {
    await exercise(controls, app.api, base + encodeURIComponent(project.id), report.checks)
    if (report.checks.preserved && permissions) {
      await checkKnowledgePermissions({ binary, dir, children, app, open, checks: report.checks, base, project, controls })
    } else if (report.checks.preserved) {
      const sample = await sharedDecision(app.api, base, project.id, report.checks)
      const accepted = await decisions(tab, app.api, controls, sample)
      if (recovery) {
        const { original, other, task } = sample
        await recoverKnowledge({ binary, dir, children, app, open, checks: report.checks },
          { project: project.id, path: original, other, task: task.id, ...accepted })
      }
    }
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
  } finally {
    await tab.close()
  }
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && !report.browserErrors && Object.values(report.checks).every(Boolean)
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
