#!/usr/bin/env node
/** Q41–Q43 浏览器核对。临时仓库无远端，真实运行一次只读检查。计数和运行标识仅留在当前窗口，
 * 报告只输出检查项和宿主摘要，按本机运行态排除同步与备份。 */
import assert from 'node:assert/strict'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 id（临时项目标识字符串）、baseline（布尔值，旧宿主对照），安装页面观察函数，无返回值。禁止发送实际提交。 */
function install(id, baseline) {
  const root = '/api/projects-hub/' + id
  const p = window.ciProbe = { starts: 0, results: [], changes: 0, wrong: 0 }
  const send = window.fetch.bind(window)
  const repository = 'https://forge.invalid/team/demo'
  const source = 'a'.repeat(64)
  const run = { id: 7, name: '流水线样本', run_number: 31, run_attempt: 1, workflow_id: 6,
    event: 'push', status: 'completed', conclusion: 'failure', head_branch: 'main', head_sha: 'c'.repeat(40),
    revision: 'v1', created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
    display_title: '远端运行核对', html_url: repository + '/actions/runs/7' }
  p.previews = 0
  p.writes = []
  p.saves = []
  p.account = 1
  /** 接收 path（项目下相对地址字符串）和 body（操作请求对象），返回模拟平台响应。
   * 所有远端操作都在浏览器内终止。来源摘要刻意保持不变，以覆盖同一账号更换凭据的情况。 */
  function platform(path, body) {
    if (path === '/ci/local') return Response.json({ source, provider: 'github', authed: true, workflows: [],
      account_name: 'member' + p.account, repo: { github_repo: 'team/demo' }, repo_path: 'team/demo', web_url: repository })
    if (path === '/ci/workflows') return Response.json({ workflows: [] })
    if (path === '/ci/runs') {
      p.loaded = p.account
      return Response.json({ runs: [run], total: 1, provider: 'github', source })
    }
    if (path === '/ci/runs/7/jobs') return Response.json([])
    if (path === '/ci/runs/7/artifacts') return Response.json({ total_count: 1, artifacts: [{ name: '交付样本', size_in_bytes: 123, expired: true }] })
    if (body?.action === 'rerun' && body.source === source && body.revision === run.revision) {
      if (path === '/ci/runs/7/actions/preview') {
        const approval = 'preview-' + ++p.previews
        return Response.json({ ...body, approval, repository: p.mismatch ? repository + '-other' : repository,
          account: 'member' + p.account, run_id: run.id, attempt: run.run_attempt, sha: run.head_sha, branch: run.head_branch })
      }
      if (path === '/ci/runs/7/actions/confirm') {
        p.writes.push(body.approval)
        return Response.json({ accepted: true })
      }
    }
    p.wrong++
    return new Response(null, { status: 409 })
  }
  /** 接收 input（请求或地址）与 init（可选网络配置），返回原响应。只暂停回包，不阻塞本机仓库操作锁。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(root + '/')) return send(input, init)
    const path = url.pathname.slice(root.length)
    // 故意延迟一份字段全部匹配的成功回执，确保页面根据授权变化拒绝它。所有发布写入都在页面内终止。
    if (path.startsWith('/release') && (init?.method || input.method) === 'POST') {
      if (path !== '/release/plans') {
        p.wrong++
        return new Response(null, { status: 409 })
      }
      const body = JSON.parse(init?.body ?? await input.clone().text())
      if (body.push || body.create_release || !body.request_id || body.notes !== '保留说明') p.wrong++
      p.saves.push(body.request_id)
      if (p.saves.length === 1) {
        p.pendingSave = Promise.withResolvers()
        await p.pendingSave.promise
      }
      return Response.json({ id: 'b'.repeat(64), project_id: id, request_id: body.request_id,
        target: body.target, tag: body.version, sha: body.sha })
    }
    if (baseline && path === '/release') {
      const reply = await send(input, init)
      if (!reply.ok) return reply
      const data = await reply.json()
      if ('project_id' in data) throw new Error('请使用新版严格演练')
      return Response.json({ ...data, project_id: id })
    }
    if (p.remote && path.startsWith('/ci/') && !path.startsWith('/ci/check/')) {
      const body = (init?.method || input.method) === 'POST' ? JSON.parse(init?.body ?? await input.clone().text()) : undefined
      return platform(path, body)
    }
    if (path === '/git/history' && (init?.method || input.method) === 'POST') {
      p.changes++
      return new Response(null, { status: 409 })
    }
    if (path === '/ci/check/launch') p.starts++
    // 旧版对照先原样交付缺字段的预览，确认页面拒绝。后续只在临时页面模拟新增的三个回显字段，
    // 不伪造脚本、启动票据、运行号或成功状态。严格模式不补字段。
    const evidence = path === '/ci/check/preview' || path === '/ci/check/result'
    const body = baseline && evidence ? JSON.parse(init?.body ?? await input.clone().text()) : undefined
    let response = await send(input, init)
    if (body && response.ok) {
      const data = await response.clone().json()
      if ('project_id' in data || 'purpose' in data || 'history' in data) throw new Error('请使用新版严格演练')
      if (p.legacyRejected) response = Response.json({ ...data, project_id: id, purpose: body.purpose, history: body.history })
    }
    if (response.ok && path === '/git/history/preview') {
      p.history = (await response.clone().json()).token
    }
    if (response.ok && path === '/ci/check/result') {
      const view = await response.clone().json()
      if (!view.run_id || view.history !== p.history || view.project_id !== id || view.purpose !== 'commit' ||
        view.script.id !== 'make:verify' || !view.root || !view.digest || view.token) p.wrong++
      p.results.push(view.run_id)
      if (p.hold) {
        p.hold = false
        p.gate = Promise.withResolvers()
        await p.gate.promise
        p.gate = null
      }
    }
    return response
  }
  /** 接收 tab（项目页签字符串），返回是否发出页面导航。详情未挂载时无副作用。 */
  p.open = tab => document.querySelector('[data-project-detail]')?.dataset.projectDetail === id &&
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: id, ref: 'tab:' + tab } }))
  /** 无参数，返回当前弹窗或空值，无异常。 */
  p.dialog = () => document.querySelector('[role="dialog"],[role="alertdialog"]')
  /** 接收 label（按钮标题字符串），返回可见按钮或空值，保留禁用状态供断言读取。 */
  p.button = label => [...(p.dialog() || document).querySelectorAll('button')].find(node =>
    node.getClientRects().length && node.innerText.trim() === label)
  /** 接收 node（按钮或复选框元素），仅在控件可用时点击一次，返回是否点击成功。 */
  p.click = node => {
    if (!node || node.matches(':disabled')) return false
    node.click()
    return true
  }
  /** 接收 selector（控件选择器字符串）和 value（输入字符串），返回是否成功填写。等待脚本列表时不发空选项。 */
  p.fill = (selector, value) => {
    const node = (p.dialog() || document).querySelector(selector)
    if (!node || node.disabled || node.options && ![...node.options].some(option => option.value === value)) return false
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(node), 'value').set.call(node, value)
    node.dispatchEvent(new Event(node.options ? 'change' : 'input', { bubbles: true }))
    return true
  }
  /** 无参数，返回提交前本机检查复选框或空值。只匹配用途，不能误点改写历史确认。 */
  p.check = () => [...(p.dialog()?.querySelectorAll('label') || [])].find(row =>
    row.innerText.includes('提交前运行本地检查'))?.querySelector('input[type=checkbox]')
  /** 无参数，返回指定运行的展开按钮或空值，不依赖页面上其他项目的菜单序号。 */
  p.row = () => [...document.querySelectorAll('button')].find(node => node.innerText.includes('远端运行核对'))
  /** 无参数，模拟同一来源下的账号凭据轮换，返回设置事件派发结果。 */
  p.rotate = () => {
    p.account++
    return window.dispatchEvent(new CustomEvent('dashbord:settings-changed', { detail: { domain: 'git' } }))
  }
}

/** 接收 tab（浏览器页）与 checks（脱敏结果对象），返回按名称核对页面条件的函数。只记录步骤名，失败不打印页面正文。 */
function observer(tab, checks) {
  /** 接收 name（断言名字符串）、expression（页面表达式字符串），返回异步完成信号。条件超时或页面异常则失败。 */
  return async function check(name, expression) {
    checks[name] = await tab.until('((p) => !!p && !!(' + expression + '))(window.ciProbe)', 12000) === true
    assert.ok(checks[name], name)
  }
}

/** 接收 browser（浏览器）、check（异步页面断言）与 name（场景名字符串），返回完成信号。必须真实观察到隐藏和恢复。 */
async function switchTab(browser, check, name) {
  const other = await browser.tab('about:blank', { wait: 0 })
  try {
    await check(name + 'Hidden', 'document.hidden')
  } finally {
    await other.close()
  }
  await check(name + 'Visible', '!document.hidden')
}

/** 接收 tab（项目页面）、browser（浏览器）与 checks（结果对象），返回异步完成信号。
 * 只允许一次启动。恢复后在复核回包到达之前观察确认按钮，防止用瞬时通过状态绕过阻断。 */
async function localCheck(tab, browser, checks) {
  const check = observer(tab, checks)
  const preview = 'p.click(p.button("预览影响"))'
  const passed = 'p.button("复核结果") && p.button("确认执行")?.disabled === false'
  await check('changes', 'p.open("changes")')
  await check('message', 'p.fill("textarea[placeholder^=输入提交说明]", "交付前核对")')
  await check('staged', 'p.click(p.button("核对提交 (1)"))')
  await check('preview', preview)
  await check('enabled', 'p.click(p.check())')
  await check('selected', 'p.fill("select[aria-label=本地检查脚本]", "make:verify")')
  await check('checkPreview', 'p.click(p.button("预览检查"))')
  if (baseline) {
    await check('legacyBlocked', 'p.dialog()?.innerText.includes("预览与项目、脚本或操作不一致") && !p.starts && p.button("确认执行")?.disabled')
    await tab.eval('window.ciProbe.legacyRejected = true')
    await check('retryList', 'p.click(p.button("重新读取"))')
    await check('retrySelection', 'p.fill("select[aria-label=本地检查脚本]", "make:verify")')
    await check('retryPreview', 'p.click(p.button("预览检查"))')
  }
  await check('launch', 'p.click(p.button("授权并运行一次"))')
  await check('initialPass', passed)
  await tab.eval('window.ciProbe.hold = true')
  await switchTab(browser, check, 'commit')
  await check('retained', 'p.dialog()?.querySelector("textarea")?.value === "交付前核对" && !p.button("确认执行")')
  await check('reopen', preview)
  await check('waiting', 'p.gate && p.check()?.checked && p.button("确认执行")?.disabled && !p.button("复核结果")')
  await tab.eval('window.ciProbe.gate.resolve()')
  await check('rechecked', passed)
  await check('sameRun', 'p.results.length === 2 && p.results[0] === p.results[1] && !p.wrong && p.starts === 1')
  await check('edit', 'p.click(p.button("返回修改"))')
  await check('newMessage', 'p.fill("textarea", "修改提交说明")')
  await check('newPreview', preview)
  await check('newBlocked', 'p.check()?.checked && p.button("确认执行")?.disabled && p.button("预览检查") && !p.button("复核结果")')
  await check('noReplay', 'p.results.length === 2 && p.starts === 1 && !p.changes')
  await check('close', 'p.click(p.button("取消"))')
}

/** 接收 tab（项目页）与 checks（断言结果表），返回异步完成信号。仅允许确认当前账号最后一次预览，
 * 验证失效时主动点击宿主遗留的确认框，避免只凭按钮隐藏推断没有请求。 */
async function remoteCheck(tab, checks) {
  const check = observer(tab, checks)
  /** 接收 name（步骤名字符串），打开指定运行的操作菜单，返回预览请求发出信号，找不到入口则失败。 */
  async function preview(name) {
    await check(name + 'Menu', 'p.click(p.row()?.parentElement.querySelector("button:not(:first-child)"))')
    await check(name + 'Preview', 'p.click(p.button("全部重新运行") || [...document.querySelectorAll("[role=menuitem]")].find(n => n.innerText.trim() === "全部重新运行"))')
  }
  await tab.eval('window.ciProbe.remote = true')
  await check('ci', 'p.open("ci")')
  await check('run', 'p.click(p.row())')
  await check('artifact', 'document.body.innerText.includes("交付样本") && document.body.innerText.includes("已过期") && [...document.links].some(a => a.innerText.includes("前往平台核对与下载") && a.href === "https://forge.invalid/team/demo/actions/runs/7")')
  await tab.eval('window.ciProbe.mismatch = true')
  await preview('wrongRepo')
  await check('wrongRepoBlocked', 'p.previews === 1 && document.body.innerText.includes("仓库、运行目标或操作不匹配") && !p.dialog()')
  await tab.eval('window.ciProbe.mismatch = false')
  await preview('old')
  await check('oldPrompt', 'p.button("重新运行全部作业") && document.body.innerText.includes("member1 · main")')
  await tab.eval('window.ciProbe.rotate()')
  await check('accountChanged', 'p.loaded === 2')
  await check('oldConfirm', 'p.click(p.button("重新运行全部作业"))')
  await check('revoked', '!p.dialog() && !p.writes.length && document.body.innerText.includes("执行权限或运行列表已变化")')
  await preview('current')
  await check('currentPrompt', 'document.body.innerText.includes("member2 · main") && p.click(p.button("重新运行全部作业"))')
  await check('oneAction', 'p.previews === 3 && p.writes.length === 1 && p.writes[0] === "preview-3" && !p.wrong')
}

/** 接收 tab（项目页）和 checks（断言结果表），返回异步完成信号。模拟授权变化后收到旧保存回执，
 * 只允许用户主动再次保存，核对新请求号和草稿保留。超时或写入次数异常即失败。 */
async function releaseCheck(tab, checks) {
  const check = observer(tab, checks)
  await check('release', 'p.open("release")')
  await check('newPlan', 'p.click(p.button("新建版本计划"))')
  await check('notes', 'p.button("仅保存计划") && !p.button("仅保存计划").disabled && p.fill("textarea", "保留说明")')
  await check('save', 'p.click(p.button("仅保存计划"))')
  await check('pending', 'p.pendingSave && p.button("仅保存计划")?.disabled')
  await tab.eval('window.ciProbe.rotate(); window.ciProbe.pendingSave.resolve()')
  await check('kept', 'p.dialog()?.innerText.includes("请到发布中心核对最新进度") && p.dialog().querySelector("textarea")?.value === "保留说明" && p.saves.length === 1')
  await check('saveAgain', 'p.click(p.button("仅保存计划"))')
  await check('confirmed', '!p.dialog() && document.body.innerText.includes("版本计划已保存") && p.saves.length === 2 && p.saves[0] !== p.saves[1] && !p.wrong && !p.changes')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const baseline = process.argv[3] === '--baseline'
assert.ok(process.argv.length <= 3 || baseline && process.argv.length === 4, '不支持的 CI 演练参数')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-ci-'))
const children = []
const checks = {}
let browser
try {
  const sample = await createDeliveryRepository(dir)
  const app = await startDashbord(binary, join(dir, 'data'), children, { ...sample.env, GIT_ALLOW_PROTOCOL: '' })
  const root = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', root + 'import', { dirs: [sample.repo] })
  const id = item.project?.id
  assert.ok(id && item.project.local_dir === sample.repo)
  const path = root + encodeURIComponent(id)
  await writeFile(join(sample.repo, 'delivery.txt'), 'approved\n')
  const staged = await request(app.api, 'POST', path + '/git/stage', { paths: ['delivery.txt'] })
  assert.ok(staged.status.head_sha === sample.before && staged.status.files[0]?.staged)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const tab = await browser.tab(app.base + '/#projects/' + id, {
    wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(id) + ',' + baseline + ')',
  })
  await localCheck(tab, browser, checks)
  await remoteCheck(tab, checks)
  await releaseCheck(tab, checks)
  const { runs } = await request(app.api, 'GET', path + '/console')
  checks.uniqueHistory = runs.length === 1 && runs[0].local_ci === 'commit' && runs[0].status === 'success' &&
    await tab.eval('window.ciProbe.results[0]') === runs[0].id
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.uniqueHistory && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, simulatedEcho: baseline, checks, passed: !!passed }))
if (!passed) process.exitCode = 1
