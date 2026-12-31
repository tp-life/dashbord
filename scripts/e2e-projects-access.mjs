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
import { createDeliveryRepository, prepareAccessChanges, prepareReleasePlan, verifyUnreleased } from './lib/project-delivery.mjs'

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
  const p = window.accessProbe = { view, writes: 0, lists: 0, previews: 0, keysReady: false }
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）与 init（可选请求配置），异步返回原响应。仅检查同源项目请求的方法。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const project = url.origin === location.origin && url.pathname.startsWith('/api/projects-hub/')
    const method = init?.method || input.method || 'GET'
    // 相同地址同时承担预览和执行。只给无批准令牌且选择本轮备用分支的请求计数，仍保留在总数中。
    // 这样单键如果偷偷发起预览，或确认框关闭时补交执行，都会导致核对失败。
    if (project && method === 'POST' && url.pathname === '/api/projects-hub/' + view.local + '/git/branch' &&
        typeof init?.body === 'string') {
      const body = JSON.parse(init.body)
      if (Object.keys(body).length === 1 && body.choice?.action === 'switch' && body.choice.name === 'access-spare' &&
          body.choice.auto_stash === true) p.previews++
    }
    // 本地检查的脚本清单使用 POST 只读查询。仅放行当前样本的精确路径，预览、启动和其他请求仍计入写入。
    if (project && method === 'POST' && url.pathname === '/api/projects-hub/' + view.local + '/ci/check/list') p.lists++
    else if (project && !['GET', 'HEAD'].includes(method)) p.writes++
    const response = await send(input, init)
    if (project && method === 'GET' && url.pathname === '/api/projects-hub/shortcuts' && response.ok) p.keysReady = true
    return response
  }
  /** 接收 key（项目样本键名），返回当前实际详情是否匹配。空白页和旧项目均返回假。 */
  p.here = key => document.querySelector('[data-project-detail]')?.dataset.projectDetail === view[key]
  /** 接收 label（按钮标题），返回首个可见且能操作的按钮，无匹配返回未定义。 */
  p.button = label => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.matches(':disabled') && node.innerText.trim() === label)
  /** 接收 selector（选择器字符串），返回所有可见且未受外层表单禁用的元素，无匹配时返回空数组。 */
  p.visible = selector => Array.from(document.querySelectorAll(selector)).filter(node =>
    node.getClientRects().length && !node.matches(':disabled'))
  /** 无参数，按已暂存、未暂存的顺序返回同一文件的两行按钮。文件缺失时返回空数组。 */
  p.files = () => p.visible('button').filter(node => node.querySelector('[title="delivery.txt"]'))
  /** 接收 label（按钮开头文本），返回带计数或状态说明的按钮，缺失返回未定义。 */
  p.starts = label => p.visible('button').find(node => node.innerText.trim().startsWith(label))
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

/** 接收 tab（同一仓库的独立标签）、writable（是否预期桌面写权限）和 checks（脱敏结果对象）。
 * 先定位真实分支、目录、储藏和差异，再对照写入口。只点击读取按钮，样本不可见或读取超时即中止。
 */
async function inspectRepository(tab, writable, checks) {
  const mode = writable ? 'desktop' : 'server'
  /** 接收 name（步骤名）、action（一次性导航脚本）和 ready（就绪条件），返回完成信号。动作异常或超时中止。 */
  async function visit(name, action, ready) {
    const key = mode + name
    checks[key] = await tab.eval('((p) => { ' + action + '; return true })(accessProbe)') === true &&
      await tab.until('((p) => p.here("local") && !!(' + ready + '))(accessProbe)', 8000) === true
    if (!checks[key]) throw new Error(key)
  }
  /** 接收 name（动作组名）和 controls（逐项布尔表达式字符串数组），记录是否全部符合预期。
   * 两种环境共用同一批选择器，避免控件改名或读取失败导致受限检查误报通过。异常按失败记录。
   */
  async function compare(name, controls) {
    const observed = await tab.eval('((p) => [' + controls.join(',') + '].map(Boolean))(accessProbe)')
    checks[mode + name] = Array.isArray(observed) && observed.length === controls.length && observed.every(value => value === writable)
  }
  await visit('Refs', 'p.open("tab:branches")', 'p.starts("本机工作树") && document.body.innerText.includes("access-spare")')
  await compare('Branches', ['p.button("新建分支")', 'p.button("切换")', 'p.visible(\'button[title="安全删除已合并分支 (-d)"]\').length'])
  await visit('Trees', 'p.starts("本机工作树").click()', 'document.body.innerText.includes("当前绑定") && document.body.innerText.includes("主工作树")')
  await compare('TreeActions', ['p.visible(\'input[aria-label="工作树端口"]\').length', 'p.visible("summary").some(n => n.innerText.includes("新建工作树"))'])
  await visit('Files', 'p.open("tab:changes")', 'p.files().length === 2 && p.button("刷新进度")')
  await compare('Index', ['p.button("全暂存")', 'p.button("全取消")', 'p.button("储藏当前改动")', 'p.button("历史与恢复")',
    'p.visible(\'button[title="暂存此文件"]\').length', 'p.visible(\'button[title="取消暂存"]\').length', 'p.visible(\'button[title="丢弃改动"]\').length'])
  await visit('Stashes', 'p.starts("储藏（Stash）").click()', 'document.body.innerText.includes("access-saved")')
  await compare('StashActions', ['p.button("应用")', 'p.button("弹出")', 'p.button("恢复到新分支")'])
  await visit('Staged', 'p.files()[0].click()', 'document.querySelector("#project-work-diff")?.innerText.includes("access-index")')
  await compare('UnstageLines', ['p.button("按块或行取消暂存")'])
  await visit('Working', 'p.files()[1].click()', 'document.querySelector("#project-work-diff")?.innerText.includes("access-working")')
  await compare('StageLines', ['p.button("按块或行暂存")'])
  // 用同一个工作流核对两个环境的阅读能力，仅观察编辑入口。命令页要先看到可编辑定义和真实目标，避免空白页误过。
  await visit('CI', 'p.open("tab:ci")', 'p.button("Access sample") && document.body.innerText.includes("access.yml")')
  await compare('Template', ['p.button("添加 CI 脚本")'])
  // 项目页本身也有“编辑”。复制和编辑必须来自当前展示样本正文的同一个弹窗。
  await visit('Workflow', 'p.button("Access sample").click()', 'p.button("复制")?.closest("[role=dialog]")?.innerText.includes("access-demo")')
  await compare('EditWorkflow', ['p.visible("[role=dialog] button").some(node => node.innerText.trim() === "编辑")'])
  await tab.key('Escape', 50)
  await visit('Commands', 'p.open("tab:scripts")', '!p.button("复制") && p.button("自定义") && p.button("新建配置") && document.querySelector(\'button[title="make verify"]\')')
  // 区域导航也叫“运行”，只有与样本命令同一行的按钮才代表执行能力。
  await compare('RunCommand', ['p.visible("button").some(n => n.innerText.trim() === "运行" && n.parentElement.querySelector(\'button[title="make verify"]\'))'])
  await compare('LocalCIList', ['p.lists > 0'])
}

/** 接收 tab（桌面浏览器标签）与 checks（脱敏检查表），返回 Promise<void>。
 * 在具备真实写权限的项目按键，逐次核实目标页、焦点与请求。只手动打开一次分支预览，任何非预期操作立即终止。 */
async function inspectShortcuts(tab, checks) {
  /** 接收 name（固定步骤名）与 expr（页面条件字符串），返回 Promise<void>。超时只记录步骤名，绝不输出页面正文。 */
  async function check(name, expr) {
    checks[name] = await tab.until('((p) => p.here("local") && !!(' + expr + '))(accessProbe)', 6000) === true
    if (!checks[name]) throw new Error(name)
  }
  const changes = 'p.files().length === 2 && p.button("全暂存")'
  const refs = 'p.button("切换") && document.body.innerText.includes("access-spare")'
  const scripts = 'p.visible("button").some(n => n.innerText.trim() === "运行" && n.parentElement.querySelector(\'button[title="make verify"]\'))'
  const pages = [
    ['g', '查看当前项目改动', changes],
    ['b', '查看当前项目分支', refs],
    ['r', '选择当前项目运行配置', scripts],
  ]
  await check('keysReady', 'p.keysReady && !p.writes && !p.previews')
  // 两轮都从不同的页面进入目标页。若只判断地址或按键未报错，快捷键完全失效也可能通过。
  for (const [key, , page] of pages) {
    await tab.key(key, 80)
    await check('key_' + key, '!p.writes && ' + page)
  }
  // 工具栏入口也叫“快捷搜索与跳转”。按输入框和结果列表识别弹层，避开关闭后常驻的同名按钮。
  const palette = '[aria-label=快捷搜索与跳转]'
  for (const [key, title, page] of pages) {
    await tab.combo('k', 2, 100)
    await check('palette_' + key, 'document.activeElement.matches("' + palette + ' input")')
    await tab.type(title)
    // 只接受当前选中且文字匹配的命令，避免异步搜索尚未返回时把回车交给其他模块。
    await check('selected_' + key, 'p.visible("' + palette + ' [role=option][aria-selected=true]").some(n => n.textContent.includes("' + title + '"))')
    await tab.key('Enter', 100)
    await check('command_' + key, '!p.writes && !p.visible("' + palette + ' input,#cmd-list").length && ' + page)
  }
  await tab.key('b', 80)
  await check('beforePreview', '!p.writes && ' + refs)
  await tab.eval('accessProbe.button("切换").click()')
  const confirming = 'p.writes === 1 && p.previews === 1 && p.button("确认切换") && document.body.innerText.includes("将先储藏")'
  await check('manualPreview', confirming)
  // 先验证同样的键能导航，再在确认框内重放。弹层仍在但背景已经切页，也视为穿透。
  for (const key of ['g', 'r', 'p']) {
    await tab.key(key, 120)
    await check('dialog_' + key, confirming + ' && !document.querySelector("#projects-switch-results") && ' + refs)
  }
  await tab.key('Escape', 100)
  await check('previewCancelled', '!p.button("确认切换") && p.writes === 1 && p.previews === 1 && ' + refs)
  await tab.key('g', 100)
  await check('afterCancel', 'p.writes === 1 && p.previews === 1 && ' + changes)
}

/** 接收 tab（桌面模式标签）和 checks（脱敏检查结果对象），返回 Promise<void>。先证明同一批样本有可用操作，避免界面改名或永远隐藏按钮也通过。
 * 仅导航和查看，等待期间不会点击任何执行按钮。超时用固定步骤名称报错，不记录页面正文。
 */
async function desktopControls(tab, checks) {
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
  await inspectRepository(tab, true, checks)
  await tab.eval('accessProbe.open("release:" + accessProbe.view.plan)')
  await ready('p.button("新建版本计划") && p.button("打开预览并核对") && p.writes === 0')
  await inspectShortcuts(tab, checks)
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
  // 有改动的仓库在区域名后附加数量，只匹配区域按钮本身的文字节点。
  await check('repository', 'p.here("local") && p.visible("nav[aria-label=项目区域] button").some(node => node.firstChild?.textContent.trim() === "代码")')
  await restricted('gitActions', ['Fetch', 'Pull', 'Push'])
  await inspectRepository(tab, false, checks)
  await act('p.open("release:" + p.view.plan)')
  await check('readPlan', 'document.body.innerText.includes(p.view.sha) && document.body.innerText.includes(p.view.notes)')
  await restricted('releaseActions', ['新建版本计划', '打开预览并核对'])
  await act('location.hash = "#projects/" + p.view.empty')
  await check('back', 'p.here("empty") && !!document.querySelector("[data-task-return]")')
  await drawer('beforeLogout')
  const path = '/api/projects-hub/' + encodeURIComponent(sample.view.empty) + '/'
  // 从控制端主动注销本轮面板会话。标签页仍保留旧页面，重连只允许重新核实身份，不得重新提交任务。
  await request(api, 'POST', '/api/auth/logout')
  await act('window.dispatchEvent(new Event("online"))')
  // 推送连接可能先收到撤权通知并卸载整个项目页。用同一浏览器会话独立核对 401，避免依赖页面额外发起一次读取。
  // 原生请求只观察状态，不调用应用的认证拦截器，页面必须自行完成清屏。
  checks.sessionRejected = await tab.eval('fetch(' + JSON.stringify(path + 'detail') + ', {cache:"no-store"}).then(r => r.status)') === 401
  await check('expired', 'p.cleared() && !!document.querySelector("#login-pwd")')
  await login('restored')
  await drawer('beforeDisable')
  await request(api, 'PUT', '/api/features/projects', { enabled: false })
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
  const repo = await createDeliveryRepository(dir, { workflow: true })
  // 两种配置都只监听回环地址。工作台彻底退出后才复用临时数据库，不并行读写或绕过宿主文件锁。
  const env = { ...repo.env, GIT_ALLOW_PROTOCOL: '', DASHBORD_ALLOW_EXEC: '0', DASHBORD_TOKEN: '' }
  const desktop = await startDashbord(binary, data, children, { ...env, DASHBORD_PROFILE: 'desktop' })
  const sample = await seed(desktop.api, repo)
  const unchanged = await prepareAccessChanges(repo)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const control = await openSample(browser, desktop.base, sample.view)
  try {
    await desktopControls(control, report.checks)
    const commands = await request(desktop.api, 'GET', '/api/projects-hub/' + encodeURIComponent(sample.view.local) + '/scripts?view=overview')
    report.checks.noCommandRun = Array.isArray(commands.scripts) && commands.scripts.some(row => row.command === 'make verify') &&
      (commands.runs === null || (Array.isArray(commands.runs) && commands.runs.length === 0))
    report.checks.desktop = true
  } finally {
    await control.close()
  }
  await stop(children[0])
  report.checks.desktopUnchanged = await unchanged()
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
  report.checks.serverUnchanged = await unchanged()
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && Object.values(report.checks).every(Boolean) && report.browserErrors === 0
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
