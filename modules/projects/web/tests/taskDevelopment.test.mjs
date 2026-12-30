/** 研发选择和回执的纯数据用例，不依赖本机仓库、编辑器或平台账号。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { taskLinkQuery } from '../src/taskLinkQuery.ts'
import { validLinkedTasks, developmentEventKey, focusedDevelopment, activeDevelopment, developmentKey, developmentTarget, selectDevelopment } from '../src/taskDevelopmentRefs.ts'
import { confirmedTask } from '../src/taskDraftVault.ts'

/** 无参数、无返回值。平台改名重复创建、手工覆盖稳定标识或危险地址成为链接时断言失败。 */
test('同一平台对象更新页面，手工链接不降级已确认身份', () => {
  const id = '12490012-4500-8123-8011-0123456789ab'
  const url = 'https://git.example/o/r/pull/1'
  const plain = developmentKey('review', url)
  const first = developmentKey('review', url, id)
  const last = developmentKey('review', 'https://git.example/o/new/pull/1', id)
  assert.deepEqual(selectDevelopment([plain], first), [first])
  assert.deepEqual(selectDevelopment([first], plain), [first])
  assert.deepEqual(selectDevelopment([first], last), [last])
  assert.equal(developmentTarget(first).href, url)
  assert.equal(developmentTarget('ci:javascript:alert(1)').href, undefined)
  assert.throws(() => developmentKey('ci', url + '?token=secret'))
  assert.throws(() => developmentKey('commit', 'ffff123'))
  assert.throws(() => developmentKey('branch', '../outside'))
})

/** 无参数、无返回值。新增或解除研发关联未得到明确回执时不得删除草稿。 */
test('研发草稿比较有效目标，忽略已解除目标的历史版本', () => {
  const key = developmentKey('branch', 'feat/one')
  const draft = { scope: 'work', operation_id: 'op', project_id: 'p', input: { development_edit: [key] } }
  const receipt = { scope: 'work', operation_id: 'op', task: { id: 't', project_id: 'p', work: {} } }
  assert.throws(() => confirmedTask(draft, receipt))
  receipt.task.work.development = { a: { version: 3, value: key }, b: { version: 2 } }
  assert.deepEqual(activeDevelopment(receipt.task.work), [key])
  assert.equal(confirmedTask(draft, receipt).id, 't')
  draft.input.development_edit = []
  assert.throws(() => confirmedTask(draft, receipt))
  receipt.task.work.development.a = { version: 4 }
  assert.equal(confirmedTask(draft, receipt).id, 't')
})


/** 无参数、无返回值。导航只接受所属任务与完整关联键，不能将原始网页或其他任务的关联当作定位参数。 */
test('研发关联导航只认完整身份', () => {
  const identity = '12490012-4500-8123-8011-0123456789ab'
  const digest = 'a'.repeat(64)
  assert.equal(developmentEventKey('t:ci:' + identity, 't'), 'ci:' + identity)
  assert.equal(developmentEventKey('t:branch:' + digest, 't'), 'branch:' + digest)
  for (const event of [
    'other:ci:' + identity, 't:branch:' + identity, 't:ci:' + identity + ':open',
    't:review:https://git.example/o/r/pull/1', 't:commit:' + digest.slice(8), 't:run:' + digest,
  ]) assert.equal(developmentEventKey(event, 't'), '')
})

/** 无参数、无返回值。解除后、草稿过期或平台对象错位时不能把高亮转移给另一条同名关联。 */
test('聚焦保留草稿必须同时核对标识版本和当前选择', () => {
  const id = '12490012-4500-8123-8011-0123456789ab'
  const key = 'review:' + id
  const value = developmentKey('review', 'https://git.example/o/r/pull/1', id)
  const focus = { seq: 7, task: 't', key, version: 1 }
  const work = { development: { [key]: { version: 1, value } } }
  assert.equal(focusedDevelopment(focus, work, [value]), value)
  assert.equal(focusedDevelopment(focus, work, []), '')
  assert.equal(focusedDevelopment({ ...focus, version: 3 }, work, [value]), '')
  assert.equal(focusedDevelopment(focus, { development: { [key]: { version: 2 } } }, [value]), '')
  const changed = value.replace(id, id.slice(0, -1) + 'c')
  assert.equal(focusedDevelopment(focus, { development: { [key]: { version: 1, value: changed } } }, [changed]), '')
})

/** 无参数、无返回值。超大编号被舍入或账号、查询参数进入反查请求时断言失败。 */
test('任务反查只接受精确对象编号与干净的手工地址', () => {
  const source = 'a'.repeat(64)
  const target = { kind: 'ci', source, page: 'https://git.example/o/r/actions/runs/123', object: '9007199254740993' }
  assert.equal(taskLinkQuery(target).object_id, target.object)
  for (const object of [Number(target.object), '01', '0', '9223372036854775808']) {
    assert.equal(taskLinkQuery({ ...target, object }), undefined)
  }
  assert.equal(taskLinkQuery({ ...target, source: '' }), undefined)
  for (const page of [target.page + '?token=test', 'https://name:pass@git.example/o/r', target.page + '#x']) {
    assert.equal(taskLinkQuery({ ...target, page }).page, '')
    assert.equal(taskLinkQuery({ ...target, page, object: undefined }), undefined)
  }
})

/** 无参数、无返回值。错误类别、重复任务、错位游标或未核对的身份被允许跳转时断言失败。 */
test('翻页和返回首页都必须保持任务反查范围', () => {
  const scope = 'b'.repeat(64)
  const tasks = Array.from({ length: 20 }, (_, i) => ({
    id: 'task-' + (10 + i), number: i + 1, title: '同名任务', key: 'review:' + 'a'.repeat(64), manual: true,
  }))
  const page = { tasks, scope, platform: false, manual: true, next: tasks.at(-1).id }
  assert.ok(validLinkedTasks(page, 'review', '', ''))
  assert.ok(validLinkedTasks(page, 'review', scope, ''))
  assert.equal(validLinkedTasks(page, 'ci', scope, ''), false)
  assert.equal(validLinkedTasks(page, 'review', 'c'.repeat(64), ''), false)
  assert.equal(validLinkedTasks(page, 'review', scope, tasks[0].id), false)
  for (const change of [{ next: 'task-99' }, { tasks: [tasks[0], tasks[0]], next: undefined }, { manual: false, platform: true }]) {
    assert.equal(validLinkedTasks({ ...page, ...change }, 'review', scope, ''), false)
  }
})
