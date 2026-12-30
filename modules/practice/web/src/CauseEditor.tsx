/** 算法和专项训练共用的归因编辑。待选分类留在本页，确认后一次提交完整集合，不把勾选过程写进同步历史。 */
import type { Attribution, CauseRevision } from './api'
import { useState } from 'react'

export const causes = ['概念', '遗忘', '思路', '边界', '实现', '性能', '粗心', '表达']
export type SaveCauses = (kinds: string[]) => Promise<unknown>
type Props = { current: Attribution; history?: CauseRevision[]; save: SaveCauses; disabled?: boolean; suggestions?: string[] }

/** describe 接收一次已确认修订 row，返回主因和次因，撤销单独标注。只展示归因，不涉及回答或评分。 */
export function describe(row: CauseRevision) {
  return [row.kind, ...(row.more ?? [])].filter(Boolean).join('、') || '撤销归因'
}

/** CauseEditor 接收当前分类和版本、可选历史、写入回调与导师建议，返回可撤回的多选编辑器。外层以全部版本作键，跨端更新后重新核对。 */
export function CauseEditor({ current, history, save, disabled, suggestions }: Props) {
  const [editing, setEditing] = useState(false)
  const [selected, setSelected] = useState<string[]>([])
  const concurrent = current.heads.length > 1
  const changed = current.kinds.join() !== selected.join()
  /** toggle 接收一个已知分类，切换待提交集合，无返回值或网络请求。优先保留首选顺序以免改动未触碰的主因。 */
  function toggle(kind: string) {
    setSelected(old => old.includes(kind) ? old.filter(v => v !== kind) : [...old, kind])
  }
  /** begin 无参数，默认合并原有选择与本次建议，无返回值。取消再进入时丢弃尚未确认的编辑。 */
  function begin() {
    setSelected([...new Set([...current.kinds, ...(suggestions ?? [])])])
    setEditing(true)
  }
  return <div className="min-w-0 space-y-2 text-sm">
    {!suggestions && <div className="flex flex-wrap items-center gap-2">
      <span>错因 · {current.kinds.join('、') || '待分析'}</span>
      {concurrent && <span className="text-muted">有 {current.heads.length} 份并发更正，请核对后合并</span>}
    </div>}
    {!editing ? <button type="button" disabled={disabled} className="ui-btn ui-btn-sm" onClick={begin}>
      {suggestions ? '合并建议并编辑' : current.kinds.length || concurrent ? '拆分或合并错因' : '标记错因'}
    </button> : <fieldset disabled={disabled} className="min-w-0 space-y-2 rounded-lg border border-hairline p-3">
      <legend className="px-1 font-medium">确认本次作答的错因</legend>
      {concurrent && history?.filter(c => current.heads.includes(c.id)).map(c => <p key={c.id}>并发更正 · {describe(c)}</p>)}
      <p className="text-xs text-muted">可多选。只留一项即可合并，全部取消可撤销。首项为主因，成绩与复测记录保持不变。</p>
      <div className="flex flex-wrap gap-2">
        {causes.map(kind => <label key={kind} className="flex cursor-pointer items-center gap-1 rounded-md border border-hairline px-2 py-1">
          <input type="checkbox" checked={selected.includes(kind)} onChange={() => toggle(kind)} />
          {kind}{suggestions?.includes(kind) && <span className="text-xs text-muted">导师建议</span>}
        </label>)}
      </div>
      <p>确认后 · {selected.join('、') || '待分析'}</p>
      <div className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" disabled={!changed && !concurrent}
          onClick={() => void save(selected)}>{selected.length ? '确认保存错因' : '确认撤销归因'}</button>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => setEditing(false)}>取消编辑</button>
      </div>
    </fieldset>}
    {!suggestions && !!history?.length && <details>
      <summary className="cursor-pointer text-xs text-muted">归因记录 · {history.length} 次修订</summary>
      <ol className="mt-1 space-y-1 text-xs">{history.slice().reverse().map(c => <li key={c.id}>
        {current.heads.includes(c.id) ? '当前' : '历史'} · {describe(c)}{(c.parents?.length ?? 0) > 1 && ' · 合并修订'}
      </li>)}</ol>
    </details>}
  </div>
}
