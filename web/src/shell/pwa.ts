/**
 * Desktop / browser PWA lifecycle: captures `beforeinstallprompt` early, tracks standalone
 * display-mode, and handles `launchQueue` so desktop shortcuts switch modules in-place without
 * reloading running terminals or editors. Purely ephemeral browser runtime state (never synced).
 */
import { useSyncExternalStore } from 'react'
import { isDesktop } from './desktop'

interface BeforeInstallPromptEvent extends Event {
  readonly platforms?: string[]
  prompt(): Promise<void>
  readonly userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>
}

interface LaunchParams {
  readonly targetURL?: string
}

interface LaunchQueue {
  setConsumer(consumer: (params: LaunchParams) => void): void
}

export interface PwaInstallState {
  /** Running inside an installed PWA standalone/minimal-ui window. */
  standalone: boolean
  /** The browser has offered an install prompt ready to trigger on click. */
  canInstall: boolean
  /** Installed during the current page session (`appinstalled` fired). */
  installed: boolean
  /** Native install dialog is currently open. */
  installing: boolean
  /** False on plain HTTP LAN IPs (service workers & PWA install require localhost or HTTPS). */
  secureContext: boolean
  /** Current origin shown in guidance text. */
  origin: string
  /** Browser-specific guidance when one-click install is not currently available. */
  hint: string
}

let initialized = false
let deferredPrompt: BeforeInstallPromptEvent | null = null
let installedInSession = false
let installingNow = false
const listeners = new Set<() => void>()

function isStandaloneDisplay(): boolean {
  if (typeof window === 'undefined') return false
  if ((navigator as { standalone?: boolean }).standalone === true) return true
  const queries = ['(display-mode: standalone)', '(display-mode: minimal-ui)', '(display-mode: window-controls-overlay)']
  return queries.some((q) => Boolean(window.matchMedia?.(q).matches))
}

function buildHint(secureContext: boolean): string {
  if (!secureContext) {
    return '当前为非安全 HTTP 地址，浏览器不允许安装桌面 PWA。请改用 http://localhost 或 http://127.0.0.1 访问，或通过 HTTPS（如 Tailscale / Caddy）访问。'
  }
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent : ''
  const isIOS = /iPhone|iPad|iPod/.test(ua) || (typeof navigator !== 'undefined' && navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  if (isIOS) {
    return '在 Safari 底部点击「分享」按钮，选择「添加到主屏幕」即可独立运行。'
  }
  if (/Safari\//.test(ua) && !/Chrome\/|Chromium\/|Edg\/|OPR\/|Brave\//.test(ua)) {
    return 'macOS Safari 可在顶部菜单栏点击「文件 › 添加到程序坞」创建独立桌面应用。'
  }
  if (/Firefox\//.test(ua)) {
    return 'Firefox 桌面端暂不支持原生安装 PWA；建议使用 Chrome / Chromium / Edge / Brave 访问此页面一键安装。'
  }
  return '若已安装过此应用，可直接在系统应用启动器打开；也可点击浏览器地址栏右侧的「安装」图标，或在菜单中选择「将网页安装为应用」。'
}

function makeSnapshot(): PwaInstallState {
  const secureContext = typeof window !== 'undefined' ? Boolean(window.isSecureContext) : false
  return {
    standalone: isStandaloneDisplay(),
    canInstall: Boolean(deferredPrompt),
    installed: installedInSession,
    installing: installingNow,
    secureContext,
    origin: typeof window !== 'undefined' ? window.location.origin : '',
    hint: buildHint(secureContext),
  }
}

let snapshot: PwaInstallState = makeSnapshot()

function emit() {
  snapshot = makeSnapshot()
  for (const fn of listeners) fn()
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

function getSnapshot(): PwaInstallState {
  return snapshot
}

/**
 * Registers global PWA listeners once at startup so `beforeinstallprompt` is never missed before
 * React mounts the settings modal.
 */
export function initPwa() {
  if (initialized || typeof window === 'undefined' || isDesktop()) return
  initialized = true

  window.addEventListener('beforeinstallprompt', (e) => {
    e.preventDefault()
    deferredPrompt = e as BeforeInstallPromptEvent
    emit()
  })

  window.addEventListener('appinstalled', () => {
    deferredPrompt = null
    installedInSession = true
    installingNow = false
    emit()
  })

  for (const q of ['(display-mode: standalone)', '(display-mode: minimal-ui)']) {
    const mq = window.matchMedia?.(q)
    if (!mq) continue
    if (typeof mq.addEventListener === 'function') mq.addEventListener('change', emit)
    else if (typeof mq.addListener === 'function') mq.addListener(emit)
  }

  // With manifest launch_handler "focus-existing", re-launching a desktop shortcut passes the
  // target URL here; switch hash in-place instead of reloading the page.
  const lq = (window as unknown as { launchQueue?: LaunchQueue }).launchQueue
  if (lq && typeof lq.setConsumer === 'function') {
    lq.setConsumer((params) => {
      if (!params?.targetURL) return
      try {
        const u = new URL(params.targetURL, window.location.origin)
        // 已运行的 PWA 会复用窗口，捕获快捷方式只有查询串，不能仅监听哈希变化。
        if (u.origin !== window.location.origin) return
        if (u.searchParams.get('capture') === '1') {
          window.dispatchEvent(new Event('dashbord:capture'))
          return
        }
        if (location.search.includes('capture=1') && u.hash) { location.assign(u.href); return }
        if (u.hash && u.hash !== window.location.hash) {
          window.location.hash = u.hash
        }
      } catch {
        // ignore malformed launch URLs
      }
    })
  }

  emit()
}

/** Triggers the browser's native PWA installation dialog when available. */
export async function promptPwaInstall(): Promise<'accepted' | 'dismissed' | 'unavailable'> {
  const prompt = deferredPrompt
  if (!prompt || installingNow) return 'unavailable'
  installingNow = true
  emit()
  try {
    await prompt.prompt()
    const choice = await prompt.userChoice
    if (choice.outcome === 'accepted') {
      deferredPrompt = null
      installedInSession = true
    } else {
      // Chromium invalidates the event once prompted; clear until browser fires a fresh one.
      deferredPrompt = null
    }
    return choice.outcome
  } catch {
    deferredPrompt = null
    return 'unavailable'
  } finally {
    installingNow = false
    emit()
  }
}

export function usePwaInstall(): PwaInstallState {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}
