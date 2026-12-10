import { useEffect, useState } from 'react'
import { useShell } from './context'
import { openLink, type UiLink } from './live'
import { startPolling } from '../hooks/usePolling'
import { setDesktopHidden } from './visibility'
import {
  DESKTOP_COMMAND_EVENT,
  DESKTOP_FILE_DROP_EVENT,
  DESKTOP_OPEN_LINK_EVENT,
  DESKTOP_VISIBILITY_EVENT,
  desktopBridgeReady,
  replayFileDrop,
  type DesktopFileDrop,
  ensureNotifierAuth,
  getDesktopInfo,
  isDesktop,
  takeOverBackend,
  type DesktopInfo,
} from './desktop'

/** Seconds an attached backend may be unreachable before offering the takeover (plan §4.3). */
const TAKEOVER_AFTER = 30

/**
 * Glue between the desktop shell and the page (renders nothing in a browser):
 * - global shortcut / tray / `dashbord://command` → command palette;
 * - notification clicks → openLink (selects the referenced entity too);
 * - mints an events-only token for the shell's notifier when it is attached to a password-protected panel;
 * - an attached backend that went away → banner with 「由桌面端接管启动」.
 */
export function DesktopBridge() {
  const { openPalette, notify } = useShell()
  const [info, setInfo] = useState<DesktopInfo | null>(null)
  const [busy, setBusy] = useState(false)
  const desktop = isDesktop()

  useEffect(() => {
    if (!desktop) return
    const onCommand = () => openPalette()
    const onLink = (e: Event) => openLink((e as CustomEvent<UiLink>).detail)
    const onVisibility = (e: Event) => {
      const hidden = Boolean((e as CustomEvent<{ hidden?: boolean }>).detail?.hidden)
      setDesktopHidden(hidden)
    }
    window.addEventListener(DESKTOP_COMMAND_EVENT, onCommand)
    window.addEventListener(DESKTOP_OPEN_LINK_EVENT, onLink)
    window.addEventListener(DESKTOP_VISIBILITY_EVENT, onVisibility)
    const onFileDrop = (e: Event) =>
      void replayFileDrop((e as CustomEvent<DesktopFileDrop>).detail).catch((err: Error) => notify(`拖入文件失败：${err.message}`, true))
    window.addEventListener(DESKTOP_FILE_DROP_EVENT, onFileDrop)
    void desktopBridgeReady().catch(() => {})
    return () => {
      window.removeEventListener(DESKTOP_COMMAND_EVENT, onCommand)
      window.removeEventListener(DESKTOP_OPEN_LINK_EVENT, onLink)
      window.removeEventListener(DESKTOP_VISIBILITY_EVENT, onVisibility)
      window.removeEventListener(DESKTOP_FILE_DROP_EVENT, onFileDrop)
      setDesktopHidden(false)
    }
  }, [desktop, openPalette, notify])

  useEffect(() => {
    if (!desktop) return
    let stop = false
    const tick = async () => {
      try {
        const i = await getDesktopInfo()
        if (stop) return
        setInfo(i)
        await ensureNotifierAuth(i)
      } catch {
        // The shell is restarting the backend; try again on the next tick.
      }
    }
    const stopPoll = startPolling(tick, 10_000)
    return () => {
      stop = true
      stopPoll()
    }
  }, [desktop])

  if (!desktop || !info) return null
  const down = info.mode === 'attached' && !info.events.connected && info.events.down_secs >= TAKEOVER_AFTER
  if (!down) return null
  return (
    <div className="fixed inset-x-0 top-0 z-[60] flex items-center justify-center gap-3 border-b border-tone-warn/30 bg-tone-warn-soft px-4 py-2 text-sm text-tone-warn">
      <span>已附着的本机常驻服务（{info.addr}）已断开 {info.events.down_secs} 秒，正在重连…</span>
      <button
        className="ui-btn ui-btn-primary"
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          try {
            await takeOverBackend()
            notify('正在由桌面端启动内置后端…')
          } catch (e) {
            notify(e instanceof Error ? e.message : String(e), true)
          } finally {
            setBusy(false)
          }
        }}
      >
        由桌面端接管启动
      </button>
    </div>
  )
}
