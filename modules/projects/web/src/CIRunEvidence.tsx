/** 作业差异与平台产物摘要。两个请求独立处理，任一不可用都不妨碍查看另一组证据。 */
import { useEffect, useState } from 'react'
import { ciApi, fmtDuration, runState, type CIArtifact, type Job, type WorkflowRun } from './api'
import { jobPairs } from './ciComparison'

/** 接收作业快照，返回状态和耗时，缺项明确标为未出现，不将未知状态当失败，无异常。 */
function summary(job?: Job) {
  if (!job) return '未出现'
  const states = { running: '进行中', success: '通过', failure: '失败', cancelled: '取消', skipped: '跳过', unknown: '未知' }
  const duration = job.status === 'completed' && !job.completed_at ? '' : fmtDuration(job.started_at, job.completed_at)
  return [states[runState(job)], duration].filter(Boolean).join(' · ')
}

/** 接收项目、来源、选中的运行、作业列表和平台。返回产物摘要，平台错误或超出单页时提示用户转到原始运行。 */
export function Artifacts({ projectId, source, run, jobs, provider }: {
  projectId: string; source: string; run: WorkflowRun; jobs: Job[] | null; provider: string
}) {
  const [result, setResult] = useState<{ total_count: number; artifacts: CIArtifact[] }>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (provider !== 'github') return
    const request = new AbortController()
    void ciApi.artifacts(projectId, run.id, source, request.signal).then(
      page => { if (!request.signal.aborted) setResult(page) },
      failure => { if (!request.signal.aborted) setError(failure.message || '平台产物不可用') },
    )
    return () => request.abort()
  }, [projectId, source, run.id, provider])
  const files = provider === 'gitlab' ? jobs?.flatMap(job => job.artifacts ?? []) : result?.artifacts
  return (
    <div className="space-y-1 break-all text-xs text-muted">
      <strong>构建产物</strong>
      {error ? <p>{error}</p> : !files ? <p>暂未取得产物清单。</p> : !files.length ? <p>当前返回范围内未列出归档。</p> :
        files.map((file, index) => <p key={index}>
          {file.job && file.job + ' · '}{file.name} · {file.size_in_bytes.toLocaleString()} 字节
          {file.expired ? ' · 已过期' : file.expires_at ? ' · 到期 ' + new Date(file.expires_at).toLocaleString() : ''}
          {file.digest && <code className="block">{file.digest}</code>}
        </p>)}
      {result && result.total_count > result.artifacts.length && <p>仅显示前 {result.artifacts.length} 项。</p>}
      <a className="text-tone-info hover:underline" href={run.html_url} target="_blank" rel="noreferrer">前往平台核对与下载</a>
    </div>
  )
}

/** 接收项目、来源、当前作业、前一次运行及当前运行，返回按需加载的比较。切换运行即取消旧请求，失败时不制造新增或删除。 */
export function JobComparison({ projectId, source, jobs, previous, run }: {
  projectId: string; source: string; jobs: Job[]; previous: WorkflowRun; run: WorkflowRun
}) {
  const [open, setOpen] = useState(false)
  const [before, setBefore] = useState<Job[]>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    const request = new AbortController()
    setError('')
    setBefore(undefined)
    void ciApi.jobs(projectId, previous.id, source, request.signal).then(
      data => { if (!request.signal.aborted) setBefore(data) },
      failure => { if (!request.signal.aborted) setError(failure.message || '前一次运行不可用') },
    )
    return () => request.abort()
  }, [open, projectId, source, previous.id])
  return (
    <div className="space-y-2 break-all text-xs">
      <button type="button" className="ui-btn ui-btn-sm" aria-expanded={open} onClick={() => setOpen(value => !value)}>
        {open ? '收起比较' : '与本页上一次运行比较'} · #{previous.run_number} → #{run.run_number}
      </button>
      {open && <>
        <p>提交 <code>{previous.head_sha}</code> → <code>{run.head_sha}</code></p>
        {error ? <p className="text-tone-error">{error}</p> : !before ? <p>读取上一次运行…</p> :
          before.length >= 100 || jobs.length >= 100 ? <p>作业可能超过单页上限，请在平台比较完整列表。</p> :
          jobPairs(before, jobs).map(pair => <p key={pair.name}>
            <strong>{pair.name}</strong> · {pair.ambiguous ? '存在同名作业，请在平台核对' : summary(pair.left) + ' → ' + summary(pair.right)}
          </p>)}
        <a href={previous.html_url} className="text-tone-info" target="_blank" rel="noreferrer">打开前一次运行</a>
      </>}
    </div>
  )
}
