import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { CheckCircle2, History, Loader2, Plug, Plus, Puzzle, RefreshCw, X, XCircle, Zap } from 'lucide-react'
import { api, formatTime } from '../api'
import { InstallPanel } from './InstallPanel'
import { useEscape, ModalShell } from '@workbench/ui'
// The kernel's lazy PluginsPanel is its own chunk. (A dynamic import() of '@workbench/shell' itself would
// keep the whole package namespace in the main bundle.)
import {
  PluginsPanelLazy as PluginsPanel,
  refreshConnectors,
  usePlugins,
  useLiveEvent,
  type ConnectorState,
  AttachRuntimeLabel,
  attachChangeConfirm,
  fetchRuntime,
  runServiceActions,
  ServicesPanel,
  useConnectorStates,
  useShellChrome,
  AddConnectorWizardLazy as AddConnectorWizard,
  DynamicConnectorDetailLazy as DynamicConnectorDetail,
  DynamicConnectorListItemLazy as DynamicConnectorListItem,
} from '@workbench/shell'

export interface ConnectorField {
  key: string
  label: string
  type: 'text' | 'url' | 'password' | 'select' | 'target'
  default?: string
  placeholder?: string
  help?: string
  required?: boolean
  options?: { value: string; label: string }[]
}

export interface ConnectorServiceRef {
  kind: string
  scope: string
  ref: string
  name: string
}

export interface ConnectorStatus {
  state: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
  version?: string
  capabilities?: string[]
  checked_at?: string
}

export interface ConnectorView {
  spec: {
    id: string
    title: string
    description: string
    kind: 'http' | 'cli' | 'file'
    fields: ConnectorField[]
    services?: ConnectorServiceRef[]
    docs?: string
  }
  enabled: boolean
  /** dashbord can install (or adopt an existing install of) the tool on this machine. */
  installable?: boolean
  settings: Record<string, string>
  secrets_set: string[]
  status: ConnectorStatus
  updated_at: string
}

interface Delivery {
  at: string
  type: string
  source: string
  summary: string
  subscriber: string
  ok: boolean
  message: string
  duration: string
}

const KIND_LABEL: Record<string, string> = { http: 'HTTP API', cli: '命令行', file: '配置文件' }

export function StatusPill({ status }: { status?: ConnectorStatus }) {
  const s = status?.state || 'unknown'
  const meta: Record<string, { label: string; cls: string }> = {
    ok: { label: '已连接', cls: 'bg-tone-ok-soft text-tone-ok' },
    error: { label: '连接失败', cls: 'bg-tone-error-soft text-tone-error' },
    unknown: { label: '检测中', cls: 'bg-tone-warn-soft text-tone-warn' },
    disabled: { label: '未启用', cls: 'bg-surface-strong text-muted' },
  }
  const m = meta[s] || meta.unknown
  return <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${m.cls}`}>{m.label}</span>
}

interface Props {
  focus?: string
  onClose: () => void
  onChanged: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

const CapabilityBusPanel = lazy(() => import('./CapabilityBusPanel').then((m) => ({ default: m.CapabilityBusPanel })))

/**
 * 扩展中心: external tools (configure, test and enable integrations; the cross-module event log) and
 * frontend plugins. focus "plugins" / "plugin:<id>" opens the plugins tab (on that plugin);
 * "connector:<id>" opens a dynamic external connector, "connector:new" the add wizard.
 */
export function ConnectorsModal({ focus, onClose, onChanged, onNotify }: Props) {
  const pluginFocus = focus === 'plugins' || focus?.startsWith('plugin:')
  const busFocus = focus === 'bus'
  const [section, setSection] = useState<'connectors' | 'plugins' | 'bus'>(busFocus ? 'bus' : pluginFocus ? 'plugins' : 'connectors')
  useEffect(() => {
    if (focus === 'bus') setSection('bus')
    else if (focus === 'plugins' || focus?.startsWith('plugin:')) setSection('plugins')
  }, [focus])
  const [list, setList] = useState<ConnectorView[] | null>(null)
  // Selection: a builtin integration ID, "dyn:<id>" for a dynamic connector, or "add".
  const [selected, setSelected] = useState<string>(
    pluginFocus || busFocus ? '' : focus === 'connector:new' ? 'add' : focus?.startsWith('connector:') ? 'dyn:' + focus.slice(10) : focus || '',
  )
  const { connectors: dynamic, connectorsLoaded } = usePlugins()
  useEffect(() => {
    void refreshConnectors()
  }, [])
  // Pending registrations (synced from other devices) first, then by name.
  const dynList = useMemo(() => [...dynamic].sort((a, b) => Number(b.local_state.startsWith('pending')) - Number(a.local_state.startsWith('pending')) || a.name.localeCompare(b.name)), [dynamic])
  const currentDyn = selected.startsWith('dyn:') ? dynamic.find((c) => 'dyn:' + c.id === selected) : undefined
  const [view, setView] = useState<'config' | 'log'>('config')
  const [hosts, setHosts] = useState<{ id: string; name: string; host: string }[]>([])
  useEscape(true, onClose)

  const load = useCallback(async () => {
    try {
      const res = await api<{ connectors: ConnectorView[] }>('/api/connectors')
      setList(res.connectors)
      setSelected((cur) => cur || res.connectors[0]?.spec.id || '')
    } catch (e: any) {
      onNotify(`加载外部工具失败：${e.message}`, true)
    }
  }, [onNotify])

  useEffect(() => {
    load()
    api<{ id: string; name: string; host: string }[]>('/api/hosts')
      .then((h) => setHosts(Array.isArray(h) ? h : []))
      .catch(() => {})
  }, [load])

  const current = list?.find((c) => c.spec.id === selected) || null
  useEffect(() => {
    // A dynamic connector deleted elsewhere (or from sync) leaves the selection dangling.
    if (connectorsLoaded && selected.startsWith('dyn:') && !currentDyn) setSelected(list?.[0]?.spec.id || '')
  }, [connectorsLoaded, selected, currentDyn, list])
  const [states, reloadStates] = useConnectorStates(list)
  const stateOf = (id: string) => states?.find((s) => s.id === id)
  // Runtime can change outside the dialog (a service stopped from 本机服务, a tool crashing).
  useLiveEvent((m) => {
    if (m.type === 'connector.service' || m.type === 'connector.status' || m.type === 'local.service.state' || m.type === 'summary.invalidate') reloadStates()
  })

  return (
    <ModalShell>
      <div className="flex h-[min(680px,92dvh)] w-full max-w-4xl flex-col overflow-hidden rounded-xl border border-hairline bg-canvas shadow-2xl sm:h-[min(680px,90dvh)]">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2 sm:gap-3">
            <span className="font-semibold text-ink">扩展中心</span>
            <div role="tablist" className="flex items-center gap-0.5 rounded-lg bg-surface-sunken p-0.5">
              {(
                [
                  ['connectors', '外部连接器', Plug],
                  ['plugins', '前端插件', Puzzle],
                  ['bus', '能力与插槽总线', Zap],
                ] as const
              ).map(([id, label, Icon]) => (
                <button
                  key={id}
                  type="button"
                  role="tab"
                  aria-selected={section === id}
                  onClick={() => setSection(id)}
                  className={`flex h-7 items-center gap-1.5 rounded-md px-2.5 text-[12.5px] transition ${section === id ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
                >
                  <Icon className={`h-3.5 w-3.5 ${section === id ? 'text-primary' : ''}`} />
                  {label}
                </button>
              ))}
            </div>
            <span className="hidden truncate text-[12px] font-normal text-muted md:inline">
              {section === 'bus' ? '双向模块能力契约（CapabilityBroker）、类型化扩展槽与按需懒激活实时拓扑' : section === 'connectors' ? '独立运行的外部程序，经 API 接入 Dashbord，可注入自己的界面' : '在面板里运行的扩展：页面、工作台组件、右侧面板与笔记引用'}
            </span>
          </div>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        {section === 'bus' ? (
          <Suspense fallback={<Loader2 className="m-5 h-4 w-4 animate-spin text-muted" />}>
            <CapabilityBusPanel />
          </Suspense>
        ) : section === 'plugins' ? (
          <>
          <details className="max-h-[32dvh] shrink-0 overflow-auto border-b border-hairline-soft bg-surface px-5 py-2 text-xs">
            <summary className="cursor-pointer font-medium text-ink">官方精选 · 2 个随附插件</summary>
            <p className="my-2 text-muted">下载安装包后，选择「安装插件」中的本地 ZIP，核对权限后确认安装。</p>
            <div className="mb-1 grid gap-2 sm:grid-cols-2">
              <a className="rounded-lg border border-hairline p-3 hover:border-primary" href="/featured/activity-heatmap.zip" download>
                <strong>活动轨迹 · 下载 ZIP ↓</strong>
                <p className="mt-1 text-muted">用热力图查看每日活跃时段。仅申请插件存储权限。</p>
              </a>
              <a className="rounded-lg border border-hairline p-3 hover:border-primary" href="/featured/pomodoro-player.zip" download>
                <strong>番茄专注 · 下载 ZIP ↓</strong>
                <p className="mt-1 text-muted">专注计时与日程联动。申请存储、通知、活动与日程写入权限。</p>
              </a>
            </div>
          </details>
          <Suspense fallback={<Loader2 className="m-5 h-4 w-4 animate-spin text-muted" />}>
            <PluginsPanel focus={focus?.startsWith('plugin:') ? focus.slice(7) : undefined} />
          </Suspense>
          </>
        ) : (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <div className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-hairline-soft p-2 md:w-56 md:flex-col md:items-stretch md:space-y-1 md:overflow-y-auto md:border-b-0 md:border-r md:p-2.5">
            {!list && <Loader2 className="m-3 h-4 w-4 animate-spin text-muted" />}
            {list?.map((c) => (
              <button
                key={c.spec.id}
                type="button"
                onClick={() => {
                  setSelected(c.spec.id)
                  setView('config')
                }}
                className={`shrink-0 rounded-lg px-3 py-2 text-left text-xs transition md:w-full ${
                  view === 'config' && c.spec.id === selected ? 'bg-surface-strong text-ink' : 'text-body hover:bg-surface-strong'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate font-semibold">{c.spec.title}</span>
                  {!stateOf(c.spec.id) && <StatusPill status={c.enabled ? c.status : { state: 'disabled' }} />}
                </div>
                {stateOf(c.spec.id) && (
                  <div className="mt-0.5 hidden md:block">
                    <AttachRuntimeLabel state={stateOf(c.spec.id)!} compact />
                  </div>
                )}
                <div className="mt-0.5 hidden text-[11px] text-muted md:block">{KIND_LABEL[c.spec.kind] || c.spec.kind}</div>
              </button>
            ))}
            <div className="hidden px-3 pb-0.5 pt-3 text-[11px] font-medium text-muted-soft md:block">外部程序</div>
            <Suspense fallback={null}>
              {dynList.map((c) => (
                <DynamicConnectorListItem
                  key={c.id}
                  c={c}
                  active={view === 'config' && selected === 'dyn:' + c.id}
                  onSelect={() => {
                    setSelected('dyn:' + c.id)
                    setView('config')
                  }}
                />
              ))}
            </Suspense>
            <button
              type="button"
              onClick={() => {
                setSelected('add')
                setView('config')
              }}
              className={`flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-dashed px-3 py-2 text-left text-xs transition md:w-full ${
                view === 'config' && selected === 'add' ? 'border-primary text-primary' : 'border-hairline text-muted hover:border-hairline-strong hover:text-ink'
              }`}
            >
              <Plus className="h-3.5 w-3.5" /> 添加外部连接器
            </button>
            <div className="my-2 hidden border-t border-hairline-soft md:block" />
            <button
              type="button"
              onClick={() => setView('log')}
              className={`flex shrink-0 items-center gap-2 whitespace-nowrap rounded-lg px-3 py-2 text-left text-xs transition md:w-full ${
                view === 'log' ? 'bg-surface-strong text-ink' : 'text-muted hover:bg-surface-strong'
              }`}
            >
              <History className="h-3.5 w-3.5" /> 联动记录
            </button>
          </div>

          <div className="min-w-0 flex-1 overflow-y-auto p-4 sm:p-5">
            <Suspense fallback={<Loader2 className="m-5 h-4 w-4 animate-spin text-muted" />}>
            {view === 'log' ? (
              <EventLog />
            ) : selected === 'add' ? (
              <AddConnectorWizard
                onDone={(id) => {
                  setSelected('dyn:' + id)
                  onChanged()
                }}
                onCancel={() => setSelected(list?.[0]?.spec.id || '')}
                onNotify={onNotify}
              />
            ) : currentDyn ? (
              <DynamicConnectorDetail
                key={currentDyn.id}
                c={currentDyn}
                onRemoved={() => {
                  setSelected(list?.[0]?.spec.id || '')
                  onChanged()
                }}
                onNotify={onNotify}
              />
            ) : current ? (
              <ConnectorForm
                key={current.spec.id + current.updated_at}
                view={current}
                state={stateOf(current.spec.id)}
                reloadStates={reloadStates}
                hosts={hosts}
                onSaved={(v) => {
                  setList((prev) => prev?.map((x) => (x.spec.id === v.spec.id ? v : x)) || null)
                  onChanged()
                }}
                onReload={() => {
                  load()
                  onChanged()
                }}
                onNotify={onNotify}
              />
            ) : null}
            </Suspense>
          </div>
        </div>
        )}
      </div>
    </ModalShell>
  )
}

function ConnectorForm({
  view,
  state,
  reloadStates,
  hosts,
  onSaved,
  onReload,
  onNotify,
}: {
  view: ConnectorView
  state?: ConnectorState
  reloadStates: () => void
  hosts: { id: string; name: string; host: string }[]
  onSaved: (v: ConnectorView) => void
  onReload: () => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const { spec } = view
  const [enabled, setEnabled] = useState(view.enabled)
  const [values, setValues] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = {}
    for (const f of spec.fields) if (f.type !== 'password') out[f.key] = view.settings[f.key] ?? ''
    return out
  })
  const [secrets, setSecrets] = useState<Record<string, string>>({})
  const [clear, setClear] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<ConnectorStatus | null>(null)

  const body = useMemo(
    () => ({ enabled, settings: values, secrets, clear_secrets: clear }),
    [enabled, values, secrets, clear],
  )

  const test = async () => {
    setTesting(true)
    setTestResult(null)
    try {
      setTestResult(await api<ConnectorStatus>(`/api/connectors/${spec.id}/test`, { method: 'POST', body: JSON.stringify(body) }))
    } catch (e: any) {
      setTestResult({ state: 'error', message: e.message })
    } finally {
      setTesting(false)
    }
  }

  const { confirm } = useShellChrome()

  const persist = async (): Promise<boolean> => {
    try {
      const v = await api<ConnectorView>(`/api/connectors/${spec.id}`, { method: 'PUT', body: JSON.stringify(body) })
      onSaved(v)
      if (view.enabled && !enabled) onNotify(`已停用 ${spec.title} 接入`)
      else onNotify(enabled ? `${spec.title} 已保存并启用` : `${spec.title} 已保存（未启用）`)
      return true
    } catch (e: any) {
      onNotify(`保存失败：${e.message}`, true)
      return false
    }
  }

  const save = async () => {
    setSaving(true)
    try {
      // Changing 接入 asks first: detaching never stops the tool unless explicitly ticked; attaching a
      // tool whose service is stopped offers to start it.
      if (view.enabled !== enabled && spec.services?.length) {
        const info = await fetchRuntime(spec.id).catch(() => null)
        const dialog = attachChangeConfirm({
          title: spec.title,
          enabling: enabled,
          info,
          onConfirm: async (actions) => {
            // Start before attaching (so the first health check can pass); stop after detaching.
            if (enabled) await runServiceActions(spec.id, actions, onNotify)
            const ok = await persist()
            if (ok && !enabled) await runServiceActions(spec.id, actions, onNotify)
            reloadStates()
          },
        })
        if (dialog) {
          confirm(dialog)
          return
        }
      }
      await persist()
      reloadStates()
    } finally {
      setSaving(false)
    }
  }

  const st = view.enabled ? view.status : { state: 'disabled' as const }

  return (
    <div className="space-y-4 text-xs">
      <div className="flex items-start justify-between gap-4">
        <div>
          <div className="flex items-center gap-2 text-sm font-semibold text-ink">
            {spec.title} {state ? <AttachRuntimeLabel state={state} /> : <StatusPill status={st} />}
          </div>
          <div className="mt-1 text-muted">{spec.description}</div>
          {view.enabled && view.status.message && (
            <div className={`mt-1 ${view.status.state === 'error' ? 'text-tone-error' : 'text-muted'}`}>{view.status.message}</div>
          )}
          {view.status.version && <div className="mt-1 text-muted">版本 {view.status.version}</div>}
        </div>
        <label className="flex shrink-0 cursor-pointer items-center gap-2 rounded-lg border border-hairline px-3 py-2">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} className="" />
          <span className="font-medium text-ink">启用</span>
        </label>
      </div>

      {view.installable && !(view.enabled && view.status.state === 'ok') && (
        <InstallPanel id={spec.id} title={spec.title} autoStart={enabled && !view.enabled} onInstalled={onReload} onNotify={onNotify} />
      )}

      <ServicesPanel
        id={spec.id}
        title={spec.title}
        runtime={state?.runtime}
        confirm={confirm}
        notify={onNotify}
        onChanged={reloadStates}
      />

      {spec.docs && <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">{spec.docs}</div>}

      <div className="space-y-3">
        {spec.fields.map((f) => (
          <div key={f.key}>
            <label className="ui-label">
              {f.label}
              {f.required && <span className="text-tone-error"> *</span>}
            </label>
            {f.type === 'password' ? (
              <div className="flex gap-2">
                <input
                  type="password"
                  autoComplete="new-password"
                  className="ui-input"
                  value={secrets[f.key] || ''}
                  placeholder={view.secrets_set.includes(f.key) && !clear.includes(f.key) ? '已保存（留空保持不变）' : f.placeholder || ''}
                  onChange={(e) => {
                    setSecrets((s) => ({ ...s, [f.key]: e.target.value }))
                    setClear((c) => c.filter((k) => k !== f.key))
                  }}
                />
                {view.secrets_set.includes(f.key) && (
                  <button
                    type="button"
                    onClick={() => {
                      setClear((c) => (c.includes(f.key) ? c : [...c, f.key]))
                      setSecrets((s) => ({ ...s, [f.key]: '' }))
                    }}
                    className="shrink-0 rounded-lg px-2 text-[12px] text-tone-error hover:bg-tone-error-soft"
                  >
                    {clear.includes(f.key) ? '将清除' : '清除'}
                  </button>
                )}
              </div>
            ) : f.type === 'select' ? (
              <select className="ui-select" value={values[f.key] || f.default || ''} onChange={(e) => setValues((v) => ({ ...v, [f.key]: e.target.value }))}>
                {f.options?.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
            ) : f.type === 'target' ? (
              <select className="ui-select" value={values[f.key] || f.default || ''} onChange={(e) => setValues((v) => ({ ...v, [f.key]: e.target.value }))}>
                {!f.default && <option value="">未设置</option>}
                <option value="local">本机（运行 Dashbord 的机器）</option>
                {hosts.map((h) => (
                  <option key={h.id} value={`host:${h.id}`}>
                    {h.name}（{h.host}，经 SSH）
                  </option>
                ))}
              </select>
            ) : (
              <input
                className="ui-input"
                value={values[f.key] || ''}
                placeholder={f.placeholder || f.default || ''}
                onChange={(e) => setValues((v) => ({ ...v, [f.key]: e.target.value }))}
              />
            )}
            {f.help && <div className="mt-1 text-[12px] text-muted">{f.help}</div>}
          </div>
        ))}
      </div>

      {testResult && (
        <div
          className={`flex items-start gap-2 rounded-lg border p-3 ${
            testResult.state === 'ok' ? 'border-hairline bg-tone-ok-soft text-tone-ok' : 'border-hairline bg-tone-error-soft text-tone-error'
          }`}
        >
          {testResult.state === 'ok' ? <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0" /> : <XCircle className="mt-0.5 h-4 w-4 shrink-0" />}
          <div>
            <div className="font-medium">{testResult.state === 'ok' ? '连接成功' : '连接失败'}</div>
            {testResult.version && <div className="text-[12px] opacity-80">版本 {testResult.version}</div>}
            {testResult.message && <div className="text-[12px] opacity-80">{testResult.message}</div>}
          </div>
        </div>
      )}

      <div className="flex justify-end gap-2 border-t border-hairline-soft pt-4">
        <button
          type="button"
          onClick={test}
          disabled={testing}
          className="ui-btn ui-btn-lg disabled:opacity-50"
        >
          {testing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          测试连接
        </button>
        <button
          type="button"
          onClick={save}
          disabled={saving}
          className="ui-btn ui-btn-primary"
        >
          {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          保存
        </button>
      </div>
    </div>
  )
}

function EventLog() {
  const [items, setItems] = useState<Delivery[] | null>(null)
  const load = useCallback(() => {
    api<{ deliveries: Delivery[] }>('/api/events/log')
      .then((r) => setItems(r.deliveries || []))
      .catch(() => setItems([]))
  }, [])
  useEffect(() => {
    load()
  }, [load])
  return (
    <div className="space-y-3 text-xs">
      <div className="flex items-center justify-between">
        <div>
          <div className="text-sm font-semibold text-ink">联动记录</div>
          <div className="mt-0.5 text-muted">模块之间的自动联动（例如安装 Headscale 后写入 proxyd），最近 200 条，重启后清空</div>
        </div>
        <button type="button" onClick={load} className="rounded-lg p-1.5 text-muted hover:bg-surface-strong hover:text-ink" title="刷新">
          <RefreshCw className="h-3.5 w-3.5" />
        </button>
      </div>
      {!items && <Loader2 className="h-4 w-4 animate-spin text-muted" />}
      {items?.length === 0 && <div className="rounded-lg border border-dashed border-hairline-soft p-6 text-center text-muted">暂无联动记录</div>}
      {items?.map((d, i) => (
        <div key={i} className="rounded-lg border border-hairline-soft bg-surface p-3">
          <div className="flex items-center justify-between gap-2">
            <div className="flex min-w-0 items-center gap-2">
              {d.ok ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-tone-ok" /> : <XCircle className="h-3.5 w-3.5 shrink-0 text-tone-error" />}
              <span className="truncate font-medium text-ink">{d.subscriber}</span>
            </div>
            <span className="shrink-0 text-[11px] text-muted">
              {formatTime(d.at)} · {d.duration}
            </span>
          </div>
          <div className="mt-1 text-muted">{d.summary}</div>
          <div className={`mt-0.5 ${d.ok ? 'text-muted' : 'text-tone-error'}`}>{d.message}</div>
        </div>
      ))}
    </div>
  )
}
