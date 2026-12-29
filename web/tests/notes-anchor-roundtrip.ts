/**
 * 使用编辑器实际依赖的 Markdown 管理器验证正文往返。无浏览器、网络或真实工作台数据依赖。
 * 由测试打包器以 web/node_modules 解析编辑器依赖，失败时断言给出丢失的段落或标识。
 */
import assert from 'node:assert/strict'
import { StarterKit } from '@tiptap/starter-kit'
import { MarkdownManager } from '@tiptap/markdown'
import { AnchorBlock, copyAnchorID } from '../../modules/notes/web/src/anchorNode'

const manager = new MarkdownManager({ extensions: [StarterKit, AnchorBlock] })
const first = '<!-- notes-anchor:v1:anc_12345678 -->'
const end = '<!-- notes-end:v1:anc_12345678 -->'
const example = '<!-- notes-anchor:v1:anc_example01 -->'
const md = [first, '第一行', '- 第一项\n- 第二项', '~~~html\n' + example + '\n~~~', '闪记尾段', end, '下一段'].join('\n\n')
const parsed = manager.parse(md)
assert.equal(parsed.content?.[0].type, 'noteAnchor')
assert.equal(parsed.content?.[0].attrs?.anchor, 'anc_12345678')
assert.equal(parsed.content?.[0].content?.[1].type, 'bulletList')
assert.equal(parsed.content?.[0].content?.[2].type, 'codeBlock')
assert.equal(parsed.content?.[1].type, 'paragraph')
const restored = manager.serialize(parsed)
for (const value of [first, end, '第一行', '第一项', '第二项', example, '闪记尾段', '下一段'])
  assert.ok(restored.includes(value), value)
assert.deepEqual(manager.parse(restored), parsed)
assert.notEqual(copyAnchorID(), copyAnchorID())
assert.equal(manager.parse(first + '\n旧版正文\n\n其他段落').content?.[1].type, 'paragraph')
