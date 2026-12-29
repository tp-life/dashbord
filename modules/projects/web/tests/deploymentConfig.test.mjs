/** 项目侧只测试本地发布配置协议。模拟宿主身份和 HTTP 回执，无需加载部署模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { deploymentConfigHandlers } from '../src/deploymentConfig.ts'

/** 无参数，异步断言调用者身份不可伪造且无版本不能保存。意外发出网络请求或错误类型不符时失败。 */
test('表单中的身份无效，只有宿主确认的部署调用者可以读写配置', async () => {
  /** 无参数，无返回值。拒绝路径不得调用任何 HTTP 接口，否则直接失败。 */
  const denied = deploymentConfigHandlers(() => assert.fail('不应发送请求'))
  const deploy = { callerId: 'deploy' }
  const other = { callerId: 'other' }
  await assert.rejects(denied.list(deploy, other), /无权读取/)
  await assert.rejects(denied.save({ ...deploy, operation: 'create', draft: {} }, other), /无权修改/)
  await assert.rejects(denied.save({ operation: 'update', draft: { id: 'p' } }, deploy), /缺少项目版本/)
  await assert.rejects(denied.save({ operation: 'unknown', draft: { id: 'p', updated_at: 'v1' } }, deploy), /缺少项目版本/)
})

/** 无参数，异步验证原始版本、请求方法和编码。冲突后额外读取、覆盖或重试时断言失败。 */
test('按初始标识与版本提交一次，项目冲突原样交给编辑器', async () => {
  const calls = []
  const caller = { callerId: 'deploy' }
  const draft = { id: 'app/a', updated_at: 'v1' }
  /** 接收 path（字符串）和 init（请求选项），记录调用并返回模拟响应，更新操作模拟版本冲突。 */
  const handlers = deploymentConfigHandlers(async (path, init) => {
    calls.push([path, init])
    if (init?.method === 'PUT') throw new Error('项目已变化')
    return init ? draft : [draft]
  })
  assert.deepEqual(await handlers.list({}, caller), [draft])
  assert.equal(await handlers.save({ operation: 'create', draft: {} }, caller), draft)
  await assert.rejects(handlers.save({ operation: 'update', draft }, caller), /项目已变化/)
  const base = '/api/projects-hub/deployment/v1'
  assert.deepEqual(calls, [
    [base, undefined],
    [base, { method: 'POST', body: '{}' }],
    [base + '/app%2Fa', { method: 'PUT', body: JSON.stringify(draft) }],
  ])
})
