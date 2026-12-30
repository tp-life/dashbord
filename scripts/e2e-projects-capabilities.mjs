#!/usr/bin/env node
/** Q8、Q11、Q40、Q64、Q75 联验。只在临时工作台变更预设和项目，走项目已有的同步与备份路径。
 * 仓库路径、浏览器会话与报告只在本机使用。仅保存版本计划，不执行发布、部署、克隆或平台写入。 */
import { randomUUID } from 'node:crypto'
import { execFile } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual, promisify } from 'node:util'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository, prepareReleasePlan, verifyUnreleased } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

const remoteURL = 'https://example.invalid/team/reference.git'

/** 接收 api（临时工作台请求函数）、repo（无远端的本机仓库样本），返回三种项目及版本计划的标识。
 * 本地目录只能由本轮创建，远端仅导入不可解析的引用。回执不完整或同一标识重复出现时终止。 */
async function seed(api, repo) {
  const base = await emptyWorkspace(api)
  const empty = await request(api, 'POST', base + 'empty', { name: '轻量样本', operation_id: randomUUID() })
  const [local] = await request(api, 'POST', base + 'import', { dirs: [repo.repo] })
  const remote = await request(api, 'POST', base + 'remote/import', {
    items: [{ name: '远端引用', repo_url: remoteURL }], mode: 'reference',
  })
  const ref = remote.results[0]
  const ids = [empty.id, local.project?.id, ref?.project?.id]
  if (!ids.every(Boolean) || new Set(ids).size !== 3 || local.error || local.existed || local.project.local_dir !== repo.repo ||
      ref.error || ref.existed || ref.project.local_dir || ref.project.repo_remote !== remoteURL || remote.mode !== 'reference') {
    throw new Error('样本项目与导入类型不符')
  }
  // 采用本机日历中午，避免当天午夜在时区转换时进入前一日。逾期项放在两天前，且两个任务标题不同以核对跳转。
  const due = new Date()
  due.setHours(12, 0, 0, 0)
  for (const title of ['核对今日截止', '处理逾期事项']) {
    const task = await request(api, 'POST', base + encodeURIComponent(empty.id) + '/tasks', {
      title, status: 'todo', operation_id: randomUUID(), due_at: due.toISOString(), all_day: true, remind_minutes: -1,
    })
    if (!task.id || task.project_id !== empty.id || task.title !== title || !task.due_at) throw new Error('任务回执不符')
    due.setDate(due.getDate() - 2)
  }
  const path = base + encodeURIComponent(local.project.id) + '/'
  const { confirmed, input } = await prepareReleasePlan(api, { ...repo, path, project: local.project.id, head: repo.before })
  // 只有合成页面数据进入浏览器。仓库路径及进程配置仅留给宿主侧最终回读。
  const sample = { empty: empty.id, remote: ref.project.id, local: local.project.id, plan: confirmed.plan,
    version: input.version, notes: input.notes, sha: input.sha }
  return { sample, confirmed }
}

/** 接收 api（请求函数）、dir（临时目录字符串）及 sample（项目身份对象），完成本机绑定，无返回值。
 * 先给独立仓库配置与引用一致的模拟地址。只改本地配置，禁用所有传输协议。重复占用该路径必须冲突且不得改写第二个项目。 */
async function bindCheckout(api, dir, sample) {
  const checkout = await createDeliveryRepository(await mkdtemp(join(dir, 'checkout-')))
  await promisify(execFile)('git', ['remote', 'add', 'origin', remoteURL], {
    cwd: checkout.repo, env: { ...process.env, ...checkout.env, GIT_ALLOW_PROTOCOL: '' }, timeout: 10000,
  })
  for (const id of [sample.remote, sample.empty]) {
    const path = '/api/projects-hub/' + encodeURIComponent(id) + '/'
    const before = await request(api, 'GET', path + 'detail')
    if (before.id !== id || before.local_dir || !before.updated_at) throw new Error('绑定前项目不符')
    const result = await api('POST', path + 'bind-local', { local_dir: checkout.repo, expected_updated_at: before.updated_at })
    const after = await request(api, 'GET', path + 'detail')
    if (after.id !== id || after.repo_remote !== before.repo_remote) throw new Error('项目身份改变')
    if (id === sample.remote) {
      if (result.status !== 200 || after.local_dir !== checkout.repo) throw new Error('未绑定到本轮仓库')
    } else if (result.status !== 409 || after.local_dir || after.updated_at !== before.updated_at) {
      throw new Error('重复目录未被正确拒绝')
    }
  }
}

/** 接收 api（请求函数）、original（初始选项对象）、previous（上次保存结果对象）、changes（偏好变更对象）。返回保存的工作区配置。
 * 每次按上次已知版本进行条件写入，冲突和同步待登记一律停止。始终从完整初值生成新配置，避免继承上一轮覆盖。 */
async function configure(api, original, previous, changes) {
  const values = { ...original.values, ...changes }
  const saved = await request(api, 'POST', '/api/projects-hub/display-options', { values, expected: previous.revisions })
  if (saved.pending || Object.entries(values).some(([id, value]) => saved.values[id] !== value)) throw new Error('预设保存失败')
  return saved
}

/** 接收 sample（仅含合成标识和预期文案的对象），在独立页面登记查找方法，无返回值。
 * 只检查当前详情下真实可见的控件，避免侧栏同名入口、隐藏副本或上一项目残留内容导致误报。 */
function install(sample) {
  const p = window.capabilityProbe = { sample }
  /** 无参数，返回标识项目身份的标题节点。未进入项目时返回空值。 */
  p.detail = () => document.querySelector('[data-project-detail]')
  /** 接收 label（导航名称），返回对应区域的可见按钮数组，缺席时为空。 */
  p.buttons = label => Array.from(document.querySelectorAll('nav[aria-label="' + label + '"] button'))
    .filter(button => button.getClientRects().length)
  /** 接收 label（导航名称），返回有序标题字符串，空导航返回空串。 */
  p.labels = label => p.buttons(label).map(button => button.textContent.trim()).join(',')
  /** 接收 key（样本名称）、areas（区域列表），返回项目身份与所有区域是否同时匹配。 */
  p.matches = (key, areas) => p.detail()?.dataset.projectDetail === sample[key] && p.labels('项目区域') === areas
  /** 接收 words（文案数组），返回第一个同时含有这些文案的可见概览入口。无匹配返回未定义。 */
  p.item = (...words) => Array.from(document.querySelectorAll('button[data-project-key-item]'))
    .find(button => {
      if (!button.getClientRects().length || !words.every(word => button.innerText.includes(word))) return false
      // 同一任务也会出现在最近动态和待办中。只接受卡片本身包含对应标题的入口，不能沿祖先跨到整个页面。
      const card = button.closest('section')?.innerText ?? ''
      return words.includes('任务逾期') ? card.includes('风险提醒') : card.includes('今日截止 ·')
    })
  /** 接收 label（提醒操作按钮文字），返回可见按钮，找不到时返回未定义。 */
  p.reminder = label => Array.from(document.querySelectorAll('section button'))
    .find(button => button.getClientRects().length && button.innerText.trim() === label)
  /** 接收 ref（导航引用字符串）及 key（样本名称，默认本地项目），派发宿主公开定位事件。项目不匹配时抛错。 */
  p.open = (ref, key = 'local') => {
    if (!sample[key] || p.detail()?.dataset.projectDetail !== sample[key]) throw new Error('当前项目不匹配')
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: sample[key], ref } }))
  }
  /** 无参数，返回选中计划与正文、提交和本机回执是否匹配。未加载成功或意外打开执行弹窗均返回假。 */
  p.planned = () => {
    const text = document.body.innerText
    return !document.querySelector('[role=dialog]') && [sample.version, sample.notes, sample.sha, '本地标签 · 本机未核实']
      .every(word => text.includes(word)) && Array.from(document.querySelectorAll('button[aria-pressed=true]')).some(node => node.innerText.includes(sample.version))
  }
}

/** 接收 p（当前临时页面的探针对象），无返回值。仅改变本项目版本计划的浏览器读取结果，绝不改写库中原件。
 * 从已选计划开始观测。异常场景沿用同一个真实计划，只替换待核对的字段，禁止测试期间出现执行或写入请求。 */
function observeCenter(p) {
  const base = '/api/projects-hub/' + encodeURIComponent(p.sample.local) + '/release'
  const send = window.fetch.bind(window)
  p.mode = ''
  p.reads = 0
  p.writes = 0
  /** 接收 input（地址或请求）和 init（可选参数），返回浏览器响应。真实读取失败原样返回，写请求在发出前拦截。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(base)) return send(input, init)
    if ((init?.method || input.method || 'GET') !== 'GET') {
      p.writes++
      throw new Error('浏览发布记录期间出现写请求')
    }
    const mode = p.mode
    const reply = await send(input, init)
    if (!reply.ok || url.pathname !== base + '/center' || url.searchParams.get('plan') !== p.sample.plan) return reply
    p.reads++
    if (!mode) return reply
    const data = await reply.json()
    if (mode === 'unavailable' || mode === 'revoked') {
      return Response.json({ error: '临时读取失败' }, { status: mode === 'revoked' ? 403 : 503 })
    }
    if (mode === 'missing') {
      data.entries = []
      delete data.selected
    }
    if (mode === 'project') data.project_id = p.sample.empty
    if (mode === 'body') data.entries.push({ ...data.entries[0], id: 'a'.repeat(64) })
    if (mode === 'evidence') Object.assign(data.entries[0], { state: 'published', platform: 'done' })
    return Response.json(data)
  }
  /** 接收 label（完整按钮名），返回可见按钮或空值，不触发点击。 */
  p.action = label => Array.from(document.querySelectorAll('button')).find(node => node.getClientRects().length && node.innerText === label)
  /** 接收 mode（下一轮读取场景），无返回值。记录请求基线，避免旧页面的相同提示让新检查提前通过。 */
  p.refresh = mode => {
    p.mode = mode
    p.before = p.reads
    p.action('刷新记录').click()
  }
  /** 无参数。仅在读取结束且仍位于发布中心时返回真，页面关闭、自动预览或后台写入均失败。 */
  p.settled = () => p.reads > p.before && p.writes === 0 && !!p.action('刷新记录') &&
    !document.body.innerText.includes('正在读取计划') && !document.querySelector('[role=dialog]')
  /** 无参数，返回发布中心可见的 CI 导航按钮，找不到时返回空值，避免将整个入口丢失当成正确禁用。 */
  p.ci = () => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && /^查看.*CI$/.test(node.innerText))
  /** 无参数。检查已选计划的两个行动入口都不可用，页面离开则不能通过。 */
  p.locked = () => !p.action('打开预览并核对') && p.ci()?.disabled === true
}

/** 接收 act（单次操作函数）和 check（等待断言函数），返回验证完成的承诺。切换场景前先确认原件可读，失败立即停止。
 * 使用浏览器页面事件模拟历史恢复，核对后台清除、恢复重查、暂时断连和撤权的区别，不依赖固定等待时间。 */
async function releaseRecovery(act, check) {
  await act('(' + observeCenter.toString() + ')(p)')
  const ready = 'p.planned() && !!p.action("打开预览并核对") && p.ci()?.disabled === false'
  const cleared = '!document.body.innerText.includes(p.sample.notes) && !document.body.innerText.includes(p.sample.sha)'
  await check('ready', ready)
  await act('p.before = p.reads; window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true }))')
  await check('hidden', '!!p.action("刷新记录") && ' + cleared)
  await act('window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }))')
  await check('restoredPlan', 'p.settled() && ' + ready)
  for (const mode of ['unavailable', 'missing', 'revoked', 'project', 'body', 'evidence']) {
    await act('p.refresh(' + JSON.stringify(mode) + ')')
    const expected = mode === 'unavailable' ? 'p.planned() && document.body.innerText.includes("暂时不能续办")'
      : cleared + ' && ' + (mode === 'missing' ? '!!p.action("清除选择")' : '!p.action("清除选择")')
    await check('release.' + mode, 'p.settled() && p.locked() && ' + expected)
    await act('p.refresh("")')
    await check('recover.' + mode, 'p.settled() && ' + ready)
  }
}

/** 接收 tab（独立浏览器标签）、mode（预设名）、report（脱敏报告对象）、bind（临时仓库绑定函数）和 stage（阶段名字符串），无业务返回值。
 * 每个预设独立冷启动，同一次启动内切换项目。任何导航异常或超时均按步骤名中止，绝不重复派发动作。 */
async function exercise(tab, mode, report, bind, stage = mode) {
  const q = JSON.stringify
  /** 接收 step（步骤名）和 expr（只读布尔表达式），返回等待完成信号。页面错误和超时均不能通过。 */
  async function check(step, expr) {
    const key = stage + '.' + step
    report.checks[key] = await tab.until('((p) => !!p && (' + expr + '))(window.capabilityProbe)', 8000) === true
    if (!report.checks[key]) throw new Error(key)
  }
  /** 接收 code（只执行一次的页面操作字符串），无返回值。元素缺失或脚本异常时立即终止。 */
  async function act(code) {
    if (await tab.eval('((p) => { ' + code + '; return true })(window.capabilityProbe)') !== true) throw new Error('操作失败')
  }
  const full = mode === 'full'
  const light = mode === 'light'
  const deploy = !report.withoutOperations && (full || mode === 'custom')
  if (full) {
    await check('overview', 'document.body.innerText.includes("今日截止 ·") && document.body.innerText.includes("风险提醒") && ' +
      '!!p.item("核对今日截止", "轻量样本 · 任务") && !!p.item("任务逾期", "处理逾期事项")')
    // 延后只改变本机提醒。重载后仍须保留今日事项，随后恢复原提醒并验证它仍指向正确的任务。
    await act('p.reminder("1 小时后提醒").click()')
    const later = '!!p.reminder("稍后提醒 (1)") && !p.item("任务逾期", "处理逾期事项")'
    await check('later', later)
    await act('p.oldPage = true')
    await tab.reload(0)
    await check('remembered', '!p.oldPage && !!p.item("核对今日截止", "轻量样本 · 任务") && ' + later)
    await act('p.reminder("稍后提醒 (1)").click()')
    await check('postponed', '!!p.item("任务逾期", "处理逾期事项", "提醒时间") && !!p.reminder("立即恢复")')
    await act('p.reminder("立即恢复").click()')
    await check('restored', '!p.reminder("稍后提醒 (1)") && !!p.reminder("1 小时后提醒")')
    // 同项目的两条入口分别指向不同任务。核对抽屉实际标题，单看项目地址不能证明定位正确。
    for (const [key, label, title] of [['risk', '任务逾期', '处理逾期事项'], ['today', '轻量样本 · 任务', '核对今日截止']]) {
      await check(key + 'Ready', '!!p.item(' + q(label) + ', ' + q(title) + ')')
      await act('p.item(' + q(label) + ', ' + q(title) + ').click()')
      await check(key, 'p.matches("empty", "概览,计划,运行,发布,资料,设置") && document.querySelector("[role=dialog] input[data-autofocus]")?.value === ' + q(title))
      await tab.key('Escape', 30)
      await check(key + 'Closed', '!document.querySelector("[role=dialog]")')
      if (key === 'risk') await act('location.hash = "#projects/development"')
    }
    await act('location.hash = "#projects/" + p.sample.remote')
    await check('remote', 'p.matches("remote", "概览,计划,协作,运行,发布,资料,设置")')
    await act('p.open("tab:changes", "remote")')
    await check('noCheckout', 'document.body.innerText.includes("需要可用的本机 Git 工作树")')
    await bind()
    await act('window.dispatchEvent(new Event("online"))')
    await check('bound', 'p.matches("remote", "概览,计划,代码,协作,运行,发布,资料,设置") && !document.body.innerText.includes("需要可用的本机 Git 工作树")')
    await act('location.hash = "#projects/" + p.sample.local')
  }
  const areas = light ? '概览,计划,代码,资料,设置' : '概览,计划,代码,运行,发布,资料,设置'
  await check('local', 'p.matches("local", ' + q(areas) + ')')
  if (!light) {
    await act('p.buttons("项目区域").find(button => button.textContent.trim() === "发布").click()')
    const tabs = ['发布中心', ...(mode === 'custom' ? [] : ['CI']), ...(deploy ? ['部署'] : [])]
    await check('publish', 'p.labels("发布子页面") === ' + q(tabs.join(',')) + ' && !!document.querySelector("[aria-label=筛选版本计划]")')
  }
  // 直接定位不可变计划。在轻量预设下普通入口隐藏，允许访问的旧引用仍应显示计划和隐藏提示，不自动进入执行。
  await act('p.open("release:" + p.sample.plan)')
  await check('plan', 'p.planned() && document.body.innerText.includes("当前入口已在功能预设中隐藏") === ' + light)
  await check('deployment', 'document.body.innerText.includes("查看实例与巡检") === ' + deploy +
    ' && document.body.innerText.includes("部署入口未启用或已隐藏") === ' + !deploy)
  if (full && process.argv.includes('--release-recovery')) await releaseRecovery(act, check)
  // 显式显示不能装配缺席模块。此处已核实本地仓库有效，不能把路径无效造成的不可用误归给本机服务模块。
  if (mode === 'custom' && report.withoutOperations) {
    await act('p.open("tab:deploy")')
    await check('missing', 'document.body.innerText.includes("部署模块尚未就绪或未启用") && !document.body.innerText.includes("查看实例与巡检")')
    await act('p.open("tab:services")')
    await check('noServices', 'document.body.innerText.includes("需要有效的本机路径和已启用的本机服务模块")')
  } else if (mode === 'custom') {
    await act('p.buttons("项目区域").find(button => button.textContent.trim() === "运行").click()')
    await check('services', 'p.labels("运行子页面") === "命令,本机服务"')
  }
  await act('location.hash = "#projects/" + p.sample.empty')
  await check('empty', 'p.matches("empty", ' + q(light ? '概览,计划,资料,设置' : '概览,计划,运行,发布,资料,设置') +
    ') && !document.body.innerText.includes(p.sample.sha)')
}

/** 接收 api（临时宿主请求函数）、missing（布尔值，是否裁剪）、saved（切换前偏好对象）。无返回值。
 * 只有已知运维路由均返回 404 才认定后端缺席。授权拒绝、服务异常、站点回退和偏好被重置均应停止验收。 */
async function checkAssembly(api, missing, saved) {
  for (const path of ['/api/hosts', '/api/local/capabilities']) {
    const { status, json } = await api('GET', path)
    if (missing ? status !== 404 : status !== 200 || json == null) throw new Error('运维路由状态不符 ' + path + ' ' + status)
  }
  const current = await request(api, 'GET', '/api/projects-hub/display-options')
  if (current.pending || !isDeepStrictEqual(current.values, saved.values) || !isDeepStrictEqual(current.revisions, saved.revisions)) {
    throw new Error('切换程序改变了显示偏好或版本')
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), withoutOperations: process.argv.includes('--without-operations'), checks: {} }
// 缺少等号、拼错选项或误传额外程序都不能降级成单程序通过，避免归档一份缺少切换证据的报告。
const cycle = process.argv.slice(3).filter(arg => !['--without-operations', '--release-recovery'].includes(arg))
const trimmed = cycle[0]?.slice('--cycle='.length)
if (cycle.length) {
  if (cycle.length !== 1 || !cycle[0].startsWith('--cycle=') || !trimmed || report.withoutOperations) {
    throw new Error('请在完整程序路径后使用 --cycle=裁剪程序路径')
  }
  report.trimmedBuild = await fingerprint(resolve(trimmed))
  if (report.trimmedBuild === report.build) throw new Error('两个阶段不能使用相同程序')
}
const dir = await mkdtemp(join(tmpdir(), 'projects-capabilities-'))
const children = []
let browser
try {
  const repo = await createDeliveryRepository(dir)
  const data = join(dir, 'data')
  const env = { ...repo.env, GIT_ALLOW_PROTOCOL: '' }
  let app = await startDashbord(binary, data, children, env)
  let host = children.at(-1)
  const { sample, confirmed } = await seed(app.api, repo)
  const original = await request(app.api, 'GET', '/api/projects-hub/display-options')
  if (original.values.preset !== 'full' || Object.keys(original.revisions).length || original.pending) throw new Error('初始显示配置不符')
  let previous = original
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  for (const [stage, changes, restart] of [
    ['full', null], ['light', { preset: 'light' }],
    ['standard', { preset: 'standard', deploy: 'hide' }], ['custom', { preset: 'standard', deploy: 'show', ci: 'hide' }],
    ...(trimmed ? [['trimmed', null, resolve(trimmed)], ['restored', null, binary]] : []),
  ]) {
    // 同一数据目录只有一个写入者。先回读计划再释放进程锁，使用隔离标签避免浏览器缓存掩盖程序切换。
    if (restart) {
      await verifyUnreleased(app.api, confirmed)
      await stop(host)
      app = await startDashbord(restart, data, children, env)
      host = children.at(-1)
    }
    const mode = restart ? 'custom' : stage
    const withoutOperations = report.withoutOperations || stage === 'trimmed'
    if (changes) previous = await configure(app.api, original, previous, changes)
    if (trimmed && mode === 'custom') {
      await checkAssembly(app.api, withoutOperations, previous)
      report.checks[stage + '.assembly'] = true
    }
    const tab = await browser.tab(app.base + '/#projects/' + (mode === 'full' ? 'development' : sample.local), {
      wait: 0, isolated: true, before: '(' + install.toString() + ')(' + JSON.stringify(sample) + ')',
    })
    try {
      await exercise(tab, mode, { checks: report.checks, withoutOperations }, () => bindCheckout(app.api, dir, sample), stage)
    } catch (error) {
      report.failure = Object.hasOwn(report.checks, error.message) ? error.message : stage + '.unexpected'
      break
    } finally {
      await tab.close()
    }
  }
  await verifyUnreleased(app.api, confirmed)
  report.checks.unreleased = true
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && Object.values(report.checks).every(Boolean) && !report.browserErrors
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
