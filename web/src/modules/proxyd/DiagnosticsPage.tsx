import { useRef, useState } from 'react'
import { CheckCircle2, Download, Loader2, MinusCircle, Stethoscope, XCircle } from 'lucide-react'
import { BASE, Card, ErrorBox, Field, PageTitle, useProxydGet } from './shared'

const LABELS: Record<string, string> = {
  module_proxy: '代理模块',
  module_remote: '远程访问模块',
  dns_primary: '主地图 DNS',
  dns_fallback: '备用地图 DNS',
  derp_primary: '主 DERP 地图',
  derp_fallback: '备用 DERP 地图',
  derp: 'DERP 中继',
  tunnel: '隧道连接',
  ssh_banner: 'SSH 服务',
  ssh_auth: 'SSH 认证',
  shell: '登录环境',
}

interface Report {
  created_at: string
  scope: string
  steps: { id: string; status: 'passed' | 'failed' | 'skipped' | string; detail: string; duration_ms: number }[]
}

export function DiagnosticsPage({ active }: { active: boolean }) {
  const { data: remotes } = useProxydGet<any>('/remote/remotes', active)
  const peers: { name: string }[] = Array.isArray(remotes) ? remotes : remotes?.remotes || []
  const [peer, setPeer] = useState('')
  const [report, setReport] = useState<Report | null>(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const ctrl = useRef<AbortController | null>(null)

  const run = async () => {
    const ac = new AbortController()
    ctrl.current = ac
    setBusy(true)
    setErr('')
    setReport(null)
    try {
      const res = await fetch(`${BASE}/diagnostics`, { method: 'POST', signal: ac.signal, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ peer }) })
      const d = await res.json()
      if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`)
      setReport(d)
    } catch (e: any) {
      setErr(e.name === 'AbortError' ? '诊断已取消' : e.message)
    } finally {
      setBusy(false)
    }
  }
  const save = () => {
    if (!report) return
    const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'proxyd-diagnostics.json'
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  return (
    <div className="space-y-5">
      <PageTitle title="诊断中心" sub="逐项检查模块、DNS、中继、隧道、SSH 认证和登录环境，完整检查最多约 50 秒" />
      <Card>
        <div className="space-y-3 p-4 text-xs">
          <Field label="诊断对象" hint="检查从 proxyd 所在机器发起">
            <select className="ui-select" value={peer} disabled={busy} onChange={(e) => setPeer(e.target.value)}>
              <option value="">本机服务与网络</option>
              {peers.map((p) => (
                <option key={p.name} value={p.name}>
                  远端设备：{p.name}
                </option>
              ))}
            </select>
          </Field>
          <div className="flex gap-2">
            <button type="button" onClick={run} disabled={busy} className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 font-medium text-white hover:bg-indigo-500 disabled:opacity-60">
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Stethoscope className="h-4 w-4" />} {busy ? '正在逐项检查…' : '开始诊断'}
            </button>
            {busy && (
              <button type="button" onClick={() => ctrl.current?.abort()} className="h-9 rounded-lg border border-slate-700 px-3 text-slate-300 hover:bg-slate-800">
                取消
              </button>
            )}
            {report && (
              <button type="button" onClick={save} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-slate-700 px-3 text-slate-300 hover:bg-slate-800">
                <Download className="h-4 w-4" /> 导出脱敏报告
              </button>
            )}
          </div>
        </div>
      </Card>
      <ErrorBox msg={err} />
      {report && (
        <div className="ui-card divide-y divide-slate-800">
          {report.steps.map((s) => (
            <div key={s.id} className="flex items-start gap-3 px-4 py-2.5 text-xs">
              {s.status === 'passed' ? (
                <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
              ) : s.status === 'failed' ? (
                <XCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
              ) : (
                <MinusCircle className="mt-0.5 h-4 w-4 shrink-0 text-slate-500" />
              )}
              <div className="min-w-0 flex-1">
                <div className="flex justify-between gap-2">
                  <span className="font-medium text-slate-200">{LABELS[s.id] || s.id}</span>
                  <span className="font-mono text-[11px] text-slate-500">{s.duration_ms} ms</span>
                </div>
                <div className="break-words text-[12px] text-slate-400">{s.detail}</div>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
