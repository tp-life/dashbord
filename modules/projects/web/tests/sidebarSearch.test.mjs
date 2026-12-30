/** 侧栏本地查找不依赖宿主与其他模块，用完整目录模拟重复名称和归档。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { sidebarMatches } from '../src/sidebarSearch.ts'

/** 无参数与返回值。路径和仓库凭据参与匹配、同名项目相互覆盖或多词条件被放宽时断言失败。 */
test('搜索保留同名身份及归档标记，只匹配名称、短名与标签', () => {
  const a = { id: 'a', name: '工作', slug: 'api', tags: ['Go'], local_dir: '/private', github_repo: 'hidden' }
  const b = { ...a, id: 'b', archived: true, slug: 'old' }
  const c = { ...a, id: 'c', pinned: true, tags: ['Web'], slug: 'web' }
  const all = [b, a, c]
  assert.deepEqual(sidebarMatches(all, '工作'), [c, a, b])
  assert.deepEqual(sidebarMatches(all, 'API go'), [a])
  assert.deepEqual(sidebarMatches(all, 'private'), [])
  assert.deepEqual(sidebarMatches(all, 'hidden'), [])
  assert.deepEqual(sidebarMatches(all, '  '), [])
})
