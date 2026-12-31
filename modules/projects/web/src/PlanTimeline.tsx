/** 项目计划日期与执行时间互相独立。甘特图只在展开时请求，桌面拖动和手机日期输入都要经过同一份服务端预览。 */
import { useCallback, useLayoutEffect, useMemo, useRef, useState, type DragEvent } from 'react'
import { api, Dialog, Field, Notice, useLiveEvent, useShell } from './runtime'
import { useResourceSuspension } from './useResourceVisibility'
import { useTaskSnapshot } from './useTaskSnapshot'
import { TaskSegments } from './TaskWindow'
import { verifyTimelineReceipt, type Span, type Proposal } from './timelineReceipt'

type Row = {
  id: string; number: number; title: string; project: string; project_id: string; closed: boolean
  span: Span | null; before: string[]; due?: string; milestone?: string
}
type Marker = { id: string; title: string; project: string; day?: string }
type Timeline = { version: string; group?: string; rows: Row[]; markers: Marker[] }
type Edit = { row: Row; span: Span; version: string }
const days = 28

/** 无参数，返回浏览器本地今日的日期键，无异常。仅此处需要本机时区，后续按自然日计算。 */
function today() {
  const d = new Date()
  return [String(d.getFullYear()).padStart(4, '0'), String(d.getMonth() + 1).padStart(2, '0'), String(d.getDate()).padStart(2, '0')].join('-')
}

/** 输入 day（日期键）、count（有符号天数），返回移动后的日期键。按协调世界时运算以免夏令时改变日跨度。 */
function add(day: string, count: number) {
  const date = new Date(day + 'T00:00:00Z')
  date.setUTCDate(date.getUTCDate() + count)
  return date.toISOString().slice(0, 10)
}

/** 接收 first、last（有效自然日），返回日期差，不包含首日，无异常。 */
function offset(first: string, last: string) {
  return (Date.parse(last) - Date.parse(first)) / 86400000
}

/** 接收 span（可空计划区间），返回包含年份的日期说明，无异常。 */
function describe(span: Span | null) {
  if (!span) return '未计划'
  return span.start === span.end ? span.start : span.start + ' 至 ' + span.end
}

/** 按 row（任务）、rows（范围内任务索引）及 marker（可选目标）返回依赖与日期冲突提示。范围之外不请求私有信息。 */
function warnings(row: Row, rows: Map<string, Row>, marker?: Marker) {
  const messages = new Set<string>()
  for (const key of row.before) {
    const parent = rows.get(key)
    if (!parent) messages.add('前置项在范围外或不可用')
    else if (!parent.closed && !parent.span) messages.add('前置项未计划')
    else if (!parent.closed && row.span && parent.span && parent.span.end >= row.span.start) messages.add('与前置日期重叠')
  }
  if (row.span && row.due && row.span.end > row.due) messages.add('超过截止日')
  if (row.span && marker?.day && row.span.end > marker.day) messages.add('超过里程碑')
  return [...messages].join(' · ')
}

/** 接收 project（项目键）、reload（刷新看板回调），返回折叠入口。收起后卸载视图，不持久化浏览范围。 */
export function PlanTimeline({ project, reload }: { project: string; reload: () => Promise<void> }) {
  const [open, setOpen] = useState(false)
  return <section className="ui-card space-y-3 p-3">
    <button type="button" className="flex w-full items-center justify-between text-sm font-medium" aria-expanded={open}
      onClick={() => setOpen(!open)}>计划甘特图<span className="text-xs text-muted">{open ? '收起' : '按项目或项目组查看 →'}</span></button>
    {open && <Chart key={project} project={project} reload={reload} />}
  </section>
}

/** 接收 project（项目键）及 reload（刷新回调），返回桌面甘特图或手机时间线。读取失败仍可切回单项目，旧版本禁止提交。 */
function Chart({ project, reload }: { project: string; reload: () => Promise<void> }) {
  const [group, setGroup] = useState(false)
  const [first, setFirst] = useState(() => add(today(), -3))
  const [edit, setEdit] = useState<Edit>()
  const [query, setQuery] = useState('')
  const [dragged, setDragged] = useState<string>()
  const viewport = useRef<HTMLDivElement>(null)
  const drag = useRef<{ id: string; x: number; version: string } | null>(null)
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/plan/timeline' + (group ? '?scope=group' : '')
  /** 接收 signal（取消信号），返回当前范围快照，网络异常由通用快照入口处理。 */
  const read = useCallback((signal: AbortSignal) => api<Timeline>(path, { signal, cache: 'no-store' }), [path])
  /** 无参数、返回值或异常。立即使旧拖动坐标失效，再解除分段挂载对原行的保留。 */
  const endDrag = useCallback(() => {
    drag.current = null
    setDragged(undefined)
  }, [])
  /** 无参数、返回值或异常。关闭改期窗口时保留当前检索，便于返回同一条任务。 */
  const clear = useCallback(() => {
    endDrag()
    setEdit(undefined)
  }, [endDrag])
  /** 无参数、返回值或异常。切换项目组或撤权后清除旧范围中的本地输入，不保留曾查询的任务内容。 */
  const clearScope = useCallback(() => {
    clear()
    setQuery('')
  }, [clear])
  // 跨标签或离线时可能没有拖动结束事件。旧坐标不能参与后续另一轮放置。
  useResourceSuspension(endDrag)
  const { data, error, load } = useTaskSnapshot(read, clearScope)
  const rows = useMemo(() => new Map(data?.rows.map(row => [row.id, row] as const)), [data])
  const markers = useMemo(() => new Map(data?.markers.map(m => [m.id, m] as const)), [data])
  // 分段后浏览器的页内查找无法匹配未挂载行。检索覆盖整个快照，前置关系、冲突与顺延批准
  // 始终使用上面的完整索引。项目组内任务号可重复，精确查号时保留所有同号任务及其项目名。
  const filter = query.trim().toLowerCase()
  /** 无参数，返回匹配的行并保持服务端顺序。尚无快照时返回空数组，无异常。 */
  const visible = useMemo(() => {
    if (!data || !filter) return data?.rows ?? []
    if (/^#\d+$/.test(filter)) return data.rows.filter(row => '#' + row.number === filter)
    return data.rows.filter(row => row.title.toLowerCase().includes(filter) || row.project.toLowerCase().includes(filter))
  }, [data, filter])
  // 仅筛选改变时回到纵向开头。保留横向日期位置，普通刷新不能打断滚动或改期后的定位。
  useLayoutEffect(() => {
    if (viewport.current) viewport.current.scrollTop = 0
  }, [filter])
  /** 接收 value（本机检索字符串），无返回值或异常。行集即将变化，旧拖动坐标不可继续使用。 */
  function search(value: string) {
    endDrag()
    setQuery(value)
  }
  const dates = Array.from({ length: days }, (_, index) => add(first, index))
  /** 接收 row（当前任务）与 delta（自然日移动量），只构造草稿。未排期项从今日开始，已结束或失效任务不可拖动。 */
  function open(row: Row, delta = 0) {
    if (!data || error || row.closed) return
    const start = row.span?.start ?? today()
    setEdit({ row, version: data.version, span: { start: add(start, delta), end: add(row.span?.end ?? start, delta) } })
  }
  /** 接收 row（任务）和 event（同一行放置事件），按轨道宽度换算位移。忽略外来拖动与跨行放置，无返回值。 */
  function drop(row: Row, event: DragEvent<HTMLDivElement>) {
    event.preventDefault()
    const prior = drag.current
    endDrag()
    if (!prior || prior.id !== row.id || prior.version !== data?.version) return
    const delta = Math.round((event.clientX - prior.x) * days / event.currentTarget.clientWidth)
    if (delta) open(row, delta)
  }
  /** 无参数或返回值。成功提交后分别刷新甘特图和原看板，避免与确认前的旧快照混用。 */
  function refresh() {
    clear()
    void load()
    void reload()
  }
  return <>
    <div className="flex flex-wrap items-center gap-2 text-xs">
      <button type="button" className="ui-btn" disabled={!group && !data?.group} onClick={() => { clearScope(); setGroup(!group) }}>
        {group ? '返回当前项目' : data?.group ? '查看项目组 · ' + data.group : '当前项目'}
      </button>
      <button type="button" className="ui-btn" onClick={() => void load()}>刷新</button>
      <span className="text-muted">仅调整计划，不移动日程或提醒。</span>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {!data && !error && <p className="text-xs text-muted">正在读取计划…</p>}
    {data && <>
      <div className="hidden flex-wrap items-center gap-2 text-xs md:flex">
        <button type="button" className="ui-btn" onClick={() => setFirst(add(first, -days))}>前四周</button>
        <button type="button" className="ui-btn" onClick={() => setFirst(add(today(), -3))}>今天</button>
        <button type="button" className="ui-btn" onClick={() => setFirst(add(first, days))}>后四周</button>
        <span>{first} 至 {dates[days - 1]} · 拖动计划条预览改期</span>
      </div>
      {!!data.markers.length && <div className="flex flex-wrap gap-2">
        {data.markers.map(m => <button key={m.id} type="button" className="text-xs text-primary" disabled={!m.day}
          onClick={() => m.day && setFirst(add(m.day, -14))}>◆ {group && m.project + ' · '}{m.title} · {m.day || '未定日期'}</button>)}
      </div>}
      {(data.rows.length > 0 || !!query) && <div className="flex flex-wrap items-center gap-2 text-xs">
        <input type="search" className="ui-input min-w-0 flex-1" aria-label="筛选甘特图任务"
          placeholder="任务标题、项目名或 #编号" value={query}
          onChange={event => search(event.target.value)} />
        <span aria-live="polite" className="text-muted">{visible.length} / {data.rows.length} 项</span>
        {query && <button type="button" className="ui-btn" onClick={() => search('')}>清除筛选</button>}
      </div>}
      {filter && <p className="text-xs text-muted">顺延预览也会列出受影响的隐藏任务。</p>}
      {!visible.length && <p className="text-xs text-muted">{data.rows.length ? '没有匹配的任务' : '暂无任务'}</p>}
      <div ref={viewport} data-task-scroll="" className="max-h-[55vh] overflow-auto">
        <div className="sticky top-0 z-10 hidden min-w-[780px] grid-cols-[230px_1fr] bg-surface py-2 text-xs md:grid">
          <span>任务与前置关系</span>
          <div className="flex">{dates.map(day => <span key={day} title={day} className={'flex-1 text-center ' +
            (day === today() ? 'font-semibold text-primary' : 'text-muted')}>{day.slice(-2)}</span>)}</div>
        </div>
        {/* 按行渲染可见任务及警告。编辑时保留源行，关闭对话框后键盘焦点仍能回到原按钮。 */}
        <TaskSegments rows={visible} pin={edit?.row.id ?? dragged} render={row => {
          const goal = markers.get(row.milestone ?? '')
          const warning = warnings(row, rows, goal)
          const start = row.span ? Math.max(0, offset(first, row.span.start)) : 0
          const end = row.span ? Math.min(days, offset(first, row.span.end) + 1) : 0
          const point = goal?.day ? offset(first, goal.day) : -1
          return <div key={row.id} data-timeline-row={row.number} className="grid items-center border-t border-line py-2 text-xs md:min-w-[780px] md:grid-cols-[230px_1fr]">
            <div className="space-y-1 pr-2">
              <button type="button" className="block w-full break-words text-left font-medium disabled:text-muted"
                disabled={row.closed || !!error} onClick={() => open(row)}>
                {group && row.project + ' · '}#{row.number} {row.title} {row.closed ? '· 已结束' : '· 编辑'}
              </button>
              <button type="button" disabled={!row.span} className="text-left text-primary" onClick={() => row.span && setFirst(row.span.start)}>
                {describe(row.span)}</button>
              {goal && <p className="text-muted">◆ {goal.title} {goal.day}</p>}
              {!!row.before.length && <p className="text-muted">前置 {row.before.map(id => {
                const item = rows.get(id)
                return item ? (group ? item.project + ' ' : '') + '#' + item.number : '范围外或不可用'
              }).join('、')}</p>}
              {warning && <p className="text-tone-warn">{warning}</p>}
            </div>
            <div className="relative hidden h-9 md:block" style={{ backgroundImage:
              'linear-gradient(to right, currentColor 1px, transparent 1px)', backgroundSize: (100 / days) + '% 100%', color: 'color-mix(in srgb, currentColor 10%, transparent)' }}
              onDragOver={event => { if (drag.current?.id === row.id) event.preventDefault() }} onDrop={event => drop(row, event)}>
              {end > start && <button type="button" className={'absolute top-2 h-5 rounded ' + (row.closed ? 'bg-tone-ok-bright opacity-40' :
                warning ? 'cursor-grab bg-tone-warn-bright' : 'cursor-grab bg-tone-info-bright')}
                style={{ left: (100 * start / days) + '%', width: (100 * (end - start) / days) + '%' }}
                draggable={!row.closed && !error} disabled={row.closed || !!error} onClick={() => open(row)}
                title={describe(row.span)} aria-label={'调整计划 · ' + row.title}
                onDragStart={event => {
                  drag.current = { id: row.id, x: event.clientX, version: data.version }
                  setDragged(row.id)
                  event.dataTransfer.setData('text/plain', 'plan')
                }} onDragEnd={endDrag} />}
              {point >= 0 && point < days && <span className="pointer-events-none absolute top-0 text-ink"
                style={{ left: (100 * (point + 0.5) / days) + '%' }}>◆</span>}
            </div>
          </div>
        }} />
      </div>
      {edit && <RangeDialog edit={edit} path={path} rows={rows} markers={markers}
        stale={!!error || edit.version !== data.version} close={clear} refresh={refresh} />}
    </>}
  </>
}

/** 接收 edit（草稿）、path（范围接口）、rows、markers（可见任务与目标索引）、stale（快照失效）及关闭和刷新回调。
 * 返回批准窗口。读取失败、输入变化或无法确认整批写入时停用旧提案，避免重复批准。
 */
function RangeDialog({ edit, path, rows, markers, stale, close, refresh }: {
  edit: Edit; path: string; rows: Map<string, Row>; markers: Map<string, Marker>; stale: boolean
  close: () => void; refresh: () => void
}) {
  const { notify } = useShell()
  const [span, setSpan] = useState(edit.span)
  const [clear, setClear] = useState(false)
  const [cascade, setCascade] = useState(false)
  const [proposal, setProposal] = useState<Proposal>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [expired, setExpired] = useState('')
  const current = useRef<{ controller: AbortController; confirming: boolean } | null>(null)
  const revoked = useRef(false)
  const locked = stale || busy || !!expired

  /** 接收 reason（string，失效原因），撤销本次批准资格，无返回值或异常。
   * 窗口事件可能在下一次绘制前连续到达。先同步阻止重放，保留首次中断的原因，尤其不能把在途批准降级为普通预览。 */
  const invalidate = useCallback((reason: string) => {
    if (revoked.current) return
    revoked.current = true
    const pending = current.current
    current.current = null
    pending?.controller.abort()
    setBusy(false)
    setProposal(undefined)
    setError('')
    setExpired(pending?.confirming ? '未确认本次改期结果，请关闭并刷新后核对实际日期。' : reason)
  }, [])
  useResourceSuspension(() => invalidate('页面或网络状态已变化，请刷新计划后重新预览。'))
  useLiveEvent(event => {
    // 日程变更不修改项目计划版本；已安排的时间块由日程独立维护，不要求重新批准无关的计划。
    if (event.type === 'reset' || event.type === 'features.changed') invalidate('连接或功能状态已变化，请刷新后重新核对。')
  })
  useLayoutEffect(() => {
    // 同版快照随后恢复也不能复用失效期间的批准。自己的写入可能先收到刷新通知，应等待原请求的明确回执。
    if (stale && !current.current?.confirming) invalidate('无法确认当前计划版本，请刷新后重新核对。')
  }, [stale, invalidate])
  // 卸载时只撤销等待，禁止迟到回执刷新用户已切换到的项目。无参数、返回值或异常。
  useLayoutEffect(() => () => {
    current.current?.controller.abort()
    current.current = null
  }, [])

  // 预览按整批调整后的区间评估冲突，不能拿新前置日期与尚未更新的旧后继比较。
  const projected = useMemo(() => {
    if (!proposal || stale) return rows
    const next = new Map(rows)
    for (const change of proposal.changes) {
      const row = rows.get(change.id)
      if (row) next.set(change.id, { ...row, span: change.after })
    }
    return next
  }, [rows, proposal, stale])
  /** 无参数，返回预览或确认请求的异步结果。回执未知时禁止重放，必须重新读取当前计划。 */
  async function submit() {
    if (current.current || revoked.current || document.hidden || locked) return
    const controller = new AbortController()
    current.current = { controller, confirming: !!proposal }
    setBusy(true)
    setError('')
    try {
      const result = await api<Proposal>(path, { method: 'POST', signal: controller.signal, timeoutMs: proposal ? 120000 : 30000, body: JSON.stringify({ version: edit.version,
        id: edit.row.id, clear, span: clear ? null : span, cascade: !clear && cascade, confirm: proposal?.token }) })
      if (controller.signal.aborted) return
      verifyTimelineReceipt(result, rows, edit.row.id, clear ? null : span, cascade, proposal)
      if (!proposal) setProposal(result)
      else {
        notify('已更新 ' + result.changes.length + ' 项任务计划')
        refresh()
      }
    } catch (reason) {
      if (controller.signal.aborted) return
      if (proposal) invalidate('请刷新后核对实际日期。')
      setError(reason instanceof Error ? reason.message : '读取改期清单失败，请刷新计划')
    } finally {
      // 已取消的旧请求不能在新窗口中解除提交锁或触发看板刷新。
      if (current.current?.controller === controller) {
        current.current = null
        setBusy(false)
      }
    }
  }
  return <Dialog title={'调整计划 · #' + edit.row.number} description={edit.row.project + ' · ' + edit.row.title}
    onClose={() => { if (!current.current) close() }} footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      {stale || error || expired ? <button type="button" className="ui-btn" disabled={busy} onClick={refresh}>关闭并刷新</button> : null}
      <button type="button" className="ui-btn ui-btn-primary" disabled={locked || (!clear && (!span.start || !span.end || span.end < span.start))}
        onClick={() => void submit()}>{proposal ? '批准 ' + proposal.changes.length + ' 项调整' : '预览调整'}</button>
    </>}>
    <div className="space-y-3 text-sm">
      {expired && <Notice tone="warn">{expired}</Notice>}
      {error && <Notice tone="error">{error}</Notice>}
      {(['start', 'end'] as const).map(key => <Field key={key} label={key === 'start' ? '计划开始' : '计划结束（含当天）'}>
        <input type="date" className="ui-input" disabled={locked || clear} value={span[key]}
          onChange={event => { setProposal(undefined); setError(''); setSpan({ ...span, [key]: event.target.value }) }} />
      </Field>)}
      {edit.row.span && <label className="block"><input type="checkbox" disabled={locked} checked={clear}
        onChange={event => { setProposal(undefined); setError(''); setClear(event.target.checked) }} /> 清除该任务的计划日期</label>}
      {!clear && <label className="block"><input type="checkbox" disabled={locked} checked={cascade}
        onChange={event => { setProposal(undefined); setError(''); setCascade(event.target.checked) }} /> 建议顺延当前范围内受影响且已有计划的后继任务</label>}
      <p className="text-xs text-muted">按自然日顺延，不改变工期、提醒、里程碑或日程时间块。范围外的任务不会调整。</p>
      {proposal && !stale && proposal.changes.map(change => {
        const item = projected.get(change.id)
        const goal = markers.get(item?.milestone ?? '')
        const warning = item && warnings(item, projected, goal)
        return <div className="border-t border-line pt-2" key={change.id}>
          <strong>{item?.project} · #{item?.number} {item?.title}</strong>
          <p>{describe(change.before)} → {describe(change.after)}</p>
          {warning && <p className="text-tone-warn">{warning}</p>}
        </div>
      })}
    </div>
  </Dialog>
}
