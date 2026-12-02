import { useEffect, useState } from 'react'
import { Clock, Cloud, Loader2, Lock, LogOut, Palette, Power, ShieldCheck, X } from 'lucide-react'
import { api } from '../api'
import { useFormGuard } from '../hooks/useFormGuard'
import { useShell } from '../shell/context'
import { usePresence } from '../shell/motion'
import type { ThemePreference } from '../shell/theme'
import { Segmented } from '../ui/kit'
import type { AuthStatus } from '../types'
import { SyncSettingsPanel } from './SyncSettingsPanel'

interface Props {
  open: boolean
  initialTab?: 'general' | 'sync'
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

/** Registers dashbord to start with the machine; applies immediately (not part of the form save). */
function AutostartSection({ open, onNotify }: { open: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const [st, setSt] = useState<AutostartStatus | null>(null)
  const [busy, setBusy] = useState(false)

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
    <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <Power className="h-3.5 w-3.5 text-tone-info" />
          开机自动启动
        </div>
        {st?.supported && (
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
          <div>
            沿用当前的 DASHBORD_* 环境变量（数据目录、监听地址等）与 PATH；只登记到下次开机，不会再启动一份。
            {st.mode === 'launchd' && ' macOS 在登录用户后启动，无人值守的 Mac 请开启自动登录。'}
            更换程序位置后请重新开启一次。
          </div>
        </div>
      )}
    </div>
  )
}

export function PanelSettingsModal({ open, initialTab = 'general', authStatus, onClose, onUpdated, onNotify }: Props) {
  const { theme, setTheme } = useShell()
  const [tab, setTab] = useState<'general' | 'sync'>(initialTab)
  const [newPassword, setNewPassword] = useState('')
  const [autoMinutes, setAutoMinutes] = useState(0)
  const [saving, setSaving] = useState(false)
  const presence = usePresence(open, 140)

  useEffect(() => {
    if (!open) return
    setTab(initialTab)
    setNewPassword('')
    setAutoMinutes(authStatus?.auto_inspect_minutes ?? 0)
  }, [open, initialTab, authStatus])

  const form = useFormGuard(open, onClose, open && !saving)

  if (!presence.mounted) return null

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
    <div
      data-state={presence.state}
      className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4"
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div className={`flex max-h-[88vh] w-full flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl transition-[max-width] duration-150 ${tab === 'sync' ? 'max-w-3xl' : 'max-w-lg'}`}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-5 py-3">
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-2 font-semibold text-ink">
              {tab === 'sync' ? <Cloud className="h-4 w-4 text-primary" /> : <ShieldCheck className="h-4 w-4 text-tone-ok" />}
              <span>{tab === 'sync' ? '同步与备份' : '面板设置'}</span>
            </div>
            <Segmented<'general' | 'sync'>
              value={tab}
              onChange={setTab}
              options={[
                { value: 'general', label: '常规设置' },
                { value: 'sync', label: '同步与备份' },
              ]}
            />
          </div>
          <button type="button" onClick={onClose} aria-label="关闭" className="ui-icon-btn h-7 w-7">
            <X className="h-4 w-4" />
          </button>
        </div>

        {tab === 'sync' ? (
          <div className="min-h-0 flex-1 overflow-y-auto p-5">
            <SyncSettingsPanel open={open && tab === 'sync'} onNotify={onNotify} onCloseModal={onClose} />
          </div>
        ) : (
        <form onSubmit={save} className="flex min-h-0 flex-1 flex-col">
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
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

          <div className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-1.5 font-medium text-ink">
                <Lock className="h-3.5 w-3.5 text-tone-info" />
                面板访问口令保护
              </div>
              <span
                className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                  authStatus?.auth_required
                    ? 'bg-tone-ok-soft text-tone-ok'
                    : 'bg-surface-strong text-muted'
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
            <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
              <span>已默认开启严格同源校验（拦截一切第三方网页跨站请求与 WebSocket 劫持）</span>
              <div className="flex items-center gap-2">
                {authStatus?.password_enabled && (
                  <button
                    type="button"
                    disabled={saving}
                    onClick={clearPassword}
                    className="text-tone-error hover:underline"
                  >
                    清除口令
                  </button>
                )}
                {authStatus?.auth_required && (
                  <button
                    type="button"
                    onClick={logout}
                    className="inline-flex items-center gap-1 text-tone-warn hover:underline"
                  >
                    <LogOut className="h-3 w-3" /> 立即锁定面板
                  </button>
                )}
              </div>
            </div>
          </div>

          <AutostartSection open={open} onNotify={onNotify} />

          <div className="rounded-lg border border-hairline-soft bg-surface p-3.5 space-y-2">
            <div className="flex items-center gap-1.5 font-medium text-ink">
              <Clock className="h-3.5 w-3.5 text-tone-info" />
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
            <div className="text-[12px] text-muted">
              开启后，Dashbord 会在后台静默检测机器重启、CPU/内存/磁盘与 systemd/Docker 服务存活状态。
            </div>
          </div>
        </div>

        <div className="flex justify-end gap-2 border-t border-hairline-soft bg-surface px-5 py-3">
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            取消
          </button>
          <button type="submit" disabled={saving} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        </div>
        </form>
        )}
      </div>
    </div>
  )
}
