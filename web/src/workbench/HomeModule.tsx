import { Loader2 } from 'lucide-react'
import { ShellLayout, useSwitcherModules } from '../shell/Layout'
import { useShell } from '../shell/context'
import { useLive, type ModuleSummary, type Tone } from '../shell/live'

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

/** One module card on the workbench. */
export function ModuleCard({ s, icon: Icon, onOpen }: { s: ModuleSummary; icon?: any; onOpen: () => void }) {
  return (
    <button
      type="button"
      onClick={onOpen}
      className="group flex min-h-[168px] flex-col rounded-xl border border-hairline bg-canvas p-5 text-left transition hover:border-muted-soft hover:shadow-md"
    >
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
        {STATE_LABEL[s.state] && (
          <span className={`inline-flex shrink-0 items-center gap-1.5 text-[12px] ${TONE_TEXT[s.state] || 'text-muted'}`}>
            <span className={`h-2 w-2 rounded-full ${TONE_DOT[s.state]}`} />
            {STATE_LABEL[s.state]}
          </span>
        )}
      </div>
      {s.error && <div className="mt-3 truncate text-[12px] text-tone-error" title={s.error}>{s.error}</div>}
      {s.metrics.length > 0 && (
        <dl className="mt-auto grid grid-cols-2 gap-x-4 gap-y-3 pt-5 sm:grid-cols-4">
          {s.metrics.map((m) => (
            <div key={m.key} className="min-w-0">
              <dt className="truncate text-[12px] text-muted">{m.label}</dt>
              <dd className={`truncate font-mono text-[15px] font-semibold tabular-nums ${TONE_TEXT[m.tone as Tone] || 'text-ink'}`}>
                {m.value}
                {m.unit && <span className="ml-0.5 text-[12px] font-normal text-muted">{m.unit}</span>}
              </dd>
            </div>
          ))}
        </dl>
      )}
    </button>
  )
}

/** Workbench home page: an overview of every module. */
export function HomeModule({ active }: { active: boolean }) {
  const { setModule } = useShell()
  const { summary } = useLive()
  const metas = useSwitcherModules()
  if (!active) return null

  const iconOf = (id: string) => metas.find((m) => m.id === id)?.icon
  const visible = (summary?.summaries || []).filter((s) => !summary?.layout.hidden.includes(s.module_id))

  return (
    <ShellLayout>
      <div className="mb-6">
        <h1 className="text-2xl">工作台</h1>
        <p className="mt-1 text-sm text-muted">所有模块与已接入工具的状态总览</p>
      </div>
      {!summary ? (
        <div className="flex items-center gap-2 text-sm text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 正在汇总各模块状态…
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {visible.map((s) => (
            <ModuleCard key={s.module_id} s={s} icon={iconOf(s.module_id)} onOpen={() => setModule(s.module_id)} />
          ))}
        </div>
      )}
    </ShellLayout>
  )
}
