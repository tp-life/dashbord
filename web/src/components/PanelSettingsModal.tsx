import { useEffect, useState } from 'react'
import { Blocks, Clock, Loader2, Lock, LogOut, Palette, Power, ShieldCheck, X } from 'lucide-react'
import { api } from '../api'
import { useFormGuard } from '../hooks/useFormGuard'
import { useShell } from '../shell/context'
import { usePresence } from '../shell/motion'
import type { ThemePreference } from '../shell/theme'
import { Pill, Segmented } from '../ui/kit'
import { Switch } from '../ui/forms'
import type { AuthStatus } from '../types'
import { SyncSettingsPanel } from './SyncSettingsPanel'
import { useFeatures, type FeatureState } from '../shell/features'
import { useLive } from '../shell/live'
import { BUILTIN_BY_ID, SIDEBAR_GROUPS } from '../shell/builtinModules'

interface Props {
  open: boolean
  initialTab?: 'general' | 'features' | 'sync'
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
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-hairline-soft bg-surface px-4 py-3">
        <div className="flex items-center gap-2 font-medium text-ink">
          <Blocks className="h-4 w-4 text-primary" />
          <span>功能模块</span>
        </div>
        <span className="text-[12px] text-muted">这些开关只影响本机，不参与多端同步；停用后数据完整保留</span>
      </div>

      {groups.map((grp) => (
        <div key={grp.name} className="overflow-hidden rounded-xl border border-hairline bg-canvas">
          <div className="border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] font-medium text-muted">
            {grp.name}
          </div>
          <div className="divide-y divide-hairline-soft">
            {grp.items.map((f) => {
              const Icon = BUILTIN_BY_ID[f.id]?.icon
              const busy = busyId === f.id
              return (
                <div key={f.id} className="flex items-center justify-between gap-3 px-4 py-3">
                  <div className="flex min-w-0 items-center gap-3">
                    <div className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border ${f.enabled ? 'border-primary/30 bg-primary-soft text-primary' : 'border-hairline bg-canvas text-muted'}`}>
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

      <div className="text-center text-[12px] text-muted">
        接入的外部工具在「接入」中管理 · 插件在「扩展中心」中管理
      </div>
    </div>
  )
}

export function PanelSettingsModal({ open, initialTab = 'general', focusAction, onFocusHandled, authStatus, onClose, onUpdated, onNotify }: Props) {
  const { theme, setTheme } = useShell()
  const [tab, setTab] = useState<'general' | 'features' | 'sync'>(initialTab)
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
      <div className="flex h-[88vh] max-h-[88vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-5 py-3">
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-2 font-semibold text-ink">
              <ShieldCheck className="h-4 w-4 text-tone-ok" />
              <span>面板设置</span>
            </div>
            <Segmented<'general' | 'features' | 'sync'>
              value={tab}
              onChange={setTab}
              options={[
                { value: 'general', label: '常规设置' },
                { value: 'features', label: '功能模块' },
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
            <SyncSettingsPanel open={open && tab === 'sync'} focusAction={focusAction} onFocusHandled={onFocusHandled} onNotify={onNotify} onCloseModal={onClose} />
          </div>
        ) : tab === 'features' ? (
          <div className="min-h-0 flex-1 overflow-y-auto p-5">
            <FeatureModulesTab onNotify={onNotify} />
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
