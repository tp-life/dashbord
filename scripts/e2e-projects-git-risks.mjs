#!/usr/bin/env node
/** Q64 本机风险联验。只操作本轮创建的无远端临时仓库和空工作台。
 * 仓库快照、延后通知与浏览器状态属于本机数据，均不进入同步或备份。报告不含路径、分支名或提交标识。 */
import { execFile } from 'node:child_process'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { promisify } from 'node:util'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数，在隔离标签安装风险卡片定位方法，无返回值。页面未就绪时返回空值，由外部限时等待。 */
function observe() {
  const p = window.branchRisk = {}
  /** 接收 label（按钮标题字符串），返回风险卡片内可见且可用的按钮，不使用列表或其他卡片中的同名操作。 */
  p.button = label => [...document.querySelectorAll('section button')].find(node =>
    node.getClientRects().length && !node.disabled && node.innerText.trim() === label &&
    node.closest('section').innerText.includes('风险提醒'))
  /** 无参数，返回当前卡片正文。读取失败或目录尚未加载时为空，防止用空白页证明风险已经解除。 */
  p.card = () => {
    const text = p.button('重读计划与 CI 缓存')?.closest('section').innerText || ''
    return text.includes('本机汇总于') && !text.includes('读取失败') ? text : ''
  }
}

/** 接收 binary（宿主路径）、dir（临时根目录）、children（子进程列表）、report（脱敏结果表）。
 * 返回演练完成信号。固定样本必须处于真实未合并状态，失败时不修复现场，统一销毁独立临时目录。 */
async function exercise(binary, dir, children, report) {
  const sample = await createDeliveryRepository(dir)
  const env = { ...sample.env, GIT_ALLOW_PROTOCOL: '' }
  /** 接收 name（固定检查名）及 ok（布尔值），无返回值。断言失败不输出仓库原始内容。 */
  function record(name, ok) {
    report.checks[name] = ok === true
    if (!report.checks[name]) throw new Error(name)
  }
  /** 接收 args（固定 Git 参数数组），返回标准输出。只有构造冲突时接受退出码 1，随后再独立核对索引。 */
  async function git(...args) {
    try {
      return (await promisify(execFile)('git', args, {
        cwd: sample.repo, env: { ...process.env, ...env }, timeout: 15000,
      })).stdout.trimEnd()
    } catch (error) {
      if (args[0] === 'merge' && args[1] === '--no-commit' && error.code === 1) return ''
      throw new Error('临时 Git 操作失败')
    }
  }
  record('isolated', !(await git('remote')) && await git('rev-parse', 'HEAD') === sample.before)
  // 同一行在两条分支分别修改，制造真实合并冲突。重命名只改变分支身份，HEAD、索引和改动数保持不变。
  await git('checkout', '-b', 'incoming')
  await writeFile(join(sample.repo, 'delivery.txt'), 'incoming\n')
  await git('commit', '-am', 'incoming')
  await git('checkout', 'main')
  await writeFile(join(sample.repo, 'delivery.txt'), 'current\n')
  await git('commit', '-am', 'current')
  await git('merge', '--no-commit', 'incoming')
  const head = await git('rev-parse', 'HEAD')
  const index = await git('ls-files', '-u')
  record('conflict', index.split('\n').length === 3 && await git('status', '--porcelain') === 'UU delivery.txt')
  const app = await startDashbord(binary, join(dir, 'data'), children, env)
  const base = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', base + 'import', { dirs: [sample.repo] })
  record('imported', !!item?.project?.id && !item.error && !item.existed && item.project.local_dir === sample.repo)
  const path = base + encodeURIComponent(item.project.id)
  /** 接收 key（检查名）、branch（当前分支名）、count（冲突数），返回已核对的 Git 快照。两种读取均须指向样本。 */
  async function refresh(key, branch, count) {
    const { project, status } = await request(app.api, 'POST', path + '/refresh?include_status=1')
    const list = await request(app.api, 'GET', base + 'list-page?view=summary')
    const row = list.items[0]
    record(key, !list.next && list.items.length === 1 && row.id === item.project.id &&
      [project.git, status, row.git].every(g => g?.head_sha === head && g.branch === branch && !g.error &&
        (g.conflicted || 0) === count && g.risk_binding === status.risk_binding && g.dirty_since === status.dirty_since))
    return row.git
  }
  const before = await refresh('initial', 'main', 1)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  try {
    const tab = await browser.tab(app.base + '/#projects/development', {
      wait: 0, isolated: true, before: '(' + observe.toString() + ')()',
    })
    try {
      /** 接收 key（检查名）、expr（只读条件字符串），返回等待完成信号。重载后必须来自新页面。 */
      async function check(key, expr) {
        record(key, await tab.until('((p) => !!p && !p.old && !!(' + expr + '))(window.branchRisk)', 8000))
      }
      /** 无参数，标记原页面再整页重读，无返回值。浏览器重载失败时终止，不重试任何写入。 */
      async function reload() {
        await tab.eval('window.branchRisk.old = true')
        await tab.reload(0)
      }
      const active = 'p.card().includes("合并冲突") && p.card().includes("1 个文件有冲突") && p.button("1 小时后提醒") && !p.button("稍后提醒 (1)")'
      const later = 'p.card().includes("当前 0 项") && p.button("稍后提醒 (1)") && !p.card().includes("合并冲突")'
      await check('active', active)
      await tab.eval('window.branchRisk.button("1 小时后提醒").click()')
      await check('postponed', later)
      const same = await refresh('sameBranch', 'main', 1)
      await reload()
      await check('remembered', later)
      await git('branch', '-m', 'next')
      const next = await refresh('renamed', 'next', 1)
      record('sameEvidence', await git('ls-files', '-u') === index && Date.parse(before.dirty_since) > 0 &&
        [same, next].every(g => g.dirty_since === before.dirty_since && g.changed === before.changed && g.untracked === before.untracked))
      await reload()
      await check('renamedActive', active)
      record('bindingChanged', [before, next].every(g => /^[a-f0-9]{64}$/.test(g.risk_binding)) &&
        before.risk_binding === same.risk_binding && next.risk_binding !== before.risk_binding)
      // 仅撤销本演练发起的合并。先验证分支和未合并索引仍属于样本，避免将页面意外写入掩盖为正常清理。
      record('untouched', await git('branch', '--show-current') === 'next' && await git('rev-parse', 'HEAD') === head &&
        await git('ls-files', '-u') === index)
      await git('merge', '--abort')
      const clean = await refresh('clean', 'next', 0)
      record('noChanges', !clean.risk_binding && !(await git('status', '--porcelain')))
      await reload()
      await check('resolved', 'p.card().includes("当前 0 项") && !p.button("稍后提醒 (1)") && !p.card().includes("合并冲突")')
    } finally {
      await tab.close()
    }
  } finally {
    report.browserErrors = browser.errors.length
    browser.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-git-risks-'))
const children = []
try {
  await exercise(binary, dir, children, report)
} catch (error) {
  report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
} finally {
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
report.passed = !report.failure && report.browserErrors === 0 && Object.values(report.checks).every(Boolean)
console.log(JSON.stringify(report))
if (!report.passed) process.exitCode = 1
