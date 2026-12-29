import type {
  CommandPlaceholder,
  DesktopPreferences,
  PreparedConnection,
  TerminalPreferences,
} from './types'

const FALLBACK_TERMINAL_PREFS: TerminalPreferences = {
  fontFamily: '"JetBrains Mono", "SF Mono", Menlo, monospace',
  fontSize: 13,
  lineHeight: 1.25,
  theme: 'auto',
  cursorStyle: 'block',
  copyOnSelect: true,
  rightClickPaste: false,
  scrollback: 5000,
  keepaliveSeconds: 25,
  defaultTmux: false,
}

const FALLBACK_DESKTOP_PREFS: DesktopPreferences = {
  defaultProtocol: 'auto',
  quality: 'balanced',
  resolution: 'auto',
  scaleMode: 'fit',
  defaultFullscreen: false,
  soundEnabled: true,
  clipboardMode: 'manual',
  defaultOpenMode: 'embedded',
  touchMode: 'direct',
}

const VALID_TERM_THEMES = new Set<TerminalPreferences['theme']>(['auto', 'dark', 'light', 'nord', 'monokai'])
const VALID_CURSORS = new Set<TerminalPreferences['cursorStyle']>(['block', 'underline', 'bar'])
const VALID_PROTOCOLS = new Set<DesktopPreferences['defaultProtocol']>(['auto', 'rdp', 'vnc'])
const VALID_QUALITIES = new Set<DesktopPreferences['quality']>(['smooth', 'balanced', 'hd'])
const VALID_RESOLUTIONS = new Set<DesktopPreferences['resolution']>(['auto', '1280x800', '1920x1080', '2560x1440'])
const VALID_SCALES = new Set<DesktopPreferences['scaleMode']>(['fit', 'original'])
const VALID_CLIPBOARDS = new Set<DesktopPreferences['clipboardMode']>(['manual', 'auto'])
const VALID_OPEN_MODES = new Set<DesktopPreferences['defaultOpenMode']>(['embedded', 'native'])
const VALID_TOUCH_MODES = new Set<DesktopPreferences['touchMode']>(['direct', 'trackpad'])

/**
 * 将单个连接档案的 preferences 覆盖项合并到全局终端偏好之上。
 * 未指定的字段继续继承全局偏好，非法类型或超范围数值会被安全忽略。
 */
export function mergeTerminalPrefs(
  globalPrefs: TerminalPreferences,
  override?: Record<string, unknown> | null,
): TerminalPreferences {
  const base: TerminalPreferences = { ...FALLBACK_TERMINAL_PREFS, ...globalPrefs }
  if (!override || typeof override !== 'object') return base
  const out: TerminalPreferences = { ...base }
  if (typeof override.fontFamily === 'string' && override.fontFamily.trim()) out.fontFamily = override.fontFamily.trim()
  if (typeof override.fontSize === 'number' && Number.isFinite(override.fontSize) && override.fontSize >= 10 && override.fontSize <= 28) {
    out.fontSize = Math.round(override.fontSize)
  }
  if (typeof override.lineHeight === 'number' && Number.isFinite(override.lineHeight) && override.lineHeight >= 1.0 && override.lineHeight <= 2.0) {
    out.lineHeight = override.lineHeight
  }
  if (typeof override.theme === 'string' && VALID_TERM_THEMES.has(override.theme as TerminalPreferences['theme'])) {
    out.theme = override.theme as TerminalPreferences['theme']
  }
  if (typeof override.cursorStyle === 'string' && VALID_CURSORS.has(override.cursorStyle as TerminalPreferences['cursorStyle'])) {
    out.cursorStyle = override.cursorStyle as TerminalPreferences['cursorStyle']
  }
  if (typeof override.copyOnSelect === 'boolean') out.copyOnSelect = override.copyOnSelect
  if (typeof override.rightClickPaste === 'boolean') out.rightClickPaste = override.rightClickPaste
  if (typeof override.scrollback === 'number' && Number.isFinite(override.scrollback) && override.scrollback >= 500 && override.scrollback <= 50000) {
    out.scrollback = Math.round(override.scrollback)
  }
  if (
    typeof override.keepaliveSeconds === 'number' &&
    Number.isFinite(override.keepaliveSeconds) &&
    override.keepaliveSeconds >= 0 &&
    override.keepaliveSeconds <= 300
  ) {
    out.keepaliveSeconds = Math.round(override.keepaliveSeconds)
  }
  if (typeof override.defaultTmux === 'boolean') out.defaultTmux = override.defaultTmux
  return out
}

/**
 * 将单个连接档案的 preferences 覆盖项合并到全局桌面偏好之上。
 */
export function mergeDesktopPrefs(
  globalPrefs: DesktopPreferences,
  override?: Record<string, unknown> | null,
): DesktopPreferences {
  const base: DesktopPreferences = { ...FALLBACK_DESKTOP_PREFS, ...globalPrefs }
  if (!override || typeof override !== 'object') return base
  const out: DesktopPreferences = { ...base }
  if (typeof override.defaultProtocol === 'string' && VALID_PROTOCOLS.has(override.defaultProtocol as DesktopPreferences['defaultProtocol'])) {
    out.defaultProtocol = override.defaultProtocol as DesktopPreferences['defaultProtocol']
  }
  if (typeof override.quality === 'string' && VALID_QUALITIES.has(override.quality as DesktopPreferences['quality'])) {
    out.quality = override.quality as DesktopPreferences['quality']
  }
  if (typeof override.resolution === 'string' && VALID_RESOLUTIONS.has(override.resolution as DesktopPreferences['resolution'])) {
    out.resolution = override.resolution as DesktopPreferences['resolution']
  }
  if (typeof override.scaleMode === 'string' && VALID_SCALES.has(override.scaleMode as DesktopPreferences['scaleMode'])) {
    out.scaleMode = override.scaleMode as DesktopPreferences['scaleMode']
  }
  if (typeof override.defaultFullscreen === 'boolean') out.defaultFullscreen = override.defaultFullscreen
  if (typeof override.soundEnabled === 'boolean') out.soundEnabled = override.soundEnabled
  if (typeof override.clipboardMode === 'string' && VALID_CLIPBOARDS.has(override.clipboardMode as DesktopPreferences['clipboardMode'])) {
    out.clipboardMode = override.clipboardMode as DesktopPreferences['clipboardMode']
  }
  if (typeof override.defaultOpenMode === 'string' && VALID_OPEN_MODES.has(override.defaultOpenMode as DesktopPreferences['defaultOpenMode'])) {
    out.defaultOpenMode = override.defaultOpenMode as DesktopPreferences['defaultOpenMode']
  }
  if (typeof override.touchMode === 'string' && VALID_TOUCH_MODES.has(override.touchMode as DesktopPreferences['touchMode'])) {
    out.touchMode = override.touchMode as DesktopPreferences['touchMode']
  }
  return out
}

/**
 * 判断一次预连接准备结果是否允许跳过弹窗直接一键连接。
 * 当用户按住 Alt 或显式打开配置弹窗（forceDialog=true）时绝不跳过弹窗。
 */
export function shouldOneClickConnect(prep: PreparedConnection | null | undefined, forceDialog = false): boolean {
  if (forceDialog || !prep) return false
  if (!prep.can_one_click_connect) return false
  if (Array.isArray(prep.required_fields) && prep.required_fields.length > 0) return false
  return true
}

/**
 * 渲染快捷命令占位符（支持 {{key}} 语法），未填写的字段回退到默认值或保留原占位符以便用户在草稿区复核。
 */
export function renderCommandTemplate(
  template: string,
  placeholders: CommandPlaceholder[] | undefined,
  values: Record<string, string>,
): string {
  if (!placeholders || placeholders.length === 0) return template
  let out = template
  for (const ph of placeholders) {
    const val = values[ph.key] ?? ph.default_value ?? ''
    if (val !== '') {
      out = out.split(`{{${ph.key}}}`).join(val)
    }
  }
  return out
}

const SECRET_KEY_RE = /(pass|password|secret|token|key|pwd|auth|credential)/i

/**
 * 从命令模板中自动提取 {{key}} 占位符并保留用户已有配置；
 * 含敏感关键词的变量名自动建议 secret=true（运行时密码掩码输入、不落盘）。
 */
export function extractTemplatePlaceholders(
  template: string,
  existing: CommandPlaceholder[] = [],
): CommandPlaceholder[] {
  const byKey = new Map(existing.map((p) => [p.key, p]))
  const seen = new Set<string>()
  const out: CommandPlaceholder[] = []
  const re = /\{\{\s*([A-Za-z0-9_.-]{1,48})\s*\}\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(template)) !== null) {
    const key = m[1]
    if (seen.has(key)) continue
    seen.add(key)
    const prev = byKey.get(key)
    out.push(
      prev
        ? { ...prev }
        : {
            key,
            label: key,
            secret: SECRET_KEY_RE.test(key),
          },
    )
  }
  return out
}
