/** 只使用人工构造的数字摘要验证编辑边界，不读取项目库、设备流水或任何其他业务模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { applyRisk, retainedRisk } from '../src/reportRiskDraft.ts'

const old = { revision: 'before', candidate: '进入 3 次，退出 1 次。' }
const fresh = { revision: 'after', candidate: '进入 4 次，退出 2 次。' }

/** 无参数和返回值。重读后原句仍在时必须只替换该句，人工处置、换行或缩进丢失则断言失败。 */
test('重新采纳保留原摘要前后的人工处置', () => {
  const text = applyRisk('  已安排值班', undefined, old) + '\n跟进人已确认'
  assert.equal(retainedRisk(text, old), old)
  assert.equal(applyRisk(text, old, fresh), '  已安排值班\n- 进入 4 次，退出 2 次。\n跟进人已确认')
  assert.equal(applyRisk(text, old, { ...old, revision: 'another' }), text)
})

/** 无参数和返回值。用户改写过的数字不能继续标为自动核对的事实，恢复原句时仍需核对旧版本。 */
test('改写摘要后只追加新证据，撤销编辑后恢复核对', () => {
  const text = applyRisk('', undefined, old)
  const edited = text.replace('3 次', '至少 2 次')
  assert.equal(retainedRisk(edited, old), undefined)
  assert.equal(applyRisk(edited, old, fresh), edited + '\n- ' + fresh.candidate)
  assert.equal(retainedRisk(text, old)?.revision, old.revision)
  assert.equal(retainedRisk(text, undefined), undefined)
  assert.equal(applyRisk(text, undefined, old), text)
})
