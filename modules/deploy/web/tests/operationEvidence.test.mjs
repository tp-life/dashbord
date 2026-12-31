/** 部署页确认和回执核对只使用合成的设备时钟与公开标识，不需要真实主机和计时器。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { copyResult, remainingPermit, sameTarget } from '../src/operationEvidence.ts'

/** 无参数和返回值。客户端与设备时钟相差多年，休眠、回拨或网络等待延长许可时失败。 */
test('按设备相对期限扣除等待和休眠，过期不能提交', () => {
  const sampled = '2026-12-31T12:00:00Z'
  const deadline = '2026-12-31T12:02:00Z'
  const start = { wall: 1000, monotonic: 20 }
  assert.equal(remainingPermit(sampled, deadline, start, { wall: 2000, monotonic: 3020 }), 117000)
  assert.equal(remainingPermit(sampled, deadline, start, { wall: 121000, monotonic: 3020 }), 0)
  assert.equal(remainingPermit(sampled, deadline, start, { wall: 999, monotonic: 21 }), 0)
  assert.equal(remainingPermit(sampled, undefined, start, start), 0)
  assert.equal(remainingPermit(sampled, '2027-01-01T12:00:00Z', start, start), 0)
})

/** 无参数和返回值。实例时间不变时仍须识别连接和环境变化，运行指标刷新不应影响选择。 */
test('环境、版本及连接路径变化撤下旧选择', () => {
  const dep = { id: 'one', host_id: 'host', route_key: 'old', updated_at: 'time', project_id: 'project' }
  assert.ok(sameTarget(dep, { ...dep, runtime_status: 'running' }))
  for (const field of ['route_key', 'host_address', 'current_release', 'service_name', 'environment_risk', 'environment_name']) {
    assert.equal(sameTarget(dep, { ...dep, [field]: 'changed' }), false)
  }
})

/** 无参数和返回值。旧草稿、错实例、错回执及缺失同步状态均不得确认保存成功。 */
test('复制结果只能推进当前草稿对应的版本', () => {
  const draft = '2026-12-31T12:00:00.000001Z'
  const updated_at = '2026-12-31T12:00:00.000002Z'
  const receipt = { deployment_id: 'one', revision: 'r', draft, updated_at, sync_pending: false }
  assert.deepEqual(copyResult(receipt, 'one', draft, 'r'), { updated_at, sync_pending: false })
  for (const change of [{ deployment_id: 'two' }, { revision: 'x' }, { draft: updated_at }, { updated_at: draft },
    { updated_at: 'invalid' }, { sync_pending: undefined }]) {
    assert.throws(() => copyResult({ ...receipt, ...change }, 'one', draft, 'r'))
  }
})
