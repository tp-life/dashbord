/** 计划浏览与项目组合在无宿主、无部署模块环境下的纯投影约束。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { agendaDelay, agendaDue, agendaKey, agendaPath, agendaSession } from '../src/agendaModel.ts'
import { portfolio } from '../src/projectList.ts'

/** 无参数和返回值。跨时区日期、唤醒时间或任务与里程碑定位冲突时断言失败。 */
test('以工作区时间展示和更新，任务与里程碑使用不同标识', () => {
  const item = { project_id: 'p', id: '1', kind: 'task', due_at: '2026-12-30T00:30:00+08:00' }
  const page = { items: [item], observed_at: '2026-12-30T00:29:00+08:00', tomorrow: '2026-12-31T00:00:00+08:00' }
  assert.equal(agendaDue(item), '2026-12-30 00:30')
  assert.equal(agendaDelay(page), 60500)
  assert.notEqual(agendaKey(item), agendaKey({ ...item, kind: 'milestone' }))
  assert.equal(agendaDelay({ ...page, items: [{ ...item, status: 'done' }] }), agendaDelay({ ...page, items: [] }))
  assert.equal(agendaDelay({ ...page, observed_at: '' }), null)
})

/** 无参数和返回值。会话相互污染、项目标识未编码或最近动态误带页面条件时断言失败。 */
test('每个入口独立保存浏览条件，预览不复用正文筛选', () => {
  const today = agendaSession()
  today.filter.project = 'a&b'
  today.filter.page = 2
  assert.match(agendaPath('today', today.filter), /page=2&state=open&project_id=a%26b$/)
  assert.equal(agendaSession().filter.page, 0)
  assert.match(agendaPath('recent', today.filter), /view=recent&preview=1$/)
})

/** 无参数和返回值。选择未分组时不能混入过期、归档或尚未取得归属的项目，否则断言失败。 */
test('组合只统计版本一致的活动项目，已解散组回到未分组', () => {
  const list = ['a', 'b', 'c', 'd', 'e'].map(id => ({ id, updated_at: 'v1', archived: id === 'd' }))
  const directory = { loaded: true, error: '', labels: new Map([['g', '工作'], ['old', '已解散的原组']]), groups: new Map([['g', {}]]),
    members: new Map([['a', { group_id: 'g', updated_at: 'v1' }], ['b', { group_id: 'old', updated_at: 'v1' }],
      ['c', { group_id: 'g', updated_at: 'v2' }]]) }
  const result = portfolio(list, directory)
  assert.equal(result.total, 4)
  assert.equal(result.unknown, 2)
  assert.deepEqual(result.groups.map(item => item.id).sort(), ['', 'g'])
})
