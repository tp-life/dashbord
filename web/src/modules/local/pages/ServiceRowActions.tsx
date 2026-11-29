import { Loader2, MoreHorizontal, Pencil, Play, RotateCw, ScrollText, Square, Trash2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { LocalActions } from '../LocalModule'
import { btnIcon } from '../shared'
import type { LocalSnapshot } from '../types'

/** Start/stop/restart/logs + overflow menu used by cards and table rows. */
export function ServiceRowActions({ svc, actions }: { svc: LocalSnapshot; actions: LocalActions }) {
  const busy = actions.busy[svc.id]
  const running = svc.status.state === 'running' || svc.status.state === 'starting'
  const [menu, setMenu] = useState(false)
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    if (!menu) return
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setMenu(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [menu])

  const canEnable = svc.kind === 'systemd' || svc.kind === 'launchd' || svc.kind === 'docker'

  return (
    <div className="flex shrink-0 items-center gap-0.5" onClick={(e) => e.stopPropagation()}>
      {running ? (
        <button title="停止" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'stop')} className={btnIcon}>
          {busy === 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />}
        </button>
      ) : (
        <button title="启动" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'start')} className={`${btnIcon} text-emerald-400`}>
          {busy === 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
        </button>
      )}
      <button title="重启" disabled={Boolean(busy)} onClick={() => actions.control(svc, 'restart')} className={btnIcon}>
        {busy === 'restart' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />}
      </button>
      <button title="日志" onClick={() => actions.openDrawer(svc, 'logs')} className={btnIcon}>
        <ScrollText className="h-3.5 w-3.5" />
      </button>
      <div ref={ref} className="relative">
        <button title="更多" onClick={() => setMenu((v) => !v)} className={btnIcon}>
          <MoreHorizontal className="h-3.5 w-3.5" />
        </button>
        {menu && (
          <div className="absolute right-0 top-full z-30 mt-1 w-40 overflow-hidden rounded-lg border border-slate-700 bg-slate-900 p-1 text-xs shadow-2xl">
            {canEnable && (
              <>
                <MenuItem onClick={() => { setMenu(false); actions.control(svc, 'enable') }}>设为开机自启</MenuItem>
                <MenuItem onClick={() => { setMenu(false); actions.control(svc, 'disable') }}>取消开机自启</MenuItem>
              </>
            )}
            <MenuItem onClick={() => { setMenu(false); actions.openEdit(svc) }}>
              <Pencil className="h-3 w-3" /> 编辑纳管信息
            </MenuItem>
            <MenuItem danger onClick={() => { setMenu(false); actions.remove(svc) }}>
              <Trash2 className="h-3 w-3" /> 移除纳管
            </MenuItem>
          </div>
        )}
      </div>
    </div>
  )
}

function MenuItem({ children, onClick, danger }: { children: React.ReactNode; onClick: () => void; danger?: boolean }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`flex w-full items-center gap-1.5 rounded-md px-2.5 py-1.5 text-left transition ${
        danger ? 'text-rose-300 hover:bg-rose-500/15' : 'text-slate-300 hover:bg-slate-800'
      }`}
    >
      {children}
    </button>
  )
}
