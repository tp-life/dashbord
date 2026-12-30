/** 在五个独立的临时 Git 仓库中核对批量快进、取消和重试。只模拟传输层，不访问用户配置和外部远端。 */
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { devNull, tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { batchTarget, pullReport, retryPulls } from '../src/batchTargets.ts'
import { runPullQueue } from '../src/pullQueue.ts'

/** 接收 dir（临时仓库路径）和 args（固定的 Git 参数字符串），返回标准输出。超时或 Git 拒绝操作时抛错。
 * 子进程只继承可执行文件搜索路径，避免调用者的索引、钩子、签名或账户设置污染样本。 */
function git(dir, ...args) {
  return execFileSync('git', ['-C', dir, '-c', 'user.name=Queue', '-c', 'user.email=queue@example.invalid', ...args], {
    env: { PATH: process.env.PATH, HOME: dir, GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: devNull, GIT_TERMINAL_PROMPT: '0' },
    encoding: 'utf8', timeout: 10000, stdio: 'pipe',
  }).trim()
}

/** 接收 base（临时根目录）及 id（项目序号字符串），返回落后本地上游一次提交的轻量项目。建仓失败时终止用例。 */
function createProject(base, id) {
  const dir = mkdtempSync(join(base, 'repo-'))
  git(dir, 'init', '--template=', '--initial-branch=main')
  git(dir, 'commit', '--allow-empty', '-m', 'initial')
  git(dir, 'switch', '-c', 'topic')
  // 上游必须改变真实文件，确保合入需要更新索引，锁冲突不会因空树优化而消失。
  writeFileSync(join(dir, 'next.txt'), 'next\n', { flag: 'wx' })
  git(dir, 'add', '--', 'next.txt')
  git(dir, 'commit', '-m', 'next')
  git(dir, 'switch', 'main')
  git(dir, 'branch', '--set-upstream-to=topic')
  return {
    id, updated_at: 'v1', local_dir: dir,
    git: { is_repo: true, head_sha: git(dir, 'rev-parse', 'HEAD'), branch: 'main', upstream: 'topic',
      ahead: 0, behind: 1, changed: 0, untracked: 0 },
  }
}

/** 接收 project（当前项目）及 round（预览轮次数字），返回调度器预览。第二轮仍须读取真实提交，基线漂移时中止。 */
function inspect(project, round) {
  const root = project.local_dir
  const target = batchTarget('pull_behind', project)
  assert.equal(git(root, 'rev-parse', 'HEAD'), target.head_sha)
  const to = git(root, 'rev-parse', '@{upstream}')
  const pull = { root, group: project.id, to, proof: [round, project.id, to].join('.') }
  return { target, preview: { ...target, name: project.id, ok: true, pull } }
}

/** 无参数，返回联验完成通知。三项在途时取消，一项成功、一项锁冲突、一项写后断线。错误重放或丢失历史结果时失败。 */
test('多仓取消后仅重新批准明确失败且未快进的仓库', async () => {
  const base = mkdtempSync(join(tmpdir(), 'projects-queue-'))
  try {
    const projects = ['0', '1', '2', '3', '4'].map(id => createProject(base, id))
    const initial = projects.map(project => inspect(project, 1))
    const lock = join(projects[1].local_dir, '.git', 'index.lock')
    writeFileSync(lock, '', { flag: 'wx' })
    const ctl = new AbortController()
    const sent = []

    /** 接收 row（本轮预览），返回带原摘要的实际合入结果。仅在首次三项均已派发后触发取消，不回滚在途命令。 */
    async function send(row) {
      const { id, updated_at, pull } = row.preview
      sent.push(id)
      await Promise.resolve()
      if (id === '0') ctl.abort()
      const receipt = { id, name: id, updated_at, pull_proof: pull.proof }
      try {
        git(pull.root, 'merge', '--ff-only', '--no-autostash', '--no-overwrite-ignore', pull.to)
      } catch (error) {
        if (id !== '1' || git(pull.root, 'rev-parse', 'HEAD') !== row.target.head_sha) throw error
        return { ...receipt, ok: false, outcome: 'failed' }
      }
      if (id === '2') throw new Error('写后断线')
      return { ...receipt, ok: true, outcome: 'success' }
    }

    /** 接收 rows（本轮批准数组）、signal（取消信号）及 previous（可选历史回执），返回合并报告，调度异常向上传递。 */
    async function dispatch(rows, signal, previous) {
      const results = await runPullQueue(rows, signal, send, () => {}, () => true)
      return pullReport(previous, results.map((result, i) => ({
        target: rows[i].target, name: result.name, outcome: result.outcome,
        group: rows[i].preview.pull.group, directory: rows[i].preview.pull.root,
      })))
    }

    const first = await dispatch(initial, ctl.signal)
    assert.deepEqual(first.entries.map(e => e.outcome), ['success', 'failed', 'unconfirmed', 'skipped', 'skipped'])
    rmSync(lock)
    const retry = retryPulls(first, projects).map(project => inspect(project, 2))
    assert.deepEqual(retry.map(row => row.target.id), ['1'])
    assert.notEqual(retry[0].preview.pull.proof, initial[1].preview.pull.proof)
    const final = await dispatch(retry, new AbortController().signal, first)
    assert.deepEqual(final.entries.map(e => e.outcome), ['success', 'success', 'unconfirmed', 'skipped', 'skipped'])
    assert.deepEqual(sent, ['0', '1', '2', '1'])
    for (const [i, row] of initial.entries()) {
      assert.equal(git(row.preview.pull.root, 'rev-parse', 'HEAD'), i < 3 ? row.preview.pull.to : row.target.head_sha)
    }
  } finally {
    rmSync(base, { recursive: true, force: true })
  }
})
