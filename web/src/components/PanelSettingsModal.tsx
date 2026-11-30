import { useEffect, useState } from 'react'
import { Clock, Loader2, Lock, LogOut, ShieldCheck, X } from 'lucide-react'
import { api } from '../api'
import { useEscape } from '../hooks/useEscape'
import type { AuthStatus } from '../types'

interface Props {
  open: boolean
  authStatus: AuthStatus | null
  onClose: () => void
  onUpdated: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function PanelSettingsModal({ open, authStatus, onClose, onUpdated, onNotify }: Props) {
  const [newPassword, setNewPassword] = useState('')
  const [autoMinutes, setAutoMinutes] = useState(0)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!open) return
    setNewPassword('')
    setAutoMinutes(authStatus?.auto_inspect_minutes ?? 0)
  }, [open, authStatus])

  useEscape(open && !saving, onClose)

  if (!open) return null

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      await api('/api/settings/panel', {
        method: 'PUT',
        body: JSON.stringify({
          new_password: newPassword.trim(),
          auto_inspect_minutes: autoMinutes,
        }),
      })
      onNotify('面板安全与自动巡检设置已更新')
      setNewPassword('')
      onUpdated()
      onClose()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const clearPassword = async () => {
    setSaving(true)
    try {
      await api('/api/settings/panel', {
        method: 'PUT',
        body: JSON.stringify({ clear_password: true }),
      })
      onNotify('已关闭面板口令保护')
      onUpdated()
      onClose()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const logout = async () => {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
    onUpdated()
    onClose()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
      <form onSubmit={save} className="w-full max-w-lg overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
          <div className="flex items-center gap-2 font-semibold text-slate-100">
            <ShieldCheck className="h-4 w-4 text-emerald-400" />
            <span>面板安全锁与后台自动巡检</span>
          </div>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-4 p-5 text-xs">
          <div className="rounded-xl border border-slate-800 bg-slate-950/60 p-3.5 space-y-2.5">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-1.5 font-medium text-slate-200">
                <Lock className="h-3.5 w-3.5 text-indigo-400" />
                面板访问口令保护
              </div>
              <span
                className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                  authStatus?.auth_required
                    ? 'bg-emerald-500/15 text-emerald-300'
                    : 'bg-slate-800 text-slate-400'
                }`}
              >
                {authStatus?.env_token_enabled
                  ? '已由 DASHBORD_TOKEN 启用'
                  : authStatus?.password_enabled
                  ? '已启用口令锁'
                  : '未设口令（仅限本机同源访问）'}
              </span>
            </div>
            <div>
              <label className="ui-label">
                {authStatus?.password_enabled ? '修改访问口令（留空保持原口令不变）' : '设置面板访问口令（可选，bcrypt 哈希存储）'}
              </label>
              <input
                type="password"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                placeholder="设置后打开面板需输入口令解锁"
                className="ui-input"
              />
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-slate-500">
              <span>已默认开启严格同源校验（拦截一切第三方网页跨站请求与 WebSocket 劫持）</span>
              <div className="flex items-center gap-2">
                {authStatus?.password_enabled && (
                  <button
                    type="button"
                    disabled={saving}
                    onClick={clearPassword}
                    className="text-rose-400 hover:underline"
                  >
                    清除口令
                  </button>
                )}
                {authStatus?.auth_required && (
                  <button
                    type="button"
                    onClick={logout}
                    className="inline-flex items-center gap-1 text-amber-300 hover:underline"
                  >
                    <LogOut className="h-3 w-3" /> 立即锁定面板
                  </button>
                )}
              </div>
            </div>
          </div>

          <div className="rounded-xl border border-slate-800 bg-slate-950/60 p-3.5 space-y-2">
            <div className="flex items-center gap-1.5 font-medium text-slate-200">
              <Clock className="h-3.5 w-3.5 text-cyan-400" />
              后台定时自动巡检
            </div>
            <select
              value={autoMinutes}
              onChange={(e) => setAutoMinutes(Number(e.target.value) || 0)}
              className="ui-select"
            >
              <option value={0}>关闭自动巡检（仅手动点击巡检）</option>
              <option value={3}>每 3 分钟自动巡检全部机器与服务</option>
              <option value={5}>每 5 分钟自动巡检全部机器与服务（推荐）</option>
              <option value={10}>每 10 分钟自动巡检全部机器与服务</option>
              <option value={30}>每 30 分钟自动巡检全部机器与服务</option>
            </select>
            <div className="text-[12px] text-slate-500">
              开启后，Dashbord 会在后台静默检测机器重启、CPU/内存/磁盘与 systemd/Docker 服务存活状态。
            </div>
          </div>
        </div>

        <div className="flex justify-end gap-2 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
          <button
            type="button"
            onClick={onClose}
            className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-slate-400 hover:bg-slate-800"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={saving}
            className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        </div>
      </form>
    </div>
  )
}
