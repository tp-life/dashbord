/** 学习目标页面。表单与远端投影分离，刷新只更新列表，用户确认前不会写入路线或成绩。 */
import { Extension } from './StudyExtensions'
import { useEffect, useRef, useState } from 'react'
import { GoalDiagnosis } from './GoalDiagnosis'
import { GoalComparison, GoalRecovery, RevisionReview } from './GoalRecovery'
import { MaterialShelf } from './MaterialShelf'
import { GoalPractice } from './TopicPractice'
import { RouteExchange } from './RouteExchange'
import { GoalDownloads } from './GoalDownloads'
import type { StudyWorkspace } from './studyWorkspace'
import { useGoalDraft, type GoalCopy } from './goalDraft'
import type { ReviewAccess } from './api'
import { acceptsStudyKey } from './studyKeys'
import { ArrowDown, ArrowUp, Plus, Target, Trash2 } from 'lucide-react'
import { api, Card, Dialog, Field, Notice, Page, PageHeader, Tag, useShell } from './runtime'
import { errText, newID } from './shared'

import { fromRecords, RecordInfo, RecordPicker, recordSteps, useRecords, type RecordRef } from './GoalRecords'
import { GoalStart, createEdit, newStep, templates } from './GoalStart'
import { focusNames, type Focus } from './study'
import { cyclePath, outline, RouteOutline, swap, type Chapter, type Stage } from './RouteOutline'

export type Step = { record?: RecordRef; skip_reason?: string; chapter?: string; id: string; title: string; minutes: number; requires: string[]; concept: string; concept_id?: string; source: string }
const labels = { active: '进行中', paused: '已暂停', completed: '已完成', archived: '已归档', trashed: '回收站' }
export type Goal = {
  focus_mode?: Focus['mode']; stages?: Stage[]; chapters?: Chapter[]
  title: string; subject: string; deadline: string; minutes: number; criteria: string; accepted: string[]
  assessment: string; status: keyof typeof labels; template: string; nodes: Step[]
}
// 资料编号与父版本仅随待确认草案携带。确认后资料目录负责关联，后续编辑目标不重复提交。
export type Attachment = { material: string; node: string; heads: string[] }
export type Edit = { undo_batch?: boolean; materials?: Attachment[]; resolves?: string; id: string; operation: string; version: string; goal: Goal }
const columns = { todo: '待学习', learning: '学习中', review: '待复习', mastered: '已掌握', skipped: '已跳过' }
type Board = Record<string, { column: keyof typeof columns; level: number; reason: string }>
const states = { skipped: '已跳过', ready: '可开始', learning: '学习中', blocked: '等待前置', done: '步骤已完成' }
type Progress = Record<string, { state: keyof typeof states; level: number }>
type Item = Omit<Edit, 'operation'> & { progress: Progress; conflict_reasons?: Record<string, string>; conflicts: string[]; history: { id: string; before?: Goal; after: Goal; material_batch?: string[]; undo_batch?: boolean }[] }
type Concept = { id: string; name: string; uses: { goal: string; title: string; name: string; step: string; source: string }[] }

/** conceptIndex 接收目标投影，返回按稳定标识组织的知识点与引用。回收站隐藏的目标仍保留历史，恢复后可重新关联。
 * 此索引可由路线重建，不单独同步。未设置标识的旧数据只在原步骤显示，避免名称相同造成误关联。
 */
function conceptIndex(items: Item[]) {
  const index = new Map<string, Concept>()
  for (const item of items) {
    if (item.goal.status === 'trashed') continue
    for (const node of item.goal.nodes) {
      if (!node.concept_id) continue
      const entry: Concept = index.get(node.concept_id) ?? { id: node.concept_id, name: node.concept, uses: [] }
      entry.uses.push({ goal: item.id, name: node.concept, title: item.goal.title, step: node.title, source: node.source })
      index.set(entry.id, entry)
    }
  }
  return [...index.values()]
}

/** KnowledgeSearch 接收可见目标的知识点索引和读取状态、选择与关闭回调，返回只读搜索框。仅扫描本页已授权数据，查询文字不上传或落盘。 */
function KnowledgeSearch({ concepts, loading, failure, choose, close }: {
  concepts: Concept[]; loading: boolean; failure: string; choose: (id: string) => void; close: () => void
}) {
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(20)
  // 名称是引用的本地别名。多个目标可对同一编号单独改名，命中任一名称后仍按稳定编号展示完整引用范围。
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const matches = concepts.flatMap(c => {
    const hit = c.uses.find(u => {
      const text = [u.name, u.title, u.step, u.source].join(' ').toLowerCase()
      return words.every(word => text.includes(word))
    })
    return hit ? [{ c, hit }] : []
  })
  return <Dialog open title="知识检索" description="查找当前和已归档目标中的知识点。多个关键词用空格隔开，回收站内容不参与。"
    onClose={close} footer={<button className="ui-btn" onClick={close}>关闭</button>}>
    <input autoFocus type="search" aria-label="检索知识点" className="ui-input w-full" maxLength={120}
      placeholder="知识点、目标、步骤或资料位置" value={query} onChange={e => { setQuery(e.target.value); setLimit(20) }}/>
    {failure && <Notice tone="error">{failure}</Notice>}
    <p role="status" className="my-3 text-xs text-muted">{loading ? '正在读取目标…' : !concepts.length ? '保存带有知识点的路线后，就能在这里查找。' :
      matches.length ? '找到 ' + matches.length + ' 个知识点' : '没有匹配的知识点，请尝试其他关键词。'}</p>
    <div className="max-h-[45vh] divide-y divide-hairline overflow-y-auto">
      {matches.slice(0, limit).map(({ c, hit }) => <button key={c.id} className="block w-full break-words py-3 text-left text-sm hover:bg-surface-subtle" onClick={() => choose(c.id)}>
        <strong>{hit.name}</strong> · {new Set(c.uses.map(u => u.goal)).size} 个目标
        <span className="block text-xs text-muted">{[hit.title, hit.step, hit.source].filter(Boolean).join(' · ')}</span>
      </button>)}
      {matches.length > limit && <button className="ui-btn w-full" onClick={() => setLimit(limit + 20)}>显示更多结果</button>}
    </div>
  </Dialog>
}

/** readGoal 接收目标投影中的目标或历史版本，返回可供表单安全迭代的集合，不改变服务端版本或写入原记录。 */
function readGoal(goal: Goal): Goal {
  return { ...goal, focus_mode: goal.focus_mode, stages: goal.stages, chapters: goal.chapters, accepted: goal.accepted ?? [], nodes: goal.nodes.map(n => ({ ...n, requires: n.requires ?? [] })) }
}

/** templateTitle 接收目标中保存的模板代号（string），只返回内置模板的原始标题。未知代号不展示，无异常。 */
function templateTitle(key: string) {
  return key === 'go' || key === 'english' ? '内置模板 · ' + templates[key].title : undefined
}

// 来源说明只在本次页面交接期间展示，不能把授权信息写入目标或离线草稿。
const draftOrigins = {
  tutor: '导师草案 · 请核对步骤和验收条件，确认后才创建目标。',
  research: '源码研究 · 仅沿用研究标题与调用符号，不带入源码、路径或复述。',
  workshop: '项目实战 · 仅按任务结构或课程阶段起草，不带入项目文件、运行结果或成绩。',
  library: '内容库 · 从选中版本的单元起草，不带入原有学习进度。',
}
export type DraftOrigin = keyof typeof draftOrigins

/** checks 接收验收文本（字符串），返回按原顺序去空去重的条件，不生成任何评分或异常。 */
function checks(text: string) {
  return [...new Set(text.split('\n').map(line => line.trim()).filter(Boolean))]
}

/** GoalForm 接收可选工作区标识字符串、独立离线标志、刷新序号、草案、可复用概念列表、忙状态、待定位的节点号及编辑/提交/关闭回调。返回路线编辑器，提交错误由外层保留并展示。 */
export function GoalForm({ diagnosisScope, standalone, rev, edit, concepts, busy, change, submit, cancel, focus, blocked, park, status }: {
  diagnosisScope?: string; standalone?: boolean; rev: number; focus?: string; blocked: boolean; status: string; park?: () => void
  edit: Edit; concepts: Concept[]; busy: boolean; change: (v: Edit) => void; submit: (v: Edit) => void; cancel: () => void
}) {
  const g = edit.goal
  const records = useRecords(standalone ? [] : g.nodes, rev)
  // 指定步骤时只替换引用。批量导入另建步骤，不覆盖用户已经输入的路线文字。
  const [picker, pick] = useState<{ step?: string }>()
  const scheduled = g.nodes.filter(n => n.skip_reason === undefined)
  const total = scheduled.reduce((sum, n) => sum + n.minutes, 0)
  const missingReason = g.nodes.some(n => n.skip_reason !== undefined && !n.skip_reason.trim())
  /** patch 接收部分 Goal，更新本地表单，无返回值。已确认过的提交改动后改用新操作号，避免误用旧回执。 */
  function patch(fields: Partial<Goal>) {
    // 删除或重新生成步骤时一并清除待关联项。仅改名、换序或调整时长不能改变资料归属。
    const materials = fields.nodes ? edit.materials?.filter(ref => fields.nodes?.some(n => n.id === ref.node)) : edit.materials
    change({ ...edit, materials, operation: edit.version ? newID() : edit.id, goal: { ...g, ...fields } })
  }
  /** update 接收节点标识和字段补丁，按标识更新，不修改依赖或节点顺序，无返回值和异常。 */
  function update(id: string, fields: Partial<Step>) {
    patch({ nodes: g.nodes.map(n => n.id === id ? { ...n, ...fields } : n) })
  }
  const { nodes, paths, path } = outline(g)
  const loop = cyclePath(nodes)
  // 名称可重复、可暂时为空。界面按本次目录编号说明方向，删除依赖只使用步骤号，避免解错同名节点。
  const number = new Map(nodes.map((n, i) => [n.id, i + 1]))
  /** stepLabel 接收节点 n（Step），返回含章节、序号的可读定位，无写入与异常。 */
  function stepLabel(n: Step) {
    return [path(n), '第 ' + number.get(n.id) + ' 步', n.title.trim()].filter(Boolean).join(' · ')
  }
  // 仅预览当前草案的结构。跳过的节点不再阻塞后续步骤，已完成情况仍由服务端按证据判断。
  const byID = new Map(nodes.map(n => [n.id, n]))
  const starts = nodes.filter(n => n.skip_reason === undefined && n.requires.every(id => byID.get(id)?.skip_reason?.trim()))
  const invalid = nodes.filter(n => !n.title.trim() || !Number.isInteger(n.minutes) || n.minutes < 1 || n.minutes > 1440)
  const incomplete = [
    !g.title.trim() && '目标名称', !g.subject.trim() && '学科', !g.criteria.trim() && '验收条件',
    (!Number.isInteger(g.minutes) || g.minutes < 1 || g.minutes > 1440) && '每天可用分钟（1 至 1440）',
    !nodes.length && '至少一个步骤',
    invalid.length > 0 && '第 ' + invalid.map(n => number.get(n.id)).join('、') + ' 步的名称或时长（1 至 1440 分钟）',
  ].filter(Boolean)
  /** move 接收目录下标和移动方向，只交换同章相邻步骤，不改变其他章节顺序。越界无操作，无返回值。 */
  function move(index: number, by: number) {
    const first = nodes[index], second = nodes[index + by]
    if (second && first.chapter === second.chapter) patch({ nodes: swap(g.nodes, first, second) })
  }
  return <Card title={edit.version ? '编辑目标' : '规划新目标'} description="确认前可以修改每一步。跳过自评会保留「未评估」。">
    <fieldset disabled={busy} className="min-w-0 space-y-4">
      {templateTitle(g.template) && <p className="text-xs text-muted">{templateTitle(g.template)}</p>}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="想达成什么"><input className="ui-input" value={g.title} maxLength={120} placeholder="例如，独立完成英语工作汇报" onChange={e => patch({ title: e.target.value })} /></Field>
        <Field label="学科"><input className="ui-input" value={g.subject} placeholder="例如，英语" onChange={e => patch({ subject: e.target.value })} /></Field>
        <Field label="每天可用分钟"><input className="ui-input" type="number" min={1} max={1440} value={g.minutes || ''} onChange={e => patch({ minutes: Number(e.target.value) })} /></Field>
        <Field label="默认专注模式" hint="用于这个目标的新任务，已开始的会话继续使用原模式。">
          <select className="ui-select" value={g.focus_mode ?? 'free'} onChange={e => patch({ focus_mode: e.target.value as Focus['mode'] })}>
            {Object.entries(focusNames).map(([id, name]) => <option value={id} key={id}>{name}</option>)}
          </select>
        </Field>
        <Field label="截止日期（可选）"><input className="ui-input" type="date" value={g.deadline} onChange={e => patch({ deadline: e.target.value })} /></Field>
        <Field label="验收条件（每行一项）"><textarea className="ui-textarea" rows={3} value={g.criteria} onChange={e => patch({ criteria: e.target.value, accepted: g.accepted.filter(c => checks(e.target.value).includes(c)) })} /></Field>
        <Field label="当前起点"><select className="ui-select" value={g.assessment} onChange={e => patch({ assessment: e.target.value })}>
          <option value="">跳过自评</option><option value="beginner">刚入门</option><option value="familiar">了解基础</option><option value="experienced">有实践经验</option>
        </select></Field>
      </div>
      {!standalone && diagnosisScope && <GoalDiagnosis key={diagnosisScope} scope={diagnosisScope} subject={g.subject} rev={rev}
        value={g.assessment} choose={assessment => patch({ assessment })} />}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-ink">学习路线</h3>
        <span className="text-xs text-muted">{g.nodes.length} 步{scheduled.length < g.nodes.length && ' · 跳过 ' + (g.nodes.length - scheduled.length) + ' 步'} · 共 {total} 分钟{g.minutes > 0 && total > 0 && ' · 约 ' + Math.ceil(total / g.minutes) + ' 天'}</span>
      </div>
      <RouteOutline goal={g} patch={patch} />
      {nodes.map((n, i) => <div key={n.id} role="group" aria-label={stepLabel(n)}
        className={'space-y-2 rounded-lg border p-3 ' + (n.id === focus ? 'border-primary' : 'border-hairline')}>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-muted">第 {i + 1} 步{n.id === focus && ' · 当前编辑'}</span>
          <input className="ui-input min-w-32 flex-1" autoFocus={n.id === focus} aria-label="节点名称" placeholder="这一步要练什么" value={n.title} onChange={e => update(n.id, { title: e.target.value })} />
          <input className="ui-input w-20" type="number" aria-label="节点分钟" min={1} max={1440} value={n.minutes || ''} onChange={e => update(n.id, { minutes: Number(e.target.value) })} />
          <span className="text-xs text-muted">分钟</span>
          <button className="ui-icon-btn" aria-label="上移" disabled={!i || nodes[i - 1].chapter !== n.chapter} onClick={() => move(i, -1)}><ArrowUp size={15} /></button>
          <button className="ui-icon-btn" aria-label="下移" disabled={i === nodes.length - 1 || nodes[i + 1].chapter !== n.chapter} onClick={() => move(i, 1)}><ArrowDown size={15} /></button>
          <button className="ui-icon-btn" aria-label="移除节点" disabled={g.nodes.length === 1} onClick={() => patch({ nodes: g.nodes.filter(x => x.id !== n.id).map(x => ({ ...x, requires: x.requires.filter(k => k !== n.id) })) })}><Trash2 size={15} /></button>
        </div>
        {paths.size > 0 && <select className="ui-select max-w-full" aria-label="所属章节" value={n.chapter ?? ''} onChange={e => update(n.id, { chapter: e.target.value || undefined })}>
          <option value="">未分章</option>
          {[...paths].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
        </select>}
        <div className="grid gap-2 sm:grid-cols-2">
          <div className="min-w-0 space-y-2">
            {concepts.length > 0 && <select className="ui-select w-full" aria-label="关联已有知识点" value={concepts.some(c => c.id === n.concept_id) ? n.concept_id : ''} onChange={e => {
              const entry = concepts.find(c => c.id === e.target.value)
              update(n.id, { concept: entry?.name ?? '', concept_id: entry?.id })
            }}>
              <option value="">单独记录知识点</option>
              {concepts.map(c => <option key={c.id} value={c.id}>{c.name} · {c.uses[0].title} / {c.uses[0].step}</option>)}
            </select>}
            <input className="ui-input w-full" aria-label="知识点" placeholder="知识点名称（可选）" value={n.concept} onChange={e => {
              // 手改名称只建立本节点的新引用。重命名共享概念需要单独的跨目标确认，不能在此偷偷修改其他路线。
              const concept = e.target.value
              const linked = concepts.some(c => c.id === n.concept_id)
              update(n.id, { concept, concept_id: concept.trim() ? (linked ? newID() : n.concept_id || newID()) : undefined })
            }} />
            {concepts.some(c => c.id === n.concept_id) && <p className="text-xs text-muted">已关联。改名会在本步骤建立独立知识点。</p>}
          </div>
          <input className="ui-input" aria-label="来源定位" placeholder="资料章节、页码或时间位置（可选）" value={n.source} onChange={e => update(n.id, { source: e.target.value })} />
        </div>
        {edit.materials?.some(ref => ref.node === n.id) && <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          确认创建后会关联原资料。解除关联仍保留步骤和定位文字。
          <button className="ui-btn ui-btn-sm" onClick={() => change({ ...edit, materials: edit.materials?.filter(ref => ref.node !== n.id) })}>解除草案关联</button>
        </div>}
        {n.record && (standalone ? <p>已关联历史记录，联网后可核对原文。</p> : <RecordInfo record={n.record} state={records} />)}
        <div className="flex flex-wrap gap-3 text-xs text-muted">
          <button className="underline" disabled={standalone} onClick={() => pick({ step: n.id })}>{n.record ? '更换记录' : '关联历史记录'}</button>
          {n.record && <button className="underline" onClick={() => update(n.id, { record: undefined })}>解除关联</button>}
        </div>
        <div className="space-y-2 text-xs text-muted">
          <label className="flex items-center gap-2">
            <input type="checkbox" aria-label="跳过此步" checked={n.skip_reason !== undefined} onChange={e => update(n.id, { skip_reason: e.target.checked ? '' : undefined })} />
            跳过此步
          </label>
          {n.skip_reason !== undefined && <>
            <input className="ui-input w-full" aria-label="跳过原因" maxLength={240} placeholder="填写原因，例如已在其他课程练过" value={n.skip_reason} onChange={e => update(n.id, { skip_reason: e.target.value })} />
            <p>跳过后可安排后续步骤。保留已采纳任务，不计作完成或掌握。取消勾选可恢复排课。</p>
          </>}
        </div>
        {g.nodes.length > 1 && <details className="text-xs text-muted"><summary className="cursor-pointer">前置步骤 · {n.requires.map(id => { const parent = byID.get(id); return parent ? stepLabel(parent) : '前置步骤已失效' }).join('、') || '无'}</summary>
          <div className="mt-2 flex flex-wrap gap-3">{nodes.map((x, j) => x.id !== n.id && <label key={x.id} className="flex items-center gap-1">
            <input type="checkbox" checked={n.requires.includes(x.id)} onChange={e => update(n.id, { requires: e.target.checked ? [...n.requires, x.id] : n.requires.filter(k => k !== x.id) })} />{j + 1}. {x.title}{x.chapter !== n.chapter && ' · ' + path(x)}
          </label>)}</div>
        </details>}
      </div>)}
      {missingReason && <Notice tone="warn">请为每个跳过的步骤填写原因。</Notice>}
      {loop.length > 0 && <Notice tone="error">
        <div className="min-w-0 space-y-2 break-words" role="group" aria-label="循环依赖">
          <p>路线存在循环依赖。箭头指向必须先学的步骤，选择要解除的关系，保存前仍可修改。</p>
          <p>{loop.map(stepLabel).join(' → ')}</p>
          <div className="flex flex-wrap gap-2">
            {loop.slice(0, -1).map((n, i) => {
              const parent = loop[i + 1]
              return <button key={n.id} className="ui-btn ui-btn-sm" title={stepLabel(n) + ' → ' + stepLabel(parent)}
                onClick={() => update(n.id, { requires: n.requires.filter(id => id !== parent.id) })}>
                解除第 {number.get(n.id)} 步对第 {number.get(parent.id)} 步的依赖
              </button>
            })}
          </div>
        </div>
      </Notice>}
      {edit.resolves && <Notice tone="warn">确认后将采用表单中的完整目标和路线，关闭所选并发分支。所有原始修订仍可查阅。</Notice>}
      {picker && <RecordPicker nodes={g.nodes} rev={rev} limit={picker.step ? 1 : 200 - nodes.length} close={() => pick(undefined)} accept={rows => {
        const added = recordSteps(rows)
        if (picker.step) update(picker.step, { record: added[0].record })
        else patch({ nodes: [...g.nodes, ...added] })
        pick(undefined)
      }} />}
      <div className="flex flex-wrap gap-2">
      <button className="ui-btn" disabled={nodes.length >= 200} onClick={() => patch({ nodes: [...g.nodes, newStep()] })}><Plus size={15} />添加步骤</button>
      <button className="ui-btn" disabled={standalone || nodes.length >= 200} onClick={() => pick({})}>从历史追加步骤</button>
      </div>
      {!!edit.materials?.length && <p className="text-xs text-muted">
        确认后将关联 {edit.materials.length} 份资料。移除对应步骤可取消关联，原资料和阅读进度不变。
      </p>}
      {incomplete.length > 0 ? <p className="text-xs text-muted">确认前请补齐或检查{incomplete.join('、')}。</p>
        : !edit.version && !loop.length && !missingReason && <details className="break-words text-sm">
          <summary className="cursor-pointer">核对路线 · {starts.length} 个起点 · {checks(g.criteria).length} 项验收条件</summary>
          <p className="mt-2 text-xs text-muted">按前置关系可先学以下步骤。跳过不会记为掌握，具体安排以今日计划为准。</p>
          <ul>{starts.map(n => <li key={n.id}>{stepLabel(n)} · {n.minutes} 分钟</li>)}</ul>
          {!starts.length && <p>当前没有可安排的步骤，请检查跳过原因和前置关系。</p>}
          <ol className="mt-2 list-inside list-decimal">{checks(g.criteria).map(c => <li key={c}>{c}</li>)}</ol>
        </details>}
      <p role="status" className="text-xs text-muted">{status || '尚未修改。仅在确认后提交目标。'}</p>
      <div className="flex flex-wrap justify-end gap-2 border-t border-hairline pt-3">
        {park && <button className="ui-btn" onClick={park}>暂存并退出</button>}
        <button className="ui-btn" onClick={cancel}>取消</button>
        {edit.version && <span className="text-xs text-muted">保存后为「{labels[g.status]}」 · 已验收 {g.accepted.length}/{checks(g.criteria).length}</span>}
        <button className="ui-btn ui-btn-primary" disabled={blocked || loop.length > 0 || missingReason || incomplete.length > 0} onClick={() => submit(edit)}>{busy ? '正在保存…' : edit.resolves ? '确认解决冲突' : edit.version ? '保存修订' : '确认创建'}</button>
      </div>
    </fieldset>
  </Card>
}

const routeNames = { list: '目录', graph: '路线图', board: '进度看板' }
type RouteView = keyof typeof routeNames

/** RouteViews 接收记录摘要、目标投影、当前视图、返回步骤号与导航回调，返回目录、依赖层级图或进度看板。
 * 查询错误提供重试。旧服务无进度时只显示目录，避免误判达标。 */
function RouteViews({ records, item, edit, view, setView, restore, restored }: {
  records: ReturnType<typeof useRecords>; item: Item; edit: (id: string) => void
  view: RouteView; setView: (mode: RouteView) => void; restore?: string; restored: () => void
}) {
  const steps = useRef(new Map<string, HTMLLIElement>())
  // 投影刷新到新版本时，旧列即使已成功返回也不能作为恢复焦点的依据。
  const [report, setReport] = useState<{ item: Item; data?: Board; error?: string }>()
  const board = report?.item === item ? report.data : undefined
  const boardError = report?.item === item ? report.error : undefined
  const [retry, setRetry] = useState(0)
  // 只有打开看板才加载证据。同一目标的会话或证据变化也会刷新投影，迟到请求不得覆盖新结果。
  useEffect(() => {
    if (view !== 'board') return
    let stale = false
    setReport(undefined)
    const query = new URLSearchParams({ board: item.id, version: item.version })
    api<Board>('/api/practice/goals?' + query).then(data => { if (!stale) setReport({ item, data }) })
      .catch(e => { if (!stale) setReport({ item, error: errText(e, '看板读取失败') }) })
    return () => { stale = true }
  }, [view, item, retry])
  const { nodes, stages, loose, path } = outline(item.goal)
  const progress = item.progress
  const done = nodes.filter(n => progress[n.id]?.state === 'done').length
  const levels = [...new Set(nodes.map(n => progress[n.id]?.level))].sort((l, r) => l - r)
  const index = new Map(nodes.map((n, i) => [n.id, i + 1]))
  const groups = view === 'board'
    ? Object.entries(columns).map(([key, label]) => ({ label, steps: nodes.filter(n => board?.[n.id]?.column === key) }))
      .filter(group => group.label !== columns.skipped || group.steps.length > 0)
    : levels.map(level => ({ label: '第 ' + level + ' 层', steps: nodes.filter(n => progress[n.id]?.level === level) }))

  /** moveFocus 接收目标步骤的目录下标，返回焦点是否移动。多列视图仍按目录顺序接续，越界或尚未渲染时不拦截按键。 */
  function moveFocus(at: number) {
    const el = steps.current.get(nodes[at]?.id)
    if (!el) return false
    el.focus({ preventScroll: true })
    el.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    return true
  }

  // 进入编辑器时列表会卸载。看板还要等待异步加载，只有原步骤已渲染时才能恢复焦点。
  // 已删除的步骤和用户已经移到其他控件的情况不抢焦点，也不跳转到同名步骤。
  useEffect(() => {
    if (!restore || (view === 'board' && !board && Object.keys(progress).length > 0)) return
    if (document.activeElement === document.body) {
      const el = steps.current.get(restore)
      el?.focus({ preventScroll: true })
      el?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    }
    restored()
  }, [restore, view, board, progress, restored])

  /** row 接收同一份路线节点，返回当前视图中的展示内容。链接按稳定编号定位，已归档的目标只能查看。 */
  function row(n: Step) {
    const status = progress[n.id]?.state
    const at = (index.get(n.id) ?? 1) - 1
    return <li className="group flex flex-wrap items-baseline gap-2 break-words rounded-md py-2 text-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary"
      key={n.id} tabIndex={0} aria-keyshortcuts="ArrowLeft ArrowRight"
      ref={el => { if (el) steps.current.set(n.id, el); else steps.current.delete(n.id) }}
      onKeyDown={e => {
        if (e.shiftKey || !acceptsStudyKey(e.nativeEvent)) return
        const by = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0
        if (by && moveFocus(at + by)) e.preventDefault()
      }}>
      <span className="text-muted">{index.get(n.id)}.</span>
      {item.goal.status === 'active'
        ? <button className="min-w-0 break-words text-left font-medium text-ink hover:underline" title="编辑此步骤" onClick={() => edit(n.id)}>{n.title}</button>
        : <span className="font-medium text-ink">{n.title}</span>}
      <span className="text-xs text-muted">{n.minutes} 分钟</span>
      {status && (view !== 'board' || status === 'blocked' || status === 'done') && <Tag>{states[status]}</Tag>}
      {n.skip_reason && <span className="w-full break-words text-xs text-muted">跳过原因 · {n.skip_reason}</span>}
      {view === 'board' && board?.[n.id] && <span className="w-full text-xs text-muted">
        {board[n.id].level > 0 && 'L' + board[n.id].level + ' · '}{board[n.id].reason || states[status]}
      </span>}
      {n.concept && <Tag>{n.concept}</Tag>}
      {view !== 'list' && path(n) && <span className="w-full text-xs text-muted">{path(n)}</span>}
      {!!n.requires.length && <span className="text-xs text-muted">前置 {n.requires.map(id => {
        const parent = nodes[(index.get(id) ?? 0) - 1]
        return parent && index.get(id) + '. ' + parent.title + (parent.chapter === n.chapter ? '' : '（' + path(parent) + '）')
      }).join('、')}</span>}
      {n.record && item.goal.status !== 'trashed' && <RecordInfo record={n.record} state={records} navigate />}
      {n.source && <div className="w-full break-words pl-5 text-xs text-muted">{n.source}</div>}
      {nodes.length > 1 && <div className="hidden w-full gap-3 text-xs group-focus-within:flex">
        <button className="ui-btn ui-btn-sm" disabled={!at} onClick={() => moveFocus(at - 1)}>上一步</button>
        <button className="ui-btn ui-btn-sm" disabled={at + 1 >= nodes.length} onClick={() => moveFocus(at + 1)}>下一步</button>
      </div>}
    </li>
  }
  /** section 接收章节名、步骤列表与稳定编号，返回章节完成数和预计用时。空章保留入口，缺少进度时仅显示总数。 */
  function section(title: string, steps: Step[], id: string) {
    const count = steps.filter(n => progress[n.id]?.state === 'done').length
    return <div key={id} className="border-l border-hairline pl-3">
      <h4 className="break-words text-sm font-medium">{title} <span className="ml-1 text-xs text-muted">
        {Object.keys(progress).length > 0 && count + '/'}{steps.length} 步 · {steps.reduce((sum, n) => sum + (n.skip_reason ? 0 : n.minutes), 0)} 分钟
      </span></h4>
      <ol className="divide-y divide-hairline-soft">{steps.map(row)}</ol>
    </div>
  }
  const directory = stages.length ? <div className="space-y-4">
    {stages.map((s, i) => <section key={s.id} className="space-y-2">
      <h3 className="break-words text-sm font-semibold text-ink">{i + 1}. {s.title}</h3>
      {s.chapters.map(c => section(c.title, c.steps, c.id))}
      {!s.chapters.length && <p className="text-xs text-muted">尚未添加章节</p>}
    </section>)}
    {loose.length > 0 && section('未分章', loose, '')}
  </div> : <ol className="divide-y divide-hairline-soft">{nodes.map(row)}</ol>
  if (!Object.keys(progress).length) return directory
  return <>
    <div className="flex flex-wrap items-center gap-2">
      {(Object.keys(routeNames) as RouteView[]).map(key =>
        <button key={key} className={'ui-btn ui-btn-sm ' + (view === key ? 'ui-btn-primary' : '')} aria-pressed={view === key} onClick={() => setView(key)}>{routeNames[key]}</button>)}
      <span className="text-xs text-muted">已完成 {done}/{nodes.length} 步 · 掌握度需另行评估 · 聚焦步骤后按 ← → 前后移动</span>
    </div>
    {view === 'board' && <p className="text-xs text-muted">按本学科证据分列。达到 L4 熟练且无待处理复核或复测时显示为已掌握。点击步骤可编辑或填写跳过原因。</p>}
    {view === 'list' ? directory : view === 'board' && !board ? boardError
      ? <Notice tone="error">{boardError} <button className="underline" onClick={() => setRetry(n => n + 1)}>重试</button></Notice>
      : <div className="ui-skeleton h-24" /> :
      <div className="flex max-w-full items-start gap-3 overflow-x-auto pb-2">
        {groups.map((group, i) => <div className="flex shrink-0 items-center gap-2" key={group.label}>
          {i > 0 && view === 'graph' && <span className="text-muted" aria-hidden>→</span>}
          <div className="w-56 rounded-lg border border-hairline p-3">
            <h3 className="text-sm font-semibold text-ink">{group.label} · {group.steps.length}</h3>
            <ol className="divide-y divide-hairline-soft">{group.steps.map(row)}</ol>
          </div>
        </div>)}
      </div>}
  </>
}

/** GoalsView 接收可选目标编号与清除定位回调、当前会话密钥引用 session、知识检索标志、可选初始草案 initialDraft、资料选择 initialMaterials、临时来源 initialOrigin、引导完成回调 finishGuide、刷新序号 rev、刷新回调 onReload 与知识点导航 onMastery，返回学习目标列表。网络或并发错误保留当前草案。 */
export function GoalsView({ goalID, clearGoal, session, lookup, rev, onReload, onMastery, initialDraft, initialMaterials, initialOrigin, finishGuide }: { initialOrigin?: DraftOrigin; initialMaterials?: Attachment[]; goalID?: string; clearGoal?: () => void; session: StudyWorkspace; lookup?: boolean; finishGuide?: () => void; initialDraft?: Goal; rev: number; onReload: () => void; onMastery: (id: string, scene?: string) => void }) {
  // 预览与重试共享同一操作编号和目标版本。其他窗口修订后，旧的确认不会套用到最新目标。
  const [exchanging, setExchanging] = useState(false)
  const [withdrawal, setWithdrawal] = useState<Edit>()
  const [picking, setPicking] = useState(false)
  const [searching, setSearching] = useState(false)
  const [items, setItems] = useState<Item[] | null>(null)
  const [originLabel, setOriginLabel] = useState(initialOrigin && draftOrigins[initialOrigin])
  const [edit, setEdit] = useState<Edit | null>(() => {
    // 初次交付为草案分配独立操作号，服务端生成的步骤身份保持稳定，点击确认前不创建目标。
    if (!initialDraft) return null
    const id = newID()
    return { id, operation: id, version: '', materials: initialMaterials, goal: readGoal(initialDraft) }
  })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [focus, setFocus] = useState<string>()
  // 视图和返回锚点只服务当前页面，按稳定目标号隔离，不能把切换看板写成学习进度或同步偏好。
  const [views, setViews] = useState<Record<string, RouteView>>({})
  const [anchor, setAnchor] = useState<{ goal: string; step: string; previous?: Item }>()
  const [scope, setScope] = useState('current')
  const [conceptID, setConceptID] = useState('')
  const { notify } = useShell()
  const [base, setBase] = useState<Goal>()
  const [loadError, setLoadError] = useState('')
  const [locked, setLocked] = useState(false)
  const [dirty, setDirty] = useState(false)
  const lock = useRef(false)
  const epoch = useRef(0)
  const drafts = useGoalDraft(session, onReload, () => {
    // 工作区失效后清空所有已解密状态，旧请求即使成功也不能把上一个账号的目标带到新页面。
    epoch.current++
    setItems(null); setEdit(null); setBase(undefined); setDirty(false)
    setExchanging(false); setPicking(false); setSearching(false); setConceptID(''); setFocus(undefined); setViews({}); setAnchor(undefined); setOriginLabel(undefined)
    setLocked(true); setError(''); setLoadError('身份已变化，请重新加载原工作区。')
  })
  const ready = !!items || drafts.available
  const latest = items?.find(item => item.id === edit?.id)
  const outdated = !!edit && !!items && (edit.version ? latest?.version !== edit.version : !!latest)

  /** open 接收编辑内容 Edit 和可选加密副本 GoalCopy，固定编辑起点，无返回值。随机源不可用时抛错，实时刷新保留旧基线。 */
  function open(value: Edit, entry?: GoalCopy) {
    setAnchor(undefined)
    drafts.begin(entry)
    setBase(entry ? entry.copy.base : value.version ? items?.find(item => item.id === value.id && item.version === value.version)?.goal ?? value.goal : undefined)
    setDirty(!!entry); setError(''); setEdit(value)
  }
  /** update 接收用户修改的 Edit 与可选新基线 Goal，无返回值。加密失败由状态栏提示，未改动的导师输出和模板预览不会自动落盘。 */
  function update(value: Edit, origin = base) {
    const start = value.version ? origin : undefined
    setEdit(value); setBase(start); setDirty(true)
    void drafts.persist(value, start, 'draft')
  }
  /** exit 接收是否放弃（boolean）和是否等待新投影（boolean），关闭编辑器，不删除已提交的学习记录。未保存内容需要用户明确同意后才可丢弃。 */
  function exit(discard: boolean, refreshing = false) {
    if (discard && dirty && !window.confirm('放弃当前编辑，并删除对应的本机草稿？')) return
    drafts.close(discard)
    setOriginLabel(undefined)
    // 在线保存后先等列表替换旧投影，再定位新看板。取消或离线排队不会触发列表刷新，可直接返回。
    setAnchor(focus && edit ? { goal: edit.id, step: focus, previous: refreshing ? latest : undefined } : undefined)
    setEdit(null); setBase(undefined); setDirty(false); setFocus(undefined); setError('')
  }
  /** park 无参数，等待当前草稿完成加密再退出。存储失败时保留表单，不会将暂存解释为提交。 */
  async function park() {
    if (!edit || lock.current) return
    lock.current = true; setBusy(true)
    try {
      if (await drafts.persist(edit, base, 'draft')) { exit(false); notify('草稿已保存在本机，可从学习目标继续编辑') }
    } finally { lock.current = false; setBusy(false) }
  }
  useEffect(() => {
    if (!lookup) return
    if (edit || picking) notify('请先保存或退出当前编辑，再检索知识点')
    else setSearching(true)
  }, [lookup, edit, picking, notify])
  useEffect(() => {
    // 注销后其他标签的学习事件或重连不能静默解锁，须由用户主动刷新并重新核对工作区。
    if (locked) return
    let stale = false
    const token = epoch.current
    // 同一学习会话断网切页可继续使用已下载的路线。未加载列表保持为空，不能将缺项误判为服务端删除。
    if (drafts.resume()) return
    api<{ access?: ReviewAccess; items: Omit<Item, 'progress'>[]; progress?: Record<string, Progress> }>('/api/practice/goals?protect=1').then(async data => {
      if (stale || token !== epoch.current || !await drafts.connect(data.access) || stale || token !== epoch.current) return
      setLoadError('')
      setItems(data.items.map(item => ({
        ...item, progress: data.progress?.[item.id] ?? {}, goal: readGoal(item.goal), history: item.history.map(r => ({ ...r, before: r.before && readGoal(r.before), after: readGoal(r.after) })),
      })))
    }).catch(e => {
      if (stale || token !== epoch.current) return
      if (e?.status === 401 || e?.status === 403) drafts.clear()
      else setLoadError(errText(e, '读取学习目标失败'))
    })
    return () => { stale = true }
  }, [rev, locked, drafts.connect, drafts.clear, drafts.resume])
  /** save 接收已确认 Edit，异步落盘并提交。列表的状态操作保持在线即时确认，完整编辑器才有草稿和离线待交语义。 */
  async function save(value: Edit) {
    if (lock.current) return
    const token = epoch.current
    lock.current = true
    setBusy(true)
    setError('')
    try {
      if (edit) {
        const result = await drafts.confirm(value, base)
        if (token !== epoch.current) return
        exit(false, result !== 'pending')
        if (result === 'pending') {
          notify('目标已加密保存在本机，等待联网确认。')
          return
        }
      } else {
        await api('/api/practice/goals', { method: 'POST', headers: drafts.headers, body: JSON.stringify(value) })
        if (token !== epoch.current) return
      }
      setConceptID('')
      setScope(['trashed', 'archived'].includes(value.goal.status) ? value.goal.status : 'current')
      onReload()
      setWithdrawal(undefined)
      notify(value.undo_batch ? '批次已撤销，目标已移入回收站' : '学习目标已保存')
      // 仅从引导明确创建时回到今天，原有计划仍须另行确认才能改变。
      if (finishGuide) finishGuide()
    } catch (e) {
      if (token === epoch.current) setError(errText(e, '保存失败，请重试'))
    } finally { lock.current = false; setBusy(false) }
  }
  /** revise 接收当前投影和变更字段，构造携带原版本的修订。返回 Edit；随机源不可用时抛错。 */
  function revise(item: Item, fields: Partial<Goal>): Edit {
    return { id: item.id, operation: newID(), version: item.version, goal: { ...item.goal, ...fields } }
  }
  const concepts = conceptIndex(items ?? [])
  const selected = concepts.find(c => c.id === conceptID)
  // 图谱只保留稳定目标编号，打开时按最新投影检查回收状态。来源失效不能自动切到其他同名目标。
  const list = items?.filter(({ id, goal }) => goalID ? id === goalID && goal.status !== 'trashed' : selected
    ? selected.uses.some(use => use.goal === id)
    : scope === 'current' ? !['archived', 'trashed'].includes(goal.status) : goal.status === scope)
  const records = useRecords(edit || finishGuide || scope === 'trashed' ? [] : (list || []).flatMap(item => item.goal.nodes), rev)
  return <Page>
    {exchanging && items && drafts.headers && !locked && <RouteExchange key={drafts.headers['X-Practice-Scope']} scope={drafts.headers['X-Practice-Scope']}
      items={items} rev={rev} reload={onReload} close={() => setExchanging(false)} />}
    {searching && <KnowledgeSearch concepts={concepts} loading={!items && !loadError} failure={loadError || error} close={() => setSearching(false)}
      choose={id => { if (goalID) clearGoal?.(); setScope('current'); setConceptID(id); setSearching(false) }} />}
    {picking && <RecordPicker nodes={[]} rev={rev} limit={200} close={() => setPicking(false)} accept={rows => {
      open(fromRecords(rows))
      setPicking(false)
    }} />}
    {finishGuide ? <PageHeader title="规划学习目标" actions={edit && <a href="#practice/today" className="ui-btn">退出引导</a>} description="先看示例，再按自己的需要修改。确认前不会创建目标或更改今天的计划。" /> :
    <PageHeader title="学习目标" description="把想学的内容拆成步骤，按自己的验收条件核对成果。" actions={!edit &&
      <button className="ui-btn ui-btn-primary" disabled={!ready || busy} onClick={() => open(createEdit())}><Plus size={15} />新建目标</button>} />}
    {(error || loadError) && <Notice tone="error">{error || loadError} <button className="underline" onClick={() => { setLocked(false); setError(''); onReload() }}>刷新列表</button></Notice>}
    {finishGuide && !locked && <div hidden={!!edit}><GoalStart scope={drafts.headers?.['X-Practice-Scope']} rev={rev} proceed={open} /></div>}
    {drafts.notice && <Notice tone="warn">{drafts.notice}</Notice>}
    {!items && drafts.available && <Notice tone="warn">当前离线，仅可使用本机草稿和已下载路线。确认后将在目标页重连时核对版本。</Notice>}
    {!edit && !finishGuide && drafts.identity && <GoalDownloads rev={rev} identity={drafts.identity} items={items} drafts={drafts.entries} busy={busy} open={open} />}
    {!edit && <GoalRecovery drafts={drafts} busy={busy} open={entry => open(entry.copy.edit,entry)} />}
    {edit ? <>
      {originLabel && <p className="text-sm text-muted">{originLabel}</p>}
      {outdated && !busy && <GoalComparison key={latest?.version || 'missing'} edit={edit} base={base} current={latest} headers={drafts.headers}
        change={(value, origin) => { setError(''); update(value, origin) }} />}
      {drafts.available && <p className="text-xs text-muted">{drafts.status || '修改后会在本机加密暂存。'} 取消会丢弃当前编辑。断网时确认的目标会在联网后打开目标页时补交。</p>}
      {ready ? <GoalForm diagnosisScope={drafts.headers?.['X-Practice-Scope']} rev={rev} focus={focus} edit={edit} concepts={concepts} busy={busy} blocked={outdated} change={update} status={drafts.status}
        submit={save} cancel={() => exit(true)} park={drafts.available ? park : undefined} /> : <p role="status">正在核对工作区，读取成功后可编辑目标。</p>}
    </> : finishGuide ? null : <>
      {goalID ? <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn" onClick={clearGoal}>查看全部目标</button>
        {items && !list?.length && <span role="status" className="text-sm text-muted">原目标已移除或位于回收站。</span>}
      </div> : <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" disabled={!items || !drafts.headers || locked || busy} onClick={() => setExchanging(true)}>路线包</button>
        {Object.entries({ current: '我的目标', archived: '已归档', trashed: '回收站' }).map(([id, title]) =>
          <button key={id} className={'ui-btn ui-btn-sm ' + (scope === id ? 'ui-btn-primary' : '')} onClick={() => { setScope(id); setConceptID('') }}>{title}</button>)}
      </div>}
      {goalID && !!list?.length && <MaterialShelf key={goalID} rev={rev} goalID={goalID} />}
      {!goalID && concepts.length > 0 && <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn" onClick={() => setSearching(true)}>知识检索</button>
        <label htmlFor="practice-concept" className="text-sm text-muted">按知识点查看</label>
        <select id="practice-concept" className="ui-select max-w-full" value={selected?.id || ''} onChange={e => setConceptID(e.target.value)}>
          <option value="">全部知识点</option>
          {concepts.map(c => <option key={c.id} value={c.id}>{c.name} · {new Set(c.uses.map(u => u.goal)).size} 个目标 · {c.uses[0].title}</option>)}
        </select>
      </div>}
      {selected && <Card title={selected.name} description="汇总当前与已归档目标中的引用，各目标分别验收。">
        <button className="ui-btn" onClick={() => onMastery(selected.id)}>查看掌握度与依据</button>
        {selected.uses.map((u, i) => <p className="break-words py-1 text-sm" key={i}>{u.title} · {u.name} · {u.step}{u.source && ' · ' + u.source}</p>)}
      </Card>}
      {!goalID && scope === 'current' && !selected && <Card title="规划学习目标" description="从已有学习记录或模板开始。可先调整时间、学习顺序和验收条件。">
        <div className="flex flex-wrap gap-2"><button className="ui-btn" disabled={!items || busy} onClick={() => setPicking(true)}>整理历史记录</button>
          <a className="ui-btn" href="#practice/goals:start">学习引导</a>
          <a className="ui-btn" href="#practice/materials">从学习资料起草</a>
          <Extension name="research"><a className="ui-btn" href="#practice/research">从源码研究起草</a></Extension>
          <Extension name="workshop"><a className="ui-btn" href="#practice/workshop">从项目实战起草</a></Extension>
          <a className="ui-btn" href="#practice/library">从内容库起草</a><Extension name="subjects"><a className="ui-btn" href="#practice/subjects">学科模板</a></Extension><a className="ui-btn" href="#practice/tutor:route">用自然语言规划</a>{(['go', 'english'] as const).map(k =>
          <button className="ui-btn" key={k} disabled={!ready || busy} onClick={() => open(createEdit(k))}><Target size={15} />{templates[k].title}</button>)}</div>
      </Card>}
      {!ready && !loadError && <div className="ui-skeleton h-32 rounded-xl" />}
      {!goalID && list?.length === 0 && <p className="py-6 text-center text-sm text-muted">{scope === 'current' ? '还没有目标。你也可以直接刷题、看源码或复习卡片。' : '这里暂时没有目标'}</p>}
      {list?.map(item => {
        const g = item.goal
        // 仅对服务端已确认、无冲突的进行中目标提供入口。按版本重新挂载，避免切换路线后沿用旧的模型许可。
        const topicScope = drafts.headers?.['X-Practice-Scope']
        const steps = g.nodes.filter(n => !n.skip_reason).map(({ id, title, concept }) => ({ id, title, concept }))
        const receipts = item.history[0]?.material_batch
        const pending = withdrawal?.id === item.id && withdrawal.version === item.version ? withdrawal : undefined
        /** change 接收局部目标字段，返回保存任务。写入失败时展示错误，原投影不变。 */
        const change = (fields: Partial<Goal>) => save(revise(item, fields))
        return <Card key={item.id} title={g.title} description={[g.subject, templateTitle(g.template), labels[g.status], '每天 ' + g.minutes + ' 分钟', g.deadline && '截至 ' + g.deadline, ({ beginner: '刚入门', familiar: '了解基础', experienced: '有实践经验' } as Record<string,string>)[g.assessment] || '未评估'].filter(Boolean).join(' · ')}>
          <fieldset disabled={busy} className="min-w-0 space-y-3">
            {g.status !== 'trashed' && g.template?.startsWith('subject:') && <Extension name="subjects"><a className="ui-btn" href={'#practice/subjects:'+item.id}>查看学科训练进度</a></Extension>}
            {g.status !== 'trashed' && g.nodes.some(n => n.concept_id) && <div className="flex flex-wrap items-center gap-2 text-xs text-muted">掌握度
              {g.nodes.filter(n => n.concept_id).map(n => <button key={n.id} className="ui-btn ui-btn-sm" onClick={() => onMastery(n.concept_id!, g.subject)}>{n.concept}</button>)}
            </div>}
            {item.conflicts.map(id => {
              const branch = item.history.find(r => r.id === id)
              if (!branch) return null
              return <Notice key={id} tone="warn">
                <p>并发修订待处理 · {item.conflict_reasons?.[id] || '请核对两个版本'}</p>
                <p className="my-2 break-words">{branch.after.title} · {outline(branch.after).nodes.map(n => n.title).join(' → ')}</p>
                <details className="mb-2">
                  <summary className="cursor-pointer">逐项核对并发修改</summary>
                  <RevisionReview key={item.version} current={g} revision={branch.after} before={branch.before} conflict
                    edit={goal => open({ ...revise(item, goal), resolves: id })} />
                </details>
                <div className="flex flex-wrap gap-2">
                  <button className="ui-btn ui-btn-sm" onClick={() => open({ ...revise(item, {}), resolves: id })}>基于当前路线处理</button>
                  <button className="ui-btn ui-btn-sm" onClick={() => open({ ...revise(item, branch.after), resolves: id })}>基于并发分支处理</button>
                </div>
              </Notice>
            })}
            <RouteViews records={records} item={item} view={views[item.id] ?? 'list'}
              setView={mode => { setAnchor(undefined); setViews(prev => ({ ...prev, [item.id]: mode })) }}
              restore={anchor?.goal === item.id && anchor.previous !== item ? anchor.step : undefined} restored={() => setAnchor(undefined)}
              edit={id => { setFocus(id); open(revise(item, {})) }} />
            {topicScope && g.status === 'active' && !item.conflicts.length && steps.length > 0 &&
              <GoalPractice key={topicScope + '/' + item.version} workspace={{ scope: topicScope, lock: drafts.clear }}
                goal={{ id: item.id, version: item.version, steps }} />}
            <div className="space-y-2 border-t border-hairline pt-3 text-sm"><h3 className="font-medium">验收条件</h3>
              {checks(g.criteria).map(c => <label key={c} className="flex gap-2"><input type="checkbox" disabled={g.status !== 'active'} checked={g.accepted.includes(c)} onChange={e => change({ accepted: e.target.checked ? [...g.accepted, c] : g.accepted.filter(x => x !== c) })} />{c}</label>)}
            </div>
            <div className="flex flex-wrap gap-2">
              {g.status === 'active' ? <>
                <button className="ui-btn" onClick={() => open(revise(item, {}))}>编辑路线</button>
                <button className="ui-btn" onClick={() => change({ status: 'paused' })}>暂停</button>
                <button className="ui-btn" disabled={!checks(g.criteria).every(c => g.accepted.includes(c))} onClick={() => change({ status: 'completed' })}>完成目标</button>
              </> : <button className="ui-btn" onClick={() => change({ status: 'active' })}>{g.status === 'completed' ? '重新开启' : '恢复目标'}</button>}
              {!['archived', 'trashed'].includes(g.status) && <button className="ui-btn" onClick={() => change({ status: 'archived' })}>归档</button>}
              {g.status !== 'trashed' && <button className="ui-btn ui-btn-ghost" onClick={() => change({ status: 'trashed' })}>移入回收站</button>}
            </div>
            {g.status === 'paused' && <p className="text-xs text-muted">
              已停止为此目标新增建议。已有卡片仍会独立复习，暂停共享牌组会影响其他目标。
              <a className="ml-1 text-primary" href="#practice/cards">单独管理牌组暂停与恢复</a>
            </p>}
            {!!receipts?.length && item.history.length === 1 && g.status === 'active' && !item.conflicts.length &&
              <div className="space-y-2 border-t border-hairline pt-3 text-sm">
                {!pending ? <button className="ui-btn ui-btn-sm" onClick={() => setWithdrawal({ ...revise(item, { status: 'trashed' }), undo_batch: true })}>撤销资料目标批次</button> :
                  <Notice tone="warn">
                    <p>将「{g.title}」及其 {g.nodes.length} 个步骤移入回收站，解除本次在 {receipts.length} 份资料中建立的关联。资料、单独保存的卡片和学习记录都会保留。</p>
                    <p>资料已有新修订时整批停止。恢复目标后，如需关联请重新选择。</p>
                    <div className="mt-2 flex flex-wrap gap-2">
                      <button className="ui-btn ui-btn-sm" onClick={() => save(pending)}>确认撤销批次</button>
                      <button className="ui-btn ui-btn-sm" onClick={() => setWithdrawal(undefined)}>保留目标和关联</button>
                    </div>
                  </Notice>}
              </div>}
            {item.history.some(r => r.undo_batch) && g.status === 'trashed' &&
              <p className="text-xs text-muted">资料目标批次已撤销。恢复目标不会重新建立已解除的资料关联。</p>}
            {item.history.length > 1 && <details className="text-xs text-muted">
              <summary className="cursor-pointer">修订历史 · {item.history.length} 版{item.conflicts.length > 0 && ' · 含并发分支'}</summary>
              {[...item.history].reverse().map(({ id, after, before }) => <div key={id} className="mt-2 flex flex-wrap items-center justify-between gap-2">
                <span>{item.conflicts.includes(id) && '并发分支 · '}{after.title} · {after.minutes} 分钟 · {labels[after.status]} · {after.stages?.map(s => s.title).join(' / ')} {outline(after).nodes.map(n => n.title).join(' → ')}</span>
                <details className="w-full">
                  <summary className="cursor-pointer">比较与选择性恢复</summary>
                  <RevisionReview key={item.version} current={g} revision={after} before={before} conflict={item.conflicts.includes(id)}
                    edit={goal => open({ ...revise(item, goal), resolves: item.conflicts.includes(id) ? id : undefined })} />
                </details>
                <button className="ui-btn ui-btn-sm" onClick={() => open(revise(item, after))}>查看并恢复</button>
              </div>)}
            </details>}
          </fieldset>
        </Card>
      })}
    </>}
  </Page>
}
