import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, Code2, Copy, Plus, Radio, Save, Terminal, Undo2, Upload, X } from 'lucide-react'
import { ShellLayout } from './runtime'
import { writeHash } from './runtime'
import { useRegisterCommands, useShell, type CommandItem } from './runtime'
import { useLiveEvent } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { Dialog } from './runtime'
import { Notice, RowMenu } from './runtime'
import { devtoolsApi, errText, type DevtoolsRequest, type Workspace } from './api'
import { ImportDialog, PlaceDialog } from './dialogs'
import { RequestEditor } from './RequestEditor'
import { RequestSidebar } from './RequestSidebar'
import { ResponseView } from './ResponseView'
import { emptyRequest, isDirty, isLive, sessions, tabTitle, useSessions, type Tab } from './sessions'
import { MethodBadge } from './shared'
import { WsPanel } from './WsPanel'

const EMPTY: Workspace = { collections: [], folders: [], requests: [], envs: [], vars: [], history: [] }
let cachedWorkspace: Workspace | null = null
let cachedWorkspaceDirty = true

export function DevtoolsModule({ active }: { active: boolean }) {
  useEffect(() => {
    if (active) writeHash('devtools', 'http')
  }, [active])
  const commands = useMemo<CommandItem[]>(
    () =>
      (
        [
          ['http', '接口调试', Terminal, () => {}],
          ['new-http', '新建 HTTP 请求', Plus, () => sessions.add(emptyRequest(), null)],
          ['new-ws', '新建 WebSocket 连接', Radio, () => sessions.add(emptyRequest('ws'), null)],
        ] as const
      ).map(([id, title, icon, run]) => ({
        id: `devtools.${id}`,
        category: id === 'http' ? '页面跳转' : '操作',
        title,
        sub: '开发',
        keywords: ['devtools', '开发', 'http', 'websocket', 'api', 'sse'],
        icon,
        module: 'devtools',
        run,
      })),
    [],
  )
  useRegisterCommands('devtools', commands)
  useLiveEvent((ev) => {
    if (ev.type === 'devtools.changed' || ev.type === 'reset') cachedWorkspaceDirty = true
  })
  // Tabs and connections live in sessions.ts, so nothing is lost while this renders nothing.
  if (!active) return null
  return (
    <ShellLayout bleed hideSidebar>
      <Debugger />
    </ShellLayout>
  )
}

function Debugger() {
  const { notify, confirm } = useShell()
  const { tabs, activeKey, envId, sent } = useSessions()
  const tab = tabs.find((t) => t.key === activeKey) || tabs[0]
  const [ws, setWs] = useState<Workspace>(() => cachedWorkspace || EMPTY)
  const [loadError, setLoadError] = useState('')
  const [mobile, setMobile] = useState<'sidebar' | 'workbench'>('workbench')
  const [importing, setImporting] = useState(false)
  const [placing, setPlacing] = useState(false)
  const [code, setCode] = useState<{ title: string; code: string; missing: string[] } | null>(null)

  // Only the newest load counts: an older answer does not know a request saved since, and
  // reconcile() would take that request for deleted.
  const loadSeq = useRef(0)
  const load = useCallback(() => {
    const seq = ++loadSeq.current
    devtoolsApi.workspace().then(
      (w) => {
        if (seq !== loadSeq.current) return
        const full: Workspace = {
          collections: w.collections || [],
          folders: w.folders || [],
          requests: w.requests || [],
          envs: w.envs || [],
          vars: w.vars || [],
          history: w.history || [],
        }
        cachedWorkspace = full
        cachedWorkspaceDirty = false
        setWs(full)
        setLoadError('')
        sessions.reconcile(full.requests)
      },
      (e) => seq === loadSeq.current && setLoadError(errText(e, '加载失败')),
    )
  }, [])
  const prevSent = useRef(sent)
  useEffect(() => {
    const sentChanged = prevSent.current !== sent
    prevSent.current = sent
    if (!cachedWorkspace || cachedWorkspaceDirty || sentChanged) load()
  }, [load, sent])
  useLiveEvent((ev) => {
    if (ev.type === 'devtools.changed' || ev.type === 'reset') load()
  })
  const env = ws.envs.some((e) => e.id === envId) ? envId : ''

  const isWS = tab.req.kind === 'ws'
  const start = () => {
    if (!tab.req.url.trim()) return notify('请先填写地址', true)
    if (isWS) {
      if (!isLive(tab)) sessions.connect(tab.key)
    } else void sessions.send(tab.key)
  }
  const saveTo = async (t: Tab, req: DevtoolsRequest) => {
    const saved = await devtoolsApi.saveRequest(req)
    // Adopted under the request the tab holds, so edits made meanwhile survive.
    sessions.saved(t.key, t.req, saved)
    notify(`已保存「${saved.name}」`)
    load()
  }
  const save = async () => {
    if (!tab.req.id || !ws.collections.some((c) => c.id === tab.req.collection_id)) return setPlacing(true)
    try {
      await saveTo(tab, tab.req.name.trim() ? tab.req : { ...tab.req, name: tab.base?.name || tabTitle(tab) })
    } catch (e) {
      notify(errText(e, '保存失败'), true)
    }
  }
  const close = (t: Tab) => {
    const dirty = isDirty(t)
    if (!dirty && !isLive(t)) return sessions.close(t.key)
    confirm({
      title: `关闭「${tabTitle(t)}」？`,
      description: [dirty && '未保存的修改会丢失。', isLive(t) && (t.req.kind === 'ws' ? '连接会断开。' : '正在进行的请求会取消。')].filter(Boolean).join(''),
      confirmLabel: '关闭',
      danger: true,
      onConfirm: () => sessions.close(t.key),
    })
  }
  const exportCode = (format: 'curl' | 'go') =>
    devtoolsApi.exportCode(tab.req, env, format).then(
      (r) => setCode({ title: format === 'go' ? '导出为 Go 代码' : '导出为 curl 命令', code: r.code, missing: r.missing_vars || [] }),
      (e) => notify(errText(e, '导出失败'), true),
    )

  // Ctrl/Cmd+Enter sends (or connects, or sends the message); Ctrl/Cmd+S saves.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.repeat || document.querySelector('[aria-modal="true"]')) return
      if (e.key === 'Enter') {
        e.preventDefault()
        if (isWS && tab.ws.state === 'open') sessions.wsSend(tab.key, tab.draft.format, tab.draft.data)
        else start()
      } else if (e.key.toLowerCase() === 's') {
        e.preventDefault()
        void save()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const dirty = isDirty(tab)
  return (
    <div className="flex h-full min-h-0 flex-col bg-page lg:flex-row">
      <div className="ui-tab-bar shrink-0 lg:hidden">
        <button type="button" data-active={mobile === 'workbench'} onClick={() => setMobile('workbench')} className="ui-tab flex-1">
          调试
        </button>
        <button type="button" data-active={mobile === 'sidebar'} onClick={() => setMobile('sidebar')} className="ui-tab flex-1">
          集合 / 历史 / 变量
        </button>
      </div>

      <aside className={`${mobile === 'sidebar' ? 'flex' : 'hidden'} min-h-0 w-full flex-1 flex-col bg-surface lg:flex lg:w-[280px] lg:flex-none lg:shrink-0 lg:border-r lg:border-hairline`}>
        {loadError && (
          <div className="p-3 pb-0">
            <Notice tone="error" action={<button type="button" onClick={load} className="ui-btn ui-btn-sm">重试</button>}>
              {loadError}
            </Notice>
          </div>
        )}
        <RequestSidebar ws={ws} onReload={load} onImport={() => setImporting(true)} onOpened={() => setMobile('workbench')} />
      </aside>

      <div className={`${mobile === 'workbench' ? 'flex' : 'hidden'} min-h-0 min-w-0 flex-1 flex-col overflow-hidden lg:flex`}>
        {/* Open requests */}
        <div className="flex shrink-0 items-stretch border-b border-hairline bg-surface">
          <div role="tablist" aria-label="打开的请求" className="flex min-w-0 flex-1 overflow-x-auto">
            {tabs.map((t) => (
              <div
                key={t.key}
                className={`group flex max-w-[220px] shrink-0 items-center border-r border-hairline-soft ${t.key === tab.key ? 'bg-canvas text-ink' : 'text-muted hover:text-ink'}`}
                onAuxClick={(e) => e.button === 1 && close(t)}
              >
                <button type="button" role="tab" aria-selected={t.key === tab.key} onClick={() => sessions.activate(t.key)} className="flex min-w-0 items-center gap-1 py-2.5 pl-3 text-[12px]">
                  <MethodBadge req={t.req} compact />
                  <span className="truncate">{tabTitle(t)}</span>
                  {isLive(t) && <span title="进行中" className="h-1.5 w-1.5 shrink-0 rounded-full bg-tone-ok-bright" />}
                  {isDirty(t) && <span title="未保存" className="h-1.5 w-1.5 shrink-0 rounded-full bg-primary" />}
                </button>
                <button type="button" aria-label={`关闭 ${tabTitle(t)}`} onClick={() => close(t)} className="ui-icon-btn mx-1 h-5 w-5 shrink-0">
                  <X className="h-3 w-3" />
                </button>
              </div>
            ))}
          </div>
          <div className="flex shrink-0 items-center px-1.5">
            <RowMenu
              icon={Plus}
              size="sm"
              label="新建标签页"
              items={[
                { label: 'HTTP 请求', icon: Plus, onClick: () => sessions.add(emptyRequest(), null) },
                { label: 'WebSocket', icon: Radio, onClick: () => sessions.add(emptyRequest('ws'), null) },
              ]}
            />
          </div>
        </div>

        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline bg-canvas px-3 py-2 sm:px-4">
          <input
            aria-label="请求名称"
            value={tab.req.name}
            onChange={(e) => sessions.edit(tab.key, { ...tab.req, name: e.target.value })}
            placeholder="请求名称"
            className="ui-input ui-input-sm min-w-[120px] flex-1 font-medium sm:max-w-72"
          />
          <div className="flex items-center gap-2">
            <select aria-label="环境" value={env} onChange={(e) => sessions.setEnv(e.target.value)} className="ui-select ui-select-sm w-28 sm:w-40">
              <option value="">无环境</option>
              {ws.envs.map((e) => (
                <option key={e.id} value={e.id}>
                  {e.name}
                </option>
              ))}
            </select>
            <button type="button" disabled={!dirty && !!tab.base} onClick={save} className="ui-btn ui-btn-sm">
              <Save className="h-3.5 w-3.5" /> 保存
            </button>
            <RowMenu
              label="更多"
              items={[
                { label: '放弃修改', icon: Undo2, hidden: !tab.base || !dirty, onClick: () => sessions.revert(tab.key) },
                { label: '导入…', icon: Upload, onClick: () => setImporting(true) },
                { label: '导出为 curl 命令', icon: Terminal, separator: true, hidden: isWS, onClick: () => void exportCode('curl') },
                { label: '导出为 Go 代码', icon: Code2, hidden: isWS, onClick: () => void exportCode('go') },
              ]}
            />
          </div>
        </div>

        <div key={tab.key} className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3 sm:gap-4 sm:p-4">
          {tab.stale && (
            <Notice
              tone="warn"
              icon={AlertTriangle}
              action={
                <button type="button" onClick={() => sessions.revert(tab.key)} className="ui-btn ui-btn-sm">
                  放弃修改，用新版本
                </button>
              }
            >
              这个请求已在别处修改。保存会用当前内容覆盖它。
            </Notice>
          )}
          <RequestEditor tab={tab} onSend={start} />
          {isWS ? <WsPanel tab={tab} /> : <ResponseView tab={tab} />}
        </div>
      </div>

      {placing && (
        <PlaceDialog
          title="保存请求"
          action="保存"
          askName
          request={tab.req}
          collections={ws.collections}
          folders={ws.folders}
          onClose={() => setPlacing(false)}
          onSubmit={(place) => saveTo(tab, { ...tab.req, ...place })}
        />
      )}
      {importing && (
        <ImportDialog
          onClose={() => setImporting(false)}
          onCurl={(r) => {
            sessions.openNew(r)
            setMobile('workbench')
          }}
          onImported={load}
        />
      )}
      {code && (
        <Dialog
          wide
          title={code.title}
          description="变量已替换为当前环境的值，其中可能包含密钥。"
          onClose={() => setCode(null)}
          footer={
            <button type="button" onClick={() => copyText(code.code).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))} className="ui-btn ui-btn-primary">
              <Copy className="h-3.5 w-3.5" /> 复制
            </button>
          }
        >
          {code.missing.length > 0 && <Notice tone="warn">未定义的变量：{code.missing.join('、')}</Notice>}
          <pre className="max-h-[55vh] overflow-auto whitespace-pre-wrap break-all rounded-lg border border-hairline bg-surface p-3.5 font-mono text-[12px] leading-relaxed text-body">{code.code}</pre>
        </Dialog>
      )}
    </div>
  )
}
