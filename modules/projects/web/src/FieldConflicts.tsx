/** 项目页冲突处理。只读取有争议的字段，草稿留在当前窗口，不把两端快照写入浏览器存储。 */
import { useEffect, useRef, useState } from 'react'
import { taskTypeLabel } from './taskTypes'
import { semanticNames, type BoardColumn } from './boardColumns'
import { stageLabel } from './projectList'
import { GitMerge } from 'lucide-react'
import { NO_REMINDER, PRIORITY_LABEL, STATUS_LABEL, type TaskStatus } from './api'
import { api, Dialog, Notice, useLiveEvent, useShell } from './runtime'

const path = '/api/projects-hub/field-conflicts'
const kinds = { iteration: '迭代', requirement: '需求', group: '项目组', project: '项目', milestone: '里程碑', task: '任务' }
const versions = { current: '保留当前', local: '冲突时的本机', remote: '冲突时的远端' }
type Version = keyof typeof versions
type Choice = { source: Version | 'edit' | 'unassign'; text?: string }
type Summary = { id: string; summary: string; at: string; kind: keyof typeof kinds }
type List = { items: Summary[]; other: number; limited: boolean; total: number; next: string }
/** 候选由服务端按原始冲突解析。只提交选择来源，不能从浏览器提交另一个组标识。 */
type GroupOption = {
  id: string
  name?: string
  status: 'unassigned' | 'active' | 'missing' | 'dissolved' | 'retired'
  selectable: boolean
}
type Row = { key: string; label: string; protected: boolean; editable: boolean; membership?: Record<Version, GroupOption> } & Partial<Record<Version, Record<string, unknown>>>
type Review = { id: string; token: string; rows: Row[] }

/** 将 key（协议字段名）和 value（只读值）转换成中文对照文本，返回字符串。未知值按文本展示，不执行链接或命令。 */
function displayValue(key: string, value: unknown): string {
  if (key === 'timing' && value && typeof value === 'object') {
    const timing = value as { minutes?: number; earliest?: string }
    return [timing.minutes ? timing.minutes + ' 分钟' : '未估算', timing.earliest ? new Date(timing.earliest).toLocaleString() : '不限开始时间'].join(' · ')
  }
  if (key === 'ending' && value && typeof value === 'object') {
    const result = value as import('./api').IterationResult
    const choices = { next: '下一期', backlog: '待规划', keep: '保留原归属' }
    return [result.next_id && '下一期 · ' + result.next_id,
      ...Object.entries(result.decisions).map(([id, choice]) => id + ' · ' + choices[choice])].filter(Boolean).join('\n') || '已结束，无未完成项'
  }
  if (key === 'checklist' && value && typeof value === 'object') {
    return Object.entries(value as Record<string, { text?: string; done?: boolean; deleted?: boolean; position?: number }>)
      .sort(([a, x], [b, y]) => (x.position ?? 0) - (y.position ?? 0) || a.localeCompare(b))
      .map(([id, item]) => item.deleted ? '已移除 · ' + id : (item.done ? '已勾选 · ' : '未勾选 · ') + item.text).join('\n') || '无检查项'
  }
  if (key === 'task_type') return taskTypeLabel(String(value || ''))
  if (value == null || value === '') return '已清空'
  if (Array.isArray(value)) {
    if (key === 'columns') return (value as BoardColumn[]).map(c => c.name + ' · ' + semanticNames[c.semantic]).join('\n')
    if (key === 'links') return value.map(link => [link.label, link.url].filter(Boolean).join(' · ')).join('\n') || '无链接'
    return value.join('、') || '无'
  }
  // 两份暂停记录可能来自不同的阶段，人工核对时必须展示恢复目标。
  if (key === 'stage' && typeof value === 'string') {
    return value.startsWith('paused:') ? '暂停，恢复到' + stageLabel(value.slice(7)) : stageLabel(value)
  }
  if (key === 'weight') return '权重 ' + value
  if (key === 'end_reason') return value === 'cancelled' ? '已取消' : String(value)
  if (key === 'status') return STATUS_LABEL[value as TaskStatus] || String(value)
  if (key === 'priority') return PRIORITY_LABEL[Number(value)] ?? String(value)
  if (key === 'remind_minutes') return value === NO_REMINDER ? '不提醒' : value === 0 ? '到期提醒' : '提前 ' + value + ' 分钟'
  if (key === 'sort_order') return '位置 ' + value
  if (key === 'closed_by_commit') return '关闭提交 ' + value
  if (key === 'all_day') return value ? '全天' : '指定时间'
  if (key === 'due_at' || key === 'done_at') return (key === 'due_at' ? '截止 ' : '结束于 ') + new Date(String(value)).toLocaleString()
  if (typeof value === 'boolean') return value ? '是' : '否'
  return String(value)
}

/** 接收 option（组候选），返回可区分同名组的文字。未知状态保留原标识供人工核对，不推断该组已删除。 */
function groupLabel(option: GroupOption): string {
  if (option.status === 'unassigned') return '未分组'
  const status = {
    active: '可用',
    dissolved: '已解散',
    missing: '本机尚未收到此组',
    retired: '已永久清理',
  }[option.status]
  return [option.name, status || '状态未知', option.id].filter(Boolean).join('\n')
}

/** 接收 row（字段组）、choice（当前选择）与 select（选择回调），返回可用键盘操作的选择区，无外部写入或异常。 */
function CompareRow({ row, choice, select }: { row: Row; choice?: Choice; select: (value: Choice) => void }) {
  // 临时切换到已有版本进行比较时保留手写内容。重新读取后组件随预览卸载，旧草稿不会跨冲突复用。
  const [draft, setDraft] = useState(() => String(row.current?.[row.key] ?? ''))
  return <fieldset className="min-w-0 space-y-2 border-b border-hairline pb-4">
    <legend className="mb-2 text-sm font-medium">{row.label}</legend>
    {row.protected && <p className="text-xs text-muted">此处不展示配置或凭据。需要恢复历史配置时，请在设置的同步冲突中心核对。</p>}
    <div className="grid gap-2 sm:grid-cols-3">
      {(Object.keys(versions) as Version[]).map(source => {
        if (row.protected && source !== 'current') return null
        const option = row.membership?.[source]
        const disabled = !!option && !option.selectable
        const values = Object.entries(row[source] ?? {})
        return <label key={source} className={'min-w-0 rounded-md border p-2 text-xs ' +
          (disabled ? 'cursor-not-allowed bg-black/[.025] ' : 'cursor-pointer ') +
          (choice?.source === source ? 'border-accent bg-accent/5' : 'border-hairline')}>
          <span className="flex items-center gap-1.5 font-medium">
            <input type="radio" name={row.key} disabled={disabled} checked={choice?.source === source} onChange={() => select({ source })} />
            {versions[source]}
          </span>
          {!row.protected && <span className="mt-2 block max-h-40 overflow-auto whitespace-pre-wrap break-words text-muted [overflow-wrap:anywhere]">
            {option ? groupLabel(option) : values.map(([key, value]) => displayValue(key, value)).join('\n') || (row.key === 'task_type' ? '通用' : '已清空')}
            {disabled && <span className="mt-1 block">暂不可选</span>}
          </span>}
        </label>
      })}
    </div>
    {row.membership && <div className="space-y-1 text-xs">
      <p className="text-muted">可保留原关联。移入其他组时，该组须在本机可用。已解散的组可先从回收站恢复。</p>
      {row.membership.current.id && row.membership.local.id && row.membership.remote.id &&
        <label className="flex items-center gap-1.5">
          <input type="radio" name={row.key} checked={choice?.source === 'unassign'}
            onChange={() => select({ source: 'unassign' })} /> 解除关联，移到未分组
        </label>}
    </div>}
    {row.editable && <>
      <label className="flex items-center gap-1.5 text-xs">
        <input type="radio" name={row.key} checked={choice?.source === 'edit'}
          onChange={() => select({ source: 'edit', text: draft })} /> 手动合并
      </label>
      {choice?.source === 'edit' && <textarea className="ui-input w-full" aria-label={'合并后的' + row.label}
        rows={row.key === 'description' ? 5 : 2} value={choice.text ?? ''}
        onChange={event => {
          setDraft(event.target.value)
          select({ source: 'edit', text: event.target.value })
        }} />}
    </>}
  </fieldset>
}

/** 接收 item（冲突摘要）、back（返回列表）及 done（保存后刷新回调），返回独立预览窗口。
 * 读取可取消，提交不自动重试。过期或写入未确认时保留草稿，用户明确重读后才替换。 */
function ReviewDialog({ item, back, done }: { item: Summary; back: () => void; done: () => void }) {
  const url = path + '/' + encodeURIComponent(item.id)
  const [review, setReview] = useState<Review>()
  const [choices, setChoices] = useState<Record<string, Choice>>({})
  const [revision, setRevision] = useState(0)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const mounted = useRef(false)
  const writing = useRef(false)
  useEffect(() => {
    const controller = new AbortController()
    mounted.current = true
    setError('')
    setReview(undefined)
    setChoices({})
    void api<Review>(url, { signal: controller.signal }).then(result => {
      if (controller.signal.aborted) return
      // 空组会让 every 直接通过，重名组会共用一个选择。两者都不能代表已逐组核对。
      if (result?.id !== item.id || typeof result.token !== 'string' || !result.token.trim() ||
          !Array.isArray(result.rows) || !result.rows.length ||
          result.rows.some(row => typeof row?.key !== 'string' || !row.key.trim()) ||
          new Set(result.rows.map(row => row.key)).size !== result.rows.length) {
        throw new Error('冲突预览不完整，请重新读取')
      }
      setReview(result)
    }).catch(e => {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : '冲突读取失败')
    })
    return () => { mounted.current = false; controller.abort() }
  }, [revision, url, item.id])

  const ready = review?.rows.every(row => {
    const choice = choices[row.key]
    return choice && (choice.source !== 'edit' || row.key === 'description' || !!choice.text?.trim())
  })
  /** 无参数，返回提交 Promise。仅发送逐组选择和手动输入，服务器从账本读取原值。错误在当前窗口处理。 */
  async function save() {
    if (!ready || !review || writing.current || error) return
    writing.current = true
    setSaving(true)
    try {
      const result = await api<{ id: string; ok: boolean; warning?: string }>(url, {
        method: 'POST', body: JSON.stringify({ token: review.token, choices }),
      })
      if (!mounted.current) return
      if (result?.id === review.id && result.ok === true && !result.warning) done()
      else setError(result?.id === review.id && typeof result.warning === 'string' && result.warning || '结果未确认，请重新核对')
    } catch (e) {
      if (mounted.current) setError(e instanceof Error ? e.message : '保存未确认，请重新核对')
    } finally {
      writing.current = false
      if (mounted.current) setSaving(false)
    }
  }
  return <Dialog title={'处理' + kinds[item.kind] + '冲突'} description={item.summary}
    onClose={() => { if (!writing.current) back() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={saving} onClick={back}>返回列表</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={saving || !ready || !!error} onClick={() => void save()}>
        {saving ? '保存中…' : '保存选择并解决冲突'}
      </button>
    </>}>
    <div className="max-h-[56vh] space-y-4 overflow-y-auto">
      {error && <Notice tone="error">{error} <button className="ui-btn" type="button" disabled={saving}
        onClick={() => setRevision(n => n + 1)}>{review ? '放弃草稿并重读' : '重新读取'}</button></Notice>}
      {!review && !error && <p role="status">正在读取当前版本…</p>}
      {review && <fieldset disabled={saving} className="min-w-0 space-y-4">
        <p className="text-xs text-muted">逐项选择要保留的值。没有争议的字段保持当前内容，回收状态不变。</p>
        {review.rows.map(row => <CompareRow key={revision + '/' + row.key} row={row} choice={choices[row.key]}
          select={choice => setChoices(prev => ({ ...prev, [row.key]: choice }))} />)}
      </fieldset>}
    </div>
  </Dialog>
}

/** 接收 onReload（项目列表异步刷新函数），返回冲突入口与按需加载的列表。刷新失败可重试，事件不会重置正在编辑的内容。 */
export function FieldConflicts({ onReload }: { onReload: () => Promise<void> }) {
  const { notify } = useShell()
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState<Summary>()
  const [list, setList] = useState<List>()
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  // 只保留分页游标，不把已翻过的冲突摘要长期堆在浏览器。返回详情所在页时重读该页。
  const [history, setHistory] = useState<string[]>([])
  const after = history[history.length - 1] ?? ''
  /** 无参数，无返回值。光标过期或列表主动刷新时从第一页开始，取消在途请求由读取副作用负责。 */
  function restart() {
    setHistory([])
    setRevision(n => n + 1)
  }
  useLiveEvent(event => {
    if (open && !active && ['sync.conflict', 'projects.changed', 'reset'].includes(event.type)) setRevision(n => n + 1)
  })
  useEffect(() => {
    if (!open || active) return
    const controller = new AbortController()
    setList(undefined)
    setError('')
    const query = after ? '?' + new URLSearchParams({ after }) : ''
    void api<List>(path + query, { signal: controller.signal }).then(result => {
      if (controller.signal.aborted) return
      // 最后一页的唯一一条被解决后，回到上一页。若其间游标也失效，保留手动返回首页入口。
      if (after && result.items.length === 0) setHistory(previous => previous.slice(0, -1))
      else setList(result)
    }).catch(e => {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : '冲突列表读取失败')
    })
    return () => controller.abort()
  }, [open, active, revision, after])
  /** 无参数，无返回值。保存后返回列表并刷新项目，刷新失败不重复提交决议。 */
  function saved() {
    setActive(undefined)
    notify('已处理字段冲突')
    void onReload().catch(() => notify('项目列表刷新失败，请重新加载', true))
  }
  return <>
    <button type="button" className="ui-btn" onClick={() => { restart(); setOpen(true) }}><GitMerge className="h-3.5 w-3.5" /> 同步冲突</button>
    {active ? <ReviewDialog key={active.id} item={active} back={() => setActive(undefined)} done={saved} /> : open &&
      <Dialog title="项目同步冲突" description="核对项目组、项目、任务和里程碑的离线修改。" onClose={() => setOpen(false)}
        footer={<button type="button" className="ui-btn" onClick={() => setOpen(false)}>关闭</button>}>
        <div className="max-h-[55vh] space-y-2 overflow-auto">
          {error && <Notice tone="error">{error} <button className="ui-btn" type="button" onClick={restart}>{after ? '重新读取第一页' : '重试'}</button></Notice>}
          {!list && !error && <p role="status">正在读取冲突…</p>}
          {list && !list.items.length && <p className="py-4 text-center text-sm text-muted">当前列表没有待处理的字段冲突</p>}
          {list && (list.other > 0 || list.limited) && <p className="text-xs text-muted">
            {list.limited && '当前宿主最多读取 200 条未解决记录，可能还有更早的冲突。'}{list.other > 0 && '另有 ' + list.other + ' 条记录请在设置的同步冲突中心处理。'}
          </p>}
          {list && (after || list.next) && <nav aria-label="字段冲突分页" className="flex flex-wrap items-center justify-between gap-2">
            <button type="button" className="ui-btn" disabled={!after} onClick={() => setHistory(previous => previous.slice(0, -1))}>上一页</button>
            <span className="text-xs text-muted">第 {history.length + 1} 页 · {list.limited ? '已读取' : '共'} {list.total} 条字段冲突</span>
            <button type="button" className="ui-btn" disabled={!list.next} onClick={() => setHistory(previous => [...previous, list.next])}>下一页</button>
          </nav>}
          {list?.items.map(item => <button key={item.id} type="button" onClick={() => setActive(item)}
            className="block w-full rounded-md border border-hairline p-3 text-left text-sm hover:bg-accent/5">
            <span className="mb-1 block text-xs text-muted">{kinds[item.kind]} · {new Date(item.at).toLocaleString()}</span>
            {item.summary}
          </button>)}
        </div>
      </Dialog>}
  </>
}
