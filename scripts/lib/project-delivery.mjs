/** 项目全流程联验。旧版和新版依次打开全新临时库，所有读写走工作台公开接口。
 * 仅使用本地仓库、合成任务与本地标签。提交扫描记录、脚本运行、路径和执行回执限本机，报告不输出正文或标识。 */
import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { mkdir, readFile, readdir, realpath, rename, writeFile } from 'node:fs/promises'
import { devNull } from 'node:os'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { promisify } from 'node:util'
import { startDashbord } from './e2e-harness.mjs'
import { fingerprint, request, stop } from './project-sampling.mjs'

const hub = '/api/projects-hub/'
const execute = promisify(execFile)
const filename = 'delivery.txt'
const version = 'v1.0.0'
const notes = '本地版本联验说明'

/** 无参数。返回供 Git 与两个宿主子进程共用的环境覆盖对象，无外部写入或预期异常。
 * 删除调用者的 Git 目录、索引、模板及构建选项，避免临时仓库读写开发目录或加载用户钩子。 */
function isolatedEnvironment() {
  const env = { MAKEFLAGS: undefined, MAKEFILES: undefined, GNUMAKEFLAGS: undefined, BASH_ENV: undefined, ENV: undefined }
  for (const key of Object.keys(process.env)) {
    if (key.startsWith('GIT_')) env[key] = undefined
  }
  return { ...env, GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: devNull, GIT_TERMINAL_PROMPT: '0' }
}

/** 接收 sample（临时仓库和隔离环境对象）与 args（固定 Git 参数字符串列表），返回去除尾部空白的标准输出。
 * 不经过命令行解释器。超时或失败只报告操作名，防止绝对路径、仓库内容进入归档。 */
async function git(sample, ...args) {
  try {
    const result = await execute('git', args, {
      cwd: sample.repo, env: { ...process.env, ...sample.env }, timeout: 15000,
    })
    return result.stdout.trimEnd()
  } catch {
    throw new Error('临时仓库操作失败 ' + args[0])
  }
}

/** 接收 root（本轮独立临时目录字符串）和可选的 workflow、treeService（布尔值，是否附带只读工作流、回环服务），返回无远端的仓库、初始提交及隔离环境。目录已存在或提交失败时中止。 */
export async function createDeliveryRepository(root, { workflow = false, treeService = false } = {}) {
  const repo = join(await realpath(root), 'sample-repo')
  await mkdir(repo)
  const sample = { repo, env: isolatedEnvironment() }
  await git(sample, 'init', '--template=', '--initial-branch=main')
  await git(sample, 'config', '--local', 'user.name', 'Delivery Sample')
  await git(sample, 'config', '--local', 'user.email', 'sample@example.invalid')
  // 旧版只导入初始提交。检查目标只读取仓库内固定文件，不能依赖网络、下载包或系统私钥。
  await writeFile(join(repo, 'Makefile'), 'verify:\n\t@grep -qx approved delivery.txt\n')
  await writeFile(join(repo, filename), 'pending\n')
  await git(sample, 'add', '--', filename, 'Makefile')
  if (treeService) {
    // 两棵工作树从同一个提交检出同一命令，用实际工作目录名区分响应。节点程序来自当前演练，避免依赖登录环境的搜索路径。
    sample.env.PROJECTS_TEST_NODE = process.execPath
    await writeFile(join(repo, 'Makefile'), 'serve:\n\t@exec "$$PROJECTS_TEST_NODE" probe.mjs\n')
    await writeFile(join(repo, 'probe.mjs'), `/** 临时工作树回环服务，不读取用户文件。超过两分钟自行退出，防止演练中断后遗留进程。 */
import { createServer } from 'node:http'
import { basename } from 'node:path'
const port = Number(process.env.PORT)
if (!Number.isInteger(port) || port < 1024 || port > 65535) throw new Error('缺少样本端口')
/** 接收本机请求和响应对象，返回当前工作目录名及监听端口，无返回值，网络失败由调用端判定。 */
function answer(request, response) {
  response.end(basename(process.cwd()) + ':' + port)
}
const server = createServer(answer)
server.listen(port, '127.0.0.1')
setTimeout(() => server.close(), 120000).unref()
`, { flag: 'wx' })
    await git(sample, 'add', '--', 'Makefile', 'probe.mjs')
  }
  // 仅权限联验附带工作流。随初始提交保存，使后续快照能发现误写，也不改变其他交付样本的文件数。
  if (workflow) {
    const path = '.github/workflows/access.yml'
    await mkdir(join(repo, '.github', 'workflows'), { recursive: true })
    await writeFile(join(repo, path), `name: Access sample
on: workflow_dispatch
jobs:
  read:
    runs-on: ubuntu-latest
    steps:
      - run: echo access-demo
`, { flag: 'wx' })
    await git(sample, 'add', '--', path)
  }
  await git(sample, 'commit', '-m', 'initial')
  sample.before = await git(sample, 'rev-parse', 'HEAD')
  return sample
}

/** 接收 sample（临时仓库和初始提交），返回交接起点、模拟人工交付和更换克隆的函数。遇到非样本仓库或外部改动即停止。
 * 起点包含两级说明，终点同时改变目录内外文件。只使用固定文件名和预先编写的样本文本，不执行回报中的命令。 */
export async function prepareHandoff(sample) {
  assert.ok(!(await git(sample, 'remote')) && !(await git(sample, 'status', '--porcelain')) &&
    await git(sample, 'rev-parse', 'HEAD') === sample.before && await git(sample, 'branch', '--show-current') === 'main')
  await mkdir(join(sample.repo, 'src'))
  await writeFile(join(sample.repo, 'AGENTS.md'), '样本根规则\n', { flag: 'wx' })
  await writeFile(join(sample.repo, 'src/AGENTS.md'), '样本子目录规则\n', { flag: 'wx' })
  await git(sample, 'add', '--', 'AGENTS.md', 'src/AGENTS.md')
  await git(sample, 'commit', '-m', '准备交接规则')
  const base = await git(sample, 'rev-parse', 'HEAD')
  /** 无参数，返回本机新增提交标识。目录变化、重复执行或已有文件时拒绝，防止覆盖已有内容。 */
  async function deliver() {
    assert.ok(await git(sample, 'rev-parse', 'HEAD') === base && !(await git(sample, 'status', '--porcelain')) &&
      await git(sample, 'branch', '--show-current') === 'main' && !(await git(sample, 'remote')))
    await writeFile(join(sample.repo, 'src/result.txt'), '交接内容已核对\n', { flag: 'wx' })
    await writeFile(join(sample.repo, 'outside.txt'), '未声明的范围外改动\n', { flag: 'wx' })
    await git(sample, 'add', '--', 'src/result.txt', 'outside.txt')
    await git(sample, 'commit', '-m', '交付样本')
    return git(sample, 'rev-parse', 'HEAD')
  }
  /** 接收 head（已交付的完整提交），用同分支同提交的新克隆替换样本，返回完成信号。
   * 保留原目录，防止系统复用目录编号。只在样本旁的新目录中操作，克隆失败后由本轮临时目录统一回收。 */
  async function replaceClone(head) {
    assert.ok(await git(sample, 'rev-parse', 'HEAD') === head && await git(sample, 'rev-parse', 'HEAD^') === base &&
      !(await git(sample, 'status', '--porcelain')) && !(await git(sample, 'remote')))
    const backup = sample.repo + '-previous'
    await mkdir(backup)
    const original = { ...sample, repo: join(backup, 'original') }
    await rename(sample.repo, original.repo)
    await git(original, 'clone', '--local', '--template=', '--branch', 'main', original.repo, sample.repo)
    await git(sample, 'remote', 'remove', 'origin')
    assert.ok(await git(sample, 'rev-parse', 'HEAD') === head && await git(sample, 'branch', '--show-current') === 'main' &&
      !(await git(sample, 'status', '--porcelain')) && !(await git(sample, 'remote')))
  }
  return { base, deliver, replaceClone }
}

/** 接收 sample（本轮隔离仓库对象）与 expected（string，预期分支头），返回新提交标识。
 * 首次写入显式关闭请求，后续只移动目标头。无远端、分支和提交身份均匹配才追加，异常即停止。 */
export async function advanceDeliveryHead(sample, expected) {
  assert.ok(!await git(sample, 'remote') && await git(sample, 'branch', '--show-current') === 'main' &&
    await git(sample, 'rev-parse', 'HEAD') === expected && !await git(sample, 'status', '--porcelain'))
  await git(sample, 'commit', '--allow-empty', '-m', expected === sample.before ? 'closes task:1' : '更新目标分支')
  return git(sample, 'rev-parse', 'HEAD')
}

/** 接收 sample（本轮新建的临时交付仓库），返回同提交附属工作树路径与已核实的私有登记目录。
 * 只允许在原始无远端样本创建已知名称的分支，目录已存在或登记位置异常时终止，避免后续演练操作其他路径。 */
export async function createDeliveryWorktree(sample) {
  assert.ok(!(await git(sample, 'remote')) && await git(sample, 'rev-parse', 'HEAD') === sample.before)
  const root = join(sample.repo, '..', 'workflow-tree')
  await mkdir(root)
  await git(sample, 'worktree', 'add', '-b', 'workflow-tree', root, 'HEAD')
  const meta = await git(sample, '-C', root, 'rev-parse', '--absolute-git-dir')
  assert.ok(meta === join(sample.repo, '.git', 'worktrees', 'workflow-tree') && await realpath(meta) === meta,
    '附属工作树的登记目录不属于本轮样本')
  return { root, meta }
}

/** 接收 root（本轮专用临时目录字符串），返回共享仓库的两棵工作树、另一个可快进仓库及隔离环境。
 * 两棵树的测试首次都失败，独立仓库的测试成功。仅使用本地分支作上游，准备失败时直接终止，不访问外部平台。 */
export async function createBatchRepositories(root) {
  const common = await createDeliveryRepository(root)
  const separate = join(root, 'independent')
  await mkdir(separate)
  const other = await createDeliveryRepository(separate)
  for (const sample of [common, other]) {
    await writeFile(join(sample.repo, 'Makefile'), 'test:\n\t@grep -qx approved delivery.txt\n')
    if (sample === other) await writeFile(join(sample.repo, filename), 'approved\n')
    await git(sample, 'commit', '-am', 'prepare tests')
    sample.before = await git(sample, 'rev-parse', 'HEAD')
  }
  const tree = await createDeliveryWorktree(common)
  await git(other, 'commit', '--allow-empty', '-m', 'local upstream')
  await git(other, 'switch', '-c', 'behind', other.before)
  await git(other, 'branch', '--set-upstream-to=main')
  return { dirs: [common.repo, tree.root, other.repo], env: common.env }
}

/** 接收 sample（createDeliveryRepository 创建的独立样本），准备分支、储藏和同一文件的两层改动。
 * 返回只读核对函数。必须先在干净样本上保存版本计划，已有远端、分支、改动或储藏时停止，避免覆盖非样本内容。
 */
export async function prepareAccessChanges(sample) {
  assert.ok(await git(sample, 'rev-parse', 'HEAD') === sample.before && await git(sample, 'branch', '--show-current') === 'main' &&
    !(await git(sample, 'remote')) && !(await git(sample, 'status', '--porcelain')) && !(await git(sample, 'stash', 'list')) &&
    (await git(sample, 'branch', '--format=%(refname:short)')) === 'main', '访问联验需要独立的干净仓库')
  const file = join(sample.repo, filename)
  await git(sample, 'branch', 'access-spare')
  await writeFile(file, 'held\n')
  await git(sample, 'stash', 'push', '-m', 'access-saved', '--', filename)
  await writeFile(file, 'access-index\n')
  await git(sample, 'add', '--', filename)
  await writeFile(file, 'access-working\n')
  /** 无参数，返回工作树、分支、储藏和两层差异的本机快照。任一读取失败即中止，内容不进入报告。 */
  async function snapshot() {
    return Promise.all([
      git(sample, 'worktree', 'list', '--porcelain'), git(sample, 'show-ref'), git(sample, 'stash', 'list', '--format=%H'),
      git(sample, 'status', '--porcelain'), git(sample, 'diff', '--cached'), git(sample, 'diff'),
    ])
  }
  const baseline = await snapshot()
  assert.ok(baseline[2] && baseline[3] === 'MM ' + filename && baseline[4].includes('+access-index') &&
    baseline[5].includes('+access-working'), '未能构造暂存和未暂存两层改动')
  /** 无参数，返回仓库是否仍与本轮基线一致。只比较结果，不把文件内容、目录或对象号写入报告。 */
  return async function unchanged() {
    return (await snapshot()).every((value, i) => value === baseline[i])
  }
}

/** 接收 sample（临时仓库对象）和 step（核对阶段字符串），返回本机 Git 数据是否与预期一致。
 * 独立读取索引、工作区和原件，不使用浏览器回执中的路径。读失败直接中止，报告不保存内容或对象号。 */
export async function verifyAccessWrite(sample, step) {
  const expected = 'access-index\naccess-working'
  if (step === 'branch') {
    // 切换时只有已暂存内容，自动储藏的第二父提交须完整保留该索引，原有储藏仍在。
    return await git(sample, 'branch', '--show-current') === 'access-spare' &&
      !(await git(sample, 'status', '--porcelain')) && await git(sample, 'show', 'stash@{0}^2:' + filename) === expected &&
      await git(sample, 'show', 'stash@{1}:' + filename) === 'held'
  }
  const work = await readFile(join(sample.repo, filename), 'utf8')
  if (await git(sample, 'show', ':' + filename) !== expected) return false
  if (step === 'index') return work === 'access-working\n'
  const meta = join(sample.repo, '.git')
  const copies = (await readdir(meta)).filter(name => name.startsWith('dashbord-recovery-'))
  return step === 'discard' && work === expected + '\n' && copies.length === 1 &&
    await readFile(join(meta, copies[0], 'original'), 'utf8') === 'access-working\n'
}

/** 接收 legacy（旧程序路径）、build（新程序摘要）、root、left（临时根目录和设备目录字符串）及 children（进程数组）。
 * 返回迁移前的身份和版本样本。相同二进制、错误接口代际、非空库或不完整导入均中止，旧进程退出后才返回。 */
export async function importDelivery(legacy, build, root, left, children) {
  const previous = await fingerprint(legacy)
  assert.notEqual(previous, build, '需要独立的旧版二进制')
  const sample = { previous, ...await createDeliveryRepository(root) }
  const { repo } = sample
  const index = children.length
  const { api } = await startDashbord(legacy, left, children, sample.env)
  try {
    const projects = await request(api, 'GET', '/api/projects-hub')
    assert.ok(Array.isArray(projects) && !projects.length, '旧版工作台必须为空')
    const page = await api('GET', hub + 'list-page?view=summary')
    assert.ok(page.status === 404 || page.status === 405, '旧版必须早于目录分页接口')
    const rows = await request(api, 'POST', hub + 'import', { dirs: [repo] })
    assert.ok(rows.length === 1 && !rows[0].error && !rows[0].existed && rows[0].project?.id, '旧版未导入仓库')
    const project = rows[0].project.id
    const path = hub + encodeURIComponent(project) + '/'
    const milestone = await request(api, 'POST', path + 'milestones', { title: '交付目标', remind_minutes: -1 })
    const original = await request(api, 'POST', path + 'tasks', {
      title: '实现版本变更', milestone_id: milestone.id, priority: 1, status: 'todo', remind_minutes: -1,
    })
    assert.ok(milestone.id && original.id && original.number === 1 && original.project_id === project, '旧版任务没有稳定身份')
    return { ...sample, project, path, milestone: milestone.id, original }
  } finally {
    await stop(children[index])
  }
}

/** 接收 api（新版工作台请求函数）与 sample（旧版导入样本），返回提交意图、预览令牌和本机检查回执对象。
 * 暂存、预览、执行和结果必须指向同一份输入。只轮询状态，不重复启动。超时、失败或来源不匹配均中止。 */
async function runCommitCheck(api, sample) {
  const { repo, path, before, project, original } = sample
  await writeFile(join(repo, filename), 'approved\n')
  const staged = await request(api, 'POST', path + 'git/stage', { paths: [filename] })
  assert.ok(staged.status.head_sha === before && staged.status.files.length === 1 &&
    staged.status.files[0].path === filename && staged.status.files[0].staged, '暂存范围不符')
  const intent = { action: 'commit', message: '完成交付 task:' + original.number }
  const history = await request(api, 'POST', path + 'git/history/preview', intent)
  assert.ok(history.head === before && history.token && history.branch === 'main', '提交预览未绑定旧版仓库')
  const check = path + 'ci/check/'
  const input = { purpose: 'commit', script_id: 'make:verify', history: history.token }
  const preview = await request(api, 'POST', check + 'preview', input)
  assert.ok(preview.token && preview.project_id === project && preview.purpose === input.purpose && preview.history === input.history &&
    preview.root === repo && preview.head === before && preview.script.id === input.script_id && preview.script.command === 'make verify',
    '本地检查未限定到样本仓库和指定目标')
  const run = await request(api, 'POST', check + 'launch', { ...input, token: preview.token })
  assert.ok(run.id && run.project_id === project && run.local_ci === 'commit', '本地检查归属不符')
  const deadline = performance.now() + 15000
  const poll = hub + 'script-runs/' + encodeURIComponent(run.id) + '?project=' + encodeURIComponent(project)
  while (true) {
    const { run: state } = await request(api, 'GET', poll)
    assert.ok(state.id === run.id && state.project_id === project, '本地检查运行号变化')
    if (state.status !== 'running') {
      assert.ok(state.status === 'success' && state.exit_code === 0, '本地检查失败')
      break
    }
    if (performance.now() >= deadline) throw new Error('本地检查超时')
    await sleep(100)
  }
  const evidence = { ...input, run_id: run.id }
  const result = await request(api, 'POST', check + 'result', evidence)
  assert.ok(result.digest && result.digest === preview.digest && result.run_id === run.id && !result.token &&
    result.project_id === project && result.purpose === input.purpose && result.history === input.history &&
    result.script.id === input.script_id && result.root === preview.root && result.head === preview.head, '检查通过的输入与预览不同')
  return { intent, token: history.token, evidence }
}

/** 接收 api（新版工作台请求函数）与 sample（已升级仓库样本），返回完整提交号和审查文件数。
 * 真实提交仅执行一次。通过独立 Git 读取、版本化差异和回执失效共同核对，任何不一致均中止。 */
async function commitAndReview(api, sample) {
  const { path, before } = sample
  const { intent, token, evidence } = await runCommitCheck(api, sample)
  const saved = await request(api, 'POST', path + 'git/history', { ...intent, token, local_ci: evidence.run_id })
  const head = await git(sample, 'rev-parse', 'HEAD')
  assert.ok(saved.applied && saved.status.head_sha === head && head !== before &&
    await git(sample, 'rev-parse', 'HEAD^') === before, '提交结果不匹配')
  const used = await api('POST', path + 'ci/check/result', evidence)
  assert.equal(used.status, 409, '已消费的本地检查仍然有效')
  const detail = await request(api, 'GET', path + 'detail')
  const pair = { updated_at: detail.updated_at, base: { kind: 'commit', ref: before }, target: { kind: 'commit', ref: head } }
  const compare = path + 'git/compare/view'
  const list = await request(api, 'POST', compare, pair)
  assert.ok(list.version && list.base === before && list.target === head &&
    list.items.length === 1 && list.items[0].path === filename, '提交审查清单不符')
  const file = await request(api, 'POST', compare, { ...pair, version: list.version, path: filename })
  assert.ok(file.detail?.path === filename && !file.detail.truncated &&
    file.detail.patch?.includes('-pending') && file.detail.patch.includes('+approved'), '文件审查未展示预期变更')
  return { head, reviewedFiles: list.items.length }
}

/** 接收 api（工作台请求函数）、sample（版本样本对象）与 state（期望的设备状态字符串）。
 * 无业务返回值。核对不可变计划和设备回执各自的归属，重复计划、未读取正文或跨端复制执行记录均失败。 */
async function verifyVersion(api, sample, state) {
  const center = await request(api, 'GET', sample.path + 'release/center?plan=' + encodeURIComponent(sample.plan))
  assert.ok(!center.unreadable && center.selected === sample.plan && center.entries.length === 1, '版本计划缺失或重复')
  const entry = center.entries[0]
  assert.ok(entry.id === sample.plan && entry.plan.project_id === sample.project && entry.plan.sha === sample.head &&
    entry.plan.version === version && entry.plan.notes === notes && !entry.plan.push && !entry.plan.create_release,
    '便携版本计划与提交不符')
  assert.ok(!entry.conflict && entry.state === state && entry.local === (state === 'local') &&
    !entry.remote && !entry.platform && Boolean(entry.verified_at) === (state === 'local'), '版本回执归属不符')
}

/** 接收 api（请求函数）和 sample（带计划标识的仓库样本），无返回值。
 * 从仓库和发布中心独立回读，发现标签、执行回执或计划内容变化时抛错，防止只凭页面提示判定无副作用。 */
export async function verifyUnreleased(api, sample) {
  assert.ok(sample.plan && (await git(sample, 'tag', '--list')) === '', '仅保存或查看发布计划就改变了本机标签')
  await verifyVersion(api, sample, 'planned')
}

/** 接收 api（临时工作台请求函数）和 sample（仓库及项目样本），返回计划样本及原始输入。
 * 只允许无远端的干净仓库。保存计划若产生标签或回执即中止，导航验收至此结束，不能执行发布。 */
export async function prepareReleasePlan(api, sample) {
  const { path, head } = sample
  const preview = await request(api, 'GET', path + 'release')
  assert.ok(preview.source_key && preview.target && preview.head_sha === head && !preview.dirty &&
    !preview.remote && (await git(sample, 'remote')) === '', '发布上下文不符合隔离要求')
  const input = {
    source_key: preview.source_key, target: preview.target, head_sha: head, sha: head,
    version, notes, push: false, create_release: false, draft: false, prerelease: false,
  }
  const saved = await request(api, 'POST', path + 'release/plans', input)
  const confirmed = { ...sample, plan: saved.id }
  await verifyUnreleased(api, confirmed)
  return { confirmed, input }
}

/** 接收 api（甲端请求函数）和 sample（已核对差异的项目样本），返回含版本计划标识的新样本。
 * 执行仅限无远端的临时仓库，标签、回执或实际提交不一致时立即停止，不自动重发。 */
async function releaseLocally(api, sample) {
  const { path, head } = sample
  const { confirmed, input } = await prepareReleasePlan(api, sample)
  const result = await request(api, 'POST', path + 'release/v2', input)
  assert.ok(result.ok && result.tag === version && !result.release_url && !result.error, '本地版本未发布')
  assert.ok(await git(sample, 'rev-parse', 'refs/tags/' + version + '^{commit}') === head, '标签未指向已审查提交')
  await verifyVersion(api, confirmed, 'local')
  return confirmed
}

/** 接收 api（设备请求函数）、sample（交付样本对象）及 local（布尔值，是否为有仓库的设备）。
 * 返回核对通过的已验收任务数。回收前后按标识核对原任务、新任务、已确认引用、发布计划与规则复盘，内容串入或本机信息外溢均失败。 */
async function verifyDelivery(api, sample, local) {
  const { path, repo, project, milestone, original, review, head, plan } = sample
  const detail = await request(api, 'GET', path + 'detail')
  assert.ok(detail.id === project && detail.local_dir === (local ? repo : ''), '项目工作目录归属不符')
  if (!local) assert.ok(!detail.git?.head_sha, '本机仓库缓存被复制到乙端')
  const data = await request(api, 'GET', path + 'plan')
  assert.ok(data.milestones.length === 1 && data.milestones[0].id === milestone && data.tasks.length === 2,
    '交付计划成员缺失或重复')
  // 旧任务编号已从旧进程读取，新任务编号应紧随其后，直接用身份定位可发现排序变化以外的串联。
  const task = data.tasks.find(item => item.id === original.id)
  const check = data.tasks.find(item => item.id === review.id)
  assert.ok(task && task.number === original.number && task.title === original.title &&
    check && check.number === review.number && check.title === review.title &&
    data.tasks.every(item => item.status === 'done' && item.project_id === project && item.milestone_id === milestone),
    '任务验收或归属变化')
  // 扫描历史是本机证据，人工选择的提交号是便携引用。两端均要能仅凭便携字段重建版本复盘。
  const refs = Object.values(task.work?.development ?? {})
  assert.ok(refs.length === 1 && refs[0].value === 'commit:' + head, '手动确认的研发引用丢失')
  assert.ok(!check.commits?.length && (local ? task.commits?.length === 1 && task.commits[0].sha === head : !task.commits?.length),
    '扫描得到的提交未限定在本机原任务')
  await verifyVersion(api, sample, local ? 'local' : 'planned')
  assert.ok(task.done_at && check.done_at, '验收任务缺少完成时间')
  const day = new Date(task.done_at).toISOString().slice(0, 10)
  const report = await request(api, 'POST', path + 'reports/preview', { kind: 'release', zone: 'UTC', day, end: day, plan })
  assert.ok(report.body.includes(head) &&
    report.body.includes('已关联任务（1）\n\n- #' + original.number + ' ' + task.title) &&
    !report.body.includes(repo) && !report.body.includes(notes), '版本复盘缺少提交或带出未选择的内容')
  return data.tasks.length
}

/** 接收 a、b（两个新版请求函数）、sample（旧版样本对象）和 ops（同步、编辑及回收操作对象）。
 * 返回不含目录、业务标识与日志正文的分阶段证据。任一迁移、检查、审查、发布、恢复或空轮验证失败均中止。 */
export async function exerciseDelivery(a, b, sample, ops) {
  const { path, project, milestone, original, before } = sample
  const detail = await request(a, 'GET', path + 'detail')
  const migrated = await request(a, 'GET', path + 'plan')
  assert.ok(detail.id === project && detail.local_dir === sample.repo && migrated.milestones.length === 1 &&
    migrated.milestones[0].id === milestone && migrated.tasks.length === 1 && migrated.tasks[0].id === original.id &&
    migrated.tasks[0].number === original.number && migrated.tasks[0].title === original.title &&
    migrated.tasks[0].status === 'todo' && migrated.tasks[0].milestone_id === milestone, '旧库升级改变了原项目或任务')
  const initial = await request(a, 'GET', path + 'git/status')
  assert.ok(initial.head_sha === before && !initial.files?.length, '升级后初始提交不符')
  const review = await request(a, 'POST', path + 'tasks', {
    title: '审查版本差异', milestone_id: milestone, status: 'todo', priority: 1, remind_minutes: -1, operation_id: randomUUID(),
  })
  assert.ok(review.number === 2 && review.id !== original.id, '升级后的任务编号未延续')
  const { head, reviewedFiles } = await commitAndReview(a, sample)
  const after = await request(a, 'GET', path + 'plan')
  // 以旧版任务的稳定标识查找，不依赖提交顺序或看板排序。
  const task = after.tasks.find(item => item.id === original.id)
  assert.ok(task?.commits?.length === 1 && task.commits[0].sha === head && after.tasks.length === 2 &&
    after.tasks.every(item => item.status === 'todo'), '提交引用缺失或检查替代了人工验收')
  // 明确分两次人工验收。只有原任务收到已确认的提交引用，不能从检查结果推导审查任务也已通过。
  await ops.edit(a, task, { status: 'done', development_edit: ['commit:' + head] })
  await ops.edit(a, review, { status: 'done' })
  const released = await releaseLocally(a, { ...sample, head, review })
  const acceptedTasks = await verifyDelivery(a, released, true)

  // 用同一同步集合先建立双端基线，在乙端回收，甲端按同一批次恢复。恢复不能再次执行 Git 或 CI。
  await ops.run(a, 'delivery-a')
  await ops.run(b, 'delivery-b')
  await verifyDelivery(b, released, false)
  await ops.changeProject(b, released, '')
  const batch = await ops.recycled(b, project)
  await ops.run(b, 'recycle-b')
  await ops.run(a, 'hidden-a')
  assert.ok(await ops.recycled(a, project) === batch, '回收批次不一致')
  await ops.changeProject(a, released, batch)
  await ops.run(a, 'restore-a')
  await ops.run(b, 'visible-b')
  let idleUploadBytes = 0
  let restoredDevices = 0
  for (const [api, local, stage] of [[a, true, 'idle-a'], [b, false, 'idle-b']]) {
    await verifyDelivery(api, released, local)
    restoredDevices++
    const row = await ops.run(api, stage)
    idleUploadBytes += row.bytes
    assert.ok(row.pushed === 0 && row.pulled === 0 && row.puts === 0 && row.bytes === 0, '恢复收敛后仍有收发')
  }
  assert.ok(await git(sample, 'rev-parse', 'HEAD') === head && await git(sample, 'tag', '--list') === version &&
    await git(sample, 'rev-parse', 'refs/tags/' + version + '^{commit}') === head && (await git(sample, 'status', '--porcelain')) === '',
    '回收恢复修改了原仓库')
  return {
    previousBuild: sample.previous, migratedTasks: migrated.tasks.length, acceptedTasks, reviewedFiles,
    check: 'local', release: 'local-tag', restoredDevices, idleUploadBytes,
  }
}
