import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, ChevronRight, CircleCheck, Eye, EyeOff, GripVertical, LayoutGrid, Loader2 } from 'lucide-react'
import { api } from '../api'
import { ShellLayout, useSwitcherModules } from '../shell/Layout'
import { useShell } from '../shell/context'
import { openLink, openTask, useLive, useLiveEvent, type ActivityItem, type Alert, type ModuleSummary, type Tone } from '../shell/live'
import { ActivityRow, TaskRow, useModuleLabel } from './shared'
import { RUNTIME_LABEL } from '../components/ConnectorRuntime'

export const TONE_DOT: Record<Tone, string> = {
  ok: 'bg-tone-ok',
  warn: 'bg-tone-warn',
  error: 'bg-tone-error',
  info: 'bg-tone-info',
  muted: 'bg-tone-muted',
  unknown: 'bg-tone-muted',
}

export const TONE_TEXT: Partial<Record<Tone, string>> = {
  ok: 'text-tone-ok',
  warn: 'text-tone-warn',
  error: 'text-tone-error',
  info: 'text-tone-info',
}

const STATE_LABEL: Record<Tone, string> = {
  ok: '正常',
  warn: '需要关注',
  error: '异常',
  info: '进行中',
  muted: '',
  unknown: '状态未知',
}

// ---------- module card ----------

function CardBody({ s, icon: Icon }: { s: ModuleSummary; icon?: any }) {
  const { summary } = useLive()
  // External tools show both dimensions: the card state is 接入 (health + summary), this is 运行.
  const runtime = s.kind === 'connector' ? summary?.connectors.find((c) => c.id === s.module_id)?.runtime.state : undefined
  return (
    <>
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          {Icon && (
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-surface text-body">
              <Icon className="h-4 w-4" />
            </div>
          )}
          <div className="min-w-0">
            <div className="truncate text-[15px] font-semibold text-ink">{s.title}</div>
            {s.headline && <div className="truncate text-[13px] text-muted">{s.headline}</div>}
          </div>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-1">
          {STATE_LABEL[s.state] && (
            <span className={`inline-flex items-center gap-1.5 text-[12px] ${TONE_TEXT[s.state] || 'text-muted'}`}>
              <span className={`h-2 w-2 rounded-full ${TONE_DOT[s.state]}`} />
              {STATE_LABEL[s.state]}
            </span>
          )}
          {runtime && runtime !== 'unknown' && (
            <span className={`text-[11px] ${runtime === 'running' ? 'text-muted' : runtime === 'failed' ? 'text-tone-error' : 'text-tone-warn'}`}>
              服务{RUNTIME_LABEL[runtime]}
            </span>
          )}
        </div>
      </div>
      {s.error && (
        <div className="mt-3 truncate text-[12px] text-tone-error" title={s.error}>
          {s.error}
        </div>
      )}
      {s.metrics.length > 0 && (
        <dl className="mt-auto grid grid-cols-2 gap-x-4 gap-y-3 pt-5 sm:grid-cols-4">
          {s.metrics.map((m) => (
            <div key={m.key} className="min-w-0">
              <dt className="truncate text-[12px] text-muted">{m.label}</dt>
              <dd className={`truncate font-mono text-[15px] font-semibold tabular-nums ${TONE_TEXT[m.tone as Tone] || 'text-ink'}`} title={m.value}>
                {m.value}
                {m.unit && <span className="ml-0.5 text-[12px] font-normal text-muted">{m.unit}</span>}
              </dd>
            </div>
          ))}
        </dl>
      )}
    </>
  )
}

const CARD = 'flex min-h-[168px] flex-col rounded-xl border bg-canvas p-5 text-left'

/** A module card that opens the module. */
export function ModuleCard({ s, icon, onOpen }: { s: ModuleSummary; icon?: any; onOpen: () => void }) {
  return (
    <button type="button" onClick={onOpen} className={`${CARD} border-hairline transition hover:border-muted-soft hover:shadow-md`}>
      <CardBody s={s} icon={icon} />
    </button>
  )
}

// ---------- alerts ----------

const SEVERITY_RANK: Partial<Record<Tone, number>> = { error: 0, warn: 1 }

function AlertsBar({ summaries, label }: { summaries: ModuleSummary[]; label: (id: string) => string }) {
  const [expanded, setExpanded] = useState(false)
  const alerts: (Alert & { module: string })[] = summaries
    .flatMap((s) => s.alerts.map((a) => ({ ...a, module: s.module_id })))
    .sort((a, b) => (SEVERITY_RANK[a.severity] ?? 2) - (SEVERITY_RANK[b.severity] ?? 2))

  if (alerts.length === 0) {
    return (
      <div className="mb-6 flex items-center gap-2 rounded-xl border border-hairline bg-tone-ok-soft px-4 py-3 text-[13px] text-tone-ok">
        <CircleCheck className="h-4 w-4" /> 一切正常，没有需要处理的告警
      </div>
    )
  }
  const errors = alerts.filter((a) => a.severity === 'error').length
  const shown = expanded ? alerts : alerts.slice(0, 4)
  return (
    <section aria-label="告警" className="mb-6 overflow-hidden rounded-xl border border-hairline">
      <div className={`flex items-center justify-between px-4 py-2.5 text-[13px] font-semibold ${errors ? 'bg-tone-error-soft text-tone-error' : 'bg-tone-warn-soft text-tone-warn'}`}>
        <span>
          {alerts.length} 项需要关注{errors ? `（${errors} 项异常）` : ''}
        </span>
        {alerts.length > 4 && (
          <button type="button" onClick={() => setExpanded((v) => !v)} className="inline-flex items-center gap-1 text-[12px] font-medium opacity-80 hover:opacity-100">
            {expanded ? '收起' : `全部 ${alerts.length} 项`}
            <ChevronDown className={`h-3.5 w-3.5 transition ${expanded ? 'rotate-180' : ''}`} />
          </button>
        )}
      </div>
      <ul className="divide-y divide-hairline-soft">
        {shown.map((a) => (
          <li key={a.module + a.id}>
            <button
              type="button"
              disabled={!a.link}
              onClick={() => openLink(a.link)}
              className="flex w-full items-center gap-3 px-4 py-2.5 text-left transition enabled:hover:bg-surface"
            >
              <span className={`h-2 w-2 shrink-0 rounded-full ${TONE_DOT[a.severity] || 'bg-tone-muted'}`} />
              <span className="min-w-0 flex-1">
                <span className="text-[13px] font-medium text-ink">{a.title}</span>
                {a.detail && <span className="ml-2 truncate text-[12px] text-muted">{a.detail}</span>}
              </span>
              <span className="shrink-0 text-[12px] text-muted">{label(a.module)}</span>
              {a.link && <ChevronRight className="h-4 w-4 shrink-0 text-muted-soft" />}
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}

// ---------- layout editing ----------

interface Draft {
  order: string[]
  hidden: string[]
}

/** Moves id to the position of target within order. */
function moveTo(order: string[], id: string, target: string): string[] {
  if (id === target) return order
  const from = order.indexOf(id)
  const rest = order.filter((x) => x !== id)
  const at = rest.indexOf(target)
  rest.splice(from < order.indexOf(target) ? at + 1 : at, 0, id)
  return rest
}

function EditableGrid({
  draft,
  setDraft,
  byId,
  iconOf,
}: {
  draft: Draft
  setDraft: (fn: (d: Draft) => Draft) => void
  byId: Map<string, ModuleSummary>
  iconOf: (id: string) => any
}) {
  const [dragId, setDragId] = useState<string | null>(null)
  const [focusId, setFocusId] = useState<string | null>(null)
  const refs = useRef(new Map<string, HTMLDivElement>())
  const visible = draft.order.filter((id) => !draft.hidden.includes(id) && byId.has(id))
  const hidden = draft.order.filter((id) => draft.hidden.includes(id) && byId.has(id))

  // Keep keyboard focus on the card that was just moved.
  useLayoutEffect(() => {
    if (focusId) refs.current.get(focusId)?.focus()
  }, [draft.order, focusId])

  const step = (id: string, dir: -1 | 1) => {
    const i = visible.indexOf(id)
    const target = visible[i + dir]
    if (!target) return
    setFocusId(id)
    setDraft((d) => ({ ...d, order: moveTo(d.order, id, target) }))
  }
  const setHidden = (id: string, hide: boolean) =>
    setDraft((d) => ({ ...d, hidden: hide ? [...d.hidden, id] : d.hidden.filter((x) => x !== id) }))

  return (
    <>
      <p className="mb-3 text-[12px] text-muted">拖动卡片调整顺序，或选中卡片后用方向键移动；点击眼睛图标隐藏。</p>
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {visible.map((id, i) => (
          <div
            key={id}
            ref={(el) => {
              if (el) refs.current.set(id, el)
              else refs.current.delete(id)
            }}
            tabIndex={0}
            draggable
            aria-label={`${byId.get(id)!.title}，第 ${i + 1} 个，共 ${visible.length} 个。方向键移动`}
            onDragStart={(e) => {
              setDragId(id)
              e.dataTransfer.effectAllowed = 'move'
              e.dataTransfer.setData('text/plain', id)
            }}
            onDragOver={(e) => {
              e.preventDefault()
              if (dragId && dragId !== id) setDraft((d) => ({ ...d, order: moveTo(d.order, dragId, id) }))
            }}
            onDragEnd={() => setDragId(null)}
            onDrop={(e) => e.preventDefault()}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
                e.preventDefault()
                step(id, -1)
              } else if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
                e.preventDefault()
                step(id, 1)
              }
            }}
            className={`${CARD} relative cursor-grab border-dashed border-muted-soft select-none focus-visible:outline-2 ${dragId === id ? 'opacity-40' : ''}`}
          >
            <div className="pointer-events-none">
              <CardBody s={byId.get(id)!} icon={iconOf(id)} />
            </div>
            <div className="absolute right-3 top-3 flex items-center gap-1 bg-canvas">
              <GripVertical className="h-4 w-4 text-muted-soft" aria-hidden />
              <button
                type="button"
                onClick={() => setHidden(id, true)}
                title="隐藏此卡片"
                className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted hover:bg-surface-strong hover:text-ink"
              >
                <EyeOff className="h-4 w-4" />
              </button>
            </div>
          </div>
        ))}
      </div>
      {hidden.length > 0 && (
        <div className="mt-5 rounded-xl border border-hairline bg-surface p-4">
          <div className="mb-2 text-[12px] font-medium text-muted">已隐藏</div>
          <div className="flex flex-wrap gap-2">
            {hidden.map((id) => (
              <button
                key={id}
                type="button"
                onClick={() => setHidden(id, false)}
                className="inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-canvas px-2.5 py-1.5 text-[13px] text-body hover:border-muted-soft"
              >
                <Eye className="h-3.5 w-3.5" /> {byId.get(id)!.title}
              </button>
            ))}
          </div>
        </div>
      )}
    </>
  )
}

// ---------- panels ----------

function Panel({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex min-h-0 flex-col rounded-xl border border-hairline">
      <div className="flex items-center justify-between border-b border-hairline px-4 py-3">
        <h3 className="text-sm">{title}</h3>
        {action}
      </div>
      <div className="p-1.5">{children}</div>
    </section>
  )
}

function RecentActivity({ label, active }: { label: (id: string) => string; active: boolean }) {
  const { setCenterOpen } = useLive()
  const [items, setItems] = useState<ActivityItem[] | null>(null)
  const load = useCallback(async () => {
    try {
      const page = await api<{ items: ActivityItem[] }>('/api/activity?limit=8')
      setItems(page.items)
    } catch {
      setItems((prev) => prev ?? [])
    }
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (m.seq && m.activity) {
      const a = m.activity
      setItems((prev) => [a, ...(prev || []).filter((x) => x.seq !== a.seq)].slice(0, 8))
    } else if (m.type === 'activity.read' || m.type === 'activity.cleared' || m.type === 'reset') {
      load()
    }
  })
  return (
    <Panel
      title="最近活动"
      action={
        <button type="button" onClick={() => setCenterOpen(true)} className="text-[12px] text-muted hover:text-ink">
          查看全部
        </button>
      }
    >
      {items === null ? (
        <div className="flex justify-center py-6">
          <Loader2 className="h-4 w-4 animate-spin text-muted" />
        </div>
      ) : items.length === 0 ? (
        <div className="px-3 py-8 text-center text-[13px] text-muted">还没有活动记录</div>
      ) : (
        items.map((a) => <ActivityRow key={a.seq} a={a} label={label} onOpen={() => (a.link ? openLink(a.link) : setCenterOpen(true))} />)
      )}
    </Panel>
  )
}

// ---------- page ----------

/** Workbench home page: alerts, module cards (sortable, hideable), tasks and recent activity. */
export function HomeModule({ active }: { active: boolean }) {
  const { setModule, notify } = useShell()
  const { summary, tasks, reloadSummary } = useLive()
  const metas = useSwitcherModules()
  const label = useModuleLabel()
  const [draft, setDraftState] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const setDraft = useCallback((fn: (d: Draft) => Draft) => setDraftState((d) => (d ? fn(d) : d)), [])

  if (!active) return null

  const iconOf = (id: string) => metas.find((m) => m.id === id)?.icon
  const summaries = summary?.summaries || []
  const byId = new Map(summaries.map((s) => [s.module_id, s]))
  const hiddenNow = summary?.layout.hidden || []
  const visible = summaries.filter((s) => !hiddenNow.includes(s.module_id))

  const startEdit = () => setDraftState({ order: summary?.layout.order || summaries.map((s) => s.module_id), hidden: [...hiddenNow] })
  const save = async () => {
    if (!draft) return
    setSaving(true)
    try {
      await api('/api/workspace/layout', { method: 'PUT', body: JSON.stringify(draft) })
      await reloadSummary()
      setDraftState(null)
    } catch (e: any) {
      notify(`保存布局失败：${e.message}`, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <ShellLayout>
      <div className="mb-6 flex items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl">工作台</h1>
          <p className="mt-1 text-sm text-muted">所有模块与已接入工具的状态总览</p>
        </div>
        {summary &&
          (draft ? (
            <div className="flex items-center gap-2">
              <button type="button" onClick={() => setDraftState(null)} className="h-9 rounded-lg border border-hairline px-3.5 text-[13px] text-body hover:bg-surface">
                取消
              </button>
              <button
                type="button"
                onClick={save}
                disabled={saving}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-[13px] font-semibold text-on-primary hover:opacity-90 disabled:opacity-60"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                完成
              </button>
            </div>
          ) : (
            <button type="button" onClick={startEdit} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-hairline px-3.5 text-[13px] text-body hover:bg-surface">
              <LayoutGrid className="h-4 w-4" /> 编辑布局
            </button>
          ))}
      </div>

      {!summary ? (
        <div className="flex items-center gap-2 text-sm text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 正在汇总各模块状态…
        </div>
      ) : (
        <>
          {!draft && <AlertsBar summaries={summaries} label={label} />}
          {draft ? (
            <EditableGrid draft={draft} setDraft={setDraft} byId={byId} iconOf={iconOf} />
          ) : (
            <>
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
                {visible.map((s) => (
                  <ModuleCard key={s.module_id} s={s} icon={iconOf(s.module_id)} onOpen={() => setModule(s.module_id)} />
                ))}
              </div>
              {hiddenNow.length > 0 && (
                <button type="button" onClick={startEdit} className="mt-3 text-[12px] text-muted hover:text-ink">
                  {hiddenNow.length} 张卡片已隐藏，点击管理
                </button>
              )}
            </>
          )}

          {!draft && (
            <div className="mt-8 grid gap-4 lg:grid-cols-2">
              <Panel title="后台任务">
                {tasks.length === 0 ? (
                  <div className="px-3 py-8 text-center text-[13px] text-muted">没有运行中或刚结束的任务</div>
                ) : (
                  tasks.slice(0, 6).map((t) => <TaskRow key={t.id} t={t} label={label} onOpen={() => openTask(t)} />)
                )}
              </Panel>
              <RecentActivity label={label} active={active} />
            </div>
          )}
        </>
      )}
    </ShellLayout>
  )
}
