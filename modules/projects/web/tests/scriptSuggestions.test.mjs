/** 运行建议协议只测试项目自身的消息映射，测试不读取其他模块实现或真实命令。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { scriptSuggestions } from '../src/scriptSuggestions.ts'

/** 无参数，异步验证宿主身份、查询范围和字段筛选，无返回值，越权读取或泄露额外字段时失败。 */
test('本机运行只收到所选项目的建议，未授权请求不会触发读取', async () => {
  let calls = 0
  /** 接收 id（字符串），返回含模拟私密字段的列表，项目标识不符时失败。 */
  const list = scriptSuggestions(async (id) => {
    calls++
    assert.equal(id, 'p')
    return {
      scripts: [{ id: 's', command: 'make dev', env: 'secret' }],
      run_targets: [{ label: 'dev', command: './app', private: 'secret' }],
      custom: ['secret'], runs: ['secret'],
    }
  })
  const local = { callerId: 'local' }
  await assert.rejects(list({ ...local, project_id: 'p' }, { callerId: 'other' }), /无权/)
  await assert.rejects(list({ project_id: ' ' }, local), /缺少/)
  assert.equal(calls, 0)
  const result = await list({ project_id: 'p' }, local)
  assert.equal(result.scripts[0].command, 'make dev')
  assert.equal(result.run_targets[0].command, './app')
  assert.equal(JSON.stringify(result).includes('secret'), false)
  assert.equal(calls, 1)
})
