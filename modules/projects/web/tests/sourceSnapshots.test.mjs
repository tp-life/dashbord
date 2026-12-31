/** 源码与差异快照的响应错位回归。纯内存构造，不访问工作树、编辑器或阅读扩展。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { compareViewMatches, sourcePageMatches } from '../src/sourceSnapshots.ts'

const head = 'a'.repeat(40)
const workspace = 'original'

/** 无参数及返回值。只有根页面可以建立新基线，目录替换、分页错位、错误模式或来源缺行被接受时失败。 */
test('源码的文件历史和逐行来源必须来自原工作树和同一次分页', () => {
  const root = { path: '', mode: 'browse', head: '', skip: 0 }
  const first = { ...root, head, workspace }
  assert.ok(sourcePageMatches(root, first))
  assert.ok(sourcePageMatches(root, { ...first, head: 'a'.repeat(64) }))
  assert.equal(sourcePageMatches(root, { ...first, head: head.slice(0, 7) }), false)
  assert.equal(sourcePageMatches({ ...root, workspace }, first), false)
  assert.equal(sourcePageMatches(root, { ...first, workspace: undefined }), false)
  const location = { ...first, path: 'dir/[sample]', mode: 'blame', skip: 200 }
  const response = { ...location, entry: { name: location.path }, lines: ['one'], origins: [{ sha: head }] }
  assert.ok(sourcePageMatches(location, response))
  const selected = { ...location, object: '1'.repeat(40) }
  assert.equal(sourcePageMatches(selected, response), false)
  assert.equal(sourcePageMatches(selected, { ...response, entry: { name: location.path, object: '2'.repeat(40) } }), false)
  assert.ok(sourcePageMatches(selected, { ...response, entry: { name: location.path, object: selected.object } }))
  for (const patch of [{ workspace: 'new' }, { head: 'b'.repeat(40) }, { mode: 'history' }, { skip: 0 },
    { entry: { name: 'other' } }, { path: 'other' }, { origins: [] }]) {
    assert.equal(sourcePageMatches(location, { ...response, ...patch }), false)
  }
  const history = { ...location, mode: 'history', skip: 0 }
  assert.ok(sourcePageMatches(history, { ...history, entry: response.entry }))
  assert.equal(sourcePageMatches({ ...history, workspace: undefined }, { ...history, entry: response.entry }), false)
})

/** 无参数与返回值。提交侧大小可以延后读取，工作树侧不能以同名文件替换原对象。任一错位详情通过时断言失败。 */
test('比较详情核对对象号、文件大小和工作树修改时间', () => {
  const left = { mode: '100644', object: '1'.repeat(40), size: 0 }
  const right = { mode: '100644', size: 32, modified: 123 }
  const item = { path: 'sample', status: 'M', left, right }
  const view = { workspace, base: head, target: 'worktree', version: 'v1' }
  /** 输入 detail（两侧详情对象）与 original（可选原始清单条目），返回能否显示该响应，无异常。 */
  function accepts(detail, original = item) {
    return compareViewMatches({ kind: 'commit', ref: head }, { kind: 'worktree', ref: '' }, item.path,
      { ...view, items: [original] }, { ...view, detail })
  }
  assert.ok(accepts({ ...item, left: { ...left, size: 64 } }))
  assert.equal(accepts({ ...item, left: { ...left, object: '2'.repeat(40) } }), false)
  assert.equal(accepts({ ...item, right: { ...right, size: 0 } }), false)
  assert.equal(accepts({ ...item, right: { ...right, modified: 124 } }), false)
  // 缺失的一侧由清单的零对象转换为空对象，正常的新增和删除仍须可读。
  const added = { ...item, status: 'A', left: { mode: '000000', object: '0'.repeat(40) } }
  assert.ok(accepts({ ...added, left: { mode: '000000' } }, added))
})

/** 无参数及返回值。比较不能使用错误方向、错位文件、其他清单或其他目录的同名文件，工作树与索引不可混用。 */
test('比较详情同时匹配方向、两侧版本、工作树和清单中的文件模式', () => {
  const base = { kind: 'commit', ref: 'HEAD' }
  const target = { kind: 'worktree', ref: '' }
  const item = { path: 'sample', status: 'M', left: { mode: '100644' }, right: { mode: '100755' } }
  const inventory = { workspace, base: head, target: 'worktree', version: 'v1', items: [item] }
  const reply = { ...inventory, items: undefined, detail: item }
  assert.ok(compareViewMatches(base, target, '', undefined, inventory))
  assert.equal(compareViewMatches(base, target, '', undefined, { ...inventory, workspace: '' }), false)
  assert.equal(compareViewMatches(base, target, '', undefined, { ...inventory, items: [{ ...item, right: null }] }), false)
  assert.ok(compareViewMatches(base, target, item.path, inventory, reply))
  assert.equal(compareViewMatches(target, base, item.path, inventory, reply), false)
  assert.equal(compareViewMatches({ ...base, ref: 'b'.repeat(40) }, target, '', undefined, inventory), false)
  assert.equal(compareViewMatches(base, target, '', undefined, reply), false)
  for (const patch of [{ workspace: 'new' }, { base: 'b'.repeat(40) }, { target: 'index' }, { version: 'v2' },
    { detail: { ...item, status: 'A' } }, { detail: { ...item, path: 'other' } }, { detail: { ...item, left: item.right } }]) {
    assert.equal(compareViewMatches(base, target, item.path, inventory, { ...reply, ...patch }), false)
  }
})
