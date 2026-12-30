/** 学习目标的目录编辑器与只读索引。一次确认提交完整修订，折叠和视图选择仅在当前页面有效。 */
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
import { newID } from './shared'
import type { Goal, Step } from './GoalsView'

export type Stage = { id: string; title: string }
export type Chapter = Stage & { stage: string }

/** outline 接收目标 Goal，按阶段和章节展开步骤、定位名称及未分组项。返回临时索引，无副作用或外部错误。 */
export function outline(goal: Goal) {
  const paths = new Map<string, string>()
  const nodes: Step[] = []
  const stages = (goal.stages ?? []).map(stage => {
    const chapters = (goal.chapters ?? []).filter(c => c.stage === stage.id).map(chapter => {
      const steps = goal.nodes.filter(n => n.chapter === chapter.id)
      paths.set(chapter.id, stage.title + ' / ' + chapter.title)
      nodes.push(...steps)
      return { ...chapter, steps }
    })
    return { ...stage, chapters }
  })
  const loose = goal.nodes.filter(n => !n.chapter)
  nodes.push(...loose)
  /** path 接收步骤 Step，返回其所在位置。未分组可继续独立学习，旧版平面路线不加位置标签。 */
  function path(n: Step) {
    return stages.length ? paths.get(n.chapter ?? '') ?? '未分章' : ''
  }
  return { nodes, stages, loose, paths, path }
}

/** swap 接收同一集合 rows 与两条同级记录，返回交换其位置的浅副本。越界时保留原数组，不改变其他章节的相对顺序。 */
export function swap<T>(rows: T[], first: T, second?: T) {
  if (!second) return rows
  return rows.map(r => r === first ? second : r === second ? first : r)
}

/** cyclePath 接收步骤数组 Step[]，返回第一个闭环的完整名称。未命名步骤按目录序号展示，保存时由服务端再次校验。 */
export function cyclePath(nodes: Step[]) {
  const byID = new Map(nodes.map(n => [n.id, n]))
  const visited = new Set<string>()
  const stack: Step[] = []
  /** visit 接收当前步骤 Step，返回闭环文字或空串。只将当前递归栈内的重复项判作环，允许共用前置步骤。 */
  function visit(n: Step): string {
    if (visited.has(n.id)) return ''
    const start = stack.indexOf(n)
    if (start >= 0) return [...stack.slice(start), n].map(v => v.title || '步骤 ' + (nodes.indexOf(v) + 1)).join(' → ')
    stack.push(n)
    for (const id of n.requires) {
      const parent = byID.get(id)
      const loop = parent && visit(parent)
      if (loop) return loop
    }
    stack.pop()
    visited.add(n.id)
    return ''
  }
  for (const n of nodes) {
    const loop = visit(n)
    if (loop) return loop
  }
  return ''
}

/** OrderButtons 接收层级名、当前序号、总数和移动/移除回调。返回带边界限制的操作组，修改只写入本地草稿。 */
function OrderButtons({ name, index, count, move, remove }: {
  name: string; index: number; count: number; move: (by: number) => void; remove: () => void
}) {
  return <div className="flex items-center">
    <button className="ui-icon-btn" aria-label={'上移' + name} disabled={!index} onClick={() => move(-1)}><ArrowUp size={15} /></button>
    <button className="ui-icon-btn" aria-label={'下移' + name} disabled={index + 1 === count} onClick={() => move(1)}><ArrowDown size={15} /></button>
    <button className="ui-icon-btn" aria-label={'移除' + name} onClick={remove}><Trash2 size={15} /></button>
  </div>
}

/** RouteOutline 接收目标草稿和局部更新回调，返回可选的阶段与章节编辑区。生成新标识需要浏览器随机源。 */
export function RouteOutline({ goal, patch }: { goal: Goal; patch: (fields: Partial<Goal>) => void }) {
  const { stages = [], chapters = [], nodes } = goal
  /** add 接收可选阶段编号，返回空。首次创建阶段时预置一个章节，避免用户还需额外操作才能分配步骤。 */
  function add(stageID?: string) {
    const stage = stageID ?? newID()
    const title = '第 ' + (chapters.filter(c => c.stage === stage).length + 1) + ' 章'
    patch({
      stages: stageID ? stages : [...stages, { id: stage, title: '阶段 ' + (stages.length + 1) }],
      chapters: [...chapters, { id: newID(), stage, title }],
    })
  }
  /** remove 接收待移除的章节数组与可选阶段编号，返回空。需要解散非空目录时先确认，步骤和前置依赖全数保留。 */
  function remove(rows: Chapter[], stageID?: string) {
    const ids = new Set(rows.map(c => c.id))
    const count = nodes.filter(n => n.chapter && ids.has(n.chapter)).length
    if ((count || (stageID && rows.length)) && !window.confirm('将移除 ' + rows.length + ' 个章节，' + count + ' 个步骤会转到未分章。学习记录和前置关系将保留。继续吗？')) return
    patch({
      stages: stages.filter(s => s.id !== stageID),
      chapters: chapters.filter(c => !ids.has(c.id)),
      nodes: nodes.map(n => n.chapter && ids.has(n.chapter) ? { ...n, chapter: undefined } : n),
    })
  }
  return <div className="space-y-3">
    {stages.map((s, i) => {
      const rows = chapters.filter(c => c.stage === s.id)
      return <section key={s.id} className="space-y-2 rounded-lg border border-hairline p-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-muted">阶段 {i + 1}</span>
          <input className="ui-input min-w-24 flex-1 font-medium" aria-label="阶段名称" maxLength={120} value={s.title}
            onChange={e => patch({ stages: stages.map(v => v === s ? { ...v, title: e.target.value } : v) })} />
          <OrderButtons name="阶段" index={i} count={stages.length} move={by => patch({ stages: swap(stages, s, stages[i + by]) })} remove={() => remove(rows, s.id)} />
        </div>
        {rows.map((c, j) => <div key={c.id} className="flex flex-wrap items-center gap-2 border-l border-hairline pl-3">
          <input aria-label="章节名称" className="ui-input min-w-24 flex-1" maxLength={120} value={c.title}
            onChange={e => patch({ chapters: chapters.map(v => v === c ? { ...v, title: e.target.value } : v) })} />
          {stages.length > 1 && <select className="ui-select max-w-36" aria-label="所属阶段" value={c.stage}
            onChange={e => patch({ chapters: chapters.map(v => v === c ? { ...v, stage: e.target.value } : v) })}>
            {stages.map(v => <option key={v.id} value={v.id}>{v.title}</option>)}
          </select>}
          <span className="text-xs text-muted">{nodes.filter(n => n.chapter === c.id).length} 步</span>
          <OrderButtons name="章节" index={j} count={rows.length} move={by => patch({ chapters: swap(chapters, c, rows[j + by]) })} remove={() => remove([c])} />
        </div>)}
        <button className="ui-btn ui-btn-sm" disabled={chapters.length >= 200} onClick={() => add(s.id)}><Plus size={14} />添加章节</button>
      </section>
    })}
    <div className="flex flex-wrap items-center gap-2">
      <button className="ui-btn ui-btn-sm" disabled={stages.length >= 200 || chapters.length >= 200} onClick={() => add()}><Plus size={14} />添加阶段</button>
      <span className="text-xs text-muted">{stages.length ? '在下方为步骤选择章节。同章可调整顺序，前置关系保持不变。' : '可选。按阶段和章节整理长路线。'}</span>
    </div>
  </div>
}
