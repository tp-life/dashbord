import { useEffect, useMemo, useState } from 'react'
import { Edit2, Fingerprint, GitBranch, Globe2, Loader2, Network, Plus, Radio, Search, ShieldCheck, Terminal, Trash2, Wrench, X } from 'lucide-react'
import { api } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { useEscape } from '../../../hooks/useEscape'
import type { Deployment, Host, HostInput } from '../../../types'

interface Props {
  hosts: Host[]
  deployments: Deployment[]
  onRefresh: () => void
  onOpenTerminal: (h: Host) => void
  onOpenInit: (h: Host) => void
  onOpenHeadscale: (h: Host) => void
  onOpenProxyNode: (h: Host) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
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
  key_content: '',
  sudo_password: '',
  use_ssh_pass_for_sudo: true,
  jump_host_id: '',
  via_proxy: false,
}

export function HostsPage({ hosts, deployments, onRefresh, onOpenTerminal, onOpenInit, onOpenHeadscale, onOpenProxyNode, onRequestConfirm, onNotify }: Props) {
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Host | null>(null)
  const [form, setForm] = useState<HostInput>(emptyHost)
  const [sshKeys, setSshKeys] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [probingId, setProbingId] = useState<string | null>(null)
  const [search, setSearch] = useState('')
  const [groupFilter, setGroupFilter] = useState('all')

  useEscape(modalOpen && !saving, () => setModalOpen(false))

  useEffect(() => {
    api<string[]>('/api/fs/ssh-keys').then(setSshKeys).catch(() => {})
  }, [])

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
      key_content: '',
      sudo_password: '',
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

  const remove = (h: Host) => {
    const boundDeps = deployments.filter((d) => d.host_id === h.id)
    onRequestConfirm({
      title: `删除目标机器 · ${h.name}`,
      description: `确定从平台移除机器「${h.name} (${h.host})」吗？（不会删除远端服务器上的文件）`,
      impactItems: boundDeps.map((d) => `级联移除部署绑定：${d.project_name}${d.instance_name ? ` (${d.instance_name})` : ''}`),
      confirmLabel: '确认删除机器',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/hosts/${h.id}`, { method: 'DELETE' })
          onNotify('已删除机器')
          onRefresh()
        } catch (e: any) {
          onNotify(e.message, true)
        }
      },
    })
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">机器管理</h1>
          <p className="mt-1 text-xs text-slate-400">
            凭据经 AES-256-GCM 加密存储，支持 SSH 公钥指纹 TOFU 防篡改保护、多级跳板机隧道转发与免密 Web 终端
          </p>
        </div>
        <button
          onClick={openCreate}
          className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3.5 text-xs font-medium text-white shadow hover:bg-indigo-500"
        >
          <Plus className="h-4 w-4" /> 添加目标机器
        </button>
      </div>

      {hosts.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative min-w-[240px] flex-1 max-w-md">
            <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索机器别名、IP、用户名或跳板机..."
              className="ui-input pl-9"
            />
          </div>
          {groups.length > 1 && (
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              <button
                type="button"
                onClick={() => setGroupFilter('all')}
                className={`rounded-lg px-2.5 py-1.5 font-medium transition ${
                  groupFilter === 'all' ? 'bg-indigo-600 text-white' : 'bg-slate-900 text-slate-400 hover:text-slate-200'
                }`}
              >
                全部分组 ({hosts.length})
              </button>
              {groups.map((g) => (
                <button
                  key={g}
                  type="button"
                  onClick={() => setGroupFilter(g)}
                  className={`rounded-lg px-2.5 py-1.5 font-medium transition ${
                    groupFilter === g ? 'bg-indigo-600 text-white' : 'bg-slate-900 text-slate-400 hover:text-slate-200'
                  }`}
                >
                  {g}
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      <div className="ui-card overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full min-w-[820px] text-left text-xs">
            <thead className="border-b border-slate-800 bg-slate-950/60 text-[12px] text-slate-400">
              <tr>
                <th className="whitespace-nowrap px-4 py-3 font-medium">名称 / 分组</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">SSH 连接与跳板</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">系统与架构</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">状态</th>
                <th className="whitespace-nowrap px-4 py-3 text-right font-medium">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/70">
              {filteredHosts.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-4 py-12 text-center text-slate-500">
                    {hosts.length === 0 ? '暂无机器，点击右上角「添加目标机器」开始配置' : '无匹配的机器'}
                  </td>
                </tr>
              ) : (
                filteredHosts.map((h) => {
                  const hasFpErr = (h.last_error || '').includes('指纹')
                  return (
                    <tr key={h.id} className="align-middle hover:bg-slate-800/30">
                      <td className="px-4 py-3">
                        <div className="font-medium text-slate-100">{h.name}</div>
                        <div className="mt-0.5 text-[12px] text-slate-500">{h.group_name}</div>
                      </td>
                      <td className="px-4 py-3 font-mono text-slate-300">
                        <div className="flex flex-wrap items-center gap-1.5 whitespace-nowrap">
                          <span>
                            {h.username}@{h.host}:{h.port}
                          </span>
                          {h.jump_host_id && (
                            <span
                              className="inline-flex items-center gap-1 rounded bg-violet-500/15 px-1.5 py-0.5 font-sans text-[11px] font-medium text-violet-300 ring-1 ring-inset ring-violet-500/25"
                              title={`通过跳板机 ${h.jump_host_name || h.jump_host_id} 隧道连接`}
                            >
                              <GitBranch className="h-2.5 w-2.5" />
                              跳板: {h.jump_host_name || '已配置'}
                            </span>
                          )}
                          {h.via_proxy && (
                            <span className="inline-flex items-center gap-1 rounded bg-sky-500/15 px-1.5 py-0.5 font-sans text-[11px] font-medium text-sky-300 ring-1 ring-inset ring-sky-500/25" title="SSH 经 proxyd SOCKS5 代理连接">
                              <Globe2 className="h-2.5 w-2.5" />
                              经代理
                            </span>
                          )}
                          {h.host_key_fp && (
                            <span
                              className="inline-flex items-center gap-0.5 rounded bg-slate-800 px-1.5 py-0.5 font-sans text-[11px] text-emerald-300/90"
                              title={`已锁定 SSH 公钥指纹: ${h.host_key_fp}`}
                            >
                              <Fingerprint className="h-2.5 w-2.5" /> TOFU
                            </span>
                          )}
                        </div>
                        <div className="mt-0.5 max-w-[280px] truncate text-[11px] text-slate-500" title={h.key_path}>
                          认证: {h.auth_type === 'password' ? '密码' : h.auth_type === 'key_file' ? h.key_path : '粘贴私钥'}
                          {h.username !== 'root' && (
                            <span className="ml-2 text-amber-400/90">
                              · sudo: {h.has_sudo_password ? '独立密码' : h.use_ssh_pass_for_sudo ? '复用SSH密码' : '免密sudo'}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="px-4 py-3 text-slate-300">
                        <div className="whitespace-nowrap">{h.os_info || '未探测'}</div>
                        <div className="mt-0.5 whitespace-nowrap font-mono text-[12px] text-slate-500">
                          {h.arch || '—'} {h.uptime_text ? `· ${h.uptime_text}` : ''}
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        <span
                          className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-0.5 text-[12px] font-medium ${
                            h.status === 'online'
                              ? 'bg-emerald-500/15 text-emerald-300'
                              : h.status === 'offline'
                              ? 'bg-rose-500/15 text-rose-300'
                              : 'bg-slate-800 text-slate-400'
                          }`}
                        >
                          <span
                            className={`h-1.5 w-1.5 rounded-full ${
                              h.status === 'online' ? 'bg-emerald-400' : h.status === 'offline' ? 'bg-rose-400' : 'bg-slate-500'
                            }`}
                          />
                          {h.status === 'online' ? '在线' : h.status === 'offline' ? '离线' : '待检测'}
                        </span>
                        {h.last_error && (
                          <div className="mt-1 flex items-center gap-1.5">
                            <span className="max-w-[180px] truncate text-[11px] text-rose-400" title={h.last_error}>
                              {h.last_error}
                            </span>
                            {hasFpErr && (
                              <button
                                type="button"
                                onClick={() => resetHostKey(h)}
                                className="shrink-0 rounded bg-rose-500/20 px-1.5 py-0.5 text-[11px] font-medium text-rose-200 hover:bg-rose-500/35"
                              >
                                重置指纹
                              </button>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex items-center justify-end gap-1.5">
                          <button
                            disabled={probingId === h.id}
                            onClick={() => probe(h)}
                            className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-[12px] font-medium text-slate-200 hover:bg-slate-700 disabled:opacity-50"
                          >
                            {probingId === h.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Radio className="h-3 w-3 text-indigo-400" />}
                            测连+Sudo
                          </button>
                          <button
                            onClick={() => onOpenInit(h)}
                            className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border px-2.5 text-[12px] font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                          >
                            <Wrench className="h-3 w-3" /> 新机初始化
                          </button>
                          <button
                            onClick={() => onOpenHeadscale(h)}
                            title="一键安装 / 重新配置 Headscale"
                            className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border px-2.5 text-[12px] font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                          >
                            <Network className="h-3 w-3" /> Headscale
                          </button>
                          <button
                            onClick={() => onOpenProxyNode(h)}
                            title="一键自建 VLESS-Reality 代理节点"
                            className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border px-2.5 text-[12px] font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                          >
                            <Globe2 className="h-3 w-3" /> 自建节点
                          </button>
                          <button
                            onClick={() => onOpenTerminal(h)}
                            className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border px-2.5 text-[12px] font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                          >
                            <Terminal className="h-3 w-3" /> 终端
                          </button>
                          <button
                            onClick={() => openEdit(h)}
                            title="编辑机器"
                            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-slate-700/80 bg-slate-800/70 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
                          >
                            <Edit2 className="h-3.5 w-3.5" />
                          </button>
                          <button
                            onClick={() => remove(h)}
                            title="删除机器"
                            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-slate-700/80 bg-slate-800/70 text-slate-400 hover:border-rose-500/40 hover:bg-rose-500/10 hover:text-rose-400"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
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

      {/* Host Form Modal */}
      {modalOpen && (
        <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
          <form onSubmit={save} className="w-full max-w-xl overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
            <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <span className="font-semibold text-slate-100">{editing ? '编辑机器配置' : '添加目标机器'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-slate-400 hover:text-slate-100">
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
                    placeholder="ubuntu"
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {/* Jump Host / Bastion Selector */}
              <div className="rounded-xl border border-violet-500/25 bg-violet-500/5 p-3.5 space-y-1.5">
                <div className="flex items-center gap-1.5 font-medium text-violet-300">
                  <GitBranch className="h-3.5 w-3.5" /> 跳板机 / 堡垒机 (SSH ProxyJump，可选)
                </div>
                <select
                  value={form.jump_host_id || ''}
                  onChange={(e) => setForm({ ...form, jump_host_id: e.target.value })}
                  className="ui-select"
                >
                  <option value="">直连目标机器（不使用跳板机）</option>
                  {hosts
                    .filter((cand) => cand.id !== editing?.id)
                    .map((cand) => (
                      <option key={cand.id} value={cand.id}>
                        {cand.name} ({cand.username}@{cand.host}:{cand.port}
                        {cand.jump_host_name ? ` · 经 ${cand.jump_host_name}` : ''})
                      </option>
                    ))}
                </select>
                <div className="text-[11px] text-slate-400">
                  选择已添加的公网机作为跳板机后，测连、发版、日志、Caddy 与 Web 终端均自动经 SSH 隧道转发（支持多级级联跳板）
                </div>
                <label className="flex items-start gap-2 border-t border-violet-500/15 pt-2 text-[12px] text-slate-300">
                  <input
                    type="checkbox"
                    className="mt-0.5 accent-violet-500"
                    checked={!!form.via_proxy}
                    onChange={(e) => setForm({ ...form, via_proxy: e.target.checked })}
                  />
                  <span>
                    经 proxyd 代理连接（SOCKS5）
                    <span className="block text-[11px] text-slate-500">
                      SSH 的第一跳（有跳板机时为跳板机）经本机 proxyd 的混合代理端口出网，需在「外部工具」中启用 proxyd
                    </span>
                  </span>
                </label>
              </div>

              <div>
                <label className="ui-label">SSH 认证方式</label>
                <div className="grid grid-cols-3 gap-2">
                  {[
                    { id: 'password', label: '密码登录' },
                    { id: 'key_file', label: '本机私钥文件' },
                    { id: 'key_content', label: '粘贴私钥文本' },
                  ].map((opt) => (
                    <button
                      type="button"
                      key={opt.id}
                      onClick={() => setForm({ ...form, auth_type: opt.id as any })}
                      className={`h-9 rounded-lg border px-3 font-medium transition ${
                        form.auth_type === opt.id
                          ? 'border-indigo-500 bg-indigo-500/15 text-indigo-300'
                          : 'border-slate-700 bg-slate-950 text-slate-400'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              {form.auth_type === 'password' && (
                <div>
                  <label className="ui-label">
                    SSH 密码 {editing?.has_password && <span className="text-emerald-400">(已加密保存，留空则不修改)</span>}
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
                <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                  <div>
                    <label className="ui-label">本机私钥路径</label>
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
                    <label className="ui-label">私钥口令 Passphrase（无则留空）</label>
                    <input
                      type="password"
                      value={form.password}
                      onChange={(e) => setForm({ ...form, password: e.target.value })}
                      className="ui-input"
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
                <div className="rounded-xl border border-amber-500/30 bg-amber-500/5 p-3.5 space-y-2.5">
                  <div className="flex items-center gap-1.5 font-medium text-amber-300">
                    <ShieldCheck className="h-4 w-4" /> 非 root 账号 Sudo 自动提权配置
                  </div>
                  {form.auth_type === 'password' && (
                    <label className="flex items-center gap-2 text-slate-300">
                      <input
                        type="checkbox"
                        checked={form.use_ssh_pass_for_sudo}
                        onChange={(e) => setForm({ ...form, use_ssh_pass_for_sudo: e.target.checked })}
                        className="accent-amber-500"
                      />
                      Sudo 提权时直接复用上面的 SSH 登录密码
                    </label>
                  )}
                  {(!form.use_ssh_pass_for_sudo || form.auth_type !== 'password') && (
                    <div>
                      <label className="ui-label">
                        独立 Sudo 密码（若已配 NOPASSWD 可留空）
                        {editing?.has_sudo_password && <span className="ml-1 text-emerald-400">(已保存)</span>}
                      </label>
                      <input
                        type="password"
                        value={form.sudo_password}
                        onChange={(e) => setForm({ ...form, sudo_password: e.target.value })}
                        className="ui-input"
                      />
                    </div>
                  )}
                </div>
              )}

              {editing?.host_key_fp && (
                <div className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 px-3 py-2 text-[12px] text-slate-400">
                  <span className="truncate font-mono" title={editing.host_key_fp}>
                    已绑定公钥指纹: {editing.host_key_fp}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setModalOpen(false)
                      resetHostKey(editing)
                    }}
                    className="ml-2 shrink-0 text-amber-300 hover:underline"
                  >
                    重置指纹
                  </button>
                </div>
              )}
            </div>
            <div className="flex justify-end gap-2 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-slate-400 hover:bg-slate-800">
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {editing ? '保存修改' : '保存并测试连接'}
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  )
}
