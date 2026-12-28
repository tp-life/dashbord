import { Download, Loader2, Monitor, Power } from 'lucide-react'
import { useEffect, useState } from 'react'
import type { SettingsPaneProps } from '@workbench/shell'
import { api } from '../../api'
import { isDesktop } from '../../shell/desktop'
import { useCapability } from '@workbench/shell'
import { CAP } from '../../shell/features'
import { promptPwaInstall, usePwaInstall } from '../../shell/pwa'
import { AISettingsForm } from '../../modules/ai/AISettingsForm'
import { APITokensPanel } from './APITokensPanel'
import { AutomationPushPanel } from './AutomationPushPanel'
import { CloudflareSettingsPanel } from './CloudflareSettingsPanel'
import { DesktopSettingsPanel } from './DesktopSettingsPanel'
import { GitAccountsPanel } from './GitAccountsPanel'
import { LocalSudoSection } from './LocalSudoSection'
import { MCPSettingsPanel } from './MCPSettingsPanel'
import { SSHKeysPanel } from './SSHKeysPanel'

/*
 * The flagship's panes in the kernel settings center (shell/settingsConfig.tsx registers them):
 * this file is one lazy chunk, loaded when the settings center first shows one of them.
 */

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

/** Cards the flagship adds to the general tab: PWA install, autostart, local sudo. */
export function FlagshipGeneralSections({ open, onNotify }: SettingsPaneProps) {
  return (
    <>
      <PwaInstallSection onNotify={onNotify} />
      <AutostartSection open={open} onNotify={onNotify} />
      <LocalSudoSection open={open} onNotify={onNotify} />
    </>
  )
}

export function DesktopPane({ open, onNotify }: SettingsPaneProps) {
  return isDesktop() ? <DesktopSettingsPanel open={open} onNotify={onNotify} /> : null
}

export { SyncPane } from './SyncPane'

export function AIPane() {
  return <AISettingsForm />
}

export function GitPane({ open, setTab }: SettingsPaneProps) {
  return <GitAccountsPanel open={open} onJumpSSHKeys={() => setTab('ssh-keys')} />
}

export function SSHKeysPane({ open }: SettingsPaneProps) {
  return <SSHKeysPanel open={open} />
}

export function CloudflarePane({ open }: SettingsPaneProps) {
  return <CloudflareSettingsPanel open={open} />
}

export function TokensPane({ open }: SettingsPaneProps) {
  return <div className="space-y-4"><ExposureCheck /><APITokensPanel open={open} /></div>
}

export function MCPPane({ open }: SettingsPaneProps) {
  return <MCPSettingsPanel open={open} />
}

export function AutomationPushPane({ open }: SettingsPaneProps) {
  return <AutomationPushPanel open={open} />
}


/** 展示宿主实际生效的高权限能力。无参数，返回只读能力清单，不发探测请求或写入偏好。 */
function ExposureCheck() {
  return <details className="rounded-xl border border-hairline bg-surface p-3.5 text-sm">
    <summary className="cursor-pointer font-medium">安全自检 · 服务器能力暴露范围</summary>
    <p className="my-2 text-xs text-muted">按当前运行配置检查。已允许的操作仍受登录和令牌权限约束，此处不检测公网连通性。</p>
    {Object.values(CAP).map(id => <CapabilityStatus key={id} id={id} />)}
  </details>
}

/** 查询能力 id（字符串）的生效结果。返回状态行，禁用时附宿主给出的原因，无额外异常。 */
function CapabilityStatus({ id }: { id: string }) {
  const cap = useCapability(id)
  return <div className="flex justify-between gap-3 border-t border-hairline-soft py-2 text-xs">
    <code>{id}</code><span className={cap.available ? 'text-tone-warn' : 'text-muted'}>{cap.available ? '已允许' : cap.reason || '受限'}</span>
  </div>
}
