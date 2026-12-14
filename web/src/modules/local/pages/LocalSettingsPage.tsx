import { useCallback, useEffect, useState } from 'react'
import { ArrowUpRight, CheckCircle2, XCircle } from 'lucide-react'
import { api } from '../../../api'
import { moduleSettingsTab, useSettingsChanged, useShell } from '../../../shell/context'
import { btnSecondary, KIND_META } from '../shared'
import type { LocalCapabilities, LocalSettings } from '../types'
import { Card, PageHeader } from '../../../ui/kit'

export function LocalSettingsPage({ caps, onChanged }: { caps: LocalCapabilities | null; onChanged: () => void }) {
  const { openPanelSettings } = useShell()
  const [settings, setSettings] = useState<LocalSettings | null>(null)

  const load = useCallback(() => {
    api<LocalSettings>('/api/local/settings')
      .then(setSettings)
      .catch(() => {})
  }, [])

  useEffect(() => {
    load()
  }, [load])

  useSettingsChanged('sudo', () => {
    load()
    onChanged()
  })
  useSettingsChanged(moduleSettingsTab('projects'), load)

  const sudo = caps?.sudo
  return (
    <div className="max-w-3xl space-y-6">
      <PageHeader title="设置" description="当前系统支持的服务类型与本机提权状态。" />

      <Card
        title="本机提权（sudo）"
        description="开机自启、本机服务、proxyd、Tailscale 与 FRP 共用同一份本机 sudo 凭据，已统一归入全局「面板设置 → 常规与本机」管理。"
      >
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap gap-2 text-[12px]">
            <Flag ok={Boolean(sudo?.root)} label="面板以 root 运行" />
            <Flag ok={Boolean(sudo?.passwordless)} label="免密 sudo 可用" />
            <Flag ok={Boolean(settings?.has_sudo_password)} label="已保存 sudo 密码" />
          </div>
          <button type="button" onClick={() => openPanelSettings('general')} className={btnSecondary}>
            前往面板设置管理
            <ArrowUpRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </Card>

      <Card title="资源采样" description={`当前每 ${settings?.sample_seconds ?? '…'} 秒采样一次已纳管服务的状态与资源占用。采样频率在设置中心的「项目」中调整。`}>
        <button type="button" onClick={() => openPanelSettings(moduleSettingsTab('projects'))} className={btnSecondary}>
          前往设置
          <ArrowUpRight className="h-3.5 w-3.5" />
        </button>
      </Card>

      <Card title="支持的服务类型" description={caps ? `当前系统 ${caps.os}/${caps.arch}` : '检测中…'}>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          {(caps?.providers || []).map((p) => (
            <div key={p.kind} className="flex items-center justify-between rounded-md border border-hairline px-3 py-2 text-[13px]">
              <span className="text-body">{KIND_META[p.kind]?.label || p.kind}</span>
              {p.available ? <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" /> : <XCircle className="h-3.5 w-3.5 text-muted-soft" />}
            </div>
          ))}
        </div>
      </Card>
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
