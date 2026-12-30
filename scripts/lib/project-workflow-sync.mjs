/** Q35–Q38、Q72–Q73 工作流同步联验。便携定义及版本走 projects；每台设备使用独立目录与模拟输入。
 * 只调用工作台公开接口。临时程序、输入、批准和回执属于本机运行态，报告不输出路径、标识或原值。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { existsSync } from 'node:fs'
import { mkdtemp, readFile, realpath, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { isDeepStrictEqual } from 'node:util'
import { request } from './project-sampling.mjs'
import { restore } from './project-recovery.mjs'

const sync = '/api/sync/'
const task = { name: '校验设备输入', kind: 'task', program: 'node', args: ['verify.mjs'], dir: '.',
  env: ['SYNC_SAMPLE_INPUT'], refs: { SYNC_SAMPLE_INPUT: 'SYNC_SAMPLE_SOURCE' },
  files: ['verify.mjs'], timeout: 10, success: [0] }

/** 接收 api（临时请求函数）及 enabled（凭据开关布尔值），无返回值。
 * 只允许本轮项目专用手动同步设置。设置未生效时抛错，避免关闭开关掩盖设备变量误传问题。 */
async function setCredentials(api, enabled) {
  const settings = await request(api, 'GET', sync + 'settings')
  assert.ok(!settings.enabled && settings.prefix === 'project-test' && settings.modules.projects)
  await request(api, 'PUT', sync + 'settings', { ...settings, sync_credentials: enabled })
  assert.equal((await request(api, 'GET', sync + 'settings')).sync_credentials, enabled)
}

/** 接收 api（设备请求函数）、url（定义路径）、id（稳定标识）、body（定义内容或空值）和 parents（父版本数组）。
 * 返回带版本的引用，移除也必须生成可回读的不可变版本。请求失败或回执缺失即抛错。 */
async function save(api, url, id, body, parents = []) {
  const value = body === null ? { remove: true } : url.endsWith('/workflows') ? { flow: body } : { definition: body }
  const { version } = await request(api, 'PUT', url, { id, parents: [...parents].sort(), ...value })
  assert.ok(version, '保存未返回版本')
  return { id, version }
}

/** 接收 api（甲端请求函数），返回本轮项目、运行配置和工作流引用。缺少任何初始定义均抛错。
 * 服务只传递就绪和清理策略，不在任何工作台登记或启动。短任务只读本轮写入的模拟输入。 */
async function seed(api) {
  const hub = '/api/projects-hub/'
  const project = await request(api, 'POST', hub + 'empty', { name: '离线工作流', operation_id: randomUUID() })
  const path = hub + encodeURIComponent(project.id)
  const profiles = path + '/run-profiles'
  const flows = path + '/workflows'
  const profile = await save(api, profiles, randomUUID(), task)
  const service = await save(api, profiles, randomUUID(), {
    name: '未登记服务', kind: 'service', program: 'node', args: ['verify.mjs'], dir: '.', port: 36129,
  })
  const definition = { name: '核对本机值', parallel: 1, failure: 'stop',
    steps: [{ key: 'check', profile: profile.id, outputs: ['result'] }] }
  const workflow = await save(api, flows, randomUUID(), definition)
  const managed = await save(api, flows, randomUUID(), { name: '服务策略', parallel: 1, failure: 'stop',
    steps: [{ key: 'local', profile: service.id, ready_seconds: 8, cleanup: true }] })
  return { path, profiles, flows, profile, workflow, managed, definition }
}

/** 接收 api（请求函数）、sample（路径和定义标识）及 runs（期望本机工作流回执数）。
 * 返回不含进程与本机字段的完整版本列表，检查服务策略和历史范围。数据缺失、自动执行或跨端回执均抛错。 */
async function catalog(api, sample, runs) {
  const scripts = await request(api, 'GET', sample.path + '/scripts?view=editor')
  const data = await request(api, 'GET', sample.flows)
  assert.ok(scripts.profiles.length === 2 && data.items.length === 2, '运行配置或工作流数量不符')
  assert.ok(data.runs.length === runs && scripts.runs.length === runs && data.runs.every(row => row.state === 'success'),
    '运行历史不属于本机或出现自动运行')
  const service = data.items.find(item => item.id === sample.managed.id)
  const step = service.versions[0].flow.steps[0]
  assert.ok(service.heads[0] === sample.managed.version && step.ready_seconds === 8 && step.cleanup)
  return { profiles: scripts.profiles, flows: data.items }
}

/** 接收 api（请求函数）、root（本轮临时目录）、sample（项目与配置引用）和 layer（设备或树级输入层名）。
 * 返回本机目录。绑定前后核实未带入另一端的路径和输入。审批跨端复用或模拟值出现在响应中均失败。 */
async function bind(api, root, sample, layer) {
  const detail = await request(api, 'GET', sample.path + '/detail')
  assert.ok(!detail.local_dir && detail.updated_at, '本机目录已被远端带入')
  const dir = await realpath(await mkdtemp(join(root, 'binding-')))
  const expected = randomUUID()
  await writeFile(join(dir, 'expected'), expected, { mode: 0o600, flag: 'wx' })
  await writeFile(join(dir, 'verify.mjs'), `
/** 临时任务无参数，记录实际尝试次数，仅输入与本机样本完全一致时写入成功标记。读写失败或值不符时非零退出。 */
import { appendFileSync, readFileSync, writeFileSync } from 'node:fs'
appendFileSync('starts', '1')
if (readFileSync('expected', 'utf8') !== process.env.SYNC_SAMPLE_INPUT) process.exit(2)
writeFileSync('result', 'ok')
`, { flag: 'wx' })
  await request(api, 'POST', sample.path + '/bind-local', { local_dir: dir, expected_updated_at: detail.updated_at })
  const url = sample.profiles + '/inputs'
  const before = await request(api, 'POST', url, sample.profile)
  assert.ok(before.base && !before.variables[0].present && !before.variables[0].device && !before.variables[0].tree,
    '新设备已有变量覆盖')
  assert.equal((await api('POST', sample.flows + '/launch', sample.workflow)).status, 409, '缺少输入时发放了工作流批准')
  const saved = await request(api, 'POST', url, { ...sample.profile, root: dir, base: before.base,
    [layer]: { SYNC_SAMPLE_INPUT: expected } })
  assert.ok(saved.variables[0][layer] && !JSON.stringify(saved).includes(expected), '本机变量保存或遮蔽失败')
  assert.equal((await api('POST', sample.flows + '/launch', sample.managed)).status, 409, '服务未登记却允许执行')
  assert.ok(!existsSync(join(dir, 'starts')))
  return dir
}

/** 接收 api（设备请求函数）和 sample（目标定义版本），返回短任务及工作流的本次批准。
 * 两者需独立在当前主机预检，任何一步缺少票据均抛错。 */
async function approve(api, sample) {
  const profile = await request(api, 'POST', sample.profiles + '/launch', sample.profile)
  const flow = await request(api, 'POST', sample.flows + '/launch', sample.workflow)
  assert.ok(profile.preview.token && flow.preview.token)
  return { profile: { ...sample.profile, token: profile.preview.token }, workflow: { ...sample.workflow, token: flow.preview.token } }
}

/** 接收 api（请求函数）、sample（项目引用）和 approval（其他设备或旧版本的批准），无返回值。
 * 逐类检查旧凭证均返回冲突；出现意外运行时不重发命令。 */
async function reject(api, sample, approval) {
  assert.equal((await api('POST', sample.profiles + '/launch', approval.profile)).status, 409)
  assert.equal((await api('POST', sample.flows + '/launch', approval.workflow)).status, 409)
}

/** 接收 api（请求函数）、sample（现行版本）、dir（本机目录）和 count（预期累计次数），无返回值。
 * 单次确认后限时只读查询本次记录。不以历史成功代替实际执行，也不在超时时重发。 */
async function execute(api, sample, dir, count) {
  const { workflow } = await approve(api, sample)
  const { run } = await request(api, 'POST', sample.flows + '/launch', workflow)
  const deadline = Date.now() + 12000
  while (Date.now() < deadline) {
    const { runs } = await request(api, 'GET', sample.flows)
    const record = runs.find(item => item.id === run)
    if (record && !record.active) {
      assert.ok(record.state === 'success' && record.steps.check.attempts === 1, '设备输入未按本机值执行')
      assert.equal(await readFile(join(dir, 'starts'), 'utf8'), '1'.repeat(count))
      assert.equal(await readFile(join(dir, 'result'), 'utf8'), 'ok')
      return
    }
    await sleep(60)
  }
  throw new Error('本机工作流未按时完成')
}

/** 接收 api（请求函数）、sample（公共起点）、edits 和 removals（两端离线版本），无返回值。
 * 新增与移除都是独立版本。缺少一侧记录、未合并就能启动、只提交单个父版本均判为失败。 */
async function verifyBranches(api, sample, edits, removals) {
  const data = await catalog(api, sample, 1)
  for (const [kind, groups, url, field] of [
    ['profile', data.profiles, sample.profiles, 'definition'], ['workflow', data.flows, sample.flows, 'flow'],
  ]) {
    const edit = edits[kind]
    const removed = removals[kind]
    const group = groups.find(item => item.id === edit.id)
    assert.ok(isDeepStrictEqual(group.heads, [edit.version, removed.version].sort()), '离线删改分支未完整保留')
    assert.ok(group.versions.some(item => item.id === edit.version && item[field]) &&
      group.versions.some(item => item.id === removed.version && item[field] === null))
    assert.equal((await api('POST', url + '/launch', edit)).status, 409, '分支尚未决议却允许执行')
    assert.equal((await api('PUT', url, { id: edit.id, parents: [edit.version], remove: true })).status, 409,
      '不完整的父版本集合覆盖了另一分支')
  }
}

/** 接收 a、b（甲乙请求函数）、sample（公共起点）和 run（同步计数函数），返回两端最终一致的定义引用。
 * 工作流保存前校验配置，因此先离线编辑工作流再移除其引用；合并则先解决配置，再提交工作流的两个父版本。 */
async function reconcile(a, b, sample, run) {
  const { profiles, flows, profile, workflow, definition } = sample
  const edits = {
    workflow: await save(a, flows, workflow.id, { ...definition, name: '甲端修改' }, [workflow.version]),
    profile: await save(a, profiles, profile.id, { ...task, timeout: 15 }, [profile.version]),
  }
  const removals = {
    workflow: await save(b, flows, workflow.id, null, [workflow.version]),
    profile: await save(b, profiles, profile.id, null, [profile.version]),
  }
  await run(b, 'remove-b')
  await run(a, 'edit-a')
  await run(b, 'branches-b')
  for (const api of [a, b]) await verifyBranches(api, sample, edits, removals)
  const merged = await save(b, profiles, profile.id, { ...task, timeout: 12 },
    [edits.profile.version, removals.profile.version])
  await run(b, 'resolve-profile-b')
  await run(a, 'receive-profile-a')
  const resolved = await save(a, flows, workflow.id, { ...definition, failure: 'continue' },
    [edits.workflow.version, removals.workflow.version])
  await run(a, 'resolve-flow-a')
  await run(b, 'receive-flow-b')

  // 同一基线上的相同修改应得到同一标识。即使两端都登记了出站，也不能产生并列头或重复历史。
  const same = { ...task, name: '一致结论' }
  const first = await save(a, profiles, profile.id, same, [merged.version])
  const second = await save(b, profiles, profile.id, same, [merged.version])
  assert.ok(first.version === second.version, '相同内容生成了不同版本')
  await verifyExchange(run, a, 'same-a', 0, 1)
  await verifyExchange(run, b, 'same-b', 1, 0)
  return { ...sample, profile: first, workflow: resolved }
}

/** 接收 api（请求函数）、sample（合并后定义）和 runs（该设备本机运行次数），返回经逐项核对的版本集合。
 * 运行配置包含初版、一次远端改版、两条并发分支、合并版和相同修改，工作流包含初版、两条分支和合并版。 */
async function finalCatalog(api, sample, runs) {
  const data = await catalog(api, sample, runs)
  for (const [items, ref, count] of [[data.profiles, sample.profile, 6], [data.flows, sample.workflow, 4]]) {
    const group = items.find(item => item.id === ref.id)
    assert.ok(group.versions.length === count && new Set(group.versions.map(item => item.id)).size === count &&
      group.heads.length === 1 && group.heads[0] === ref.version, '历史版本缺失、重复或合并结果错误')
  }
  return data
}

/** 接收 run（同步函数）、api（设备请求函数）、stage（阶段名）及 pulled、pushed（预期收发条数）。
 * 无返回值。即使收发数符合预期，也检查真实对象写入，防止漏报空轮流量或发布未落地。 */
async function verifyExchange(run, api, stage, pulled, pushed) {
  const row = await run(api, stage)
  assert.equal(row.pulled, pulled, stage + ' 接收数量不符')
  assert.equal(row.pushed, pushed, stage + ' 发布数量不符')
  if (pushed) assert.ok(row.puts > 0 && row.bytes > 0, stage + ' 发布未写入对象')
  else assert.ok(row.puts === 0 && row.bytes === 0, stage + ' 接收后发生额外写入')
}

/** 接收 api（刚恢复的设备）、run（同步函数）、name（阶段名）与 count（已核验的便携记录数），无返回值。
 * 远端整模块恢复会重置实体基线并推进日志游标。下一轮按已确认内容重新发布，记录数不符或空轮有写入即失败。 */
async function publishRestored(api, run, name, count) {
  await verifyExchange(run, api, 'after-restore-' + name, 0, count)
  await verifyExchange(run, api, 'idle-' + name, 0, 0)
}

/** 接收 a（备份来源请求函数）、root（临时目录）、origin 和 resolved（初版与最终定义）、initial 和 final（预期目录）、
 * cold（新设备工厂）、run（同步函数）及 stats（对象计数）。返回恢复数量、接收端和本机目录。任何目录串用或意外执行均失败。
 * 丙在已有路径与输入上合入整机备份，丁关闭凭据接收并从空库恢复。两端均不应取得甲的授权和执行历史。 */
async function recover(a, root, origin, resolved, initial, final, { cold, run, stats }) {
  const backup = await request(a, 'POST', sync + 'backups', { force: true })
  assert.ok(backup.ok && backup.key && !backup.skipped)
  const c = await cold()
  await setCredentials(c, true)
  const { snapshots } = await request(c, 'GET', sync + 'snapshots?module=projects')
  assert.ok(snapshots.length === 1 && snapshots[0].key, '初次同步快照不唯一')
  const snapshot = await restore(c, { key: snapshots[0].key, module: 'projects' }, 'snapshot', 5, stats, 'add')
  assert.ok(isDeepStrictEqual(await catalog(c, origin, 0), initial), '快照未还原初始定义')
  const third = await bind(c, root, origin, 'tree')
  await execute(c, origin, third, 1)
  const stale = await approve(c, origin)
  const device = await restore(c, { key: backup.key, modules: ['projects'] }, 'device', 13, stats, 'add')
  assert.ok(isDeepStrictEqual(await finalCatalog(c, resolved, 1), final), '整机备份遗漏配置或工作流历史')
  await reject(c, resolved, stale)
  const detail = await request(c, 'GET', resolved.path + '/detail')
  assert.ok(detail.local_dir === third, '恢复覆盖了接收端的本机路径')
  await execute(c, resolved, third, 2)
  await publishRestored(c, run, 'c', device)

  const d = await cold()
  const settings = await request(d, 'GET', sync + 'settings')
  assert.equal(settings.sync_credentials, false)
  const clean = await restore(d, { key: backup.key, modules: ['projects'] }, 'device', 13, stats, 'add')
  assert.ok(isDeepStrictEqual(await finalCatalog(d, resolved, 0), final), '关闭凭据时便携历史不完整')
  const fourth = await bind(d, root, resolved, 'device')
  await reject(d, resolved, await approve(a, resolved))
  await execute(d, resolved, fourth, 1)
  // 恢复和首次执行使用关闭状态。发布前对齐四端的导出策略，单独测量随后切换凭据开关的影响。
  await setCredentials(d, true)
  await publishRestored(d, run, 'd', clean)
  return { restored: { snapshot, device, clean }, c, d, third, fourth }
}

/** 接收 a、b（独立设备请求函数）、root（隔离目录）和 helpers（含手动同步、冷启动及对象计数函数）。
 * 返回脱敏的收敛与恢复记录。仅在明确批准后执行本轮任务，失败不自动重试任何写请求。 */
export async function exerciseWorkflowSync(a, b, root, helpers) {
  const { run } = helpers
  for (const api of [a, b]) await setCredentials(api, true)
  const sample = await seed(a)
  const left = await bind(a, root, sample, 'device')
  await execute(a, sample, left, 1)
  const initial = await catalog(a, sample, 1)
  assert.equal((await run(a, 'definitions-a')).pushed, 5)
  assert.equal((await run(b, 'definitions-b')).pulled, 5)
  assert.ok(isDeepStrictEqual(await catalog(b, sample, 0), initial), '初次接收定义不一致')
  const right = await bind(b, root, sample, 'tree')
  await reject(b, sample, await approve(a, sample))
  await execute(b, sample, right, 1)

  // 乙端审批期间仅在甲端修改引用配置。工作流自身版本没有变化，旧票据仍须因执行范围变化而失效。
  const stale = await approve(b, sample)
  const changed = await save(a, sample.profiles, sample.profile.id, { ...task, timeout: 11 }, [sample.profile.version])
  assert.equal((await run(a, 'new-profile-a')).pushed, 1)
  assert.equal((await run(b, 'new-profile-b')).pulled, 1)
  await reject(b, sample, stale)
  const resolved = await reconcile(a, b, { ...sample, profile: changed }, run)
  await execute(a, resolved, left, 2)
  await execute(b, resolved, right, 2)
  const final = await finalCatalog(a, resolved, 2)
  assert.ok(isDeepStrictEqual(await finalCatalog(b, resolved, 2), final), '双端定义历史不同')
  await verifyExchange(run, a, 'idle-a', 0, 0)
  await verifyExchange(run, b, 'idle-b', 0, 0)
  const { c, d, third, fourth, restored } = await recover(a, root, sample, resolved, initial, final, helpers)
  // 丁恢复时已跳过丙的日志。甲乙分别收到两次完整发布，丙只收到丁的一次。任何设备都不能再回传。
  const both = restored.device + restored.clean
  const devices = [
    [a, 'a', left, 2, both], [b, 'b', right, 2, both], [c, 'c', third, 2, restored.clean], [d, 'd', fourth, 1, 0],
  ]
  for (const [api, name, dir, count, expected] of devices) {
    await verifyExchange(run, api, 'receive-restored-' + name, expected, 0)
    assert.ok(isDeepStrictEqual(await finalCatalog(api, resolved, count), final), '恢复后的对账改变了定义或运行历史')
    assert.equal(await readFile(join(dir, 'starts'), 'utf8'), '1'.repeat(count))
  }
  // 只有项目主体携带 has_secrets 标志。丁切换到公开投影后，甲按自己的权限补发一次完整投影。
  // 乙丙同时接收两种投影，丁只接收甲的补发。其余十二条不可变历史均不应重新发布。
  await setCredentials(d, false)
  await verifyExchange(run, d, 'public-d', 0, 1)
  await verifyExchange(run, a, 'credentials-a', 1, 1)
  await verifyExchange(run, b, 'credentials-b', 2, 0)
  await verifyExchange(run, c, 'credentials-c', 2, 0)
  await verifyExchange(run, d, 'credentials-d', 1, 0)
  for (const [api, name, dir, count] of devices) {
    await verifyExchange(run, api, 'final-idle-' + name, 0, 0)
    assert.ok(isDeepStrictEqual(await finalCatalog(api, resolved, count), final), '凭据切换改变了定义或运行历史')
    assert.equal(await readFile(join(dir, 'starts'), 'utf8'), '1'.repeat(count))
  }
  return { restored, devices: 4, bothCredentialModes: true, privateInputs: true, approvalInvalidated: true,
    branchesMerged: true, identicalEditsDeduplicated: true, idleBytes: 0 }
}

/** 接收 a、b（临时工作台请求函数）、root（临时目录）和 run（手动同步函数），返回浏览器演练用的项目身份、改版与回读函数。
 * 只启动一次已批准的合成短任务作为控制台历史。运行失败、意外启动或远端改版没有传到甲端即抛错。 */
export async function prepareRunWindows(a, b, root, run) {
  // 先绑定目录，避免首次目录探测补全的构建配置与后续独立改版混入同一轮。
  const sample = await seed(a)
  const dir = await bind(a, root, sample, 'device')
  await verifyExchange(run, a, 'seed-a', 0, 5)
  await verifyExchange(run, b, 'seed-b', 5, 0)
  const { preview } = await request(a, 'POST', sample.profiles + '/launch', sample.profile)
  assert.ok(preview.token)
  const result = await request(a, 'POST', sample.profiles + '/launch', { ...sample.profile, token: preview.token })
  const deadline = Date.now() + 12000
  /** 无参数，返回本机运行是否已完成。绑定的唯一任务消失、被替换或意外增多时立即抛错。 */
  async function complete() {
    const { runs } = await request(a, 'GET', sample.path + '/console')
    assert.ok(runs.length === 1 && runs[0].id === result.run.id, '出现额外启动或原任务丢失')
    return runs[0].status === 'success'
  }
  while (Date.now() < deadline && !await complete()) await sleep(80)
  assert.ok(await complete(), '未取得成功的本机历史')
  let index = 0
  /** 接收 related（是否修改工作流引用的任务），返回新名称，供页面核对真实事件到达。每轮只编辑一条，提交失败不重发。 */
  async function revise(related) {
    const suffix = String(++index)
    const name = (related ? '核对修改' : '无关修改') + suffix
    const prev = related ? sample.profile : sample.other
    const next = await save(b, sample.profiles, prev?.id ?? randomUUID(), { ...task, name }, prev ? [prev.version] : [])
    if (related) sample.profile = next
    else sample.other = next
    await verifyExchange(run, b, 'revise-b-' + suffix, 0, 1)
    await verifyExchange(run, a, 'receive-a-' + suffix, 1, 0)
    return name
  }
  /** 无参数，核对任务启动标记、历史和空轮写入，无返回值。仅按运行条数可能漏掉流程被误启动后快速失败。 */
  async function verify() {
    assert.ok(await complete())
    assert.equal(await readFile(join(dir, 'starts'), 'utf8'), '1')
    assert.equal((await request(a, 'GET', sample.flows)).runs.length, 0)
    await verifyExchange(run, a, 'idle-a', 0, 0)
    await verifyExchange(run, b, 'idle-b', 0, 0)
  }
  return { id: sample.path.split('/').at(-1), revise, verify }
}
