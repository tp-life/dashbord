import { useState } from 'react'
import { Cable, Hammer, Loader2, Pencil, Play, Power, PowerOff, RotateCw, ScrollText, Square, Trash2 } from 'lucide-react'
import { useFeatures } from '../../../shell/features'
import { RowMenu } from '../../../ui/kit'
import type { LocalActions } from '../LocalModule'
import { btnIcon } from '../shared'
import type { LocalSnapshot } from '../types'
import { QuickExposeModal } from '../../tailscale/frp/QuickExposeModal'

/** Start/stop/restart/logs + overflow menu used by cards and table rows. */
export function ServiceRowActions({ svc, actions }: { svc: LocalSnapshot; actions: LocalActions }) {
  const { enabled: featureEnabled } = useFeatures()
  const [exposePort, setExposePort] = useState<number | null>(null)
  const busy = actions.busy[svc.id]
  const running = svc.status.state === 'running' || svc.status.state === 'starting'
  const canEnable = svc.kind === 'systemd' || svc.kind === 'launchd' || svc.kind === 'docker'
  const firstPort = svc.usage?.ports?.[0]

  return (
    <div className="flex shrink-0 items-center gap-0.5" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
      {running ? (
        <button aria-label="停止" title="停止" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'stop')} className={`${btnIcon}`}>
          {busy === 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />}
        </button>
      ) : (
        <button aria-label="启动" title="启动" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'start')} className={`${btnIcon}`}>
          {busy === 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
        </button>
      )}
      <button aria-label="重启" title="重启" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'restart')} className={`${btnIcon}`}>
        {busy === 'restart' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />}
      </button>
      <RowMenu
        size="sm"
        items={[
          { label: '查看日志', icon: ScrollText, onClick: () => actions.openDrawer(svc, 'logs') },
          {
            label: firstPort ? `通过 FRP 暴露端口 (:${firstPort})` : '通过 FRP 暴露端口',
            icon: Cable,
            hidden: !featureEnabled('network') || !firstPort,
            onClick: () => firstPort && setExposePort(firstPort),
          },
          { label: '重新构建并重启', icon: Hammer, hidden: svc.kind !== 'process' || !svc.spec.build, onClick: () => actions.rebuild(svc) },
          { label: '设为开机自启', icon: Power, hidden: !canEnable, onClick: () => actions.control(svc, 'enable') },
          { label: '取消开机自启', icon: PowerOff, hidden: !canEnable, onClick: () => actions.control(svc, 'disable') },
          {
            label: svc.spec.autostart ? '取消开机启动' : '开机启动（随 Dashbord）',
            icon: svc.spec.autostart ? PowerOff : Power,
            hidden: svc.kind !== 'process',
            onClick: () => actions.setAutostart(svc, !svc.spec.autostart),
          },
          { label: '编辑纳管信息', icon: Pencil, onClick: () => actions.openEdit(svc), separator: true },
          { label: '移除纳管', icon: Trash2, danger: true, onClick: () => actions.remove(svc) },
        ]}
      />
      {exposePort !== null && (
        <QuickExposeModal
          open
          defaultName={svc.name}
          localPort={exposePort}
          onClose={() => setExposePort(null)}
        />
      )}
    </div>
  )
}
