/** 目标草稿恢复与并发核对。选择版本只改变当前编辑器，用户保存前不会建立目标、裁决修订或关联新成绩。 */
import { useState } from 'react'
import { Card, Notice, api } from './runtime'
import type { Edit, Goal } from './GoalsView'
import type { GoalCopy, useGoalDraft } from './goalDraft'
import { newID, errText } from './shared'
import { focusNames } from './study'

type Drafts = ReturnType<typeof useGoalDraft>
type Latest = { id: string; version: string; goal: Goal; conflicts: string[] }

/** GoalRecovery 接收本机草稿状态、是否正在写入和打开回调，返回当前身份可恢复的项目。未取得明确回执的操作不允许直接改写。 */
export function GoalRecovery({ drafts, busy, open }: { drafts: Drafts; busy: boolean; open: (entry: GoalCopy) => void }) {
  const pending = drafts.entries.filter(e => e.copy.state === 'pending').length
  if (!drafts.entries.length && !drafts.broken) return null
  return <Card title="本机目标草稿" description="仅在当前浏览器加密保存。草稿不参与同步或备份。清理站点数据或丢失原工作区密钥后无法恢复。">
    <fieldset disabled={busy || drafts.sending} className="min-w-0 space-y-2 text-sm">
      {!!pending && <div className="flex flex-wrap items-center justify-between gap-2">
        <p role="status">等待确认回执 · {pending} 项。联网后自动补交，收到回执前请勿重复创建。</p>
        <button className="ui-btn ui-btn-sm" onClick={() => void drafts.drain()}>重试补交</button>
      </div>}
      {drafts.broken > 0 && <Notice tone="warn">有 {drafts.broken} 份本机副本无法解密，已保留原数据。</Notice>}
      {[...drafts.entries].reverse().map(entry => {
        const { edit, at, reason, state } = entry.copy
        return <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline py-2" key={entry.name}>
          <div className="min-w-0 flex-1 basis-48 break-words">
            <strong>{edit.goal.title || '未命名目标'}</strong>
            <p className="text-xs text-muted">{state === 'pending' ? '待补交' : reason ? '待核对' : '未提交'} · {edit.version ? '修订' : '新建'} · {edit.goal.nodes.length} 步 · {new Date(at).toLocaleString()}</p>
            {reason && <p className="text-tone-warn">{reason}</p>}
          </div>
          {state !== 'pending' && <div className="flex gap-2">
            <button className="ui-btn ui-btn-sm" onClick={() => open(entry)}>继续编辑草稿</button>
            <button className="ui-btn ui-btn-sm" onClick={() => drafts.discard(entry)}>丢弃副本</button>
          </div>}
        </div>
      })}
    </fieldset>
  </Card>
}

// 目录与依赖、验收条件与勾选分别保持完整性。手动选择不允许组合出不存在的章节或直接覆盖另一端新增的达标证据。
const fields = { title: '目标名称', subject: '学科', deadline: '截止日期', minutes: '每天分钟', assessment: '起点', focus_mode: '专注方式', criteria: '验收条件', nodes: '路线与关联' }
type Part = keyof typeof fields

/** part 接收目标 g 和字段 key，返回供比较与复制的值对象。顺序有业务含义，保留步骤和目录顺序，不复制学习成绩。 */
function part(g: Goal, key: Part) {
  if (key === 'nodes') return { stages: g.stages, chapters: g.chapters, nodes: g.nodes }
  return { [key]: g[key] }
}

/** comparablePart 接收目标 Goal 与字段组 Part，返回用于比较的字符串。忽略对象属性顺序和缺省目录空值，保留课程顺序，不修改原稿。 */
function comparablePart(g: Goal, key: Part) {
  if (key !== 'nodes') return JSON.stringify(g[key])
  return JSON.stringify([
    (g.stages ?? []).map(s => [s.id,s.title]),
    (g.chapters ?? []).map(c => [c.id,c.stage,c.title]),
    g.nodes.map(n => [n.id,n.title,n.chapter,n.minutes,n.concept_id,n.concept,n.source,n.skip_reason,n.requires,n.record?.kind,n.record?.id]),
  ])
}

/** describe 接收目标和字段，返回可阅读的差异文本。关联只列出类型和标识，不主动读取外部记录。 */
function describe(g: Goal, key: Part) {
  if (key === 'nodes') {
    const names = new Map(g.nodes.map(n => [n.id, n.title]))
    return [
      ...(g.stages ?? []).map(stage => stage.title + ' · ' + (g.chapters ?? []).filter(c => c.stage === stage.id).map(c => c.title).join(' / ')),
      ...g.nodes.map((n,i) => [i+1 + '. ' + (n.title || '未命名步骤'), n.minutes + ' 分钟', g.chapters?.find(c => c.id === n.chapter)?.title,
        n.concept, n.concept_id && '知识点 ' + n.concept_id, n.source, n.record && n.record.kind + ' ' + n.record.id, n.skip_reason && '跳过 ' + n.skip_reason,
        n.requires.length && '前置 ' + n.requires.map(id => names.get(id) || id).join('、')].filter(Boolean).join(' · ')),
    ].join('\n')
  }
  if (key === 'focus_mode') return focusNames[g.focus_mode || 'free']
  if (key === 'assessment') return ({ beginner: '刚入门', familiar: '了解基础', experienced: '有实践经验' } as Record<string,string>)[g.assessment] || '未评估'
  return String(g[key] || '未填写')
}

/** GoalComparison 接收过期编辑、本机基线、最新目标、身份、重新编辑回调。返回差异和只读合并预览，网络或结构错误保留原稿。 */
export function GoalComparison({ edit, base, current, headers, change }: {
  edit: Edit; base?: Goal; current?: Latest; headers?: Record<string,string>; change: (v: Edit, base?: Goal) => void
}) {
  const [selected, select] = useState<Partial<Record<Part,'mine' | 'latest'>>>({})
  const [message, setMessage] = useState('')
  const [running, setRunning] = useState(false)
  const [proposal, setProposal] = useState<{ edit: Edit; goal: Goal }>()
  const latest = current?.goal
  const comparable = latest && latest.status === 'active' && edit.version && latest.template === edit.goal.template
  const different = (Object.keys(fields) as Part[]).filter(k => latest && comparablePart(edit.goal,k) !== comparablePart(latest,k))

  /** compare 无参数，主动提交两份输入进行只读三方合并。结果绑定发起时的编辑对象，编辑期间的新输入不会被迟到预览覆盖。 */
  async function compare() {
    if (!current || !base || running) return
    setRunning(true); setMessage(''); setProposal(undefined)
    try {
      const result = await api<{ goal: Goal; version: string }>('/api/practice/goals?compare=1', { method: 'POST', headers,
        body: JSON.stringify({ id: edit.id, version: current.version, base, draft: edit.goal }) })
      if (result.version === current.version) setProposal({ edit, goal: result.goal })
    } catch (e) { setMessage(errText(e, '暂时无法合并，请手动核对')) }
    finally { setRunning(false) }
  }

  /** apply 接收可选合并结果，或逐组采纳明确选中的本机内容。只沿用最新验收中仍存在的条件，重新分配操作号，不代替确认。 */
  function apply(merged?: Goal) {
    if (!current || !latest || !comparable) return
    const goal = { ...(merged || latest) }
    if (!merged) for (const key of different) {
      if (selected[key] === 'mine') Object.assign(goal, part(edit.goal, key))
    }
    const criteria = new Set(goal.criteria.split('\n').map(line => line.trim()))
    goal.accepted = latest.accepted.filter(line => criteria.has(line))
    change({ goal, version: current.version, id: current.id, operation: newID(),
      resolves: edit.resolves && current.conflicts.includes(edit.resolves) ? edit.resolves : undefined }, latest)
  }

  /** duplicate 无参数，返回空。为独立副本重建目标和操作号，清空验收与分支裁决，关联由保存用例逐条校验。随机源不可用时抛错。 */
  function duplicate() {
    const id = newID()
    // 新目标有独立的步骤身份，避免复用旧任务的进度。只保留知识点与学习记录的显式关联，由写入事务复查。
    const original = edit.goal
    const stages = new Map(original.stages?.map(s => [s.id, newID()]))
    const chapters = new Map(original.chapters?.map(c => [c.id, newID()]))
    const nodes = new Map(original.nodes.map(n => [n.id, newID()]))
    const goal: Goal = {
      ...original, status: 'active', accepted: [],
      stages: original.stages?.map(s => ({ ...s, id: stages.get(s.id)! })),
      chapters: original.chapters?.map(c => ({ ...c, id: chapters.get(c.id)!, stage: stages.get(c.stage) ?? c.stage })),
      nodes: original.nodes.map(n => ({ ...n, id: nodes.get(n.id)!, chapter: n.chapter && (chapters.get(n.chapter) ?? n.chapter),
        requires: n.requires.map(parent => nodes.get(parent) ?? parent) })),
    }
    change({ id, operation: id, version: '', goal })
  }

  return <Card title="核对目标版本" description="目标已变化或不再可用。草稿已保留，核对并带入编辑器后仍需另行确认。">
    <div className="space-y-3 text-sm">
      {latest && different.map(key => <div key={key} className="space-y-1">
        <strong>{fields[key]}</strong>
        <div className="grid gap-2 sm:grid-cols-2">
          {(['mine','latest'] as const).map(choice => <label key={choice} className="min-w-0 rounded-lg border border-hairline p-2">
            <span className="flex items-center gap-2">
              {comparable && <input type="radio" name={'goal-diff-' + key} checked={selected[key] === choice} onChange={() => select({ ...selected, [key]: choice })} />}
              {choice === 'mine' ? '本机草稿' : '最新版本'}
            </span>
            <span className="block max-h-52 overflow-auto whitespace-pre-wrap break-words text-xs text-muted">{describe(choice === 'mine' ? edit.goal : latest, key)}</span>
          </label>)}
        </div>
      </div>)}
      {comparable ? <>
        <p>继续沿用最新状态与仍适用的验收勾选。可以逐项选择。预览合并会把草稿和原版本发送至当前工作区比较，不会保存修订。</p>
        {message && <Notice tone="warn">{message}</Notice>}
        {proposal?.edit === edit && <div className="space-y-2 rounded-lg bg-surface-subtle p-3">
          <strong>合并预览 · 尚未保存</strong>
          {different.map(key => <p className="max-h-52 overflow-auto whitespace-pre-wrap break-words" key={key}>{fields[key]} · {describe(proposal.goal,key)}</p>)}
          <button className="ui-btn" onClick={() => apply(proposal.goal)}>采用合并草案</button>
        </div>}
        <div className="flex flex-wrap gap-2">
          {base && <button className="ui-btn" disabled={running} onClick={compare}>预览合并独立修改</button>}
          <button className="ui-btn" disabled={different.some(key => !selected[key])} onClick={() => apply()}>按选择继续编辑</button>
        </div>
      </> : <p>请先恢复原目标或核对最新列表。另建目标不会替换原版本或继承验收勾选。</p>}
      <button className="ui-btn ui-btn-sm" onClick={duplicate}>将草稿另存为新目标草案</button>
    </div>
  </Card>
}
