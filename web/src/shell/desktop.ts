/**
 * Thin wrapper over the Dashbord desktop shell (Tauri, docs/plans/desktop-app.md §5.3).
 *
 * Every function degrades to the browser behaviour when the panel is opened in a normal browser,
 * so feature code can call them unconditionally and never imports @tauri-apps/* itself.
 *
 * The shell marks <html data-desktop="macos|linux"> before the page renders (desktop/src-tauri/src/window.rs).
 */

type Invoke = (cmd: string, args?: Record<string, unknown>) => Promise<unknown>

function internals(): { invoke: Invoke } | null {
  const t = (window as unknown as { __TAURI_INTERNALS__?: { invoke: Invoke } }).__TAURI_INTERNALS__
  return t && typeof t.invoke === 'function' ? t : null
}

export type DesktopPlatform = 'macos' | 'linux'

/** True inside the desktop shell's main window. */
export function isDesktop(): boolean {
  return !!internals() && !!document.documentElement.dataset.desktop
}

export function desktopPlatform(): DesktopPlatform | null {
  if (!isDesktop()) return null
  return document.documentElement.dataset.desktop === 'macos' ? 'macos' : 'linux'
}

async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {
  const t = internals()
  if (!t) throw new Error('不在桌面端中')
  try {
    return (await t.invoke(cmd, args)) as T
  } catch (e) {
    throw new Error(typeof e === 'string' ? e : e instanceof Error ? e.message : String(e))
  }
}

export interface DesktopInfo {
  platform: DesktopPlatform
  wayland: boolean
  version: string
  mode: 'managed' | 'attached' | null
  addr: string | null
  backend_version: string | null
  log_path: string
  data_dir: string
  shortcut: { backend: 'global-shortcut' | 'portal' | 'off' | 'unavailable' | ''; accelerator: string; error?: string }
  events: { connected: boolean; needs_auth: boolean; down_secs: number }
  update: { version: string; url: string } | null
  autostart: boolean
  headless_service: string | null
}

export interface DesktopSettings {
  close_to_tray: boolean
  notifications: { enabled: boolean; reminders: boolean; errors: boolean; plugins: boolean; skip_when_focused: boolean }
  shortcut_enabled: boolean
  shortcut: string
  check_updates: boolean
  download_dir: string
  webkit_disable_dmabuf: boolean
}

export interface KeychainStatus {
  storage: 'file' | 'keychain'
  can_migrate: boolean
  reason?: string
}

export const getDesktopInfo = () => call<DesktopInfo>('desktop_get_info')
export const getDesktopSettings = () => call<DesktopSettings>('desktop_get_settings')
export const saveDesktopSettings = (settings: DesktopSettings, autostart?: boolean) =>
  call<DesktopSettings>('desktop_save_settings', { args: { settings, autostart } })
export const keychainStatus = () => call<KeychainStatus>('desktop_keychain_status')
export const keychainMigrate = () => call<void>('desktop_keychain_migrate')
export const keychainRevert = () => call<void>('desktop_keychain_revert')
export const takeOverBackend = () => call<void>('desktop_takeover')
export const openDesktopLog = () => call<void>('desktop_open_log')
/** 输入本机页面是否已挂载行情能力 marketReady，返回通知桌面壳的异步结果。旧壳忽略新增字段，断连时调用者可重试。 */
export const desktopBridgeReady = (marketReady: boolean) => call<void>('desktop_bridge_ready', { marketReady })

/**
 * Native file / folder chooser. Returns the chosen path, or null when cancelled or outside the
 * desktop (callers keep their text input as the fallback; see PathPickButton).
 */
export async function pickPath(opts: { directory?: boolean; title?: string; defaultPath?: string } = {}): Promise<string | null> {
  if (!isDesktop()) return null
  return call<string | null>('desktop_pick_path', {
    args: { directory: !!opts.directory, title: opts.title, default_path: opts.defaultPath },
  })
}
export const pickDirectory = (title?: string, defaultPath?: string) => pickPath({ directory: true, title, defaultPath })
export const pickFile = (title?: string, defaultPath?: string) => pickPath({ directory: false, title, defaultPath })

/** Opens a link in the system browser (desktop) or a new tab (browser). */
export function openExternal(url: string) {
  if (isDesktop()) {
    void call('desktop_open_external', { url }).catch(() => window.open(url, '_blank', 'noopener'))
    return
  }
  window.open(url, '_blank', 'noopener')
}

/** Opens the proxyd console: a desktop window, or a browser tab at `fallbackUrl`. */
export function openProxydConsole(fallbackUrl: string) {
  if (isDesktop()) {
    void call('desktop_open_proxyd_console').catch(() => window.open(fallbackUrl, '_blank', 'noopener'))
    return
  }
  window.open(fallbackUrl, '_blank', 'noopener')
}

/**
 * Whether the page should raise Web Notifications itself. In the desktop the shell's own event
 * subscriber shows system notifications (also while the window is hidden), so the page does not.
 */
export function pageNotificationsEnabled(): boolean {
  return !isDesktop()
}

/** Events the shell dispatches into the page (window.rs). */
export const DESKTOP_COMMAND_EVENT = 'dashbord-desktop:command'
export const DESKTOP_OPEN_LINK_EVENT = 'dashbord-desktop:open-link'
export const DESKTOP_VISIBILITY_EVENT = 'dashbord-desktop:visibility'
/** Linux: files dropped from another app, which WebKitGTK withholds from the page (filedrop.rs). */
export const DESKTOP_FILE_DROP_EVENT = 'dashbord-desktop:file-drop'

export interface DesktopFileDrop {
  files: { name: string; size: number; modified: number }[]
  x: number
  y: number
}

const DROP_TYPES: Record<string, string> = {
  png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', webp: 'image/webp', svg: 'image/svg+xml',
  avif: 'image/avif', bmp: 'image/bmp', pdf: 'application/pdf', mp4: 'video/mp4', webm: 'video/webm', mov: 'video/quicktime',
  mp3: 'audio/mpeg', m4a: 'audio/mp4', wav: 'audio/wav', ogg: 'audio/ogg', txt: 'text/plain', md: 'text/markdown',
  json: 'application/json', yaml: 'application/yaml', yml: 'application/yaml', zip: 'application/zip', opml: 'text/x-opml',
}

/**
 * Re-dispatches a native file drop as an ordinary DOM drop carrying real Files at the drop point,
 * so the page's existing onDrop handlers work unchanged.
 */
export async function replayFileDrop(d: DesktopFileDrop) {
  const files = await Promise.all(
    d.files.map(async (f, i) => {
      const buf = await call<ArrayBuffer>('desktop_read_drop', { index: i })
      const ext = f.name.split('.').pop()?.toLowerCase() ?? ''
      return new File([buf], f.name, { type: DROP_TYPES[ext] ?? '', lastModified: f.modified || Date.now() })
    }),
  )
  const dt = new DataTransfer()
  files.forEach((f) => dt.items.add(f))
  const target = document.elementFromPoint(d.x, d.y) ?? document.body
  for (const type of ['dragenter', 'dragover', 'drop']) {
    target.dispatchEvent(new DragEvent(type, { dataTransfer: dt, bubbles: true, cancelable: true, clientX: d.x, clientY: d.y }))
  }
}

/**
 * Hands an events-only token to the shell's notifier when the backend asks for one (attached to a
 * password-protected panel). The page is signed in, so it can mint one (POST /api/auth/events-token).
 */
export async function ensureNotifierAuth(info: DesktopInfo) {
  if (!info.events.needs_auth) return
  const res = await fetch('/api/auth/events-token', { method: 'POST', credentials: 'same-origin' })
  if (!res.ok) return
  const body = (await res.json()) as { token?: string }
  if (body.token) await call('desktop_set_auth_token', { token: body.token })
}

/** Ready-made WM bindings for the single-instance CLI (Wayland without the GlobalShortcuts portal). */
export const WM_BINDINGS: { wm: string; snippet: string }[] = [
  { wm: 'Hyprland', snippet: 'bind = SUPER SHIFT, SPACE, exec, dashbord-desktop --toggle' },
  { wm: 'Sway', snippet: 'bindsym $mod+Shift+space exec dashbord-desktop --toggle' },
  { wm: 'KDE Plasma', snippet: '系统设置 › 键盘 › 快捷键 › 添加新的 › 命令：dashbord-desktop --toggle' },
  { wm: 'GNOME', snippet: '设置 › 键盘 › 自定义快捷键 › 命令：dashbord-desktop --toggle' },
]
