/** 学习报告按当前范围预览，只有显式保存或已授权的周期任务生成历史。批注、导出和外部写入分别确认。 */
import { useEffect, useRef, useState } from 'react'
import { BookOpen, CheckCircle2, Clock3, Download, FileText, RotateCcw, Sparkles, Trash2 } from 'lucide-react'
import { api, Card, Field, Notice, Page, PageHeader, StatGrid, StatTile, Tag, useFeatures, useShell } from './runtime'
import { ReportBatches } from './ReportBatches'
import { errText } from './shared'
import type { Day } from './study'

const path = '/api/practice/reports'
const names = { daily: '每日', weekly: '每周', monthly: '每月', session: '会话', stage: '阶段', goal: '目标完成' }
const cycles = { off: '不自动生成', daily: '每日', weekly: '每周', monthly: '每月' }
const groups = ['成果', '待处理', '能力变化', '目标进度', '验收与覆盖', '方法建议']
type Kind = keyof typeof names
type Cycle = keyof typeof cycles
type Scope = { section?: string; kind: Kind; day: Day; session?: string; drill?: string; goal?: string; node?: string }
type Stats = { seconds: number; sessions: number; finished: number; attempts: number; passed: number; weak: number; pending: number; recalls: number; forgotten: number }
type Report = { id: string; scope: Scope; title: string; through: string; version: string; stats: Stats; previous?: Stats; empty: boolean
  lines: { group: string; text: string; concept?: string }[]; next: string }
type Edits<T extends string = string> = { heads: string[]; incomplete: boolean; choices: { id: string; value: T; since?: Day }[] }
type View = { report: Report; saved: boolean; memo: Edits }
type Option = { section?: boolean; id: string; title: string; completed?: boolean; drill?: boolean; nodes?: Option[] }
type Header = { id: string; title: string; kind: Kind; date: string; through: string; trashed: boolean; heads: string[] }
type Index = { day: Day; schedule: Edits<Cycle>; goals: Option[]; sessions: Option[]; reports: Header[] }
/** 仅当前工作区可用的报告追问草稿，正文允许本人删改，来源版本不写入地址或本地存储。 */
export type ReportQuestion = { text: string; scope: string; report: { id: string; revision: string } }
type Props = { rev: number; reportID?: string; session?: string; open: (concept: string, scene: string) => void; ask: (question: ReportQuestion) => void }
type Note = { markdown: string; token: string }

/** request 接收操作名和可选参数，返回服务端确认的指定结果。失败交给外层处理，尤其笔记写入不做透明重试。 */
function request<T>(action: string, data: object = {}) {
  return api<T>(path, { method: 'POST', body: JSON.stringify({ action, ...data }) })
}

/** duration 接收学习秒数，返回已扣除休息、跨设备去重后的时长说明，无异常。 */
function duration(seconds: number) {
  return seconds < 60 ? seconds + ' 秒' : Math.floor(seconds / 60) + ' 分 ' + seconds % 60 + ' 秒'
}

/** download 接收服务端核对过的报告与纯文本 Markdown，在本机创建下载后释放对象地址。浏览器拒绝时异常由调用方提示。 */
function download(report: Report, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = names[report.scope.kind] + '-' + report.through + '-' + report.id.slice(0, 8) + '.md'
  try { link.click() } finally { window.setTimeout(() => URL.revokeObjectURL(url), 1000) }
}

/** ReportBody 接收当前快照和引用核对入口，返回报告正文。没有可用样本时给出原因，不虚构通过率或等级变化。 */
function ReportBody({ report: r, saved, reference }: { report: Report; saved: boolean; reference: (index: number) => void }) {
  const p = r.stats
  const old = r.previous
  if (r.empty) return <Notice>{r.next}</Notice>
  return <div className="space-y-4">
    <StatGrid cols={4}>
      <StatTile icon={Clock3} label="有效专注" value={duration(p.seconds)} />
      <StatTile icon={CheckCircle2} label="独立通过 / 作答" value={p.passed + ' / ' + p.attempts} />
      <StatTile icon={RotateCcw} label="需补弱 / 待核对" value={p.weak + ' / ' + p.pending} />
      <StatTile icon={BookOpen} label="卡片复习 / 忘记" value={p.recalls + ' / ' + p.forgotten} />
    </StatGrid>
    <p className="text-xs text-muted">完成 {p.finished} / {p.sessions} 次专注会话。需补弱统计首次作答时的结果，复测通过仍保留原记录。诊断、卡片回忆与手动完成不计独立通过。</p>
    {old && <p className="text-sm">上一完整周期 · 专注 {duration(old.seconds)} · 独立通过 {old.passed} / {old.attempts} 次 · 需补弱 {old.weak} 次</p>}
    <div className="rounded-xl bg-surface-2 p-3 text-sm"><span className="font-medium">下一步　</span>{r.next}</div>
    {groups.map(group => {
      const rows = r.lines.map((line, index) => ({ ...line, index })).filter(v => v.group === group)
      if (!rows.length) return null
      return <section key={group} className="space-y-1">
        <h3 className="text-sm font-medium">{group} <span className="text-xs text-muted">· {rows.length}</span></h3>
        <ul className="divide-y divide-hairline text-sm">{rows.map(v => <li key={v.index} className="flex flex-wrap items-center gap-2 py-2">
          <span className="min-w-0 flex-1 break-words">{v.text}</span>
          {v.concept && saved && <button type="button" className="ui-btn ui-btn-sm" onClick={() => reference(v.index)}>核对当前证据</button>}
        </li>)}</ul>
      </section>
    })}
  </div>
}

// 对照只保留存档的统计字段。批注可能含有私人复盘，不能经由对照进入导出或导师上下文。
type Snapshot = Pick<Report, 'id' | 'title' | 'scope' | 'through' | 'stats' | 'version'>
const metrics: [keyof Stats, string][] = [
  ['seconds', '有效专注'], ['sessions', '会话'], ['finished', '完成会话'], ['attempts', '作答'],
  ['passed', '独立通过'], ['weak', '首次需补弱'], ['pending', '待核对'], ['recalls', '卡片复习'], ['forgotten', '忘记'],
]

/** snapshot 接收存档编号字符串，返回经重新授权的只读统计快照。回收、编号失配或请求失败时向对照区抛错。 */
async function snapshot(id: string): Promise<Snapshot> {
  const { report, saved } = await request<View>('read', { id })
  if (!saved || report.id !== id) throw new Error('存档已失效，请重新选择。')
  const { title, scope, through, stats, version } = report
  return { id, title, scope, through, stats, version }
}

/** Comparison 接收基准与对照编号字符串，返回两份存档及有方向的差值。任一份不可用时整组失败，避免混入上一次的数字。 */
function Comparison({ left, right }: { left: string; right: string }) {
  const [data, setData] = useState<[Snapshot, Snapshot]>()
  const [error, setError] = useState('')
  useEffect(() => {
    let stale = false
    // 父级按两份编号和目录版本重新挂载。切换顺序、注销或回收后丢弃旧响应，不改动正在编辑的报告。
    Promise.all([snapshot(left), snapshot(right)]).then(pair => {
      if (!stale) setData(pair)
    }).catch(e => { if (!stale) setError(errText(e, '无法读取两份报告，请刷新目录。')) })
    return () => { stale = true }
  }, [left, right])
  if (error) return <Notice tone="error">{error}</Notice>
  if (!data) return <p role="status">正在核对两份存档…</p>
  const [a, b] = data
  const fields = ['goal', 'node', 'section', 'session', 'drill'] as const
  const different = a.scope.day.zone !== b.scope.day.zone || fields.some(key => a.scope[key] !== b.scope[key])
  return <div className="space-y-2 text-sm">
    {data.map((item, i) => <p key={item.id} className="break-words">
      <strong>{i ? '对照' : '基准'} · {item.title}</strong>　{item.scope.day.date} 至 {item.through} · {item.scope.day.zone}
      <span className="text-xs text-muted"> · 版本 {item.version.slice(0, 12)} · {item.id.slice(0, 10)}</span>
    </p>)}
    {different && <Notice tone="warn">两份报告的对象或时区不同，请先核对统计范围。</Notice>}
    <div className="overflow-x-auto"><table className="w-full whitespace-nowrap text-right text-xs tabular-nums">
      <caption className="py-2 text-left text-muted">变化量为对照减去基准。时段和练习量可能不同，次数变化不代表能力变化。</caption>
      <thead><tr><th className="text-left">指标</th><th>基准</th><th>对照</th><th>变化量</th></tr></thead>
      <tbody>{metrics.map(([key, label]) => {
        const delta = b.stats[key] - a.stats[key]
        const format = key === 'seconds' ? duration : String
        return <tr className="border-t border-hairline" key={key}>
          <th scope="row" className="py-2 text-left font-normal">{label}</th>
          <td>{format(a.stats[key])}</td><td>{format(b.stats[key])}</td>
          <td>{delta > 0 ? '+' : delta < 0 ? '−' : ''}{format(Math.abs(delta))}</td>
        </tr>
      })}</tbody>
    </table></div>
  </div>
}

/** ReportsView 接收刷新序号、可选会话或存档编号及站内导航回调，返回六类报告和版本目录。异步变化保留未提交批注，版本冲突由服务端拒绝。 */
export function ReportsView({ rev, reportID, session, open, ask }: Props) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [index, setIndex] = useState<Index>()
  const [refresh, setRefresh] = useState(0)
  const [kind, setKind] = useState<Kind>(session ? 'session' : 'daily')
  const [date, setDate] = useState('')
  const [sessionID, setSessionID] = useState(session ?? '')
  const [goalID, setGoalID] = useState('')
  const [nodeID, setNodeID] = useState('')
  const [view, setView] = useState<View>()
  const [memo, setMemo] = useState<string>()
  const [note, setNote] = useState<Note>()
  const [cycle, setCycle] = useState<Cycle>()
  const [trash, setTrash] = useState(false)
  const [search, setSearch] = useState('')
  const [pair, setPair] = useState<string[]>([])
  const [filter, setFilter] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const locked = useRef(false)
  const initial = useRef(false)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => { alive.current = false }
  }, [])
  useEffect(() => {
    let stale = false
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    api<Index>(path + '?zone=' + encodeURIComponent(zone)).then(result => {
      if (!stale) setIndex(result)
    }).catch(e => { if (!stale) setError(errText(e, '报告目录加载失败')) })
    return () => { stale = true }
  }, [rev, refresh])

  const goals = index?.goals.filter(v => kind !== 'goal' || v.completed) ?? []
  // 只在首次打开时默认选取首项。跨设备删除后让用户重新选择，避免把原本的局部预览悄然切到其他范围。
  const goal = goalID ? goals.find(v => v.id === goalID) : goals[0]
  const node = nodeID ? goal?.nodes?.find(v => v.id === nodeID) : goal?.nodes?.[0]
  const current = sessionID ? index?.sessions.find(v => v.id === sessionID) : index?.sessions[0]
  const calendar = kind === 'daily' || kind === 'weekly' || kind === 'monthly'
  const p = index?.schedule
  const chosen = p?.choices.length === 1 ? p.choices[0] : undefined
  const r = view?.report
  const query = search.trim().toLowerCase()
  const history = index?.reports.filter(v => v.trashed === trash && (!filter || filter === v.kind) &&
    (!query || [v.title, v.date, v.through, v.id].some(text => text.toLowerCase().includes(query)))) ?? []
  // 搜索可以跨日期保留基准。同步回收后，立即从可读目录剔除；不能用日期相同的其他版本静默替换。
  const base = index?.reports.find(v => !v.trashed && v.id === pair[0])
  const target = base && index?.reports.find(v => !v.trashed && v.id === pair[1] && v.kind === base.kind)
  useEffect(() => {
    if (index && pair.length && (!base || (pair.length === 2 && !target))) setPair([])
  }, [index, pair, base, target])
  const dirty = memo !== undefined
  const savedMemo = view?.memo.choices.length === 1 ? view.memo.choices[0].value : ''

  /** run 接收一个用户操作，串行执行并反馈错误。锁在首个异步等待前生效，避免双击保存两份笔记，离页后不再跳转。 */
  async function run(fn: () => Promise<void>) {
    if (locked.current) return
    locked.current = true; setBusy(true); setError(''); setMessage('')
    try { await fn() }
    catch (e) { if (alive.current) setError(errText(e, '报告操作失败，请重试')) }
    finally { locked.current = false; if (alive.current) setBusy(false) }
  }

  /** show 接收快照与批注状态，切换报告并清空上一份临时许可，无返回值或外部错误。 */
  function show(next: View) {
    setView(next); setMemo(undefined); setNote(undefined)
  }

  /** resetRange 无参数，用户更换范围时撤下旧结果及其笔记许可，避免误存上一份预览。编辑区有草稿时禁用切换，无返回值。 */
  function resetRange() {
    setView(undefined); setNote(undefined); setMessage(''); setError('')
  }

  /** preview 无参数，按选中的会话、规划日或目标预览，不保存。缺少资料时保留先前结果，服务端不允许按错位引用代替。 */
  async function preview() {
    if (!index || dirty) return
    const scope: Scope = { kind, day: { ...index.day, date: calendar && date ? date : index.day.date } }
    if (kind === 'session' && current) {
      if (current.drill) scope.drill = current.id
      else scope.session = current.id
    }
    if (kind === 'stage' || kind === 'goal') scope.goal = goal?.id
    if (kind === 'stage' && node) {
      if (node.section) scope.section = node.id
      else scope.node = node.id
    }
    show(await request<View>('preview', { scope }))
  }

  // 进入页面只计算当前范围，不创建存档。后续同步只更新目录，编辑中的批注和预览由用户决定何时替换。
  useEffect(() => {
    if (!index || initial.current || kind === 'session' && !current) return
    // 工作台指向不可变存档。若跨设备删除已生效，明确提示失效，禁止回退到同日期的另一份报告。
    if (reportID) {
      if (!index.reports.some(entry => entry.id === reportID && !entry.trashed)) {
        setError('该报告已移除或暂不可用，请刷新目录核对。')
        return
      }
      initial.current = true
      void run(async () => show(await request<View>('read', { id: reportID })))
      return
    }
    initial.current = true
    void run(preview)
  }, [index])

  /** save 无参数，按预览版本确认入库，再读服务端实存内容。若来源变化则要求用户重新核对，不覆盖旧版。 */
  async function save() {
    if (!r) return
    await request('save', { id: r.id, scope: r.scope })
    show(await request<View>('read', { id: r.id }))
    setRefresh(v => v + 1); setMessage('已保存到报告历史。')
  }

  /** edit 接收字段、目标值、已观察分支与可选报告号。返回异步完成状态，冲突时保留本机输入。 */
  async function edit(field: 'memo' | 'schedule' | 'visibility', value: string, parents: string[], report = '') {
    await request('edit', { edit: { field, value, report, parents, since: field === 'schedule' ? index?.day : undefined } })
    if (field === 'memo') show(await request<View>('read', { id: report }))
    if (field === 'schedule') setCycle(undefined)
    if (field === 'visibility' && report === r?.id) { setView(undefined); setNote(undefined); setMemo(undefined) }
    setRefresh(v => v + 1)
    setMessage(field === 'memo' ? '批注已保存。' : field === 'schedule' ? '已更新本地统计周期。' : value === 'trash' ? '已移入回收站。' : '报告已恢复。')
  }

  /** reference 接收摘要行号，重新核对当前目标是否允许打开知识点。失败只显示说明，不跳转到不相关的默认场景。 */
  function reference(line: number) {
    void run(async () => {
      const ref = await request<{ concept: string; scene: string }>('reference', { id: r?.id, line })
      if (alive.current) open(ref.concept, ref.scene)
    })
  }

  /** sendNote 无参数，消费一次已预览的票据并返回异步完成状态。未知结果必须先核对笔记，客户端不会自动补发。 */
  async function sendNote() {
    if (!note || !r) return
    const token = note.token
    setNote(undefined)
    const result = await request<{ note_id: string }>('note', { id: r.id, token })
    if (alive.current) notify('报告已存为笔记', { link: { module: 'notes', tab: result.note_id }, actionLabel: '打开笔记' })
  }

  return <Page>
    <PageHeader title="学习报告" description="先查看本地统计，再决定是否保存、导出或向导师追问。" />
    {error && <Notice tone="error">{error} <button type="button" className="underline" onClick={() => { setError(''); setRefresh(v => v + 1) }}>刷新目录</button></Notice>}
    {message && <Notice>{message}</Notice>}
    {!index && !error && <div className="ui-skeleton h-36 rounded-xl" />}
    {index && p && <fieldset disabled={busy} className="min-w-0 space-y-4">
      <Card title="报告范围" description={'按 ' + index.day.zone + ' 统计。每周从周一开始，当前周期只统计到今天。'}>
        <fieldset disabled={dirty} className="min-w-0 space-y-3 text-sm">
          <div className="flex flex-wrap gap-1">{Object.entries(names).map(([key, name]) => <button key={key} type="button"
            aria-pressed={kind === key} className={'ui-btn ui-btn-sm ' + (kind === key ? 'ui-btn-primary' : '')}
            onClick={() => { resetRange(); setKind(key as Kind); setGoalID(''); setNodeID('') }}>{name}</button>)}</div>
          <div className="flex flex-wrap items-end gap-3">
            {calendar ? <Field label={kind === 'daily' ? '学习日期' : '选择周期内任一天'}>
              <input type="date" className="ui-input" value={date || index.day.date} max={index.day.date} onChange={e => { resetRange(); setDate(e.target.value) }} />
            </Field> : kind === 'session' ? current ? <Field label="专注或训练会话">
              <select className="ui-select max-w-full" value={current.id} onChange={e => { resetRange(); setSessionID(e.target.value) }}>
                {index.sessions.map(v => <option key={v.id} value={v.id}>{v.title} · {v.completed ? '已完成' : '进行中'} · {v.id.slice(0, 6)}</option>)}
              </select>
            </Field> : <span>没有可用的会话。请先完成一次专注或提交训练。{sessionID && <button className="underline" onClick={() => setSessionID('')}>重新选择</button>}</span>
              : goalID && !goal ? <button className="ui-btn" onClick={() => { resetRange(); setGoalID(''); setNodeID('') }}>目标已变化，重新选择</button>
              : goal ? <>
                <Field label="学习目标"><select className="ui-select max-w-full" value={goal.id} onChange={e => { resetRange(); setGoalID(e.target.value); setNodeID('') }}>
                  {goals.map(g => <option key={g.id} value={g.id}>{g.title}</option>)}</select></Field>
                {kind === 'stage' && <Field label="阶段、章节或步骤"><select className="ui-select max-w-full" value={node?.id ?? ''} onChange={e => { resetRange(); setGoalID(goal.id); setNodeID(e.target.value) }}>
                  {!node && <option value="" disabled>原范围已失效，请重新选择</option>}
                  {goal.nodes?.map(n => <option key={n.id} value={n.id}>{n.title}</option>)}</select></Field>}
              </> : <a className="underline" href="#practice/goals">{kind === 'goal' ? '尚无已完成的目标，前往核对验收条件' : '先创建目标并确认路线'}</a>}
            <button type="button" className="ui-btn ui-btn-primary" disabled={dirty || (!calendar && (kind === 'session' ? !current : !goal || (kind === 'stage' && !node)))} onClick={() => run(preview)}>生成预览</button>
          </div>
          {dirty && <p className="text-xs text-muted">请先保存或放弃当前批注，再切换报告。</p>}
        </fieldset>
      </Card>
      <div id="practice-report-start" className="scroll-mt-6" />
      {view && r && <Card title={r.title} description={(r.scope.goal ? '截至 ' : '') + r.scope.day.date + (r.scope.day.date === r.through ? '' : ' 至 ' + r.through) + ' · ' + r.scope.day.zone + ' · 数据版本 ' + r.version.slice(0, 10)}
        actions={<Tag>{view.saved ? '已存档' : '预览'}</Tag>}>
        <div className="space-y-4">
          <ReportBody report={r} saved={view.saved && !dirty} reference={reference} />
          {!r.empty && (!view.saved ? <button type="button" className="ui-btn ui-btn-primary" onClick={() => run(save)}>保存到报告历史</button> : <>
            <div className="flex flex-wrap gap-2">
              <button className="ui-btn" onClick={() => run(async () => download(r, (await request<{ markdown: string }>('markdown', { id: r.id })).markdown))}><Download className="size-4" />导出 Markdown</button>
              {enabled('notes') && <button className="ui-btn" onClick={() => run(async () => setNote(await request<Note>('prepare_note', { id: r.id })))}><FileText className="size-4" />预览笔记</button>}
              <button className="ui-btn" disabled={dirty} onClick={() => run(async () => {
                const v = await request<ReportQuestion>('follow', { id: r.id })
                if (alive.current) ask(v)
              })}><Sparkles className="size-4" />向导师追问</button>
            </div>
            <p className="text-xs text-muted">导出和笔记包含这份报告的摘要，追问只带入可编辑的节选。均不附加个人批注。</p>
            {note && <div className="space-y-2 rounded-xl border border-hairline p-3">
              <p className="text-sm">即将创建一篇独立笔记。写入后由笔记模块管理，回收本报告不会删除笔记。</p>
              <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-words text-xs">{note.markdown}</pre>
              <button className="ui-btn ui-btn-primary" onClick={() => run(sendNote)}>确认保存这份笔记</button>
              <button className="ui-btn ml-2" onClick={() => setNote(undefined)}>取消</button>
            </div>}
            {view.memo.choices.length > 1 && <Notice>多个设备留下了不同批注，选择后可继续合并。
              {view.memo.choices.map(v => <button key={v.id} className="block break-words py-1 text-left underline" onClick={() => setMemo(v.value)}>{v.value || '清空批注'}</button>)}</Notice>}
            {dirty && savedMemo && savedMemo !== memo && <p className="whitespace-pre-wrap break-words text-xs text-muted">当前存档批注　{savedMemo}</p>}
            <Field label="个人批注" hint="最多 1000 字，随学习同步和备份，不要填写私密资料。">
              <textarea className="ui-input min-h-20 w-full" maxLength={1000} value={memo ?? savedMemo} onChange={e => setMemo(e.target.value)} />
            </Field>
            {dirty && <div className="flex gap-2"><button className="ui-btn" disabled={view.memo.incomplete} onClick={() => run(() => edit('memo', memo.trim(), view.memo.heads, r.id))}>保存批注</button>
              <button className="ui-btn" onClick={() => run(async () => setView(await request<View>('read', { id: r.id })))}>保留草稿并读取最新批注</button>
              <button className="ui-btn" onClick={() => { setMemo(undefined); setNote(undefined); setView(undefined) }}>放弃修改并关闭</button></div>}
          </>)}
        </div>
      </Card>}
      <Card title="自动生成" description="只生成最近一个已结束周期的本地统计，不启用后台模型。休假和考试时延后，空周期不存档。">
        <div className="space-y-2 text-sm">
          {p.incomplete && <Notice>周期设置还未同步完整，已暂停自动生成。</Notice>}
          {p.choices.length > 1 && <Notice>周期出现分歧，已暂停自动生成。请核对后统一选择。{p.choices.map(c => <p key={c.id}>{cycles[c.value]} · {c.since?.zone}</p>)}</Notice>}
          <div className="flex flex-wrap items-center gap-2">
            <select className="ui-select" aria-label="自动生成周期" value={cycle ?? chosen?.value ?? 'off'} onChange={e => setCycle(e.target.value as Cycle)}>
              {Object.entries(cycles).map(([key, title]) => <option key={key} value={key}>{title}</option>)}
            </select>
            <span className="text-xs text-muted">{cycle ? index.day.zone : chosen?.since?.zone ?? index.day.zone}</span>
            <button className="ui-btn" disabled={p.incomplete || (!cycle && p.choices.length < 2)} onClick={() => run(() => edit('schedule', cycle ?? 'off', p.heads))}>确认生成周期</button>
          </div>
        </div>
      </Card>
      <ReportBatches day={index.day} />
      <Card title="报告历史" description="相同范围与相同数据只保留一个版本。重新生成保留旧版，回收不改变学习记录。">
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <select className="ui-select" aria-label="筛选报告" value={filter} onChange={e => setFilter(e.target.value)}>
            <option value="">全部报告</option>{Object.entries(names).map(([key, name]) => <option key={key} value={key}>{name}</option>)}
          </select>
          <input type="search" className="ui-input min-w-0 flex-1" aria-label="搜索报告历史" placeholder="标题、日期或报告编号"
            value={search} onChange={e => setSearch(e.target.value)} />
          <span className="text-xs text-muted" role="status">{history.length} 份</span>
          <button className="ui-btn ui-btn-sm" onClick={() => { setPair([]); setTrash(!trash) }}>{trash ? '返回历史' : '回收站'}</button>
        </div>
        {base && !trash && <section aria-label="存档对照" className="mb-3 space-y-2 rounded-xl bg-surface-2 p-3">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <strong className="min-w-0 flex-1 break-words">基准 · {base.title} · {base.id.slice(0, 10)}</strong>
            {target && <button className="ui-btn ui-btn-sm" onClick={() => setPair([target.id, base.id])}>交换顺序</button>}
            <button className="ui-btn ui-btn-sm" onClick={() => setPair([])}>取消对照</button>
          </div>
          {target ? <Comparison left={base.id} right={target.id} key={[base.id, target.id, rev, refresh].join(':')} />
            : <p className="text-xs text-muted">请选择另一份{names[base.kind]}报告。可更换搜索条件查找其他日期。</p>}
        </section>}
        {!history.length && <p className="py-3 text-sm text-muted">{query ? '没有匹配的存档。' : trash ? '回收站为空。' : '还没有保存此类报告。'}</p>}
        <div className="max-h-96 divide-y divide-hairline overflow-y-auto">{history.map(v => <div key={v.id} className="flex flex-wrap items-center gap-2 py-2">
          <button className="min-w-0 flex-1 break-words text-left text-sm" disabled={trash || dirty} onClick={() => run(async () => {
            show(await request<View>('read', { id: v.id }))
            document.getElementById('practice-report-start')?.scrollIntoView({ block: 'start' })
          })}>{v.title}<span className="block text-xs text-muted">{v.kind === 'stage' || v.kind === 'goal' ? '截至 ' + v.through : v.date === v.through ? v.date : v.date + ' 至 ' + v.through} · {v.id.slice(0, 10)}</span></button>
          {!trash && <button className="ui-btn ui-btn-sm" disabled={v.id === base?.id || v.id === target?.id}
            onClick={() => setPair(base?.kind === v.kind ? [base.id, v.id] : [v.id])}>
            {v.id === base?.id ? '当前基准' : v.id === target?.id ? '已对照' : base?.kind === v.kind ? '与基准对照' : base ? '更换基准' : '选作基准'}
          </button>}
          <button className="ui-btn ui-btn-sm" disabled={dirty && v.id === r?.id} onClick={() => run(() => edit('visibility', trash ? 'restore' : 'trash', v.heads, v.id))}>
            {trash ? '恢复报告' : <><Trash2 className="size-3.5" />移入回收站</>}</button>
        </div>)}</div>
      </Card>
    </fieldset>}
  </Page>
}
