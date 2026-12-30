// 分章候选独立于正式路线。核对时的手工改动仅保留在当前展开区域，重做只替换规则输出，已交付的目标和卡片独立保存。
import { useState } from 'react'
import { api, Field, Notice } from './runtime'
import { newID, errText } from './shared'
import { MaterialCard } from './MaterialCard'
import { locationOf, type Item } from './materials'
import { chapterPath, sameSource, type ChapterJob, type ReviewContext } from './chapters'
import type { Step } from './GoalsView'

type Edit = { title: string; concept: string; reuse: string; exercise: string; minutes: number; selected: boolean }
type PreparedCard = { item: Item; question: string; section: string }

/** ChapterReview 接收完整任务、可见资料和知识点上下文、操作锁与按章重做回调。返回并列核对区。无法生成草稿时保留已编辑内容供重试。 */
export function ChapterReview({ job, context, disabled, redo }: { job: ChapterJob; context: ReviewContext; disabled: boolean; redo: (index: number) => void }) {
  const [changes, setChanges] = useState<Record<number, Partial<Edit>>>({})
  const [card, setCard] = useState<PreparedCard>()
  const [checking, setChecking] = useState(false)
  const [error, setError] = useState('')
  const [before, setBefore] = useState<Record<number, Partial<Edit>>>()
  const item = context.items.find(i => i.material === job.material)
  if (!sameSource(job, item) || !job.parts) return <Notice tone="warn">已暂停展示旧版候选，请用当前资料重新预览。</Notice>
  const current = item
  const rows = job.parts.map((part, index) => {
    const value: Edit = { title: part.title, concept: part.result?.concept ?? '', exercise: part.result?.exercise ?? '概括本章要点',
      reuse: '', minutes: job.mode === 'quick' ? 5 : job.mode === 'study' ? 15 : 30, selected: false, ...changes[index] }
    return { index, part, value }
  })
  const chosen = rows.filter(r => r.value.selected)
  const valid = chosen.length > 0 && chosen.every(({ value: v }) => v.title.trim() && v.exercise.trim() && Number.isInteger(v.minutes) && v.minutes > 0 && v.minutes <= 1440)
  const related = context.items.filter(other => other.material !== job.material && other.status === 'active' &&
    (current.value.subject && other.value.subject === current.value.subject || other.value.tags.some(t => current.value.tags.includes(t)))).slice(0, 6)
  /** patch 接收章节序号和待更改字段，只保存用户显式改过的字段，无返回值及外部错误。 */
  function patch(index: number, fields: Partial<Edit>) {
    setChanges(prev => ({ ...prev, [index]: { ...prev[index], ...fields } }))
  }
  /** select 接收是否选取全部，保存选择前的副本以便撤销批量操作。不会直接写入目标或排课，无返回值及外部错误。 */
  function select(selected: boolean) {
    setBefore(changes)
    setChanges(Object.fromEntries(rows.map(r => [r.index, { ...changes[r.index], selected }])))
  }
  /** confirmLive 接收交付回调，异步复核当前任务。其他窗口已取消、重做或过期时阻止用旧的临时结果制卡或创建目标。 */
  async function confirmLive(commit: () => void) {
    if (disabled || checking) return
    setChecking(true)
    setError('')
    try {
      const response = await api<{jobs: ChapterJob[]}>(chapterPath + '?id=' + encodeURIComponent(job.id))
      const live = response.jobs[0]
      if (live?.state !== 'ready' || live.digest !== job.digest || live.control !== job.control) throw new Error('任务已经变化，请刷新后重新核对')
      commit()
    } catch (e) { setError(errText(e, '任务已变化或暂不可用')) }
    finally { setChecking(false) }
  }
  /** deliver 无参数，将选定章节、知识点与章节练习交给既有目标草稿，返回空。生成编号失败保留选择。不得将原文、摘要或未勾选章节复制到目标。 */
  function deliver() {
    if (disabled || !valid) return
    try {
      const stage = { id: newID(), title: '分章研习' }
      const chapters = chosen.map(({ value }) => ({ id: newID(), title: value.title.trim(), stage: stage.id }))
      const nodes: Step[] = chosen.map(({ value, part }, i) => ({
        id: newID(), chapter: chapters[i].id, requires: [], title: value.exercise.trim(), minutes: value.minutes,
        concept: value.concept.trim(), concept_id: value.reuse || undefined,
        source: [current.value.title, locationOf(job.source), part.title, '输入第 ' + part.line + ' 行'].filter(Boolean).join(' · '),
      }))
      context.draft({ title: '分章研习 · ' + Array.from(current.value.title).slice(0, 100).join(''), subject: current.value.subject || '自主学习',
        criteria: '独立说明所选章节的观点与适用条件，并完成练习', minutes: 25, deadline: '', status: 'active', assessment: '',
        accepted: [], template: '', stages: [stage], chapters, nodes },
        nodes.map(node => ({ material: current.material, node: node.id, heads: current.heads })))
    } catch (e) { setError(errText(e, '无法生成目标草案')) }
  }
  return <div className="min-w-0 space-y-3 border-t border-hairline pt-3">
    <p className="text-xs text-muted">左侧为原文摘录，右侧为规则建议。当前编辑只在展开期间保留。选择后仍需在目标页确认，原文不会写入目标。</p>
    {job.mode === 'deep' && <p>按同学科或相同标签建议对照 · {related.map(r => r.value.title).join('、') || '暂无匹配资料'}</p>}
    {error && <Notice tone="error">{error}</Notice>}
    <fieldset disabled={disabled || checking} className="min-w-0 space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" onClick={() => select(true)}>选择全部候选</button>
        <button className="ui-btn ui-btn-sm" onClick={() => select(false)}>全部忽略</button>
        {before && <button className="ui-btn ui-btn-sm" onClick={() => { setChanges(prev => Object.fromEntries(rows.map(r => [r.index, { ...prev[r.index], selected: before[r.index]?.selected ?? false }]))); setBefore(undefined) }}>撤销批量选择</button>}
      </div>
      {rows.map(({ part: p, value: v, index: i }) => {
        const r = p.result
        if (!r) return null
        const same = context.concepts?.filter(c => c.names.some(n => n.trim().toLowerCase() === v.concept.trim().toLowerCase())) ?? []
        const duplicate = rows.some(row => row.index !== i && (row.part.key === p.key || (!!v.concept.trim() && row.value.concept.trim() === v.concept.trim())))
        return <section key={i} className="min-w-0 space-y-2 rounded-lg bg-canvas p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex min-h-9 items-center gap-2 font-medium"><input type="checkbox" aria-label={'采纳章节 ' + p.title} checked={v.selected} onChange={e => patch(i,{selected:e.target.checked})} />
              {i + 1}. {p.title}{p.reused && ' · 已复用'}</label>
            <button className="ui-btn ui-btn-sm" onClick={() => redo(i)}>重做本章</button>
          </div>
          <div className="grid min-w-0 gap-4 lg:grid-cols-2">
            <div className="min-w-0 space-y-2">
              <p className="text-xs text-muted">原文依据 · 第 {p.line} 行起</p>
              <p>{r.summary}</p>
              {!!r.points?.length && <ul className="list-disc space-y-1 pl-5">{r.points.map((s,n) => <li key={n}>{s}</li>)}</ul>}
              {r.prerequisite && <p>前提线索 · {r.prerequisite}</p>}
              {job.mode === 'deep' && <><p>原理线索 · {r.principle || '未找到明确依据'}</p><p>争议或局限 · {r.contrast || '未找到明确依据'}</p></>}
              <details><summary className="cursor-pointer text-primary">核对本章原文</summary><pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words text-sm">{p.text}</pre></details>
            </div>
            <div className="min-w-0 space-y-2">
              <Field label="章节标题"><input className="ui-input w-full" maxLength={120} aria-label={'章节标题 ' + (i+1)} value={v.title} onChange={e => patch(i,{title:e.target.value})} /></Field>
              {job.mode !== 'quick' && <Field label="知识点"><input className="ui-input w-full" aria-label={'候选知识点 ' + (i+1)} value={v.concept} onChange={e => patch(i,{concept:e.target.value,reuse:''})} /></Field>}
              {duplicate && <Notice tone="warn">任务中存在相同内容或同名知识点，请核对选项。</Notice>}
              {!!same.length && <Field label="已有同名知识点"><select className="ui-select w-full" aria-label={'复用已有知识点 ' + (i+1)} value={v.reuse} onChange={e => patch(i,{reuse:e.target.value})}>
                <option value="">保留独立知识点</option>
                {same.map(c => <option value={c.id} key={c.id}>复用 {c.names.join(' / ')} · {c.id.slice(0,8)}</option>)}
              </select></Field>}
              <Field label="学习任务"><textarea className="ui-input h-auto w-full" rows={3} aria-label={'章节练习 ' + (i+1)} value={v.exercise} onChange={e => patch(i,{exercise:e.target.value})} /></Field>
              {r.project && <div><p>{r.project}</p><button className="ui-btn ui-btn-sm" onClick={() => patch(i,{exercise:r.project})}>采用实战任务</button></div>}
              <Field label="预计分钟"><input type="number" min={1} max={1440} className="ui-input w-28" aria-label={'章节分钟 ' + (i+1)} value={v.minutes || ''} onChange={e => patch(i,{minutes:Number(e.target.value)})} /></Field>
              {r.question && <><p>{r.question}</p><button className="ui-btn ui-btn-sm" onClick={() => confirmLive(() => setCard({item:current,question:r.question!,section:p.title + ' · 输入第 ' + p.line + ' 行'}))}>编辑候选卡片</button></>}
            </div>
          </div>
        </section>
      })}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span>已选 {chosen.length} 章 · {chosen.reduce((n,r) => n+r.value.minutes,0)} 分钟</span>
        <button className="ui-btn ui-btn-primary" disabled={!valid} onClick={() => confirmLive(deliver)}>用所选章节编辑目标</button>
      </div>
    </fieldset>
    {card && <MaterialCard initial={card.item} live={current} seed={card} close={() => setCard(undefined)} reload={context.reload} />}
  </div>
}
