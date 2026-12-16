import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, CheckCircle2, FileInput, Loader2, Save, Search } from 'lucide-react'
import { api } from '../../../api'
import { useShell } from '../../../shell/context'
import { Notice, Segmented, Tag } from '../../../ui/kit'
import { HostLink, Modal, type FrpClient } from './FrpPages'

// ---------- types (internal/modules/frp/localimport.go) ----------

export interface LocalDetection {
  binaries: { path: string; version: string; usable: boolean; note?: string }[]
  instances: { kind: string; ref: string; label: string; config: string; active: boolean; needs_root: boolean; detail?: string }[]
  configs: { path: string; source: string }[]
  managed: boolean
}

interface ImportPlan {
  client: {
    format: string
    server_addr: string
    server_port: number
    auth_method: string
    has_token: boolean
    user: string
    proxies: { name: string; type: string; local_ip: string; local_port: number; remote_port?: number; subdomain?: string; custom_domains?: string[]; plugin?: string; plugin_path?: string }[]
    kept: string[]
    warnings: string[]
  }
  extra: string
  server_id: string
  server_label: string
  server_kind: 'managed' | 'adopted' | 'external' | 'new'
  server_host_id?: string
  server_host_name?: string
  error?: string
}

const SERVER_KIND: Record<ImportPlan['server_kind'], string> = {
  managed: '连接到 Dashbord 安装的服务端',
  adopted: '连接到已接管的服务端',
  external: '连接到已登记的外部服务端',
  new: '服务端不在 Dashbord 中，将登记为外部服务端（只记录地址和 Token）',
}

const instanceKey = (i: LocalDetection['instances'][number]) => `${i.kind}:${i.ref}`

/**
 * Imports an frpc this machine already runs: its tunnels become Dashbord tunnels, everything
 * else is kept verbatim, the installed frpc binary can be reused, and the original instance is
 * stopped so the two do not conflict.
 */
export function LocalImportModal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [det, setDet] = useState<LocalDetection | null>(null)
  const [detErr, setDetErr] = useState('')
  const [source, setSource] = useState<'file' | 'paste'>('file')
  const [path, setPath] = useState('')
  const [content, setContent] = useState('')
  const [format, setFormat] = useState('toml')
  const [plan, setPlan] = useState<ImportPlan | null>(null)
  const [planErr, setPlanErr] = useState('')
  const [parsing, setParsing] = useState(false)
  const [bin, setBin] = useState('')
  const [version, setVersion] = useState('latest')
  const [adminPort, setAdminPort] = useState('7400')
  const [stop, setStop] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [err, setErr] = useState('')
  const [result, setResult] = useState<{ warnings: string[] } | null>(null)

  useEffect(() => {
    api<LocalDetection>('/api/frp/local/detect')
      .then((d) => {
        setDet(d)
        setPath(d.configs[0]?.path || '')
        setBin(d.binaries.find((b) => b.usable)?.path || '')
        if (!d.configs.length) setSource('paste')
      })
      .catch((e) => setDetErr(e.message))
  }, [])

  // Stop by default every running instance that uses the imported file.
  useEffect(() => {
    if (!det) return
    const target = source === 'file' ? path.trim() : ''
    setStop(new Set(det.instances.filter((i) => i.active && target && i.config === target).map(instanceKey)))
  }, [det, path, source])

  const src = () => (source === 'file' ? { path: path.trim() } : { content, format })

  const parse = async () => {
    setParsing(true)
    setPlan(null)
    setPlanErr('')
    try {
      setPlan(await api<ImportPlan>('/api/frp/local/import/preview', { method: 'POST', body: JSON.stringify(src()) }))
    } catch (e: any) {
      setPlanErr(e.message)
    } finally {
      setParsing(false)
    }
  }

  const running = useMemo(() => (det?.instances || []).filter((i) => i.active), [det])
  const unstopped = running.filter((i) => !stop.has(instanceKey(i)))

  const doImport = async () => {
    setBusy(true)
    setErr('')
    setLog(['正在导入...'])
    try {
      const r = await fetch('/api/frp/local/import', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...src(), bin_path: bin, version, admin_port: Number(adminPort) || 7400, stop: [...stop] }),
      })
      const body = await r.json().catch(() => ({}))
      setLog(body.log || [])
      if (!r.ok) {
        setErr(body.error || `HTTP ${r.status}`)
        return
      }
      setResult({ warnings: body.warnings || [] })
      notify('已导入本机 frpc')
      onDone()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const reset = () => {
    setPlan(null)
    setPlanErr('')
  }

  return (
    <Modal title="导入本机已有的 frpc" onClose={busy ? () => {} : onClose} wide>
      {detErr ? (
        <Notice tone="error">{detErr}</Notice>
      ) : !det ? (
        <div className="flex items-center gap-2 text-muted">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在查找本机的 frpc、配置文件和运行中的实例...
        </div>
      ) : result ? (
        <div className="space-y-3">
          <Notice tone={result.warnings.length ? 'warn' : 'ok'}>
            {result.warnings.length ? result.warnings.join('\n') : '导入完成，本机 frpc 已由 Dashbord 管理。'}
          </Notice>
          <pre className="max-h-64 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-body">{log.join('\n')}</pre>
          <div className="flex justify-end">
            <button className="ui-btn ui-btn-primary" onClick={onClose}>
              完成
            </button>
          </div>
        </div>
      ) : (
        <fieldset disabled={busy} className="space-y-4">
          <p className="text-muted">
            读取已有的 frpc 配置：普通的 tcp / udp / http 隧道变成 Dashbord 中可编辑的隧道，其余内容（visitor、插件、加密压缩、传输选项、includes 等）原样保留，
            所以导入后行为与原来一致。原配置文件不会被修改。
          </p>

          {/* 1. source */}
          <section className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-[13px] font-semibold text-ink">1. 配置来源</span>
              <Segmented
                value={source}
                onChange={(v) => {
                  setSource(v)
                  reset()
                }}
                options={[
                  { value: 'file', label: '本机文件' },
                  { value: 'paste', label: '粘贴内容' },
                ]}
              />
            </div>
            {source === 'file' ? (
              <>
                {det.configs.length > 0 && (
                  <div className="space-y-1">
                    {det.configs.map((c) => (
                      <label key={c.path} className="flex items-center gap-2 text-body">
                        <input
                          type="radio"
                          checked={path === c.path}
                          onChange={() => {
                            setPath(c.path)
                            reset()
                          }}
                        />
                        <span className="font-mono">{c.path}</span>
                        <Tag>{c.source}</Tag>
                      </label>
                    ))}
                  </div>
                )}
                <input
                  className="ui-input font-mono"
                  value={path}
                  onChange={(e) => {
                    setPath(e.target.value)
                    reset()
                  }}
                  placeholder="配置文件绝对路径，如 /opt/homebrew/etc/frp/frpc.toml"
                />
              </>
            ) : (
              <>
                <div className="flex items-center gap-2">
                  <span className="text-muted">格式</span>
                  <select
                    className="ui-input w-auto"
                    value={format}
                    onChange={(e) => {
                      setFormat(e.target.value)
                      reset()
                    }}
                  >
                    <option value="toml">TOML</option>
                    <option value="yaml">YAML</option>
                    <option value="json">JSON</option>
                    <option value="ini">INI（旧版）</option>
                  </select>
                </div>
                <textarea
                  className="ui-input h-40 font-mono text-[12px]"
                  value={content}
                  onChange={(e) => {
                    setContent(e.target.value)
                    reset()
                  }}
                  placeholder={'serverAddr = "frp.example.com"\nserverPort = 7000\nauth.token = "..."\n\n[[proxies]]\n...'}
                  spellCheck={false}
                />
              </>
            )}
            <div className="flex justify-end">
              <button type="button" className="ui-btn" disabled={parsing || (source === 'file' ? !path.trim() : !content.trim())} onClick={parse}>
                {parsing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />} 解析
              </button>
            </div>
            {planErr && <Notice tone="error">{planErr}</Notice>}
          </section>

          {plan && <PlanView plan={plan} onNavigate={onClose} />}

          {plan && !plan.error && (
            <>
              {/* 2. binary */}
              <section className="space-y-2">
                <span className="text-[13px] font-semibold text-ink">2. 使用哪个 frpc</span>
                <select className="ui-input" value={bin} onChange={(e) => setBin(e.target.value)}>
                  {det.binaries.map((b) => (
                    <option key={b.path} value={b.path} disabled={!b.usable}>
                      已安装的 {b.path}
                      {b.version ? ` (v${b.version})` : ''}
                      {!b.usable ? ' — 版本过旧，需 ≥ 0.52' : ''}
                    </option>
                  ))}
                  <option value="">下载官方版本到 Dashbord 数据目录</option>
                </select>
                <div className="grid grid-cols-2 gap-3">
                  {!bin && (
                    <div>
                      <label className="ui-label">frp 版本</label>
                      <input className="ui-input font-mono" value={version} onChange={(e) => setVersion(e.target.value)} />
                    </div>
                  )}
                  <div>
                    <label className="ui-label">本地管理端口（仅 127.0.0.1）</label>
                    <input className="ui-input font-mono" value={adminPort} onChange={(e) => setAdminPort(e.target.value)} />
                  </div>
                </div>
                <div className="text-[12px] text-muted">
                  Dashbord 用这个 frpc 以用户服务运行（{navigator.platform.toLowerCase().includes('mac') ? 'LaunchAgent' : 'systemd --user'}
                  ），配置写在 Dashbord 数据目录；不会改动、也不会删除你安装的 frpc。
                </div>
              </section>

              {/* 3. original instances */}
              <section className="space-y-2">
                <span className="text-[13px] font-semibold text-ink">3. 原有的 frpc</span>
                {det.instances.length === 0 ? (
                  <div className="flex items-center gap-2 text-muted">
                    <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" /> 没有发现正在运行的 frpc
                  </div>
                ) : (
                  <>
                    <div className="text-[12px] text-muted">
                      两个 frpc 同时运行同样的隧道会冲突（服务端拒绝重名 / 端口被占用）。勾选的实例会在启动 Dashbord 的 frpc 前停止并禁用自启；导入失败时自动恢复（独立进程除外）。
                    </div>
                    {det.instances.map((i) => (
                      <label key={instanceKey(i)} className="flex items-start gap-2 text-body">
                        <input
                          type="checkbox"
                          className="mt-0.5"
                          checked={stop.has(instanceKey(i))}
                          onChange={(e) =>
                            setStop((s) => {
                              const n = new Set(s)
                              if (e.target.checked) n.add(instanceKey(i))
                              else n.delete(instanceKey(i))
                              return n
                            })
                          }
                        />
                        <span className="min-w-0">
                          <span className="font-medium">停止 {i.label}</span>
                          <span className="ml-1.5 text-muted">{i.active ? '运行中' : '未运行'}</span>
                          {i.config && <span className="ml-1.5 font-mono text-muted">{i.config}</span>}
                          {i.needs_root && <span className="ml-1.5 text-tone-warn">需要 sudo（使用「本机服务」中保存的 sudo 密码）</span>}
                        </span>
                      </label>
                    ))}
                    {unstopped.length > 0 && (
                      <Notice tone="warn">
                        仍有 {unstopped.length} 个 frpc 会继续运行；如果它们使用同样的隧道，导入后会冲突。
                      </Notice>
                    )}
                  </>
                )}
              </section>

              {log.length > 0 && (
                <pre className="max-h-48 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-body">{log.join('\n')}</pre>
              )}
              {err && <Notice tone="error">{err}</Notice>}
              <div className="flex justify-end">
                <button className="ui-btn ui-btn-primary" disabled={busy} onClick={doImport}>
                  {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FileInput className="h-3.5 w-3.5" />} 导入并启动
                </button>
              </div>
            </>
          )}
        </fieldset>
      )}
    </Modal>
  )
}

function PlanView({ plan, onNavigate }: { plan: ImportPlan; onNavigate: () => void }) {
  const c = plan.client
  const [showExtra, setShowExtra] = useState(false)
  return (
    <section className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
      <div className="grid grid-cols-2 gap-x-3 gap-y-1 text-body">
        <span>
          服务端：<span className="font-mono">{c.server_addr}:{c.server_port}</span>
        </span>
        <span>
          认证：{c.auth_method}
          {c.auth_method === 'token' ? (c.has_token ? '（有 Token）' : '（无 Token）') : ''}
        </span>
        <span>user：{c.user ? <span className="font-mono">{c.user}</span> : '无（隧道名不加前缀，与原来一致）'}</span>
        <span>格式：{c.format.toUpperCase()}</span>
        <span className="col-span-2 text-muted">
          {SERVER_KIND[plan.server_kind]}
          {plan.server_kind !== 'new' &&
            (plan.server_host_id && plan.server_host_name ? (
              <>
                ：<HostLink hostId={plan.server_host_id} name={plan.server_host_name} onNavigate={onNavigate} />（{c.server_addr}:{c.server_port}）
              </>
            ) : (
              `：${plan.server_label}`
            ))}
        </span>
      </div>
      {plan.error && (
        <div className="flex items-start gap-2 text-tone-error">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" /> {plan.error}
        </div>
      )}
      <div>
        <div className="mb-1 font-medium text-ink">由 Dashbord 管理的隧道（{c.proxies.length}）</div>
        {c.proxies.length === 0 ? (
          <div className="text-muted">无</div>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {c.proxies.map((p) => (
              <Tag key={p.name} mono>
                {p.name} · {p.type} {p.plugin && p.plugin !== 'http2https' ? p.plugin_path || p.plugin : `${p.local_ip}:${p.local_port}`} → {p.remote_port ? `:${p.remote_port}` : p.subdomain ? `${p.subdomain}.*` : p.custom_domains?.[0]}
              </Tag>
            ))}
          </div>
        )}
      </div>
      {c.kept.length > 0 && (
        <div>
          <div className="mb-1 font-medium text-ink">原样保留（{c.kept.length}）</div>
          <ul className="list-disc space-y-0.5 pl-5 text-body">
            {c.kept.map((k) => (
              <li key={k}>{k}</li>
            ))}
          </ul>
        </div>
      )}
      {c.warnings.length > 0 && (
        <ul className="space-y-0.5 text-tone-warn">
          {c.warnings.map((w) => (
            <li key={w}>· {w}</li>
          ))}
        </ul>
      )}
      {plan.extra && (
        <div>
          <button type="button" className="text-tone-info underline" onClick={() => setShowExtra((v) => !v)}>
            {showExtra ? '收起' : '查看'}原样保留的配置
          </button>
          {showExtra && (
            <pre className="mt-1.5 max-h-56 overflow-auto rounded-lg border border-hairline-soft bg-canvas p-2.5 font-mono text-[12px] text-body">{plan.extra}</pre>
          )}
        </div>
      )}
    </section>
  )
}

/** Edits the TOML a client keeps verbatim (imported visitors, plugins, transport options...). */
export function ClientExtraEditor({ client, label, onClose, onSaved }: { client: FrpClient; label: React.ReactNode; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const [text, setText] = useState(client.extra || '')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const save = async () => {
    setBusy(true)
    setErr('')
    try {
      const r = await api<{ note?: string }>(`/api/frp/clients/${client.id}/extra`, { method: 'PUT', body: JSON.stringify({ extra: text }) })
      notify(r.note || '已保存')
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title={<>附加配置 · {label}</>} onClose={busy ? () => {} : onClose} wide>
      <p className="mb-2 text-muted">
        这段 TOML 原样写入 frpc.toml（在 Dashbord 管理的隧道之前），用于 Dashbord 表单不支持的内容：visitor、插件、带额外选项的隧道、transport 设置、includes 等。
        serverAddr、auth、user、webServer、log 由 Dashbord 生成，不能在这里设置。保存后会校验并热加载，失败自动还原。
      </p>
      <textarea className="ui-input h-72 font-mono text-[12px]" value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} placeholder={'transport.protocol = "kcp"\n\n[[visitors]]\n...'} />
      {err && <div className="mt-2 whitespace-pre-wrap text-tone-error">{err}</div>}
      <div className="mt-3 flex justify-end">
        <button className="ui-btn ui-btn-primary" disabled={busy || text === (client.extra || '')} onClick={save}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存并应用
        </button>
      </div>
    </Modal>
  )
}
