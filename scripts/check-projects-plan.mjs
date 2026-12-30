/** 核对项目方案的决策、阶段和本地引用。仅检查文档结构，不更改验收状态，也不访问外部站点。 */
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const base = fileURLToPath(new URL('../docs/plans/', import.meta.url))
const files = readdirSync(base).filter(name => /^projects-v2-.*\.md$/.test(name))
const documents = new Map()
const headings = new Map()

/** 接收绝对路径 path（字符串），返回缓存的文档文本。缺失或不可读时抛出文件错误。 */
function read(path) {
  if (!documents.has(path)) documents.set(path, readFileSync(path, 'utf8'))
  return documents.get(path)
}

/** 接收 Markdown 文件路径 path（字符串），返回本仓库标题的锚点集合。读取错误向上传递。
 * 同名标题按出现顺序加后缀，保留中文、字母、数字、横线及下划线。 */
function anchors(path) {
  if (headings.has(path)) return headings.get(path)
  const names = new Set()
  for (const [, title] of read(path).matchAll(/^#+ (.+)$/gm)) {
    const slug = title.trim().toLowerCase().replace(/[^\p{L}\p{N}_ -]/gu, '').replaceAll(' ', '-')
    let id = slug
    for (let index = 1; names.has(id); index++) id = slug + '-' + index
    names.add(id)
  }
  headings.set(path, names)
  return names
}

const overview = read(join(base, 'projects-v2-overview.md'))
const progress = read(join(base, 'projects-v2-progress.md'))
const implementation = read(join(base, 'projects-v2-implementation.md'))
// 历史批次可以重复引用决策。只检查进度页首张验收表，避免后文补记掩盖表格缺项。
for (const text of [overview, progress.split('## Phase 9 逐项验收记录')[1]?.split('\n## ')[0]]) {
  assert.ok(text, '缺少决策索引或验收记录')
  // 一行必须给出决策编号及三个非空栏目，避免只留编号通过检查。支持单元格里转义的竖线。
  const rows = text.split('\n').filter(line => /^\| Q\d+ /.test(line))
  const ids = rows.map(line => {
    const cells = line.replaceAll('\\|', '｜').split('|').slice(1, -1).map(cell => cell.trim())
    assert.ok(cells.length === 4 && cells.every(Boolean), '决策或验收记录缺少栏目 ' + cells[0])
    return Number(cells[0].slice(1))
  })
  assert.deepEqual(ids, Array.from({ length: 77 }, (_, index) => index + 1), '决策编号缺失、重复或乱序')
}
const phases = implementation.split(/^### Phase /m).slice(1)
assert.equal(phases.length, 10, '应有十个实施阶段')
for (const [index, section] of phases.entries()) {
  const phase = section.split('\n## ')[0]
  assert.ok(phase.startsWith(index + ' · '), '阶段编号错误 ' + index)
  assert.match(phase, /^- \[[ x]\] .+/m, '缺少阶段验收项 ' + index)
  for (const label of ['退出条件', '回退']) {
    assert.ok(phase.split('\n').some(line => line.startsWith('- **' + label + '**') && line.slice(label.length + 6).trim()),
      '阶段 ' + index + ' 缺少' + label)
  }
}

assert.equal(files.length, 11, '应有十份方案及单独的进度记录')
assert.ok(overview.includes('](../../GLOSSARY.md)'), '缺少术语表入口')
let count = 0
const broken = []
for (const file of files) {
  if (file !== 'projects-v2-overview.md') assert.ok(overview.includes('](./' + file + ')'), '总览未收录 ' + file)
  const path = join(base, file)
  for (const [, link] of read(path).matchAll(/\]\(([^)]+)\)/g)) {
    if (/^[a-z]+:/i.test(link)) continue
    const [location, anchor] = link.split('#')
    const target = location ? resolve(dirname(path), decodeURIComponent(location)) : path
    count++
    if (!existsSync(target) || (anchor && target.endsWith('.md') && !anchors(target).has(decodeURIComponent(anchor)))) {
      broken.push(file + ' → ' + link)
    }
  }
}
assert.deepEqual(broken, [], '本地链接失效')
console.log('两份 Q1–Q77 索引、十个阶段、十一份文档及 ' + count + ' 个本地引用通过核对')
