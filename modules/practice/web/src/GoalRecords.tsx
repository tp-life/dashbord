/** 学习记录只读选择器。草案只引用稳定操作号，原有成绩始终由刷题、卡片、训练和专注各自维护。 */
import { useEffect, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import { createEdit, newStep } from './GoalStart'
import type { Edit, Step } from './GoalsView'

const names = { attempt: '刷题作答', card_review: '卡片评分', submission: '专项训练', session: '专注会话' }
/** 仅类型和操作号可以写入目标，其他字段随来源变更重新查询。 */
export type RecordRef = { kind: keyof typeof names; id: string }
/** 在当前页面临时展示的来源摘要。成绩不能直接用于验收条件。 */
type Summary = RecordRef & { stamp: string; title: string; at: number; grade?: string; target?: string }
type Result = { items: Summary[]; total: number }

/** key 接收记录引用，返回含类型的去重键。编号由后端校验，类型中不含分隔符，无异常。 */
function key(r: RecordRef) { return r.kind + ':' + r.id }

/** reference 接收候选记录，返回仅含稳定键的普通对象，防止随扩展运算符将卡面或等级提交到目标。 */
function reference({ kind, id }: RecordRef): RecordRef { return { kind, id } }

/** query 接收来源筛选或批量标识，返回查询结果的异步任务。请求失败由调用方保留当前输入并提示。 */
function query(args: { refs?: RecordRef[]; kind?: string; search?: string; offset?: number }) {
  return api<Result>('/api/practice/goals/records', { method: 'POST', body: JSON.stringify(args) })
}

/** useRecords 接收当前可见步骤与实时刷新序号，返回来源索引及加载状态。跨端失效与网络故障分开展示。 */
export function useRecords(nodes: { record?: RecordRef }[], rev: number) {
  const refs = nodes.flatMap(n => n.record ? [reference(n.record)] : [])
  const signature = JSON.stringify([...new Map(refs.map(r => [key(r), r])).values()])
  const [state, setState] = useState<{ records: Map<string, Summary>; failure?: string; loading?: boolean }>({ records: new Map() })
  useEffect(() => {
    if (signature === '[]') return
    let stale = false
    const pending: RecordRef[] = JSON.parse(signature)
    /** load 无参数，分批解析当前引用并一次性更新。路由切换后丢弃迟到响应，故障时避免把未查询到的条目标为已删除。 */
    async function load() {
      setState({ records: new Map(), loading: true })
      try {
        const records = new Map<string, Summary>()
        while (pending.length && !stale) {
          const result = await query({ refs: pending.splice(0, 200) })
          for (const item of result.items) records.set(key(item), item)
        }
        if (!stale) setState({ records })
      } catch (e) {
        if (!stale) setState({ records: new Map(), failure: errText(e, '读取历史记录失败') })
      }
    }
    void load()
    return () => { stale = true }
  }, [signature, rev])
  return state
}

/** description 接收单条摘要，返回本机日期、类型和原评级。无评级时不推测通过情况。 */
export function description(r: Summary) {
  const grades: Record<string, string> = { easy: '轻松', good: '良好', hard: '困难', again: '需重练' }
  const grade = r.grade && '原评级 ' + (grades[r.grade] || r.grade)
  return [names[r.kind], new Date(r.at * 1000).toLocaleString(), grade].filter(Boolean).join(' · ')
}

/** action 接收已解析的记录，返回学习内目的地和操作名称。第三方 URL 与格式不符的旧标识仅展示，不执行。 */
function action(row: Summary) {
  const id = row.target
  if (!id || !/^[a-zA-Z0-9_.-]+$/.test(id)) return
  switch (row.kind) {
    case 'attempt': return ['#practice/retest:' + id, '独立复测']
    case 'card_review': return ['#practice/cards:' + id, '查看原卡']
    case 'submission': return ['#practice/feedback:' + id, '查看作答']
    case 'session': return ['#practice/reports:' + id, '会话报告']
  }
}

/** recordLink 接收可选记录标识和本机解析结果，返回可打开的学习内地址。失效或未解析时不提供操作。 */
export function recordLink(ref: RecordRef | undefined, state: ReturnType<typeof useRecords>) {
  const row = ref && state.records.get(key(ref))
  return row && action(row)?.[0]
}

/** RecordInfo 接收步骤引用、解析状态及可选导航、精简标志，返回来源和导航。按规划日展示成果时省略本机开始日期，避免跨日会话出现两个日期。编辑时不提供离页入口以保护草案。 */
export function RecordInfo({ record, state, navigate, brief }: { record: RecordRef; state: ReturnType<typeof useRecords>; navigate?: boolean; brief?: boolean }) {
  const row = state.records.get(key(record))
  const link = navigate && row && action(row)
  return <div className="w-full min-w-0 space-y-1 rounded-lg bg-surface-subtle px-3 py-2 text-xs">
    <p className="text-muted">{row ? (brief ? names[row.kind] : description(row)) : names[record.kind] + ' · ' + (state.loading ? '正在核对…' : state.failure || '记录已撤回、不可用或尚未同步')}</p>
    {row && <div className="flex flex-wrap items-baseline gap-2">
      <span className="min-w-0 flex-1 break-words">{row.title}</span>
      {link && <a href={link[0]} className="text-primary underline">{link[1]}</a>}
    </div>}
  </div>
}

/** recordSteps 接收用户勾选的来源，按勾选顺序生成互相独立的复习任务。标题只带类型和日期，不将卡面或题干复制进长期修订。 */
export function recordSteps(rows: Summary[]): Step[] {
  const tasks = {
    attempt: ['独立重做原题', 25], card_review: ['闭卷回忆并核对卡片', 5],
    submission: ['重做专项练习并复盘', 15], session: ['复述上次学习的关键点', 10],
  } as const
  return rows.map(row => {
    const [title, minutes] = tasks[row.kind]
    return { ...newStep(title + ' · ' + new Date(row.at * 1000).toLocaleDateString()), minutes, record: reference(row) }
  })
}

/** fromRecords 接收已选记录，返回未保存的初始编辑对象，无成绩或自动验收。随机标识生成失败沿用浏览器错误。 */
export function fromRecords(rows: Summary[]): Edit {
  const draft = createEdit()
  const goal = draft.goal
  goal.template = 'history'
  goal.subject = rows.every(row => row.kind === rows[0].kind) ? names[rows[0].kind] : '综合复习'
  goal.title = '复盘' + goal.subject + '记录'
  goal.criteria = '能独立重现关键步骤\n能解释原先的疑问和改进方法'
  goal.nodes = recordSteps(rows)
  return draft
}

/** RecordPicker 接收已关联步骤、剩余容量、刷新序号及选择和关闭回调，返回可筛选的历史列表。选择只更新草案，取消无副作用。 */
export function RecordPicker({ nodes, limit, rev, accept, close, memory }: {
  nodes: { record?: RecordRef }[]; memory?: boolean; limit: number; rev: number; accept: (rows: Summary[]) => void; close: () => void
}) {
  const [picked, select] = useState<Summary[]>([])
  const [kind, filter] = useState('')
  const [search, setSearch] = useState('')
  const [offset, page] = useState(0)
  const [data, setData] = useState<Result>()
  const [error, setError] = useState('')
  const [reload, refresh] = useState(0)
  const used = new Set(nodes.flatMap(node => node.record ? [key(node.record)] : []))
  useEffect(() => {
    let stale = false
    setData(undefined)
    setError('')
    // 输入停止后再读取，快速切换类型时旧响应不能覆盖新筛选。已勾选项跨页保留，保存时再核对撤回。
    const timer = window.setTimeout(() => {
      query({ kind, search: search.trim(), offset }).then(result => {
        if (!stale) setData(result)
      }).catch(e => { if (!stale) setError(errText(e, '读取学习记录失败')) })
    }, search ? 220 : 0)
    return () => { stale = true; window.clearTimeout(timer) }
  }, [kind, search, offset, reload, rev])
  return <Dialog open title={memory ? '选择记忆依据' : '从历史记录整理目标'} description={memory ? '只关联操作编号与版本。选中后仍需另行允许本机统计，题干、卡面和原始作答不会发给导师。' : '只建立关联，保留原评分。不会标记步骤完成、重新计分或复制答案。面试和未交卷的训练不在此列。'}
    onClose={close} footer={<>
      <button className="ui-btn" onClick={close}>取消</button>
      <button className="ui-btn ui-btn-primary" disabled={!picked.length || !!error} onClick={() => accept(picked)}>
        {memory ? '关联所选依据' : nodes.length ? '加入草案' : '预览路线'}（{picked.length}）
      </button>
    </>}>
    <div className="space-y-3 text-sm">
      <div className="flex flex-wrap gap-2">
        <select className="ui-select" aria-label="历史记录类型" value={kind} onChange={e => { filter(e.target.value); page(0) }}>
          <option value="">全部记录</option>
          {Object.entries(names).map(([k, name]) => <option key={k} value={k}>{name}</option>)}
        </select>
        <input className="ui-input min-w-0 flex-1" aria-label="搜索历史记录" placeholder="搜索题目标识、卡片或任务" maxLength={100}
          value={search} onChange={e => { setSearch(e.target.value); page(0) }} />
      </div>
      {picked.length > 0 && <div className="flex items-center justify-between text-xs text-muted">
        <span>按勾选顺序添加 · 已选 {picked.length}/{limit}</span>
        <button className="underline" onClick={() => select([])}>清空选择</button>
      </div>}
      {error ? <Notice tone="error">{error} <button className="underline" onClick={() => refresh(x => x + 1)}>重试</button></Notice> :
        !data ? <div className="ui-skeleton h-24 rounded-lg" /> : <>
          <div className="max-h-[43vh] divide-y divide-hairline overflow-y-auto">
            {!data.items.length && <p className="py-5 text-muted">没有可关联的记录。可以调整筛选，或先自由练习。</p>}
            {data.items.map(r => {
              const id = key(r)
              const checked = picked.some(item => key(item) === id)
              return <label key={id} className="flex cursor-pointer items-start gap-3 py-3">
                <input className="mt-1" type="checkbox" checked={checked || used.has(id)} disabled={used.has(id) || (!checked && picked.length >= limit)}
                  onChange={() => select(checked ? picked.filter(item => key(item) !== id) : [...picked, r])}/>
                <span className="min-w-0 break-words">{r.title}
                  <span className="mt-1 block text-xs text-muted">{description(r)}{used.has(id) && ' · 已关联'}</span>
                </span>
              </label>
            })}
          </div>
          <div className="flex items-center justify-between gap-2 text-xs text-muted">
            <button className="ui-btn ui-btn-sm" disabled={!offset} onClick={() => page(Math.max(0, offset - 20))}>上一页</button>
            共 {data.total} 条
            <button className="ui-btn ui-btn-sm" disabled={offset + data.items.length >= data.total} onClick={() => page(offset + 20)}>下一页</button>
          </div>
        </>}
    </div>
  </Dialog>
}
