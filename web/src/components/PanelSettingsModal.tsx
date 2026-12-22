import { Suspense, useEffect, useMemo, useState, useRef } from 'react'
import {
  Blocks,
  Clock,
  Cloud,
  Database,
  Download,
  GitBranch,
  Globe,
  KeyRound,
  Loader2,
  Lock,
  LogOut,
  Palette,
  Power,
  Settings,
  ShieldCheck,
  Sparkles,
  X,
  Monitor,
  Webhook,
  Maximize2,
  Minimize2,
} from 'lucide-react'
import { api } from '../api'
import { useFormGuard } from '../hooks/useFormGuard'
import { emitSettingsChanged, extensionSettingsTab, moduleSettingsTab, useShell, type PanelSettingsTab } from '../shell/context'
import { usePresence } from '../shell/motion'
import type { ThemePreference } from '../shell/theme'
import { Pill, Segmented } from '../ui/kit'
import { Switch } from '../ui/forms'
import type { AuthStatus } from '../types'
import { SyncSettingsPanel } from './SyncSettingsPanel'
import { DesktopSettingsPanel } from './settings/DesktopSettingsPanel'
import { isDesktop } from '../shell/desktop'
import { promptPwaInstall, usePwaInstall } from '../shell/pwa'
import { CAP, useCapability, useFeatures, useHostInfo, type FeatureState } from '../shell/features'
import { useLive } from '../shell/live'
import { BUILTIN_BY_ID, BUILTIN_MODULES, SIDEBAR_GROUPS } from '../shell/builtinModules'
import { AISettingsForm } from '../modules/ai/AISettingsForm'
import { LocalSudoSection } from './settings/LocalSudoSection'
import { GitAccountsPanel } from './settings/GitAccountsPanel'
import { SSHKeysPanel } from './settings/SSHKeysPanel'
import { CloudflareSettingsPanel } from './settings/CloudflareSettingsPanel'
import { APITokensPanel } from './settings/APITokensPanel'
import { ModuleDataExplorer } from './settings/ModuleDataExplorer'
import { ExtensionSettingsPane } from './settings/ExtensionSettingsPane'
import { MODULE_SETTINGS_BY_ID } from './settings/modulePanes'
import { pluginIcon } from '@workbench/shell'
import { isConnector, usePlugins } from '@workbench/shell'
import { useFocusTrap } from '../ui/modal'

interface Props {
  open: boolean
  initialTab?: PanelSettingsTab
  focusAction?: string
  onFocusHandled?: () => void
  authStatus: AuthStatus | null
  onClose: () => void
  onUpdated: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

interface AutostartStatus {
  supported: boolean
  enabled: boolean
  mode?: 'systemd-user' | 'systemd-system' | 'launchd'
  path?: string
  exec?: string
  linger: boolean
  message?: string
}

const MODE_LABEL: Record<string, string> = {
  'systemd-user': 'systemd 用户服务',
  'systemd-system': 'systemd 系统服务',
  launchd: 'macOS LaunchAgent',
}

interface NavDef {
  id: PanelSettingsTab
  label: string
  icon: any
  title: string
  description: string
  syncBadge: { label: string; tone: 'neutral' | 'info' }
}

const NAV_GROUPS: { group: string; items: NavDef[] }[] = [
  {
    group: '面板',
    items: [
      {
        id: 'general',
        label: '常规与本机',
        icon: Settings,
        title: '常规与本机设置',
        description: '外观主题、访问口令、开机自动启动与本机 sudo 提权凭据。',
        syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
      },
      {
        id: 'features',
        label: '功能模块',
        icon: Blocks,
        title: '功能模块开关',
        description: '按本机需要启用或停用内置模块，停用后所有数据完整保留。',
        syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
      },
      {
        id: 'desktop',
        label: '桌面端',
        icon: Monitor,
        title: '桌面端',
        description: '托盘与窗口、系统通知、全局快捷键、下载目录与主密钥存储方式（仅桌面应用中显示）。',
        syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
      },
      {
        id: 'sync',
        label: '同步与备份',
        icon: Cloud,
        title: '同步与备份',
        description: '配置云端对象存储、选择同步模块、处理冲突与时间点恢复。',
        syncBadge: { label: '配置仅本机', tone: 'neutral' },
      },
    ],
  },
  {
    group: '跨模块能力与凭据',
    items: [
      {
        id: 'ai',
        label: 'AI 模型',
        icon: Sparkles,
        title: 'AI 模型配置',
        description: '全局共享的语言模型配置，供阅读、笔记、行情、热点、学习、源码、开发、每周回顾与插件共用。',
        syncBadge: { label: '随「全局偏好与集成」同步 · API Key 受凭据开关控制', tone: 'info' },
      },
      {
        id: 'git',
        label: 'GitHub 与 Git 账号',
        icon: GitBranch,
        title: 'GitHub 与 Git 平台账号',
        description: '管理默认 GitHub 凭据（项目 CI / 开发动态 / 插件安装共用）及自建 GitLab / Gitea / 多 GitHub 账号。',
        syncBadge: { label: '随「全局偏好与集成」同步 · Token 受凭据开关控制', tone: 'info' },
      },
      {
        id: 'ssh-keys',
        label: 'SSH 密钥库',
        icon: KeyRound,
        title: '托管 SSH 密钥库',
        description: '一次录入、全局复用，供远程部署主机登录与项目 Git SSH 克隆共用。',
        syncBadge: { label: '随「全局偏好与集成」同步 · 私钥受凭据开关控制', tone: 'info' },
      },
      {
        id: 'cloudflare',
        label: 'Cloudflare DNS',
        icon: Globe,
        title: 'Cloudflare DNS 配置',
        description: '配置 API Token 与默认根域名，供部署 Caddy / Headscale、DNS 记录管理与 FRP 泛解析共用。',
        syncBadge: { label: '随「全局偏好与集成」同步 · Token 受凭据开关控制', tone: 'info' },
      },
      {
        id: 'tokens',
        label: '接入令牌',
        icon: Webhook,
        title: '接入令牌',
        description: '外部程序写入本面板：推送源（AI 每日要闻等）、浏览器扩展，以及本机签发的全部令牌。',
        syncBadge: { label: '令牌仅本机 · 推送源随「阅读」同步', tone: 'neutral' },
      },
      {
        id: 'data-collections',
        label: '结构化数据底座',
        icon: Database,
        title: '结构化模块数据底座（Tier 2）',
        description: '浏览与自检轻量模块及授权插件的多端字段级 HLC 同步集合、配额使用率与加密 Blob 状态。',
        syncBadge: { label: '随「结构化模块数据底座」同步 · 支持 localOnly 本机集合', tone: 'info' },
      },
    ],
  },
]

/** The 「模块设置」 group: modules enabled on this device that have a settings pane, in sidebar order. */
function useModuleNav(): NavDef[] {
  const { enabled } = useFeatures()
  return useMemo(
    () =>
      BUILTIN_MODULES.filter((m) => MODULE_SETTINGS_BY_ID[m.id] && enabled(m.id)).map((m) => {
        const d = MODULE_SETTINGS_BY_ID[m.id]
        return { id: moduleSettingsTab(m.id), label: m.label, icon: m.icon, title: `${m.label}设置`, description: d.description, syncBadge: d.syncBadge }
      }),
    [enabled],
  )
}

/** The 「扩展与连接器设置」 group: enabled plugins & trusted dynamic connectors declaring settings_schema or registerSettings. */
function useExtensionNav() {
  const { plugins, runtime } = usePlugins()
  return useMemo(() => {
    const items: NavDef[] = []
    for (const p of plugins) {
      if (!p.enabled) continue
      const conn = isConnector(p)
      if (conn && p.connector?.local_state !== 'enabled') continue
      const hasSchema = (p.manifest?.settings_schema?.length || 0) > 0
      const hasCustom = !!runtime[p.id]?.settings
      if (!hasSchema && !hasCustom) continue
      items.push({
        id: extensionSettingsTab(p.id),
        label: p.name,
        icon: pluginIcon(p),
        title: `${p.name}设置`,
        description: p.description || (conn ? '通过宿主同源代理管理外部连接器配置。' : '管理已安装前端插件的声明式与自定义配置。'),
        syncBadge: conn
          ? { label: '代理读写上游程序 · 密钥掩码保护', tone: 'neutral' }
          : { label: '随「前端插件」同步 · 机密项受凭据开关控制', tone: 'info' },
      })
    }
    return { items, plugins }
  }, [plugins, runtime])
}

const MAXIMIZED_KEY = 'dashbord:panel-settings-maximized'

const NAV_BY_ID: Record<PanelSettingsTab, NavDef> = Object.fromEntries(
  NAV_GROUPS.flatMap((g) => g.items.map((it) => [it.id, it])),
) as Record<PanelSettingsTab, NavDef>

/**
 * Warns when the browser's time zone differs from the server's: reminders, "today" and the weekly
 * review follow the server process zone (TZ). Nothing is stored; the fix is TZ in the service unit.
 */
function TimezoneNotice() {
  const host = useHostInfo()
  if (!host) return null
  const browserOffset = -new Date().getTimezoneOffset()
  if (browserOffset === host.tz_offset_minute) return null
  const browserTz = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  const fmt = (m: number) => `UTC${m >= 0 ? '+' : '-'}${String(Math.floor(Math.abs(m) / 60)).padStart(2, '0')}:${String(Math.abs(m) % 60).padStart(2, '0')}`
  return (
    <div className="space-y-1 rounded-xl border border-tone-warn-line bg-tone-warn-soft p-3.5 text-[12px] text-tone-warn">
      <div className="flex items-center gap-1.5 font-medium">
        <Clock className="h-3.5 w-3.5" />
        服务器时区与当前浏览器不一致
      </div>
      <div className="text-body">
        {host.hostname || '服务器'} 使用 {host.tz}（{fmt(host.tz_offset_minute)}），浏览器为 {browserTz}（{fmt(browserOffset)}）。日程提醒、「今天」与周报按服务器时区计算。
        请在服务器的服务配置中设置 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">TZ={browserTz || 'Asia/Shanghai'}</code> 后重启 Dashbord。
      </div>
    </div>
  )
}

/** One-click browser PWA install card (hidden inside the native Tauri desktop shell). */
function PwaInstallSection({ onNotify }: { onNotify: (msg: string, isError?: boolean) => void }) {
  const pwa = usePwaInstall()
  if (isDesktop()) return null

  const install = async () => {
    const outcome = await promptPwaInstall()
    if (outcome === 'accepted') {
      onNotify('已安装为桌面应用（PWA），可从系统应用启动器或程序坞打开')
    }
  }

  return (
    <div className="space-y-2 rounded-xl border border-hairline-soft bg-surface p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <Monitor className="h-3.5 w-3.5 text-primary" />
          桌面应用（PWA）
        </div>
        {pwa.standalone ? (
          <span className="rounded-full bg-tone-ok-soft px-2 py-0.5 text-[11px] font-medium text-tone-ok">
            当前以独立应用运行
          </span>
        ) : pwa.canInstall ? (
          <button type="button" disabled={pwa.installing} onClick={install} className="ui-btn ui-btn-primary">
            {pwa.installing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
            安装为桌面应用
          </button>
        ) : pwa.installed ? (
          <span className="rounded-full bg-tone-ok-soft px-2 py-0.5 text-[11px] font-medium text-tone-ok">
            已安装到桌面
          </span>
        ) : (
          <span className="rounded-full bg-surface-strong px-2 py-0.5 text-[11px] font-medium text-muted">
            {pwa.secureContext ? '浏览器安装' : '需 localhost / HTTPS'}
          </span>
        )}
      </div>
      <div className="space-y-1 text-[12px] text-muted">
        <div>
          复用当前浏览器内核以独立窗口运行（无地址栏、支持单实例聚焦与图标右键快捷入口），无需额外启动桌面客户端进程。
        </div>
        {!pwa.standalone && !pwa.canInstall && !pwa.installed && (
          <div className={pwa.secureContext ? 'text-muted' : 'text-tone-warn'}>{pwa.hint}</div>
        )}
      </div>
    </div>
  )
}

/** Registers dashbord to start with the machine; applies immediately. */
function AutostartSection({ open, onNotify }: { open: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const [st, setSt] = useState<AutostartStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const cap = useCapability(CAP.autostart)

  useEffect(() => {
    if (!open) return
    api<AutostartStatus>('/api/settings/autostart')
      .then(setSt)
      .catch((e) => setSt({ supported: false, enabled: false, linger: false, message: e.message }))
  }, [open])

  const toggle = async () => {
    if (!st) return
    setBusy(true)
    try {
      const r = await api<{ message: string; status: AutostartStatus }>('/api/settings/autostart', {
        method: 'PUT',
        body: JSON.stringify({ enabled: !st.enabled }),
      })
      setSt(r.status)
      onNotify(r.message)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-2 rounded-xl border border-hairline-soft bg-surface p-3.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <Power className="h-3.5 w-3.5 text-tone-info" />
          开机自动启动
        </div>
        {st?.supported && cap.available && (
          <button type="button" disabled={busy} onClick={toggle} className={st.enabled ? 'ui-btn' : 'ui-btn ui-btn-primary'}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {st.enabled ? '关闭开机启动' : '开启开机启动'}
          </button>
        )}
      </div>
      {!st ? (
        <div className="flex items-center gap-1.5 text-muted">
          <Loader2 className="h-3 w-3 animate-spin" /> 检测中…
        </div>
      ) : !st.supported ? (
        <div className="text-[12px] text-muted">{st.message || '当前系统不支持'}</div>
      ) : (
        <div className="space-y-1 text-[12px] text-muted">
          <div>
            <span className={st.enabled ? 'font-medium text-tone-ok' : ''}>{st.enabled ? '已开启' : '未开启'}</span>
            {' · '}
            {MODE_LABEL[st.mode || ''] || st.mode}
            {st.mode === 'systemd-user' && st.enabled && (st.linger ? ' · 已开启 linger（开机无需登录）' : ' · 未开启 linger（登录后才启动）')}
          </div>
          <div className="break-all font-mono text-[11px]">{st.exec}</div>
          <div className="break-all font-mono text-[11px]">{st.path}</div>
          {!cap.available && <div>服务器模式下不能从面板修改：{cap.reason || '请在服务器上直接管理 systemd 单元'}</div>}
          <div>
            沿用当前的 DASHBORD_* 环境变量（数据目录、监听地址等）、TZ 与 PATH；只登记到下次开机，不会再启动一份。
            {st.mode === 'launchd' && ' macOS 在登录用户后启动，无人值守的 Mac 请开启自动登录。'}
            更换程序位置后请重新开启一次。
          </div>
        </div>
      )}
    </div>
  )
}

function FeatureModulesTab({ onNotify }: { onNotify: (msg: string, isError?: boolean) => void }) {
  const { features, setFeature } = useFeatures()
  const { refreshModules, confirm } = useShell()
  const { reloadSummary } = useLive()
  const [busyId, setBusyId] = useState<string | null>(null)

  const requestDisable = (f: FeatureState) =>
    confirm({
      title: `停用「${f.title}」？`,
      description: '停用只隐藏本机入口并停止后台任务，所有数据均完整保留，多端同步不受影响，随时可重新启用。',
      impactItems: f.affects && f.affects.length > 0 ? f.affects : undefined,
      impactTitle: '停用后受影响的功能',
      confirmLabel: '确认停用',
      danger: true,
      onConfirm: () => applyToggle(f, false),
    })

  const controllable = features.filter((f) => !f.locked)
  const groups = SIDEBAR_GROUPS.filter((g) => g !== '扩展')
    .map((g) => ({ name: g, items: controllable.filter((f) => f.group === g) }))
    .filter((g) => g.items.length > 0)

  const applyToggle = async (f: FeatureState, next: boolean) => {
    setBusyId(f.id)
    try {
      const updated = await setFeature(f.id, next)
      refreshModules()
      reloadSummary().catch(() => {})
      if (next) {
        onNotify(updated?.has_widgets ? `已启用「${f.title}」，已添加到工作台` : `已启用「${f.title}」`)
      } else {
        onNotify(`已停用「${f.title}」（数据完整保留，可随时重新启用）`)
      }
    } catch (e: any) {
      onNotify(`切换失败：${e.message}`, true)
    } finally {
      setBusyId(null)
    }
  }

  return (
    <div className="space-y-4 text-[13px]">
      {groups.map((grp) => (
        <div key={grp.name} className="overflow-hidden rounded-xl border border-hairline bg-canvas">
          <div className="border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] font-medium text-muted">{grp.name}</div>
          <div className="divide-y divide-hairline-soft">
            {grp.items.map((f) => {
              const Icon = BUILTIN_BY_ID[f.id]?.icon
              const busy = busyId === f.id
              return (
                <div key={f.id} className="flex items-center justify-between gap-3 px-4 py-3">
                  <div className="flex min-w-0 items-center gap-3">
                    <div
                      className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border ${
                        f.enabled ? 'border-primary/30 bg-primary-soft text-primary' : 'border-hairline bg-canvas text-muted'
                      }`}
                    >
                      {Icon && <Icon className="h-4 w-4" />}
                    </div>
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="font-medium text-ink">{f.title}</span>
                        {f.is_new && <Pill tone="info">新</Pill>}
                      </div>
                      <div className="mt-0.5 truncate text-[12px] text-muted">{f.desc}</div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />}
                    <Switch
                      checked={f.enabled}
                      disabled={busy}
                      label={`切换${f.title}`}
                      onChange={(next) => {
                        if (!next) {
                          requestDisable(f)
                        } else {
                          applyToggle(f, true)
                        }
                      }}
                    />
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      ))}

      <div className="text-center text-[12px] text-muted">外部连接器与前端插件请在左侧「扩展中心（+）」中管理</div>
    </div>
  )
}

export function PanelSettingsModal({
  open,
  initialTab = 'general',
  focusAction,
  onFocusHandled,
  authStatus,
  onClose,
  onUpdated,
  onNotify,
}: Props) {
  const { theme, setTheme } = useShell()
  const [tab, setTab] = useState<PanelSettingsTab>(initialTab)
  const [newPassword, setNewPassword] = useState('')
  const [savingPwd, setSavingPwd] = useState(false)
  const presence = usePresence(open, 140)
  // Remembered per browser: the settings window can be maximized for long panes.
  const [maximized, setMaximized] = useState(() => localStorage.getItem(MAXIMIZED_KEY) === '1')
  const toggleMaximized = () =>
    setMaximized((v) => {
      localStorage.setItem(MAXIMIZED_KEY, v ? '0' : '1')
      return !v
    })
  const moduleNav = useModuleNav()
  const extNav = useExtensionNav()

  useEffect(() => {
    if (!open) return
    setTab(initialTab)
    setNewPassword('')
  }, [open, initialTab])

  const form = useFormGuard(open, onClose, open && !savingPwd)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, open)

  if (!presence.mounted) return null

  const savePassword = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newPassword.trim()) return
    setSavingPwd(true)
    try {
      await api('/api/settings/panel', {
        method: 'PUT',
        body: JSON.stringify({ new_password: newPassword.trim() }),
      })
      onNotify('面板访问口令已更新')
      setNewPassword('')
      emitSettingsChanged('panel')
      onUpdated()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSavingPwd(false)
    }
  }

  const clearPassword = async () => {
    setSavingPwd(true)
    try {
      await api('/api/settings/panel', {
        method: 'PUT',
        body: JSON.stringify({ clear_password: true }),
      })
      onNotify('已关闭面板口令保护')
      emitSettingsChanged('panel')
      onUpdated()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSavingPwd(false)
    }
  }

  const logout = async () => {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
    onUpdated()
    onClose()
  }

  const moduleTabId = tab.startsWith('module:') ? tab.slice(7) : ''
  const extTabId = tab.startsWith('ext:') ? tab.slice(4) : ''
  const moduleNavItem = moduleNav.find((it) => it.id === tab)
  const extNavItem = extNav.items.find((it) => it.id === tab)
  const extPlugin = extTabId ? extNav.plugins.find((p) => p.id === extTabId) : undefined
  const currentNav = (moduleTabId ? moduleNavItem : extTabId ? extNavItem : NAV_BY_ID[tab]) || NAV_BY_ID.general
  const ModulePane = moduleNavItem ? MODULE_SETTINGS_BY_ID[moduleTabId]?.Pane : undefined
  const navGroups = [
    ...NAV_GROUPS,
    ...(moduleNav.length ? [{ group: '模块设置', items: moduleNav }] : []),
    ...(extNav.items.length ? [{ group: '扩展与连接器设置', items: extNav.items }] : []),
  ]

  return (
    <div
      ref={layerRef}
      data-state={presence.state}
      className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-2 sm:p-4"
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="面板设置"
        className={`flex w-full flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl transition-[max-width,height] duration-200 ${
          maximized ? 'h-full max-w-none' : 'h-[min(920px,94dvh)] max-w-[1240px] sm:h-[min(920px,92dvh)]'
        }`}
      >
        {/* Top bar */}
        <div className="flex items-center justify-between gap-3 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="flex items-center gap-2 font-semibold text-ink">
            <ShieldCheck className="h-4 w-4 text-tone-ok" />
            <span>面板设置</span>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={toggleMaximized}
              aria-label={maximized ? '还原窗口' : '最大化窗口'}
              title={maximized ? '还原窗口' : '最大化窗口'}
              className="ui-icon-btn hidden h-7 w-7 sm:inline-flex"
            >
              {maximized ? <Minimize2 className="h-4 w-4" /> : <Maximize2 className="h-4 w-4" />}
            </button>
            <button type="button" onClick={onClose} aria-label="关闭" className="ui-icon-btn h-7 w-7">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* Body: grouped left sidebar + right content pane */}
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <aside className="shrink-0 border-b border-hairline-soft bg-surface/60 p-2.5 md:w-60 md:overflow-y-auto md:border-b-0 md:border-r md:p-3">
            <div className="flex gap-1 overflow-x-auto md:flex-col md:gap-4">
              {navGroups.map((grp) => (
                <div key={grp.group} className="flex shrink-0 items-center gap-1 md:flex-col md:items-stretch md:gap-0.5">
                  <div className="hidden px-2.5 pb-1 pt-0.5 text-[11px] font-medium tracking-wide text-muted-soft md:block">{grp.group}</div>
                  {grp.items.filter((it) => it.id !== 'desktop' || isDesktop()).map((it) => {
                    const Icon = it.icon
                    const active = tab === it.id
                    return (
                      <button
                        key={it.id}
                        type="button"
                        onClick={() => setTab(it.id)}
                        className={`flex shrink-0 items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] transition-colors ${
                          active
                            ? 'bg-primary-soft font-medium text-primary'
                            : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                        }`}
                      >
                        <Icon className="h-4 w-4 shrink-0" />
                        <span className="truncate">{it.label}</span>
                      </button>
                    )
                  })}
                </div>
              ))}
            </div>
          </aside>

          <div className="min-h-0 flex-1 overflow-y-auto p-4 sm:p-5">
            {/* Capped width so forms stay readable when the window is maximized. */}
            <div className="mx-auto w-full max-w-[1080px]">
            {/* Unified pane header with sync scope badge */}
            <div className="mb-4 flex flex-wrap items-start justify-between gap-2 border-b border-hairline-soft pb-3.5">
              <div>
                <h2 className="text-[15px] font-semibold text-ink">{currentNav.title}</h2>
                <p className="mt-0.5 text-[12px] text-muted">{currentNav.description}</p>
              </div>
              <Pill tone={currentNav.syncBadge.tone}>{currentNav.syncBadge.label}</Pill>
            </div>

            {tab === 'general' && (
              <div className="space-y-4 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
                  <div>
                    <div className="flex items-center gap-1.5 font-medium text-ink">
                      <Palette className="h-3.5 w-3.5 text-primary" />
                      外观主题
                    </div>
                    <div className="mt-0.5 text-[12px] text-muted">支持跟随系统自动切换或手动指定</div>
                  </div>
                  <Segmented<ThemePreference>
                    value={theme}
                    onChange={setTheme}
                    options={[
                      { value: 'system', label: '跟随系统' },
                      { value: 'light', label: '浅色' },
                      { value: 'dark', label: '深色' },
                    ]}
                  />
                </div>

                <form onSubmit={savePassword} className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 font-medium text-ink">
                      <Lock className="h-3.5 w-3.5 text-tone-info" />
                      面板访问口令保护
                    </div>
                    <span
                      className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                        authStatus?.auth_required ? 'bg-tone-ok-soft text-tone-ok' : 'bg-surface-strong text-muted'
                      }`}
                    >
                      {authStatus?.setup_required
                        ? '待设置口令（当前为初始化令牌登录）'
                        : authStatus?.env_token_enabled
                        ? '已由 DASHBORD_TOKEN 启用'
                        : authStatus?.password_enabled
                        ? '已启用口令锁'
                        : '未设口令（仅限本机同源访问）'}
                    </span>
                  </div>
                  <div>
                    <label className="ui-label">
                      {authStatus?.password_enabled
                        ? '修改访问口令（留空保持原口令不变）'
                        : authStatus?.password_mandatory
                        ? '设置面板访问口令（服务器模式必填，bcrypt 哈希存储）'
                        : '设置面板访问口令（可选，bcrypt 哈希存储）'}
                    </label>
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        type="password"
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        placeholder="设置后打开面板需输入口令解锁"
                        className="ui-input max-w-xs flex-1"
                      />
                      <button type="submit" disabled={savingPwd || !newPassword.trim()} className="ui-btn ui-btn-primary">
                        {savingPwd && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                        保存口令
                      </button>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
                    <span>已默认开启严格同源校验（拦截一切第三方网页跨站请求与 WebSocket 劫持）</span>
                    <div className="flex items-center gap-3">
                      {authStatus?.password_enabled && !authStatus?.password_mandatory && (
                        <button type="button" disabled={savingPwd} onClick={clearPassword} className="text-tone-error hover:underline">
                          清除口令
                        </button>
                      )}
                      {authStatus?.auth_required && (
                        <button type="button" onClick={logout} className="inline-flex items-center gap-1 text-tone-warn hover:underline">
                          <LogOut className="h-3 w-3" /> 立即锁定面板
                        </button>
                      )}
                    </div>
                  </div>
                </form>

                <TimezoneNotice />
                <PwaInstallSection onNotify={onNotify} />
                <AutostartSection open={open && tab === 'general'} onNotify={onNotify} />

                <LocalSudoSection open={open && tab === 'general'} onNotify={onNotify} />
              </div>
            )}

            {tab === 'features' && <FeatureModulesTab onNotify={onNotify} />}

            {tab === 'desktop' && isDesktop() && <DesktopSettingsPanel open={open && tab === 'desktop'} onNotify={onNotify} />}

            {tab === 'sync' && (
              <SyncSettingsPanel
                open={open && tab === 'sync'}
                focusAction={focusAction}
                onFocusHandled={onFocusHandled}
                onNotify={onNotify}
                onCloseModal={onClose}
              />
            )}

            {tab === 'ai' && <AISettingsForm />}

            {tab === 'git' && <GitAccountsPanel open={open && tab === 'git'} onJumpSSHKeys={() => setTab('ssh-keys')} />}

            {tab === 'ssh-keys' && <SSHKeysPanel open={open && tab === 'ssh-keys'} />}

            {tab === 'cloudflare' && <CloudflareSettingsPanel open={open && tab === 'cloudflare'} />}

            {tab === 'tokens' && <APITokensPanel open={open && tab === 'tokens'} />}

            {tab === 'data-collections' && <ModuleDataExplorer open={open && tab === 'data-collections'} onNotify={onNotify} />}

            {ModulePane && (
              <Suspense fallback={<div className="ui-skeleton h-48 rounded-xl" />}>
                <ModulePane key={tab} />
              </Suspense>
            )}
            {moduleTabId && !ModulePane && <div className="text-[13px] text-muted">该模块未启用，或没有可设置的项目。</div>}

            {extTabId && extPlugin && <ExtensionSettingsPane key={tab} plugin={extPlugin} onNotify={onNotify} />}
            {extTabId && !extPlugin && <div className="text-[13px] text-muted">该插件或外部连接器未在本机启用，或没有可配置的选项。</div>}
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
