/** 仅使用项目内的展示协议和草稿回执，无需浏览器、宿主服务和其他业务模块。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { appendTaskTemplate, taskTypeLabel, taskTypes } from '../src/taskTypes.ts'
import { confirmedTask } from '../src/taskDraftVault.ts'

/** 无参数和返回值。类型显示异常、旧内容丢失或重复插入模板时断言失败。 */
test('缺陷模板保留正文并只补齐尚未填写的栏目', () => {
  assert.deepEqual(Object.values(taskTypes), ['通用', '功能', '缺陷', '改进', '重构', '调研', '文档', '运维'])
  assert.equal(taskTypeLabel(), '通用')
  assert.equal(taskTypeLabel('constructor'), '未知类型')
  const original = '原始反馈\n复现步骤: 在移动端打开项目'
  const body = appendTaskTemplate('bug', original)
  assert.equal(body, original + '\n\n预期结果：\n\n实际结果：\n\n影响范围：')
  for (const kind of Object.keys(taskTypes)) {
    const next = appendTaskTemplate(kind, body)
    assert.ok(next.startsWith(body))
    assert.equal(appendTaskTemplate(kind, next), next)
  }
})

/** 无参数与返回值。旧回执丢失已明确提交的类型时，必须拒绝确认并让用户保留原草稿。 */
test('类型回执兼容旧通用任务并拒绝降格', () => {
  const draft = { scope: 's', operation_id: 'same', project_id: 'p', task_id: 't', input: { task_type: 'bug' } }
  const receipt = { scope: 's', operation_id: 'same', task: { project_id: 'p', id: 't' } }
  assert.throws(() => confirmedTask(draft, receipt))
  assert.equal(confirmedTask({ ...draft, input: { task_type: 'general' } }, receipt).id, 't')
  assert.equal(confirmedTask(draft, { ...receipt, task: { ...receipt.task, task_type: 'bug' } }).id, 't')
})
