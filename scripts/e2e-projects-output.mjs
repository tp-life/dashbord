#!/usr/bin/env node
/** Q39 真实进程日志联验。两个临时项目同时启动同名任务，按文件信号分段放行输出。
 * 只使用工作台公开接口和合成数据。进程、目录和日志为本机短期状态，报告不含路径、标识或正文。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtemp, realpath, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

const budget = 1 << 20
const row = '日志片段 '.repeat(150) + '\n'
const lineBytes = Buffer.byteLength(row)
const repeat = Math.ceil(budget / lineBytes) + 8
const ending = '窗口尾部\n'

/** 接收 api（请求函数）、base（项目接口前缀）、root（本轮目录）、label（合成项目名）。
 * 返回项目、运行和样本目录。只有绑定本轮路径且运行身份正确才继续，写入与启动失败不重试。 */
async function start(api, base, root, label) {
  const dir = await realpath(await mkdtemp(join(root, 'stream-')))
  const split = Buffer.from('中🙂文\r\n')
  const pieces = [
    Buffer.concat([Buffer.from(label + '开始\n'), split.subarray(0, 1)]),
    split.subarray(1, 5),
    Buffer.concat([split.subarray(5), Buffer.from('Authori')]),
    Buffer.concat([Buffer.from('zation: Bearer sample-only\n'), Buffer.from([255, 10]), Buffer.from('完成分片\n')]),
    Buffer.from(row.repeat(repeat) + ending),
    Buffer.from('退出未换行'),
  ]
  // 独立 cat 进程之间等待外层读取完成。即使驱动退出，单次等待也会在约一分钟后结束，不永久占用宿主。
  const recipe = ['test:']
  for (const [index, bytes] of pieces.entries()) {
    await writeFile(join(dir, 'part' + index), bytes, { flag: 'wx' })
    if (index) recipe.push('\t@n=0; until test -f allow' + index + '; do n=$$((n+1)); test $$n -lt 1200 || exit 1; sleep 0.05; done')
    recipe.push('\t@cat part' + index)
  }
  await writeFile(join(dir, 'Makefile'), recipe.join('\n') + '\n', { flag: 'wx' })
  const project = await request(api, 'POST', base + 'empty', { name: label, operation_id: randomUUID() })
  const path = base + encodeURIComponent(project.id)
  const bound = await request(api, 'POST', path + '/bind-local', { local_dir: dir, expected_updated_at: project.updated_at })
  assert.ok(bound.local_dir === dir, '任务目录不符')
  const run = await request(api, 'POST', path + '/scripts/run', { script_id: 'make:test' })
  assert.ok(run.id && run.project_id === project.id && run.status === 'running', '任务未启动')
  return { dir, label, project: project.id, id: run.id, path, route: base + 'script-runs/' + encodeURIComponent(run.id) }
}

/** 按 target（本轮任务）和 index（分片编号）单次放行写入，返回完成信号，重复或文件操作失败则拒绝。 */
async function allow(target, index) {
  await writeFile(join(target.dir, 'allow' + index), '', { flag: 'wx' })
}

/** 接收 api（请求函数）、target（目标任务）、since（可选脱敏字节位置）及 until（可选的预期末行字符串，空串表示等待退出）。
 * 只轮询同一只读位置，返回满足条件的快照。超时、串入其他任务、半行或增量偏移不符立即失败。 */
async function read(api, target, since, until) {
  const suffix = since === undefined ? '' : '&since=' + since
  const deadline = Date.now() + 15000
  do {
    const part = await request(api, 'GET', target.route + '?project=' + encodeURIComponent(target.project) + suffix)
    assert.ok(part.run.id === target.id && part.run.project_id === target.project, '返回了其他任务')
    assert.ok(!part.output.includes('sample-only') && (!part.output || part.output.endsWith('\n')), '返回了未清理的内容')
    const bytes = Buffer.byteLength(part.output)
    assert.ok(bytes <= budget && Number.isSafeInteger(part.next) && part.next >= bytes, '日志窗口或位置越界')
    if (!part.truncated) assert.equal(part.next, (since ?? 0) + bytes, '增量长度与脱敏字节位置不一致')
    if (until === undefined || (until === '' ? part.run.status !== 'running' : part.output.endsWith(until))) return part
    await sleep(40)
  } while (Date.now() < deadline)
  throw new Error('等待本轮日志超时')
}

/** 接收 api（请求函数）、target 与 other（两个临时任务）。核对命令索引以及无归属、错位读取与停止的拒绝结果，返回首段日志。
 * 不在失败断言中打印任务正文。错误请求后必须再次读到两个任务仍运行，不能只相信响应码。 */
async function ownership(api, target, other) {
  const { runs } = await request(api, 'GET', target.path + '/console')
  assert.ok(runs.length === 1 && runs[0].id === target.id, '项目索引混入另一任务')
  for (const query of ['', '?project=' + other.project]) {
    for (const [method, suffix] of [['GET', ''], ['POST', '/stop']]) {
      const reply = await api(method, target.route + suffix + query)
      assert.ok(reply.status === 404 && !reply.text.includes(target.label), '项目归属不明时仍能操作任务')
    }
  }
  const first = await read(api, target, undefined, target.label + '开始\n')
  assert.ok(first.run.status === 'running' && !first.output.includes(other.label) && !first.truncated,
    '任务异常停止或混入其他项目的内容')
  return first
}

/** 接收 api（请求函数）、target（目标任务）与 first（首段），返回尾部保留字节数。
 * 检查分片、脱敏、旧游标重置、窗口边界和最终未换行段。发生异常即停止放行。 */
async function stream(api, target, first) {
  await allow(target, 1)
  await allow(target, 2)
  const second = await read(api, target, first.next, '文\n')
  assert.ok(second.output === '中🙂文\n', '分片字符或回车未正确合并')
  await allow(target, 3)
  const third = await read(api, target, second.next, '完成分片\n')
  assert.ok(third.output === '[已隐去]\n�\n完成分片\n', '跨片敏感行或非法字节处理错误')
  const complete = first.output + second.output + third.output
  for (const invalid of [first.next + 1, first.next + 4, third.next + 1]) {
    const reset = await read(api, target, invalid)
    assert.ok(reset.truncated && reset.output === complete && reset.next === third.next, '非行首位置未重置到完整窗口')
  }
  await allow(target, 4)
  const tail = await read(api, target, third.next, ending)
  const remaining = Math.floor((budget - Buffer.byteLength(ending)) / lineBytes)
  assert.ok(tail.truncated && tail.output === row.repeat(remaining) + ending, '窗口淘汰不是按完整行进行')
  assert.equal(tail.next, third.next + lineBytes * repeat + Buffer.byteLength(ending))
  const bytes = Buffer.byteLength(tail.output)
  const start = tail.next - bytes
  const exact = await read(api, target, start)
  assert.ok(!exact.truncated && exact.output === tail.output, '窗口首行被误判为丢失')
  const prior = await read(api, target, start - 1)
  assert.ok(prior.truncated && prior.output === exact.output, '旧游标未明确标记截断')
  const idle = await read(api, target, tail.next)
  assert.ok(!idle.output && !idle.truncated && idle.next === tail.next, '静止窗口重复读取')
  await allow(target, 5)
  const done = await read(api, target, tail.next, '')
  assert.ok(done.run.status === 'success' && !done.truncated && done.output.startsWith('退出未换行\n[完成，退出码 0，'),
    '最终运行状态与最后一段输出不一致')
  return bytes
}

/** 接收 api（请求函数）、target（尚在运行的任务）和 other（已成功退出的任务），返回拒绝数量。
 * 只在本轮可随时停止的合成任务上提交歧义请求。错位或重复参数不得以首个值为准，也不得触发停止。 */
async function invalidRequests(api, target, other) {
  const query = '?project=' + target.project
  const duplicate = query + '&project=' + other.project
  const results = []
  for (const raw of ['-1', 'abc', '9223372036854775808', '', '0&since=1', '%2B1', '%zz']) {
    results.push((await api('GET', target.route + query + '&since=' + raw)).status)
  }
  results.push((await api('GET', target.route + duplicate)).status)
  results.push((await api('POST', target.route + '/stop' + duplicate)).status)
  assert.deepEqual(results, [400, 400, 400, 400, 400, 400, 400, 404, 404], '无效日志位置或重复项目参数被接受')
  assert.equal((await read(api, target)).run.status, 'running')
  await request(api, 'POST', target.route + '/stop' + query)
  const done = await read(api, target, 0, '')
  assert.equal(done.run.status, 'cancelled', '所属项目未能停止自己的任务')
  return results.length
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'projects-output-'))
const children = []
try {
  const { api } = await startDashbord(binary, join(root, 'data'), children)
  const base = await emptyWorkspace(api)
  const a = await start(api, base, root, '甲组')
  const b = await start(api, base, root, '乙组')
  const first = await ownership(api, a, b)
  await ownership(api, b, a)
  const retained = await stream(api, a, first)
  const rejected = await invalidRequests(api, b, a)
  console.log(JSON.stringify({ version: 1, build, retained, rejected, passed: true }))
} finally {
  await Promise.all(children.map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
