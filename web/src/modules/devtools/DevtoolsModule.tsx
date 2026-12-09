import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  Bell,
  Check,
  Code2,
  Copy,
  ExternalLink,
  Folder,
  GitPullRequest,
  Globe,
  Loader2,
  Plus,
  RefreshCw,
  Save,
  Send,
  Settings,
  Sparkles,
  Terminal,
  Trash2,
  Upload,
} from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, useSettingsChanged, useShell, type CommandItem } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, StatusDot, Tag, Toolbar } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import {
  devtoolsApi,
  type DevtoolsCollection,
  type DevtoolsEnv,
  type DevtoolsFolder,
  type DevtoolsHistoryEntry,
  type DevtoolsKV,
  type DevtoolsRequest,
  type DevtoolsVar,
  type InboxItem,
  type InboxSnapshot,
  type SendResponse,
} from './api'
import { copyText, COPY_FAILED } from '../../ui/clipboard'

type TopTab = 'http' | 'github' | 'settings'
const VALID_TABS: readonly TopTab[] = ['http', 'github', 'settings']

const NAV: NavItem<TopTab>[] = [
  { id: 'http', label: 'HTTP 调试', icon: Globe },
  { id: 'github', label: 'GitHub 动态', icon: GitPullRequest },
  { id: 'settings', label: '设置', icon: Settings },
]

function emptyRequest(collectionId = ''): DevtoolsRequest {
  return {
    id: '',
    collection_id: collectionId,
    folder_id: '',
    name: '新请求',
    method: 'GET',
    url: '',
    params: [],
    headers: [],
    body: { mode: 'none', raw: '', form: [] },
    auth: { type: 'none' },
    options: { timeout_sec: 30, follow_redirects: true, insecure_tls: false, use_proxy: false },
    sort: 0,
  }
}

export function DevtoolsModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<TopTab>(() => initialTab('devtools', VALID_TABS, 'http'))
  const [rev, setRev] = useState(0)
  const reload = useCallback(() => setRev((n) => n + 1), [])

  useLiveEvent((ev) => {
    if (ev.type === 'devtools.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'devtools' && VALID_TABS.includes(h.tab as TopTab)) setTab(h.tab as TopTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (active) writeHash('devtools', tab)
  }, [active, tab])

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `devtools.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' ? '开发 · 设置' : item.label,
        sub: `开发 · ${item.label}`,
        keywords: ['devtools', '开发', item.id],
        icon: item.icon,
        module: 'devtools',
        run: () => setTab(item.id),
      })),
    [],
  )
  useRegisterCommands('devtools', commands)

  if (!active) return null

  return (
    <ShellLayout bleed={tab === 'http'} nav={<SidebarNav items={NAV} active={tab} onSelect={setTab} />}>
      {tab === 'http' && <HTTPDebuggerView rev={rev} onReload={reload} />}
      {tab === 'github' && <GitHubInboxView rev={rev} />}
      {tab === 'settings' && <DevtoolsSettingsView rev={rev} onReload={reload} />}
    </ShellLayout>
  )
}

// ---------------------------------------------------------------- HTTP Debugger

function HTTPDebuggerView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify, confirm } = useShell()
  const [collections, setCollections] = useState<DevtoolsCollection[]>([])
  const [folders, setFolders] = useState<DevtoolsFolder[]>([])
  const [requests, setRequests] = useState<DevtoolsRequest[]>([])
  const [envs, setEnvs] = useState<DevtoolsEnv[]>([])
  const [vars, setVars] = useState<DevtoolsVar[]>([])
  const [history, setHistory] = useState<DevtoolsHistoryEntry[]>([])

  const [sideTab, setSideTab] = useState<'collections' | 'history' | 'vars'>('collections')
  const [mobilePane, setMobilePane] = useState<'sidebar' | 'workbench'>('workbench')
  const [envId, setEnvId] = useState('')
  const [req, setReq] = useState<DevtoolsRequest>(emptyRequest())
  const [reqTab, setReqTab] = useState<'params' | 'headers' | 'body' | 'auth' | 'options'>('params')
  const [respTab, setRespTab] = useState<'body' | 'headers' | 'timing'>('body')
  const [sending, setSending] = useState(false)
  const [resp, setResp] = useState<SendResponse | null>(null)

  const [newColName, setNewColName] = useState('')
  const [envModal, setEnvModal] = useState(false)
  const [newEnvName, setNewEnvName] = useState('')
  const [curlModal, setCurlModal] = useState(false)
  const [curlInput, setCurlInput] = useState('')
  const [codeModal, setCodeModal] = useState<{ title: string; code: string } | null>(null)
  const [newVar, setNewVar] = useState({ key: '', value: '', secret: false })

  const load = useCallback(() => {
    devtoolsApi
      .workspace()
      .then((w) => {
        setCollections(w.collections || [])
        setFolders(w.folders || [])
        setRequests(w.requests || [])
        setEnvs(w.envs || [])
        setVars(w.vars || [])
        setHistory(w.history || [])
      })
      .catch(() => {})
  }, [])

  useEffect(load, [load, rev])

  const send = async () => {
    if (!req.url.trim()) {
      notify('请先输入请求 URL', true)
      return
    }
    setSending(true)
    try {
      const r = await devtoolsApi.send(req, envId)
      setResp(r)
      load()
    } catch (e: unknown) {
      setResp({
        status_code: 0,
        status: 'Error',
        headers: {},
        content_type: '',
        body: '',
        size_bytes: 0,
        timing: { dns_ms: 0, connect_ms: 0, tls_ms: 0, ttfb_ms: 0, total_ms: 0 },
        error: e instanceof Error ? e.message : '发送失败',
      })
    } finally {
      setSending(false)
    }
  }

  const saveCurrent = async () => {
    try {
      let colId = req.collection_id
      if (!colId) {
        if (collections.length > 0) colId = collections[0].id
        else {
          const created = await devtoolsApi.saveCollection({ name: '默认集合' })
          colId = created.id
        }
      }
      const saved = await devtoolsApi.saveRequest({ ...req, collection_id: colId })
      setReq(saved)
      notify(`已保存请求「${saved.name}」`)
      load()
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    }
  }

  // Keyboard shortcuts: Ctrl/Cmd+Enter send, Ctrl/Cmd+S save
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
        e.preventDefault()
        void send()
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        void saveCurrent()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const formattedRespBody = useMemo(() => {
    if (!resp?.body) return ''
    if (resp.content_type?.includes('json')) {
      try {
        return JSON.stringify(JSON.parse(resp.body), null, 2)
      } catch {
        return resp.body
      }
    }
    return resp.body
  }, [resp])

  const folderIds = useMemo(() => new Set(folders.map((f) => f.id)), [folders])

  return (
    <div className="flex h-full min-h-0 flex-col bg-page lg:flex-row">
      {/* Mobile pane toggle (< lg) */}
      <div className="ui-tab-bar shrink-0 lg:hidden">
        <button type="button" data-active={mobilePane === 'workbench'} onClick={() => setMobilePane('workbench')} className="ui-tab flex-1">
          请求调试
        </button>
        <button type="button" data-active={mobilePane === 'sidebar'} onClick={() => setMobilePane('sidebar')} className="ui-tab flex-1">
          集合 / 历史 / 变量
        </button>
      </div>

      {/* Left Sidebar: Collections / History / Vars */}
      <aside className={`${mobilePane === 'sidebar' ? 'flex' : 'hidden'} min-h-0 w-full flex-1 flex-col bg-surface lg:flex lg:w-[272px] lg:flex-none lg:shrink-0 lg:border-r lg:border-hairline`}>
        <div className="ui-tab-bar shrink-0">
          {[
            { id: 'collections' as const, label: '集合' },
            { id: 'history' as const, label: '历史' },
            { id: 'vars' as const, label: '环境变量' },
          ].map((t) => (
            <button key={t.id} type="button" data-active={sideTab === t.id} onClick={() => setSideTab(t.id)} className="ui-tab flex-1">
              {t.label}
            </button>
          ))}
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3 text-[12px]">
          {sideTab === 'collections' && (
            <>
              <form
                onSubmit={async (e) => {
                  e.preventDefault()
                  if (!newColName.trim()) return
                  await devtoolsApi.saveCollection({ name: newColName.trim() })
                  setNewColName('')
                  load()
                }}
                className="flex gap-1.5"
              >
                <input
                  value={newColName}
                  onChange={(e) => setNewColName(e.target.value)}
                  placeholder="新建集合…"
                  className="ui-input ui-input-sm flex-1"
                />
                <button type="submit" aria-label="创建集合" className="ui-btn ui-btn-primary">
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </form>
              <div className="grid grid-cols-2 gap-1.5">
                <button type="button" onClick={() => setReq(emptyRequest(collections[0]?.id || ''))} className="ui-btn ui-btn-sm">
                  <Plus className="h-3 w-3" /> 新请求
                </button>
                <button type="button" onClick={() => setCurlModal(true)} className="ui-btn ui-btn-sm">
                  <Upload className="h-3 w-3" /> 导入 curl
                </button>
              </div>
              {collections.length === 0 ? (
                <div className="py-8 text-center text-[12px] text-muted">暂无请求集合，输入名称回车新建</div>
              ) : (
                collections.map((c) => {
                  const colReqs = requests.filter((r) => r.collection_id === c.id)
                  const colFolders = folders.filter((f) => f.collection_id === c.id)
                  const rootReqs = colReqs.filter((r) => !r.folder_id || !folderIds.has(r.folder_id))
                  return (
                    <div key={c.id} className="space-y-1 rounded-xl border border-hairline-soft bg-canvas p-2.5">
                      <div className="flex items-center justify-between gap-1 px-1 text-[13px] font-medium text-ink">
                        <span className="truncate">{c.name}</span>
                        <div className="flex shrink-0 items-center gap-0.5">
                          <button
                            type="button"
                            aria-label="在集合中新建请求"
                            title="新建请求"
                            onClick={() => setReq(emptyRequest(c.id))}
                            className="ui-icon-btn h-6 w-6"
                          >
                            <Plus className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            aria-label="删除集合"
                            title="删除集合"
                            onClick={() =>
                              confirm({
                                title: `删除集合「${c.name}」？`,
                                description: '该集合下保存的请求也将一并删除。',
                                confirmLabel: '删除集合',
                                danger: true,
                                onConfirm: async () => {
                                  await devtoolsApi.deleteCollection(c.id)
                                  notify('已删除集合')
                                  load()
                                },
                              })
                            }
                            className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                          >
                            <Trash2 className="h-3 w-3" />
                          </button>
                        </div>
                      </div>
                      {colFolders.map((f) => (
                        <div key={f.id} className="space-y-0.5 pl-2">
                          <div className="flex items-center gap-1.5 px-1 py-0.5 text-[11px] font-medium text-muted">
                            <Folder className="h-3 w-3" /> {f.name}
                          </div>
                          {colReqs
                            .filter((r) => r.folder_id === f.id)
                            .map((r) => (
                              <button
                                key={r.id}
                                type="button"
                                onClick={() => setReq(r)}
                                className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12px] ${
                                  req.id === r.id
                                    ? 'bg-primary-soft font-medium text-primary-ink'
                                    : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                                }`}
                              >
                                <span className="w-11 shrink-0 font-mono text-[10px] font-semibold uppercase text-muted">{r.method}</span>
                                <span className="truncate">{r.name}</span>
                              </button>
                            ))}
                        </div>
                      ))}
                      {rootReqs.map((r) => (
                        <button
                          key={r.id}
                          type="button"
                          onClick={() => setReq(r)}
                          className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12px] ${
                            req.id === r.id
                              ? 'bg-primary-soft font-medium text-primary-ink'
                              : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                          }`}
                        >
                          <span className="w-11 shrink-0 font-mono text-[10px] font-semibold uppercase text-muted">{r.method}</span>
                          <span className="truncate">{r.name}</span>
                        </button>
                      ))}
                    </div>
                  )
                })
              )}
            </>
          )}

          {sideTab === 'history' && (
            <>
              <div className="flex items-center justify-between text-[11px] text-muted">
                <span>本机最近 200 次（不同步）</span>
                {history.length > 0 && (
                  <button
                    type="button"
                    onClick={() =>
                      confirm({
                        title: '清空请求历史？',
                        description: '仅清空本机调试历史，不影响已保存的集合请求。',
                        confirmLabel: '清空',
                        danger: true,
                        onConfirm: async () => {
                          await devtoolsApi.clearHistory()
                          load()
                        },
                      })
                    }
                    className="text-tone-error hover:underline"
                  >
                    清空
                  </button>
                )}
              </div>
              {history.length === 0 ? (
                <div className="py-8 text-center text-[12px] text-muted">暂无请求历史</div>
              ) : (
                history.map((h) => (
                  <button
                    key={h.id}
                    type="button"
                    onClick={() => {
                      try {
                        const parsed = JSON.parse(h.request_json)
                        setReq({ ...emptyRequest(), ...parsed, id: '' })
                      } catch {
                        setReq({ ...emptyRequest(), method: h.method, url: h.url })
                      }
                    }}
                    className="w-full space-y-1 rounded-lg border border-hairline-soft bg-canvas p-2.5 text-left transition-colors hover:border-hairline-strong"
                  >
                    <div className="flex items-center justify-between gap-2 text-[11px]">
                      <span className="font-mono font-semibold text-primary-ink">{h.method}</span>
                      <span className={`font-mono tabular-nums ${h.status_code >= 200 && h.status_code < 400 ? 'text-tone-ok' : 'text-tone-error'}`}>
                        {h.status_code || 'ERR'} · {h.duration_ms} ms
                      </span>
                    </div>
                    <div className="truncate font-mono text-[11px] text-body">{h.url}</div>
                  </button>
                ))
              )}
            </>
          )}

          {sideTab === 'vars' && (
            <div className="space-y-3">
              <div className="flex items-center justify-between text-[12px] text-muted">
                <span>作用域：{envId ? envs.find((e) => e.id === envId)?.name || '当前环境' : '全局'}</span>
                <button type="button" onClick={() => setEnvModal(true)} className="text-primary hover:underline">
                  + 新建环境
                </button>
              </div>
              <div className="space-y-1.5">
                {vars
                  .filter((v) => (envId ? v.scope === 'env' && v.scope_id === envId : v.scope === 'global'))
                  .map((v) => (
                    <div key={v.id} className="flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-canvas px-2.5 py-1.5">
                      <span className="truncate font-mono text-[11px] text-ink">
                        {v.key} = <span className="text-muted">{v.secret ? (v.has_secret ? '••••••' : '(需填写)') : v.value}</span>
                      </span>
                      <button
                        type="button"
                        aria-label="删除变量"
                        onClick={() => devtoolsApi.deleteVar(v.id).then(load)}
                        className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </div>
                  ))}
              </div>
              <div className="space-y-2 border-t border-hairline-soft pt-3">
                <input
                  value={newVar.key}
                  onChange={(e) => setNewVar({ ...newVar, key: e.target.value })}
                  placeholder="变量名（如 base_url）"
                  className="ui-input ui-input-sm font-mono"
                />
                <input
                  type={newVar.secret ? 'password' : 'text'}
                  value={newVar.value}
                  onChange={(e) => setNewVar({ ...newVar, value: e.target.value })}
                  placeholder="变量值"
                  className="ui-input ui-input-sm font-mono"
                />
                <label className="flex cursor-pointer items-center gap-2 text-[11px] text-muted">
                  <input type="checkbox" checked={newVar.secret} onChange={(e) => setNewVar({ ...newVar, secret: e.target.checked })} />
                  敏感变量（加密存储，受凭据同步开关控制）
                </label>
                <button
                  type="button"
                  disabled={!newVar.key.trim()}
                  onClick={async () => {
                    if (!newVar.key.trim()) return
                    await devtoolsApi.saveVar({
                      scope: envId ? 'env' : 'global',
                      scope_id: envId,
                      key: newVar.key.trim(),
                      value: newVar.value,
                      secret: newVar.secret,
                      enabled: true,
                    })
                    setNewVar({ key: '', value: '', secret: false })
                    notify('已添加变量')
                    load()
                  }}
                  className="ui-btn ui-btn-primary w-full"
                >
                  添加变量
                </button>
              </div>
            </div>
          )}
        </div>
      </aside>

      {/* Right Workbench */}
      <div className={`${mobilePane === 'workbench' ? 'flex' : 'hidden'} min-h-0 flex-1 flex-col overflow-hidden lg:flex`}>
        {/* Workbench Top Bar */}
        <div className="flex min-h-12 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline bg-canvas px-3 py-2 sm:flex-nowrap sm:px-4 sm:py-0">
          <input
            value={req.name}
            onChange={(e) => setReq({ ...req, name: e.target.value })}
            placeholder="请求名称"
            className="ui-input ui-input-sm min-w-[140px] flex-1 font-medium sm:w-56 sm:flex-none"
          />
          <div className="flex flex-wrap items-center gap-2">
            <select value={envId} onChange={(e) => setEnvId(e.target.value)} className="ui-select ui-select-sm w-36 sm:w-40">
              <option value="">环境：全局默认</option>
              {envs.map((e) => (
                <option key={e.id} value={e.id}>
                  环境：{e.name}
                </option>
              ))}
            </select>
            <button type="button" onClick={saveCurrent} className="ui-btn ui-btn-sm">
              <Save className="h-3.5 w-3.5" /> 保存
            </button>
            <RowMenu
              label="导入与导出"
              items={[
                {
                  label: '从 curl 导入…',
                  icon: Upload,
                  onClick: () => setCurlModal(true),
                },
                {
                  label: '导出 curl 命令',
                  icon: Terminal,
                  separator: true,
                  onClick: () => void devtoolsApi.exportCode(req, 'curl').then((r) => setCodeModal({ title: '导出 curl', code: r.code })),
                },
                {
                  label: '导出 Go net/http 代码',
                  icon: Code2,
                  onClick: () => void devtoolsApi.exportCode(req, 'go').then((r) => setCodeModal({ title: '导出 Go net/http 代码', code: r.code })),
                },
              ]}
            />
          </div>
        </div>

        {/* Request & Response Scrollable Area */}
        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-3 sm:p-4">
          {/* URL Bar */}
          <div className="flex flex-wrap gap-2 sm:flex-nowrap">
            <select
              value={req.method}
              onChange={(e) => setReq({ ...req, method: e.target.value })}
              className="ui-select w-24 shrink-0 font-mono font-semibold text-primary-ink sm:w-28"
            >
              {['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
            <input
              value={req.url}
              onChange={(e) => setReq({ ...req, url: e.target.value })}
              placeholder="http://127.0.0.1:8080/api/health 或 {{base_url}}/users"
              className="ui-input min-w-[180px] flex-1 font-mono"
            />
            <button type="button" disabled={sending} onClick={send} className="ui-btn ui-btn-primary ui-btn-lg shrink-0">
              {sending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
              {sending ? '发送中…' : '发送'}
            </button>
          </div>

          {/* Request Config Card */}
          <section className="ui-card overflow-hidden">
            <div className="ui-tab-bar">
              {(
                [
                  { id: 'params', label: `参数 (${req.params.length})` },
                  { id: 'headers', label: `请求头 (${req.headers.length})` },
                  { id: 'body', label: `请求体 (${req.body.mode})` },
                  { id: 'auth', label: `认证 (${req.auth.type})` },
                  { id: 'options', label: '选项' },
                ] as const
              ).map((t) => (
                <button key={t.id} type="button" data-active={reqTab === t.id} onClick={() => setReqTab(t.id)} className="ui-tab">
                  {t.label}
                </button>
              ))}
            </div>

            <div className="p-4 text-[13px]">
              {reqTab === 'params' && <KVTable rows={req.params} onChange={(params) => setReq({ ...req, params })} />}
              {reqTab === 'headers' && <KVTable rows={req.headers} onChange={(headers) => setReq({ ...req, headers })} />}
              {reqTab === 'body' && (
                <div className="space-y-3">
                  <Segmented
                    value={req.body.mode}
                    onChange={(mode) => setReq({ ...req, body: { ...req.body, mode } })}
                    options={[
                      { value: 'none', label: '无' },
                      { value: 'json', label: 'JSON' },
                      { value: 'raw', label: 'Raw' },
                      { value: 'urlencoded', label: 'URL Encoded' },
                      { value: 'multipart', label: 'Multipart' },
                    ]}
                  />
                  {(req.body.mode === 'json' || req.body.mode === 'raw') && (
                    <textarea
                      rows={6}
                      value={req.body.raw || ''}
                      onChange={(e) => setReq({ ...req, body: { ...req.body, raw: e.target.value } })}
                      placeholder={req.body.mode === 'json' ? '{\n  "key": "value"\n}' : '原始请求文本…'}
                      className="ui-textarea font-mono text-[13px]"
                    />
                  )}
                  {(req.body.mode === 'urlencoded' || req.body.mode === 'multipart') && (
                    <KVTable rows={req.body.form || []} onChange={(form) => setReq({ ...req, body: { ...req.body, form } })} />
                  )}
                </div>
              )}
              {reqTab === 'auth' && (
                <div className="max-w-xl space-y-3">
                  <Field label="认证方式">
                    <select
                      value={req.auth.type}
                      onChange={(e) => setReq({ ...req, auth: { ...req.auth, type: e.target.value as DevtoolsRequest['auth']['type'] } })}
                      className="ui-select w-56"
                    >
                      <option value="none">无认证</option>
                      <option value="inherit">继承集合认证</option>
                      <option value="bearer">Bearer Token</option>
                      <option value="basic">Basic Auth</option>
                      <option value="apikey">API Key</option>
                    </select>
                  </Field>
                  {req.auth.type === 'bearer' && (
                    <Field label="Bearer Token">
                      <input
                        type="password"
                        value={req.auth.secret || ''}
                        onChange={(e) => setReq({ ...req, auth: { ...req.auth, secret: e.target.value, has_secret: Boolean(e.target.value) } })}
                        placeholder={req.auth.has_secret ? '已保存（留空保持不变）' : '输入 Bearer Token'}
                        className="ui-input font-mono"
                      />
                    </Field>
                  )}
                  {req.auth.type === 'basic' && (
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <Field label="用户名">
                        <input
                          value={req.auth.username || ''}
                          onChange={(e) => setReq({ ...req, auth: { ...req.auth, username: e.target.value } })}
                          placeholder="Username"
                          className="ui-input"
                        />
                      </Field>
                      <Field label="密码">
                        <input
                          type="password"
                          value={req.auth.secret || ''}
                          onChange={(e) => setReq({ ...req, auth: { ...req.auth, secret: e.target.value, has_secret: Boolean(e.target.value) } })}
                          placeholder={req.auth.has_secret ? '已保存（留空保持不变）' : 'Password'}
                          className="ui-input"
                        />
                      </Field>
                    </div>
                  )}
                  {req.auth.type === 'apikey' && (
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                      <Field label="键名">
                        <input
                          value={req.auth.key_name || ''}
                          onChange={(e) => setReq({ ...req, auth: { ...req.auth, key_name: e.target.value } })}
                          placeholder="X-API-Key"
                          className="ui-input font-mono"
                        />
                      </Field>
                      <Field label="键值">
                        <input
                          type="password"
                          value={req.auth.secret || ''}
                          onChange={(e) => setReq({ ...req, auth: { ...req.auth, secret: e.target.value, has_secret: Boolean(e.target.value) } })}
                          placeholder={req.auth.has_secret ? '已保存（留空保持不变）' : 'Value'}
                          className="ui-input font-mono"
                        />
                      </Field>
                      <Field label="传递位置">
                        <select
                          value={req.auth.key_in || 'header'}
                          onChange={(e) => setReq({ ...req, auth: { ...req.auth, key_in: e.target.value as 'header' | 'query' } })}
                          className="ui-select"
                        >
                          <option value="header">Header</option>
                          <option value="query">Query</option>
                        </select>
                      </Field>
                    </div>
                  )}
                </div>
              )}
              {reqTab === 'options' && (
                <div className="max-w-lg divide-y divide-hairline-soft">
                  <SettingRow title="请求超时（秒）">
                    <input
                      type="number"
                      min={1}
                      max={120}
                      value={req.options.timeout_sec}
                      onChange={(e) => setReq({ ...req, options: { ...req.options, timeout_sec: Number(e.target.value) } })}
                      className="ui-input ui-input-sm w-20 font-mono text-center"
                    />
                  </SettingRow>
                  <SettingRow title="跟随重定向">
                    <Switch
                      label="跟随重定向"
                      checked={req.options.follow_redirects}
                      onChange={(v) => setReq({ ...req, options: { ...req.options, follow_redirects: v } })}
                    />
                  </SettingRow>
                  <SettingRow title="跳过 TLS 证书校验" description="仅用于本机自签名证书调试">
                    <Switch
                      label="跳过 TLS 证书校验"
                      checked={req.options.insecure_tls}
                      onChange={(v) => setReq({ ...req, options: { ...req.options, insecure_tls: v } })}
                    />
                  </SettingRow>
                  <SettingRow title="通过 proxyd 代理发送">
                    <Switch
                      label="走 proxyd 代理"
                      checked={req.options.use_proxy}
                      onChange={(v) => setReq({ ...req, options: { ...req.options, use_proxy: v } })}
                    />
                  </SettingRow>
                </div>
              )}
            </div>
          </section>

          {/* Response Card */}
          <section className="ui-card flex min-h-[260px] flex-1 flex-col overflow-hidden">
            {resp ? (
              <>
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline bg-surface px-4 py-2">
                  <div className="flex flex-wrap items-center gap-2.5">
                    <Pill tone={!resp.error && resp.status_code >= 200 && resp.status_code < 400 ? 'ok' : 'error'} dot>
                      {resp.error ? 'ERROR' : resp.status}
                    </Pill>
                    <span className="font-mono text-[12px] tabular-nums text-muted">
                      {resp.timing.total_ms} ms · {(resp.size_bytes / 1024).toFixed(1)} KB
                    </span>
                    {resp.truncated && <Pill tone="warn">超过 10MB 已截断</Pill>}
                  </div>
                  <div className="flex items-center gap-2">
                    <Segmented
                      value={respTab}
                      onChange={setRespTab}
                      options={[
                        { value: 'body', label: '响应体' },
                        { value: 'headers', label: '响应头' },
                        { value: 'timing', label: '耗时分解' },
                      ]}
                    />
                    <button
                      type="button"
                      aria-label="复制响应"
                      title="复制响应"
                      onClick={() => copyText(formattedRespBody).then((ok) => notify(ok ? '已复制响应内容' : COPY_FAILED, !ok))}
                      className="ui-icon-btn h-8 w-8"
                    >
                      <Copy className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                <div className="flex min-h-0 flex-1 flex-col gap-3 p-4">
                  {resp.error && (
                    <Notice tone="error" icon={AlertTriangle}>
                      {resp.error}
                    </Notice>
                  )}
                  {resp.missing_vars && resp.missing_vars.length > 0 && (
                    <Notice tone="warn" icon={AlertTriangle}>
                      未定义变量：{resp.missing_vars.join(', ')}
                    </Notice>
                  )}
                  {respTab === 'body' && (
                    <pre className="max-h-[380px] flex-1 overflow-auto whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3.5 font-mono text-[12px] leading-relaxed text-body">
                      {formattedRespBody || '（空响应体）'}
                    </pre>
                  )}
                  {respTab === 'headers' && (
                    <div className="max-h-[380px] divide-y divide-hairline-soft overflow-auto font-mono text-[12px]">
                      {Object.entries(resp.headers || {}).map(([k, vs]) => (
                        <div key={k} className="flex gap-3 py-1.5">
                          <span className="shrink-0 font-medium text-primary-ink">{k}:</span>
                          <span className="break-all text-body">{vs.join(', ')}</span>
                        </div>
                      ))}
                    </div>
                  )}
                  {respTab === 'timing' && (
                    <div className="grid grid-cols-2 gap-3 py-2 sm:grid-cols-5">
                      {[
                        { l: 'DNS', v: resp.timing.dns_ms },
                        { l: 'TCP 连接', v: resp.timing.connect_ms },
                        { l: 'TLS 握手', v: resp.timing.tls_ms },
                        { l: '首字节 TTFB', v: resp.timing.ttfb_ms },
                        { l: '总耗时', v: resp.timing.total_ms },
                      ].map((tm) => (
                        <div key={tm.l} className="rounded-lg border border-hairline-soft bg-surface p-3 text-center">
                          <div className="text-[11px] text-muted">{tm.l}</div>
                          <div className="mt-1 font-mono text-[15px] font-semibold tabular-nums text-ink">{tm.v} ms</div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </>
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 p-8 text-center text-[13px] text-muted">
                <Globe className="h-6 w-6 text-muted-soft" />
                <div>
                  输入接口地址后点击「发送」，或按 <kbd className="ui-kbd">⌘</kbd> <kbd className="ui-kbd">⏎</kbd> 发起请求
                </div>
              </div>
            )}
          </section>
        </div>
      </div>

      {/* New Env Modal */}
      <Dialog
        open={envModal}
        title="新建环境"
        description="例如「本机」「测试」「生产」，用于按环境切换 {{base_url}} 等变量。"
        onClose={() => setEnvModal(false)}
        footer={
          <>
            <button type="button" onClick={() => setEnvModal(false)} className="ui-btn">
              取消
            </button>
            <button
              type="button"
              disabled={!newEnvName.trim()}
              onClick={async () => {
                const e = await devtoolsApi.saveEnv({ name: newEnvName.trim() })
                setEnvId(e.id)
                setNewEnvName('')
                setEnvModal(false)
                notify(`已创建环境「${e.name}」`)
                load()
              }}
              className="ui-btn ui-btn-primary"
            >
              创建
            </button>
          </>
        }
      >
        <Field label="环境名称">
          <input autoFocus value={newEnvName} onChange={(e) => setNewEnvName(e.target.value)} placeholder="本机 / 测试 / 生产" className="ui-input" />
        </Field>
      </Dialog>

      {/* Import Curl Modal */}
      <Dialog
        open={curlModal}
        wide
        title="从 curl 导入请求"
        onClose={() => setCurlModal(false)}
        footer={
          <>
            <button type="button" onClick={() => setCurlModal(false)} className="ui-btn">
              取消
            </button>
            <button
              type="button"
              disabled={!curlInput.trim()}
              onClick={async () => {
                try {
                  const parsed = await devtoolsApi.importCurl(curlInput)
                  setReq({ ...parsed, collection_id: collections[0]?.id || '' })
                  setCurlModal(false)
                  setCurlInput('')
                  notify('已解析 curl 命令')
                } catch (e: unknown) {
                  notify(e instanceof Error ? e.message : '解析失败', true)
                }
              }}
              className="ui-btn ui-btn-primary"
            >
              解析并填入
            </button>
          </>
        }
      >
        <Field label="粘贴 curl 命令">
          <textarea
            autoFocus
            rows={6}
            value={curlInput}
            onChange={(e) => setCurlInput(e.target.value)}
            placeholder="curl -X POST https://api.example.com -H 'Authorization: Bearer ...' -d '{...}'"
            className="ui-textarea font-mono text-[13px]"
          />
        </Field>
      </Dialog>

      {/* Export Code Modal */}
      <Dialog
        open={Boolean(codeModal)}
        wide
        title={codeModal?.title || ''}
        onClose={() => setCodeModal(null)}
        footer={
          <>
            <button type="button" onClick={() => setCodeModal(null)} className="ui-btn">
              关闭
            </button>
            {codeModal && (
              <button
                type="button"
                onClick={() => copyText(codeModal.code).then((ok) => notify(ok ? '已复制代码' : COPY_FAILED, !ok))}
                className="ui-btn ui-btn-primary"
              >
                <Copy className="h-3.5 w-3.5" /> 复制
              </button>
            )}
          </>
        }
      >
        {codeModal && (
          <pre className="max-h-[55vh] overflow-auto rounded-lg border border-hairline bg-surface p-3.5 font-mono text-[12px] leading-relaxed text-body">
            {codeModal.code}
          </pre>
        )}
      </Dialog>
    </div>
  )
}

function KVTable({ rows, onChange }: { rows: DevtoolsKV[]; onChange: (next: DevtoolsKV[]) => void }) {
  return (
    <div className="space-y-2">
      {rows.map((row, idx) => (
        <div key={idx} className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={row.enabled}
            onChange={(e) => onChange(rows.map((x, i) => (i === idx ? { ...x, enabled: e.target.checked } : x)))}
          />
          <input
            value={row.key}
            onChange={(e) => onChange(rows.map((x, i) => (i === idx ? { ...x, key: e.target.value } : x)))}
            placeholder="Key"
            className="ui-input ui-input-sm w-1/3 font-mono"
          />
          <input
            value={row.value}
            onChange={(e) => onChange(rows.map((x, i) => (i === idx ? { ...x, value: e.target.value } : x)))}
            placeholder="Value（支持 {{变量}}）"
            className="ui-input ui-input-sm flex-1 font-mono"
          />
          <button
            type="button"
            aria-label="删除行"
            onClick={() => onChange(rows.filter((_, i) => i !== idx))}
            className="ui-icon-btn h-7 w-7 hover:text-tone-error"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      ))}
      <button type="button" onClick={() => onChange([...rows, { key: '', value: '', enabled: true }])} className="ui-btn ui-btn-sm ui-btn-ghost text-primary">
        <Plus className="h-3.5 w-3.5" /> 添加行
      </button>
    </div>
  )
}

// ---------------------------------------------------------------- GitHub Inbox

function GitHubInboxView({ rev }: { rev: number }) {
  const { notify, openPanelSettings } = useShell()
  const [snap, setSnap] = useState<InboxSnapshot | null>(null)
  const [group, setGroup] = useState<string>('all')
  const [unreadOnly, setUnreadOnly] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [summaries, setSummaries] = useState<Record<string, string>>({})
  const [sumBusy, setSumBusy] = useState('')

  const load = useCallback(() => {
    devtoolsApi.inbox().then(setSnap).catch(() => {})
  }, [])
  useEffect(load, [load, rev])
  useSettingsChanged('git', load)

  const refresh = async () => {
    setRefreshing(true)
    try {
      const s = await devtoolsApi.refreshInbox()
      setSnap(s)
      notify('已刷新 GitHub 动态')
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '刷新失败', true)
    } finally {
      setRefreshing(false)
    }
  }

  const items = useMemo(() => {
    return (snap?.items || []).filter((it) => {
      if (group !== 'all' && it.group !== group) return false
      if (unreadOnly && !it.unread) return false
      return true
    })
  }, [snap, group, unreadOnly])

  const groupBadge = (g: InboxItem['group']) =>
    ({ notification: '通知', review: '待 Review', my_pr: '我的 PR', issue: 'Issue', release: '新版本' }[g] || g)

  return (
    <Page>
      <PageHeader
        title="GitHub 动态"
        description="汇总通知、待 Review、我的 PR、关注仓库 Issue 与 Star 仓库新版本 Release。"
        actions={
          <button type="button" disabled={refreshing} onClick={refresh} className="ui-btn">
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            {refreshing ? '刷新中…' : '刷新'}
          </button>
        }
      />

      <Toolbar
        end={
          <label className="flex cursor-pointer items-center gap-2 text-[13px] text-body">
            <Switch label="只看未读" checked={unreadOnly} onChange={setUnreadOnly} />
            <span>只看未读</span>
          </label>
        }
      >
        <Segmented
          value={group}
          onChange={setGroup}
          options={[
            { value: 'all', label: '全部' },
            { value: 'notification', label: '通知', count: snap?.unread_notifs || 0 },
            { value: 'review', label: '待 Review', count: snap?.review_count || 0 },
            { value: 'my_pr', label: '我的 PR', count: snap?.my_pr_count || 0 },
            { value: 'issue', label: 'Issue' },
            { value: 'release', label: '新版本' },
          ]}
        />
      </Toolbar>

      {snap?.error && (
        <Notice
          tone="warn"
          icon={AlertTriangle}
          action={
            <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn ui-btn-sm">
              配置 GitHub 凭据 →
            </button>
          }
        >
          {snap.error}
        </Notice>
      )}

      {!snap ? (
        <div className="space-y-2">
          {Array.from({ length: 5 }, (_, i) => (
            <div key={i} className="ui-skeleton h-16 rounded-xl" />
          ))}
        </div>
      ) : items.length === 0 ? (
        <EmptyState icon={GitPullRequest} title="暂无匹配的 GitHub 动态" description="切换分组筛选，或点击右上角「刷新」拉取最新状态。" />
      ) : (
        <Card flush>
          <div className="divide-y divide-hairline-soft">
            {items.map((it) => (
              <div key={it.id} className="space-y-2.5 px-5 py-3.5">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Tag>{groupBadge(it.group)}</Tag>
                      <span className="font-mono text-[12px] text-muted">{it.repo}</span>
                      {it.unread && <StatusDot tone="info" />}
                    </div>
                    <a
                      href={it.url}
                      target="_blank"
                      rel="noreferrer"
                      className="block truncate text-[14px] font-medium text-ink hover:text-primary"
                    >
                      {it.title}
                    </a>
                    {it.subtitle && <div className="text-[12px] text-muted">{it.subtitle}</div>}
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {it.group === 'notification' && it.unread && (
                      <button
                        type="button"
                        onClick={async () => {
                          await devtoolsApi.markNotifRead(it.id)
                          load()
                        }}
                        className="ui-btn ui-btn-sm"
                      >
                        <Check className="h-3.5 w-3.5" /> 标为已读
                      </button>
                    )}
                    {it.group === 'release' && it.body && (
                      <button
                        type="button"
                        disabled={sumBusy === it.id}
                        onClick={async () => {
                          setSumBusy(it.id)
                          try {
                            const r = await devtoolsApi.releaseSummary(it.repo, it.tag_name || '', it.body || '')
                            setSummaries((prev) => ({ ...prev, [it.id]: r.summary }))
                          } finally {
                            setSumBusy('')
                          }
                        }}
                        className="ui-btn ui-btn-sm"
                      >
                        {sumBusy === it.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
                        {sumBusy === it.id ? '总结中…' : 'AI 总结'}
                      </button>
                    )}
                    <a href={it.url} target="_blank" rel="noreferrer" aria-label="在 GitHub 打开" title="原站打开" className="ui-icon-btn h-7 w-7">
                      <ExternalLink className="h-3.5 w-3.5" />
                    </a>
                  </div>
                </div>
                {summaries[it.id] && (
                  <div className="whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3 text-[13px] leading-relaxed text-body">
                    {summaries[it.id]}
                  </div>
                )}
              </div>
            ))}
          </div>
        </Card>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Settings

function DevtoolsSettingsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify, openPanelSettings } = useShell()
  const [watched, setWatched] = useState('')
  const [relRepos, setRelRepos] = useState('')
  const [watchStars, setWatchStars] = useState(true)
  const [limit, setLimit] = useState(15)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    devtoolsApi
      .getGHSettings()
      .then((c) => {
        setWatched((c.watched_repos || []).join('\n'))
        setRelRepos((c.release_repos || []).join('\n'))
        setWatchStars(c.watch_star_releases)
        setLimit(c.star_release_limit || 15)
      })
      .catch(() => {})
  }, [rev])

  const save = async () => {
    setSaving(true)
    try {
      const parseLines = (s: string) =>
        s
          .split(/[\n,]+/)
          .map((x) => x.trim())
          .filter(Boolean)
      await devtoolsApi.saveGHSettings({
        watched_repos: parseLines(watched),
        release_repos: parseLines(relRepos),
        watch_star_releases: watchStars,
        star_release_limit: limit,
      })
      notify('已保存 GitHub 动态设置')
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="开发设置"
        description="配置 GitHub 动态关注的仓库范围与 Star 仓库 Release 追踪上限（多端同步）。"
        actions={
          <button type="button" disabled={saving} onClick={save} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        }
      />

      <div className="max-w-2xl space-y-4">
        <Card
          title="GitHub 访问凭据（全局共享）"
          description="GitHub 动态与项目 CI、扩展中心插件安装共用同一份默认 GitHub 凭据，已在全局「面板设置 → GitHub 与 Git 账号」统一管理。"
        >
          <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn">
            前往面板设置配置 GitHub 凭据 →
          </button>
        </Card>
        <Card title="GitHub 动态关注设置" description="多端同步">
          <div className="space-y-4">
            <Field label="关注 Issue 的仓库" hint="每行一个 owner/repo">
              <textarea rows={3} value={watched} onChange={(e) => setWatched(e.target.value)} placeholder="owner/repo" className="ui-textarea font-mono" />
            </Field>
            <Field label="重点关注新版本的仓库" hint="每行一个 owner/repo">
              <textarea
                rows={3}
                value={relRepos}
                onChange={(e) => setRelRepos(e.target.value)}
                placeholder={'golang/go\netcd-io/etcd'}
                className="ui-textarea font-mono"
              />
            </Field>
            <div className="divide-y divide-hairline-soft border-t border-hairline-soft">
              <SettingRow title="追踪最近活跃的 Star 仓库最新 Release" description="自动检查近期有更新的 Star 项目发版动态">
                <Switch label="追踪 Star 仓库新版本" checked={watchStars} onChange={setWatchStars} />
              </SettingRow>
              {watchStars && (
                <SettingRow title="最多检查 Star 仓库数">
                  <input
                    type="number"
                    min={1}
                    max={50}
                    value={limit}
                    onChange={(e) => setLimit(Number(e.target.value))}
                    className="ui-input ui-input-sm w-20 font-mono text-center"
                  />
                </SettingRow>
              )}
            </div>
          </div>
        </Card>
      </div>
    </Page>
  )
}

// ---------------------------------------------------------------- Workbench Widget (span 4)

export function GitHubInboxWidget({ active = true }: { active?: boolean }) {
  const [snap, setSnap] = useState<InboxSnapshot | null>(null)
  const load = useCallback(() => {
    if (!active) return
    devtoolsApi.inbox().then(setSnap).catch(() => {})
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'devtools.changed' || ev.type === 'reset') load()
  })

  return (
    <Widget
      title="GitHub 动态"
      icon={Bell}
      iconTone="text-body bg-surface border-hairline"
      href="#devtools/github"
      linkLabel="全部动态"
      meta={
        snap && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {snap.unread_notifs} 未读 · {snap.review_count} Review
          </span>
        )
      }
    >
      <div className="flex-1 p-4">
        {!snap ? (
          <div className="space-y-2">
            <div className="ui-skeleton h-8" />
            <div className="ui-skeleton h-8" />
          </div>
        ) : snap.items.length === 0 ? (
          <div className="py-5 text-center text-[12px] text-muted">{snap.error || '暂无 GitHub 动态'}</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {snap.items.slice(0, 5).map((it) => (
              <a
                key={it.id}
                href={it.url}
                target="_blank"
                rel="noreferrer"
                className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
              >
                <span className="flex min-w-0 items-center gap-2">
                  {it.unread && <StatusDot tone="info" />}
                  <span className="truncate text-ink">{it.title}</span>
                </span>
                <Tag mono>{it.repo.split('/').pop()}</Tag>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}
