import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCircle2, Download, Loader2, PlugZap, XCircle } from 'lucide-react'
import { api } from '../api'

export interface InstallInfo {
  supported: boolean
  installed: boolean
  running: boolean
  version?: string
  action: 'install' | 'adopt'
  message?: string
}

interface InstallJob {
  running: boolean
  done: boolean
  error?: string
  message?: string
  logs: string[]
}

/**
 * One-click install / adopt for connectors that implement the backend Installer. It detects what is
 * present, runs the install in the background (logs are polled) and reports completion; the backend
 * saves the connection settings and enables the integration on success.
 */
export function InstallPanel({
  id,
  title,
  autoStart,
  onInstalled,
  onNotify,
}: {
  id: string
  title: string
  /** Start immediately (once) when detection says the tool still needs installing or adopting. */
  autoStart: boolean
  onInstalled: () => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [info, setInfo] = useState<InstallInfo | null>(null)
  const [job, setJob] = useState<InstallJob | null>(null)
  const [starting, setStarting] = useState(false)
  const started = useRef(false)
  const finished = useRef(false)
  const logRef = useRef<HTMLDivElement>(null)

  const poll = useCallback(
    async (detect: boolean) => {
      try {
        const r = await api<{ info?: InstallInfo; job?: InstallJob }>(`/api/connectors/${id}/install${detect ? '' : '?detect=0'}`)
        if (r.info) setInfo(r.info)
        setJob(r.job || null)
        return r
      } catch (e: any) {
        onNotify(e.message, true)
        return null
      }
    },
    [id, onNotify],
  )

  const start = useCallback(async () => {
    started.current = true
    finished.current = false
    setStarting(true)
    try {
      setJob(await api<InstallJob>(`/api/connectors/${id}/install`, { method: 'POST' }))
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setStarting(false)
    }
  }, [id, onNotify])

  useEffect(() => {
    poll(true).then((r) => {
      if (r?.job?.running) started.current = true
    })
  }, [poll])

  useEffect(() => {
    if (autoStart && info?.supported && !started.current && !job?.running) start()
  }, [autoStart, info, job?.running, start])

  useEffect(() => {
    if (!job?.running) return
    const t = setInterval(() => poll(false), 1000)
    return () => clearInterval(t)
  }, [job?.running, poll])

  useEffect(() => {
    if (job?.done && started.current && !finished.current) {
      finished.current = true
      if (job.error) onNotify(`${title} 安装失败：${job.error}`, true)
      else {
        onNotify(`${title} 已安装并启用`)
        onInstalled()
      }
    }
  }, [job, title, onInstalled, onNotify])

  useEffect(() => {
    logRef.current?.scrollTo({ top: logRef.current.scrollHeight })
  }, [job?.logs.length])

  if (!info) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-slate-800 bg-slate-950/50 p-3 text-slate-400">
        <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在检测本机 {title}…
      </div>
    )
  }
  if (!info.supported) {
    return <div className="rounded-lg border border-slate-800 bg-slate-950/50 p-3 text-slate-400">{info.message || '当前系统不支持自动安装'}</div>
  }

  const adopt = info.action === 'adopt'
  const busy = starting || job?.running
  return (
    <div className="space-y-2.5 rounded-lg border border-emerald-500/25 bg-emerald-500/5 p-3.5">
      <div className="flex items-start justify-between gap-3">
        <div className="flex items-start gap-2">
          {adopt ? <PlugZap className="mt-0.5 h-4 w-4 shrink-0 text-emerald-300" /> : <Download className="mt-0.5 h-4 w-4 shrink-0 text-emerald-300" />}
          <div>
            <div className="font-medium text-emerald-100">
              {adopt ? `接入本机已安装的 ${title}` : `一键安装 ${title}`}
              {info.version && <span className="ml-2 font-mono text-[10px] text-emerald-300/70">{info.version}</span>}
              {info.installed && (
                <span className={`ml-2 rounded-full px-1.5 py-0.5 text-[10px] ${info.running ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-800 text-slate-400'}`}>
                  {info.running ? '运行中' : '未运行'}
                </span>
              )}
            </div>
            <div className="mt-0.5 text-[11px] text-emerald-100/70">{info.message}</div>
            <div className="mt-0.5 text-[11px] text-emerald-100/50">需要 root 的步骤使用「本机服务 · 设置」中保存的 sudo 密码；完成后自动填写下方连接配置并启用</div>
          </div>
        </div>
        <button
          type="button"
          disabled={busy}
          onClick={start}
          className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-1.5 font-medium text-white hover:bg-emerald-500 disabled:opacity-60"
        >
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          {busy ? '执行中…' : job?.error ? '重试' : adopt ? '检测并接入' : '开始安装'}
        </button>
      </div>
      {job && (
        <div ref={logRef} className="max-h-48 overflow-y-auto rounded-md border border-slate-800 bg-[#070a12] p-2.5 font-mono text-[11px] leading-relaxed">
          {job.logs.map((l, i) => (
            <div key={i} className={l.startsWith('[失败]') ? 'text-rose-300' : l.startsWith('[完成]') ? 'text-emerald-300' : 'text-slate-300'}>
              {l}
            </div>
          ))}
          {job.running && <Loader2 className="mt-1 h-3 w-3 animate-spin text-slate-500" />}
          {job.done && (
            <div className={`mt-1 flex items-center gap-1 ${job.error ? 'text-rose-300' : 'text-emerald-300'}`}>
              {job.error ? <XCircle className="h-3.5 w-3.5" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
              {job.error || job.message || '完成'}
            </div>
          )}
        </div>
      )}
    </div>
  )
}
