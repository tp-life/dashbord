#!/usr/bin/env node
/** Q47–Q53 在全新临时库内执行两台虚拟本机静态站点的发布、观察与恢复。
 * 不构建、不运行服务命令、不配置代理。所有目标、链接和 HTTP 探活均限制在本次临时目录或回环端口。
 * 报告仅保留宿主指纹和核对项，本机任务、现场目录与回执不进入跨端同步或备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdir, mkdtemp, readlink, realpath, rename, rm, symlink } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

const binary = resolve(process.argv[2] || 'bin/dashbord')
const baseline = process.argv.includes('--baseline')
const dir = await realpath(await mkdtemp(join(tmpdir(), 'projects-waves-')))
const children = []
const checks = {}
const sites = [join(dir, 'first'), join(dir, 'second')]
const link = join(sites[0], 'current')
let fault = ''
let previous, replacement, probeError
let failures = 0, restored = 0, samples = 0

/** 接收 req（HTTP 请求）和 res（HTTP 响应），无业务返回值。只在首站已完成切换后注入故障。
 * 把故障注入放在探活响应前，避免用固定延时猜测切换窗口。文件异常会让最终核对失败。
 */
const server = createServer(async (req, res) => {
  let status = 200
  try {
    // 第二站被指定为金丝雀。首次启动检查通过后，只让观察窗内的第一个样本失败。
    if (req.url === '/1' && fault === 'canary' && ++samples === 2) status = 503
    if (req.url === '/0' && (fault === 'manual' || fault === 'health')) {
      const current = await readlink(link)
      if (fault === 'health') {
        if (current !== previous) {
          failures++
          status = 503
        } else if (failures) restored++
      } else if (fault === 'manual' && current === previous) {
        // 用同一临时站点的另一个已发布版本模拟人工切换，切换后仍返回健康，检验是否独立核对指向。
        fault = ''
        await symlink(replacement, link + '.manual')
        await rename(link + '.manual', link)
      }
    }
  } catch (err) {
    probeError = err
    status = 503
  }
  res.writeHead(status).end()
})

/** 接收 api（临时宿主请求函数）和 body（已核对的意图），只提交一次，返回最终快照。
 * 只轮询原号，超时、失联、错误编号或注入异常直接停止，不重发写请求。
 */
async function execute(api, body) {
  let task = await request(api, 'POST', '/api/deploy-tasks', body)
  const end = Date.now() + 30000
  while (task.status === 'running') {
    assert.ok(Date.now() < end, '发布未在限定时间内结束')
    await sleep(100)
    task = await request(api, 'GET', '/api/deploy-tasks/' + body.request_id)
  }
  if (probeError) throw probeError
  assert.equal(task.id, body.request_id)
  return task
}

try {
  const repo = await createDeliveryRepository(dir)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const { api } = await startDashbord(binary, join(dir, 'data'), children, { ...repo.env, HOME: dir })
  const hub = await emptyWorkspace(api)
  const project = await request(api, 'POST', hub + 'deployment/v1', {
    name: '分批静态站点', service_type: 'frontend', local_dir: repo.repo,
  })
  assert.ok(project.id && project.local_dir === repo.repo && !project.post_extract_cmd)
  const endpoints = []
  const probes = []
  for (const [index, path] of sites.entries()) {
    await mkdir(path)
    probes.push('http://127.0.0.1:' + server.address().port + '/' + index)
    const row = await request(api, 'POST', '/api/deployments', {
      project_id: project.id, instance_name: 'site-' + index, host_id: '__local__', remote_dir: path,
      process_mode: 'static', auto_start: false, caddy_enabled: false, health_check_type: 'http',
      health_check_target: probes[index], health_check_timeout: 1,
    })
    assert.ok(row.id)
    endpoints.push('/api/deployments/' + encodeURIComponent(row.id))
  }
  const archive = await request(api, 'POST', '/api/projects/' + project.id + '/artifacts/import-local',
    { path: join(repo.repo, 'delivery.txt'), arch: 'any' })
  assert.ok(archive.id && archive.sha256 && archive.project_id === project.id && archive.arch === 'any')

  /** 接收 index（站点序号），返回宿主实际保存的实例。任何路径、模式或探活地址偏离临时现场时中止。 */
  async function read(index) {
    const d = await request(api, 'GET', endpoints[index])
    assert.ok(d.project_id === project.id && d.updated_at && d.host_id === '__local__' &&
      d.remote_dir === sites[index] && d.process_mode === 'static' && !d.caddy_enabled && !d.auto_start &&
      d.health_check_type === 'http' && d.health_check_target === probes[index] && !d.config_files?.length && !d.shared_paths?.length)
    return d
  }

  /** 接收 strategy（批次策略或手工回滚）和 target（可选历史版本名），返回已明确确认的请求。
   * 每次重新读取全部目标并校验预览，禁止沿用其他请求的令牌、级别或目录。 */
  async function review(strategy, target) {
    const rows = [await read(0)]
    if (!target) rows.push(await read(1))
    const ids = rows.map(row => row.id)
    const body = { project_id: project.id, request_id: randomUUID(), level: 'L2',
      expected_versions: Object.fromEntries(rows.map(row => [row.id, row.updated_at])),
      ...target ? { kind: 'single', deployment_id: ids[0], mode: 'rollback', target_version: target } :
        { kind: 'batch', deployment_ids: ids, action: 'deploy', strategy, stop_on_error: true,
          artifact_id: archive.id, artifact_sha256: archive.sha256,
          rollout: strategy === 'canary' ? { max_unavailable: 1, observe_seconds: 5, canary_id: ids[1] }
            : { max_unavailable: strategy === 'parallel' ? 2 : 1, observe_seconds: 0 } } }
    const plan = await request(api, 'POST', '/api/deploy-tasks/review', body)
    assert.ok(plan.confirmation && plan.level === 'L2' && plan.targets.length === rows.length &&
      plan.targets.every((item, i) => item.id === ids[i] && item.directory === sites[i] && item.host_id === '__local__'))
    if (target) assert.equal(plan.target_version, target)
    else {
      assert.ok(plan.artifact_id === archive.id && plan.sha256 === archive.sha256)
      const order = strategy === 'canary' ? [...ids].reverse() : ids
      assert.deepEqual(plan.waves.batches, strategy === 'parallel' ? [ids] : order.map(id => [id]))
    }
    return { ...body, confirmation: plan.confirmation, acknowledge_warnings: true }
  }

  // 预览后修改后一台站点。整批必须在受理前拒绝，连首台也不能有新流水。
  const stale = await review('rolling')
  const second = await read(1)
  await request(api, 'PUT', endpoints[1], { ...second, instance_name: 'changed' })
  assert.notEqual((await read(1)).updated_at, second.updated_at)
  assert.equal((await api('POST', '/api/deploy-tasks', stale)).status, 409)
  assert.equal((await api('GET', '/api/deploy-tasks/' + stale.request_id)).status, 404)
  for (const endpoint of endpoints) assert.equal((await request(api, 'GET', endpoint + '/releases'))?.length ?? 0, 0)
  checks.staleRejected = true

  const seed = await execute(api, await review('parallel'))
  assert.equal(seed.status, 'success')
  const first = await read(0)
  const peer = await read(1)
  previous = join(sites[0], 'releases', first.current_release)
  assert.ok(first.current_release && peer.current_release && await readlink(link) === previous)
  const untouched = join(sites[1], 'releases', peer.current_release)
  assert.equal(await readlink(join(sites[1], 'current')), untouched)
  checks.parallel = true

  // 首台切换后持续返回 503，只有恢复原指向后才允许探活成功。第二台必须没有新的发布记录。
  fault = 'health'
  const stopped = await execute(api, await review('rolling'))
  fault = ''
  assert.ok(stopped.status === 'error' && stopped.instance_status[first.id].status === 'failed' &&
    stopped.instance_status[peer.id].status === 'skipped')
  assert.ok(failures > 0 && restored > 0 && await readlink(link) === previous)
  const history = await request(api, 'GET', endpoints[0] + '/releases')
  const recovery = history[0].recovery
  assert.ok(history.length === 2 && recovery.failure === 'health' && recovery.health === 'passed' && recovery.pointer === 'verified')
  assert.equal((await request(api, 'GET', endpoints[1] + '/releases')).length, 1)
  assert.equal(await readlink(join(sites[1], 'current')), untouched)
  checks.restoredAndProbed = checks.nextSkipped = true

  const rolled = await execute(api, await review('rolling'))
  assert.equal(rolled.status, 'success')
  replacement = await readlink(link)
  assert.ok(replacement !== previous && replacement === join(sites[0], 'releases', (await read(0)).current_release))
  assert.notEqual(await readlink(join(sites[1], 'current')), untouched)
  checks.rolling = true

  const listURL = endpoints[0] + '/remote-releases?expected_version='
  const current = await read(0)
  const versions = await request(api, 'GET', listURL + encodeURIComponent(current.updated_at))
  assert.ok(versions.versions.includes(first.current_release))
  if (!baseline) {
    assert.ok(versions.deployment_id === first.id && versions.updated_at === current.updated_at)
    assert.equal((await api('GET', listURL + encodeURIComponent(first.updated_at))).status, 409)
    checks.boundVersions = true
  }
  fault = 'manual'
  const manual = await execute(api, await review('rollback', first.current_release))
  assert.ok(!fault && manual.status === 'unverified' && await readlink(link) === replacement)
  const last = (await request(api, 'GET', endpoints[0] + '/releases'))[0]
  assert.ok(last.action === 'rollback' && last.status === 'unverified' && last.recovery.pointer === 'unverified' &&
    last.recovery.health === 'passed' && last.recovery.failure === 'verify')
  checks.manualChangePreserved = true

  // 指定第二台先行，避免实现仅凭清单顺序发布也能通过。首次探活已通过，观察异常需保留发布回执。
  const before = await request(api, 'GET', endpoints[0] + '/releases')
  const canary = await review('canary')
  fault = 'canary'
  const observed = await execute(api, canary)
  fault = ''
  assert.ok(samples === 2 && observed.status === 'error' && observed.instance_status[peer.id].status === 'unverified' &&
    observed.instance_status[first.id].status === 'skipped' && await readlink(link) === replacement)
  const after = await request(api, 'GET', endpoints[0] + '/releases')
  assert.ok(before.length === after.length && before[0].id === after[0].id)
  const peerHistory = await request(api, 'GET', endpoints[1] + '/releases')
  assert.ok(peerHistory.length === 3 && peerHistory[0].status === 'success' &&
    await readlink(join(sites[1], 'current')) === join(sites[1], 'releases', peerHistory[0].version))
  checks.canaryObservation = true

  // 回执按原请求号只读核实。不能包含本机产物路径、实例标识或管理连接，且不能因读取再发起交付。
  const receipt = await request(api, 'GET', '/api/deploy-tasks/' + canary.request_id + '?receipt=1')
  assert.ok(receipt.receipt_only && receipt.id === canary.request_id && receipt.status === observed.status)
  assert.ok(![dir, peer.id, first.id, archive.id, probes[1]].some(value => JSON.stringify(receipt).includes(value)))
  assert.deepEqual(receipt.batch_progress, [['unverified'], ['skipped']])
  checks.localReceipt = true

  // 静态站点只检查临时链接和回环端口。即使主动探活通过，也不能据此获得服务启动许可。
  const site = await read(1)
  const endpoint = endpoints[1]
  const identity = { project_id: site.project_id, host_id: site.host_id, updated_at: site.updated_at }
  if (!baseline) {
    const wrong = await api('POST', endpoint + '/inspect-health', { ...identity, host_id: 'other' })
    assert.equal(wrong.status, 409)
    checks.inspectIdentity = true
  }
  const probe = await request(api, 'POST', endpoint + '/inspect-health', identity)
  const overview = await request(api, 'GET', '/api/overview')
  const signal = overview.signals[site.id]
  assert.ok(probe.inspected && signal.reachable && signal.health === 'passed' && signal.pointer === 'matched')
  checks.manualInspection = true
  const permission = await request(api, 'GET', endpoint + '/recovery')
  assert.ok(!permission.active && !permission.ticket && permission.reason)
  checks.noLocalGrant = true

  // 两个窗口对照同一份草稿，随机标记只保存在临时数据库，不进入报告。第二次写入必须被拒绝。
  const marker = randomUUID()
  await request(api, 'PUT', endpoint, { ...site, env_vars: [{ key: 'TEST_ONLY', value: marker }] })
  const draft = await read(1)
  assert.ok(draft.updated_at !== site.updated_at && draft.env_vars.some(item => item.value === marker))
  const historyURL = endpoint + '/config-history'
  /** 无参数，返回本页默认选中回执的复制请求。引用串项、差异泄密或确认缺失直接终止。 */
  async function previewCopy() {
    const view = await request(api, 'GET', historyURL + '?offset=0')
    assert.ok(view.copyable && view.selected === peerHistory[0].id && view.draft === draft.updated_at)
    assert.ok(!JSON.stringify(view).includes(marker) && view.changes.some(item => item.name === 'TEST_ONLY'))
    if (!baseline) assert.ok(view.confirmation && view.deployment_id === site.id && Date.parse(view.expires_at) > Date.parse(view.sampled_at))
    return { revision: view.selected, draft: view.draft, confirmation: view.confirmation, confirm: true }
  }
  const one = await previewCopy()
  const two = await previewCopy()
  // 旧程序只有草稿时间校验，不能据此认定一次性确认生效。阶段末默认要求两份独立确认。
  if (!baseline) assert.notEqual(one.confirmation, two.confirmation)
  const copied = await request(api, 'POST', historyURL + '/copy', one)
  assert.ok(!JSON.stringify(copied).includes(marker) && copied.updated_at !== one.draft)
  if (!baseline) {
    assert.ok(copied.deployment_id === site.id && copied.revision === one.revision && copied.draft === one.draft)
    checks.copyIdentity = true
  }
  assert.equal((await api('POST', historyURL + '/copy', two)).status, 409)
  const saved = await read(1)
  assert.ok(saved.updated_at === copied.updated_at && !saved.env_vars?.length && saved.current_release === site.current_release)
  const finalHistory = await request(api, 'GET', endpoint + '/releases')
  assert.ok(finalHistory.length === peerHistory.length && finalHistory[0].id === peerHistory[0].id &&
    await readlink(join(sites[1], 'current')) === join(sites[1], 'releases', site.current_release))
  checks.redactedDraftOnly = checks.secondWindowRejected = true
  console.log(JSON.stringify({ host: await fingerprint(binary), baseline, checks }))
} finally {
  for (const child of children.reverse()) await stop(child)
  server.close()
  server.closeAllConnections()
  await rm(dir, { recursive: true, force: true })
}
