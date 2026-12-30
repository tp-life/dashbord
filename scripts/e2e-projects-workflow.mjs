#!/usr/bin/env node
/** Q35–Q38 工作流中断联验。只启动本轮临时宿主及临时仓库内的限时任务，不访问外部仓库或真实本机服务。
 * 运行凭证、进程标识和检查点属于本机状态，报告仅保存构建指纹及断言结果，不参与同步与备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { cp, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { delimiter, dirname, join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { freePort, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

// 子任务和首进程同组，但不继承宿主的输出管道。令首进程先退出，单查它的进程号就会错误放行。
// 两者都有独立时限，演练进程自身意外退出时也不会留下常驻任务。
const stage = `
/** 临时任务接收命令行阶段名，不返回业务数据。文件读写失败或等待超过三十秒时以非零状态退出。 */
import { spawn } from 'node:child_process'
import { appendFileSync, existsSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { setTimeout as sleep } from 'node:timers/promises'
const phase = process.argv[2]
const deadline = Date.now() + 30000
if (phase === 'service') {
  // 仅在回环地址接受探活。每个实例独立退出，旧实例的释放文件不能让下一次启动提前成功收尾。
  /** 接收 socket（探测连接），关闭连接，无返回值，监听失败由当前任务报错并退出。 */
  const server = createServer(socket => socket.end())
  server.listen(Number(process.env.PORT), '127.0.0.1')
  appendFileSync('instances', '1')
  writeFileSync('service', String(process.pid))
  while (!existsSync('exit-' + process.pid) && !existsSync('shutdown') && Date.now() < deadline) await sleep(50)
  server.close()
} else if (phase === 'prepare') {
  appendFileSync('starts', 'prepare\\n')
  writeFileSync('artifact', 'verified')
} else if (phase === 'worker') {
  writeFileSync('worker', String(process.pid))
  while (!existsSync('release')) {
    if (Date.now() > deadline) process.exit(1)
    await sleep(40)
  }
} else if (phase === 'consume') {
  appendFileSync('starts', 'consume\\n')
  if (!existsSync('release')) {
    const child = spawn(process.execPath, ['stage.mjs', 'worker'], { stdio: 'ignore' })
    child.unref()
    writeFileSync('leader', String(process.pid))
    while (!existsSync('detach') && !existsSync('release')) {
      if (Date.now() > deadline) process.exit(1)
      await sleep(40)
    }
  } else {
    writeFileSync('result', 'finished')
  }
} else process.exit(2)
`

/** 接收 probe（异步只读函数）和 label（失败原因字符串），返回首次满足条件的值。
 * 最多轮询八秒，只重试尚未就绪的观察，网络与业务错误直接抛出，写请求一律不重试。 */
async function waitFor(probe, label) {
  const deadline = Date.now() + 8000
  do {
    const result = await probe()
    if (result) return result
    await sleep(60)
  } while (Date.now() < deadline)
  throw new Error(label)
}

/** 接收 id（正数为进程、负数为进程组），使用信号零只读核对，返回是否仍存在。
 * 只把明确不存在视为退出，权限错误或无效标识直接中止。不通过历史进程号发送停止信号。 */
function present(id) {
  assert.ok(Number.isSafeInteger(id) && Math.abs(id) > 1)
  try {
    process.kill(id, 0)
    return true
  } catch (error) {
    if (error.code === 'ESRCH') return false
    throw error
  }
}

/** 接收 repo（临时仓库路径）和 name（标记文件名），返回已启动的进程号。
 * 首次写入时可能尚未创建或仍为空，只等待完整数字，其他文件错误直接抛出。 */
async function readPid(repo, name) {
  return waitFor(async () => {
    try {
      const value = await readFile(join(repo, name), 'utf8')
      return /^\d+$/.test(value) && Number(value)
    } catch (error) {
      if (error.code !== 'ENOENT') throw error
      return false
    }
  }, '样本进程未按时启动')
}

/** 接收 api（请求函数）、path（项目接口）、project（项目标识）和 repo（临时目录），返回服务配置标识及状态查询路径。
 * 经运行配置二次确认取得命令，再从本机服务公开入口登记。工作流须通过授权能力自行匹配，缺少能力时演练失败。 */
async function registerService(api, path, project, repo) {
  const id = randomUUID()
  const definition = { name: '临时探活服务', kind: 'service', program: 'node', args: ['stage.mjs', 'service'],
    dir: '.', port: await freePort() }
  const { version } = await request(api, 'PUT', path + '/run-profiles', { id, definition })
  const launch = path + '/run-profiles/launch'
  const { preview } = await request(api, 'POST', launch, { id, version })
  const { service } = await request(api, 'POST', launch, { id, version, token: preview.token })
  assert.ok(service?.command && service.dir === '.')
  const saved = await request(api, 'POST', '/api/local/services', {
    name: service.name, kind: 'process', project_id: project, spec: { command: service.command, cwd: repo },
  })
  assert.ok(saved.id && saved.project_id === project, '未能登记临时项目服务')
  return { id, servicePath: '/api/local/services/' + encodeURIComponent(saved.id) }
}

/** 接收 api（临时宿主请求函数）和 repo（独立仓库路径），返回项目接口、运行配置和工作流版本对象。
 * 任务只声明本轮创建的文件。导入、保存或版本校验失败即停止。 */
async function prepare(api, repo) {
  await writeFile(join(repo, 'stage.mjs'), stage, { flag: 'wx' })
  const root = await emptyWorkspace(api)
  const [item] = await request(api, 'POST', root + 'import', { dirs: [repo] })
  assert.ok(!item.existed && item.project?.id && item.project.local_dir === repo, '导入的项目不属于临时工作台')
  const path = root + encodeURIComponent(item.project.id)
  const profiles = []
  for (const name of ['prepare', 'consume']) {
    const id = randomUUID()
    const definition = { name, kind: 'task', program: 'node', args: ['stage.mjs', name], dir: '.',
      env: ['WORKFLOW_SAMPLE'], files: ['stage.mjs'], timeout: 40, success: [0] }
    const { version } = await request(api, 'PUT', path + '/run-profiles', { id, definition })
    assert.ok(version)
    profiles.push({ id, version })
  }
  const { id: service, servicePath } = await registerService(api, path, item.project.id, repo)
  const id = randomUUID()
  const flow = { name: '中断后复核', parallel: 1, failure: 'stop', steps: [
    { key: 'prepare', profile: profiles[0].id, outputs: ['artifact'] },
    { key: 'server', profile: service, needs: ['prepare'], ready_seconds: 6, cleanup: true },
    { key: 'consume', profile: profiles[1].id, needs: ['server'], outputs: ['result'] },
  ] }
  const { version } = await request(api, 'PUT', path + '/workflows', { id, flow })
  assert.ok(version)
  return { path, servicePath, profile: profiles[0], workflow: { id, version } }
}

/** 接收 api（请求函数）、flows（记录路径）及 id（本轮作业标识），返回已完成的指定记录。
 * 历史顺序可能随时间变化，始终按标识查找，不将旧结果当作本次成功。请求失败或超时抛错。 */
async function terminalRecord(api, flows, id) {
  assert.ok(id)
  return waitFor(async () => {
    const { runs } = await request(api, 'GET', flows)
    return runs.find(row => row.id === id && !row.active)
  }, '工作流未形成终态')
}

/** 接收 api（请求函数）、repo（新建样本目录）及 setup（项目接口与定义版本），无业务返回值。
 * 只交换本轮临时仓库的登记目录。分支和提交完全一致时，变更物理身份仍须注销旧批准。任何非预期回执均中止。 */
async function checkBinding(api, repo, { path, profile, workflow }) {
  const inputs = path + '/run-profiles/inputs'
  const task = path + '/run-profiles/launch'
  const flow = path + '/workflows/launch'
  const { base } = await request(api, 'POST', inputs, { ...profile, root: repo })
  assert.ok(base)
  const sample = randomUUID()
  const runtime = { base, root: repo, temporary: { WORKFLOW_SAMPLE: sample } }
  const single = { ...profile, ...runtime }
  const batch = { ...workflow, inputs: { prepare: runtime } }
  const one = await request(api, 'POST', task, single)
  const all = await request(api, 'POST', flow, batch)
  assert.ok(one.preview.token && all.preview.token && !JSON.stringify([one, all]).includes(sample), '临时输入被回显或授权缺失')
  const confirmTask = { ...single, token: one.preview.token }
  const confirmFlow = { ...batch, token: all.preview.token }

  // 保留原目录而非原地覆盖，避免文件系统重用目录编号。副本和原件均位于本轮隔离目录。
  const current = join(repo, '.git')
  const saved = join(dirname(repo), 'original-git')
  const copy = join(dirname(repo), 'replacement-git')
  await cp(current, copy, { recursive: true, force: false, errorOnExist: true })
  await rename(current, saved)
  await rename(copy, current)
  try {
    const changed = await request(api, 'POST', inputs, { ...profile, root: repo })
    assert.ok(changed.base && changed.base !== base, '登记目录替换未更新输入基线')
    assert.equal((await api('POST', inputs, { ...profile, root: repo, base, tree: runtime.temporary })).status, 409)
    assert.equal((await api('POST', task, confirmTask)).status, 409)
    assert.equal((await api('POST', flow, confirmFlow)).status, 409)
  } finally {
    await rename(current, copy)
    await rename(saved, current)
  }
  // 原目录恢复后再试一次，排除仅因基线暂时不同而失败、批准仍可重放的情况。
  const restored = await request(api, 'POST', inputs, { ...profile, root: repo })
  assert.ok(restored.base === base)
  assert.equal((await api('POST', task, confirmTask)).status, 409)
  assert.equal((await api('POST', flow, confirmFlow)).status, 409)
}

/** 接收 repo（样本目录），通知仍在运行的样本退出，无返回值。退出超时或无法核实进程状态时抛错。
 * 服务被接管后可独立存活，删除目录前须等它看见退出标记。启动前就失败时允许标记文件不存在。 */
async function releaseFixtures(repo) {
  await writeFile(join(repo, 'shutdown'), '')
  await writeFile(join(repo, 'release'), '')
  for (const name of ['leader', 'worker', 'service']) {
    try {
      const id = Number(await readFile(join(repo, name), 'utf8'))
      await waitFor(() => !present(id), '临时进程尚未退出')
    } catch (error) {
      if (error.code !== 'ENOENT') throw error
    }
  }
}

/** 接收 binary（宿主路径）、dir（临时目录）和 children（本轮子进程数组），返回脱敏的验证结果。
 * 只在首步产物和下游进程回执都已落盘后中断自己创建的宿主。失败时通过文件放行任务，再由外层清理工作台。 */
async function exercise(binary, dir, children) {
  const { repo, env } = await createDeliveryRepository(dir)
  const data = join(dir, 'data')
  const options = { ...env, GIT_ALLOW_PROTOCOL: '', NODE_OPTIONS: undefined, NODE_PATH: undefined,
    WORKFLOW_SAMPLE: 'isolated', PATH: dirname(process.execPath) + delimiter + process.env.PATH }
  const first = await startDashbord(binary, data, children, options)
  const host = children.at(-1)
  const setup = await prepare(first.api, repo)
  await checkBinding(first.api, repo, setup)
  const { path, servicePath, profile, workflow } = setup
  const profiles = path + '/run-profiles/launch'
  const flows = path + '/workflows'
  const launch = flows + '/launch'
  /** 接收 api（请求函数），返回本项目的本机流程记录数组，读取失败向外抛出。 */
  const history = async api => (await request(api, 'GET', flows)).runs
  /** 接收 api（请求函数）、url（启动路径）及 input（定义版本与可选历史），返回预览，缺少一次性凭证则中止。 */
  const preview = async (api, url, input) => {
    const { preview } = await request(api, 'POST', url, input)
    assert.ok(preview?.token, '缺少预览凭证')
    return preview
  }
  const staleProfile = await preview(first.api, profiles, profile)
  const staleFlow = await preview(first.api, launch, workflow)
  const approved = await preview(first.api, launch, workflow)
  assert.equal(approved.services.server.existing, false)
  try {
    const { run } = await request(first.api, 'POST', launch, { ...workflow, token: approved.token })
    assert.ok(run)
    const leader = await readPid(repo, 'leader')
    const worker = await readPid(repo, 'worker')
    const service = await readPid(repo, 'service')
    await waitFor(async () => {
      const [row] = await history(first.api)
      return row?.id === run && row.active && row.steps.prepare.state === 'success' &&
        row.steps.consume.state === 'running' && row.steps.consume.run
    }, '未观察到在途任务检查点')
    assert.ok(present(leader) && present(worker) && present(-leader))

    // 正常关闭会主动取消工作流。此处仅对当前脚本启动且仍持有句柄的临时宿主模拟非正常退出。
    const exited = once(host, 'exit')
    assert.equal(host.kill('SIGKILL'), true)
    const [, signal] = await exited
    assert.equal(signal, 'SIGKILL')
    await writeFile(join(repo, 'detach'), '')
    await waitFor(() => !present(leader) && present(worker) && present(-leader), '未复现首进程已退出而同组成员仍在')
    const { api } = await startDashbord(binary, data, children, options, Number(new URL(first.base).port))
    const [prior] = await history(api)
    assert.ok(prior.id === run && !prior.active && prior.state === 'interrupted' && prior.steps.consume.state === 'unknown')
    assert.ok(Object.values(prior.steps).every(row => !row.run && !row.pid && !row.input && !row.output && !row.lease), '历史泄露进程、凭证或摘要')
    assert.ok(present(service) && prior.steps.server.cleanup, '中断后必须保留原服务与核对提示')
    const resume = { ...workflow, previous: run }
    assert.equal((await api('POST', profiles, { ...profile, token: staleProfile.token })).status, 409)
    assert.equal((await api('POST', launch, { ...workflow, token: staleFlow.token })).status, 409)
    assert.equal((await api('POST', flows + '/' + encodeURIComponent(run) + '/cancel', {})).status, 409)
    const blocked = await api('POST', launch, resume)
    assert.ok(blocked.status === 409 && blocked.text.includes('进程状态无法确认') && present(worker), '仍有进程时错误允许续办或停止了历史进程')
    assert.equal((await history(api)).length, 1)

    // 先等待整个旧进程组自行退出。审批后替换产物必须令旧批准失效，即便文件恢复原状也不可重放。
    await writeFile(join(repo, 'release'), '')
    await waitFor(() => !present(-leader) && !present(worker), '旧进程组未退出')
    const before = await preview(api, launch, resume)
    assert.equal(before.services.server.existing, true)
    assert.deepEqual(before.reuse, { prepare: true })
    await writeFile(join(repo, 'artifact'), 'replaced')
    const stale = { ...resume, token: before.token }
    assert.equal((await api('POST', launch, stale)).status, 409)
    await writeFile(join(repo, 'artifact'), 'verified')
    assert.equal((await api('POST', launch, stale)).status, 409)
    const fresh = await preview(api, launch, resume)
    assert.deepEqual(fresh.reuse, { prepare: true })
    const confirmed = { ...resume, token: fresh.token }
    const next = await request(api, 'POST', launch, confirmed)
    assert.ok(next.run && next.run !== run)
    const finished = await terminalRecord(api, flows, next.run)
    assert.ok(finished.state === 'success' && finished.steps.prepare.state === 'reused' &&
      finished.steps.prepare.attempts === 0 && finished.steps.consume.attempts === 1)
    assert.equal((await api('POST', launch, confirmed)).status, 409)
    const records = await history(api)
    assert.ok(records.length === 2 && records.some(row => row.id === run && row.state === 'interrupted'))
    assert.equal(await readFile(join(repo, 'starts'), 'utf8'), 'prepare\nconsume\nconsume\n')
    assert.equal(await readFile(join(repo, 'result'), 'utf8'), 'finished')
    assert.ok(present(service) && finished.steps.server.cleanup.includes('未取得停止权'))
    assert.equal(await readFile(join(repo, 'instances'), 'utf8'), '1')

    // 让接管的旧服务自行退出。只有下一次全新启动才有停止权，需同时核对收尾回执和实际进程退出。
    await writeFile(join(repo, 'exit-' + service), '')
    // 接管进程的父进程已经消失，服务管理器无法收集退出码，会标记为失败。必须同时核对实例消失与退出码未知。
    await waitFor(async () => {
      const { status } = await request(api, 'GET', servicePath)
      return status.state === 'failed' && status.exit_code == null && !status.main_pid && !present(service)
    }, '服务所有者未释放旧实例')
    const clean = await preview(api, launch, workflow)
    assert.equal(clean.services.server.existing, false)
    const owned = await request(api, 'POST', launch, { ...workflow, token: clean.token })
    const done = await terminalRecord(api, flows, owned.run)
    assert.ok(done.state === 'success' && done.steps.server.cleanup.includes('已停止本次启动的实例'))
    const replacement = await readPid(repo, 'service')
    assert.ok(replacement !== service && !present(replacement))
    assert.equal(await readFile(join(repo, 'instances'), 'utf8'), '11')
    return { bindingRechecked: true, interrupted: true, groupBlocked: true, approvalsExpired: true, artifactRechecked: true,
      resumedOnce: true, existingServiceKept: true, ownedServiceStopped: true }
  } finally {
    await releaseFixtures(repo)
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-workflow-'))
const children = []
let checks
try {
  checks = await exercise(binary, dir, children)
} finally {
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
// 清理完成后才允许发布通过记录，避免漏掉临时服务残留或工作台回收失败。
console.log(JSON.stringify({ version: 1, build, checks, passed: true }))
