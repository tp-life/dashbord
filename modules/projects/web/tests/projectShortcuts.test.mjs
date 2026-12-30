/** 仅使用本模块的键位规则与最小键盘样本，不挂载浏览器、宿主或外部模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { conflictingKeys, shortcutAction, shortcutKey, switchMatches } from '../src/projectShortcuts.ts'

/** 无参数和返回值。组合输入、宿主按键、长按及原生确认进入项目快捷键时失败。 */
test('输入法与浏览器保留按键不会触发项目命令', () => {
  for (const extra of [{ ctrlKey: true }, { altKey: true }, { metaKey: true }, { shiftKey: true }, { repeat: true },
    { isComposing: true }, { keyCode: 229 }, { defaultPrevented: true }]) {
    assert.equal(shortcutKey({ key: 'k', ...extra }), '')
  }
  for (const key of ['Enter', 'Escape', 'ArrowDown', 'Tab', '中', 'Dead', ' ']) assert.equal(shortcutKey({ key }), '')
  assert.equal(shortcutKey({ key: '?', shiftKey: true }), '?')
  assert.equal(shortcutKey({ key: 'N' }), 'n')
})

/** 无参数和返回值。两端离线占用同一键时不能按先后顺序执行，停用项和其他动作不受影响。 */
test('只分派没有冲突的非空单键', () => {
  const items = [{ id: 'next', key: 'x' }, { id: 'task', key: 'x' }, { id: 'help', key: '' }, { id: 'previous', key: '' }, { id: 'search', key: '/' }]
  assert.deepEqual([...conflictingKeys(items)], ['x'])
  assert.equal(shortcutAction(items, 'x'), undefined)
  assert.equal(shortcutAction(items, ''), undefined)
  assert.equal(shortcutAction(items, '/'), 'search')
})

/** 无参数和返回值。快速切换不得暴露归档项目或通过本机路径匹配，短名可区分重名。 */
test('快速切换仅检索在用项目的名称、短名和标签', () => {
  const a = { name: '接口', slug: 'Core', tags: ['研发'], local_dir: '/private' }
  const b = { ...a, slug: 'edge' }
  const rows = [a, b, { ...a, archived: true }]
  assert.deepEqual(switchMatches(rows, ' 研发 CORE '), [a])
  assert.deepEqual(switchMatches(rows, '接口'), [a, b])
  assert.deepEqual(switchMatches(rows, 'private'), [])
})
