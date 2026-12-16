import { useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, Copy, Folder, FolderPlus, Pencil, Plus, Radio, Settings, Trash2, Upload, FolderInput } from 'lucide-react'
import { useShell } from '../../shell/context'
import { RowMenu } from '../../ui/kit'
import { devtoolsApi, errText, type DevtoolsCollection, type DevtoolsFolder, type DevtoolsHistoryEntry, type DevtoolsRequest, type DevtoolsVar, type Workspace } from './api'
import { CollectionDialog, NameDialog, PlaceDialog, VarDialog } from './dialogs'
import { emptyRequest, isDirty, normalize, sessions, useSessions } from './sessions'
import { MethodBadge } from './shared'

type DialogState =
  | { kind: 'new-collection' | 'new-env' }
  | { kind: 'collection'; collection: DevtoolsCollection }
  | { kind: 'folder'; folder: Partial<DevtoolsFolder> }
  | { kind: 'rename' | 'move'; request: DevtoolsRequest }
  | { kind: 'env'; id: string; name: string }
  | { kind: 'var'; value: Partial<DevtoolsVar> & Pick<DevtoolsVar, 'scope' | 'scope_id'> }

export function RequestSidebar({ ws, onReload, onImport, onOpened }: { ws: Workspace; onReload: () => void; onImport: () => void; onOpened: () => void }) {
  const { notify, confirm } = useShell()
  const { tabs, activeKey, envId } = useSessions()
  const [side, setSide] = useState<'collections' | 'history' | 'vars'>('collections')
  const [q, setQ] = useState('')
  const [closed, setClosed] = useState<Set<string>>(new Set())
  const [dialog, setDialog] = useState<DialogState | null>(null)
  const [scope, setScope] = useState(envId ? `env:${envId}` : 'global:')

  const activeId = tabs.find((t) => t.key === activeKey)?.req.id
  const dirty = useMemo(() => new Set(tabs.filter((t) => t.req.id && isDirty(t)).map((t) => t.req.id)), [tabs])
  const needle = q.trim().toLowerCase()
  const requests = useMemo(
    () => (needle ? ws.requests.filter((r) => `${r.name} ${r.method} ${r.url}`.toLowerCase().includes(needle)) : ws.requests),
    [ws.requests, needle],
  )

  const run = async (fn: () => Promise<unknown>, failed: string) => {
    try {
      await fn()
      onReload()
    } catch (e) {
      notify(errText(e, failed), true)
    }
  }
  const toggle = (id: string) =>
    setClosed((prev) => {
      const next = new Set(prev)
      if (!next.delete(id)) next.add(id)
      return next
    })
  const openNew = (kind: 'ws' | '', col: string, folder = '') => {
    sessions.add(emptyRequest(kind, col, folder), null)
    onOpened()
  }
  // Saved from the list, so it works on the stored request, not on a draft in a tab.
  const patchRequest = async (r: DevtoolsRequest, p: Partial<DevtoolsRequest>) => {
    await devtoolsApi.saveRequest({ ...r, ...p })
    onReload()
  }

  const requestRow = (r: DevtoolsRequest) => (
    <div key={r.id} className={`group flex items-center rounded-md pr-0.5 ${activeId === r.id ? 'bg-primary-soft font-medium text-primary-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'}`}>
      <button
        type="button"
        onClick={() => {
          sessions.open(r)
          onOpened()
        }}
        className="flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5 text-[12px]"
      >
        <MethodBadge req={r} />
        <span className="truncate">{r.name}</span>
        {dirty.has(r.id) && <span title="有未保存的修改" className="h-1.5 w-1.5 shrink-0 rounded-full bg-primary" />}
      </button>
      <RowMenu
        size="sm"
        label={`「${r.name}」的操作`}
        items={[
          { label: '重命名…', icon: Pencil, onClick: () => setDialog({ kind: 'rename', request: r }) },
          { label: '复制', icon: Copy, onClick: () => run(() => devtoolsApi.duplicateRequest(r.id), '复制失败') },
          { label: '移动到…', icon: FolderInput, onClick: () => setDialog({ kind: 'move', request: r }) },
          {
            label: '删除',
            icon: Trash2,
            danger: true,
            separator: true,
            onClick: () =>
              confirm({
                title: `删除请求「${r.name}」？`,
                description: '开启同步时，其他设备上也会删除。',
                confirmLabel: '删除',
                danger: true,
                onConfirm: () => run(() => devtoolsApi.deleteRequest(r.id), '删除失败'),
              }),
          },
        ]}
      />
    </div>
  )

  const collectionBlock = (c: DevtoolsCollection) => {
    const reqs = requests.filter((r) => r.collection_id === c.id)
    const folders = ws.folders.filter((f) => f.collection_id === c.id)
    const known = new Set(folders.map((f) => f.id))
    const shownFolders = folders.map((f) => ({ f, reqs: reqs.filter((r) => r.folder_id === f.id) })).filter((x) => !needle || x.reqs.length)
    if (needle && !reqs.length) return null
    const open = !!needle || !closed.has(c.id)
    return (
      <div key={c.id} className="space-y-0.5 rounded-xl border border-hairline-soft bg-canvas p-2">
        <div className="flex items-center gap-0.5">
          <button type="button" aria-expanded={open} onClick={() => toggle(c.id)} className="flex min-w-0 flex-1 items-center gap-1 py-1 text-left text-[13px] font-medium text-ink">
            {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
            <span className="truncate">{c.name}</span>
          </button>
          <RowMenu
            size="sm"
            icon={Plus}
            label={`在「${c.name}」中新建`}
            items={[
              { label: 'HTTP 请求', icon: Plus, onClick: () => openNew('', c.id) },
              { label: 'WebSocket', icon: Radio, onClick: () => openNew('ws', c.id) },
              { label: '文件夹…', icon: FolderPlus, onClick: () => setDialog({ kind: 'folder', folder: { collection_id: c.id } }) },
            ]}
          />
          <RowMenu
            size="sm"
            label={`集合「${c.name}」的操作`}
            items={[
              { label: '集合设置…', icon: Settings, onClick: () => setDialog({ kind: 'collection', collection: c }) },
              {
                label: '集合变量',
                icon: Pencil,
                onClick: () => {
                  setScope(`collection:${c.id}`)
                  setSide('vars')
                },
              },
              {
                label: '删除集合',
                icon: Trash2,
                danger: true,
                separator: true,
                onClick: () =>
                  confirm({
                    title: `删除集合「${c.name}」？`,
                    description: `其中的 ${ws.requests.filter((r) => r.collection_id === c.id).length} 个请求、文件夹和集合变量会一并删除。开启同步时，其他设备上也会删除。`,
                    confirmLabel: '删除集合',
                    danger: true,
                    onConfirm: () => run(() => devtoolsApi.deleteCollection(c.id), '删除失败'),
                  }),
              },
            ]}
          />
        </div>
        {open && (
          <>
            {shownFolders.map(({ f, reqs: inFolder }) => {
              const fOpen = !!needle || !closed.has(f.id)
              return (
                <div key={f.id}>
                  <div className="flex items-center gap-0.5">
                    <button type="button" aria-expanded={fOpen} onClick={() => toggle(f.id)} className="flex min-w-0 flex-1 items-center gap-1.5 px-1 py-1 text-left text-[12px] text-muted">
                      {fOpen ? <ChevronDown className="h-3 w-3 shrink-0" /> : <ChevronRight className="h-3 w-3 shrink-0" />}
                      <Folder className="h-3 w-3 shrink-0" />
                      <span className="truncate">{f.name}</span>
                    </button>
                    <RowMenu
                      size="sm"
                      label={`文件夹「${f.name}」的操作`}
                      items={[
                        { label: '新建 HTTP 请求', icon: Plus, onClick: () => openNew('', c.id, f.id) },
                        { label: '新建 WebSocket', icon: Radio, onClick: () => openNew('ws', c.id, f.id) },
                        { label: '重命名…', icon: Pencil, separator: true, onClick: () => setDialog({ kind: 'folder', folder: f }) },
                        {
                          label: '删除文件夹',
                          icon: Trash2,
                          danger: true,
                          onClick: () =>
                            confirm({
                              title: `删除文件夹「${f.name}」？`,
                              description: '其中的请求会移到集合根目录，不会删除。',
                              confirmLabel: '删除文件夹',
                              danger: true,
                              onConfirm: () => run(() => devtoolsApi.deleteFolder(f.id), '删除失败'),
                            }),
                        },
                      ]}
                    />
                  </div>
                  {fOpen && <div className="pl-3">{inFolder.map(requestRow)}</div>}
                </div>
              )
            })}
            {reqs.filter((r) => !known.has(r.folder_id)).map(requestRow)}
          </>
        )}
      </div>
    )
  }

  const openHistory = (h: DevtoolsHistoryEntry) => {
    let req: Partial<DevtoolsRequest> = { kind: h.kind, method: h.method, url: h.url }
    try {
      req = JSON.parse(h.request_json)
    } catch {
      /* method and URL are enough */
    }
    const r = normalize(req)
    if (r.auth.has_secret) notify('历史中不保存密钥，需要重新填写认证信息')
    sessions.openNew({ ...r, auth: { ...r.auth, has_secret: false } })
    onOpened()
  }

  const [scopeKind, scopeId] = [scope.slice(0, scope.indexOf(':')) as DevtoolsVar['scope'], scope.slice(scope.indexOf(':') + 1)]
  const scopeExists = scopeKind === 'global' || (scopeKind === 'env' ? ws.envs : ws.collections).some((x) => x.id === scopeId)
  const varScope: DevtoolsVar['scope'] = scopeExists ? scopeKind : 'global'
  const varScopeId = scopeExists ? scopeId : ''
  const env = varScope === 'env' ? ws.envs.find((e) => e.id === varScopeId) : undefined
  const vars = ws.vars.filter((v) => v.scope === varScope && (varScope === 'global' || v.scope_id === varScopeId))

  return (
    <>
      <div className="ui-tab-bar shrink-0">
        {(
          [
            ['collections', '集合'],
            ['history', '历史'],
            ['vars', '变量'],
          ] as const
        ).map(([id, label]) => (
          <button key={id} type="button" data-active={side === id} onClick={() => setSide(id)} className="ui-tab flex-1">
            {label}
          </button>
        ))}
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3 text-[12px]">
        {side === 'collections' && (
          <>
            <div className="flex gap-1.5">
              <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索请求" aria-label="搜索请求" className="ui-input ui-input-sm min-w-0 flex-1" />
              <RowMenu
                icon={Plus}
                label="新建与导入"
                items={[
                  { label: 'HTTP 请求', icon: Plus, onClick: () => openNew('', '') },
                  { label: 'WebSocket', icon: Radio, onClick: () => openNew('ws', '') },
                  { label: '集合…', icon: FolderPlus, onClick: () => setDialog({ kind: 'new-collection' }) },
                  { label: '导入…', icon: Upload, separator: true, onClick: onImport },
                ]}
              />
            </div>
            {ws.collections.length === 0 ? (
              <div className="space-y-3 py-8 text-center text-muted">
                <div>还没有集合。保存请求时会创建，也可以从文件导入。</div>
                <button type="button" onClick={onImport} className="ui-btn ui-btn-sm">
                  <Upload className="h-3 w-3" /> 导入
                </button>
              </div>
            ) : needle && !requests.length ? (
              <div className="py-8 text-center text-muted">没有匹配的请求</div>
            ) : (
              ws.collections.map(collectionBlock)
            )}
          </>
        )}

        {side === 'history' && (
          <>
            <div className="flex items-center justify-between text-muted">
              <span>本机最近 200 次，不同步</span>
              {ws.history.length > 0 && (
                <button
                  type="button"
                  onClick={() =>
                    confirm({
                      title: '清空请求历史？',
                      description: '已保存的请求不受影响。',
                      confirmLabel: '清空',
                      danger: true,
                      onConfirm: () => run(() => devtoolsApi.clearHistory(), '清空失败'),
                    })
                  }
                  className="text-tone-error hover:underline"
                >
                  清空
                </button>
              )}
            </div>
            {ws.history.length === 0 ? (
              <div className="py-8 text-center text-muted">暂无请求历史</div>
            ) : (
              ws.history.map((h) => {
                const ok = !h.error && (h.status_code === 101 || (h.status_code >= 200 && h.status_code < 400))
                return (
                  <button key={h.id} type="button" title={h.error || undefined} onClick={() => openHistory(h)} className="w-full space-y-1 rounded-lg border border-hairline-soft bg-canvas p-2.5 text-left transition-colors hover:border-hairline-strong">
                    <div className="flex items-center justify-between gap-2 text-[11px]">
                      <MethodBadge req={h} />
                      <span className={`font-mono tabular-nums ${ok ? 'text-tone-ok' : 'text-tone-error'}`}>
                        {h.status_code || '失败'} · {h.duration_ms} ms
                      </span>
                    </div>
                    <div className="truncate font-mono text-[11px] text-body">{h.url}</div>
                  </button>
                )
              })
            )}
          </>
        )}

        {side === 'vars' && (
          <>
            <div className="flex items-center gap-1.5">
              <select aria-label="变量范围" value={`${varScope}:${varScopeId}`} onChange={(e) => setScope(e.target.value)} className="ui-select ui-select-sm min-w-0 flex-1">
                <option value="global:">全局</option>
                {ws.envs.length > 0 && (
                  <optgroup label="环境">
                    {ws.envs.map((e) => (
                      <option key={e.id} value={`env:${e.id}`}>
                        {e.name}
                      </option>
                    ))}
                  </optgroup>
                )}
                {ws.collections.length > 0 && (
                  <optgroup label="集合">
                    {ws.collections.map((c) => (
                      <option key={c.id} value={`collection:${c.id}`}>
                        {c.name}
                      </option>
                    ))}
                  </optgroup>
                )}
              </select>
              <RowMenu
                label="环境操作"
                items={[
                  { label: '新建环境…', icon: Plus, onClick: () => setDialog({ kind: 'new-env' }) },
                  { label: '重命名环境…', icon: Pencil, hidden: !env, onClick: () => env && setDialog({ kind: 'env', id: env.id, name: env.name }) },
                  {
                    label: '删除环境',
                    icon: Trash2,
                    danger: true,
                    hidden: !env,
                    onClick: () =>
                      env &&
                      confirm({
                        title: `删除环境「${env.name}」？`,
                        description: '其中的变量会一并删除。开启同步时，其他设备上也会删除。',
                        confirmLabel: '删除环境',
                        danger: true,
                        onConfirm: () => run(() => devtoolsApi.deleteEnv(env.id), '删除失败'),
                      }),
                  },
                ]}
              />
            </div>
            <div className="space-y-1.5">
              {vars.map((v) => (
                <div key={v.id} className={`flex items-center gap-2 rounded-lg border border-hairline-soft bg-canvas py-1 pl-2.5 pr-1 ${v.enabled ? '' : 'opacity-60'}`}>
                  <input
                    type="checkbox"
                    aria-label={`启用 ${v.key}`}
                    checked={v.enabled}
                    onChange={(e) => {
                      const enabled = e.target.checked
                      void run(() => devtoolsApi.saveVar({ ...v, enabled }), '保存失败')
                    }}
                  />
                  <button type="button" onClick={() => setDialog({ kind: 'var', value: v })} className="min-w-0 flex-1 truncate text-left font-mono text-[11px] text-ink">
                    {v.key} = <span className="text-muted">{v.secret ? (v.has_secret ? '••••••' : '未填写') : v.value}</span>
                  </button>
                  <button
                    type="button"
                    aria-label={`删除变量 ${v.key}`}
                    onClick={() =>
                      confirm({
                        title: `删除变量「${v.key}」？`,
                        description: '开启同步时，其他设备上也会删除。',
                        confirmLabel: '删除',
                        danger: true,
                        onConfirm: () => run(() => devtoolsApi.deleteVar(v.id), '删除失败'),
                      })
                    }
                    className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              ))}
              {!vars.length && <div className="py-4 text-center text-muted">这个范围还没有变量</div>}
            </div>
            <button type="button" onClick={() => setDialog({ kind: 'var', value: { scope: varScope, scope_id: varScopeId } })} className="ui-btn ui-btn-sm w-full">
              <Plus className="h-3 w-3" /> 新建变量
            </button>
            <p className="leading-relaxed text-muted">同名变量的优先级：环境 &gt; 集合 &gt; 全局。</p>
          </>
        )}
      </div>

      {dialog?.kind === 'new-collection' && (
        <NameDialog title="新建集合" action="创建" onClose={() => setDialog(null)} onSubmit={(name) => devtoolsApi.saveCollection({ name }).then(onReload)} />
      )}
      {dialog?.kind === 'new-env' && (
        <NameDialog
          title="新建环境"
          description="例如「本机」「测试」「生产」，切换环境即可切换 {{base_url}} 等变量。"
          action="创建"
          onClose={() => setDialog(null)}
          onSubmit={async (name) => {
            const e = await devtoolsApi.saveEnv({ name })
            sessions.setEnv(e.id)
            setScope(`env:${e.id}`)
            onReload()
          }}
        />
      )}
      {dialog?.kind === 'env' && (
        <NameDialog
          title="重命名环境"
          initial={dialog.name}
          onClose={() => setDialog(null)}
          onSubmit={(name) => devtoolsApi.saveEnv({ ...ws.envs.find((e) => e.id === dialog.id), id: dialog.id, name }).then(onReload)}
        />
      )}
      {dialog?.kind === 'folder' && (
        <NameDialog
          title={dialog.folder.id ? '重命名文件夹' : '新建文件夹'}
          initial={dialog.folder.name}
          onClose={() => setDialog(null)}
          onSubmit={(name) => devtoolsApi.saveFolder({ ...dialog.folder, name }).then(onReload)}
        />
      )}
      {dialog?.kind === 'rename' && (
        <NameDialog title="重命名请求" initial={dialog.request.name} onClose={() => setDialog(null)} onSubmit={(name) => patchRequest(dialog.request, { name })} />
      )}
      {dialog?.kind === 'move' && (
        <PlaceDialog
          title={`移动「${dialog.request.name}」`}
          action="移动"
          request={dialog.request}
          collections={ws.collections}
          folders={ws.folders}
          onClose={() => setDialog(null)}
          onSubmit={({ collection_id, folder_id }) => patchRequest(dialog.request, { collection_id, folder_id })}
        />
      )}
      {dialog?.kind === 'collection' && <CollectionDialog collection={dialog.collection} onClose={() => setDialog(null)} onDone={onReload} />}
      {dialog?.kind === 'var' && <VarDialog value={dialog.value} onClose={() => setDialog(null)} onDone={onReload} />}
    </>
  )
}
