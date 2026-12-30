#!/usr/bin/env node
/** 项目访问联验。先在临时桌面工作台建立样本，再以限制执行的服务器配置重开同一临时库。
 * 所有授权变更均走宿主公开接口。口令只在临时进程和登录表单内使用，报告不记录口令、路径、标识或业务正文。
 * 项目、任务与版本计划沿用原同步通道。执行权限、登录态、临时目录和报告属于本机状态，不参与同步或备份。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'
import { createDeliveryRepository, prepareReleasePlan, verifyUnreleased } from './lib/project-delivery.mjs'

/** 接收 api（临时工作台请求函数）和 repo（独立仓库对象），返回无仓库、仅远端和带计划的本地项目样本。
 * 远端只登记保留域名，不访问代码平台。任一项目身份、初始状态或计划不符即终止。 */
async function seed(api, repo) {
  const base = await emptyWorkspace(api)
  const empty = await request(api, 'POST', base + 'empty', { name: '访问测试项目', operation_id: randomUUID() })
  const task = await request(api, 'POST', base + encodeURIComponent(empty.id) + '/tasks', {
    title: '只供临时页面核对的任务', status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
  })
  const [local] = await request(api, 'POST', base + 'import', { dirs: [repo.repo] })
  const remote = await request(api, 'POST', base + 'remote/import', {
    mode: 'reference', items: [{ name: '未克隆样本', repo_url: 'https://example.invalid/team/access.git' }],
  })
  const ref = remote.results[0]?.project
  const ids = [empty.id, local.project?.id, ref?.id]
  if (!ids.every(Boolean) || new Set(ids).size !== 3 || !task.id || task.project_id !== empty.id || local.project.local_dir !== repo.repo ||
      remote.mode !== 'reference' || !ref.repo_remote || ref.local_dir) throw new Error('样本身份不符')
  const path = base + encodeURIComponent(local.project.id) + '/'
  const { confirmed, input } = await prepareReleasePlan(api, { ...repo, path, project: local.project.id, head: repo.before })
  return { confirmed, task, view: { empty: empty.id, name: empty.name, title: task.title, remote: ref.id,
    local: local.project.id, sha: input.sha, notes: input.notes, plan: confirmed.plan } }
}

/** 接收 view（合成项目的展示样本），在工作台启动前安装只读观察器，无返回值。使用真实宿主响应，网络错误原样传播。
 * 只累计项目请求，不采集请求体或认证头。登录和功能设置由独立控制方处理，不计作项目写入。 */
function observe(view) {
  const p = window.accessProbe = { view, writes: 0, denied: 0 }
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）与 init（可选请求配置），异步返回原响应。仅检查同源项目请求的方法和状态。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const project = url.origin === location.origin && url.pathname.startsWith('/api/projects-hub/')
    if (project && !['GET', 'HEAD'].includes(init?.method || input.method || 'GET')) p.writes++
    const response = await send(input, init)
    if (project && response.status === 401) p.denied++
    return response
  }
  /** 接收 key（项目样本键名），返回当前实际详情是否匹配。空白页和旧项目均返回假。 */
  p.here = key => document.querySelector('[data-project-detail]')?.dataset.projectDetail === view[key]
  /** 接收 label（按钮标题），返回首个可见且能操作的按钮，无匹配返回未定义。 */
  p.button = label => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.disabled && node.innerText.trim() === label)
  /** 接收 ref（项目引用字符串），向当前地址投递公开导航事件，身份不明确时抛错，无返回值。 */
  p.open = ref => {
    const tab = document.querySelector('[data-project-detail]')?.dataset.projectDetail
    if (!tab || location.hash !== '#projects/' + tab) throw new Error('详情未就绪')
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab, ref } }))
  }
  /** 无参数，返回旧项目、抽屉、任务名和发布证据是否均已撤下。只检查用户可访问的页面，不读取存储内容。 */
  p.cleared = () => !document.querySelector('[data-project-detail], [data-project-quick], [role=dialog]') &&
    ![view.name, view.title, view.sha, view.notes].some(value => document.body.innerText.includes(value))
}

/** 接收 browser（临时浏览器）、base（宿主地址）和 view（合成样本），返回独立标签。
 * 两次启动使用不同的浏览器存储，防止旧登录状态或缓存的宿主配置影响权限判断。创建失败时抛错。
 */
function openSample(browser, base, view) {
  return browser.tab(base + '/#projects/' + view.empty, {
    wait: 0, isolated: true, before: '(' + observe.toString() + ')(' + JSON.stringify(view) + ')',
  })
}

/** 接收 tab（桌面模式标签），返回 Promise<void>。先证明同一批样本有可用操作，避免界面改名或永远隐藏按钮也通过。
 * 仅导航和查看，等待期间不会点击任何执行按钮。超时用固定步骤名称报错，不记录页面正文。
 */
async function desktopControls(tab) {
  /** 接收 expression（期望条件字符串），返回完成信号。必须等按钮实际可用，避免把渲染延迟当成无权限。 */
  async function ready(expression) {
    if (await tab.until('((p) => !!p && !!(' + expression + '))(window.accessProbe)', 6500) !== true) {
      throw new Error('桌面模式未找到预期项目操作')
    }
  }
  await ready('p.here("empty") && p.button("新建项目") && p.button("导入项目") && p.button("绑定本机路径")')
  await tab.eval('accessProbe.open("tab:settings")')
  await ready('p.button("绑定已有路径")')
  await tab.eval('location.hash = "#projects/" + accessProbe.view.remote')
  await ready('p.here("remote") && p.button("一键克隆到本地") && p.button("克隆到本机")')
  await tab.eval('accessProbe.open("tab:settings")')
  await ready('p.button("编辑资料") && p.button("绑定已有路径") && p.button("克隆到本机")')
  await tab.eval('location.hash = "#projects/" + accessProbe.view.local')
  await ready('p.here("local") && p.button("Fetch") && p.button("Pull") && p.button("Push")')
  await tab.eval('accessProbe.open("release:" + accessProbe.view.plan)')
  await ready('p.button("新建版本计划") && p.button("打开预览并核对") && p.writes === 0')
}

/** 接收 tab（独立标签）、api（临时宿主授权请求函数）、password（本轮随机口令）、sample（合成数据）和 report（脱敏报告）。
 * 只读联验，不触发仓库操作。关键身份、目标或登录条件失败即停止；控件缺陷单独记录，以便继续核对撤权。 */
async function exercise(tab, api, password, sample, report) {
  const { checks } = report
  /** 接收 name（步骤名）与 expression（布尔条件字符串），等待当前页面就绪，无业务返回值。超时或脚本异常均中止。 */
  async function check(name, expression) {
    checks[name] = await tab.until('((p) => !!p && (' + expression + '))(window.accessProbe)', 6500) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 code（一次性页面操作字符串），无返回值。节点不存在或动作失败时禁止自动重试。 */
  async function act(code) {
    if (await tab.eval('((p) => { ' + code + '; return true })(window.accessProbe)') !== true) throw new Error('页面动作失败')
  }
  /** 接收 name（步骤名）及 labels（禁止启用的动作名数组），检查当前页面，返回完成信号。异常按失败记录。 */
  async function restricted(name, labels) {
    checks[name] = await tab.eval('!' + JSON.stringify(labels) + '.some(label => window.accessProbe.button(label))') === true
  }
  /** 接收 name（登录阶段名），仅向本轮宿主的可见登录框输入临时口令，无返回值。锁屏或项目身份错误时停止。 */
  async function login(name) {
    await check(name + 'Locked', 'p.cleared() && !!document.querySelector("form input#login-pwd[type=password]")')
    await act('document.querySelector("#login-pwd").focus()')
    await tab.type(password)
    await tab.key('Enter', 30)
    await check(name, 'p.here("empty") && !!document.querySelector("[data-task-return]")')
  }
  /** 接收 name（阶段名），打开样本任务并核对标题，无返回值。不能用仅出现对话框代替核对任务身份。 */
  async function drawer(name) {
    await act('document.querySelector("[data-task-return]").click()')
    await check(name, 'document.querySelector("[role=dialog] input[data-autofocus]")?.value === p.view.title')
  }

  await login('start')
  await check('create', '!!p.button("新建项目")')
  await restricted('import', ['导入项目'])
  await restricted('emptyHeader', ['绑定本机路径'])
  await act('p.open("tab:settings")')
  await check('emptySettings', '!!p.button("编辑资料") && !!p.button("归档项目")')
  await restricted('emptyBinding', ['绑定已有路径', '绑定本机路径'])
  await act('location.hash = "#projects/" + p.view.remote')
  await check('remote', 'p.here("remote") && !!p.button("打开计划") && document.body.innerText.includes("仅远端")')
  await restricted('remoteBinding', ['绑定本地目录', '一键克隆到本地', '绑定本机路径', '克隆到本机', '克隆并本地部署'])
  await act('p.open("tab:settings")')
  await check('remoteSettings', '!!p.button("编辑资料")')
  await restricted('remoteActions', ['绑定已有路径', '克隆到本机'])
  await act('location.hash = "#projects/" + p.view.local')
  await check('repository', 'p.here("local") && !!p.button("代码")')
  await restricted('gitActions', ['Fetch', 'Pull', 'Push'])
  await act('p.open("release:" + p.view.plan)')
  await check('readPlan', 'document.body.innerText.includes(p.view.sha) && document.body.innerText.includes(p.view.notes)')
  await restricted('releaseActions', ['新建版本计划', '打开预览并核对'])
  await act('location.hash = "#projects/" + p.view.empty')
  await check('back', 'p.here("empty") && !!document.querySelector("[data-task-return]")')
  await drawer('beforeLogout')
  // 从控制端主动注销本轮面板会话。标签页仍保留旧页面，重连只允许重新核实身份，不得重新提交任务。
  await request(api, 'POST', '/api/auth/logout')
  await act('window.dispatchEvent(new Event("online"))')
  await check('expired', 'p.denied > 0 && p.cleared() && !!document.querySelector("#login-pwd")')
  await login('restored')
  await drawer('beforeDisable')
  await request(api, 'PUT', '/api/features/projects', { enabled: false })
  const path = '/api/projects-hub/' + encodeURIComponent(sample.view.empty) + '/'
  const off = await api('GET', path + 'detail')
  checks.moduleOff = off.status === 409 && off.json?.error === 'module_disabled'
  await check('closed', 'p.cleared()')
  await request(api, 'PUT', '/api/features/projects', { enabled: true })
  await act('location.hash = "#projects/" + p.view.empty')
  await check('enabled', 'p.here("empty") && !!document.querySelector("[data-task-return]") && !document.querySelector("[role=dialog]")')
  await check('noReplay', 'p.writes === 0')
  const plan = await request(api, 'GET', path + 'plan')
  checks.unchanged = plan.tasks.length === 1 && plan.tasks[0].id === sample.task.id && plan.tasks[0].updated_at === sample.task.updated_at
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-access-'))
const data = join(dir, 'data')
const children = []
let browser
try {
  const repo = await createDeliveryRepository(dir)
  // 两种配置都只监听回环地址。工作台彻底退出后才复用临时数据库，不并行读写或绕过宿主文件锁。
  const env = { ...repo.env, GIT_ALLOW_PROTOCOL: '', DASHBORD_ALLOW_EXEC: '0', DASHBORD_TOKEN: '' }
  const desktop = await startDashbord(binary, data, children, { ...env, DASHBORD_PROFILE: 'desktop' })
  const sample = await seed(desktop.api, repo)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const control = await openSample(browser, desktop.base, sample.view)
  try {
    await desktopControls(control)
    report.checks.desktop = true
  } finally {
    await control.close()
  }
  await stop(children[0])
  const password = randomUUID()
  const app = await startDashbord(binary, data, children, { ...env, DASHBORD_PROFILE: 'server', DASHBORD_TOKEN: password })
  /** 接收 method（方法）、path（公开路由）和 body（可选正文），返回本轮宿主响应。网络失败直接中止，不输出请求头。 */
  const api = (method, path, body) => app.api(method, path, body, { Authorization: 'Bearer ' + password })
  const permissions = await request(api, 'GET', '/api/capabilities')
  if (permissions.exec_allowed !== false || !['deploy.fs', 'projects.scripts', 'local.services'].every(id =>
    permissions.capabilities.some(entry => entry.id === id && entry.status === 'restricted'))) throw new Error('服务器限制未生效')
  const tab = await openSample(browser, app.base, sample.view)
  try {
    await exercise(tab, api, password, sample, report)
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
  } finally {
    await tab.close()
  }
  await verifyUnreleased(api, sample.confirmed)
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && Object.values(report.checks).every(Boolean) && report.browserErrors === 0
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
