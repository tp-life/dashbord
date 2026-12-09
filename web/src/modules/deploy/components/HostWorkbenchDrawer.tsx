import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Activity, Box, Folder, Loader2, Radio, Server, Terminal, Wrench, X } from 'lucide-react'
import { api } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { useEscape } from '../../../hooks/useEscape'
import { usePresence } from '../../../shell/motion'
import type { Host, HostActionsSettings, HostExtensionKey, InitScript, SSHKey } from '../../../types'
import { Pill, Tag } from '../../../ui/kit'
import { useFocusTrap } from '../../../ui/modal'
import { SFTPTab } from './HostSFTPTab'
import { OpsTab } from './HostOpsTab'
import { ShortcutsTab } from './HostShortcutsTab'
import { ExtensionsTab } from './HostExtensionsTab'

export type WorkbenchTab = 'ops' | 'sftp' | 'extensions' | 'shortcuts'

interface Props {
  host: Host | null
  allHosts: Host[]
  initialTab: WorkbenchTab
  focusComponent?: HostExtensionKey | null
  actionsSettings: HostActionsSettings
  scripts: InitScript[]
  managedKeys: SSHKey[]
  onClose: () => void
  onRefreshHosts: () => void
  onScriptsChanged: () => void
  onTasksChange: () => void
  onOpenTerminal: (h: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
  onOpenInit: (h: Host) => void
  onOpenDashbordServer?: (h: Host) => void
  onOpenExtension: (h: Host, ext: HostExtensionKey) => void
  onOpenActionsManager: () => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}

const TAB_ITEMS: { id: WorkbenchTab; label: string; icon: any }[] = [
  { id: 'ops', label: '运维速览', icon: Activity },
  { id: 'sftp', label: '文件（SFTP）', icon: Folder },
  { id: 'extensions', label: '工具与扩展', icon: Box },
  { id: 'shortcuts', label: '快捷与维护', icon: Wrench },
]

export function HostWorkbenchDrawer({
  host,
  allHosts,
  initialTab,
  focusComponent,
  actionsSettings,
  scripts,
  managedKeys,
  onClose,
  onRefreshHosts,
  onScriptsChanged,
  onTasksChange,
  onOpenTerminal,
  onOpenInit,
  onOpenDashbordServer,
  onOpenExtension,
  onOpenActionsManager,
  onRequestConfirm,
  onNotify,
}: Props) {
  const [tab, setTab] = useState<WorkbenchTab>(initialTab)
  const [probing, setProbing] = useState(false)
  const lastHostRef = useRef<Host | null>(null)
  if (host) lastHostRef.current = host
  const shownHost = host || lastHostRef.current
  const { mounted, state } = usePresence(Boolean(host), 180)

  // Reset active tab when opening or switching host/initialTab
  useEffect(() => {
    if (host) setTab(initialTab)
  }, [host?.id, initialTab])

  // Escape closes drawer (useEscape maintains a LIFO stack so top modals close first)
  useEscape(Boolean(host), onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, Boolean(host), 'container')

  const handleProbe = async () => {
    if (!shownHost) return
    setProbing(true)
    try {
      const res = await api<{ ssh_ok: boolean; sudo_ok: boolean; sudo_notice?: string; error?: string }>(
        `/api/hosts/${shownHost.id}/probe`,
        { method: 'POST' },
      )
      if (!res.ssh_ok) onNotify(`${shownHost.name} SSH 连接失败: ${res.error}`, true)
      else if (!res.sudo_ok) onNotify(`${shownHost.name}: ${res.sudo_notice}`, true)
      else onNotify(`${shownHost.name} 状态与组件探测已刷新`)
      onRefreshHosts()
    } catch (e: any) {
      onNotify(e.message || '探测失败', true)
    } finally {
      setProbing(false)
    }
  }

  if (!mounted || !shownHost) return null

  const activeHost = shownHost
  const statusTone = activeHost.status === 'online' ? 'ok' : activeHost.status === 'offline' ? 'error' : 'neutral'
  const statusLabel = activeHost.status === 'online' ? '在线' : activeHost.status === 'offline' ? '离线' : '待检测'

  return createPortal(
    <div
      ref={layerRef}
      data-state={state}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-40 flex justify-end"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`机器工作台 · ${activeHost.name}`}
        className="flex h-full w-full max-w-5xl flex-col border-l border-hairline bg-page shadow-2xl"
      >
        {/* Top Header */}
        <div className="shrink-0 border-b border-hairline bg-canvas px-6 pt-5">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2.5">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-hairline bg-surface text-ink">
                  <Server className="h-4 w-4" strokeWidth={1.8} />
                </span>
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h2 className="truncate text-[17px] font-semibold tracking-[-0.01em] text-ink">{activeHost.name}</h2>
                    <Pill tone={statusTone} dot>
                      {statusLabel}
                    </Pill>
                    {activeHost.group_name && <Tag>{activeHost.group_name}</Tag>}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[12px] text-muted">
                    <span className="font-mono text-body">
                      {activeHost.username}@{activeHost.host}:{activeHost.port}
                    </span>
                    {activeHost.os_info && <span>· {activeHost.os_info}</span>}
                    {activeHost.arch && <span className="font-mono">({activeHost.arch})</span>}
                    {activeHost.uptime_text && <span>· 运行 {activeHost.uptime_text}</span>}
                  </div>
                </div>
              </div>

              {/* Resource chips */}
              {activeHost.status === 'online' && (
                <div className="mt-3 flex flex-wrap items-center gap-2 text-[11.5px]">
                  <Tag>
                    CPU <span className="font-mono font-medium text-ink">{Math.round(activeHost.cpu_usage || 0)}%</span>
                  </Tag>
                  <Tag>
                    内存 <span className="font-mono font-medium text-ink">{Math.round(activeHost.mem_usage || 0)}%</span>
                  </Tag>
                  <Tag>
                    磁盘 <span className="font-mono font-medium text-ink">{Math.round(activeHost.disk_usage || 0)}%</span>
                  </Tag>
                  {activeHost.jump_host_name && <Tag>跳板机：{activeHost.jump_host_name}</Tag>}
                </div>
              )}
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                onClick={() => onOpenTerminal(activeHost)}
                className="ui-btn ui-btn-primary h-8"
              >
                <Terminal className="h-3.5 w-3.5" /> 打开终端
              </button>
              <button
                type="button"
                disabled={probing}
                onClick={handleProbe}
                className="ui-btn h-8"
                title="重新探测主机资源与已安装组件状态"
              >
                {probing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Radio className="h-3.5 w-3.5" />}
                刷新探测
              </button>
              <button
                type="button"
                onClick={onClose}
                aria-label="关闭工作台"
                className="ui-icon-btn h-8 w-8"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Tab Bar */}
          <div className="mt-4 flex items-center gap-1 overflow-x-auto">
            {TAB_ITEMS.map((t) => {
              const Icon = t.icon
              const active = tab === t.id
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => setTab(t.id)}
                  className={`relative flex shrink-0 items-center gap-1.5 px-3.5 py-2.5 text-[13px] font-medium transition-colors ${
                    active ? 'text-primary' : 'text-muted hover:text-ink'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" />
                  {t.label}
                  {active && (
                    <span className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-primary" />
                  )}
                </button>
              )
            })}
          </div>
        </div>

        {/* Tab Body */}
        <div className="min-h-0 flex-1 overflow-y-auto p-6">
          {tab === 'ops' && (
            <OpsTab
              key={activeHost.id}
              host={activeHost}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'sftp' && (
            <SFTPTab
              key={activeHost.id}
              host={activeHost}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'extensions' && (
            <ExtensionsTab
              key={activeHost.id}
              host={activeHost}
              focusComponent={focusComponent}
              actionsSettings={actionsSettings}
              onRefreshHosts={onRefreshHosts}
              onOpenInit={onOpenInit}
              onOpenDashbordServer={onOpenDashbordServer}
              onOpenExtension={onOpenExtension}
              onOpenActionsManager={onOpenActionsManager}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'shortcuts' && (
            <ShortcutsTab
              key={activeHost.id}
              host={activeHost}
              allHosts={allHosts}
              scripts={scripts}
              managedKeys={managedKeys}
              onScriptsChanged={onScriptsChanged}
              onTasksChange={onTasksChange}
              onOpenTerminal={onOpenTerminal}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
        </div>
      </div>
    </div>,
    document.body,
  )
}

/* =========================== Tab 1: Ops Snapshot =========================== */

