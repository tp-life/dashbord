import { useMarketConnector } from './useMarketConnector'
import { useEffect, useRef, useState } from 'react'
import { openLink, type UiLink, startPolling, setDesktopHidden, useShellChrome } from '@workbench/shell'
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
  const { openPalette, notify } = useShellChrome()
  const openPaletteRef = useRef(openPalette)
  openPaletteRef.current = openPalette
  const [info, setInfo] = useState<DesktopInfo | null>(null)
  const [busy, setBusy] = useState(false)
  const [takeoverError, setTakeoverError] = useState<string | null>(null)
  const desktop = isDesktop()
  const marketReady = !!useMarketConnector()

  useEffect(() => {
    if (!desktop) return
    const onCommand = () => openPaletteRef.current()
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
    const onTakeoverFailed = (e: Event) => {
      const msg = (e as CustomEvent<{ message?: string }>).detail?.message || '未知错误'
      setTakeoverError(msg)
      notify(`内置后端接管启动失败：${msg}`, true)
    }
    window.addEventListener(DESKTOP_FILE_DROP_EVENT, onFileDrop)
    window.addEventListener('dashbord-desktop:takeover-failed', onTakeoverFailed)
    return () => {
      window.removeEventListener(DESKTOP_COMMAND_EVENT, onCommand)
      window.removeEventListener(DESKTOP_OPEN_LINK_EVENT, onLink)
      window.removeEventListener(DESKTOP_VISIBILITY_EVENT, onVisibility)
      window.removeEventListener(DESKTOP_FILE_DROP_EVENT, onFileDrop)
      window.removeEventListener('dashbord-desktop:takeover-failed', onTakeoverFailed)
      setDesktopHidden(false)
    }
  }, [desktop, notify])

  /** 无参数，在监听就绪或外部页面装卸时更新桌面入口。旧版壳和重启中的后台可能拒绝调用，页面仍可正常使用。 */
  useEffect(() => {
    if (desktop) void desktopBridgeReady(marketReady).catch(() => {})
  }, [desktop, marketReady])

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

  if (!desktop) return null
  const down = !!info && info.mode === 'attached' && !info.events.connected && info.events.down_secs >= TAKEOVER_AFTER
  if (!down && !takeoverError) return null
  return (
    <div className="fixed inset-x-0 top-0 z-[60] flex items-center justify-center gap-3 border-b border-tone-warn/30 bg-tone-warn-soft px-4 py-2 text-sm text-tone-warn">
      <span>
        {takeoverError
          ? `桌面端接管启动失败：${takeoverError}`
          : `已附着的本机常驻服务（${info?.addr}）已断开 ${info?.events.down_secs} 秒，正在重连…`}
      </span>
      <button
        className="ui-btn ui-btn-primary"
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          setTakeoverError(null)
          try {
            await takeOverBackend()
            notify('正在由桌面端启动内置后端…')
          } catch (e) {
            const msg = e instanceof Error ? e.message : String(e)
            setTakeoverError(msg)
            notify(msg, true)
          } finally {
            setBusy(false)
          }
        }}
      >
        {takeoverError ? '重试接管' : '由桌面端接管启动'}
      </button>
    </div>
  )
}
