/** 远程访问首页插槽只保留本次可用的入口。设备档案、路由和凭据不会交给宿主或进入持久化缓存。 */
import { useCallback, useEffect, useState } from 'react'
import { FolderOpen, Monitor, Star, Terminal } from 'lucide-react'
import { openWorkspace, RA_BASE } from './api'
import { api, StatusDot, useLiveEvent } from './runtime'
import type { DeviceView, RemoteSession } from './types'

const actions = [
  { purpose: 'terminal', title: '快速终端', Icon: Terminal },
  { purpose: 'desktop', title: '远程桌面', Icon: Monitor },
  { purpose: 'files', title: '文件', Icon: FolderOpen },
] as const

type Favorite = Pick<DeviceView, 'id' | 'online' | 'display_name'> & { allowed: (typeof actions)[number][] }
type Shortcut = Pick<RemoteSession, 'id' | 'device_id' | 'title' | 'purpose'> & { expires: number }
type Entries = { favorites: Favorite[]; sessions: Shortcut[] }

/**
 * 接收 devices（DeviceView[]，当前作用域的设备）、sessions（RemoteSession[]，本客户端的会话）及 now（毫秒时间戳）。
 * 返回 Entries 展示投影。缺失的设备、未知动作和非法到期时间一律隐藏。续接仍需服务端重新校验登录代次及客户端归属。
 */
function projectEntries(devices: DeviceView[], sessions: RemoteSession[], now: number): Entries {
  const permitted = new Map<string, Favorite['allowed']>()
  const favorites: Favorite[] = []
  for (const device of devices) {
    if (!device.in_current_scope || !device.relay_authorized || !device.id) continue
    const allowed = actions.filter(({ purpose }) => device.available_actions?.includes(purpose))
    if (!allowed.length) continue
    permitted.set(device.id, allowed)
    // 收藏只展示四项，仍要继续扫描其他设备，否则未收藏设备的会话会被错误隐藏。
    if (device.favorite && favorites.length < 4) {
      favorites.push({ id: device.id, display_name: device.display_name, online: device.online, allowed })
    }
  }
  const visible: Shortcut[] = []
  for (const session of sessions) {
    if (!session.id || session.state === 'ended' || session.state === 'failed') continue
    if (!permitted.get(session.device_id)?.some(({ purpose }) => purpose === session.purpose)) continue
    const expires = session.resume_deadline ? Date.parse(session.resume_deadline) : Infinity
    if (!(expires > now)) continue
    visible.push({ id: session.id, device_id: session.device_id, title: session.title, purpose: session.purpose, expires })
    if (visible.length === 4) break
  }
  return { favorites, sessions: visible }
}

/**
 * 无参数，返回当前授权的收藏和可续接会话，空列表时返回 null。
 * 设备读取失败关闭全部动作。会话单独不可用时仍可使用已有授权的收藏。页面卸载后忽略所有迟到响应。
 */
export function RemoteNetworkHomeV1() {
  const [entries, setEntries] = useState<Entries | null>(null)
  const [generation, refresh] = useState(0)
  /** 无参数、无返回值。收到撤权或会话变更通知后先撤下旧入口，等待同一轮设备和会话查询。 */
  const invalidate = useCallback(() => {
    setEntries(null)
    refresh((value) => value + 1)
  }, [])
  useLiveEvent(useCallback((msg) => {
    if (['remote-access.changed', 'remote-access.session_changed', 'tailscale.changed', 'reset'].includes(msg.type)) invalidate()
  }, [invalidate]))

  useEffect(() => {
    const request = new AbortController()
    const { signal } = request
    // 两份结果只能在同一个查询周期内组合，避免旧网络的会话借用新网络的授权。
    const devices = api<{ devices?: DeviceView[] }>(`${RA_BASE}/devices`, { signal })
    const sessions = api<{ sessions?: RemoteSession[] }>(`${RA_BASE}/sessions`, { signal }).catch(() => ({ sessions: [] }))
    void Promise.all([devices, sessions]).then(([d, s]) => {
      if (!signal.aborted) setEntries(projectEntries(d.devices || [], s.sessions || [], Date.now()))
    }).catch(() => {
      if (!signal.aborted) setEntries(null)
    })
    return () => request.abort()
  }, [generation])

  useEffect(() => {
    if (!entries?.sessions.length) return
    const deadline = Math.min(...entries.sessions.map((s) => s.expires))
    if (!Number.isFinite(deadline)) return
    // 服务端可能没有再次推送。按最近期限重读，后台标签定时器被推迟时点击处理仍会复核时间。
    const timer = window.setTimeout(invalidate, Math.max(0, Math.min(2147483647, deadline - Date.now())))
    return () => window.clearTimeout(timer)
  }, [entries, invalidate])

  /** 接收 session（Shortcut，会话投影），无返回值。过期只刷新，实际授权错误由远程工作区显示。 */
  const resume = (session: Shortcut) => {
    if (session.expires <= Date.now()) return invalidate()
    openWorkspace({ deviceId: session.device_id, purpose: session.purpose, sessionId: session.id })
  }

  if (!entries || (!entries.sessions.length && !entries.favorites.length)) return null
  return (
    <div className="space-y-1.5 border-b border-hairline-soft bg-surface/25 px-4 py-2 text-[11.5px]">
      {entries.sessions.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11px] text-muted">可续接会话</span>
          {entries.sessions.map((session) => (
            <button key={session.id} type="button" onClick={() => resume(session)}
              className="inline-flex items-center gap-1 rounded bg-primary/10 px-1.5 py-0.5 text-primary hover:bg-primary/20">
              {session.purpose === 'desktop' ? <Monitor size={12} /> : session.purpose === 'files' ? <FolderOpen size={12} /> : <Terminal size={12} />}
              <span className="max-w-[110px] truncate">{session.title}</span>
            </button>
          ))}
        </div>
      )}
      {entries.favorites.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="inline-flex items-center gap-0.5 text-[11px] text-muted">
            <Star className="h-3 w-3 text-amber-500" /> 收藏
          </span>
          {entries.favorites.map((device) => (
            <span key={device.id} className="inline-flex items-center gap-0.5 rounded bg-surface-sunken px-1.5 py-0.5">
              <StatusDot tone={device.online ? 'ok' : 'neutral'} />
              <span className="max-w-[90px] truncate text-ink">{device.display_name}</span>
              {device.allowed.map(({ purpose, title, Icon }) => (
                <button key={purpose} type="button" title={title} aria-label={`${device.display_name} · ${title}`}
                  className="rounded p-0.5 text-muted hover:text-primary"
                  onClick={() => openWorkspace({ deviceId: device.id, purpose })}>
                  <Icon size={12} />
                </button>
              ))}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}
