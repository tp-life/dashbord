/** 宿主环境提示仅核对固定文字，不访问本机工具、浏览器平台或外部安装地址。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { environmentHint, environmentHost } from '../src/environmentHints.ts'

/** 无参数和返回值。检查宿主与浏览器系统不同、旧版缺少系统信息及非缺失项误导安装的情况，提示不符即失败。 */
test('按宿主区分 PATH 缺失、跳过探测和版本要求', () => {
  const missing = { state: 'missing', reason: 'path' }
  assert.equal(environmentHost('darwin'), 'macOS')
  assert.match(environmentHint(missing, 'darwin'), /访达/)
  assert.equal(environmentHost('linux'), 'Linux')
  assert.match(environmentHint(missing, 'linux'), /服务账户/)
  assert.equal(environmentHost(), '当前宿主')
  assert.match(environmentHint(missing), /PATH/)
  assert.equal(environmentHint({ state: 'ready' }), '')
  assert.match(environmentHint({ state: 'mismatch' }), /切换版本/)
  for (const [reason, phrase] of [['launcher', '安装提示'], ['probe', '超时'], ['range', '版本约束'], ['unverified', '未执行']]) {
    const text = environmentHint({ state: 'unknown', reason }, 'linux')
    assert.ok(text.includes(phrase))
    assert.doesNotMatch(text, /未找到|请安装/)
  }
})
