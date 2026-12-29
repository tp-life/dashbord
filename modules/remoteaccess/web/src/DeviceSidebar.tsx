import { useMemo, useState } from 'react'
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  ChevronRight,
  Clock,
  FolderOpen,
  FolderPlus,
  KeyRound,
  Monitor,
  Pencil,
  Plus,
  Search,
  Server,
  SlidersHorizontal,
  Star,
  Terminal,
  Trash2,
  X,
} from 'lucide-react'
import { raApi } from './api'
import { ProfileManagerDialog } from './ProfileManagerDialog'
import { Dialog, StatusDot, Tag, useShell } from './runtime'
import type { DeviceGroup, DeviceView } from './types'

// 默认宽度同时容纳三个常用操作和管理图标，只在当前工作区内调整，不写入同步偏好。
export const DEFAULT_DEVICE_WIDTH = 312

interface DeviceSidebarProps {
  mode: 'terminal' | 'desktop'
  devices: DeviceView[]
  groups: DeviceGroup[]
  recentIds: string[]
  selectedDeviceId?: string
  collapsed: boolean
  width: number
  onToggleCollapse: () => void
  onWidthChange: (w: number) => void
  onConnect: (device: DeviceView, purpose: 'terminal' | 'desktop' | 'files', options?: { forceDialog?: boolean }) => void
  onRefresh: () => void
}

/**
 * 两个工作区（快速终端与远程桌面）共享的可调宽、可收起设备面板。
 * 支持搜索、收藏、最近连接、自定义分组（多组归属）、全部设备、显示别名及授权子网目标录入。
 */
export function DeviceSidebar({
  mode,
  devices,
  groups,
  recentIds,
  selectedDeviceId,
  collapsed,
  width,
  onToggleCollapse,
  onWidthChange,
  onConnect,
  onRefresh,
}: DeviceSidebarProps) {
  const { notify, confirm } = useShell()
  const [query, setQuery] = useState('')
  const [section, setSection] = useState<'all' | 'favorite' | 'recent' | string>('all')
  const [editingAlias, setEditingAlias] = useState<DeviceView | null>(null)
  const [aliasDraft, setAliasDraft] = useState('')
  const [editNotesDraft, setEditNotesDraft] = useState('')
  const [editSubnetCidrDraft, setEditSubnetCidrDraft] = useState('')
  const [editOsDraft, setEditOsDraft] = useState('')
  const [groupDialogOpen, setGroupDialogOpen] = useState(false)
  const [groupName, setGroupName] = useState('')
  const [subnetOpen, setSubnetOpen] = useState(false)
  const [subnetAddr, setSubnetAddr] = useState('')
  const [subnetAlias, setSubnetAlias] = useState('')
  const [subnetOS, setSubnetOS] = useState('linux')
  const [assignDevice, setAssignDevice] = useState<DeviceView | null>(null)
  const [profileDeviceId, setProfileDeviceId] = useState<string | null>(null)

  const profileDevice = useMemo(() => devices.find((d) => d.id === profileDeviceId) || null, [devices, profileDeviceId])
  const sortedGroups = useMemo(
    () => [...groups].sort((a, b) => (a.sort_order - b.sort_order) || a.name.localeCompare(b.name)),
    [groups],
  )

  const recentSet = useMemo(() => new Set(recentIds), [recentIds])
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return devices
      .filter((d) => {
        if (section === 'favorite' && !d.favorite) return false
        if (section === 'recent' && !recentSet.has(d.id)) return false
        if (section !== 'all' && section !== 'favorite' && section !== 'recent') {
          if (!(d.group_ids || []).includes(section)) return false
        }
        if (q) {
          const hay = `${d.display_name} ${d.host_name} ${d.alias || ''} ${d.dns_name || ''} ${d.primary_ip || ''} ${(d.ips || []).join(' ')} ${(d.tags || []).join(' ')}`.toLowerCase()
          if (!hay.includes(q)) return false
        }
        return true
      })
      .sort((a, b) => {
        if (section === 'recent') {
          return recentIds.indexOf(a.id) - recentIds.indexOf(b.id)
        }
        if (a.favorite !== b.favorite) return a.favorite ? -1 : 1
        const oa = a.sort_order > 0 ? a.sort_order : Number.MAX_SAFE_INTEGER
        const ob = b.sort_order > 0 ? b.sort_order : Number.MAX_SAFE_INTEGER
        if (oa !== ob) return oa - ob
        if (a.online !== b.online) return a.online ? -1 : 1
        return a.display_name.localeCompare(b.display_name)
      })
  }, [devices, query, section, recentSet, recentIds])

  const moveDevice = async (idx: number, delta: -1 | 1) => {
    const targetIdx = idx + delta
    if (targetIdx < 0 || targetIdx >= filtered.length) return
    const nextList = [...filtered]
    const [moved] = nextList.splice(idx, 1)
    nextList.splice(targetIdx, 0, moved)
    try {
      const reorderItems: { id: string; sort_order: number }[] = []
      for (let i = 0; i < nextList.length; i++) {
        const dev = nextList[i]
        const desired = (i + 1) * 10
        if (dev.sort_order !== desired) {
          if (dev.version > 0) {
            reorderItems.push({ id: dev.id, sort_order: desired })
          } else {
            await raApi.updateDevice(dev.id, {
              alias: dev.alias || '',
              favorite: dev.favorite,
              sort_order: desired,
              notes: dev.notes || '',
              subnet_cidr: dev.subnet_cidr || '',
              os_hint: dev.os || '',
            })
          }
        }
      }
      if (reorderItems.length > 0) {
        await raApi.reorderDevices(reorderItems)
      }
      onRefresh()
    } catch (e: any) {
      notify(e.message || '调整排序失败', true)
    }
  }

  const moveGroup = async (idx: number, delta: -1 | 1) => {
    const targetIdx = idx + delta
    if (targetIdx < 0 || targetIdx >= sortedGroups.length) return
    const nextList = [...sortedGroups]
    const [moved] = nextList.splice(idx, 1)
    nextList.splice(targetIdx, 0, moved)
    try {
      await raApi.reorderGroups(nextList.map((g, i) => ({ id: g.id, sort_order: (i + 1) * 10 })))
      onRefresh()
    } catch (e: any) {
      notify(e.message || '调整分组排序失败', true)
    }
  }

  const toggleFavorite = async (d: DeviceView) => {
    try {
      await raApi.updateDevice(d.id, {
        alias: d.alias || '',
        favorite: !d.favorite,
        sort_order: d.sort_order,
        notes: d.notes || '',
        subnet_cidr: d.subnet_cidr || '',
        os_hint: d.os || '',
      })
      onRefresh()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const saveAlias = async () => {
    if (!editingAlias) return
    try {
      await raApi.updateDevice(editingAlias.id, {
        alias: aliasDraft.trim(),
        favorite: editingAlias.favorite,
        sort_order: editingAlias.sort_order,
        notes: editNotesDraft.trim(),
        subnet_cidr: editingAlias.identity.target_kind === 'subnet' ? editSubnetCidrDraft.trim() : editingAlias.subnet_cidr || '',
        os_hint: editOsDraft.trim() || editingAlias.os || '',
      })
      notify(editingAlias.identity.target_kind === 'subnet' ? '已更新子网目标配置' : '已更新设备别名')
      setEditingAlias(null)
      onRefresh()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const createGroup = async () => {
    if (!groupName.trim()) return
    try {
      await raApi.saveGroup(null, { kind: 'device', name: groupName.trim(), sort_order: groups.length + 1 })
      setGroupName('')
      setGroupDialogOpen(false)
      onRefresh()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const deleteGroup = (g: DeviceGroup) => {
    confirm({
      title: `删除分组「${g.name}」`,
      description: '仅删除分组及成员关系，不会删除任何设备或连接档案。',
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        try {
          await raApi.deleteGroup(g.id)
          if (section === g.id) setSection('all')
          onRefresh()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  const addSubnet = async () => {
    if (!subnetAddr.trim()) return
    try {
      await raApi.createDevice({
        identity: { target_kind: 'subnet', target_key: subnetAddr.trim() },
        alias: subnetAlias.trim() || subnetAddr.trim(),
        os_hint: subnetOS,
      })
      notify('已添加授权子网目标')
      setSubnetAddr('')
      setSubnetAlias('')
      setSubnetOpen(false)
      onRefresh()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const toggleGroupMember = async (device: DeviceView, groupId: string) => {
    const inGroup = (device.group_ids || []).includes(groupId)
    try {
      if (inGroup) {
        const res = await raApi.listMembers(groupId)
        const target = (res.members || []).find((m) => m.item_type === 'device' && m.item_id === device.id)
        if (target) await raApi.deleteMember(target.id)
      } else {
        await raApi.upsertMember({ group_id: groupId, item_type: 'device', item_id: device.id })
      }
      onRefresh()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const startResize = (e: React.MouseEvent) => {
    e.preventDefault()
    const startX = e.clientX
    const startW = width
    const onMove = (ev: MouseEvent) => {
      const next = Math.max(250, Math.min(480, startW + (ev.clientX - startX)))
      onWidthChange(next)
    }
    const onUp = () => {
      window.removeEventListener('mousemove', onMove)
      window.removeEventListener('mouseup', onUp)
    }
    window.addEventListener('mousemove', onMove)
    window.addEventListener('mouseup', onUp)
  }

  if (collapsed) {
    return (
      <div className="flex shrink-0 flex-col items-center border-r border-hairline-soft bg-surface/60 py-2 px-1">
        <button
          type="button"
          onClick={onToggleCollapse}
          className="ui-icon-btn h-7 w-7"
          title="展开设备面板"
          aria-label="展开设备面板"
        >
          <ChevronRight className="h-4 w-4" />
        </button>
      </div>
    )
  }

  return (
    <div className="relative flex shrink-0 flex-col border-r border-hairline-soft bg-surface/50" style={{ width }}>
      <div className="flex items-center justify-between gap-1 border-b border-hairline-soft px-2.5 py-2">
        <span className="text-[12px] font-semibold text-ink">设备目录</span>
        <div className="flex items-center gap-0.5">
          <button
            type="button"
            onClick={() => setSubnetOpen(true)}
            className="ui-icon-btn h-6 w-6"
            title="添加子网目标"
            aria-label="添加子网目标"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={() => setGroupDialogOpen(true)}
            className="ui-icon-btn h-6 w-6"
            title="新建设备分组"
            aria-label="新建设备分组"
          >
            <FolderPlus className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={onToggleCollapse}
            className="ui-icon-btn h-6 w-6"
            title="收起设备面板"
            aria-label="收起设备面板"
          >
            <ChevronLeft className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {/* 搜索 */}
      <div className="border-b border-hairline-soft p-2">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="名称、别名、IP..."
            className="ui-input-sm w-full pl-7 pr-6 text-[12px]"
          />
          {query && (
            <button
              type="button"
              onClick={() => setQuery('')}
              className="absolute right-1.5 top-1/2 -translate-y-1/2 text-muted hover:text-ink"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>
        <div className="mt-1.5 flex flex-wrap gap-1">
          {[
            { id: 'all', label: `全部 ${devices.length}` },
            { id: 'favorite', label: `收藏 ${devices.filter((d) => d.favorite).length}` },
            { id: 'recent', label: `最近 ${recentIds.length}` },
          ].map((it) => (
            <button
              key={it.id}
              type="button"
              onClick={() => setSection(it.id)}
              className={`rounded px-1.5 py-0.5 text-[11px] transition ${
                section === it.id ? 'bg-primary text-on-primary font-medium' : 'bg-surface-sunken text-muted hover:text-ink'
              }`}
            >
              {it.label}
            </button>
          ))}
          {sortedGroups.map((g, gIdx) => (
            <span key={g.id} className="inline-flex items-center rounded bg-surface-sunken text-[11px]">
              <button
                type="button"
                onClick={() => setSection(g.id)}
                className={`rounded-l px-1.5 py-0.5 transition ${
                  section === g.id ? 'bg-primary text-on-primary font-medium' : 'text-muted hover:text-ink'
                }`}
              >
                {g.name}
              </button>
              {sortedGroups.length > 1 && gIdx > 0 && (
                <button
                  type="button"
                  onClick={() => void moveGroup(gIdx, -1)}
                  className="px-0.5 text-muted hover:text-ink"
                  title="左移分组"
                >
                  ‹
                </button>
              )}
              {sortedGroups.length > 1 && gIdx < sortedGroups.length - 1 && (
                <button
                  type="button"
                  onClick={() => void moveGroup(gIdx, 1)}
                  className="px-0.5 text-muted hover:text-ink"
                  title="右移分组"
                >
                  ›
                </button>
              )}
              <button
                type="button"
                onClick={() => deleteGroup(g)}
                className="px-1 text-muted hover:text-tone-error"
                title="删除分组"
              >
                ×
              </button>
            </span>
          ))}
        </div>
      </div>

      {/* 设备列表 */}
      <div className="min-h-0 flex-1 overflow-y-auto divide-y divide-hairline-soft">
        {filtered.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-muted">暂无匹配的可见设备</div>
        ) : (
          filtered.map((d, dIdx) => {
            const active = selectedDeviceId === d.id
            return (
              <div
                key={d.id}
                className={`group flex flex-col gap-1 px-2.5 py-2 text-[12px] transition hover:bg-surface-strong/60 ${
                  active ? 'bg-primary/10' : ''
                }`}
              >
                <div className="flex items-center justify-between gap-1">
                  <button
                    type="button"
                    onClick={(e) => onConnect(d, mode, { forceDialog: e.altKey })}
                    className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                    title={`点击快速连接${mode === 'terminal' ? '终端' : '桌面'}（按住 Alt 打开配置）`}
                  >
                    <StatusDot tone={d.online ? 'ok' : 'neutral'} />
                    <span className="min-w-0 break-all font-medium text-ink" title={d.display_name}>{d.display_name}</span>
                    {d.identity.target_kind === 'subnet' && <Tag>子网</Tag>}
                  </button>
                  <button
                    type="button"
                    onClick={() => void toggleFavorite(d)}
                    className={`rounded p-0.5 ${d.favorite ? 'text-amber-500' : 'text-muted opacity-50 hover:opacity-100'}`}
                    title={d.favorite ? '取消收藏' : '收藏设备'}
                  >
                    <Star className={`h-3.5 w-3.5 ${d.favorite ? 'fill-current' : ''}`} />
                  </button>
                </div>
                <div className="flex items-center justify-between gap-1 text-[11px] text-muted">
                  <span className="truncate font-mono">{d.primary_ip || d.host_name}</span>
                  <span className="shrink-0 uppercase">{d.os || 'unknown'}</span>
                </div>
                <div className="flex flex-wrap items-center gap-1 pt-0.5 whitespace-nowrap [&>button]:shrink-0">
                  <button
                    type="button"
                    onClick={(e) => onConnect(d, 'terminal', { forceDialog: e.altKey })}
                    className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 text-[11px] text-body hover:bg-primary/15 hover:text-primary"
                    title="打开终端（按住 Alt 打开配置）"
                  >
                    <Terminal className="h-3 w-3" /> 终端
                  </button>
                  <button
                    type="button"
                    onClick={(e) => onConnect(d, 'desktop', { forceDialog: e.altKey })}
                    className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 text-[11px] text-body hover:bg-primary/15 hover:text-primary"
                    title="打开桌面（按住 Alt 打开配置）"
                  >
                    <Monitor className="h-3 w-3" /> 桌面
                  </button>
                  <button
                    type="button"
                    onClick={(e) => onConnect(d, 'files', { forceDialog: e.altKey })}
                    className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 text-[11px] text-body hover:bg-primary/15 hover:text-primary"
                    title="打开文件（按住 Alt 打开配置）"
                  >
                    <FolderOpen className="h-3 w-3" /> 文件
                  </button>
                  <div className="ml-auto flex shrink-0 items-center gap-0.5 opacity-0 transition group-hover:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100">
                    <button
                      type="button"
                      onClick={() => onConnect(d, mode, { forceDialog: true })}
                      className="rounded p-0.5 text-muted hover:text-ink"
                      title="展开连接参数向导"
                    >
                      <SlidersHorizontal className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      onClick={() => setProfileDeviceId(d.id)}
                      className="rounded p-0.5 text-muted hover:text-ink"
                      title="管理连接档案与凭据"
                    >
                      <KeyRound className="h-3 w-3" />
                    </button>
                    {section !== 'recent' && !query && (
                      <>
                        {dIdx > 0 && (
                          <button
                            type="button"
                            onClick={() => void moveDevice(dIdx, -1)}
                            className="rounded p-0.5 text-muted hover:text-ink"
                            title="上移排序"
                          >
                            <ArrowUp className="h-3 w-3" />
                          </button>
                        )}
                        {dIdx < filtered.length - 1 && (
                          <button
                            type="button"
                            onClick={() => void moveDevice(dIdx, 1)}
                            className="rounded p-0.5 text-muted hover:text-ink"
                            title="下移排序"
                          >
                            <ArrowDown className="h-3 w-3" />
                          </button>
                        )}
                      </>
                    )}
                    <button
                      type="button"
                      onClick={() => {
                        setEditingAlias(d)
                        setAliasDraft(d.alias || d.display_name)
                        setEditNotesDraft(d.notes || '')
                        setEditSubnetCidrDraft(d.subnet_cidr || '')
                        setEditOsDraft(d.os || '')
                      }}
                      className="rounded p-0.5 text-muted hover:text-ink"
                      title="设置显示别名"
                    >
                      <Pencil className="h-3 w-3" />
                    </button>
                    {sortedGroups.length > 0 && (
                      <button
                        type="button"
                        onClick={() => setAssignDevice(d)}
                        className="rounded p-0.5 text-muted hover:text-ink"
                        title="管理分组归属"
                      >
                        <Server className="h-3 w-3" />
                      </button>
                    )}
                    {d.saved && (
                      <button
                        type="button"
                        onClick={() =>
                          confirm({
                            title: `移除远程访问配置 · ${d.display_name}`,
                            description: '仅移除远程访问中的别名、档案与默认绑定，不会影响 Tailscale 节点或已纳管机器。',
                            confirmLabel: '移除配置',
                            danger: true,
                            onConfirm: async () => {
                              await raApi.deleteDevice(d.id)
                              onRefresh()
                            },
                          })
                        }
                        className="rounded p-0.5 text-muted hover:text-tone-error"
                        title="移除配置"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                </div>
              </div>
            )
          })
        )}
      </div>

      {/* 右侧拖拽调宽把手 */}
      <div
        onMouseDown={startResize}
        className="absolute right-0 top-0 bottom-0 w-1 cursor-col-resize hover:bg-primary/40"
        title="拖动调整设备面板宽度"
      />

      {/* 设备别名与子网目标编辑弹窗 */}
      <Dialog
        open={Boolean(editingAlias)}
        title={editingAlias?.identity.target_kind === 'subnet' ? `编辑子网目标 · ${editingAlias.primary_ip}` : `设置设备别名 · ${editingAlias?.host_name || ''}`}
        onClose={() => setEditingAlias(null)}
        footer={
          <>
            <button type="button" onClick={() => setEditingAlias(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void saveAlias()} className="ui-btn ui-btn-primary">
              保存
            </button>
          </>
        }
      >
        <div className="space-y-2.5 text-xs">
          <div>
            <label className="mb-1 block text-muted">显示别名</label>
            <input
              value={aliasDraft}
              onChange={(e) => setAliasDraft(e.target.value)}
              placeholder="输入易于辨识的显示名称"
              className="ui-input w-full"
              autoFocus
            />
          </div>
          {editingAlias?.identity.target_kind === 'subnet' && (
            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="mb-1 block text-muted">所属子网 CIDR</label>
                <input
                  value={editSubnetCidrDraft}
                  onChange={(e) => setEditSubnetCidrDraft(e.target.value)}
                  placeholder="例如 10.10.0.0/24"
                  className="ui-input w-full font-mono"
                />
              </div>
              <div>
                <label className="mb-1 block text-muted">系统类型提示</label>
                <select value={editOsDraft} onChange={(e) => setEditOsDraft(e.target.value)} className="ui-input w-full">
                  <option value="linux">Linux</option>
                  <option value="windows">Windows</option>
                  <option value="macos">macOS</option>
                </select>
              </div>
            </div>
          )}
          <div>
            <label className="mb-1 block text-muted">备注（可选）</label>
            <input
              value={editNotesDraft}
              onChange={(e) => setEditNotesDraft(e.target.value)}
              placeholder="用途或环境备注"
              className="ui-input w-full"
            />
          </div>
        </div>
      </Dialog>

      {/* 新建分组弹窗 */}
      <Dialog
        open={groupDialogOpen}
        title="新建设备分组"
        onClose={() => setGroupDialogOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setGroupDialogOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void createGroup()} className="ui-btn ui-btn-primary">
              创建分组
            </button>
          </>
        }
      >
        <input
          value={groupName}
          onChange={(e) => setGroupName(e.target.value)}
          placeholder="例如：生产集群、家中桌面、实验室"
          className="ui-input w-full"
          autoFocus
        />
      </Dialog>

      {/* 分配分组（多组归属） */}
      <Dialog
        open={Boolean(assignDevice)}
        title={`分组归属 · ${assignDevice?.display_name || ''}`}
        description="一台设备可同时归属多个自定义分组。"
        onClose={() => setAssignDevice(null)}
      >
        <div className="space-y-1.5">
          {groups.map((g) => {
            const checked = Boolean(assignDevice?.group_ids?.includes(g.id))
            return (
              <label key={g.id} className="flex cursor-pointer items-center gap-2 rounded-lg border border-hairline-soft px-3 py-2 text-[13px]">
                <input
                  type="checkbox"
                  checked={checked}
                  onChange={() => assignDevice && void toggleGroupMember(assignDevice, g.id)}
                />
                <span>{g.name}</span>
              </label>
            )
          })}
        </div>
      </Dialog>

      {/* 连接档案管理弹窗 */}
      <ProfileManagerDialog
        open={Boolean(profileDevice)}
        device={profileDevice}
        onClose={() => setProfileDeviceId(null)}
        onChanged={onRefresh}
      />

      {/* 添加授权子网目标 */}
      <Dialog
        open={subnetOpen}
        title="添加授权子网目标"
        description="手动录入的子网 IP 必须落在当前组网已批准且可用的子网路由中。"
        onClose={() => setSubnetOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setSubnetOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void addSubnet()} className="ui-btn ui-btn-primary">
              添加目标
            </button>
          </>
        }
      >
        <div className="space-y-3 text-[13px]">
          <div>
            <label className="mb-1 block text-xs text-muted">子网 IP 地址</label>
            <input value={subnetAddr} onChange={(e) => setSubnetAddr(e.target.value)} placeholder="例如 192.168.10.20" className="ui-input w-full font-mono" />
          </div>
          <div>
            <label className="mb-1 block text-xs text-muted">显示名称</label>
            <input value={subnetAlias} onChange={(e) => setSubnetAlias(e.target.value)} placeholder="例如 内网 NAS" className="ui-input w-full" />
          </div>
          <div>
            <label className="mb-1 block text-xs text-muted">目标系统</label>
            <select value={subnetOS} onChange={(e) => setSubnetOS(e.target.value)} className="ui-input w-full">
              <option value="linux">Linux</option>
              <option value="windows">Windows</option>
              <option value="darwin">macOS</option>
            </select>
          </div>
        </div>
      </Dialog>
    </div>
  )
}

export { Clock }
