import { useCallback, useEffect, useState } from 'react'
import {
  CheckCircle2,
  Clock,
  KeyRound,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Route,
  Save,
  Server,
  Shield,
  Tag as TagIcon,
  Trash2,
  UserPlus,
  Users,
  Wand2,
} from 'lucide-react'
import { api, formatTime } from '../../api'
import { useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import type { Host } from '../../types'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatusDot, Tag } from '../../ui/kit'
import { CopyText } from '@workbench-modules/frp/ConnectGuide'
import { Modal } from '@workbench-modules/frp/FrpPages'

export interface ControlProfile {
  id: string
  name: string
  server_url: string
  headscale_host_id?: string
  default_user?: string
  has_api_key?: boolean
}

interface HSNode {
  id: string
  name: string
  given_name: string
  user: string
  user_id?: string
  ip_addresses: string[]
  online: boolean
  last_seen?: string
  expiry?: string
  forced_tags?: string[]
  valid_tags?: string[]
  available_routes?: string[]
  approved_routes?: string[]
}

interface HSRoute {
  id: string
  node_id: string
  node_name: string
  prefix: string
  advertised: boolean
  enabled: boolean
  is_primary: boolean
}

interface HSUser {
  id: string
  name: string
  created_at?: string
}

interface HSPreAuthKey {
  id: string
  key?: string
  user: string
  reusable: boolean
  ephemeral: boolean
  used: boolean
  expiration?: string
  created_at?: string
  acl_tags?: string[]
}

interface HSOverview {
  channel: 'rest' | 'cli'
  can_mint: boolean
  profile?: ControlProfile
  nodes: HSNode[]
  routes: HSRoute[]
  users: HSUser[]
}

type SubTab = 'nodes' | 'users' | 'policy' | 'profiles'

export function HeadscalePanel({ active }: { active: boolean }) {
  const { notify, confirm } = useShell()
  const [profiles, setProfiles] = useState<ControlProfile[]>([])
  const [selectedId, setSelectedId] = useState('')
  const [subTab, setSubTab] = useState<SubTab>('nodes')
  const [ov, setOv] = useState<HSOverview | null>(null)
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState('')
  const [hosts, setHosts] = useState<Host[]>([])
  const [editingProfile, setEditingProfile] = useState<Partial<ControlProfile> | null>(null)
  const [minting, setMinting] = useState(false)

  // Node action modals
  const [renameNode, setRenameNode] = useState<HSNode | null>(null)
  const [renameVal, setRenameVal] = useState('')
  const [tagsNode, setTagsNode] = useState<HSNode | null>(null)
  const [tagsVal, setTagsVal] = useState('')
  const [busyKey, setBusyKey] = useState('')

  // Users & PreAuthKeys
  const [newUserName, setNewUserName] = useState('')
  const [pakUser, setPakUser] = useState('')
  const [paks, setPaks] = useState<HSPreAuthKey[]>([])
  const [pakLoading, setPakLoading] = useState(false)
  const [pakForm, setPakForm] = useState({ reusable: true, ephemeral: false, expiration: '168h', tags: '' })
  const [createdKey, setCreatedKey] = useState<HSPreAuthKey | null>(null)

  // Policy
  const [policyText, setPolicyText] = useState('')
  const [policyLoading, setPolicyLoading] = useState(false)
  const [policyErr, setPolicyErr] = useState('')

  const loadProfiles = useCallback(async () => {
    try {
      const r = await api<{ profiles: ControlProfile[] }>('/api/network/profiles')
      const list = r.profiles || []
      setProfiles(list)
      setSelectedId((prev) => {
        if (prev && list.some((p) => p.id === prev)) return prev
        const preferred = list.find((p) => p.has_api_key || p.headscale_host_id) || list[0]
        return preferred?.id || ''
      })
    } catch {
      /* ignore */
    }
  }, [])

  const loadOverview = useCallback(
    async (pid?: string) => {
      const target = pid ?? selectedId
      setLoading(true)
      setErr('')
      try {
        const qs = target ? `?profile_id=${encodeURIComponent(target)}` : ''
        const r = await api<HSOverview>(`/api/headscale/overview${qs}`)
        setOv(r)
        if (r.users?.length && !pakUser) {
          setPakUser(r.users[0].name)
        }
      } catch (e: any) {
        setOv(null)
        setErr(e.message)
      } finally {
        setLoading(false)
      }
    },
    [selectedId, pakUser],
  )

  useEffect(() => {
    if (!active) return
    loadProfiles()
    api<Host[]>('/api/hosts')
      .then((h) => setHosts(h || []))
      .catch(() => {})
  }, [active, loadProfiles])

  useEffect(() => {
    if (!active) return
    if (profiles.length > 0 || selectedId) {
      loadOverview(selectedId)
    }
  }, [active, selectedId, profiles.length, loadOverview])

  useLiveEvent(
    useCallback(
      (msg) => {
        if (active && msg.type === 'tailscale.changed') {
          loadProfiles()
        }
      },
      [active, loadProfiles],
    ),
  )

  const loadPAKs = useCallback(
    async (userName: string) => {
      if (!userName) return
      setPakLoading(true)
      try {
        const uObj = ov?.users.find((u) => u.name === userName)
        const qs = new URLSearchParams()
        if (selectedId) qs.set('profile_id', selectedId)
        qs.set('user', userName)
        if (uObj?.id) qs.set('user_id', uObj.id)
        const r = await api<{ keys: HSPreAuthKey[] }>(`/api/headscale/preauthkeys?${qs.toString()}`)
        setPaks(r.keys || [])
      } catch (e: any) {
        notify(e.message, true)
      } finally {
        setPakLoading(false)
      }
    },
    [ov?.users, selectedId, notify],
  )

  useEffect(() => {
    if (active && subTab === 'users' && pakUser && ov) {
      loadPAKs(pakUser)
    }
  }, [active, subTab, pakUser, ov, loadPAKs])

  const loadPolicy = useCallback(async () => {
    setPolicyLoading(true)
    setPolicyErr('')
    try {
      const qs = selectedId ? `?profile_id=${encodeURIComponent(selectedId)}` : ''
      const r = await api<{ policy: string }>(`/api/headscale/policy${qs}`)
      setPolicyText(r.policy || '')
    } catch (e: any) {
      setPolicyErr(e.message)
    } finally {
      setPolicyLoading(false)
    }
  }, [selectedId])

  useEffect(() => {
    if (active && subTab === 'policy' && ov) {
      loadPolicy()
    }
  }, [active, subTab, ov, loadPolicy])

  const mintKey = async () => {
    setMinting(true)
    try {
      await api('/api/headscale/mint-apikey', {
        method: 'POST',
        body: JSON.stringify({ profile_id: selectedId, expiration: '365d' }),
      })
      notify('已通过 SSH 自动签发并保存 Headscale API Key，现已切换至 REST API 高速通道')
      await loadProfiles()
      await loadOverview(selectedId)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setMinting(false)
    }
  }

  const toggleRoute = async (rt: HSRoute) => {
    const key = `route:${rt.id}`
    setBusyKey(key)
    try {
      await api('/api/headscale/routes/toggle', {
        method: 'POST',
        body: JSON.stringify({
          profile_id: selectedId,
          route_id: rt.id,
          node_id: rt.node_id,
          prefix: rt.prefix,
          enable: !rt.enabled,
        }),
      })
      notify(rt.enabled ? `已禁用路由 ${rt.prefix}` : `已批准路由 ${rt.prefix}`)
      await loadOverview(selectedId)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const submitRename = async () => {
    if (!renameNode || !renameVal.trim()) return
    setBusyKey(`rename:${renameNode.id}`)
    try {
      await api(`/api/headscale/nodes/${encodeURIComponent(renameNode.id)}/rename`, {
        method: 'POST',
        body: JSON.stringify({ profile_id: selectedId, name: renameVal.trim() }),
      })
      notify('节点名称已更新')
      setRenameNode(null)
      await loadOverview(selectedId)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const submitTags = async () => {
    if (!tagsNode) return
    setBusyKey(`tags:${tagsNode.id}`)
    try {
      const tags = tagsVal
        .split(/[,，\s]+/)
        .map((s) => s.trim())
        .filter(Boolean)
      await api(`/api/headscale/nodes/${encodeURIComponent(tagsNode.id)}/tags`, {
        method: 'POST',
        body: JSON.stringify({ profile_id: selectedId, tags }),
      })
      notify('节点标签已更新')
      setTagsNode(null)
      await loadOverview(selectedId)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const expireNode = (n: HSNode) =>
    confirm({
      title: `使节点 ${n.given_name || n.name} 立即过期`,
      description: '节点将被迫重新认证，确认继续？',
      confirmLabel: '强制过期',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/headscale/nodes/${encodeURIComponent(n.id)}/expire`, {
            method: 'POST',
            body: JSON.stringify({ profile_id: selectedId }),
          })
          notify('节点已过期')
          await loadOverview(selectedId)
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })

  const deleteNode = (n: HSNode) =>
    confirm({
      title: `删除节点 ${n.given_name || n.name}`,
      description: '从 Headscale 控制面彻底移除该节点记录（常用于清理离线孤儿节点）。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          const qs = selectedId ? `?profile_id=${encodeURIComponent(selectedId)}` : ''
          await api(`/api/headscale/nodes/${encodeURIComponent(n.id)}${qs}`, { method: 'DELETE' })
          notify('已删除节点')
          await loadOverview(selectedId)
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })

  const createUser = async () => {
    if (!newUserName.trim()) return
    setBusyKey('create-user')
    try {
      await api('/api/headscale/users', {
        method: 'POST',
        body: JSON.stringify({ profile_id: selectedId, name: newUserName.trim() }),
      })
      notify(`已创建用户 ${newUserName.trim()}`)
      setNewUserName('')
      await loadOverview(selectedId)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const createPAK = async () => {
    if (!pakUser) return
    setBusyKey('create-pak')
    try {
      const uObj = ov?.users.find((u) => u.name === pakUser)
      const r = await api<{ key: HSPreAuthKey }>('/api/headscale/preauthkeys', {
        method: 'POST',
        body: JSON.stringify({
          profile_id: selectedId,
          user: pakUser,
          user_id: uObj?.id || '',
          reusable: pakForm.reusable,
          ephemeral: pakForm.ephemeral,
          expiration: pakForm.expiration,
          acl_tags: pakForm.tags
            .split(/[,，\s]+/)
            .map((s) => s.trim())
            .filter(Boolean),
        }),
      })
      setCreatedKey(r.key)
      notify('已生成预授权密钥')
      await loadPAKs(pakUser)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const savePolicy = async () => {
    setBusyKey('save-policy')
    setPolicyErr('')
    try {
      await api('/api/headscale/policy', {
        method: 'PUT',
        body: JSON.stringify({ profile_id: selectedId, policy: policyText }),
      })
      notify('ACL 策略已保存并生效')
    } catch (e: any) {
      setPolicyErr(e.message)
      notify(e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  const activeProfile = profiles.find((p) => p.id === selectedId) || ov?.profile
  const pendingRoutes = (ov?.routes || []).filter((r) => !r.enabled)

  return (
    <Page>
      <PageHeader
        title="Headscale 控制面"
        description="支持 REST API（高速、免 SSH）与托管主机 CLI 自动回退；控制服务器目录按 URL 跨设备合并，互不覆盖。"
        meta={
          ov && (
            <>
              <Pill tone={ov.channel === 'rest' ? 'ok' : 'info'} dot>
                {ov.channel === 'rest' ? 'REST API 通道' : 'SSH / CLI 回退通道'}
              </Pill>
              <span>{ov.nodes.length} 节点</span>
              <span>{ov.routes.length} 路由</span>
              <span>{ov.users.length} 用户</span>
            </>
          )
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {profiles.length > 0 && (
              <select value={selectedId} onChange={(e) => setSelectedId(e.target.value)} className="ui-select-sm max-w-[220px]">
                {profiles.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name ? `${p.name} (${p.server_url})` : p.server_url}
                  </option>
                ))}
              </select>
            )}
            {ov?.channel === 'cli' && ov.can_mint && (
              <button type="button" disabled={minting} onClick={mintKey} className="ui-btn ui-btn-primary">
                {minting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Wand2 className="h-3.5 w-3.5" />} 一键签发 API Key
              </button>
            )}
            <button type="button" onClick={() => setEditingProfile({})} className="ui-btn">
              <Plus className="h-3.5 w-3.5" /> 添加控制面
            </button>
            <button type="button" disabled={loading} onClick={() => loadOverview(selectedId)} className="ui-btn">
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
            </button>
          </div>
        }
      />

      <Segmented
        value={subTab}
        onChange={setSubTab}
        options={[
          { value: 'nodes', label: `节点与路由审批${pendingRoutes.length > 0 ? ` (${pendingRoutes.length} 待批)` : ''}` },
          { value: 'users', label: '用户与预授权密钥' },
          { value: 'policy', label: 'ACL 策略' },
          { value: 'profiles', label: `控制面目录 (${profiles.length})` },
        ]}
      />

      {subTab !== 'profiles' && err && !ov && (
        <EmptyState
          icon={Shield}
          title="尚未连接到 Headscale 控制面"
          description={err}
          action={
            <div className="flex flex-wrap justify-center gap-2">
              <button type="button" onClick={() => setEditingProfile(activeProfile || {})} className="ui-btn ui-btn-primary">
                <Plus className="h-3.5 w-3.5" /> 配置控制面 / API Key
              </button>
              <button type="button" onClick={() => loadOverview(selectedId)} className="ui-btn">
                <RefreshCw className="h-3.5 w-3.5" /> 重试
              </button>
            </div>
          }
        />
      )}

      {subTab !== 'profiles' && loading && !ov && (
        <div className="flex items-center justify-center py-16">
          <Loader2 className="h-5 w-5 animate-spin text-muted" />
        </div>
      )}

      {/* SubTab 1: Nodes & Route Approval */}
      {subTab === 'nodes' && ov && (
        <div className="space-y-4">
          {ov.routes.length > 0 && (
            <Card title="子网路由与出口节点审批" description="在此批准客户端宣告的网段（如 192.168.1.0/24）或出口路由（0.0.0.0/0、::/0）" flush>
              <div className="overflow-x-auto">
                <table className="ui-table min-w-[640px]">
                  <thead>
                    <tr>
                      <th>节点</th>
                      <th>路由前缀</th>
                      <th>类型</th>
                      <th>状态</th>
                      <th className="text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {ov.routes.map((rt) => {
                      const isExit = rt.prefix === '0.0.0.0/0' || rt.prefix === '::/0'
                      return (
                        <tr key={rt.id}>
                          <td className="font-medium text-ink">{rt.node_name || `#${rt.node_id}`}</td>
                          <td className="font-mono text-[12px]">{rt.prefix}</td>
                          <td>
                            <Tag>{isExit ? '出口节点' : '子网路由'}</Tag>
                          </td>
                          <td>
                            <Pill tone={rt.enabled ? 'ok' : 'warn'} dot>
                              {rt.enabled ? '已批准' : '待审批'}
                            </Pill>
                          </td>
                          <td className="text-right">
                            <button
                              type="button"
                              disabled={busyKey === `route:${rt.id}`}
                              onClick={() => toggleRoute(rt)}
                              className={`ui-btn h-7 px-2.5 text-[12px] ${rt.enabled ? '' : 'ui-btn-primary'}`}
                            >
                              {busyKey === `route:${rt.id}` ? <Loader2 className="h-3 w-3 animate-spin" /> : rt.enabled ? '禁用' : '批准'}
                            </button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </Card>
          )}

          <Card title="控制面节点" description="管理 Headscale 注册的全部设备：改名、打标签、强制过期与清理离线孤儿节点" flush>
            <div className="overflow-x-auto">
              <table className="ui-table min-w-[760px]">
                <thead>
                  <tr>
                    <th>节点</th>
                    <th>所属用户</th>
                    <th>IP 地址</th>
                    <th>标签</th>
                    <th className="text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {ov.nodes.map((n) => (
                    <tr key={n.id}>
                      <td>
                        <div className="flex items-center gap-2">
                          <StatusDot tone={n.online ? 'ok' : 'neutral'} />
                          <span className="font-medium text-ink">{n.given_name || n.name}</span>
                          {n.given_name && n.name && n.given_name !== n.name && <span className="text-[11px] text-muted">({n.name})</span>}
                        </div>
                        {!n.online && n.last_seen && <div className="ml-4 text-[11px] text-muted">最后在线 {formatTime(n.last_seen)}</div>}
                      </td>
                      <td className="font-mono text-[12px] text-muted">{n.user || '—'}</td>
                      <td className="font-mono text-[12px]">
                        {n.ip_addresses?.[0] ? (
                          <span className="inline-flex items-center gap-1">
                            {n.ip_addresses[0]} <CopyText text={n.ip_addresses[0]} />
                          </span>
                        ) : (
                          '—'
                        )}
                      </td>
                      <td>
                        <div className="flex flex-wrap gap-1">
                          {(n.forced_tags || []).map((t) => (
                            <Tag key={t} mono>
                              {t}
                            </Tag>
                          ))}
                          {(!n.forced_tags || n.forced_tags.length === 0) && <span className="text-[11px] text-muted">—</span>}
                        </div>
                      </td>
                      <td>
                        <div className="flex justify-end gap-1">
                          <button
                            type="button"
                            onClick={() => {
                              setRenameNode(n)
                              setRenameVal(n.given_name || n.name)
                            }}
                            className="ui-icon-btn h-7 w-7"
                            title="重命名"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setTagsNode(n)
                              setTagsVal((n.forced_tags || []).join(', '))
                            }}
                            className="ui-icon-btn h-7 w-7"
                            title="设置标签"
                          >
                            <TagIcon className="h-3.5 w-3.5" />
                          </button>
                          <button type="button" onClick={() => expireNode(n)} className="ui-icon-btn h-7 w-7" title="强制过期">
                            <Clock className="h-3.5 w-3.5" />
                          </button>
                          <button type="button" onClick={() => deleteNode(n)} className="ui-icon-btn h-7 w-7 text-tone-error" title="删除节点">
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                  {ov.nodes.length === 0 && (
                    <tr>
                      <td colSpan={5} className="px-4 py-8 text-center text-muted">
                        暂无已注册节点
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </Card>
        </div>
      )}

      {/* SubTab 2: Users & PreAuthKeys */}
      {subTab === 'users' && ov && (
        <div className="grid gap-4 lg:grid-cols-2">
          <Card title="Headscale 用户" description="节点按用户归属隔离">
            <div className="space-y-3">
              <div className="flex gap-2">
                <input
                  value={newUserName}
                  onChange={(e) => setNewUserName(e.target.value)}
                  placeholder="新用户名（小写字母开头，如 default）"
                  className="ui-input-sm flex-1 font-mono"
                />
                <button type="button" disabled={busyKey === 'create-user' || !newUserName.trim()} onClick={createUser} className="ui-btn ui-btn-primary h-[30px] shrink-0">
                  <UserPlus className="h-3.5 w-3.5" /> 新建
                </button>
              </div>
              <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft">
                {ov.users.map((u) => (
                  <div
                    key={u.id || u.name}
                    onClick={() => setPakUser(u.name)}
                    className={`flex cursor-pointer items-center justify-between px-3 py-2 text-xs transition ${
                      pakUser === u.name ? 'bg-primary/10 text-ink' : 'hover:bg-surface'
                    }`}
                  >
                    <div className="flex items-center gap-2">
                      <Users className="h-3.5 w-3.5 text-muted" />
                      <span className="font-mono font-medium">{u.name}</span>
                      {u.id && <span className="text-[11px] text-muted">#{u.id}</span>}
                    </div>
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        confirm({
                          title: `删除用户 ${u.name}`,
                          description: '仅在用户下无节点时可删除。',
                          confirmLabel: '删除',
                          danger: true,
                          onConfirm: async () => {
                            try {
                              const qs = new URLSearchParams()
                              if (selectedId) qs.set('profile_id', selectedId)
                              qs.set('name', u.name)
                              await api(`/api/headscale/users/${encodeURIComponent(u.id || u.name)}?${qs.toString()}`, { method: 'DELETE' })
                              notify('已删除用户')
                              await loadOverview(selectedId)
                            } catch (err: any) {
                              notify(err.message, true)
                            }
                          },
                        })
                      }}
                      className="ui-icon-btn h-6 w-6 text-tone-error"
                      title="删除用户"
                    >
                      <Trash2 className="h-3 w-3" />
                    </button>
                  </div>
                ))}
                {ov.users.length === 0 && <div className="p-4 text-center text-xs text-muted">暂无用户</div>}
              </div>
            </div>
          </Card>

          <Card title={`预授权密钥 · ${pakUser || '未选用户'}`} description="生成密钥供新设备或服务器一键免交互入网">
            <div className="space-y-3">
              <div className="grid grid-cols-2 gap-2 text-xs">
                <label className="flex items-center gap-2">
                  <input type="checkbox" checked={pakForm.reusable} onChange={(e) => setPakForm((f) => ({ ...f, reusable: e.target.checked }))} />
                  可复用（reusable）
                </label>
                <label className="flex items-center gap-2">
                  <input type="checkbox" checked={pakForm.ephemeral} onChange={(e) => setPakForm((f) => ({ ...f, ephemeral: e.target.checked }))} />
                  临时节点（ephemeral）
                </label>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <select value={pakForm.expiration} onChange={(e) => setPakForm((f) => ({ ...f, expiration: e.target.value }))} className="ui-select-sm">
                  <option value="1h">1 小时</option>
                  <option value="24h">24 小时</option>
                  <option value="168h">7 天</option>
                  <option value="720h">30 天</option>
                  <option value="2160h">90 天</option>
                </select>
                <input
                  value={pakForm.tags}
                  onChange={(e) => setPakForm((f) => ({ ...f, tags: e.target.value }))}
                  placeholder="可选 Tags（如 tag:server）"
                  className="ui-input-sm font-mono"
                />
              </div>
              <button type="button" disabled={!pakUser || busyKey === 'create-pak'} onClick={createPAK} className="ui-btn ui-btn-primary w-full">
                {busyKey === 'create-pak' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />} 生成预授权密钥
              </button>

              {createdKey?.key && (
                <div className="space-y-2 rounded-lg border border-tone-ok/30 bg-tone-ok-soft/40 p-3 text-xs">
                  <div className="flex items-center justify-between font-medium text-tone-ok">
                    <span className="inline-flex items-center gap-1">
                      <CheckCircle2 className="h-3.5 w-3.5" /> 新密钥已生成（请及时复制）
                    </span>
                    <CopyText text={createdKey.key} label="复制密钥" />
                  </div>
                  <div className="break-all rounded bg-canvas/80 p-2 font-mono text-[11px]">{createdKey.key}</div>
                  {activeProfile?.server_url && (
                    <div className="space-y-1">
                      <div className="flex items-center justify-between text-[11px] text-muted">
                        <span>一键入网命令</span>
                        <CopyText
                          text={`tailscale up --login-server=${activeProfile.server_url} --authkey=${createdKey.key}`}
                          label="复制命令"
                        />
                      </div>
                      <pre className="overflow-x-auto rounded bg-canvas/80 p-2 font-mono text-[11px]">
                        {`tailscale up --login-server=${activeProfile.server_url} --authkey=${createdKey.key}`}
                      </pre>
                    </div>
                  )}
                </div>
              )}

              <div className="space-y-1.5">
                <div className="text-[11px] font-medium text-muted">已有密钥</div>
                {pakLoading ? (
                  <Loader2 className="h-4 w-4 animate-spin text-muted" />
                ) : (
                  <div className="max-h-60 divide-y divide-hairline-soft overflow-y-auto rounded-lg border border-hairline-soft text-[11.5px]">
                    {paks.map((k) => (
                      <div key={k.id || k.key} className="flex items-center justify-between gap-2 px-3 py-2">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate font-mono text-body">{k.key ? `${k.key.slice(0, 12)}…` : `#${k.id}`}</span>
                            {k.reusable && <Tag>可复用</Tag>}
                            {k.ephemeral && <Tag>临时</Tag>}
                            {k.used && <Tag>已用</Tag>}
                          </div>
                          {k.expiration && <div className="text-[11px] text-muted">过期：{formatTime(k.expiration)}</div>}
                        </div>
                        {k.key && (
                          <button
                            type="button"
                            onClick={async () => {
                              try {
                                await api('/api/headscale/preauthkeys/expire', {
                                  method: 'POST',
                                  body: JSON.stringify({ profile_id: selectedId, user: pakUser, key: k.key }),
                                })
                                notify('密钥已作废')
                                loadPAKs(pakUser)
                              } catch (e: any) {
                                notify(e.message, true)
                              }
                            }}
                            className="ui-btn h-6 px-2 text-[11px]"
                          >
                            作废
                          </button>
                        )}
                      </div>
                    ))}
                    {paks.length === 0 && <div className="p-3 text-center text-muted">该用户暂无预授权密钥</div>}
                  </div>
                )}
              </div>
            </div>
          </Card>
        </div>
      )}

      {/* SubTab 3: ACL Policy */}
      {subTab === 'policy' && ov && (
        <Card
          title="ACL 访问控制策略（HuJSON）"
          description="REST 通道下可直接在线保存（要求 Headscale 配置 policy.mode: database）；保存前由 Headscale 服务端校验语法。"
          actions={
            <div className="flex gap-2">
              <button type="button" disabled={policyLoading} onClick={loadPolicy} className="ui-btn">
                <RefreshCw className={`h-3.5 w-3.5 ${policyLoading ? 'animate-spin' : ''}`} /> 重新读取
              </button>
              <button type="button" disabled={busyKey === 'save-policy' || !policyText.trim()} onClick={savePolicy} className="ui-btn ui-btn-primary">
                {busyKey === 'save-policy' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存策略
              </button>
            </div>
          }
        >
          {policyErr && <Notice tone="error">{policyErr}</Notice>}
          <textarea
            value={policyText}
            onChange={(e) => setPolicyText(e.target.value)}
            rows={18}
            spellCheck={false}
            placeholder={'{\n  "acls": [\n    { "action": "accept", "src": ["*"], "dst": ["*:*"] }\n  ]\n}'}
            className="ui-textarea mt-2 w-full font-mono text-[12px] leading-relaxed"
          />
        </Card>
      )}

      {/* SubTab 4: Synced Control Profiles Directory */}
      {subTab === 'profiles' && (
        <Card
          title="共享控制服务器目录（按 URL 合并同步）"
          description="每台设备可独立添加公司/个人 Headscale；同步时按服务器地址去重合并，不会覆盖其他设备的本机激活项或本机运行态。API Key 受「同步凭据」开关保护。"
          actions={
            <button type="button" onClick={() => setEditingProfile({})} className="ui-btn ui-btn-primary">
              <Plus className="h-3.5 w-3.5" /> 新增控制服务器
            </button>
          }
        >
          {profiles.length === 0 ? (
            <EmptyState
              icon={Server}
              title="还没有控制服务器记录"
              description="通过部署模块一键安装 Headscale 会自动登记到这里，也可以手动添加外部 Headscale 地址与 API Key。"
              action={
                <button type="button" onClick={() => setEditingProfile({})} className="ui-btn ui-btn-primary">
                  <Plus className="h-3.5 w-3.5" /> 新增控制服务器
                </button>
              }
            />
          ) : (
            <div className="divide-y divide-hairline-soft">
              {profiles.map((p) => {
                const h = hosts.find((x) => x.id === p.headscale_host_id)
                return (
                  <div key={p.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium text-ink">{p.name || p.server_url}</span>
                        {p.has_api_key ? <Pill tone="ok">已配 API Key</Pill> : <Tag>未配 API Key</Tag>}
                        {h && (
                          <Tag>
                            <Server className="h-3 w-3" /> {h.name}
                          </Tag>
                        )}
                        {p.default_user && <Tag mono>用户: {p.default_user}</Tag>}
                      </div>
                      <div className="mt-0.5 font-mono text-[12px] text-muted">{p.server_url}</div>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => {
                          setSelectedId(p.id)
                          setSubTab('nodes')
                        }}
                        className="ui-btn h-7 px-2.5 text-[12px]"
                      >
                        <Route className="h-3.5 w-3.5" /> 管理
                      </button>
                      <button type="button" onClick={() => setEditingProfile(p)} className="ui-icon-btn h-7 w-7" title="编辑">
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          confirm({
                            title: `删除控制面 ${p.name || p.server_url}`,
                            description: '仅从目录移除记录，不影响远端 Headscale 与当前机器的 Tailscale 连接。',
                            confirmLabel: '删除',
                            danger: true,
                            onConfirm: async () => {
                              await api(`/api/network/profiles/${encodeURIComponent(p.id)}`, { method: 'DELETE' })
                              notify('已移除控制服务器')
                              loadProfiles()
                            },
                          })
                        }
                        className="ui-icon-btn h-7 w-7 text-tone-error"
                        title="删除"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </Card>
      )}

      {/* Edit Control Profile Modal */}
      {editingProfile && (
        <ProfileEditorModal
          initial={editingProfile}
          hosts={hosts}
          onClose={() => setEditingProfile(null)}
          onSaved={async (saved) => {
            setEditingProfile(null)
            await loadProfiles()
            if (saved?.id) setSelectedId(saved.id)
          }}
        />
      )}

      {/* Rename Node Modal */}
      {renameNode && (
        <Modal title={`重命名节点 · ${renameNode.given_name || renameNode.name}`} onClose={() => setRenameNode(null)}>
          <div className="space-y-3">
            <input value={renameVal} onChange={(e) => setRenameVal(e.target.value)} className="ui-input font-mono" placeholder="输入新的节点名称" />
            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setRenameNode(null)} className="ui-btn">
                取消
              </button>
              <button type="button" disabled={busyKey.startsWith('rename:')} onClick={submitRename} className="ui-btn ui-btn-primary">
                保存
              </button>
            </div>
          </div>
        </Modal>
      )}

      {/* Tags Modal */}
      {tagsNode && (
        <Modal title={`设置标签 · ${tagsNode.given_name || tagsNode.name}`} onClose={() => setTagsNode(null)}>
          <div className="space-y-3">
            <input
              value={tagsVal}
              onChange={(e) => setTagsVal(e.target.value)}
              className="ui-input font-mono"
              placeholder="多个标签用逗号分隔，例如 tag:server, tag:prod"
            />
            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setTagsNode(null)} className="ui-btn">
                取消
              </button>
              <button type="button" disabled={busyKey.startsWith('tags:')} onClick={submitTags} className="ui-btn ui-btn-primary">
                保存
              </button>
            </div>
          </div>
        </Modal>
      )}
    </Page>
  )
}

function ProfileEditorModal({
  initial,
  hosts,
  onClose,
  onSaved,
}: {
  initial: Partial<ControlProfile>
  hosts: Host[]
  onClose: () => void
  onSaved: (p?: ControlProfile) => void
}) {
  const { notify } = useShell()
  const [name, setName] = useState(initial.name || '')
  const [serverUrl, setServerUrl] = useState(initial.server_url || '')
  const [hostId, setHostId] = useState(initial.headscale_host_id || '')
  const [defaultUser, setDefaultUser] = useState(initial.default_user || '')
  const [apiKey, setApiKey] = useState('')
  const [clearKey, setClearKey] = useState(false)
  const [saving, setSaving] = useState(false)

  const submit = async () => {
    if (!serverUrl.trim()) {
      notify('请填写控制服务器 URL', true)
      return
    }
    setSaving(true)
    try {
      const r = await api<{ profile: ControlProfile }>('/api/network/profiles', {
        method: 'POST',
        body: JSON.stringify({
          name: name.trim(),
          server_url: serverUrl.trim(),
          headscale_host_id: hostId,
          default_user: defaultUser.trim(),
          api_key: apiKey.trim(),
          clear_api_key: clearKey,
        }),
      })
      notify('控制服务器已保存')
      onSaved(r.profile)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal title={initial.id ? '编辑控制服务器' : '添加控制服务器'} onClose={onClose}>
      <div className="space-y-3">
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">名称（可选）</label>
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="如 个人 Headscale / 公司集群" className="ui-input" />
        </div>
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">控制服务器地址 *</label>
          <input value={serverUrl} onChange={(e) => setServerUrl(e.target.value)} placeholder="https://hs.example.com" className="ui-input font-mono" />
        </div>
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">关联托管主机（可选，用于 SSH 回退与一键签发 API Key）</label>
          <select value={hostId} onChange={(e) => setHostId(e.target.value)} className="ui-select">
            <option value="">不关联（纯外部 Headscale，仅用 API Key）</option>
            {hosts.map((h) => (
              <option key={h.id} value={h.id}>
                {h.name} ({h.host})
              </option>
            ))}
          </select>
        </div>
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">默认用户（可选）</label>
          <input value={defaultUser} onChange={(e) => setDefaultUser(e.target.value)} placeholder="例如 default" className="ui-input font-mono" />
        </div>
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">
            Headscale API Key（可选{initial.has_api_key ? '，留空保持现有密钥' : ''}）
          </label>
          <input
            type="password"
            value={apiKey}
            onChange={(e) => {
              setApiKey(e.target.value)
              if (e.target.value) setClearKey(false)
            }}
            placeholder={initial.has_api_key ? '••••••••（已保存）' : '在 Headscale 上运行 headscale apikeys create 获取'}
            className="ui-input font-mono"
          />
          {initial.has_api_key && (
            <label className="mt-1.5 flex items-center gap-1.5 text-[11px] text-muted">
              <input type="checkbox" checked={clearKey} onChange={(e) => setClearKey(e.target.checked)} />
              清除已保存的 API Key
            </label>
          )}
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={saving} onClick={submit} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 保存
          </button>
        </div>
      </div>
    </Modal>
  )
}
