#!/usr/bin/env node
// 用两个版本的工作台生成、升级与回退虚构档案。仅在本轮新建的临时根目录中操作，绝不使用现有用户目录。
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { spawnSync } from 'node:child_process'
import { cpSync, existsSync, mkdtempSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { tmpdir } from 'node:os'
import { DatabaseSync } from 'node:sqlite'
import { startDashbord } from './lib/e2e-harness.mjs'

assert.equal(process.argv.length, 4, '请依次传入旧版与新版二进制路径')
const legacy = resolve(process.argv[2])
const current = resolve(process.argv[3])
assert.notEqual(legacy, current)
const root = mkdtempSync(join(tmpdir(), 'practice-upgrade-'))
const baseline = join(root, 'before')
const problem = '/problems/two-sum'

/** inspect 接收已停机的测试目录 dir（字符串），返回学习模块旧表中所有夹具行。只读且无并发写入，无需加锁。
 * 每张表按原键排序。调用者逐个比较原字段，新版新增字段允许存在。缺表或读取失败直接终止本轮。
 */
function inspect(dir) {
  const db = new DatabaseSync(join(dir, 'dashbord.db'), { readOnly: true })
  try {
    const rows = {}
    for (const name of ['attempts', 'drafts', 'problem_flags', 'lists', 'decks', 'cards', 'card_reviews']) {
      const where = name === 'lists' ? " WHERE kind='custom'" : name === 'decks' ? " WHERE id<>'default'" : ''
      rows[name] = db.prepare('SELECT * FROM practice_' + name + where + ' ORDER BY 1').all()
      assert.equal(rows[name].length, name === 'card_reviews' ? 2 : 1, name)
    }
    return rows
  } finally { db.close() }
}

/** open 接收二进制路径 bin、目录 dir（字符串）与首次造数标识 seed（布尔），返回旧入口可见的排期及草稿。
 * 先停服再复制，确保事务和预写日志已稳定。启动、请求或退出异常抛给外层，防止继续使用半套档案。
 */
async function open(bin, dir, seed = false) {
  const children = []
  try {
    const app = await startDashbord(bin, dir, children)
    /** call 接收方法 method、相对地址 path（字符串）和可选正文 body（对象），返回成功响应的 JSON，异常状态立即失败。 */
    async function call(method, path, body) {
      const result = await app.api(method, '/api/practice' + path, body)
      assert.equal(result.status, 200, path + ' ' + result.text.slice(0, 180))
      return result.json
    }
    if (seed) {
      // 旧版初装默认关闭学习。仅在建档时启用，升级阶段不再代为开启，以便核对旧设置是否保留。
      assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
      await call('PUT', problem + '/draft', { code: '旧版未提交草稿' })
      await call('PUT', problem + '/flags', { unordered_cmp: true })
      await call('POST', problem + '/attempts', { mode: 'practice', grade: 'easy', hints_used: 1, passed: true, code: '旧版作答' })
      await call('POST', '/lists', { name: '旧题单', slugs: ['two-sum'] })
      const deck = await call('POST', '/decks', { name: '旧卡组' })
      const card = await call('POST', '/cards', { deck_id: deck.id, kind: 'qa', front: '旧问题', back: '旧答案', status: 'active' })
      for (const grade of ['again', 'good']) await call('POST', '/cards/' + card.id + '/review', { cloze: 0, grade })
    }
    const data = await call('GET', problem)
    assert.equal(data.draft_code, '旧版未提交草稿')
    assert.equal(data.attempts.length, 1)
    assert.equal(data.attempts[0].grade, 'hard')
    assert.equal(data.flags.unordered_cmp, true)
    assert.ok(data.schedule.due_at)
    const result = { draft: data.draft_code, attempt: data.attempts[0].id }
    for (const key of ['reps','lapses','interval_days','ease','last_at','due_at']) result[key] = data.schedule[key]
    for (const [path, key, value] of [['lists','name','旧题单'], ['decks','name','旧卡组'], ['cards','front','旧问题']]) {
      const matches = (await call('GET', '/' + path)).items.filter(row => row[key] === value)
      assert.equal(matches.length, 1, path)
      result[path] = matches[0].id
    }
    return result
  } finally {
    for (const child of children) {
      if (child.exitCode !== null || child.signalCode !== null) continue
      const stopped = once(child, 'exit')
      child.kill()
      await stopped
    }
  }
}

try {
  const expected = await open(legacy, baseline, true)
  const old = inspect(baseline)
  for (const mode of ['normal', 'no-cache', 'rollback']) {
    // 回退仅从升级前留存的完整备份启动，绝不把已升级的库直接交给旧版。
    const dir = join(root, mode)
    cpSync(baseline, dir, { recursive: true })
    if (mode === 'no-cache') {
      assert.ok(existsSync(join(dir, 'cache.db')))
      for (const suffix of ['', '-shm', '-wal']) rmSync(join(dir, 'cache.db' + suffix), { force: true })
    }
    for (let pass = 0; pass < (mode === 'rollback' ? 1 : 2); pass++) {
      assert.deepEqual(await open(mode === 'rollback' ? legacy : current, dir), expected)
      const next = inspect(dir)
      for (const [table, rows] of Object.entries(old)) {
        rows.forEach((row, index) => {
          for (const [key, value] of Object.entries(row)) assert.deepEqual(next[table][index][key], value, table + '.' + key)
        })
      }
      console.log(mode, pass + 1, '旧入口、七张表、稳定编号和复习排期一致')
    }
  }
  // 在专用副本检查旧进程对新版数据库的保护。旧版约定退出码 76，超时、崩溃或占用端口均不能当成通过。
  const probe = join(root, 'reject')
  cpSync(join(root, 'normal'), probe, { recursive: true })
  const result = spawnSync(legacy, [], {
    env: { ...process.env, DASHBORD_DATA_DIR: probe, DASHBORD_ADDR: '127.0.0.1:0', DASHBORD_PROXYD_CONSOLE_ADDR: 'off' },
    timeout: 15000, encoding: 'utf8',
  })
  assert.equal(result.status, 76, result.stderr)
  assert.deepEqual(inspect(probe), inspect(join(root, 'normal')))
  console.log('旧版拒绝已升级的测试副本，七张表未变')
} finally { rmSync(root, { recursive: true, force: true }) }
