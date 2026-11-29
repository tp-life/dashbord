import { useEffect, useState } from 'react'
import { CheckCircle2, KeyRound, Loader2, XCircle } from 'lucide-react'
import { api } from '../../../api'
import { useShell } from '../../../shell/context'
import { btnPrimary, btnSecondary, KIND_META } from '../shared'
import type { LocalCapabilities, LocalSettings } from '../types'

export function LocalSettingsPage({ caps, onChanged }: { caps: LocalCapabilities | null; onChanged: () => void }) {
  const { notify } = useShell()
  const [settings, setSettings] = useState<LocalSettings | null>(null)
  const [pwd, setPwd] = useState('')
  const [sample, setSample] = useState(5)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    api<LocalSettings>('/api/local/settings')
      .then((s) => {
        setSettings(s)
        setSample(s.sample_seconds)
      })
      .catch(() => {})
  }, [])

  const save = async (body: Record<string, unknown>) => {
    setSaving(true)
    try {
      const s = await api<LocalSettings>('/api/local/settings', { method: 'PUT', body: JSON.stringify(body) })
      setSettings(s)
      setPwd('')
      notify('本机服务设置已保存')
      onChanged()
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const sudo = caps?.sudo
  return (
    <div className="max-w-3xl space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-slate-100">本机服务设置</h1>
        <p className="mt-1 text-xs text-slate-400">提权方式、资源采样频率，以及当前系统支持的服务类型</p>
      </div>

      <section className="ui-card space-y-4 p-5">
        <div className="flex items-center gap-2 text-sm font-semibold text-slate-100">
          <KeyRound className="h-4 w-4 text-teal-400" /> 本机提权（sudo）
        </div>
        <p className="text-xs leading-relaxed text-slate-400">
          启停 system 级 systemd 单元或 LaunchDaemon、编辑 root 拥有的配置文件时需要 root 权限。可以为当前用户配置免密 sudo，
          或在此保存本机 sudo 密码（使用面板主密钥 AES-256-GCM 加密存储）。
        </p>
        <div className="flex flex-wrap gap-2 text-[11px]">
          <Flag ok={Boolean(sudo?.root)} label="面板以 root 运行" />
          <Flag ok={Boolean(sudo?.passwordless)} label="免密 sudo 可用" />
          <Flag ok={Boolean(settings?.has_sudo_password)} label="已保存 sudo 密码" />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <input
            type="password"
            value={pwd}
            onChange={(e) => setPwd(e.target.value)}
            placeholder={settings?.has_sudo_password ? '输入新密码以替换已保存的密码' : '本机 sudo 密码'}
            className="ui-input w-72"
          />
          <button disabled={saving || !pwd} onClick={() => save({ sudo_password: pwd })} className={btnPrimary}>
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 保存密码
          </button>
          {settings?.has_sudo_password && (
            <button disabled={saving} onClick={() => save({ clear_sudo_password: true })} className={btnSecondary}>
              清除已保存的密码
            </button>
          )}
        </div>
      </section>

      <section className="ui-card space-y-3 p-5">
        <div className="text-sm font-semibold text-slate-100">资源采样</div>
        <p className="text-xs text-slate-400">
          打开本机模块时按此间隔采样已纳管服务的状态与资源占用（保留最近 1 小时曲线）；页面关闭 2 分钟后自动降为每 30 秒一次。
        </p>
        <div className="flex items-center gap-2">
          <input type="number" min={2} max={300} value={sample} onChange={(e) => setSample(Number(e.target.value))} className="ui-input w-28" />
          <span className="text-xs text-slate-400">秒</span>
          <button disabled={saving || sample === settings?.sample_seconds} onClick={() => save({ sample_seconds: sample })} className={btnSecondary}>
            保存
          </button>
        </div>
      </section>

      <section className="ui-card space-y-3 p-5">
        <div className="text-sm font-semibold text-slate-100">
          支持的服务类型 <span className="font-normal text-slate-500">· {caps ? `${caps.os}/${caps.arch}` : '…'}</span>
        </div>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          {(caps?.providers || []).map((p) => (
            <div key={p.kind} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/50 px-3 py-2 text-xs">
              <span className="text-slate-300">{KIND_META[p.kind]?.label || p.kind}</span>
              {p.available ? <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" /> : <XCircle className="h-3.5 w-3.5 text-slate-600" />}
            </div>
          ))}
        </div>
      </section>
    </div>
  )
}

function Flag({ ok, label }: { ok: boolean; label: string }) {
  return (
    <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 ${ok ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-800 text-slate-500'}`}>
      {ok ? <CheckCircle2 className="h-3 w-3" /> : <XCircle className="h-3 w-3" />}
      {label}
    </span>
  )
}
