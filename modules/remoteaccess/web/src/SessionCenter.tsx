import { useCallback, useEffect, useState } from 'react'
import { ExternalLink, Layers, Monitor, PowerOff, Terminal, X } from 'lucide-react'
import { openWorkspace, raApi } from './api'
import { authLostEvent, Dialog, Pill, useLiveEvent, useShell } from './runtime'
import type { RemoteSession } from './types'

/**
 * 全局远程访问会话中心（方案 §2.2 Q25）：
 * 按终端与远程桌面分组显示当前会话的目标、身份、来源、状态；
 * 支持切换、续接、单独断开、确认后全部断开；原生客户端明确标示「已交给系统，状态未知」并单列可管理的本地转发。
 */
export function SessionCenter() {
  const { confirm, notify } = useShell()
  const [sessions, setSessions] = useState<RemoteSession[]>([])
  const [open, setOpen] = useState(false)
  const [nowMs, setNowMs] = useState(() => Date.now())

  useEffect(() => {
    if (!open) return
    setNowMs(Date.now())
    const t = window.setInterval(() => setNowMs(Date.now()), 15000)
    return () => window.clearInterval(t)
  }, [open])

  const formatElapsed = (iso?: string) => {
    if (!iso) return ''
    const sec = Math.max(0, Math.floor((nowMs - new Date(iso).getTime()) / 1000))
    if (sec < 60) return `${sec}秒`
    const min = Math.floor(sec / 60)
    if (min < 60) return `${min}分${sec % 60}秒`
    return `${Math.floor(min / 60)}时${min % 60}分`
  }

  const load = useCallback(() => {
    raApi
      .listSessions()
      .then((res) => {
        const active = (res.sessions || []).filter((s) => s.state !== 'ended' && s.state !== 'failed')
        setSessions(active)
      })
      .catch(() => {})
  }, [])

  useEffect(() => {
    load()
    const onAuthLost = () => {
      setSessions([])
      setOpen(false)
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => window.removeEventListener(evName, onAuthLost)
  }, [load])

  useLiveEvent((ev) => {
    if (ev.type === 'remote-access.session_changed') load()
  })

  if (sessions.length === 0) return null

  const termSessions = sessions.filter((s) => s.purpose === 'terminal' || s.purpose === 'files')
  const embeddedDesktops = sessions.filter((s) => s.purpose === 'desktop' && s.open_mode === 'embedded')
  const nativeAndForwards = sessions.filter((s) => s.purpose === 'desktop' && s.open_mode === 'native')

  const jumpTo = (s: RemoteSession) => {
    setOpen(false)
    openWorkspace({ deviceId: s.device_id, purpose: s.purpose, sessionId: s.id })
  }

  const disconnectOne = async (s: RemoteSession) => {
    await raApi.closeSession(s.id, false)
    notify(`已断开会话 ${s.title}`)
    load()
  }

  const disconnectAll = () => {
    confirm({
      title: `断开全部 ${sessions.length} 个远程会话`,
      description: '将断开所有终端、内嵌桌面与受管本地转发（远端 tmux 任务默认仅脱离）。确定继续吗？',
      confirmLabel: '全部断开',
      danger: true,
      onConfirm: async () => {
        await Promise.all(sessions.map((s) => raApi.closeSession(s.id, false)))
        notify('已断开全部远程访问会话')
        setOpen(false)
        load()
      },
    })
  }

  return (
    <>
      <button
        type="button"
        onClick={() => {
          load()
          setOpen(true)
        }}
        className="pointer-events-auto flex items-center gap-2 rounded-lg border border-hairline bg-canvas px-3 py-2 text-xs shadow-lg hover:bg-surface-strong"
        title="打开远程访问会话中心"
      >
        <Layers className="h-3.5 w-3.5 text-violet-500" />
        <span className="font-medium text-ink">远程会话</span>
        <Pill tone="ok">{sessions.length}</Pill>
      </button>

      <Dialog
        open={open}
        wide
        title={`全局会话中心 (${sessions.length})`}
        description="跨模块切换或最小化期间均保持后端会话；点击任意会话可立即切回工作区或续接。"
        onClose={() => setOpen(false)}
        footer={
          <>
            <button type="button" onClick={disconnectAll} className="ui-btn text-tone-error">
              <PowerOff className="h-3.5 w-3.5" /> 全部断开
            </button>
            <button type="button" onClick={() => setOpen(false)} className="ui-btn ui-btn-primary">
              关闭
            </button>
          </>
        }
      >
        <div className="space-y-4 text-xs">
          {termSessions.length > 0 && (
            <div className="space-y-1.5">
              <div className="font-semibold text-ink">快速终端与文件 ({termSessions.length})</div>
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
                {termSessions.map((s) => (
                  <div key={s.id} className="flex items-center justify-between gap-2 px-3 py-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <Terminal className="h-3.5 w-3.5 text-tone-ok" />
                        <span className="font-medium text-ink">{s.title}</span>
                        <Pill tone={s.state === 'connected' ? 'ok' : 'warn'}>{s.state}</Pill>
                        <span className="font-mono text-[10.5px] text-muted">{formatElapsed(s.connected_at || s.created_at)}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        {s.route.exec_label} → {s.route.target_addr}:{s.route.target_port} ({s.username || '-'})
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <button type="button" onClick={() => setOpen(false)} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]" title="收起会话中心并保持连接">
                        最小化
                      </button>
                      <button type="button" onClick={() => jumpTo(s)} className="ui-btn h-6 px-2 text-[11px]">
                        切换 / 续接
                      </button>
                      <button type="button" onClick={() => void disconnectOne(s)} className="ui-icon-btn h-6 w-6 hover:!text-tone-error">
                        <X className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {embeddedDesktops.length > 0 && (
            <div className="space-y-1.5">
              <div className="font-semibold text-ink">内嵌远程桌面 ({embeddedDesktops.length})</div>
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
                {embeddedDesktops.map((s) => (
                  <div key={s.id} className="flex items-center justify-between gap-2 px-3 py-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <Monitor className="h-3.5 w-3.5 text-sky-500" />
                        <span className="font-medium text-ink">{s.title}</span>
                        <Pill tone="info">{s.protocol.toUpperCase()}</Pill>
                        <Pill tone={s.state === 'connected' ? 'ok' : 'warn'}>{s.state}</Pill>
                        <span className="font-mono text-[10.5px] text-muted">{formatElapsed(s.connected_at || s.created_at)}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        {s.route.exec_label} → {s.route.target_addr}:{s.route.target_port} ({s.username || '-'})
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <button type="button" onClick={() => setOpen(false)} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]">
                        最小化
                      </button>
                      <button type="button" onClick={() => jumpTo(s)} className="ui-btn h-6 px-2 text-[11px]">
                        切换
                      </button>
                      <button type="button" onClick={() => void disconnectOne(s)} className="ui-icon-btn h-6 w-6 hover:!text-tone-error">
                        <X className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {nativeAndForwards.length > 0 && (
            <div className="space-y-1.5">
              <div className="font-semibold text-ink">原生客户端与本地转发 ({nativeAndForwards.length})</div>
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
                {nativeAndForwards.map((s) => (
                  <div key={s.id} className="flex items-center justify-between gap-2 px-3 py-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <ExternalLink className="h-3.5 w-3.5 text-muted" />
                        <span className="font-medium text-ink">{s.title}</span>
                        <Pill tone="neutral">已交给系统，状态未知</Pill>
                        <span className="font-mono text-[10.5px] text-muted">{formatElapsed(s.created_at)}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        {s.route.exec_label} → {s.route.target_addr}:{s.route.target_port} ({s.username || '-'})
                      </div>
                      {s.local_forward_addr && (
                        <div className="font-mono text-[11px] text-tone-info">可管理本地转发：{s.local_forward_addr}</div>
                      )}
                    </div>
                    <button type="button" onClick={() => void disconnectOne(s)} className="ui-btn h-6 px-2 text-[11px] text-tone-error">
                      停止转发 / 移除
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </Dialog>
    </>
  )
}
