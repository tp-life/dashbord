import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Activity,
  AlertTriangle,
  Box,
  ClipboardCopy,
  Edit2,
  Fingerprint,
  Folder,
  GitBranch,
  Globe2,
  KeyRound,
  LayoutGrid,
  Loader2,
  Pin,
  Plus,
  Radio,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Terminal,
  Trash2,
  Wrench,
  X,
} from 'lucide-react'
import { api } from '../runtime'
import type { ConfirmState } from '../runtime'
import { useFormGuard } from '../runtime'
import { useSettingsChanged, useShell } from '../runtime'
import type { Deployment, Host, HostActionsSettings, HostExtensionKey, HostInput, InitScript, SSHKey } from '../runtime'
import { EmptyState, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar, type MenuEntry } from '../runtime'
import { scriptMatchesHost } from '../platform'
import { useLiveEvent, type DeployHostRequest } from '../runtime'
import { HostActionsModal } from '../components/HostActionsModal'
import { HostWorkbenchDrawer, type WorkbenchTab } from '../components/HostWorkbenchDrawer'
import {
  buildSSHCommand,
  copyText,
  DEFAULT_HOST_ACTIONS_SETTINGS,
  getHostInstalledComponents,
} from '../hostActions'
import { ModalShell } from '../runtime'

interface Props {
  hosts: Host[]
  deployments: Deployment[]
  onRefresh: () => void
  onTasksChange?: () => void
  onOpenTerminal: (h: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
  onOpenInit: (h: Host) => void
  onOpenHeadscale: (h: Host) => void
  onOpenDashbordServer?: (h: Host) => void
  onOpenProxyNode: (h: Host) => void
  onOpenTailnet: (h: Host) => void
  onOpenFrp: (h: Host, mode: 'frps' | 'frpc') => void
  /** A request from another module (Tailscale nodes): open the add form prefilled, or filter to a host. */
  request?: (DeployHostRequest & { seq: number }) | null
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
  /** Shows the instances deployed on a machine (部署实例 filtered by machine). */
  onOpenInstances?: (h: Host) => void
}

const emptyHost: HostInput = {
  name: '',
  group_name: '默认分组',
  host: '',
  port: 22,
  username: 'ubuntu',
  auth_type: 'password',
  password: '',
  key_path: '~/.ssh/id_ed25519',
  ssh_key_id: '',
  local_key_path: '',
  key_content: '',
  sudo_password: '',
  clear_password: false,
  clear_sudo_password: false,
  use_ssh_pass_for_sudo: true,
  jump_host_id: '',
  via_proxy: false,
}

export function HostsPage({ hosts, deployments, onRefresh, onTasksChange, onOpenTerminal, onOpenInit, onOpenHeadscale, onOpenDashbordServer, onOpenProxyNode, onOpenTailnet, onOpenFrp, request, onRequestConfirm, onNotify, onOpenInstances }: Props) {
  const { connectors, openPanelSettings } = useShell()
  const [modalOpen, setModalOpen] = useState(false)
  const [actionsModalOpen, setActionsModalOpen] = useState(false)
  const [workbenchState, setWorkbenchState] = useState<{
    hostId: string
    tab: WorkbenchTab
    focusComponent?: HostExtensionKey | null
  } | null>(null)
  const [actionsSettings, setActionsSettings] = useState<HostActionsSettings>(DEFAULT_HOST_ACTIONS_SETTINGS)
  const [scripts, setScripts] = useState<InitScript[]>([])
  const [editing, setEditing] = useState<Host | null>(null)
  const [form, setForm] = useState<HostInput>(emptyHost)
  const [sshKeys, setSshKeys] = useState<string[]>([])
  const [managedKeys, setManagedKeys] = useState<SSHKey[]>([])
  const [saving, setSaving] = useState(false)
  const [probingId, setProbingId] = useState<string | null>(null)
  const [search, setSearch] = useState('')
  const [groupFilter, setGroupFilter] = useState('all')

  const hostForm = useFormGuard(modalOpen, () => setModalOpen(false), modalOpen && !saving)

  const refreshManagedKeys = useCallback(() => {
    api<{ ssh_keys: SSHKey[] }>('/api/deploy/ssh-keys')
      .then((r) => setManagedKeys(r.ssh_keys || []))
      .catch(() => {})
  }, [])

  useSettingsChanged('ssh-keys', () => {
    refreshManagedKeys()
    onRefresh()
  })

  const refreshActionsSettings = useCallback(() => {
    api<HostActionsSettings>('/api/settings/host-actions')
      .then(setActionsSettings)
      .catch(() => {})
  }, [])

  const refreshScripts = useCallback(() => {
    api<InitScript[]>('/api/init-scripts')
      .then(setScripts)
      .catch(() => {})
  }, [])

  useEffect(() => {
    api<string[]>('/api/fs/ssh-keys').then(setSshKeys).catch(() => {})
    refreshManagedKeys()
    refreshActionsSettings()
    refreshScripts()
  }, [refreshManagedKeys, refreshActionsSettings, refreshScripts])

  useLiveEvent((m) => {
    if (m.type === 'hosts.changed' || m.type === 'reset') {
      refreshManagedKeys()
      refreshActionsSettings()
      refreshScripts()
    }
  })

  // Re-sync connector-linked extension visibility whenever external connectors are toggled.
  const connectorKey = connectors.map((c) => `${c.id}:${c.enabled ? 1 : 0}`).join(',')
  useEffect(() => {
    if (connectors.length > 0) refreshActionsSettings()
  }, [connectorKey, connectors.length, refreshActionsSettings])

  const openWorkbench = useCallback(
    (h: Host, tab: WorkbenchTab = 'ops', focusComponent: HostExtensionKey | null = null) => {
      setWorkbenchState({ hostId: h.id, tab, focusComponent })
    },
    [],
  )

  const openExtensionModal = useCallback(
    (h: Host, ext: HostExtensionKey) => {
      switch (ext) {
        case 'tailscale':
          onOpenTailnet(h)
          break
        case 'headscale':
          onOpenHeadscale(h)
          break
        case 'frps':
          onOpenFrp(h, 'frps')
          break
        case 'frpc':
          onOpenFrp(h, 'frpc')
          break
        case 'proxynode':
          onOpenProxyNode(h)
          break
      }
    },
    [onOpenTailnet, onOpenHeadscale, onOpenFrp, onOpenProxyNode],
  )

  const runPinnedScript = useCallback(
    async (h: Host, sc: InitScript) => {
      if (sc.exec_mode === 'terminal') {
        onOpenTerminal(h, { label: sc.name, command: sc.script })
        return
      }
      try {
        await api('/api/init-tasks', {
          method: 'POST',
          body: JSON.stringify({ host_ids: [h.id], script_ids: [sc.id], custom_script: '' }),
        })
        onNotify(`已在后台启动「${sc.name}」(${h.name})`)
        onTasksChange?.()
      } catch (e: any) {
        onNotify(e.message || '执行脚本失败', true)
      }
    },
    [onOpenTerminal, onNotify, onTasksChange],
  )

  /** 接收 h（Host，目标机器），返回 Promise<void>。跳板不完整与剪贴板失败分别提示。 */
  const copyHostSSH = useCallback(
    async (h: Host) => {
      const cmd = buildSSHCommand(h, hosts)
      if (!cmd) {
        onNotify('跳板链不可用，请先编辑机器并修复跳板配置', true)
        return
      }
      const ok = await copyText(cmd)
      if (ok) onNotify(`已复制：${cmd}`)
      else onNotify('复制失败，请进入工作台手动复制', true)
    },
    [hosts, onNotify],
  )

  /** 接收 h（Host，当前机器），返回可操作的菜单项数组。跳板缺失时仅允许检查配置或移除，无异常。 */
  const buildRowMenuItems = (h: Host): MenuEntry[] => {
    if (h.jump_unavailable) {
      return [
        { label: '编辑机器', icon: Edit2, onClick: () => openEdit(h) },
        { label: '删除机器', icon: Trash2, danger: true, onClick: () => remove(h) },
      ]
    }
    const items: MenuEntry[] = [
      { label: '打开机器工作台', icon: LayoutGrid, onClick: () => openWorkbench(h, 'ops') },
    ]
    const pinnedBuiltins = actionsSettings.prefs?.pinned_builtin || []
    for (const id of pinnedBuiltins) {
      switch (id) {
        case 'workbench.ops':
          items.push({ label: '运维速览', icon: Activity, onClick: () => openWorkbench(h, 'ops') })
          break
        case 'workbench.sftp':
          items.push({ label: '文件（SFTP）', icon: Folder, onClick: () => openWorkbench(h, 'sftp') })
          break
        case 'workbench.shortcuts':
          items.push({ label: '快捷与维护', icon: Wrench, onClick: () => openWorkbench(h, 'shortcuts') })
          break
        case 'ssh.copy':
          items.push({ label: '复制 SSH 命令', icon: ClipboardCopy, onClick: () => copyHostSSH(h) })
          break
        case 'init':
          items.push({ label: '新机初始化', icon: Wrench, onClick: () => onOpenInit(h) })
          break
      }
    }

    const pinnedScripts = scripts.filter(
      (sc) => sc.pinned_to_host_menu && scriptMatchesHost(sc.platforms || '', h.os_family),
    )
    pinnedScripts.forEach((sc, idx) => {
      items.push({
        label: `${sc.name}${sc.exec_mode === 'terminal' ? ' (终端)' : ''}`,
        icon: Pin,
        separator: idx === 0,
        onClick: () => runPinnedScript(h, sc),
      })
    })

    items.push({
      label: '工具与扩展…',
      icon: Box,
      separator: true,
      onClick: () => openWorkbench(h, 'extensions'),
    })
    items.push({ label: '编辑机器', icon: Edit2, separator: true, onClick: () => openEdit(h) })
    items.push({ label: '删除机器', icon: Trash2, danger: true, onClick: () => remove(h) })
    return items
  }

  const groups = useMemo(() => {
    const set = new Set<string>()
    for (const h of hosts) if (h.group_name) set.add(h.group_name)
    return Array.from(set)
  }, [hosts])

  const filteredHosts = useMemo(() => {
    const q = search.trim().toLowerCase()
    return hosts.filter((h) => {
      if (groupFilter !== 'all' && h.group_name !== groupFilter) return false
      if (!q) return true
      return (
        h.name.toLowerCase().includes(q) ||
        h.host.toLowerCase().includes(q) ||
        h.username.toLowerCase().includes(q) ||
        h.group_name.toLowerCase().includes(q) ||
        (h.jump_host_name || '').toLowerCase().includes(q)
      )
    })
  }, [hosts, search, groupFilter])

  const openCreate = () => {
    setEditing(null)
    setForm({ ...emptyHost, key_path: sshKeys[0] || '~/.ssh/id_ed25519' })
    setModalOpen(true)
  }

  const [highlight, setHighlight] = useState<string | null>(null)
  useEffect(() => {
    if (!request || request.kind === 'frp') return
    if (request.kind === 'show') {
      setGroupFilter('all')
      if (!request.hostId) {
        setSearch(request.query)
        return
      }
      // Jump to one host: show the whole list, scroll to it and flash it.
      const id = request.hostId
      setSearch('')
      setHighlight(id)
      window.setTimeout(() => setHighlight((h) => (h === id ? null : h)), 3000)
      return
    }
    setEditing(null)
    setForm({ ...emptyHost, key_path: sshKeys[0] || '~/.ssh/id_ed25519', ...request.input })
    setModalOpen(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [request?.seq])

  // Scroll to the highlighted host once its row is rendered (the list may still be loading).
  const highlightShown = Boolean(highlight && filteredHosts.some((h) => h.id === highlight))
  useEffect(() => {
    if (!highlight || !highlightShown) return
    const raf = requestAnimationFrame(() => document.getElementById(`host-${highlight}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' }))
    return () => cancelAnimationFrame(raf)
  }, [highlight, highlightShown])

  const openEdit = (h: Host) => {
    setEditing(h)
    setForm({
      name: h.name,
      group_name: h.group_name,
      host: h.host,
      port: h.port,
      username: h.username,
      auth_type: h.auth_type,
      password: '',
      key_path: h.key_path || sshKeys[0] || '~/.ssh/id_ed25519',
      ssh_key_id: h.ssh_key_id || '',
      local_key_path: h.local_key_path || '',
      key_content: '',
      sudo_password: '',
      clear_password: false,
      clear_sudo_password: false,
      use_ssh_pass_for_sudo: h.use_ssh_pass_for_sudo,
      jump_host_id: h.jump_host_id || '',
      via_proxy: !!h.via_proxy,
    })
    setModalOpen(true)
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      if (editing) {
        await api(`/api/hosts/${editing.id}`, { method: 'PUT', body: JSON.stringify(form) })
        onNotify('机器信息已更新')
      } else {
        const created = await api<Host>('/api/hosts', { method: 'POST', body: JSON.stringify(form) })
        onNotify(`已添加机器 ${created.name}，正在自动探测连通性并锁定 SSH 指纹...`)
        api(`/api/hosts/${created.id}/probe`, { method: 'POST' }).then(() => onRefresh()).catch(() => {})
      }
      setModalOpen(false)
      onRefresh()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const probe = async (h: Host) => {
    setProbingId(h.id)
    try {
      const res = await api<{ ssh_ok: boolean; sudo_ok: boolean; sudo_notice?: string; error?: string }>(
        `/api/hosts/${h.id}/probe`,
        { method: 'POST' },
      )
      if (!res.ssh_ok) {
        onNotify(`${h.name} SSH 连接失败: ${res.error}`, true)
      } else if (!res.sudo_ok) {
        onNotify(`${h.name}: ${res.sudo_notice}`, true)
      } else {
        onNotify(`${h.name} SSH + Sudo 提权校验全部通过！`)
      }
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setProbingId(null)
    }
  }

  const resetHostKey = (h: Host) => {
    onRequestConfirm({
      title: `重置 SSH 主机指纹 · ${h.name}`,
      description: '仅当目标服务器确认重装过系统或更换过 SSH HostKey 时再执行重置；重置后下次连接将重新记录新公钥指纹 (TOFU)。',
      confirmLabel: '确认重置指纹',
      danger: false,
      onConfirm: async () => {
        await api(`/api/hosts/${h.id}/reset-host-key`, { method: 'POST' })
        onNotify(`已清空 ${h.name} 的旧公钥指纹，正在重新测连记录新指纹...`)
        await probe(h)
      },
    })
  }

  /** 接收 h（Host，待删除机器），无返回值。已知依赖时直接提示，目录过期时展示服务端复核错误。 */
  const remove = (h: Host) => {
    const bound = deployments.filter((d) => d.host_id === h.id)
    const dependents = hosts.filter((other) => other.id !== h.id && other.jump_host_id === h.id)
    if (bound.length) {
      onNotify(`仍有 ${bound.length} 个部署实例，请先核对远端资源并处理部署绑定`, true)
      onOpenInstances?.(h)
      return
    }
    if (dependents.length) {
      onNotify(`请先修改 ${dependents[0].name} 等 ${dependents.length} 台机器的跳板配置`, true)
      return
    }
    onRequestConfirm({
      title: `删除目标机器 · ${h.name}`,
      description: `移除「${h.name} (${h.host})」及本机密钥路径设置。删除会随机器同步传播，远端服务和文件会保留。`,
      confirmLabel: '确认删除机器',
      danger: true,
      scene: 'host_danger',
      onConfirm: async () => {
        try {
          const result = await api<{ sync_pending?: boolean }>(`/api/hosts/${h.id}`, { method: 'DELETE' })
          if (result.sync_pending) onNotify('机器已从本机移除，同步登记未完成。请检查存储后重启补登。', true)
          else onNotify('已删除机器')
          onRefresh()
        } catch (e: any) {
          onNotify(e.message, true)
        }
      },
    })
  }

  const onlineCount = hosts.filter((h) => !h.jump_unavailable && h.status === 'online').length
  const depCount = (id: string) => deployments.filter((d) => d.host_id === id).length

  return (
    <Page>
      <PageHeader
        title="机器"
        description="凭据以 AES-256-GCM 加密保存；SSH 公钥指纹首次信任后锁定，支持多级跳板机与免密 Web 终端。"
        meta={
          hosts.length > 0 && (
            <>
              <span>
                <span className="font-medium text-ink">{hosts.length}</span> 台机器
              </span>
              <span>
                <span className="font-medium text-tone-ok">{onlineCount}</span> 在线
              </span>
              {groups.length > 0 && <span>{groups.length} 个分组</span>}
            </>
          )
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <button onClick={() => setActionsModalOpen(true)} className="ui-btn ui-btn-lg">
              <SlidersHorizontal className="h-4 w-4" /> 快捷操作管理
            </button>
            <button onClick={() => openPanelSettings('ssh-keys')} className="ui-btn ui-btn-lg">
              <KeyRound className="h-4 w-4" /> SSH 密钥库
              {managedKeys.length > 0 && <span className="font-mono text-[11px] text-muted">{managedKeys.length}</span>}
            </button>
            <button onClick={openCreate} className="ui-btn ui-btn-primary ui-btn-lg">
              <Plus className="h-4 w-4" /> 添加机器
            </button>
          </div>
        }
      />

      {hosts.length === 0 ? (
        <EmptyState
          icon={Server}
          title="还没有目标机器"
          description="添加一台 Linux 服务器或 Mac，保存后会自动测试 SSH 与 sudo 连接并识别系统类型。"
          action={
            <button onClick={openCreate} className="ui-btn ui-btn-primary">
              <Plus className="h-4 w-4" /> 添加机器
            </button>
          }
        />
      ) : (
        <>
          <Toolbar
            end={
              groups.length > 1 && (
                <Segmented
                  value={groupFilter}
                  onChange={setGroupFilter}
                  options={[{ value: 'all', label: '全部', count: hosts.length }, ...groups.map((g) => ({ value: g, label: g, count: hosts.filter((h) => h.group_name === g).length }))]}
                />
              )
            }
          >
            <SearchField value={search} onChange={setSearch} placeholder="搜索别名、IP、用户名或跳板机" className="w-80" />
          </Toolbar>

          <div className="ui-card overflow-hidden">
            <div className="overflow-x-auto">
              <table className="ui-table min-w-[880px]">
                <thead>
                  <tr>
                    <th>机器</th>
                    <th>连接</th>
                    <th>系统</th>
                    <th>状态</th>
                    <th className="w-px text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredHosts.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="py-12 text-center text-muted">
                        没有匹配的机器
                      </td>
                    </tr>
                  ) : (
                    filteredHosts.map((h) => {
                      const hasFpErr = (h.last_error || '').includes('指纹')
                      const tone = h.jump_unavailable ? 'warn' : h.status === 'online' ? 'ok' : h.status === 'offline' ? 'error' : 'neutral'
                      const n = depCount(h.id)
                      const installedComps = getHostInstalledComponents(h)
                      return (
                        <tr key={h.id} id={`host-${h.id}`} className={highlight === h.id ? '!bg-tone-info-soft transition-colors' : 'transition-colors'}>
                          <td>
                            <div className="flex items-center gap-3">
                              <button
                                type="button"
                                onClick={() => openWorkbench(h, 'ops')}
                                title="打开机器工作台"
                                className="ui-icon-btn h-9 w-9 shrink-0"
                              >
                                <Server className="h-4 w-4" strokeWidth={1.8} />
                              </button>
                              <div className="min-w-0">
                                <button
                                  type="button"
                                  onClick={() => openWorkbench(h, 'ops')}
                                  className="block max-w-full truncate text-left font-medium text-ink hover:text-primary"
                                >
                                  {h.name}
                                </button>
                                <div className="mt-0.5 text-[12px] text-muted">
                                  {h.group_name}
                                  {n > 0 && (
                                    <>
                                      <span className="text-muted-soft"> · </span>
                                      <button type="button" className="text-muted-soft hover:text-primary hover:underline" onClick={() => onOpenInstances?.(h)} title="查看这台机器上的部署实例">
                                        {n} 个实例
                                      </button>
                                    </>
                                  )}
                                </div>
                              </div>
                            </div>
                          </td>
                          <td>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-mono text-[12.5px] text-ink">
                                {h.username}@{h.host}:{h.port}
                              </span>
                              {h.jump_unavailable ? (
                                <button type="button" className="text-xs text-tone-warn hover:underline" onClick={() => openEdit(h)}>
                                  跳板链不可用 · 编辑修复
                                </button>
                              ) : h.jump_host_id && (
                                <Tag title={`通过跳板机 ${h.jump_host_name || h.jump_host_id} 隧道连接`}>
                                  <GitBranch className="h-3 w-3" /> {h.jump_host_name || '跳板'}
                                </Tag>
                              )}
                              {h.via_proxy && (
                                <Tag title="SSH 经 proxyd SOCKS5 代理连接">
                                  <Globe2 className="h-3 w-3" /> 经代理
                                </Tag>
                              )}
                              {h.host_key_fp && (
                                <Tag title={`已锁定 SSH 公钥指纹: ${h.host_key_fp}`}>
                                  <Fingerprint className="h-3 w-3" /> 指纹已锁定
                                </Tag>
                              )}
                              {installedComps.map((comp) => (
                                <button
                                  key={comp.key}
                                  type="button"
                                  onClick={() => openWorkbench(h, 'extensions', comp.key)}
                                  title={`${comp.label}：${comp.running ? '运行中' : '已停止'}${comp.summary ? ` (${comp.summary})` : ''} · 点击管理`}
                                  className="inline-flex items-center gap-1 rounded-full bg-surface-sunken px-2 py-0.5 text-[11.5px] font-medium text-ink ring-1 ring-inset ring-hairline transition-colors hover:bg-primary-soft hover:text-primary-ink hover:ring-primary/30"
                                >
                                  <span
                                    className={`h-1.5 w-1.5 rounded-full ${
                                      comp.running ? 'bg-tone-ok-bright' : 'bg-tone-muted'
                                    }`}
                                  />
                                  {comp.label}
                                </button>
                              ))}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[12px] text-muted" title={h.local_key_path || h.key_path}>
                              <span className="max-w-[260px] truncate">
                                {h.auth_type === 'password'
                                  ? '密码登录'
                                  : h.auth_type === 'managed_key'
                                  ? `托管密钥：${h.ssh_key_name || '未选择'}`
                                  : h.auth_type === 'key_file'
                                  ? h.local_key_path
                                    ? `${h.local_key_path}（本机覆盖）`
                                    : h.key_path
                                  : '私钥文本'}
                              </span>
                              {h.key_file_missing && (
                                <Pill tone="warn" title="此机器配置了本机私钥文件，但当前电脑上未找到该路径，可在编辑中设置本机路径覆盖">
                                  <AlertTriangle className="h-3 w-3" /> 本机缺私钥文件
                                </Pill>
                              )}
                              {h.username !== 'root' && (
                                <span className="text-muted-soft"> · sudo {h.has_sudo_password ? '独立密码' : h.use_ssh_pass_for_sudo ? '复用 SSH 密码' : '免密'}</span>
                              )}
                            </div>
                          </td>
                          <td>
                            <div className="whitespace-nowrap text-ink">{h.os_info || <span className="text-muted">未探测</span>}</div>
                            <div className="mt-0.5 whitespace-nowrap font-mono text-[12px] text-muted">
                              {h.arch || '—'}
                              {h.uptime_text ? ` · ${h.uptime_text}` : ''}
                            </div>
                          </td>
                          <td>
                            <Pill tone={tone} dot>
                              {h.jump_unavailable ? '跳板待修复' : h.status === 'online' ? '在线' : h.status === 'offline' ? '离线' : '待检测'}
                            </Pill>
                            {h.last_error && (
                              <div className="mt-1 flex items-center gap-1.5">
                                <span className="max-w-[200px] truncate text-[12px] text-tone-error" title={h.last_error}>
                                  {h.last_error}
                                </span>
                                {hasFpErr && (
                                  <button type="button" onClick={() => resetHostKey(h)} className="shrink-0 text-[12px] font-medium text-primary hover:underline">
                                    重置指纹
                                  </button>
                                )}
                              </div>
                            )}
                          </td>
                          <td>
                            <div className="flex items-center justify-end gap-1">
                              <button disabled={h.jump_unavailable} onClick={() => openWorkbench(h, 'ops')} className="ui-btn h-8">
                                <LayoutGrid className="h-3.5 w-3.5" />
                                工作台
                              </button>
                              <button disabled={h.jump_unavailable} onClick={() => onOpenTerminal(h)} className="ui-icon-btn" title="Web 终端" aria-label="Web 终端">
                                <Terminal className="h-4 w-4" />
                              </button>
                              <button
                                disabled={h.jump_unavailable || probingId === h.id}
                                onClick={() => probe(h)}
                                className="ui-icon-btn"
                                title="测试连接与探测组件"
                                aria-label="测试连接"
                              >
                                {probingId === h.id ? <Loader2 className="h-4 w-4 animate-spin" /> : <Radio className="h-4 w-4" />}
                              </button>
                              <RowMenu items={buildRowMenuItems(h)} />
                            </div>
                          </td>
                        </tr>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}

      {/* Host Form Modal */}
      {modalOpen && (
        <ModalShell overlayProps={hostForm.formProps}>
          <form onSubmit={save} className="w-full max-w-xl overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
            <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
              <span className="font-semibold text-ink">{editing ? '编辑机器配置' : '添加目标机器'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-muted hover:text-ink" aria-label="关闭">
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="max-h-[74vh] space-y-4 overflow-y-auto p-5 text-xs">
              <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                <div>
                  <label className="ui-label">机器别名 *</label>
                  <input
                    required
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="如：华东测试机 / 客户A生产机"
                    className="ui-input"
                  />
                </div>
                <div>
                  <label className="ui-label">分组标签</label>
                  <input
                    value={form.group_name}
                    onChange={(e) => setForm({ ...form, group_name: e.target.value })}
                    placeholder="生产 / 测试 / 客户交付"
                    className="ui-input"
                  />
                </div>
              </div>

              <div className="grid grid-cols-12 items-end gap-3">
                <div className="col-span-6">
                  <label className="ui-label">IP / 主机名 *</label>
                  <input
                    required
                    value={form.host}
                    onChange={(e) => setForm({ ...form, host: e.target.value })}
                    placeholder="192.168.1.100"
                    className="ui-input font-mono"
                  />
                </div>
                <div className="col-span-2">
                  <label className="ui-label">端口</label>
                  <input
                    type="number"
                    value={form.port}
                    onChange={(e) => setForm({ ...form, port: Number(e.target.value) || 22 })}
                    className="ui-input font-mono"
                  />
                </div>
                <div className="col-span-4">
                  <label className="ui-label">SSH 用户名 *</label>
                  <input
                    required
                    value={form.username}
                    onChange={(e) => setForm({ ...form, username: e.target.value })}
                    placeholder="ubuntu / root / Mac 登录账号"
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {/* Jump Host / Bastion Selector */}
              <div className="rounded-lg border border-hairline bg-tone-info-soft p-3.5 space-y-1.5">
                <div className="flex items-center gap-1.5 font-medium text-tone-info">
                  <GitBranch className="h-3.5 w-3.5" /> 跳板机 / 堡垒机 (SSH ProxyJump，可选)
                </div>
                <select
                  value={form.jump_host_id || ''}
                  onChange={(e) => setForm({ ...form, jump_host_id: e.target.value })}
                  className="ui-select"
                >
                  <option value="">直连目标机器（不使用跳板机）</option>
                  {/* 保留未到达或异常的旧标识，避免浏览器显示第一项直连，导致用户误判实际配置。 */}
                  {form.jump_host_id && !hosts.some((h) => h.id !== editing?.id && h.id === form.jump_host_id) && (
                    <option value={form.jump_host_id}>原跳板不可用 · {form.jump_host_id}</option>
                  )}
                  {hosts
                    .filter((cand) => cand.id !== editing?.id)
                    .map((cand) => (
                      <option key={cand.id} value={cand.id} disabled={cand.jump_unavailable}>
                        {cand.jump_unavailable ? '跳板链不可用 · ' : ''}
                        {cand.name} ({cand.username}@{cand.host}:{cand.port}
                        {cand.jump_host_name ? ` · 经 ${cand.jump_host_name}` : ''})
                      </option>
                    ))}
                </select>
                <div className="text-[11px] text-muted">
                  选择已添加的公网机作为跳板机后，测连、发版、日志、Caddy 与 Web 终端均自动经 SSH 隧道转发（支持多级级联跳板）
                </div>
                <label className="flex items-start gap-2 border-t border-hairline pt-2 text-[12px] text-body">
                  <input
                    type="checkbox"
                    className="mt-0.5"
                    checked={!!form.via_proxy}
                    onChange={(e) => setForm({ ...form, via_proxy: e.target.checked })}
                  />
                  <span>
                    经 proxyd 代理连接（SOCKS5）
                    <span className="block text-[11px] text-muted">
                      SSH 的第一跳（有跳板机时为跳板机）经本机 proxyd 的混合代理端口出网，需在「外部工具」中启用 proxyd
                    </span>
                  </span>
                </label>
              </div>

              <div>
                <label className="ui-label">SSH 认证方式</label>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {[
                    { id: 'password', label: '密码登录' },
                    { id: 'managed_key', label: '托管密钥库' },
                    { id: 'key_file', label: '本机私钥文件' },
                    { id: 'key_content', label: '粘贴私钥文本' },
                  ].map((opt) => (
                    <button
                      type="button"
                      key={opt.id}
                      onClick={() => setForm({ ...form, auth_type: opt.id as any })}
                      className={`h-9 rounded-lg border px-2.5 text-[12px] font-medium transition ${
                        form.auth_type === opt.id
                          ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                          : 'border-hairline bg-surface text-muted'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              {form.auth_type === 'managed_key' && (
                <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
                  <div className="flex items-center justify-between gap-2">
                    <label className="ui-label mb-0">选择托管 SSH 密钥（可多台机器共用）</label>
                    <button
                      type="button"
                      onClick={() => openPanelSettings('ssh-keys')}
                      className="text-[12px] text-primary hover:underline"
                    >
                      管理密钥库
                    </button>
                  </div>
                  <select
                    required
                    value={form.ssh_key_id || ''}
                    onChange={(e) => setForm({ ...form, ssh_key_id: e.target.value })}
                    className="ui-select"
                  >
                    <option value="">请选择一把密钥…</option>
                    {managedKeys.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.name} {k.fingerprint ? `(${k.fingerprint.slice(0, 22)}…)` : ''}
                      </option>
                    ))}
                  </select>
                  <div className="text-[11px] text-muted">
                    一次录入即可供多台服务器复用；在「设置 → 同步与备份」中开启「凭据加密同步」后，换新电脑开箱即连。
                  </div>
                </div>
              )}

              {form.auth_type === 'password' && (
                <div>
                  <label className="ui-label">
                    SSH 密码{' '}
                    {editing?.has_password && (
                      <SavedSecret cleared={!!form.clear_password} onToggle={(v) => setForm({ ...form, clear_password: v, password: v ? '' : form.password })} />
                    )}
                  </label>
                  <input
                    type="password"
                    value={form.password}
                    onChange={(e) => setForm({ ...form, password: e.target.value })}
                    className="ui-input"
                  />
                </div>
              )}

              {form.auth_type === 'key_file' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                    <div>
                      <label className="ui-label">私钥路径（多端同步时自动归一化为 ~/）</label>
                      <input
                        list="local-ssh-keys"
                        value={form.key_path}
                        onChange={(e) => setForm({ ...form, key_path: e.target.value })}
                        className="ui-input font-mono"
                      />
                      <datalist id="local-ssh-keys">
                        {sshKeys.map((k) => (
                          <option key={k} value={k} />
                        ))}
                      </datalist>
                    </div>
                    <div>
                      <label className="ui-label">
                        私钥口令 Passphrase（无则留空）{' '}
                        {editing?.has_password && (
                          <SavedSecret cleared={!!form.clear_password} onToggle={(v) => setForm({ ...form, clear_password: v, password: v ? '' : form.password })} />
                        )}
                      </label>
                      <input
                        type="password"
                        value={form.password}
                        disabled={form.clear_password}
                        placeholder={form.clear_password ? '保存后将清除已保存的口令' : ''}
                        onChange={(e) => setForm({ ...form, password: e.target.value })}
                        className="ui-input"
                      />
                    </div>
                  </div>
                  <div>
                    <label className="ui-label">本机路径覆盖（可选 · 仅本机生效，绝不同步到云端）</label>
                    <input
                      list="local-ssh-keys"
                      value={form.local_key_path || ''}
                      onChange={(e) => setForm({ ...form, local_key_path: e.target.value })}
                      placeholder="若本机私钥存放位置与其他电脑不同，可在此覆盖路径"
                      className="ui-input font-mono"
                    />
                  </div>
                </div>
              )}

              {form.auth_type === 'key_content' && (
                <div>
                  <label className="ui-label">私钥 PEM 内容</label>
                  <textarea
                    rows={4}
                    value={form.key_content}
                    onChange={(e) => setForm({ ...form, key_content: e.target.value })}
                    placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                    className="ui-textarea font-mono text-[12px]"
                  />
                </div>
              )}

              {/* Sudo elevation config */}
              {form.username !== 'root' && (
                <div className="rounded-lg border border-hairline border-l-[3px] border-l-tone-warn bg-canvas shadow-xs p-3.5 space-y-2.5">
                  <div className="flex items-center gap-1.5 font-medium text-tone-warn">
                    <ShieldCheck className="h-4 w-4" /> 非 root 账号 Sudo 自动提权配置
                  </div>
                  {form.auth_type === 'password' && (
                    <label className="flex items-center gap-2 text-body">
                      <input
                        type="checkbox"
                        checked={form.use_ssh_pass_for_sudo}
                        onChange={(e) => setForm({ ...form, use_ssh_pass_for_sudo: e.target.checked })}
                        className=""
                      />
                      Sudo 提权时直接复用上面的 SSH 登录密码
                    </label>
                  )}
                  {(!form.use_ssh_pass_for_sudo || form.auth_type !== 'password') && (
                    <div>
                      <label className="ui-label">
                        独立 Sudo 密码（若已配 NOPASSWD 可留空）
                        {editing?.has_sudo_password && (
                          <span className="ml-1">
                            <SavedSecret cleared={!!form.clear_sudo_password} onToggle={(v) => setForm({ ...form, clear_sudo_password: v, sudo_password: v ? '' : form.sudo_password })} />
                          </span>
                        )}
                      </label>
                      <input
                        type="password"
                        value={form.sudo_password}
                        disabled={form.clear_sudo_password}
                        placeholder={form.clear_sudo_password ? '保存后将清除已保存的 sudo 密码' : ''}
                        onChange={(e) => setForm({ ...form, sudo_password: e.target.value })}
                        className="ui-input"
                      />
                    </div>
                  )}
                </div>
              )}

              {editing?.host_key_fp && (
                <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[12px] text-muted">
                  <span className="truncate font-mono" title={editing.host_key_fp}>
                    已绑定公钥指纹: {editing.host_key_fp}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setModalOpen(false)
                      resetHostKey(editing)
                    }}
                    className="ml-2 shrink-0 text-tone-warn hover:underline"
                  >
                    重置指纹
                  </button>
                </div>
              )}
            </div>
            <div className="flex justify-end gap-2 border-t border-hairline-soft bg-surface px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-muted hover:bg-surface-strong">
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="ui-btn ui-btn-primary"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {editing ? '保存修改' : '保存并测试连接'}
              </button>
            </div>
          </form>
        </ModalShell>
      )}
      <HostActionsModal
        open={actionsModalOpen}
        settings={actionsSettings}
        scripts={scripts}
        onClose={() => setActionsModalOpen(false)}
        onSaved={(next) => setActionsSettings(next)}
        onScriptsChanged={refreshScripts}
        onNotify={onNotify}
      />
      <HostWorkbenchDrawer
        host={workbenchState ? hosts.find((x) => x.id === workbenchState.hostId) || null : null}
        allHosts={hosts}
        initialTab={workbenchState?.tab || 'ops'}
        focusComponent={workbenchState?.focusComponent || null}
        actionsSettings={actionsSettings}
        scripts={scripts}
        managedKeys={managedKeys}
        onClose={() => setWorkbenchState(null)}
        onRefreshHosts={onRefresh}
        onScriptsChanged={refreshScripts}
        onTasksChange={() => onTasksChange?.()}
        onOpenTerminal={onOpenTerminal}
        onOpenInit={onOpenInit}
        onOpenDashbordServer={onOpenDashbordServer}
        onOpenExtension={openExtensionModal}
        onOpenActionsManager={() => setActionsModalOpen(true)}
        onRequestConfirm={onRequestConfirm}
        onNotify={onNotify}
      />
    </Page>
  )
}

/** "Saved (blank keeps it) · 清除" next to a secret field; toggles clearing it on save. */
function SavedSecret({ cleared, onToggle }: { cleared: boolean; onToggle: (clear: boolean) => void }) {
  return cleared ? (
    <span className="font-normal text-tone-warn">
      保存后清除 ·{' '}
      <button type="button" onClick={() => onToggle(false)} className="underline hover:text-ink">
        撤销
      </button>
    </span>
  ) : (
    <span className="font-normal text-tone-ok">
      (已加密保存，留空则不修改) ·{' '}
      <button type="button" onClick={() => onToggle(true)} className="text-tone-error underline hover:opacity-80">
        清除
      </button>
    </span>
  )
}
