import { useEffect, useMemo, useState } from 'react'
import { ArrowRight, CheckSquare, Download, Flag, GitBranch, Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { openLink, useLiveEvent } from '../../shell/live'
import { Card, Pill } from '../../ui/kit'
import { isDirty, planApi, projectsApi, relTime, type AggregatedMilestone, type HubProject } from './api'
import { dueLabel } from './PlanTab'
import { projectColor } from './visual'

/**
 * Developer-focused status overview embedded into the unified Projects 概览 page:
 * highlights dirty/ahead/behind/error repos and upcoming cross-project milestones.
 */
export function DevOverviewSection({
  onOpenProject,
  onOpenProjects,
}: {
  onOpenProject: (id: string) => void
  onOpenProjects: () => void
}) {
  const { notify } = useShell()
  const [projects, setProjects] = useState<HubProject[]>([])
  const [milestones, setMilestones] = useState<AggregatedMilestone[]>([])
  const [pulling, setPulling] = useState(false)

  const load = () => {
    projectsApi.list().then((l) => setProjects(l.filter((p) => !p.archived)), () => {})
    planApi.allMilestones().then(setMilestones, () => {})
  }

  useEffect(() => {
    load()
  }, [])

  useLiveEvent((m) => {
    if (m.type === 'projects.changed' || m.type === 'reset') load()
  })

  const attention = useMemo(() => {
    const score = (p: HubProject) => {
      const g = p.git
      if (!g) return 0
      let s = 0
      if (g.error) s += 100
      if ((g.conflicted || 0) > 0) s += 90
      if (isDirty(g)) s += 40 + g.changed + g.untracked
      if (g.behind > 0) s += 30 + g.behind
      if (g.ahead > 0) s += 20 + g.ahead
      if (p.pinned) s += 5
      return s
    }
    return projects
      .map((p) => ({ p, s: score(p) }))
      .filter((x) => x.s >= 20)
      .sort((a, b) => b.s - a.s)
      .slice(0, 6)
      .map((x) => x.p)
  }, [projects])

  const behindCount = useMemo(() => projects.filter((p) => (p.git?.behind || 0) > 0).length, [projects])

  if (attention.length === 0 && milestones.length === 0) return null

  const pullBehind = async () => {
    setPulling(true)
    try {
      const res = await projectsApi.batch('pull_behind')
      const ok = res.results.filter((r) => r.ok).length
      const fail = res.results.length - ok
      notify(`批量拉取完成：成功 ${ok} 个${fail > 0 ? `，失败 ${fail} 个` : ''}`, fail > 0)
      load()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setPulling(false)
    }
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <h2 className="text-[15px] font-semibold text-ink">研发态速览</h2>
        <div className="flex items-center gap-2">
          {behindCount > 0 && (
            <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={pulling} onClick={() => void pullBehind()}>
              {pulling ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
              拉取落后仓库 ({behindCount})
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => openLink({ module: 'projects', tab: 'tasks' })}>
            <CheckSquare className="h-3.5 w-3.5" /> 全部任务
          </button>
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onOpenProjects}>
            全部项目 <ArrowRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      <div className={`grid gap-4 ${attention.length > 0 && milestones.length > 0 ? 'lg:grid-cols-2' : ''}`}>
        {attention.length > 0 && (
          <Card title={`待处理仓库 · ${attention.length}`} flush>
            {attention.map((p) => {
              const g = p.git
              const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
              return (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => onOpenProject(p.id)}
                  className="flex w-full items-center gap-2.5 border-b border-hairline-soft px-4 py-2.5 text-left last:border-b-0 hover:bg-surface"
                >
                  <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium text-ink">{p.name}</div>
                    <div className="truncate font-mono text-[11.5px] text-muted">
                      {g?.error ? <span className="text-tone-error">{g.error}</span> : `${g?.branch || ''}${g?.head_at ? ` · ${relTime(g.head_at)}` : ''}`}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {dirty > 0 && <Pill tone="warn" dot>{dirty} 改动</Pill>}
                    {g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead}</Pill>}
                    {g && g.behind > 0 && <Pill tone="info">↓{g.behind}</Pill>}
                  </div>
                </button>
              )
            })}
          </Card>
        )}

        {milestones.length > 0 && (
          <Card
            title={`近期里程碑 · ${milestones.length}`}
            flush
            actions={
              <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => openLink({ module: 'projects', tab: 'tasks' })}>
                全部任务
              </button>
            }
          >
            {milestones.slice(0, 5).map((m) => {
              const pct = m.total_tasks > 0 ? Math.round((m.done_tasks / m.total_tasks) * 100) : 0
              const c = projectColor(m.project_id)
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => openLink({ module: 'projects', tab: m.project_id, ref: `milestone:${m.id}` })}
                  className="block w-full border-b border-hairline-soft px-4 py-2.5 text-left last:border-b-0 hover:bg-surface"
                >
                  <div className="flex items-center gap-2 text-[13px]">
                    <Flag className="h-3.5 w-3.5 shrink-0" style={{ color: m.overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                    <span className="truncate font-medium text-ink">{m.title}</span>
                    <span className="rounded px-1.5 py-0.5 text-[10.5px]" style={{ background: c.bg, color: c.fg }}>
                      {m.project_name}
                    </span>
                    <span className={`ml-auto shrink-0 text-[11.5px] ${m.overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                      {m.due_at ? dueLabel(m.due_at, true) + (m.overdue ? ' · 逾期' : '') : '未定日期'}
                    </span>
                  </div>
                  <div className="mt-1.5 flex items-center gap-2">
                    <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-sunken">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: m.overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                    </div>
                    <span className="font-mono text-[11px] text-muted">
                      {m.done_tasks}/{m.total_tasks}
                    </span>
                  </div>
                </button>
              )
            })}
          </Card>
        )}
      </div>
    </div>
  )
}
