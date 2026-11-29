import { useEffect, useRef, useState } from 'react'
import { Boxes, Download, FileUp, History, Network, Power, RotateCcw, Settings2, Upload } from 'lucide-react'
import { formatTime } from '../../api'
import { useShell } from '../../shell/context'
import { BASE, Btn, Card, Check, Empty, ErrorBox, Modal, ModalActions, PageTitle, Row, Toggle, downloadRaw, useProxydGet, versionCheckMessage, type ActFn, type Overview } from './shared'

interface ModuleState {
  id: string
  name: string
  enabled: boolean
  phase?: string
  running?: boolean
  error?: string
  next_retry_at?: string
}

const PHASE: Record<string, string> = { idle: '待命', starting: '正在启动', running: '运行中', retrying: '等待重试', degraded: '部分功能异常', failed: '启动失败', disabled: '已禁用' }
const MODULE_DESC: Record<string, string> = {
  proxy: '代理入口、TUN、DNS、系统代理及订阅刷新。禁用会断开活动代理连接。',
  remote: '隧道服务、端口转发、远程桌面连接与 Web 终端。禁用会结束现有会话。',
}

export function SettingsPage({ ov, act, busy, active }: { ov: Overview; act: ActFn; busy: string; active: boolean }) {
  const { confirm } = useShell()
  const sys = useProxydGet<{ autostart: boolean; autostart_runtime?: { state?: string; message?: string }; version_check: any }>('/system/settings', active)
  const mods = useProxydGet<ModuleState[] | null>('/modules', active, 5000)

  const restart = () =>
    confirm({
      title: '重启 proxyd',
      description: '重启期间（数秒）所有代理连接会中断。',
      confirmLabel: '重启',
      danger: true,
      onConfirm: () => {
        act('restart', 'POST', '/restart', {}, '已请求重启 proxyd')
      },
    })

  return (
    <div className="space-y-5">
      <PageTitle title="设置">
        <Btn icon={Power} busy={busy === 'restart'} onClick={restart}>
          重启 proxyd
        </Btn>
      </PageTitle>

      <TailscaleCompatCard ov={ov} act={act} busy={busy} />

      <Card title="系统" icon={Settings2}>
        <div className="divide-y divide-slate-800">
          <Row title="版本检查" sub={versionCheckMessage(sys.data?.version_check || ov.version_check)}>
            <Toggle
              checked={Boolean((sys.data?.version_check || ov.version_check)?.enabled)}
              busy={busy === 'uc'}
              onChange={async (v) => {
                if (await act('uc', 'POST', '/update-check', { enabled: v }, v ? '已开启新版本检查' : '已关闭新版本检查')) sys.load()
              }}
            />
          </Row>
          <Row
            title="开机自启"
            sub={sys.data?.autostart_runtime?.message || (sys.data?.autostart ? '已注册' : '未注册')}
          >
            {sys.data && (
              <Toggle
                checked={sys.data.autostart}
                busy={busy === 'as'}
                onChange={async (v) => {
                  if (await act('as', 'POST', '/autostart', { enabled: v }, v ? '已开启开机自启' : '已关闭开机自启')) sys.load()
                }}
              />
            )}
          </Row>
        </div>
        <ErrorBox msg={sys.err} />
      </Card>

      <Card title="功能模块" icon={Boxes} sub="禁用模块会保留配置，管理接口持续可用">
        <div className="divide-y divide-slate-800">
          {(mods.data || []).map((m) => (
            <div key={m.id} className="flex items-center justify-between gap-3 px-4 py-3 text-xs">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-slate-200">{m.name}</span>
                  <span className={`text-[11px] ${m.phase === 'failed' || m.phase === 'degraded' ? 'text-rose-300' : m.phase === 'running' ? 'text-emerald-300' : 'text-slate-500'}`}>{PHASE[m.phase || ''] || m.phase || ''}</span>
                </div>
                <div className="text-[11px] text-slate-500">{MODULE_DESC[m.id] || ''}</div>
                {m.error && <div className="text-[11px] text-rose-300">{m.error}</div>}
                {m.next_retry_at && <div className="text-[11px] text-slate-500">下次重试：{formatTime(m.next_retry_at)}</div>}
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                {m.enabled && (m.phase === 'failed' || m.phase === 'retrying' || m.phase === 'degraded') && (
                  <Btn icon={RotateCcw} busy={busy === 'mod-r-' + m.id} onClick={async () => (await act('mod-r-' + m.id, 'POST', `/modules/${m.id}/retry`, {}, `${m.name} 已重试`)) && mods.load()}>
                    重试
                  </Btn>
                )}
                <Toggle
                  checked={m.enabled}
                  busy={busy === 'mod-' + m.id}
                  onChange={(v) =>
                    confirm({
                      title: `${v ? '启用' : '禁用'}${m.name}`,
                      description: MODULE_DESC[m.id] || '',
                      confirmLabel: v ? '启用' : '禁用',
                      danger: !v,
                      onConfirm: async () => {
                        if (await act('mod-' + m.id, 'POST', `/modules/${m.id}`, { enabled: v }, `${m.name}已${v ? '启用' : '禁用'}`)) mods.load()
                      },
                    })
                  }
                />
              </div>
            </div>
          ))}
          {mods.data && mods.data.length === 0 && <Empty>无可管理模块</Empty>}
        </div>
        <ErrorBox msg={mods.err} />
      </Card>

      <BackupCard />
      <HistoryCard active={active} />
    </div>
  )
}

function TailscaleCompatCard({ ov, act, busy }: { ov: Overview; act: ActFn; busy: string }) {
  const ts = ov.tailscale_compat
  const [hosts, setHosts] = useState((ts?.control_hosts || []).join('\n'))
  useEffect(() => setHosts((ts?.control_hosts || []).join('\n')), [(ts?.control_hosts || []).join(',')])
  if (!ts) return null
  const list = hosts
    .split(/[\s,，]+/)
    .map((h) => h.trim())
    .filter(Boolean)
  const save = (patch: Partial<{ enabled: boolean; detect_enabled: boolean; control_hosts: string[] }>, msg: string) =>
    act('tscompat', 'POST', '/tailscale-compat', { enabled: ts.enabled, detect_enabled: ts.detect_enabled, control_hosts: ts.control_hosts || [], ...patch }, msg)
  return (
    <Card title="Tailscale 兼容" icon={Network} sub="让 Tailscale / Headscale 的控制面与 DERP 流量直连，避免被代理或 TUN 劫持">
      <div className="divide-y divide-slate-800">
        <Row title="启用">
          <Toggle checked={ts.enabled} busy={busy === 'tscompat'} onChange={(v) => save({ enabled: v }, v ? '已开启' : '已关闭')} />
        </Row>
        <Row title="自动探测" sub={`探测到控制服务器：${(ts.detected_control_hosts || []).join('、') || '无'}；MagicDNS：${(ts.detected_magicdns_suffixes || []).join('、') || '无'}`}>
          <Toggle checked={ts.detect_enabled} busy={busy === 'tscompat'} onChange={(v) => save({ detect_enabled: v }, v ? '已开启自动探测' : '已关闭自动探测')} />
        </Row>
        <div className="space-y-2 px-4 py-3 text-xs">
          <div className="text-slate-300">手动控制服务器（每行一个域名）</div>
          <textarea className="ui-input h-20 font-mono text-[11px]" value={hosts} onChange={(e) => setHosts(e.target.value)} placeholder="hs.example.com" />
          <div className="flex justify-end">
            <Btn primary busy={busy === 'tscompat'} disabled={list.join(',') === (ts.control_hosts || []).join(',')} onClick={() => save({ control_hosts: list }, '控制服务器已更新')}>
              保存
            </Btn>
          </div>
        </div>
      </div>
    </Card>
  )
}

interface ImportPreview {
  digest: string
  restart_required: boolean
  counts: Record<string, { before: number; after: number }> | null
  changed_fields: string[] | null
  warnings: string[] | null
}

function BackupCard() {
  const { notify } = useShell()
  const [busy, setBusy] = useState('')
  const [full, setFull] = useState(false)
  const [pending, setPending] = useState<{ text: string; name: string; preview: ImportPreview } | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)

  const exportCfg = async () => {
    setBusy('export')
    try {
      await downloadRaw(`/config/export${full ? '?mask_tokens=false' : ''}`, 'proxyd-config.yaml')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }

  const pick = async (file: File) => {
    const text = await file.text()
    setBusy('preview')
    try {
      const res = await fetch(`${BASE}/config/import/preview`, { method: 'POST', headers: { 'Content-Type': 'application/yaml' }, body: text })
      const data = await res.json()
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`)
      setPending({ text, name: file.name, preview: data })
    } catch (e: any) {
      notify(`预检失败：${e.message}`, true)
    } finally {
      setBusy('')
      if (fileRef.current) fileRef.current.value = ''
    }
  }

  const doImport = async () => {
    if (!pending) return
    setBusy('import')
    try {
      const res = await fetch(`${BASE}/config/import`, { method: 'POST', headers: { 'Content-Type': 'application/yaml', 'X-Proxyd-Config-Digest': pending.preview.digest }, body: pending.text })
      const data = await res.json()
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`)
      notify(data.message || '配置已导入，请重启 proxyd 后生效')
      setPending(null)
    } catch (e: any) {
      notify(`导入失败：${e.message}`, true)
    } finally {
      setBusy('')
    }
  }

  const p = pending?.preview
  return (
    <Card title="配置备份" icon={FileUp}>
      <div className="space-y-3 px-4 py-3 text-xs">
        <div className="flex flex-wrap items-center gap-3">
          <Btn icon={Download} busy={busy === 'export'} onClick={exportCfg}>
            导出配置
          </Btn>
          <Check checked={full} onChange={setFull}>
            包含订阅地址等敏感信息（默认打码）
          </Check>
        </div>
        <div className="flex items-center gap-3">
          <Btn icon={Upload} busy={busy === 'preview'} onClick={() => fileRef.current?.click()}>
            导入配置…
          </Btn>
          <span className="text-[11px] text-slate-500">先预检并展示影响范围，确认后写入；需重启 proxyd 生效</span>
          <input ref={fileRef} type="file" accept=".yaml,.yml,text/yaml" className="hidden" onChange={(e) => e.target.files?.[0] && pick(e.target.files[0])} />
        </div>
      </div>
      {pending && p && (
        <Modal title={`导入配置 · ${pending.name}`} onClose={() => setPending(null)}>
          {p.counts && (
            <div className="grid grid-cols-2 gap-2">
              {Object.entries(p.counts).map(([k, c]) => (
                <div key={k} className="rounded-lg border border-slate-800 px-2.5 py-1.5">
                  <span className="text-slate-500">{k}</span>{' '}
                  <span className={`font-mono ${c.before !== c.after ? 'text-amber-300' : 'text-slate-300'}`}>
                    {c.before} → {c.after}
                  </span>
                </div>
              ))}
            </div>
          )}
          {p.changed_fields && p.changed_fields.length > 0 && <div className="text-slate-300">变更字段：{p.changed_fields.join('、')}</div>}
          {p.warnings?.map((w, i) => (
            <div key={i} className="text-amber-300">
              · {w}
            </div>
          ))}
          <div className="text-[11px] text-slate-500">导入后当前配置会自动存入配置历史，可随时恢复。{p.restart_required && '需要重启 proxyd 生效。'}</div>
          <ModalActions busy={busy === 'import'} onCancel={() => setPending(null)} onOk={doImport} okLabel="确认导入" />
        </Modal>
      )}
    </Card>
  )
}

interface Version {
  id: string
  created_at: string
  reason: string
  sections: string[] | null
}

function HistoryCard({ active }: { active: boolean }) {
  const { notify } = useShell()
  const { data, err, load } = useProxydGet<{ versions: Version[] | null; pending_restart: boolean }>('/config/history', active)
  const [busy, setBusy] = useState('')
  const [preview, setPreview] = useState<{ v: Version; digest: string; base_digest: string; sections: string[] | null; restart_required: boolean } | null>(null)
  const enc = encodeURIComponent
  const post = async (path: string, body?: any) => {
    const res = await fetch(`${BASE}${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) })
    const d = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`)
    return d
  }
  const open = async (v: Version) => {
    setBusy('p-' + v.id)
    try {
      setPreview({ v, ...(await post(`/config/history/${enc(v.id)}/preview`)) })
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const restore = async () => {
    if (!preview) return
    setBusy('restore')
    try {
      await post(`/config/history/${enc(preview.v.id)}/restore`, { digest: preview.digest, base_digest: preview.base_digest })
      notify('已恢复该版本，重启 proxyd 后生效')
      setPreview(null)
      load()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  return (
    <Card title="配置历史" icon={History} sub={data?.pending_restart ? '有已恢复/导入的配置等待重启生效' : '每次修改配置前自动保存的版本'}>
      <div className="max-h-96 divide-y divide-slate-800 overflow-y-auto">
        {(data?.versions || []).map((v) => (
          <div key={v.id} className="flex items-center justify-between gap-3 px-4 py-2 text-xs">
            <div className="min-w-0">
              <div className="text-slate-200">
                {formatTime(v.created_at)} <span className="ml-1 text-slate-500">{v.reason}</span>
              </div>
              {v.sections && v.sections.length > 0 && <div className="truncate text-[11px] text-slate-500">涉及：{v.sections.join('、')}</div>}
            </div>
            <div className="flex shrink-0 items-center gap-0.5">
              <Btn icon={Download} onClick={() => downloadRaw(`/config/history/${enc(v.id)}/export`, 'proxyd-history.yaml').catch((e) => notify(e.message, true))} title="导出（已打码）" />
              <Btn icon={RotateCcw} busy={busy === 'p-' + v.id} onClick={() => open(v)}>
                恢复
              </Btn>
            </div>
          </div>
        ))}
        {data && !(data.versions || []).length && <Empty>暂无历史版本</Empty>}
      </div>
      <ErrorBox msg={err} />
      {preview && (
        <Modal title="恢复配置版本" onClose={() => setPreview(null)}>
          <div className="text-slate-300">
            恢复到 {formatTime(preview.v.created_at)} 的版本（{preview.v.reason}）。
          </div>
          <div className="text-slate-400">将改变：{(preview.sections || []).join('、') || '无差异'}</div>
          <div className="text-[11px] text-slate-500">当前配置会先存入历史；{preview.restart_required ? '恢复后需要重启 proxyd 生效。' : ''}</div>
          <ModalActions busy={busy === 'restore'} onCancel={() => setPreview(null)} onOk={restore} okLabel="确认恢复" danger />
        </Modal>
      )}
    </Card>
  )
}
