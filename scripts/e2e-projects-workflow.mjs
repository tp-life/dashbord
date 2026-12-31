#!/usr/bin/env node
/** Q35–Q38 工作流中断联验。只启动本轮临时宿主及临时仓库内的限时任务，不访问外部仓库或真实本机服务。
 * 运行凭证、进程标识和检查点属于本机状态，报告仅保存构建指纹及断言结果，不参与同步与备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { cp, link, mkdir, mkdtemp, readFile, rename, rm, symlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { delimiter, dirname, join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { freePort, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository, createDeliveryWorktree } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

// 子任务和首进程同组，但不继承宿主的输出管道。令首进程先退出，单查它的进程号就会错误放行。
// 两者都有独立时限，演练进程自身意外退出时也不会留下常驻任务。
const stage = `
/** 临时任务接收命令行阶段名，不返回业务数据。文件读写失败或等待超过三十秒时以非零状态退出。 */
import { spawn } from 'node:child_process'
import { appendFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { setTimeout as sleep } from 'node:timers/promises'
const phase = process.argv[2]
const deadline = Date.now() + 30000
if (phase === 'server' || phase === 'gateway') {
  // 仅在回环地址接受探活。每个实例独立退出，旧实例的释放文件不能让下一次启动提前成功收尾。
  /** 接收 socket（探测连接），关闭连接，无返回值，监听失败由当前任务报错并退出。 */
  const server = createServer(socket => socket.end())
  let stopping = false
  /** 无参信号处理器记录实际收到的停止次序，无返回值，写入失败使进程退出。 */
  process.once('SIGTERM', () => {
    appendFileSync('stops', phase + '\\n')
    stopping = true
  })
  // 故意不监听的样本仍保持进程存活，验证服务不能仅靠进程存在就放行后继。
  const listening = !existsSync('no-listen')
  if (listening) server.listen(Number(process.env.PORT), '127.0.0.1')
  appendFileSync('instances', phase + '\\n')
  writeFileSync(phase, String(process.pid))
  while (!existsSync('exit-' + process.pid) && !existsSync('shutdown') && Date.now() < deadline) {
    // 让网关暂留在收尾阶段，供验收端确认基础服务仍存活且不能撤销已经作出的收尾决定。
    if (stopping && (phase === 'server' || existsSync('finish'))) break
    await sleep(50)
  }
  if (listening) server.close()
} else if (phase === 'retry') {
  // 两次尝试共享一个固定结果。首次用临时故障码退出，第二次才可成功，记录时间用于核对最短退避。
  const first = !existsSync('retry.starts')
  appendFileSync('retry.starts', String(Date.now()) + '\\n')
  if (first) process.exitCode = 75
} else if (phase === 'prepare' || phase === 'index') {
  // 第一次两个分支必须同时进入，串行执行会等待超时。续办时允许另一个分支直接复用旧产物。
  const peer = phase === 'prepare' ? 'index' : 'prepare'
  appendFileSync(phase + '.starts', '1')
  while (!existsSync(peer + '.starts')) {
    if (Date.now() > deadline) process.exit(1)
    await sleep(30)
  }
  if (phase === 'prepare') writeFileSync('artifact', 'verified')
  else writeFileSync('build/index.out', readFileSync('index.starts'))
} else if (phase === 'assemble') {
  // 让汇合产物体现两侧实际内容。只检查调度记录无法排除仍在读第一次运行的旧文件。
  const merged = readFileSync('artifact', 'utf8') + '/' + readFileSync('build/index.out', 'utf8')
  writeFileSync('merged', merged)
  appendFileSync('starts', 'assemble\\n')
} else if (phase === 'worker') {
  writeFileSync('worker', String(process.pid))
  while (!existsSync('release')) {
    if (Date.now() > deadline) process.exit(1)
    await sleep(40)
  }
} else if (phase === 'consume') {
  appendFileSync('starts', 'consume\\n')
  if (existsSync('hold')) {
    writeFileSync('waiting', String(process.pid))
    while (!existsSync('shutdown') && Date.now() < deadline) await sleep(50)
    process.exit(2)
  }
  if (!existsSync('release')) {
    const child = spawn(process.execPath, ['stage.mjs', 'worker'], { stdio: 'ignore' })
    child.unref()
    writeFileSync('leader', String(process.pid))
    while (!existsSync('detach') && !existsSync('release')) {
      if (Date.now() > deadline) process.exit(1)
      await sleep(40)
    }
  } else {
    writeFileSync('result', readFileSync('merged'))
  }
} else process.exit(2)
`

/** 接收 probe（异步只读函数）和 label（失败原因字符串），返回首次满足条件的值。
 * 两个服务串行等待各最多六秒，另留四秒处理检查点。只轮询只读观察，网络与业务错误直接抛出。 */
async function waitFor(probe, label) {
  const deadline = Date.now() + 16000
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

/** 接收 api（请求函数）、path（项目接口）、project（项目标识）、repo（临时目录）和 key（服务步骤名），返回服务配置标识及状态查询路径。
 * 经运行配置二次确认取得命令，再从本机服务公开入口登记。工作流须通过授权能力自行匹配，缺少能力时演练失败。 */
async function registerService(api, path, project, repo, key) {
  const id = randomUUID()
  const definition = { name: '临时探活服务-' + key, kind: 'service', program: 'node', args: ['stage.mjs', key],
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
  const profiles = {}
  for (const name of ['prepare', 'index', 'assemble', 'consume', 'retry']) {
    const id = randomUUID()
    const definition = { name, kind: 'task', program: 'node', args: ['stage.mjs', name], dir: '.',
      env: ['WORKFLOW_SAMPLE'], files: ['stage.mjs'], timeout: 40, success: [0] }
    const { version } = await request(api, 'PUT', path + '/run-profiles', { id, definition })
    assert.ok(version)
    profiles[name] = { id, version }
  }
  const services = {}
  for (const key of ['server', 'gateway']) {
    services[key] = await registerService(api, path, item.project.id, repo, key)
  }
  const id = randomUUID()
  const flow = { name: '中断后复核', parallel: 2, failure: 'stop', steps: [
    { key: 'prepare', profile: profiles.prepare.id, outputs: ['artifact'] },
    { key: 'index', profile: profiles.index.id, outputs: ['build/index.out'] },
    { key: 'assemble', profile: profiles.assemble.id, needs: ['prepare', 'index'], outputs: ['merged'] },
    { key: 'server', profile: services.server.id, needs: ['assemble'], ready_seconds: 6, cleanup: true },
    { key: 'gateway', profile: services.gateway.id, needs: ['server'], ready_seconds: 6, cleanup: true },
    { key: 'consume', profile: profiles.consume.id, needs: ['gateway'], outputs: ['result'] },
  ] }
  const { version } = await request(api, 'PUT', path + '/workflows', { id, flow })
  assert.ok(version)
  return { path, services, profiles, profile: profiles.prepare, workflow: { id, version } }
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

/** 接收 api（请求函数）、repo（临时目录）和 setup（工作流定义），无返回值。
 * 产物名字不同仍可能写入同一文件。收到明确的拒绝后再恢复独立路径，确认预检没有执行任务或触碰哨兵。 */
async function checkOutputAliases(api, repo, { path, workflow }) {
  const launch = path + '/workflows/launch'
  const artifact = join(repo, 'artifact')
  const build = join(repo, 'build')
  const index = join(build, 'index.out')
  await mkdir(build)
  await writeFile(artifact, 'unchanged', { flag: 'wx' })
  await link(artifact, index)
  const alias = await api('POST', launch, workflow)
  assert.ok(alias.status === 409 && alias.text.includes('争用同一配置、端口或输出'), '并行写入同一文件未被阻止')
  await rm(index)
  await rename(build, join(repo, 'original-build'))
  await symlink('original-build', build, 'dir')
  const redirected = await api('POST', launch, workflow)
  assert.ok(redirected.status === 409 && redirected.text.includes('含链接'), '产物父目录链接未被阻止')
  await rm(build)
  await rename(join(repo, 'original-build'), build)
  assert.equal(await readFile(artifact, 'utf8'), 'unchanged')
  assert.ok(!existsSync(index) && !existsSync(join(repo, 'prepare.starts')) && !existsSync(join(repo, 'index.starts')))
  await rm(artifact)
}

/** 接收 api（请求函数）、repo（工作树目录）、current（已核实的 Git 登记目录）及 setup（项目接口与定义版本），无业务返回值。
 * 只交换本轮临时仓库的登记目录。分支和提交完全一致时，变更物理身份仍须注销旧批准。任何非预期回执均中止。 */
async function checkBinding(api, repo, current, { path, profile, workflow }) {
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
  const swap = await mkdtemp(join(dirname(repo), 'swap-'))
  const saved = join(swap, 'original-git')
  const copy = join(swap, 'replacement-git')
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

/** 接收 api（请求函数）、setup（运行定义）、sample（临时仓库），返回重启后可再次执行的只读核对函数。
 * 两个工作树使用同一提交及脚本，分别校验设备默认、树覆盖和临时空值。任何回显或旧授权可跨树使用均失败。 */
async function checkWorktreeInputs(api, setup, sample) {
  const { root, meta } = await createDeliveryWorktree(sample)
  await writeFile(join(root, 'stage.mjs'), stage, { flag: 'wx' })
  const { path, profile, workflow } = setup
  const variables = path + '/run-profiles/inputs'
  const task = path + '/run-profiles/launch'
  const flow = path + '/workflows/launch'
  const device = randomUUID()
  const tree = randomUUID()
  const initial = await request(api, 'POST', variables, { ...profile, root })
  const saved = await request(api, 'POST', variables, { ...profile, root, base: initial.base,
    device: { WORKFLOW_SAMPLE: device }, tree: { WORKFLOW_SAMPLE: tree } })
  assert.ok(saved.base && saved.base !== initial.base)
  /** 接收 responses（接口响应列表），无返回值。只报告脱敏失败，不把模拟密钥拼入断言消息。 */
  function masked(...responses) {
    const body = JSON.stringify(responses)
    assert.ok(!body.includes(device) && !body.includes(tree), '本机覆盖值出现在公开响应中')
  }
  /** 接收 client（当前宿主请求函数），返回两棵工作树的输入基线，来源错位或重新读取失败则抛错。 */
  async function inspect(client) {
    const main = await request(client, 'POST', variables, { ...profile, root: sample.repo })
    const linked = await request(client, 'POST', variables, { ...profile, root })
    masked(saved, main, linked)
    assert.ok(main.location.tree.head === sample.before && linked.location.tree.head === sample.before)
    assert.ok(main.variables[0].source === '设备' && !main.variables[0].tree)
    assert.ok(linked.variables[0].source === '工作树' && linked.variables[0].device)
    assert.ok(main.base !== linked.base && linked.base === saved.base)
    return { main: { root: sample.repo, base: main.base }, linked: { root, base: linked.base } }
  }
  const { main, linked } = await inspect(api)
  const single = await request(api, 'POST', task, { ...profile, ...main })
  const batch = await request(api, 'POST', flow, { ...workflow, inputs: { prepare: main } })
  const empty = await request(api, 'POST', task, { ...profile, ...linked, temporary: { WORKFLOW_SAMPLE: '' } })
  masked(single, batch, empty)
  const [source] = empty.preview.variables
  assert.ok(source.source === '本次输入' && source.empty && source.present)
  assert.deepEqual(source.overridden, ['系统', '设备', '工作树'])
  // 使用另一棵树自身有效的基线，排除请求仅因基线过期被拒绝。切回原树也不能再使用刚才的两张票据。
  for (const runtime of [linked, main]) {
    assert.equal((await api('POST', task, { ...profile, ...runtime, token: single.preview.token })).status, 409)
    assert.equal((await api('POST', flow, { ...workflow, inputs: { prepare: runtime }, token: batch.preview.token })).status, 409)
  }
  await checkBinding(api, root, meta, setup)
  return inspect
}

/** 接收 repo（样本目录），通知仍在运行的样本退出，无返回值。退出超时或无法核实进程状态时抛错。
 * 服务被接管后可独立存活，删除目录前须等它看见退出标记。启动前就失败时允许标记文件不存在。 */
async function releaseFixtures(repo) {
  await writeFile(join(repo, 'shutdown'), '')
  await writeFile(join(repo, 'release'), '')
  for (const name of ['leader', 'worker', 'server', 'gateway', 'waiting']) {
    try {
      const id = Number(await readFile(join(repo, name), 'utf8'))
      await waitFor(() => !present(id), '临时进程尚未退出')
    } catch (error) {
      if (error.code !== 'ENOENT') throw error
    }
  }
}

/** 接收 api（请求函数）、repo（临时目录）、setup（项目配置）、previous（旧实例进程号表）和 resumed（续办记录）。
 * 核实复用不取得停止权，再让被接管的进程自行退出。无返回值，所有者状态和实测存活情况不一致时失败。 */
async function releaseAdopted(api, repo, { services }, previous, resumed) {
  assert.equal(await readFile(join(repo, 'instances'), 'utf8'), 'server\ngateway\n')
  assert.ok(!existsSync(join(repo, 'stops')), '续办期间不可停止接管的实例')
  for (const [key, pid] of Object.entries(previous)) {
    assert.ok(present(pid) && resumed.steps[key].cleanup.includes('未取得停止权'))
    await writeFile(join(repo, 'exit-' + pid), '')
  }
  // 接管进程的父进程已消失，服务管理器无法收集退出码，会标记为失败。必须同时核对实例消失与退出码未知。
  for (const [key, pid] of Object.entries(previous)) {
    await waitFor(async () => {
      const { status } = await request(api, 'GET', services[key].servicePath)
      return status.state === 'failed' && status.exit_code == null && !status.main_pid && !present(pid)
    }, '服务所有者未释放旧实例')
  }
}

/** 接收 api（请求函数）、repo（临时目录）、flows（记录路径）、run（本轮标识）和 previous（旧实例进程号表）。
 * 只在后继收到终止信号后检查收尾边界，避免靠固定等待猜测调度时序。无返回值，超时、次序或回执错误均抛出。 */
async function verifyCleanup(api, repo, flows, run, previous) {
  const stops = join(repo, 'stops')
  await waitFor(() => existsSync(stops), '后继服务未收到停止信号')
  const current = {}
  for (const [key, old] of Object.entries(previous)) {
    current[key] = await readPid(repo, key)
    assert.ok(current[key] !== old && present(current[key]), '基础服务与后继服务应均在收尾期间存活')
  }
  const { runs } = await request(api, 'GET', flows)
  assert.ok(runs.some(row => row.id === run && row.active && row.finishing), '未观察到收尾状态')
  assert.equal((await api('POST', flows + '/' + encodeURIComponent(run) + '/cancel', {})).status, 409)
  assert.equal(await readFile(stops, 'utf8'), 'gateway\n')
  assert.ok(present(current.server), '后继尚未退出时基础服务已停止')
  await writeFile(join(repo, 'finish'), '')
  const done = await terminalRecord(api, flows, run)
  assert.equal(done.state, 'success')
  for (const [key, pid] of Object.entries(current)) {
    assert.ok(done.steps[key].cleanup.includes('已停止本次启动的实例') && !present(pid))
  }
  assert.equal(await readFile(stops, 'utf8'), 'gateway\nserver\n')
  assert.equal(await readFile(join(repo, 'instances'), 'utf8'), 'server\ngateway\nserver\ngateway\n')
}

/** 接收 api（请求函数）、repo（临时目录）与 setup（配置集合），无业务返回值。
 * 单路调度保证独立步骤在服务失败后才获名额。超时服务必须收回，后继不得启动，只有幂等项可按退避规则重试。 */
async function verifyTimeout(api, repo, { path, services, profiles }) {
  const flows = path + '/workflows'
  const id = randomUUID()
  const flow = { name: '服务超时后继续独立步骤', parallel: 1, failure: 'continue', steps: [
    { key: 'gateway', profile: services.gateway.id, ready_seconds: 2 },
    { key: 'consume', profile: profiles.consume.id, needs: ['gateway'] },
    { key: 'retry', profile: profiles.retry.id, idempotent: true, retries: 1 },
  ] }
  const { version } = await request(api, 'PUT', flows, { id, flow })
  const launch = flows + '/launch'
  const before = await readFile(join(repo, 'starts'), 'utf8')
  await writeFile(join(repo, 'no-listen'), '')
  const { preview } = await request(api, 'POST', launch, { id, version })
  const { run } = await request(api, 'POST', launch, { id, version, token: preview.token })
  const done = await terminalRecord(api, flows, run)
  const { gateway, consume, retry } = done.steps
  assert.ok(done.state === 'error' && gateway.state === 'error' && gateway.message.includes('超时'))
  assert.ok(gateway.cleanup.includes('已停止本次启动的实例') && !present(await readPid(repo, 'gateway')))
  assert.ok(consume.state === 'skipped' && consume.attempts === 0)
  assert.equal(await readFile(join(repo, 'starts'), 'utf8'), before)
  assert.ok(retry.state === 'success' && retry.attempts === 2)
  const times = (await readFile(join(repo, 'retry.starts'), 'utf8')).trim().split('\n').map(Number)
  assert.ok(times.length === 2 && times[1] - times[0] >= 1000, '退出码 75 未按约定退避')
  await rm(join(repo, 'no-listen'))
}

/** 接收 api（请求函数）、repo（临时目录）与 setup（已登记服务及工作流），无业务返回值。
 * 下游正在运行时改变网关登记版本再取消，旧回执不得停止变更后的服务，也不能妨碍其他自有资源收尾。 */
async function verifyStaleService(api, repo, { path, services, workflow }) {
  const flows = path + '/workflows'
  const launch = flows + '/launch'
  const gateway = services.gateway.servicePath
  const before = await readFile(join(repo, 'stops'), 'utf8')
  await writeFile(join(repo, 'hold'), '')
  const { preview } = await request(api, 'POST', launch, workflow)
  const { run } = await request(api, 'POST', launch, { ...workflow, token: preview.token })
  const task = await readPid(repo, 'waiting')
  const base = await readPid(repo, 'server')
  const changed = await readPid(repo, 'gateway')
  assert.ok(present(task) && present(base) && present(changed))
  const saved = await request(api, 'GET', gateway)
  const update = await request(api, 'PUT', gateway, {
    name: '已调整的临时网关', kind: saved.kind, project_id: saved.project_id, spec: saved.spec, updated_at: saved.updated_at,
  })
  assert.ok(update.updated_at && update.updated_at !== saved.updated_at)
  const cancel = await request(api, 'POST', flows + '/' + encodeURIComponent(run) + '/cancel', {})
  assert.equal(cancel.requested, true)
  const done = await terminalRecord(api, flows, run)
  assert.equal(done.state, 'cleanup_required')
  assert.ok(done.steps.gateway.cleanup.includes('未核实') && present(changed))
  assert.ok(done.steps.server.cleanup.includes('已停止本次启动的实例') && !present(base))
  assert.ok(done.steps.consume.state === 'cancelled' && !present(task))
  assert.equal(await readFile(join(repo, 'stops'), 'utf8'), before + 'server\n')
  // 未取得有效停止权的网关由样本自己退出，不通过历史进程号补发信号。
  await writeFile(join(repo, 'exit-' + changed), '')
  await waitFor(() => !present(changed), '版本变化后的临时服务未退出')
}

/** 接收 api（隔离宿主请求函数）、repo（临时目录字符串）和 setup（本轮项目配置），返回不含身份及凭证的断言结果。
 * 使用宿主真实的项目开关撤销调用方资格。只在服务回执已落盘后停用，避免把尚未启动误判为丢失停止权。
 * 请求失败、超时、额外启动或误停均抛错，外层通过文件通知样本自行退出。 */
async function verifyServiceAccess(api, repo, { path, services, profiles }) {
  const flows = path + '/workflows'
  const launch = flows + '/launch'
  const id = randomUUID()
  const flow = { name: '撤销服务调用权限', parallel: 1, failure: 'stop', steps: [
    { key: 'gateway', profile: services.gateway.id, ready_seconds: 8, cleanup: true },
    { key: 'retry', profile: profiles.retry.id, needs: ['gateway'] },
  ] }
  const { version } = await request(api, 'PUT', flows, { id, flow })
  const input = { id, version }
  // 独立短任务没有服务绑定，停用前后输入保持不变，确保旧批准的失效与服务状态变化无关。
  const standalone = { id: randomUUID() }
  const task = { name: '待确认任务', parallel: 1, failure: 'stop', steps: [{ key: 'retry', profile: profiles.retry.id }] }
  const saved = await request(api, 'PUT', flows, { ...standalone, flow: task })
  standalone.version = saved.version
  const pending = await request(api, 'POST', launch, standalone)
  const profileLaunch = path + '/run-profiles/launch'
  const pendingProfile = await request(api, 'POST', profileLaunch, profiles.retry)
  assert.ok(pending.preview.token && pendingProfile.preview.token)
  await writeFile(join(repo, 'no-listen'), '')
  const { preview } = await request(api, 'POST', launch, input)
  assert.equal(preview.services.gateway.existing, false)
  const confirmed = { ...input, token: preview.token }
  const { run } = await request(api, 'POST', launch, confirmed)
  const pid = await readPid(repo, 'gateway')
  // 等待检查点可见，只读轮询不会重新派发启动请求。
  await waitFor(async () => {
    const { runs } = await request(api, 'GET', flows)
    const step = runs.find(row => row.id === run)?.steps.gateway
    return step?.state === 'running' && step.attempts === 1
  }, '未观察到服务启动回执')
  await request(api, 'PUT', '/api/features/projects', { enabled: false })
  assert.equal((await request(api, 'GET', '/api/features')).find(item => item.id === 'projects')?.enabled, false)
  const denied = await api('POST', launch, standalone)
  assert.ok([403, 404, 409, 423].includes(denied.status), '停用后仍能预检')
  // 停用时不能读私有检查点。跨过两轮一秒探测间隔，再经公开入口检查停用期间的结果。
  await sleep(2200)
  await request(api, 'PUT', '/api/features/projects', { enabled: true })
  assert.equal((await request(api, 'GET', '/api/features')).find(item => item.id === 'projects')?.enabled, true)
  const done = await terminalRecord(api, flows, run)
  const { gateway, retry } = done.steps
  assert.equal(done.state, 'cleanup_required')
  assert.ok(['error', 'cancelled'].includes(gateway.state) && gateway.cleanup.includes('未核实'))
  assert.ok(retry.state === 'skipped' && retry.attempts === 0 && !existsSync(join(repo, 'retry.starts')))
  assert.equal((await api('POST', flows + '/' + run + '/cancel', {})).status, 409)
  assert.equal((await api('POST', launch, confirmed)).status, 409)
  const restored = await request(api, 'POST', launch, standalone)
  assert.ok(restored.preview.token)
  if (!baseline) {
    // 新版通过生命周期回调立即取消等待。只靠下一次探测被拒绝，无法覆盖两次探测之间停用又恢复的情形。
    assert.equal(gateway.state, 'cancelled')
    assert.equal((await api('POST', launch, { ...standalone, token: pending.preview.token })).status, 409)
    assert.ok((await request(api, 'POST', profileLaunch, profiles.retry)).preview.token)
    assert.equal((await api('POST', profileLaunch, { ...profiles.retry, token: pendingProfile.preview.token })).status, 409)
    assert.ok(!existsSync(join(repo, 'retry.starts')))
    assert.equal((await request(api, 'GET', flows)).runs.length, 1)
  }
  assert.ok(present(pid) && !existsSync(join(repo, 'stops')))
  assert.equal(await readFile(join(repo, 'instances'), 'utf8'), 'gateway\n')
  await writeFile(join(repo, 'exit-' + pid), '')
  await waitFor(() => !present(pid), '临时服务未自行退出')
  return { projectDisabled: true, denied: denied.status, service: gateway.state, cleanupRequired: true,
    successorSkipped: true, noDuplicate: true, noForcedStop: true, pendingApprovalChecked: !baseline }
}

/** 接收 binary（宿主路径）、dir（临时目录）和 children（本轮子进程数组），返回脱敏的验证结果。
 * 只在首步产物和下游进程回执都已落盘后中断自己创建的宿主。失败时通过文件放行任务，再由外层清理工作台。 */
async function exercise(binary, dir, children) {
  const sample = await createDeliveryRepository(dir)
  const { repo, env } = sample
  const data = join(dir, 'data')
  const options = { ...env, GIT_ALLOW_PROTOCOL: '', NODE_OPTIONS: undefined, NODE_PATH: undefined,
    WORKFLOW_SAMPLE: 'isolated', PATH: dirname(process.execPath) + delimiter + process.env.PATH }
  const first = await startDashbord(binary, data, children, options)
  const host = children.at(-1)
  const setup = await prepare(first.api, repo)
  if (serviceAccess) {
    try {
      return await verifyServiceAccess(first.api, repo, setup)
    } finally {
      await releaseFixtures(repo)
    }
  }
  await checkOutputAliases(first.api, repo, setup)
  await checkBinding(first.api, repo, join(repo, '.git'), setup)
  const inspect = await checkWorktreeInputs(first.api, setup, sample)
  const { path, profile, workflow } = setup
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
  for (const key of Object.keys(setup.services)) assert.equal(approved.services[key].existing, false)
  try {
    const { run } = await request(first.api, 'POST', launch, { ...workflow, token: approved.token })
    assert.ok(run)
    const leader = await readPid(repo, 'leader')
    const worker = await readPid(repo, 'worker')
    const previous = {}
    for (const key of Object.keys(setup.services)) previous[key] = await readPid(repo, key)
    await waitFor(async () => {
      const [row] = await history(first.api)
      return row?.id === run && row.active && ['prepare', 'index', 'assemble'].every(key => row.steps[key].state === 'success') &&
        row.steps.consume.state === 'running' && row.steps.consume.run
    }, '未观察到在途任务检查点')
    assert.ok(present(leader) && present(worker) && present(-leader))
    assert.equal(await readFile(join(repo, 'merged'), 'utf8'), 'verified/1')

    // 正常关闭会主动取消工作流。此处仅对当前脚本启动且仍持有句柄的临时宿主模拟非正常退出。
    const exited = once(host, 'exit')
    assert.equal(host.kill('SIGKILL'), true)
    const [, signal] = await exited
    assert.equal(signal, 'SIGKILL')
    await writeFile(join(repo, 'detach'), '')
    await waitFor(() => !present(leader) && present(worker) && present(-leader), '未复现首进程已退出而同组成员仍在')
    const { api } = await startDashbord(binary, data, children, options, Number(new URL(first.base).port))
    await inspect(api)
    const [prior] = await history(api)
    assert.ok(prior.id === run && !prior.active && prior.state === 'interrupted' && prior.steps.consume.state === 'unknown')
    assert.ok(Object.values(prior.steps).every(row => !row.run && !row.pid && !row.input && !row.output && !row.lease), '历史泄露进程、凭证或摘要')
    for (const [key, pid] of Object.entries(previous)) {
      assert.ok(present(pid) && prior.steps[key].cleanup, '中断后必须保留原服务与核对提示')
    }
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
    for (const key of Object.keys(previous)) assert.equal(before.services[key].existing, true)
    assert.deepEqual(before.reuse, { prepare: true, index: true, assemble: true })
    await writeFile(join(repo, 'artifact'), 'replaced')
    const stale = { ...resume, token: before.token }
    assert.equal((await api('POST', launch, stale)).status, 409)
    await writeFile(join(repo, 'artifact'), 'verified')
    assert.equal((await api('POST', launch, stale)).status, 409)
    // 只移走索引文件，保留汇合产物。即使它的摘要仍匹配，前驱重跑也必须迫使汇合步骤重新计算。
    await rename(join(repo, 'build', 'index.out'), join(repo, 'index.before'))
    const fresh = await preview(api, launch, resume)
    assert.deepEqual(fresh.reuse, { prepare: true })
    const confirmed = { ...resume, token: fresh.token }
    const next = await request(api, 'POST', launch, confirmed)
    assert.ok(next.run && next.run !== run)
    const finished = await terminalRecord(api, flows, next.run)
    assert.ok(finished.state === 'success' && finished.steps.prepare.state === 'reused' &&
      finished.steps.prepare.attempts === 0 && finished.steps.consume.attempts === 1)
    for (const key of ['index', 'assemble']) {
      assert.ok(finished.steps[key].state === 'success' && finished.steps[key].attempts === 1)
    }
    assert.equal((await api('POST', launch, confirmed)).status, 409)
    const records = await history(api)
    assert.ok(records.length === 2 && records.some(row => row.id === run && row.state === 'interrupted'))
    assert.equal(await readFile(join(repo, 'prepare.starts'), 'utf8'), '1')
    assert.equal(await readFile(join(repo, 'index.starts'), 'utf8'), '11')
    assert.equal(await readFile(join(repo, 'starts'), 'utf8'), 'assemble\nconsume\nassemble\nconsume\n')
    assert.equal(await readFile(join(repo, 'result'), 'utf8'), 'verified/11')
    await releaseAdopted(api, repo, setup, previous, finished)
    const clean = await preview(api, launch, workflow)
    for (const key of Object.keys(previous)) assert.equal(clean.services[key].existing, false)
    const owned = await request(api, 'POST', launch, { ...workflow, token: clean.token })
    await verifyCleanup(api, repo, flows, owned.run, previous)
    await verifyTimeout(api, repo, setup)
    await verifyStaleService(api, repo, setup)
    return { bindingRechecked: true, interrupted: true, groupBlocked: true, approvalsExpired: true, artifactRechecked: true,
      resumedOnce: true, existingServiceKept: true, ownedServiceStopped: true, parallelBranches: true,
      joinRecomputed: true, reverseCleanup: true, cancelDuringCleanupRejected: true, linkedTreeRechecked: true,
      inputLayersIsolated: true, inputsMaskedAfterRestart: true, unreadyServiceStopped: true,
      failedChainSkipped: true, independentRetryDelayed: true, staleServiceKept: true, otherServiceStopped: true,
      hardlinkRejected: true, linkedDirectoryRejected: true }
  } finally {
    await releaseFixtures(repo)
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
// 旧版对照只验证停用中的实际收尾。严格模式还要求未消费的批准不能跨停用周期使用。
const serviceAccess = process.argv[3] === '--service-access'
const baseline = process.argv[4] === '--baseline'
assert.ok(process.argv.length <= 3 || serviceAccess && (process.argv.length === 4 || baseline && process.argv.length === 5), '不支持的工作流演练参数')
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
