#!/usr/bin/env node
/** Q23、Q24 在无远端的临时仓库核对验收。只输出程序指纹和布尔结果，不记录提交、路径、页面或任务内容。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'
import { advanceDeliveryHead, createDeliveryRepository } from './lib/project-delivery.mjs'

/** 接收 api（隔离宿主请求函数）、repo（临时仓库），返回任务样本及手工关联。先创建任务再提交，避免用历史提交冒充本次交付。
 * 仅保存保留域名上的评审和构建地址，不连接真实平台。项目或任务编号不符时停止。 */
async function prepare(api, repo) {
  const root = await emptyWorkspace(api)
  const [item] = await request(api, 'POST', root + 'import', { dirs: [repo.repo] })
  const project = item.project
  if (project?.local_dir !== repo.repo || project.default_branch !== 'main') throw new Error('仓库绑定错误')
  const path = root + encodeURIComponent(project.id) + '/'
  const fields = { title: '交付验收', status: 'todo', remind_minutes: -1, work: { acceptance: '已核对任务结果' } }
  const first = await request(api, 'POST', path + 'tasks', { ...fields, operation_id: randomUUID() })
  const second = await request(api, 'POST', path + 'tasks', {
    title: '窗口联验', status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
  })
  if (first.number !== 1 || second.number !== 2) throw new Error('任务编号错误')
  const sha = await advanceDeliveryHead(repo, repo.before)
  const refs = ['branch:main', 'commit:' + sha, 'review:https://example.invalid/review/1', 'ci:https://example.invalid/run/2']
  const task = await request(api, 'PUT', root + 'tasks/' + first.id, {
    ...fields, expected_updated_at: first.updated_at, project_id: project.id, development_edit: refs,
  })
  return { task, project, path, refs, sha, second }
}

/** 接收 route（string，本任务交付路径），安装观察器，无返回值。计数只覆盖本任务的真实确认请求。 */
function install(route) {
  const p = window.deliveryProbe = { sends: 0 }
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）、init（可选配置），返回真实响应。只延迟已成功的回执，网络失败原样传递。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || url.pathname !== route) return send(input, init)
    const body = JSON.parse(init?.body ?? await input.clone().text())
    if (body.confirm) p.sends++
    const response = await send(input, init)
    if (body.confirm) p.status = response.status
    if (p.delay === (body.confirm ? 'save' : 'read') && response.ok) {
      await response.clone().arrayBuffer()
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.gate = null
      p.delay = ''
    }
    return response
  }
  /** 接收 text（按钮文字前缀），返回匹配的可见按钮，未匹配时为未定义。 */
  p.button = text => [...document.querySelectorAll('button')].find(el => el.getClientRects().length && el.textContent.trim().startsWith(text))
  /** 接收 el（可选控件），返回是否点击，防止禁用按钮被视作已提交。 */
  p.click = el => {
    if (!el || el.matches(':disabled')) return false
    el.click()
    return true
  }
  /** 无参数，返回验收弹窗中的勾选控件，预览已撤销时为空。 */
  p.accept = () => document.querySelector('[role="dialog"] input[type="checkbox"]')
  /** 接收 n（number，页面任务编号），返回该卡片的快捷移列按钮。未展示时为空。 */
  p.quick = n => document.querySelector('[aria-label="移动任务 #' + n + '"]')?.parentElement.querySelector('button[title^="快捷移至"]')
  /** 接收 n（number，任务编号），返回看板是否显示完成标记。没有卡片时返回未定义。
   * 重开返回原列，不能假定旧看板与新项目都使用相同的列名。最终状态另从宿主回读。 */
  p.done = n => document.querySelector('[aria-label^="打开任务 #' + n + ' "]')?.classList.contains('line-through')
  /** 无参数，进入项目看板，返回是否已进入或发出切换指令，未就绪时返回假。 */
  p.plan = () => {
    if (document.querySelector('[data-task-board]')) return true
    const select = [...document.querySelectorAll('select')].find(el => el.closest('label')?.textContent.includes('项目区域'))
    if (!select) return p.click(p.button('计划'))
    select.value = 'plan'
    select.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  }
}

/** 接收 app（隔离宿主）、browser（浏览器）、repo（临时仓库）、data（任务样本）与 checks（布尔记录）。
 * 返回完成通知。窗口相互独立，另一窗口修改必须通过真实读写传播。步骤超时或数据不符时中止。 */
async function run(app, browser, repo, data, checks) {
  const { task, project, path, refs, sha, second } = data
  const url = app.base + '/#projects/' + encodeURIComponent(project.id)
  const route = path + 'tasks/' + task.id + '/delivery'
  const options = { wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(route) + ')' }
  const peer = await browser.tab(url, { ...options, isolated: true })
  const tab = await browser.tab(url, options)
  /** 接收 name（检查名）、expression（布尔表达式）和 page（可选目标窗口），返回完成通知。超时只报告检查名。 */
  async function check(name, expression, page = tab) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.deliveryProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（步骤名前缀）和 head（预期分支头字符串），重新核对并手动勾选。缺少结果、沿用上次勾选时失败。 */
  async function review(name, head = sha) {
    await check(name + 'Read', 'p.click(p.button("核对目标分支"))')
    await check(name + 'Fresh', 'p.accept()?.checked === false && p.button("确认移至")?.disabled === true && ' +
      'document.querySelector("[role=dialog]").innerText.includes(' + JSON.stringify(head) + ') && p.click(p.accept())')
    await check(name + 'Ready', 'p.button("确认移至")?.disabled === false && p.accept().checked')
  }
  /** 无参数，返回从宿主重读的原任务，项目失效或任务缺失时失败。 */
  async function latest() {
    const plan = await request(app.api, 'GET', path + 'plan')
    const row = plan.tasks.find(t => t.id === task.id)
    if (!row) throw new Error('任务缺失')
    return row
  }
  const cleared = '!p.accept() && !p.button("确认移至") && p.button("核对目标分支")?.disabled === false && !p.sends'
  try {
    await check('peerPlan', 'p.plan()', peer)
    await check('plan', 'p.plan()')
    await check('open', 'p.click(p.button("核实交付"))')
    await review('first')
    const other = await browser.tab('about:blank', { wait: 0 })
    try { await check('hidden', 'document.hidden && ' + cleared) } finally { await other.close() }
    await check('visible', '!document.hidden && ' + cleared)
    await review('network')
    await tab.offline(true)
    try { await check('offline', '!navigator.onLine && ' + cleared) } finally { await tab.offline(false) }
    await check('online', 'navigator.onLine && ' + cleared)
    // 在预览仍未交付时改动另一张卡片。原任务的版本保持不变，也必须作废旧读取。
    await check('delayRead', '(p.delay = "read", p.click(p.button("核对目标分支")))')
    await check('heldRead', '!!p.gate')
    await check('moveOther', 'p.click(p.quick(2))', peer)
    await check('droppedRead', cleared + ' && (p.gate.resolve(), true)')
    await check('lateRead', '!p.gate && ' + cleared)
    await review('peer')
    await check('moveAgain', 'p.quick(2)?.title.includes("完成") && p.click(p.quick(2))', peer)
    await check('revoked', cleared + ' && !document.hidden')
    const changed = await request(app.api, 'GET', path + 'plan')
    checks.unrelated = changed.tasks.some(t => t.id === second.id && t.status === 'done') &&
      changed.tasks.some(t => t.id === task.id && t.updated_at === task.updated_at && t.status === 'todo')
    // 外部工具移动引用不会必然发出项目通知。即便旧提交仍可达，服务端也须拒绝旧分支头。
    await review('beforeMove')
    const head = await advanceDeliveryHead(repo, sha)
    await check('staleSubmit', 'p.click(p.button("确认移至"))')
    await check('conflict', 'p.status === 409 && p.sends === 1 && !p.accept() && p.click(p.button("关闭并刷新"))')
    checks.unchanged = (await latest()).updated_at === task.updated_at
    await check('recheck', 'p.click(p.button("核实交付"))')
    await review('afterMove', head)
    await check('save', '(p.delay = "save", p.click(p.button("确认移至")))')
    await check('heldSave', '!!p.gate && p.status === 200 && p.sends === 2')
    const closed = await latest()
    checks.closed = closed.status === 'done' && closed.closed_by_commit === sha && closed.work.deliveries[sha]?.intent === 'closes'
    // 刷新通知先于确认回执，乙窗口在此期间重开。甲收到迟到的成功结果时不能提示已完成或再次关闭。
    await check('closedHere', '!p.button("核实交付") && !p.accept() && p.done(1)')
    await check('reopen', 'p.done(1) && p.click(p.quick(1))', peer)
    await check('reopened', 'p.done(1) === false && !p.button("核实交付")')
    await check('release', '!!p.gate && (p.gate.resolve(), true)')
    // 放行回执后再向宿主核对一次重开结果。后台标签可能暂停动画帧，不以帧回调作为读取完成的信号。
    await check('delivered', '!p.gate')
    const reopened = await latest()
    await check('noReplay', 'p.sends === 2 && !p.button("核实交付") && !document.body.innerText.includes("已移至「")')
    const active = Object.values(reopened.work.development).filter(row => row.version % 2).map(row => row.value)
    checks.history = reopened.status === 'todo' && !reopened.closed_by_commit &&
      reopened.work.deliveries[sha]?.branch === 'main' && refs.every(ref => active.includes(ref))
  } finally {
    await tab.close()
    await peer.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-acceptance-'))
const children = []
const checks = {}
let browser
try {
  const repo = await createDeliveryRepository(dir)
  const app = await startDashbord(binary, join(dir, 'data'), children, repo.env)
  const data = await prepare(app.api, repo)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await run(app, browser, repo, data, checks)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.history === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
