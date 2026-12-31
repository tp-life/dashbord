#!/usr/bin/env node
/** Q33 使用独立工作台和同仓库的模拟账号。平台读写在页面内截获，禁止把评论、建单和回执请求转给真实平台。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 id（临时项目键字符串），无返回值。为同一来源模拟账号变化，身份不一致时拒绝确认，避免误报成功。 */
function install(id) {
  const p = window.reviewProbe = { account: 1, writes: [], reads: [], invalid: 0, loaded: 0, previews: 0 }
  const base = '/api/projects-hub/' + id
  const caps = { provider: 'github', provider_label: 'GitHub', repo_path: 'sample/team', authed: true,
    review_source: 'a'.repeat(64), review_actions: ['comment'], review_create: true }
  const pr = { number: 7, title: '账号核对', source_key: caps.review_source, object_id: '71', state: 'open',
    source_branch: 'topic', target_branch: 'main', draft: false, head_sha: 'b'.repeat(40),
    web_url: 'https://example.invalid/sample/team/pull/7', updated_at: new Date().toISOString() }
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）及 init（请求选项），返回平台样本或本机原响应，未知平台操作计错并拦截。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(base + '/')) return send(input, init)
    const path = url.pathname.slice(base.length)
    if (path === '/remote/capabilities') {
      p.loaded = p.account
      return Response.json(caps)
    }
    if (!path.startsWith('/collab/')) return send(input, init)
    if (path === '/collab/prs') return Response.json({ ...caps, prs: [pr] })
    if (path === '/collab/branches') return Response.json({ branches: ['main', 'topic'], more: false })
    const match = path.match(/^\/collab\/(proposals|prs\/7\/review)\/(preview|confirm|receipt)$/)
    if (match) {
      const [, kind, step] = match
      const body = JSON.parse(init?.body ?? await input.clone().text())
      const login = 'member' + p.account
      // 同一账号在切网后重新预览也必须得到新票据，不能让旧票据恰好命中新一轮样本。
      if (step === 'preview') p.previews++
      const ticket = kind + '-' + login + '-' + p.previews
      const create = kind === 'proposals'
      let result
      if (step === 'preview') {
        result = { ...pr, ...(create && { ...body.proposal, number: 0, object_id: '' }),
          action: body.action, project_id: id, base_sha: 'c'.repeat(40), provider: caps.provider,
          repo: caps.repo_path, account: login, login, ticket }
      } else if (step === 'confirm' && body.ticket === ticket && body.body === '保留原文') {
        p.writes.push(ticket)
        result = { ticket, outcome: 'done', message: '写入已完成' }
      } else if (step === 'receipt' && body.ticket === p.writes[0] && Object.keys(body).length === 1) {
        p.reads.push(body.ticket)
        // 查询断线只影响本次读取。后续必须由用户主动查询，同一票据对应的平台写入次数始终为一。
        if (p.reads.length === 1) throw new TypeError('模拟查询连接中断')
        result = { ticket: body.ticket, outcome: 'done', message: '核对完成' }
      }
      if (result) {
        // 旧账号的响应已生成，直到页面收到下一次设置通知才交付，确保覆盖回执先发后到的窗口。
        if (p.hold === step) {
          p.gate = Promise.withResolvers()
          p.hold = ''
          await p.gate.promise
          p.gate = null
        }
        return Response.json(result)
      }
    }
    p.invalid++
    return new Response(null, { status: 409 })
  }
  /** 无参数，返回宿主是否已接收协作页导航，项目未就绪时继续等待。 */
  p.open = () => {
    if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== id) return false
    return window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: id, ref: 'tab:collab' } }))
  }
  /** 无参数，切换模拟账号并返回设置通知结果，仓库、提交和账号配置标识保持不变。 */
  p.switch = () => {
    p.account++
    return window.dispatchEvent(new CustomEvent('dashbord:settings-changed', { detail: { domain: 'git' } }))
  }
  /** 无参数，模拟断网和恢复联网并返回真。两个事件连续到达，覆盖页面尚未重新渲染的间隔。 */
  p.reconnect = () => {
    window.dispatchEvent(new Event('offline'))
    window.dispatchEvent(new Event('online'))
    return true
  }
  /** 无参数，模拟冻结页面从历史恢复，返回事件是否正常送达。旧查询即使成功也不能清理当前草稿。 */
  p.restore = () => {
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }))
    return window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
  }
  /** 无参数，返回当前弹窗或空值，避免命中列表的控件。 */
  p.dialog = () => document.querySelector('[role="dialog"]')
  /** 接收 label（按钮文字字符串），返回匹配的可用按钮或空值。 */
  p.button = label => Array.from((p.dialog() || document).querySelectorAll('button')).find(node =>
    !node.disabled && node.getClientRects().length && node.innerText.trim() === label)
  /** 接收 node（可能为空的控件元素），返回是否完成一次点击，未就绪时由调用方重试。 */
  p.click = node => {
    if (!node || node.disabled) return false
    node.click()
    return true
  }
  /** 无参数，写入分支、标题和正文，返回表单是否已就绪。缺少输入框时不填写。 */
  p.fill = () => {
    const dialog = p.dialog()
    const body = dialog?.querySelector('textarea')
    if (!body) return false
    /** 接收 node（文本控件）、value（字符串），无返回值。通过原生事件让页面保存本轮编辑，缺少控件则抛错。 */
    function input(node, value) {
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(node), 'value').set.call(node, value)
      node.dispatchEvent(new Event('input', { bubbles: true }))
    }
    if (dialog.querySelector('input[list]')) {
      const [source, target, title] = dialog.querySelectorAll('input.ui-input')
      input(source, 'topic')
      input(target, 'main')
      input(title, '新请求')
    }
    input(body, '保留原文')
    return true
  }
}

/** 接收 app（本机服务）、browser（浏览器）、id（项目键）、checks（结果表）及 create（是否建单）。
 * 返回异步完成信号。每种操作使用独立上下文，失败只记录步骤名，禁止输出草稿、账号和票据。 */
async function exercise(app, browser, id, checks, create) {
  const tab = await browser.tab(app.base + '/#projects/' + id, {
    wait: 0, isolated: true, before: '(' + install.toString() + ')(' + JSON.stringify(id) + ')',
  })
  /** 接收 suffix（步骤名）和 expression（页面条件字符串），返回完成信号，超时抛错。 */
  async function check(suffix, expression) {
    const name = (create ? 'proposal' : 'review') + suffix
    checks[name] = await tab.until('((p) => !!p && !!(' + expression + '))(window.reviewProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  const confirm = create ? '确认创建 PR' : '确认发表评论'
  const preview = 'p.click(p.button("核对并预览"))'
  const acknowledge = 'p.click(p.dialog()?.querySelector("input[type=checkbox]"))'
  const editable = 'p.dialog()?.querySelector("textarea")?.value === "保留原文" && p.button("核对并预览")'
  const pending = 'p.button("查询回执") && !p.dialog().textContent.includes("@member") && !p.dialog().querySelector("input[type=checkbox]") && !p.button("核对并预览") && p.writes.length === 1'
  try {
    await check('Tab', 'p.open()')
    await check('Open', 'p.click(p.button("' + (create ? '新建 PR' : '评审') + '"))')
    await check('Draft', 'p.fill()')
    if (create) {
      await check('Save', 'p.click(p.button("存为本机草稿"))')
      await check('Saved', 'p.dialog()?.textContent.includes("当前内容已保存")')
    }
    await check('Hold', '(p.hold = "preview", ' + preview + ')')
    await check('Switch', 'p.gate && p.switch()')
    await check('Reloaded', 'p.loaded === 2 && (p.gate.resolve(), true)')
    await check('Late', '!p.gate && !p.writes.length && ' + editable)
    await check('Preview', preview)
    await check('Approve', acknowledge)
    await check('Invalidate', 'p.button("' + confirm + '") && p.switch()')
    await check('Revoked', 'p.loaded === 3 && !p.writes.length && ' + editable)
    await check('NetworkPreview', preview)
    await check('NetworkApprove', acknowledge)
    await check('Reconnect', 'p.button("' + confirm + '") && p.reconnect()')
    await check('NetworkRevoked', 'p.previews === 3 && !p.writes.length && ' + editable)
    await check('Renew', preview)
    await check('Account', 'p.dialog().textContent.includes("@member3") && ' + acknowledge)
    await check('Send', '(p.hold = "confirm", p.click(p.button("' + confirm + '")))')
    await check('Sent', 'p.gate && p.writes.length === 1 && p.switch()')
    await check('Changed', 'p.loaded === 4 && (p.gate.resolve(), true)')
    await check('Uncertain', '!p.gate && !p.reads.length && !p.button("' + confirm + '") && ' + pending)
    await check('ReadLost', 'p.click(p.button("查询回执"))')
    await check('ReadFailed', 'p.reads.length === 1 && ' + pending)
    await check('ReadHold', '(p.hold = "receipt", p.click(p.button("查询回执")))')
    await check('Restore', 'p.gate && p.reads.length === 2 && p.restore() && (p.gate.resolve(), true)')
    await check('LateReceipt', '!p.gate && p.reads.length === 2 && ' + pending)
    if (create) await check('Retained', 'Object.keys(localStorage).filter(k => k.startsWith("dashbord.projects.proposal.v1.")).length === 1')
    await check('Query', 'p.click(p.button("查询回执"))')
    await check('Done', '!p.dialog() && !p.invalid && p.previews === 4 && p.reads.length === 3 && p.writes.length === 1 && p.reads.every(ticket => ticket === p.writes[0])')
    if (create) await check('Clean', '!Object.keys(localStorage).some(k => k.startsWith("dashbord.projects.proposal.v1."))')
  } finally {
    await tab.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-reviews-'))
const children = []
const checks = {}
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const root = await emptyWorkspace(app.api)
  // 协作页要求项目有关联仓库。只登记保留域名的引用，禁止克隆和网络探测。
  const result = await request(app.api, 'POST', root + 'remote/import', {
    mode: 'reference', items: [{ name: '评审样本', repo_url: 'https://example.invalid/sample/team.git' }],
  })
  const id = result.results[0]?.project?.id
  if (!id) throw new Error('临时项目未导入')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  for (const create of [false, true]) await exercise(app, browser, id, checks, create)
  checks.noErrors = !browser.errors.length
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.noErrors === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
