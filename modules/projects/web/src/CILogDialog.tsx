/** 作业日志弹窗只保留当前阅读会话。关闭、重读、项目来源或运行版本变化时一同撤销选段和模型请求。 */
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { AIDiagnosePanel, AIDiagnoseTrigger, useAIDiagnose } from './AIDiagnoseBox'
import { ciApi, type Job } from './api'
import { ciLogLines, ciLogMatches, ciLogSelectionError, ciLogWindow, segmentSize, type LogFilter, type LogRange } from './ciLog'
import { Dialog, Notice } from './runtime'

type LogProps = { projectId: string; source: string; job: Job }
type Snapshot = Awaited<ReturnType<typeof ciApi.log>>
const button = 'ui-btn min-h-11 px-2 text-xs'

/** 接收项目与来源标识（字符串）、作业对象及关闭回调，返回日志窗口。读取失败允许手动重试，迟到响应不会替换新会话。 */
export function LogDialog({ projectId, source, job, onClose }: LogProps & { onClose: () => void }) {
  const [data, setData] = useState<Snapshot>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    void ciApi.log(projectId, job.id, source, request.signal).then(
      result => { if (!request.signal.aborted) setData(result) },
      failure => { if (!request.signal.aborted) setError(failure.message || '无法读取日志') },
    )
    return () => request.abort()
  }, [projectId, job.id, source, attempt])

  /** 无参数和返回值。先卸载阅读器以取消旧预览和模型流，重读失败时不恢复过期内容。 */
  const reload = () => {
    setData(undefined)
    setError('')
    setAttempt(value => value + 1)
  }
  return <Dialog title={'日志 · ' + job.name} onClose={onClose} wide="xl"
    description="仅在本机检索已脱敏的日志。行号从本次快照的第一行开始。"
    footer={<div className="flex flex-wrap gap-2">
      <button type="button" className={button} disabled={!data && !error} onClick={reload}>{error ? '重试' : '重新读取'}</button>
      {job.html_url && <a className={button} href={job.html_url} target="_blank" rel="noreferrer">在平台打开</a>}
      <button type="button" className={button} onClick={onClose}>关闭</button>
    </div>}>
    {error ? <Notice tone="error">{error}</Notice> : !data ? <p role="status">正在读取日志…</p> : <>
      {data.truncated && <Notice tone="info">日志已截断，仅保留前 2 MiB 内最多最后 5000 行。请到平台查看完整内容，当前无法诊断。</Notice>}
      {data.log ? <LogReader key={attempt} projectId={projectId} job={job} source={source} data={data} /> : <p role="status">当前作业暂无日志</p>}
    </>}
  </Dialog>
}

/** 接收当前项目、来源、作业及只读快照，返回可定位和选段的日志。无匹配时保留原文，缺少版本或截断时只提供阅读。 */
function LogReader({ projectId, source, job, data }: LogProps & { data: Snapshot }) {
  const lines = useMemo(() => ciLogLines(data.log), [data.log])
  const [filter, setFilter] = useState<LogFilter>('all')
  const [query, setQuery] = useState('')
  const [showTime, setShowTime] = useState(false)
  const [position, setPosition] = useState({ line: lines.length, start: false })
  const focus = position.line
  const [range, setRange] = useState<LogRange>()
  const viewport = useRef<HTMLDivElement>(null)
  const diag = useAIDiagnose()
  const searching = !!query.trim() || filter !== 'all'
  const [hits, setHits] = useState<number[]>([])
  const matches = useMemo(() => new Set(hits), [hits])
  const { from, to } = ciLogWindow(lines.length, focus)
  const canSelect = !!data.revision && !data.truncated
  const problem = range && ciLogSelectionError(lines, range)
  const at = hits.findIndex(n => n >= focus)
  const index = at >= 0 && hits[at] === focus ? at : -1
  const prior = hits[(at < 0 ? hits.length : at) - 1]
  const next = at < 0 ? undefined : hits[index < 0 ? at : at + 1]

  /** 接收 line（目标行）与 start（是否从段首阅读），无返回值。同一行也可以在手动滚动后重新定位。 */
  const setFocus = (line: number, start = false) => setPosition({ line, start })

  // 搜索只改变阅读位置，不改写已选行号。局部滚动避免在手机键盘展开时把整个对话框推到视口外。
  useLayoutEffect(() => {
    const box = viewport.current
    const row = box?.querySelector<HTMLElement>('[data-focus="true"]')
    if (box && row) box.scrollTop = position.start ? 0 : Math.max(0, row.offsetTop - box.clientHeight / 3)
  }, [position, showTime])

  /** 接收 term（搜索文字）和 kind（线索类别），无返回值。新检索从第一处开始，零命中时保持原位置。 */
  const search = (term: string, kind: LogFilter) => {
    setQuery(term)
    setFilter(kind)
    const found = term.trim() || kind !== 'all' ? ciLogMatches(lines, kind, term) : []
    setHits(found)
    if (found.length) setFocus(found[0])
  }

  /** 接收 selection（连续行范围或清除），无返回值。新选区必须重新预览，不能把上次回答标在另一段日志下。 */
  const select = (selection?: LogRange) => {
    diag.close()
    setRange(selection)
  }

  return <div className="min-w-0 space-y-2 text-xs">
    <div className="flex flex-wrap items-center gap-2">
      <input type="search" aria-label="搜索日志正文" placeholder="搜索全部日志正文" value={query} maxLength={256}
        className="ui-input min-h-11 min-w-0 flex-1 basis-40" onChange={event => search(event.target.value, filter)}
        onKeyDown={event => {
          // 部分输入法在确认候选词时只保留 229。修饰键交给宿主，避免无意跳过错误位置。
          if (event.key !== 'Enter' || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
              event.ctrlKey || event.metaKey || event.altKey) return
          event.preventDefault()
          setFocus((event.shiftKey ? prior : next) ?? focus)
        }} />
      <select className="ui-input min-h-11 w-auto" aria-label="日志线索" value={filter}
        onChange={event => search(query, event.target.value as LogFilter)}>
        <option value="all">全部行</option><option value="error">错误线索</option><option value="warning">警告线索</option>
      </select>
      <label className="flex min-h-11 items-center gap-1"><input type="checkbox" checked={showTime} onChange={event => setShowTime(event.target.checked)} />时间</label>
    </div>
    {searching && <div className="flex flex-wrap items-center gap-1">
      <span role="status">{hits.length ? (index < 0 ? '共 ' + hits.length + ' 行命中' : '命中 ' + (index + 1) + ' / ' + hits.length) : '没有匹配行，仍显示原文'}</span>
      <button type="button" className={button} disabled={!prior} onClick={() => setFocus(prior ?? focus)}>上一处</button>
      <button type="button" className={button} disabled={!next} onClick={() => setFocus(next ?? focus)}>下一处</button>
      <button type="button" className={button} onClick={() => search('', 'all')}>清除检索</button>
    </div>}
    <div className="flex flex-wrap items-center gap-1">
      <span className="mr-auto text-muted" aria-live="polite">{from}–{to} / {lines.length} 行</span>
      <button type="button" className={button} onClick={() => setFocus(1)}>开头</button>
      <button type="button" className={button} disabled={from === 1} onClick={() => setFocus(Math.max(1, from - segmentSize / 2), true)}>上段</button>
      <button type="button" className={button} disabled={to === lines.length} onClick={() => setFocus(Math.min(lines.length, to + 1 + segmentSize / 2), true)}>下段</button>
      <button type="button" className={button} onClick={() => setFocus(lines.length)}>末尾</button>
    </div>
    {canSelect && <p className="text-muted">点行号选择诊断起点，再点另一个行号选至该行。检索不会排除中间的行。</p>}
    <div ref={viewport} tabIndex={0} role="region" aria-label="脱敏日志原文"
      className="relative max-h-[44vh] overflow-auto overscroll-contain rounded-md border border-hairline bg-surface-sunken font-mono leading-relaxed">
      {lines.slice(from - 1, to).map(row => {
        const n = row.number
        const chosen = !!range && range.from <= n && range.to >= n
        const tone = row.kind === 'error' ? 'text-tone-error' : row.kind === 'warning' ? 'text-tone-warn' : 'text-ink'
        return <div key={n} data-focus={focus === n} className={'flex items-start gap-1 border-l-2 ' +
          (chosen ? 'border-primary bg-tone-info-soft' : 'border-transparent') + (matches.has(n) ? ' font-bold underline' : '')}>
          {canSelect ? <button type="button" aria-label={'选择第 ' + n + ' 行'} aria-pressed={chosen}
            className="min-h-11 min-w-11 shrink-0 text-muted hover:text-ink sm:pointer-fine:min-h-7"
            onClick={() => select(range && range.from === range.to
              ? { from: Math.min(range.from, n), to: Math.max(range.from, n) } : { from: n, to: n })}>{n}</button>
            : <span className="min-w-11 py-1 text-center text-muted">{n}</span>}
          <span className={'min-w-0 flex-1 whitespace-pre-wrap break-all py-1 ' + tone + (n === focus ? ' bg-tone-warn-soft' : '')}>
            {showTime && row.stamp}{row.text || ' '}
          </span>
        </div>
      })}
    </div>
    {!data.revision && !data.truncated && <p className="text-muted">服务端未提供日志版本，仅支持阅读。</p>}
    {canSelect && range && data.revision && <div className="flex flex-wrap items-center gap-2">
      <span>已选第 {range.from}–{range.to} 行（含时间戳）</span>
      <button type="button" className={button} onClick={() => setFocus(range.from)}>回到起点</button>
      <button type="button" className={button} onClick={() => select()}>取消选段</button>
      {problem ? <span role="alert" className="text-tone-error">{problem}</span> :
        <AIDiagnoseTrigger projectId={projectId} busy={diag.busy} onStart={(url, body) => void diag.start(url, body)}
          payload={{ source: 'ci-lines', job_id: job.id, log_source: source, log_revision: data.revision, lines: range }} />}
    </div>}
    <AIDiagnosePanel open={diag.open} busy={diag.busy} text={diag.text} err={diag.err} onClose={diag.close} />
  </div>
}
