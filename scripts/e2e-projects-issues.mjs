#!/usr/bin/env node
/** Q25 双窗口共用临时工作台的真实草稿身份和浏览器存储。仅替换平台协议响应，不使用真实账号或向外发送内容。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 project（临时项目标识），在页面请求边界安装议题样本，无返回值。无关请求使用真实宿主。
 * 本机选择由产品代码加密和读取，观察器不读取密钥、载荷或浏览器存储。 */
function install(project) {
  const p = window.issueProbe = { reads: 0, writes: 0, closes: 0, invalid: 0 }
  const base = '/api/projects-hub/' + project
  const caps = { provider: 'github', provider_label: 'GitHub', repo_path: 'sample/issues', authed: true }
  const issue = { number: 7, title: '平台标题', import_id: 'sample-issue', state: 'open', imported: true, labels: null, author: '', comments: 0,
    updated_at: new Date().toISOString(), web_url: 'https://example.invalid/sample/issues/7', close_version: 'b'.repeat(64) }
  const remote = { title: issue.title, body: '平台正文', labels: [], state: 'open' }
  const local = { ...remote, title: '本机标题' }
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）、init（请求配置），返回平台协议样本或宿主原响应。意外的写操作只计数并拒绝。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(base + '/')) return send(input, init)
    const path = url.pathname.slice(base.length)
    if (path === '/remote/capabilities') return Response.json(caps)
    if (!path.startsWith('/collab/')) return send(input, init)
    if (path === '/collab/prs') return Response.json({ ...caps, prs: [] })
    if (path === '/collab/issues') return Response.json({ ...caps, issues: [issue] })
    if (path === '/collab/issues/7/close') p.closes++
    if (path === '/collab/issues/7/exchange') {
      const body = JSON.parse(init?.body ?? await input.clone().text())
      if (body.import_id === issue.import_id && !body.token && Object.keys(body).length === 1) {
        const token = (++p.reads).toString(16).padStart(64, '0')
        const preview = { import_id: issue.import_id, issue_number: 7, provider: caps.provider, account: 'sample',
          writable: true, url: issue.web_url, token, remote }
        if (!p.creating) Object.assign(preview, { task_number: 3, local,
          changes: { title: 'both', body: 'same', labels: 'same', state: 'same' } })
        if (p.hold) {
          // 即使窗口已经取消，也交付旧结果，检查应用是否主动丢弃。
          p.gate = Promise.withResolvers()
          await p.gate.promise
          p.gate = null
          p.hold = false
        }
        return Response.json(preview)
      }
      p.writes++
      // 唯一允许的确认是本次预览中的标题拉取。首次模拟另一端已导入，未应用选择。
      if (body.import_id === issue.import_id && body.token === p.reads.toString(16).padStart(64, '0') &&
        body.creating === !!p.creating && !body.confirm_remote && !body.accepted &&
        Object.keys(body.choices).length === 1 && body.choices.title === 'pull') {
        const existed = !!p.creating
        p.creating = false
        return Response.json({ existed, task: { id: issue.import_id, number: 3, project_id: project,
          title: existed ? local.title : remote.title, status: 'todo', work: { issue: { key: issue.import_id, number: 7 } } } })
      }
    }
    p.invalid++
    return Response.json({ error: '未预期的平台操作' }, { status: 409 })
  }
  /** 接收 text（按钮全文）和 root（可选范围），返回可见可用的匹配按钮或空值，无异常。 */
  p.button = (text, root = document) => [...root.querySelectorAll('button')].find(el =>
    el.getClientRects().length && !el.matches(':disabled') && el.textContent.trim() === text)
  /** 接收 el（可选控件），点击一次并返回是否触发。缺失或禁用时返回假。 */
  p.click = el => {
    if (!el || el.matches(':disabled')) return false
    el.click()
    return true
  }
  /** 无参数，返回当前弹窗，避免将列表中的重新比较误作窗口内重试。 */
  p.dialog = () => document.querySelector('[role="dialog"]')
  /** 无参数，返回在线标题方向控件，离线或读取中返回空。 */
  p.title = () => p.dialog()?.querySelector('[aria-label="标题更新方向"]')
  /** 接收 value（方向字符串），选择后返回是否成功。选项不可用时不强制赋值。 */
  p.choose = value => {
    const el = p.title()
    if (!el || ![...el.options].some(row => row.value === value && !row.disabled)) return false
    el.value = value
    el.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  }
  /** 接收 name（方向中文名），返回对应的本机选择行。两份记录共享议题身份，只按方向区分。 */
  p.row = name => [...document.querySelectorAll('span')].find(el =>
    el.textContent === '议题 #7 · 本机选择待核对 · 标题' + name)?.parentElement
  /** 无参数，使用宿主项目导航打开协作页，返回是否发送。项目未就绪时不切换。 */
  p.open = () => {
    if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== project) return false
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: project, ref: 'tab:collab' } }))
    return true
  }
}

/** 接收 app（隔离宿主）、browser（临时浏览器）、id（项目键）和 checks（布尔结果表）。返回完成信号，超时只记录步骤名。 */
async function run(app, browser, id, checks) {
  /** 接收 page（目标标签）、name（步骤名）、expression（页面条件），返回完成通知。只接受明确为真的结果。 */
  async function check(page, name, expression) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.issueProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（步骤前缀）和 dir（方向值），返回已保存选择的标签页。标签必须共享同源存储，不能使用独立无痕上下文。 */
  async function open(name, dir) {
    const page = await browser.tab(app.base + '/#projects/' + id, {
      wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(id) + ')',
    })
    await check(page, name + 'Tab', 'p.open()')
    await check(page, name + 'List', 'p.click(p.button("Issues"))')
    await check(page, name + 'View', 'p.click(p.button("比较更新"))')
    await check(page, name + 'Clean', 'p.title()?.value === "" && p.choose(' + JSON.stringify(dir) + ')')
    await check(page, name + 'Save', 'p.click(p.button("仅保存本机选择"))')
    await check(page, name + 'Local', '!p.dialog() && !p.writes && !p.invalid && !!p.row("' + (dir === 'push' ? '写回' : '拉取') + '")')
    return page
  }
  const left = await open('left', 'push')
  // 开发环境可重复挂载读取效果，只比较另一窗口保存前后的请求增量。
  const initial = await left.eval('issueProbe.reads')
  const right = await open('right', 'pull')
  /** 接收 name（步骤名）和 expression（右侧窗口条件），返回完成通知。超时由统一检查抛出。 */
  const step = (name, expression) => check(right, name, expression)
  const both = '!!p.row("写回") && !!p.row("拉取")'
  const restore = 'p.click(p.button("重新比较", p.row("写回")))'
  const checkbox = 'p.dialog()?.querySelector("input[type=checkbox]")'
  try {
    await check(left, 'observed', both + ' && !p.writes && p.reads === ' + initial)
    await step('both', both + ' && !p.writes')
    await step('ordinary', 'p.click(p.button("比较更新"))')
    await step('neutral', 'p.title()?.value === "" && !p.dialog().innerText.includes("已恢复") && p.click(p.button("取消", p.dialog()))')
    await step('push', restore)
    await step('authorize', 'p.title()?.value === "push" && p.click(' + checkbox + ')')
    await step('authorized', '!!p.button("确认写回")')
    await right.offline(true)
    try { await step('offline', '!navigator.onLine && !p.title() && !p.button("确认写回")') } finally { await right.offline(false) }
    await step('online', 'navigator.onLine && !p.writes && !p.title() && p.click(p.button("取消", p.dialog()))')
    await step('delay', '(p.hold = true, ' + restore + ')')
    await step('waiting', '!!p.gate')
    const other = await browser.tab('about:blank', { wait: 0 })
    try { await step('hidden', 'document.hidden && !p.title()') } finally { await other.close() }
    await step('visible', '!document.hidden && (p.gate.resolve(), true)')
    await step('late', '!p.gate && !p.title() && !p.writes && p.click(p.button("重新比较", p.dialog()))')
    await step('unchecked', 'p.title()?.value === "push" && ' + checkbox + '?.checked === false && p.click(p.button("取消", p.dialog()))')
    await step('duplicate', '(p.creating = true, p.click(p.button("重新比较", p.row("拉取"))))')
    await step('create', 'p.title()?.value === "pull" && p.click(p.button("创建任务"))')
    await step('preserved', both + ' && p.writes === 1 && p.dialog().innerText.includes("已有任务") && p.click(p.button("重新比较", p.dialog()))')
    await step('pull', 'p.title()?.value === "pull" && p.click(p.button("确认拉取"))')
    const single = '!p.row("拉取") && !!p.row("写回")'
    await step('consumed', single + ' && !p.dialog() && p.writes === 2')
    await check(left, 'removed', single + ' && !p.writes')
    await step('resume', restore)
    await step('ready', 'p.title()?.value === "push" && p.click(' + checkbox + ')')
    await check(left, 'removeOther', 'p.click(p.button("移除选择", p.row("写回")))')
    await step('withdrawn', '!p.dialog() && !p.row("写回") && document.body.innerText.includes("已被移除或替换")')
    await step('close', 'p.click(document.querySelector(\'button[title="只关闭平台议题"]\'))')
    await step('prompt', '!!p.button("关闭 Issue")')
    await right.offline(true)
    try { await step('closeOffline', '!navigator.onLine') } finally { await right.offline(false) }
    await step('closeRetry', 'navigator.onLine && p.click(p.button("关闭 Issue"))')
    await step('safe', 'document.body.innerText.includes("请重新核对议题后再关闭") && !p.closes && p.writes === 2 && !p.invalid')
    await check(left, 'quiet', '!p.dialog() && !p.row("写回") && !p.row("拉取") && !p.invalid && !p.writes && !p.closes')
  } finally {
    await right.close()
    await left.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-issues-'))
const children = []
const checks = {}
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const root = await emptyWorkspace(app.api)
  const result = await request(app.api, 'POST', root + 'remote/import', {
    mode: 'reference', items: [{ name: '议题样本', repo_url: 'https://example.invalid/team/issues.git' }],
  })
  const id = result.results[0]?.project?.id
  if (!id) throw new Error('临时项目未导入')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await run(app, browser, id, checks)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.quiet === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
