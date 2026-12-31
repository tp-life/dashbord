#!/usr/bin/env node
/** Q36 在独立工作台复现命令已启动但进程号尚未写入的中断。仅对本轮空库短暂持有 SQLite 写锁，不读取或修改任何业务表。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { lstat, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { delimiter, dirname, join, resolve } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as sleep } from 'node:timers/promises'
import { startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

// 标记只由真正启动的任务写入。外层异常退出时，独立计时保证样本不会变成常驻进程。
const task = `/** 临时任务不依赖宿主输出管道。入口无参数，正常返回表示收到释放标记，文件错误或超时则非零退出。 */
import { appendFileSync, existsSync, renameSync, writeFileSync } from 'node:fs'
import { setTimeout as sleep } from 'node:timers/promises'
appendFileSync('starts', '1')
writeFileSync('worker.tmp', String(process.pid))
renameSync('worker.tmp', 'worker')
const end = Date.now() + 45000
while (!existsSync('release') && Date.now() < end) await sleep(40)
if (!existsSync('release')) process.exitCode = 1
`

/** 接收 pid（正整数进程号或负数进程组），返回是否仍可观察到进程。仅用信号零探查，权限错误中止演练。 */
function alive(pid) {
  assert.ok(Number.isSafeInteger(pid) && Math.abs(pid) > 1)
  try {
    process.kill(pid, 0)
    return true
  } catch (error) {
    if (error.code !== 'ESRCH') throw error
    return false
  }
}

/** 接收 test（同步或异步只读条件）、message（失败说明）。返回等待完成信号，三秒后失败，绝不重试启动或取消。 */
async function waitFor(test, message) {
  const end = Date.now() + 3000
  while (Date.now() < end) {
    if (await test()) return
    await sleep(5)
  }
  throw new Error(message)
}

/** 接收 api（临时工作台请求函数）、repo（本轮仓库路径），返回项目工作流接口和版本。配置或批准失败立即中止。 */
async function prepare(api, repo) {
  const root = await emptyWorkspace(api)
  const [item] = await request(api, 'POST', root + 'import', { dirs: [repo] })
  assert.ok(!item.existed && item.project?.id && item.project.local_dir === repo)
  const path = root + item.project.id
  await writeFile(join(repo, 'worker.mjs'), task, { flag: 'wx' })
  // 启动前会再次读取声明文件。增加一次真实文件核对，给观察者留出取得写锁的时间，无需修改生产调度逻辑。
  await writeFile(join(repo, 'input'), Buffer.alloc(48 * 1024 * 1024), { flag: 'wx' })
  const profile = randomUUID()
  const definition = { name: '中断样本', kind: 'task', program: 'node', args: ['worker.mjs'], dir: '.',
    files: ['worker.mjs', 'input'], timeout: 50, success: [0] }
  await request(api, 'PUT', path + '/run-profiles', { id: profile, definition })
  const id = randomUUID()
  const flow = { name: '启动回执未保存', parallel: 1, failure: 'stop', steps: [{ key: 'worker', profile }] }
  const flows = path + '/workflows'
  const { version } = await request(api, 'PUT', flows, { id, flow })
  assert.ok(version)
  return { flows, input: { id, version } }
}

/** 接收 first（临时工作台）、host（本轮子进程）、db（临时库）、repo（仓库）、flows（接口）及 input（流程版本）。
 * 返回原作业编号和样本进程号。锁定失败或错过时机时停止演练，不能把已写回的进程当成遗失回执。 */
async function interrupt(first, host, db, repo, flows, input) {
  const launch = flows + '/launch'
  const { preview } = await request(first.api, 'POST', launch, input)
  assert.ok(preview?.token)
  const { run } = await request(first.api, 'POST', launch, { ...input, token: preview.token })
  assert.ok(run)
  await waitFor(async () => {
    const [record] = (await request(first.api, 'GET', flows)).runs
    const step = record?.steps.worker
    assert.ok(record?.active && record.id === run && !step?.run, '未赶上首次启动回执')
    return step?.state === 'running'
  }, '未读到已落盘的启动意图')
  // WAL 下读事务仍可完成启动前核对。写锁让后续进程号更新等待，只在独立库中持锁，释放时回滚空事务。
  db.exec('BEGIN IMMEDIATE')
  try {
    await waitFor(() => existsSync(join(repo, 'worker')), '未观察到真实命令启动')
    const pid = Number(await readFile(join(repo, 'worker'), 'utf8'))
    assert.ok(alive(pid) && alive(-pid))
    // 正常退出会取消自有任务。仅结束当前脚本保留了子进程句柄的宿主，不向历史进程号发送终止信号。
    const exited = once(host, 'exit')
    assert.equal(host.kill('SIGKILL'), true)
    assert.equal((await exited)[1], 'SIGKILL')
    return { run, pid }
  } finally {
    db.exec('ROLLBACK')
  }
}

/** 接收 api（重启后请求函数）、flows（工作流接口）、input（原版本）和 run（中断编号）。
 * 返回是否明确标明无法续办，历史泄露本机字段、可被取消或允许继续运行时抛错。 */
async function verify(api, flows, input, run) {
  const { runs } = await request(api, 'GET', flows)
  assert.equal(runs.length, 1)
  const [row] = runs
  const step = row.steps.worker
  assert.ok(row.id === run && row.state === 'interrupted' && !row.active && step.state === 'unknown')
  assert.ok(!step.pid && !step.run && !step.input && !step.output)
  assert.equal((await api('POST', flows + '/' + run + '/cancel', {})).status, 409)
  const refused = await api('POST', flows + '/launch', { ...input, previous: run })
  assert.equal(refused.status, 409)
  assert.ok(refused.text.includes('进程状态无法确认'), '未能确认续办被拒绝的原因')
  return row.resume_blocked === true && step.message?.includes('命令可能已执行') === true
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
// 旧宿主只能验证调度保护。默认严格核对新版接口的阻断标志，防止漏发提示仍被计作联验通过。
const baseline = process.argv[3] === '--baseline'
assert.ok(process.argv.length <= 4 && (!process.argv[3] || baseline), '未知联验选项')
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'projects-interrupt-'))
const children = []
const data = join(root, 'data')
let repo
try {
  const sample = await createDeliveryRepository(root)
  repo = sample.repo
  const env = { ...sample.env, PATH: dirname(process.execPath) + delimiter + process.env.PATH,
    NODE_OPTIONS: undefined, NODE_PATH: undefined, DASHBORD_PROFILE: 'desktop' }
  const first = await startDashbord(binary, data, children, env)
  const { flows, input } = await prepare(first.api, repo)
  const file = join(data, 'dashbord.db')
  assert.ok((await lstat(file)).isFile(), '未找到本轮独立数据库')
  const db = new DatabaseSync(file)
  let lost
  try {
    lost = await interrupt(first, children[0], db, repo, flows, input)
  } finally {
    db.close()
  }
  const { run, pid } = lost
  const second = await startDashbord(binary, data, children, env)
  const before = await verify(second.api, flows, input, run)
  assert.ok(alive(pid) && alive(-pid), '历史取消不应影响原进程')
  await writeFile(join(repo, 'release'), '')
  await waitFor(() => !alive(pid) && !alive(-pid), '样本进程组未退出')
  // 即使现场已结束，没有落盘身份的历史也无法证明进程归属，不能把它当作已完成的任务再次派发。
  const after = await verify(second.api, flows, input, run)
  assert.equal(await readFile(join(repo, 'starts'), 'utf8'), '1')
  if (!baseline) assert.ok(before && after, '中断历史未明确阻止无回执续办')
  console.log(JSON.stringify({ version: 1, build, baseline, interrupted: true, refusedWhileLive: true,
    refusedAfterExit: true, starts: 1, resumeBlocked: before && after }))
} finally {
  if (repo) await writeFile(join(repo, 'release'), '')
  await Promise.all(children.reverse().map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
