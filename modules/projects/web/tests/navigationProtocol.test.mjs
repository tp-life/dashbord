/** 项目导航只依赖公开协议。用本地构造的分区模拟失效入口、撤权与运行统计，不装配其他业务模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { copyStats, invokeSection, localSection, projectDestination, projectReference, sectionItems, sectionOwner, sectionPublisher } from '../src/navigationProtocol.ts'

/** 接收 overrides（局部覆盖字段），返回独立的模拟贡献描述。仅通过传入回调模拟异常，不访问宿主。 */
function section(overrides = {}) {
  return {
    items: [{ id: 'monitor', label: '监控' }],
    owns: key => key === 'monitor' ? { nav: 'monitor', label: '监控' } : null,
    page: key => key,
    ...overrides,
  }
}

/** 无参数与返回值。旧书签不能触发项目详情查询，扩展缺失时仍须支持旧服务库和普通项目链接。 */
test('部署和本机服务旧地址只在扩展可用时解析为扩展页面', () => {
  const builtins = new Set(['development', 'tasks'])
  for (const key of ['overview', 'deployments', 'hosts', 'init', 'cloudflare', 'local', 'local-services', 'local-settings']) {
    const missing = projectDestination(key, builtins, false, [], null)
    assert.equal(missing.kind, 'missing')
    assert.match(missing.title, key.startsWith('local') ? /本机服务/ : /部署/)
    // 模拟覆盖所有键的贡献者。已知项目和内置页面应先于扩展解析。
    const provider = section({ owns: value => ({ nav: value, label: '旧页面' }) })
    assert.equal(projectDestination(key, builtins, false, [provider], null).kind, 'extension')
    assert.equal(projectDestination(key, builtins, true, [provider], null).kind, 'project')
    assert.equal(projectDestination('development', builtins, false, [provider], null).kind, 'builtin')
  }
  assert.equal(projectDestination('services', builtins, false, [], null).kind, 'services')
  assert.equal(projectDestination('local-project', builtins, false, [], null).kind, 'project')
  assert.equal(projectDestination('monitor', builtins, false, [section({ owns: () => null })], null).kind, 'missing')
  assert.equal(projectDestination('monitor', builtins, false, [], 'monitor').kind, 'missing')
  assert.equal(projectDestination('next', builtins, false, [], 'monitor').kind, 'project')
})

/** 无参数及返回值。迟到的跨项目引用、其他模块的同名目标和不合法消息不得使原项目重新打开。 */
test('宿主定位必须匹配当前页面，连续两次打开同一任务仍能定位', () => {
  const route = { module: 'projects', tab: 'second' }
  const event = { ...route, ref: 'task:77' }
  for (const invalid of [null, {}, { ...event, tab: 'first' }, { ...event, module: 'other' },
    { ...event, ref: 77 }, { ...event, ref: '   ' }]) {
    assert.equal(projectReference(invalid, route), null)
  }
  assert.equal(projectReference(event, { ...route, module: null }), null)
  assert.equal(projectReference(event, { ...route, module: 'other' }), null)
  for (let i = 0; i < 2; i++) {
    assert.deepEqual(projectReference(event, route), { projectId: 'second', ref: 'task:77' })
  }
})

/** 无参数与返回值。重复发布造成额外更新、撤回后仍能执行旧命令或卸载后迟到发布复活入口时断言失败。 */
test('导航撤回使旧命令和运行入口失效，同名重发不恢复旧回调', () => {
  const reports = []
  const sender = sectionPublisher(value => reports.push(value))
  let calls = 0
  /** 无参数、无返回值，累计实际执行次数。重复调用通过末尾断言识别。 */
  function run() { calls++ }
  const descriptor = section({
    actions: [{ id: 'launch', label: '查看', run }],
    localRuntime: () => ({ services: [], loaded: true, openRun: run }),
    refresh: run,
  })
  sender.publish(descriptor)
  sender.publish(descriptor)
  assert.equal(reports.length, 1)
  const first = reports[0]
  const local = first.localRuntime({ id: 'p', name: '项目', local_dir: '' })
  first.actions[0].run()
  sender.publish(null)
  sender.publish(descriptor)
  assert.equal(first.owns('monitor'), null)
  first.refresh()
  first.actions[0].run()
  local.openRun()
  const current = reports.at(-1)
  current.actions[0].run()
  sender.dispose()
  sender.dispose()
  current.actions[0].run()
  sender.publish(descriptor)
  assert.equal(sender.mounted(), false)
  assert.equal(calls, 2)
  assert.equal(reports.length, 4)
  assert.equal(reports.at(-1), null)
})

/** 无参数与返回值。坏描述保留上批数据、统计异常被当成完整零值或修改源对象污染现有页面时断言失败。 */
test('统计按快照隔离，缺表和非法计数都不能证明零实例', () => {
  const values = []
  const sender = sectionPublisher(value => values.push(value))
  const stats = new Map([['p', { total: 2, running: 2, bad: 1 }]])
  sender.publish(section({ projectStats: stats, projectStatsReady: true }))
  const original = values[0].projectStats
  assert.equal(values[0].projectStatsReady, true)
  sender.publish(section({ projectStats: stats, projectStatsReady: true }))
  assert.equal(values[1].projectStats, original)
  stats.get('p').bad = -1
  assert.equal(original.get('p').bad, 1)
  assert.equal(copyStats(stats), undefined)
  for (const invalid of [undefined, {}, new Map([['p', { total: 1, running: 2, bad: 0 }]])]) {
    sender.publish(section({ projectStats: invalid, projectStatsReady: true }))
    assert.equal(values.at(-1).projectStatsReady, false)
    assert.equal(values.at(-1).projectStats, undefined)
  }
  sender.publish(section({ projectStats: new Map(), projectStatsReady: true }))
  assert.equal(values.at(-1).projectStatsReady, true)
  sender.publish(section({ items: null }))
  assert.equal(values.at(-1), null)
})

/** 无参数与返回值。入口覆盖内置页或项目、循环吞掉有效入口、同标识多次出现均导致断言失败。 */
test('导航顺序容忍循环、缺失锚点和重复标识，保留项目归属', () => {
  const items = [
    { id: 'all' }, { id: 'project-id' }, { id: 'first', place: 'lead' },
    { id: 'a', after: 'b' }, { id: 'b', after: 'a' }, { id: 'self', after: 'self' },
    { id: 'child', after: 'main' }, { id: 'main' }, { id: 'unbound', after: 'missing' }, { id: 'child' },
  ]
  const result = sectionItems([section({ items })], new Set(['all', 'project-id']))
  assert.deepEqual(result.lead.map(item => item.id), ['first'])
  assert.deepEqual(result.ordered.map(item => item.id), ['main', 'child', 'unbound', 'a', 'b', 'self'])
})

/** 无参数，返回异步断言任务。解析失败不能阻塞后续贡献，异步命令失败不得自动重放或暴露异常内容。 */
test('坏分区不影响其他页面或本机运行，失败只提示一次', async () => {
  let attempts = 0
  let failures = 0
  /** 无参数，始终抛出内部错误，模拟未就绪的扩展。 */
  function unavailable() { throw new Error('扩展内部错误') }
  /** 无参数和返回值，只统计错误次数。收到内部异常对象说明越过了展示边界。 */
  function failed(...args) {
    assert.equal(args.length, 0)
    failures++
  }
  const bad = section({ owns: unavailable, localRuntime: unavailable })
  const good = section({ localRuntime: () => ({
    services: [], loaded: true,
    openRun: async () => { attempts++; unavailable() },
  }) })
  assert.equal(sectionOwner([bad, good], 'monitor').section, good)
  assert.equal(sectionOwner([bad], 'monitor'), null)
  const runtime = localSection([bad, good], { id: 'p', name: '项目', local_dir: '' }, failed)
  runtime.openRun()
  invokeSection(unavailable, failed)
  await Promise.resolve()
  assert.equal(attempts, 1)
  assert.equal(failures, 2)
})

/** 无参数及返回值。未知与停止混淆、计数越界或不兼容旧贡献者时断言失败。 */
test('运行计数独立保留停止与未知，运行与探活失败可重叠', () => {
  const old = { total: 1, running: 0, bad: 0 }
  const summary = { total: 3, running: 1, stopped: 1, unknown: 1, bad: 2 }
  const stats = new Map([['old', old], ['new', summary]])
  const snapshot = copyStats(stats)
  assert.deepEqual(snapshot.get('old'), old)
  assert.deepEqual(snapshot.get('new'), summary)
  summary.unknown++
  assert.equal(snapshot.get('new').unknown, 1)
  assert.equal(copyStats(stats), undefined)
})
