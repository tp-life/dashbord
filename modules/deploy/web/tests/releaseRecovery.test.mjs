/** 本机发布流水兼容旧记录并过滤未受信任的目标输出。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { recoveryRows } from '../src/releaseRecovery.ts'

/** 无参数、无返回值。版本切回且启动完成仍可探活失败，若显示整次成功则断言失败。 */
test('原发布故障和回滚探活分别显示', () => {
  assert.deepEqual(recoveryRows({
    health: 'failed', pointer: 'verified', activation: 'completed', failure: 'caddy', proxy: 'reloaded', log: 'private',
  }), [
    ['失败阶段', '应用代理配置'], ['代理', '已还原并重新加载'], ['回滚版本指向', '已核对'],
    ['回滚激活步骤', '已完成'], ['回滚后检查', '探活未通过'],
  ])
})

/** 无参数、无返回值。文件恢复后重载失败时仍需人工确认，误报代理已恢复则断言失败。 */
test('代理文件与运行状态分别核实', () => {
  assert.deepEqual(recoveryRows({ proxy: 'files_only' }), [['代理', '文件已还原，原配置是否生效待核实']])
})

/** 无参数、无返回值。旧记录不得虚构恢复结果，非法值不得回显或保留误导性片段，否则断言失败。 */
test('旧版和异常恢复记录', () => {
  assert.deepEqual(recoveryRows(undefined), [])
  for (const health of ['constructor', 'private', null, 1]) {
    assert.deepEqual(recoveryRows({ pointer: 'verified', health }), [['恢复记录', '格式无法核实，请检查目标状态']])
  }
})

/** 无参数、无返回值。共享文件还原不能推断业务目录也已恢复，未知目录结论必须拒绝展示。 */
test('共享文件恢复与目录核对分别展示', () => {
  assert.deepEqual(recoveryRows({ shared_files: 'restored', shared_directory: 'unverified' }), [
    ['显式替换的共享文件', '已恢复'], ['共享目录重置', '请核对目录数据与备份'],
  ])
  assert.deepEqual(recoveryRows({ shared_directory: 'restored' }), [['恢复记录', '格式无法核实，请检查目标状态']])
})
