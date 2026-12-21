import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, KeyRound, Loader2, XCircle } from 'lucide-react'
import { api } from '../../api'
import { emitSettingsChanged } from '../../shell/context'
import { CAP, useCapability } from '../../shell/features'
import type { LocalCapabilities, LocalSettings } from '@workbench-modules/localsvc/types'

/** Machine-local sudo elevation settings shared by autostart, local services, proxyd, tailscale and frp. */
/** Sudo credentials only matter where 本机服务 can run (hidden on a server panel without DASHBORD_ALLOW_EXEC). */
export function LocalSudoSection(props: { open: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const cap = useCapability(CAP.localServices)
  return cap.available ? <LocalSudoSectionInner {...props} /> : null
}

function LocalSudoSectionInner({ open, onNotify }: { open: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const [settings, setSettings] = useState<LocalSettings | null>(null)
  const [caps, setCaps] = useState<LocalCapabilities | null>(null)
  const [pwd, setPwd] = useState('')
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    try {
      const [s, c] = await Promise.all([
        api<LocalSettings>('/api/local/settings'),
        api<LocalCapabilities>('/api/local/capabilities').catch(() => null),
      ])
      setSettings(s)
      if (c) setCaps(c)
    } catch {
      // ignore if endpoint unavailable
    }
  }, [])

  useEffect(() => {
    if (!open) return
    setPwd('')
    load()
  }, [open, load])

  const save = async (body: Record<string, unknown>) => {
    setSaving(true)
    try {
      const s = await api<LocalSettings>('/api/local/settings', { method: 'PUT', body: JSON.stringify(body) })
      setSettings(s)
      setPwd('')
      emitSettingsChanged('sudo')
      onNotify(body.clear_sudo_password ? '已清除本机 sudo 密码' : '本机 sudo 密码已加密保存')
    } catch (e: any) {
      onNotify('保存失败：' + e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const sudo = caps?.sudo
  return (
    <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <KeyRound className="h-3.5 w-3.5 text-tone-info" />
          本机提权（sudo）
        </div>
        <span className="rounded-full bg-surface-strong px-2 py-0.5 text-[11px] text-muted">仅本机 · 不参与同步</span>
      </div>
      <div className="text-[12px] leading-relaxed text-muted">
        供开机自启、本机服务管理、proxyd、Tailscale 与 FRP 启停系统服务或编辑 root 配置文件时共用。可配置免密 sudo，或在此加密保存本机 sudo 密码。
      </div>
      <div className="flex flex-wrap gap-2 text-[12px]">
        <Flag ok={Boolean(sudo?.root)} label="以 root 运行" />
        <Flag ok={Boolean(sudo?.passwordless)} label="免密 sudo 可用" />
        <Flag ok={Boolean(settings?.has_sudo_password)} label="已保存 sudo 密码" />
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <input
          type="password"
          autoComplete="new-password"
          value={pwd}
          onChange={(e) => setPwd(e.target.value)}
          placeholder={settings?.has_sudo_password ? '输入新密码以替换已保存的密码' : '输入本机 sudo 密码'}
          className="ui-input max-w-xs flex-1"
        />
        <button type="button" disabled={saving || !pwd} onClick={() => save({ sudo_password: pwd })} className="ui-btn ui-btn-primary">
          {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存密码
        </button>
        {settings?.has_sudo_password && (
          <button type="button" disabled={saving} onClick={() => save({ clear_sudo_password: true })} className="ui-btn">
            清除密码
          </button>
        )}
      </div>
    </div>
  )
}

function Flag({ ok, label }: { ok: boolean; label: string }) {
  return (
    <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 ${ok ? 'bg-tone-ok-soft text-tone-ok' : 'bg-surface-strong text-muted'}`}>
      {ok ? <CheckCircle2 className="h-3 w-3" /> : <XCircle className="h-3 w-3" />}
      {label}
    </span>
  )
}
