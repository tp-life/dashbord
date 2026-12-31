#!/usr/bin/env node
/** Q44–Q46 旧宿主创建未分配实例，再由待验宿主升级和预览。仅使用本次临时目录、虚拟本机和无远端仓库。
 * 不运行构建、发布或服务控制。旧宿主和新宿主必须是不同的可执行文件。报告只写宿主摘要和断言结果。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 sample（页面所需的实例和归档摘要）及 baseline（是否用旧宿主对照）。无返回值。
 * 环境分配与归档预览都请求本机临时宿主。页面仅改变已经返回的预览字段，禁止任何任务提交。 */
function observe(sample, baseline) {
  const send = window.fetch.bind(window)
  const p = window.deploymentCheck = { writes: 0, tasks: 0, reviews: 0, mode: '', invalid: 0 }
  /** 接收 input（请求或网址）和 init（可选请求参数），返回原始响应或指定的对照样本。预览失败原样交付。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    const method = init?.method || input.method || 'GET'
    if (url.origin !== location.origin || method === 'GET') return send(input, init)
    if (url.pathname === '/api/deployments/' + sample.instance + '/environment' && method === 'PUT') {
      p.writes++
      return send(input, init)
    }
    if (url.pathname !== '/api/deploy-tasks/review') {
      if (!url.pathname.startsWith('/api/deploy')) return send(input, init)
      p.tasks++
      return new Response(null, { status: 403 })
    }
    const body = JSON.parse(init?.body ?? await input.clone().text())
    p.reviews++
    const mode = p.mode
    if (body.level !== 'L2' || body.deployment_id !== sample.instance || body.artifact_id !== sample.id ||
        body.artifact_sha256 !== sample.sha || body.confirmation || body.start_at) p.invalid++
    const response = await send(input, init)
    if (!response.ok) return response
    const data = await response.json()
    const target = data.targets[0]
    if (target.id !== sample.instance || target.risk !== 'production' || target.environment !== sample.name ||
        data.artifact_id !== sample.id || data.sha256 !== sample.sha || data.build_digest !== sample.build) p.invalid++
    // 旧宿主缺少关联标识和归档来源。先原样读取并要求页面拒绝，再补充真实清单里的字段，严格模式不做补充。
    if (baseline) {
      if (target.environment_id || data.artifact_version || data.artifact_arch) p.invalid++
      if (mode !== 'legacy') {
        target.environment_id = sample.environment
        data.artifact_version = sample.version
        data.artifact_arch = sample.arch
      }
    }
    if (mode === 'environment') target.environment_id = 'env:other'
    if (mode === 'version') data.artifact_version = sample.version + '-other'
    if (mode === 'host') target.host_id = 'other'
    return Response.json(data)
  }
  /** 无参数，返回当前环境编辑窗口或空值，便于区分同名页面按钮。 */
  p.dialog = () => document.querySelector('[role=dialog]')
  /** 接收 name（完整按钮文本），返回可见控件或空值，禁用状态由调用点核对。 */
  p.button = name => [...document.querySelectorAll('button')].find(node => node.getClientRects().length && node.innerText.trim() === name)
  /** 接收 node（待点击控件），返回是否可操作。失败不触发事件，避免轮询期间重复写入。 */
  p.click = node => {
    if (!node || node.matches(':disabled')) return false
    node.click()
    return true
  }
  /** 接收 name（单选项开头的名称），仅从当前环境弹窗查找，返回单选框或空值。 */
  p.radio = name => [...(p.dialog()?.querySelectorAll('label') || [])].find(row => row.innerText.startsWith(name))?.querySelector('input[type=radio]')
  /** 无参数，返回当前未提交的确认区，失效时为空。 */
  p.preview = () => document.querySelector('[aria-label=核对发布计划]')
}

/** 接收 tab（测试页）、browser（浏览器）、checks（结果字典）、api（宿主请求函数）与 sample（升级样本）。
 * 异步返回最新实例。任何步骤超时、过期预览仍可提交或后台任务出现都令演练失败。 */
async function exercise(tab, browser, checks, api, sample) {
  /** 接收 key（断言名）与 expr（页面表达式），返回完成信号。超时只记录失败项，不输出页面文本或凭据。 */
  async function check(key, expr) {
    checks[key] = await tab.until('((p) => !!p && !!(' + expr + '))(window.deploymentCheck)', 12000) === true
    assert.ok(checks[key], key)
  }
  await check('unassigned', 'p.click(p.button("未分配 · 人工确认"))')
  await check('selectProduction', 'p.click(p.radio("生产"))')
  await check('ready', 'p.button("确认分配") && !p.button("确认分配").disabled')
  // 在另一页面可见期间通过同一宿主更名，保留生产风险并观察原窗口，不刷新整页掩盖失效处理。
  const other = await browser.tab('about:blank', { wait: 0 })
  try {
    await check('hidden', 'document.hidden')
    const renamed = await request(api, 'POST', sample.url, {
      id: sample.environment, name: sample.name, previous: '生产', risk: 'production',
    })
    assert.ok(renamed.id === sample.environment && renamed.name === sample.name && renamed.risk === 'production')
  } finally {
    await other.close()
  }
  await check('stale', '!document.hidden && p.dialog()?.innerText.includes("所选环境已变化") && p.button("确认分配")?.disabled && !p.writes')
  await check('reselect', 'p.click(p.radio("测试副本"))')
  await check('assign', 'p.click(p.button("确认分配"))')
  await check('assigned', '!p.dialog() && p.button("测试副本 · 生产风险") && p.writes === 1 && !p.tasks')
  const saved = await request(api, 'GET', sample.endpoint)
  assert.ok(saved.environment_id === sample.environment && saved.environment_risk === 'production' &&
    saved.environment_name === sample.name && saved.updated_at !== sample.updated && !saved.auto_start)
  await check('open', 'p.click(p.button("发版"))')
  await check('manual', 'p.button("从本地产物库部署 (1)") && !p.reviews && !p.tasks && p.click(p.button("从本地产物库部署 (1)"))')
  await check('assisted', '[...document.querySelectorAll("select")].some(n => n.value === "L2" && n.querySelector("option[value=L3]")?.disabled)')
  let count = 0
  for (const mode of [...(baseline ? ['legacy'] : []), 'environment', 'version', 'host', 'valid']) {
    await tab.eval('window.deploymentCheck.mode = ' + JSON.stringify(mode))
    await check(mode + 'Request', 'p.click(p.button("预览归档发布"))')
    count++
    if (mode !== 'valid') {
      await check(mode + 'Blocked', 'p.reviews === ' + count + ' && !p.preview() && document.body.innerText.includes("与原选择不一致") && !p.button("预览归档发布")?.disabled')
    }
  }
  await check('manualReview', 'p.preview()?.innerText.includes("测试副本 · 生产风险") && p.button("确认发布")?.disabled')
  await check('acknowledge', 'p.click(p.preview()?.querySelector("input[type=checkbox]"))')
  await check('enabled', 'p.button("确认发布") && !p.button("确认发布").disabled')
  // 不点确认。真实改名不会更改实例版本，必须通过部署环境事件撤销尚未提交的预览。
  await request(api, 'POST', sample.url, { id: sample.environment, name: '生产', previous: sample.name, risk: 'production' })
  await check('revoked', '!p.preview() && !p.button("确认发布") && document.body.innerText.includes("发布目标或权限可能已变化")')
  await check('noSubmission', '!p.tasks && !p.invalid && p.writes === 1 && p.reviews === ' + count)
  const current = await request(api, 'GET', sample.endpoint)
  assert.ok(current.updated_at === saved.updated_at && current.environment_name === '生产' && current.environment_id === sample.environment)
  return current
}

/** 接收 api（隔离宿主请求函数）、first（已分配的本机实例）、sample（项目、环境和归档标识）及 checks（断言表）。
 * 返回异步完成信号。仅登记另一条本机记录，使用同一包预览两批，不发送确认。目标或预览错位、解除失败即中止。 */
async function inspectBatch(api, first, sample, checks) {
  const staging = await request(api, 'POST', sample.url, { id: '', previous: '', name: '灰度区', risk: 'staging' })
  assert.ok(staging.id && !staging.builtin && staging.risk === 'staging' && staging.project_id === first.project_id)
  const second = await request(api, 'POST', '/api/deployments', {
    project_id: first.project_id, host_id: '__local__', instance_name: '预发样本', auto_start: false,
  })
  assert.ok(second.id && second.id !== first.id && !second.environment_id && second.host_id === first.host_id && !second.auto_start)
  const url = '/api/deployments/' + encodeURIComponent(second.id) + '/environment'
  const bound = await request(api, 'PUT', url, { project_id: first.project_id, host_id: second.host_id, updated_at: second.updated_at,
    previous: '', previous_name: '', previous_risk: '', environment: staging, clear: false })
  assert.ok(bound.environment_id === staging.id && bound.environment_risk === 'staging' && bound.updated_at !== second.updated_at)
  checks.staging = true
  // 同一主机两个实例按实例编号分批，不能因主机相同丢掉后一个审批目标。
  const order = [bound.id, first.id]
  const plan = await request(api, 'POST', '/api/deploy-tasks/review', {
    kind: 'batch', request_id: randomUUID(), project_id: first.project_id, deployment_ids: order, action: 'deploy',
    expected_versions: { [first.id]: first.updated_at, [bound.id]: bound.updated_at },
    artifact_id: sample.id, artifact_sha256: sample.sha, strategy: 'rolling', stop_on_error: true,
    rollout: { max_unavailable: 1, observe_seconds: 0 },
  })
  assert.ok(plan.level === 'L2' && plan.artifact_id === sample.id && plan.sha256 === sample.sha &&
    plan.build_digest === sample.build && plan.targets.every(row => row.host_id === first.host_id && !row.destination))
  assert.deepEqual(plan.waves.batches, order.map(id => [id]))
  assert.deepEqual(plan.targets.map(row => [row.id, row.risk]), [[bound.id, 'staging'], [first.id, 'production']])
  // 只检查宿主原始响应。旧版对照的浏览器补充字段不得成为新版接口验收依据。
  if (!baseline) {
    assert.ok(plan.artifact_version === sample.version && plan.artifact_arch === sample.arch && !plan.artifact_commit)
    assert.deepEqual(plan.targets.map(row => row.environment_id), [staging.id, sample.environment])
    checks.verifiedSource = true
  }
  checks.twoWaves = true
  const cleared = await request(api, 'PUT', url, { project_id: first.project_id, host_id: bound.host_id, updated_at: bound.updated_at,
    previous: staging.id, previous_name: staging.name, previous_risk: staging.risk, environment: { id: '' }, clear: true })
  assert.ok(cleared.id === second.id && cleared.updated_at !== bound.updated_at && !cleared.environment_id && !cleared.environment_risk)
  checks.cleared = true
}

const [legacy, binary, option] = process.argv.slice(2)
const baseline = option === '--baseline'
assert.ok(legacy && binary && (!option || baseline) && process.argv.length <= 5, '需要旧宿主与待验宿主路径，可选 --baseline')
const builds = await Promise.all([legacy, binary].map(file => fingerprint(resolve(file))))
assert.notEqual(builds[0], builds[1])
const dir = await mkdtemp(join(tmpdir(), 'projects-deployment-'))
const data = join(dir, 'data')
const children = []
const checks = {}
let browser
try {
  const repo = await createDeliveryRepository(dir)
  const old = await startDashbord(resolve(legacy), data, children, repo.env)
  // 旧宿主没有分页项目目录，直接核对当时已经提供的部署模板清单。
  const templates = '/api/projects-hub/deployment/v1'
  assert.deepEqual(await request(old.api, 'GET', templates), [])
  const project = await request(old.api, 'POST', templates, { name: '交付服务', service_type: 'binary', local_dir: repo.repo })
  assert.ok(project.id && project.local_dir === repo.repo)
  const url = '/api/deployment-environments/' + encodeURIComponent(project.id)
  assert.equal((await old.api('GET', url)).status, 404)
  const dep = await request(old.api, 'POST', '/api/deployments', {
    project_id: project.id, host_id: '__local__', instance_name: '联验样本', auto_start: false,
  })
  assert.ok(dep.id && dep.updated_at && dep.project_id === project.id && !dep.environment_id && !dep.auto_start)
  checks.legacy = true
  // 旧进程完整退出后才允许新宿主接管同一临时库。全部迁移交由模块注册执行，脚本不接触数据库。
  await stop(children[0])
  const app = await startDashbord(resolve(binary), data, children, repo.env)
  const endpoint = '/api/deployments/' + encodeURIComponent(dep.id)
  const current = await request(app.api, 'GET', endpoint)
  assert.ok(current.id === dep.id && current.project_id === project.id && current.host_id === '__local__' &&
    current.updated_at === dep.updated_at && !current.environment_id && !current.environment_risk && !current.environment_name)
  const rows = await request(app.api, 'GET', url)
  assert.deepEqual(rows.map(row => row.builtin).sort(), ['development', 'production', 'staging', 'test'])
  const prod = rows.find(row => row.builtin === 'production')
  assert.ok(prod.id && prod.project_id === project.id && prod.risk === 'production')
  checks.upgraded = true
  // 导入单个无执行权限的文本文件，跳过构建。不能给导入包附加工作树的提交号。
  const archive = await request(app.api, 'POST', '/api/projects/' + encodeURIComponent(project.id) + '/artifacts/import-local',
    { path: join(repo.repo, 'delivery.txt'), arch: 'any' })
  assert.ok(archive.id && archive.project_id === project.id && !archive.git_commit && archive.version &&
    archive.arch === 'any' && /^[a-f0-9]{64}$/.test(archive.sha256))
  checks.archive = true
  const sample = { id: archive.id, sha: archive.sha256, build: archive.build_digest, version: archive.version,
    arch: archive.arch, name: '测试副本', environment: prod.id, instance: dep.id }
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const tab = await browser.tab(app.base + '/#projects/deployments', {
    wait: 0, before: '(' + observe.toString() + ')(' + JSON.stringify(sample) + ',' + baseline + ')',
  })
  const first = await exercise(tab, browser, checks, app.api, { ...sample, url, endpoint, updated: dep.updated_at })
  await inspectBatch(app.api, first, { ...sample, url }, checks)
  assert.deepEqual(await request(app.api, 'GET', '/api/deploy-tasks'), [])
  checks.noTasks = true
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.noTasks && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, builds, simulatedEcho: baseline, checks, passed: !!passed }))
if (!passed) process.exitCode = 1
