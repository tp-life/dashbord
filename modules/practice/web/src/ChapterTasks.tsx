// 资料页与报告任务中心共用一个本机任务列表。仅选中详情后读取原文，工作台在页面关闭后继续推进已授权的任务。
import { useEffect, useRef, useState } from 'react'
import { api, Notice } from './runtime'
import { errText } from './shared'
import { chapterCommand, chapterPath, jobStates, modes, sameSource, type ChapterJob, type ReviewContext } from './chapters'
import { ChapterReview } from './ChapterReview'

/** ChapterTasks 接收可选资料页上下文和刷新序号，返回任务列表与控制区。无资料上下文时只展示进度，不能从报告页读取正文。 */
export function ChapterTasks({ context, refresh = 0 }: { context?: ReviewContext; refresh?: number }) {
  const [jobs, setJobs] = useState<ChapterJob[]>([])
  const [selected, setSelected] = useState('')
  const [detail, setDetail] = useState<ChapterJob>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [retry, setRetry] = useState(0)
  const [clearing, setClearing] = useState('')
  const lock = useRef(false)
  // 其他窗口可以取消任务。回到页面时重新取得目录和当前详情，避免在已经撤销许可的原文上继续编辑。
  useEffect(() => {
    /** refreshVisible 无参数，页面可见时触发一次读取。网络错误由读取流程展示，无返回值。 */
    function refreshVisible() {
      if (document.visibilityState === 'visible') setRetry(value => value + 1)
    }
    window.addEventListener('focus', refreshVisible)
    document.addEventListener('visibilitychange', refreshVisible)
    return () => {
      window.removeEventListener('focus', refreshVisible)
      document.removeEventListener('visibilitychange', refreshVisible)
    }
  }, [])
  // 进度仅使用本机身份轮询，不广播给其他用户。请求串行执行，过期回包和写入期间的旧列表一律丢弃。
  useEffect(() => {
    if (busy) return
    let stale = false
    let timer: number | undefined
    /** read 无参数，异步刷新任务摘要和所选详情。失败隐藏旧依据，待用户重试，不因离线形成重试风暴。 */
    async function read() {
      try {
        const response = await api<{jobs: ChapterJob[] | null}>(chapterPath)
        if (stale || lock.current) return
        const rows = response.jobs ?? []
        setJobs(rows)
        const row = rows.find(j => j.id === selected)
        if (row && row.state === 'ready') {
          const result = await api<{jobs: ChapterJob[]}>(chapterPath + '?id=' + encodeURIComponent(selected))
          if (stale || lock.current) return
          setDetail(result.jobs[0])
        } else if (!row) { setDetail(undefined); setSelected('') }
        if (rows.some(j => j.state === 'running' || j.state === 'queued')) timer = window.setTimeout(read, 800)
      } catch (e) {
        if (stale || lock.current) return
        setDetail(undefined)
        if ([401,403].includes((e as {status?: number})?.status ?? 0)) setJobs([])
        setError(errText(e, '拆解任务暂不可用'))
      }
    }
    void read()
    return () => { stale = true; window.clearTimeout(timer) }
  }, [selected, busy, retry, refresh])
  // 即使页面连续保持打开，临时原文的可见时间也不能超过本机执行期限。
  useEffect(() => {
    if (!detail) return
    const timer = window.setTimeout(() => { setSelected(''); setDetail(undefined); setRetry(v => v + 1) }, Math.max(0, detail.expires * 1000 - Date.now()))
    return () => window.clearTimeout(timer)
  }, [detail])
  /** act 接收任务快照、控制动作与可选章节下标，返回异步写入任务。只针对已见版本写入，失败后重读实际状态。 */
  async function act(job: ChapterJob, action: string, index?: number) {
    if (lock.current) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      const changed = await chapterCommand({ id: job.id, control: job.control, action, index, confirm: true })
      setJobs(rows => action === 'clear' ? rows.filter(r => r.id !== job.id) : rows.map(r => r.id === job.id ? changed : r))
      if (action === 'clear' && selected === job.id) { setSelected(''); setDetail(undefined) }
      setClearing('')
    } catch (e) { setError(errText(e, '请重新核对任务')) }
    finally { lock.current = false; setBusy(false); setRetry(v => v + 1) }
  }
  return <section className="min-w-0 space-y-3 border-t border-hairline pt-3 text-sm" aria-label="资料拆解任务">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="font-medium">资料拆解任务 · {jobs.length}</h3>
      <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => { setError(''); setRetry(v => v + 1); context?.reload() }}>刷新拆解任务</button>
    </div>
    {!context && <a className="text-primary" href="#practice/materials">在学习资料中拆解与核对</a>}
    {error && <Notice tone="error">{error}</Notice>}
    {!jobs.length && context && <p className="text-muted">在资料条目选择「拆解资料」，按章节提取要点并生成学习建议。</p>}
    {jobs.map(j => {
      const active = j.state === 'queued' || j.state === 'running'
      const current = context?.items.find(i => i.material === j.material)
      const stale = context && !sameSource(j,current)
      const reviewing = selected === j.id && context && detail?.id === selected
      return <div key={j.id} className="min-w-0 space-y-2 break-words rounded-xl border border-hairline p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <strong>{j.title} · {modes[j.mode]}</strong>
          <span>{j.priority && '优先 · '}{jobStates[j.state]} · {j.done} / {j.total} 章</span>
        </div>
        <progress className="h-1.5 w-full accent-primary" max={j.total} value={j.done} aria-label="已处理章节" />
        <p className="text-xs text-muted">复用 {j.reused} 章 · 本机执行 · 0 元 · {new Date(j.expires * 1000).toLocaleString()} 到期</p>
        {(stale || j.reason) && <Notice tone="warn">{stale ? '资料已变化或不可用，原任务不能用于新版本。请重新预览。' : j.reason}</Notice>}
        <fieldset disabled={busy} className="flex min-w-0 flex-wrap gap-2">
          {active && <button className="ui-btn ui-btn-sm" onClick={() => act(j,'pause')}>暂停拆解</button>}
          {!active && j.state !== 'ready' && !stale && <button className="ui-btn ui-btn-sm" onClick={() => act(j,'resume')}>{j.state === 'failed' ? '重试本章' : '继续拆解'}</button>}
          {j.state !== 'ready' && <button className="ui-btn ui-btn-sm" onClick={() => act(j,'priority')}>{j.priority ? '取消优先' : '优先拆解'}</button>}
          {context && j.state === 'ready' && <button className="ui-btn ui-btn-sm ui-btn-primary" onClick={() => {
            setSelected(selected === j.id ? '' : j.id); setDetail(undefined); setError('')
          }}>{selected === j.id ? '收起章节' : '核对章节'}</button>}
          {clearing !== j.id ? <button className="ui-btn ui-btn-sm" onClick={() => setClearing(j.id)}>{j.state === 'ready' ? '清理任务' : '取消拆解'}</button> : <>
            <span>清除本机文本和检查点，已保存成果不受影响。</span>
            <button className="ui-btn ui-btn-sm" onClick={() => act(j,'clear')}>确认清理</button>
            <button className="ui-btn ui-btn-sm" onClick={() => setClearing('')}>保留任务</button>
          </>}
        </fieldset>
        {reviewing && context && detail && <ChapterReview job={detail} context={context}
          disabled={busy || j.state !== 'ready' || j.control !== detail.control || !!stale} redo={index => act(j,'redo',index)} />}
      </div>
    })}
  </section>
}
