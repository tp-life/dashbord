/** 仅使用本模块的键位规则与最小键盘样本，不挂载浏览器、宿主或外部模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedShortcuts, conflictingKeys, quickTaskEnter, shortcutAction, shortcutKey, switchMatches, switchWindow } from '../src/projectShortcuts.ts'

/** 无参数或返回值。验证偏好表完整性先于分派，损坏的动作表不得提交，跨设备碰撞仍允许修正。 */
test('快捷键拒绝未知、重复、缺失的动作和错误的编辑基线', () => {
  const items = ['search', 'task', 'switch', 'changes', 'branches', 'scripts', 'previous', 'next', 'help']
    .map((id, i) => ({ id, label: id, key: 'x', default_key: 'abcdefghi'[i] }))
  const table = { items, pending: false, revisions: {} }
  assert.equal(checkedShortcuts(table), table)
  for (const patch of [{ id: 'execute' }, { id: 'help' }, { key: 'Enter' }, { default_key: '' }, { label: null }]) {
    assert.throws(() => checkedShortcuts({ ...table, items: [{ ...items[0], ...patch }, ...items.slice(1)] }))
  }
  assert.throws(() => checkedShortcuts({ ...table, items: items.slice(1) }))
  assert.throws(() => checkedShortcuts({ ...table, revisions: { task: 1 } }))
})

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

/** 无参数或返回值。选择跳到目录末尾时仍须限制挂载数，原项目被移除或目录为空时只能从首页重选。 */
test('快速切换的结果页始终包住原选择并限制为六十项', () => {
  assert.deepEqual(switchWindow(0, -1), { start: 0, end: 0 })
  assert.deepEqual(switchWindow(10000, -1), { start: 0, end: 60 })
  assert.deepEqual(switchWindow(10000, 9999), { start: 9960, end: 10000 })
  for (const index of [0, 59, 60, 61, 999, 1000]) {
    const { start, end } = switchWindow(1001, index)
    assert.ok(start <= index && end > index && end - start <= 60 && end <= 1001)
  }
})

/** 无参数或返回值。输入法确认、系统组合键及重复回车在项目和全部任务两个入口都不能构成创建意图。 */
test('快速添加只接受独立的普通回车', () => {
  assert.ok(quickTaskEnter({ key: 'Enter' }))
  for (const patch of [{ isComposing: true }, { keyCode: 229 }, { repeat: true }, { defaultPrevented: true },
    { ctrlKey: true }, { shiftKey: true }, { altKey: true }, { metaKey: true }, { key: 'Tab' }]) {
    assert.equal(quickTaskEnter({ key: 'Enter', ...patch }), false)
  }
})
