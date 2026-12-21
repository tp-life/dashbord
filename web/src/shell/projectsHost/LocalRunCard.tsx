import { useState } from 'react'
import { Cable, Hammer, Loader2, MonitorPlay, Play } from 'lucide-react'
import { formatBytes } from '../../api'
import { useFeatures } from '../features'
import { Switch } from '../../ui/forms'
import { Card, type Tone } from '../../ui/kit'
import type { LocalActions } from '@workbench-modules/localsvc/LocalModule'
import type { RunScript } from '@workbench-modules/localsvc/components/ProjectRunModal'
import { ServiceRowActions } from '@workbench-modules/localsvc/pages/ServiceRowActions'
import { formatCPU, formatDuration, StateBadge } from '@workbench-modules/localsvc/shared'
import type { LocalSnapshot } from '@workbench-modules/localsvc/types'
import { lazyComponent } from '../../ui/lazyComponent'

const QuickExposeModal = lazyComponent(() => import('@workbench-modules/frp/QuickExposeModal').then((m) => m.QuickExposeModal))

/** This project's services in 本机服务 and the way to add one (owned by the local controller). */
export interface ProjectLocal {
  services: LocalSnapshot[]
  loaded: boolean
  actions: LocalActions
  openRun: (script?: RunScript | null) => void
}

/** 项目概览 › 本机运行: the project's commands running as supervised local services. */
export function LocalRunCard({ local }: { local: ProjectLocal }) {
  const { services, actions } = local
  const { enabled: featureEnabled } = useFeatures()
  const [toggling, setToggling] = useState('')
  const [expose, setExpose] = useState<{ name: string; port: number } | null>(null)
  const toggle = async (s: LocalSnapshot) => {
    setToggling(s.id)
    await actions.setAutostart(s, !s.spec.autostart)
    setToggling('')
  }
  const running = services.filter((s) => s.status.state === 'running').length
  const bad = services.some((s) => s.status.state === 'failed' || s.status.state === 'not-found')
  const accent: Tone = bad ? 'error' : services.length > 0 && running === services.length ? 'ok' : running > 0 ? 'info' : 'neutral'
  return (
    <Card
      accent={accent}
      title="本机运行"
      description="在这台机器上托管运行，加入「本机服务」"
      actions={
        services.length > 0 ? (
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => local.openRun()}>
            <Play className="h-3 w-3" /> 添加
          </button>
        ) : undefined
      }
    >
      {!local.loaded ? (
        <div className="text-[13px] text-muted">加载中…</div>
      ) : services.length === 0 ? (
        <div className="space-y-3 text-[13px] text-muted">
          <p>把开发服务器、run 目标等命令作为常驻进程运行：可启停、看日志与资源、异常退出时自动重启，也可以开机启动。</p>
          <button type="button" className="ui-btn" onClick={() => local.openRun()}>
            <MonitorPlay className="h-3.5 w-3.5" /> 本机运行
          </button>
        </div>
      ) : (
        <div className="-mx-1 divide-y divide-hairline-soft">
          {services.map((s) => {
            const running = s.status.state === 'running'
            return (
              <div key={s.id} className="px-1 py-2.5 first:pt-0 last:pb-0">
                <div className="flex items-center gap-2">
                  <button type="button" className="min-w-0 flex-1 truncate text-left text-[13px] font-medium text-ink hover:underline" onClick={() => actions.openDrawer(s)}>
                    {s.name}
                  </button>
                  {actions.busy[s.id] === 'rebuild' ? (
                    <span className="inline-flex items-center gap-1 text-[12px] text-muted">
                      <Loader2 className="h-3 w-3 animate-spin" /> 构建中
                    </span>
                  ) : (
                    <StateBadge state={s.status.state} />
                  )}
                  {s.spec.build && (
                    <button
                      type="button"
                      className="ui-icon-btn h-7 w-7"
                      title={`重新构建并${running ? '重启' : '启动'}：${s.spec.build}`}
                      aria-label="重新构建并重启"
                      disabled={Boolean(actions.busy[s.id])}
                      onClick={() => actions.rebuild(s)}
                    >
                      <Hammer className="h-3.5 w-3.5" />
                    </button>
                  )}
                  <ServiceRowActions svc={s} actions={actions} />
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted-soft" title={s.spec.build ? `${s.spec.build} → ${s.spec.command}` : s.spec.command}>
                  {s.spec.build && <span className="text-muted">{s.spec.build} → </span>}
                  {s.spec.command}
                </div>
                <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[12px] text-muted">
                  {running && (
                    <>
                      <span className="font-mono">{formatCPU(s.usage.cpu)}</span>
                      <span className="font-mono">{s.usage.rss ? formatBytes(s.usage.rss) : '—'}</span>
                      <span>{formatDuration(s.status.since)}</span>
                      {s.usage.ports.slice(0, 3).map((p) =>
                        featureEnabled('network') ? (
                          <button
                            key={p}
                            type="button"
                            onClick={() => setExpose({ name: s.name, port: p })}
                            title={`通过 FRP 暴露本地端口 :${p}`}
                            className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 font-mono text-body hover:bg-surface-strong hover:text-tone-info"
                          >
                            :{p}
                            <Cable className="h-3 w-3 opacity-70" />
                          </button>
                        ) : (
                          <span key={p} className="font-mono">
                            :{p}
                          </span>
                        ),
                      )}
                    </>
                  )}
                  {!running && s.status.error && <span className="truncate text-tone-error">{s.status.error}</span>}
                  <label className="ml-auto flex shrink-0 items-center gap-2">
                    开机启动
                    <Switch label="开机启动" checked={Boolean(s.spec.autostart)} busy={toggling === s.id} onChange={() => toggle(s)} />
                  </label>
                </div>
              </div>
            )
          })}
        </div>
      )}
      {expose && (
        <QuickExposeModal
          open
          defaultName={expose.name}
          localPort={expose.port}
          onClose={() => setExpose(null)}
        />
      )}
    </Card>
  )
}
