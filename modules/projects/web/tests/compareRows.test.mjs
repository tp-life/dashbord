/** 只读差异的方向、行号与换行标记。使用本地样本文本，不调用真实仓库。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { compareRows } from '../src/compareRows.ts'

const patch = '@@ -2,3 +4,2 @@\n keep\n-first\n-second\n\\ No newline at end of file\n+replacement\n@@ -11,0 +20,1 @@\n+next\n'

/** 无输入或返回值。双栏不得将删除行跨到下一个块，缺换行标记只归属原始行。 */
test('双栏按改动区配对且保留左右行号', () => {
  const rows = compareRows(patch, true)
  assert.deepEqual(rows.map(row => [row.left?.no, row.right?.no]), [
    [undefined, undefined], [2, 4], [3, 5], [4, undefined], [undefined, undefined], [undefined, 20],
  ])
  assert.equal(rows[3].left.noNewline, true)
  assert.equal(rows[2].right.noNewline, undefined)
})

/** 无输入或返回值。统一视图不能合并删除和新增，末尾换行不能产生额外空行或定位号。 */
test('统一视图按原顺序显示，截断后不补全行号', () => {
  const rows = compareRows(patch, false)
  assert.equal(rows.length, 7)
  assert.equal(rows[2].left.text, 'first')
  assert.equal(rows[3].left.noNewline, true)
  assert.equal(rows[4].right.no, 5)
  assert.equal(compareRows('@@ -1,5 +1,5 @@\n-only\n', true).length, 2)
})
