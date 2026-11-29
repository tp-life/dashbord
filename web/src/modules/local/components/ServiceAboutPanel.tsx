import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { AlertTriangle, BookOpen, CheckCircle2, ExternalLink, Info, Loader2, Package, RefreshCw, ScrollText, XCircle } from 'lucide-react'
import { api, formatTime } from '../../../api'
import type { HealthItem, LocalCandidate, LocalSnapshot, ServiceAbout } from '../types'

const HEALTH_META: Record<HealthItem['level'], { icon: any; cls: string }> = {
  ok: { icon: CheckCircle2, cls: 'text-emerald-300' },
  info: { icon: Info, cls: 'text-slate-300' },
  warn: { icon: AlertTriangle, cls: 'text-amber-300' },
  error: { icon: XCircle, cls: 'text-rose-300' },
}

/** Introduction (what the service is) and situation (health check + recent warnings) of a service. */
export function ServiceAboutPanel({ s, onOpenLogs }: { s: LocalSnapshot; onOpenLogs: () => void }) {
  const [about, setAbout] = useState<ServiceAbout | null>(null)
  const [err, setErr] = useState('')
  const [loading, setLoading] = useState(false)

  const load = useCallback(
    async (refresh = false) => {
      setLoading(true)
      try {
        setAbout(await api<ServiceAbout>(`/api/local/services/${s.id}/about${refresh ? '?refresh=1' : ''}`))
        setErr('')
      } catch (e: any) {
        setErr(e.message)
      } finally {
        setLoading(false)
      }
    },
    [s.id],
  )
  useEffect(() => {
    setAbout(null)
    load()
    const t = setInterval(() => load(), 20000)
    return () => clearInterval(t)
  }, [load])

  if (!about) {
    return (
      <div className="ui-card flex items-center gap-2 px-4 py-5 text-xs text-slate-500">
        {err ? (
          <span className="text-rose-300">{err}</span>
        ) : (
          <>
            <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在识别服务信息…
          </>
        )}
      </div>
    )
  }

  return (
    <div className="space-y-3">
      {/* Introduction */}
      <div className="ui-card px-4 py-3.5">
        <AboutIntro
          about={about}
          action={
            <button
              type="button"
              onClick={() => load(true)}
              disabled={loading}
              title="重新识别"
              className="shrink-0 rounded p-1 text-slate-500 hover:bg-slate-800 hover:text-slate-200 disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
          }
        />
      </div>

      {/* Situation */}
      <div className="ui-card px-4 py-3.5">
        <div className="mb-2 flex items-center justify-between">
          <div className="text-[10px] font-semibold uppercase tracking-wide text-slate-500">运行状况</div>
          <div className="text-[10px] text-slate-600">检查于 {formatTime(about.checked_at)}</div>
        </div>
        <div className="space-y-1.5">
          {about.health.length === 0 ? (
            <div className="text-xs text-slate-500">暂无可报告的状况</div>
          ) : (
            about.health.map((h, i) => {
              const meta = HEALTH_META[h.level] || HEALTH_META.info
              const Icon = meta.icon
              return (
                <div key={i} className={`flex items-start gap-2 text-xs leading-relaxed ${meta.cls}`}>
                  <Icon className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                  <span>{h.text}</span>
                </div>
              )
            })
          )}
        </div>

        {about.issues_source && (
          <div className="mt-3 border-t border-slate-800/60 pt-3">
            <div className="mb-1.5 flex items-center justify-between">
              <div className="text-[11px] text-slate-400">
                最近的警告与错误 <span className="text-slate-600">· {about.issues_source}</span>
              </div>
              <button type="button" onClick={onOpenLogs} className="flex items-center gap-1 text-[11px] text-teal-300 hover:text-teal-200">
                <ScrollText className="h-3 w-3" /> 查看完整日志
              </button>
            </div>
            {about.issues.length === 0 ? (
              <div className="flex items-center gap-1.5 text-[11px] text-emerald-300/80">
                <CheckCircle2 className="h-3 w-3" /> 近期日志中没有发现警告或错误
              </div>
            ) : (
              <div className="max-h-56 space-y-1 overflow-y-auto rounded-lg bg-slate-950/60 p-2">
                {[...about.issues].reverse().map((is, i) => (
                  <div key={i} className="flex gap-2 font-mono text-[10px] leading-relaxed">
                    <span className={`mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full ${is.level === 'error' ? 'bg-rose-400' : 'bg-amber-400'}`} />
                    {is.time && <span className="shrink-0 text-slate-500">{is.time}</span>}
                    <span className={`min-w-0 break-all ${is.level === 'error' ? 'text-rose-200/90' : 'text-amber-200/90'}`}>{is.text}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

/** What a service is: summary, description, package / project / links, and key facts. */
function AboutIntro({ about, action, compact }: { about: ServiceAbout; action?: ReactNode; compact?: boolean }) {
  const [expanded, setExpanded] = useState(false)
  const links = [...(about.homepage ? [about.homepage] : []), ...(about.docs || []).filter((d) => d !== about.homepage)]
  const longDesc = (about.description || '').length > 160
  return (
    <div className="space-y-3">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          {!compact && <div className="text-[10px] font-semibold uppercase tracking-wide text-slate-500">服务简介</div>}
          <div className={`${compact ? 'text-xs' : 'mt-1 text-sm'} leading-relaxed text-slate-100`}>
            {about.summary || <span className="text-slate-500">没有找到该服务的介绍信息</span>}
          </div>
        </div>
        {action}
      </div>
      {about.description && (
        <div className="text-xs leading-relaxed text-slate-400">
          <span className={expanded || !longDesc ? '' : 'line-clamp-3'}>{about.description}</span>
          {longDesc && (
            <button type="button" onClick={() => setExpanded((v) => !v)} className="ml-1 text-teal-300 hover:text-teal-200">
              {expanded ? '收起' : '展开'}
            </button>
          )}
        </div>
      )}
      {(links.length > 0 || about.package || about.project?.readme) && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
          {about.package && (
            <span className="flex items-center gap-1 rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-300">
              <Package className="h-3 w-3" />
              {about.package.manager} · {about.package.name}
              {about.package.version && <span className="text-slate-500">{about.package.version}</span>}
            </span>
          )}
          {about.project?.readme && (
            <span className="flex items-center gap-1 rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-300" title={about.project.readme}>
              <BookOpen className="h-3 w-3" />
              {about.project.readme.split('/').slice(-2).join('/')}
            </span>
          )}
          {links.map((l) =>
            /^https?:\/\//.test(l) ? (
              <a
                key={l}
                href={l}
                target="_blank"
                rel="noopener noreferrer"
                className="flex items-center gap-1 rounded bg-sky-500/10 px-1.5 py-0.5 text-sky-300 hover:bg-sky-500/20"
                title={l}
              >
                <ExternalLink className="h-3 w-3" />
                {linkLabel(l, l === about.homepage)}
              </a>
            ) : (
              <span key={l} className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-400" title="终端中执行 man 查看">
                {l.replace(/^man:/, 'man ')}
              </span>
            ),
          )}
        </div>
      )}
      {about.facts?.length > 0 && (
        <div className="grid grid-cols-1 gap-x-6 border-t border-slate-800/60 pt-2 sm:grid-cols-2">
          {about.facts.map((f) => (
            <div key={f.label + f.value} className="grid grid-cols-[84px_1fr] gap-2 py-1 text-[11px]">
              <div className="text-slate-500">{f.label}</div>
              <div className={`min-w-0 break-all text-slate-300 ${f.mono ? 'font-mono text-[10px]' : ''}`} title={f.value}>
                {f.value}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

const previewCache = new Map<string, ServiceAbout>()

/** Introduction of a not-yet-managed discover candidate, shown inline when its row is expanded. */
export function CandidateAbout({ c }: { c: LocalCandidate }) {
  const key = `${c.kind}|${c.scope || ''}|${c.engine || ''}|${c.ref}|${c.pid || 0}`
  const [about, setAbout] = useState<ServiceAbout | null>(previewCache.get(key) || null)
  const [err, setErr] = useState('')
  useEffect(() => {
    if (previewCache.has(key)) return
    let alive = true
    api<ServiceAbout>('/api/local/discover/about', {
      method: 'POST',
      body: JSON.stringify({ kind: c.kind, ref: c.ref, scope: c.scope, name: c.name, engine: c.engine, pid: c.pid, match: c.match, description: c.description }),
    })
      .then((a) => {
        previewCache.set(key, a)
        if (alive) setAbout(a)
      })
      .catch((e) => alive && setErr(e.message))
    return () => {
      alive = false
    }
  }, [key])
  return (
    <div className="border-t border-slate-800/60 bg-slate-950/40 px-3.5 py-3">
      {about ? (
        <AboutIntro about={about} compact />
      ) : err ? (
        <div className="text-[11px] text-rose-300">{err}</div>
      ) : (
        <div className="flex items-center gap-2 text-[11px] text-slate-500">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在识别服务信息…
        </div>
      )}
    </div>
  )
}

function linkLabel(url: string, isHome: boolean): string {
  try {
    const u = new URL(url)
    if (isHome) return '主页 · ' + u.hostname.replace(/^www\./, '')
    if (u.hostname === 'github.com') return 'GitHub · ' + u.pathname.split('/').filter(Boolean).slice(0, 2).join('/')
    return '文档 · ' + u.hostname.replace(/^www\./, '')
  } catch {
    return url
  }
}
