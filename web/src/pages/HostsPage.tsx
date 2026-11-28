import { useEffect, useState } from 'react'
import { Edit2, GitBranch, Loader2, Plus, Radio, ShieldCheck, Terminal, Trash2, Wrench, X } from 'lucide-react'
import { api } from '../api'
import type { Host, HostInput } from '../types'

interface Props {
  hosts: Host[]
  onRefresh: () => void
  onOpenTerminal: (h: Host) => void
  onOpenInit: (h: Host) => void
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
}

export function HostsPage({ hosts, onRefresh, onOpenTerminal, onOpenInit, onNotify }: Props) {
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Host | null>(null)
  const [form, setForm] = useState<HostInput>(emptyHost)
  const [sshKeys, setSshKeys] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [probingId, setProbingId] = useState<string | null>(null)

  useEffect(() => {
    api<string[]>('/api/fs/ssh-keys').then(setSshKeys).catch(() => {})
  }, [])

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
        onNotify(`已添加机器 ${created.name}，正在自动探测连通性...`)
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

  const remove = async (h: Host) => {
    if (!confirm(`确定删除机器「${h.name}」及其所有部署绑定吗？`)) return
    try {
      await api(`/api/hosts/${h.id}`, { method: 'DELETE' })
      onNotify('已删除机器')
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">机器管理</h1>
          <p className="mt-1 text-xs text-slate-400">
            密码与 sudo 凭据均在本机以 AES-256-GCM 加密存储；支持非 root 账号部署自动提权与免密 Web 终端
          </p>
        </div>
        <button
          onClick={openCreate}
          className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3.5 text-xs font-medium text-white shadow hover:bg-indigo-500"
        >
          <Plus className="h-4 w-4" /> 添加目标机器
        </button>
      </div>

      <div className="ui-card overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full min-w-[820px] text-left text-xs">
            <thead className="border-b border-slate-800 bg-slate-950/60 text-[11px] text-slate-400">
              <tr>
                <th className="whitespace-nowrap px-4 py-3 font-medium">名称 / 分组</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">SSH 连接</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">系统与架构</th>
                <th className="whitespace-nowrap px-4 py-3 font-medium">状态</th>
                <th className="whitespace-nowrap px-4 py-3 text-right font-medium">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/70">
              {hosts.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-4 py-12 text-center text-slate-500">
                    暂无机器，点击右上角「添加目标机器」开始配置
                  </td>
                </tr>
              ) : (
                hosts.map((h) => (
                  <tr key={h.id} className="align-middle hover:bg-slate-800/30">
                    <td className="px-4 py-3">
                      <div className="font-medium text-slate-100">{h.name}</div>
                      <div className="mt-0.5 text-[11px] text-slate-500">{h.group_name}</div>
                    </td>
                    <td className="px-4 py-3 font-mono text-slate-300">
                      <div className="flex flex-wrap items-center gap-1.5 whitespace-nowrap">
                        <span>
                          {h.username}@{h.host}:{h.port}
                        </span>
                        {h.jump_host_id && (
                          <span
                            className="inline-flex items-center gap-1 rounded bg-violet-500/15 px-1.5 py-0.5 font-sans text-[10px] font-medium text-violet-300 ring-1 ring-inset ring-violet-500/25"
                            title={`通过跳板机 ${h.jump_host_name || h.jump_host_id} 隧道连接`}
                          >
                            <GitBranch className="h-2.5 w-2.5" />
                            跳板: {h.jump_host_name || '已配置'}
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 max-w-[280px] truncate text-[10px] text-slate-500" title={h.key_path}>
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
                      <div className="mt-0.5 whitespace-nowrap font-mono text-[11px] text-slate-500">
                        {h.arch || '—'} {h.uptime_text ? `· ${h.uptime_text}` : ''}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <span
                        className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-0.5 text-[11px] font-medium ${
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
                        <div className="mt-1 max-w-[200px] truncate text-[10px] text-rose-400" title={h.last_error}>
                          {h.last_error}
                        </div>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex items-center justify-end gap-1.5">
                        <button
                          disabled={probingId === h.id}
                          onClick={() => probe(h)}
                          className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-[11px] font-medium text-slate-200 hover:bg-slate-700 disabled:opacity-50"
                        >
                          {probingId === h.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Radio className="h-3 w-3 text-indigo-400" />}
                          测连+Sudo
                        </button>
                        <button
                          onClick={() => onOpenInit(h)}
                          className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border border-amber-500/35 bg-amber-500/10 px-2.5 text-[11px] font-medium text-amber-300 hover:bg-amber-500/20"
                        >
                          <Wrench className="h-3 w-3" /> 新机初始化
                        </button>
                        <button
                          onClick={() => onOpenTerminal(h)}
                          className="inline-flex h-8 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-2.5 text-[11px] font-medium text-emerald-300 hover:bg-emerald-500/20"
                        >
                          <Terminal className="h-3 w-3" /> 终端
                        </button>
                        <button
                          onClick={() => openEdit(h)}
                          title="编辑机器"
                          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-slate-700/80 bg-slate-800/70 text-slate-400 hover:bg-slate-700 hover:text-white"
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
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Host Form Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
          <form onSubmit={save} className="w-full max-w-xl overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
            <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <span className="font-semibold text-slate-100">{editing ? '编辑机器配置' : '添加目标机器'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-slate-400 hover:text-white">
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="max-h-[72vh] space-y-4 overflow-y-auto p-5 text-xs">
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
                <div className="text-[10px] text-slate-400">
                  选择已添加的公网机作为跳板机后，测连、发版、日志、Caddy 与 Web 终端均自动经 SSH 隧道转发（支持多级级联跳板）
                </div>
              </div>

              <div>
                <label className="mb-1 block text-slate-400">SSH 认证方式</label>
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
                      className={`rounded-lg border px-3 py-2 font-medium transition ${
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
                  <label className="mb-1 block text-slate-400">
                    SSH 密码 {editing?.has_password && <span className="text-emerald-400">(已加密保存，留空则不修改)</span>}
                  </label>
                  <input
                    type="password"
                    value={form.password}
                    onChange={(e) => setForm({ ...form, password: e.target.value })}
                    className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
                  />
                </div>
              )}

              {form.auth_type === 'key_file' && (
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label className="mb-1 block text-slate-400">本机私钥路径</label>
                    <input
                      list="local-ssh-keys"
                      value={form.key_path}
                      onChange={(e) => setForm({ ...form, key_path: e.target.value })}
                      className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-slate-100"
                    />
                    <datalist id="local-ssh-keys">
                      {sshKeys.map((k) => (
                        <option key={k} value={k} />
                      ))}
                    </datalist>
                  </div>
                  <div>
                    <label className="mb-1 block text-slate-400">私钥口令 Passphrase（无则留空）</label>
                    <input
                      type="password"
                      value={form.password}
                      onChange={(e) => setForm({ ...form, password: e.target.value })}
                      className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
                    />
                  </div>
                </div>
              )}

              {form.auth_type === 'key_content' && (
                <div>
                  <label className="mb-1 block text-slate-400">私钥 PEM 内容</label>
                  <textarea
                    rows={4}
                    value={form.key_content}
                    onChange={(e) => setForm({ ...form, key_content: e.target.value })}
                    placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                    className="w-full rounded-lg border border-slate-700 bg-slate-950 p-2.5 font-mono text-[11px] text-slate-100"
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
                      <label className="mb-1 block text-slate-400">
                        独立 Sudo 密码（若已配 NOPASSWD 可留空）
                        {editing?.has_sudo_password && <span className="ml-1 text-emerald-400">(已保存)</span>}
                      </label>
                      <input
                        type="password"
                        value={form.sudo_password}
                        onChange={(e) => setForm({ ...form, sudo_password: e.target.value })}
                        className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
                      />
                    </div>
                  )}
                </div>
              )}
            </div>
            <div className="flex justify-end gap-2 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="rounded-lg px-3.5 py-2 text-xs text-slate-400 hover:bg-slate-800">
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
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
