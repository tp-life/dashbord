/** 项目列表视图目录。同步刷新只替换目录，用户主动套用时才改变当前列表。 */
import { useEffect, useRef, useState } from 'react'
import { api, useLiveEvent } from './runtime'
import { openView, portableView, type ListView, type PortableView } from './projectList'
import { operationId } from './taskRequests'

const path = '/api/projects-hub/list-views'
type Entry = { id: string; revision: string; view: PortableView }
type Catalog = { items: Entry[]; pending: boolean }
type Command = { action: 'replace' | 'delete'; id: string; expected: string; view?: PortableView }
type Request = Command | { action: 'create'; id: string; view: PortableView } | { action: 'retry' }

/**
 * 接收 view（当前条件）、busy（批量操作占用）和 apply（主动套用回调），返回命名视图工具栏。
 * 目录读取与写入错误留在本组件，普通项目列表与已输入的名称仍可使用。
 */
export function SavedProjectViews({ view, busy, apply }: {
  view: ListView
  busy: boolean
  apply: (next: ListView) => void
}) {
  const [catalog, setCatalog] = useState<Catalog>({ items: [], pending: false })
  const [seq, setSeq] = useState(0)
  const [selected, setSelected] = useState<Entry>()
  const [name, setName] = useState('')
  const [confirmation, setConfirmation] = useState<Command>()
  const [readError, setReadError] = useState(false)
  const [message, setMessage] = useState('')
  const [saving, setSaving] = useState(false)
  const writing = useRef(false)
  const creation = useRef({ body: '', id: '' })
  const current = catalog.items.find(item => item.id === selected?.id)
  const stale = !!selected && selected.revision !== current?.revision
  const locked = busy || saving
  const disabled = locked || catalog.pending || readError

  /** 无参数或返回值。只递增读取代数，在途请求由读取副作用取消，无异常。 */
  function refresh() {
    setSeq(n => n + 1)
  }

  /** 接收宿主实时事件，无返回值。回放重置与偏好更新均重读，保留用户已选版本用于冲突检查。 */
  useLiveEvent(event => {
    if (event.type === 'preferences.changed' || event.type === 'reset') refresh()
  })

  /** 读取最新目录，返回取消函数。切换页面、重复事件和请求乱序时不允许旧响应覆盖新结果。 */
  useEffect(() => {
    const control = new AbortController()
    void api<Catalog>(path, { cache: 'no-store', signal: control.signal, timeoutMs: 5000 }).then(result => {
      if (control.signal.aborted) return
      setCatalog(result)
      setReadError(false)
    }).catch(() => {
      if (!control.signal.aborted) setReadError(true)
    })
    return () => control.abort()
  }, [seq])

  /** 接收 id（字符串标识），无返回值。选择只填入名称，不隐式改变筛选范围，目标已删除时回到新建。 */
  function choose(id: string) {
    const entry = catalog.items.find(item => item.id === id)
    setSelected(entry)
    setName(entry?.view.name ?? '')
    setConfirmation(undefined)
    setMessage('')
  }

  /** 接收 cmd（不可变的写入快照），返回 Promise<void>。写入结果不确定时只刷新核对，不使用新版本自动重试。 */
  async function submit(cmd: Request) {
    if (writing.current || locked) return
    writing.current = true
    setSaving(true)
    setMessage('')
    try {
      await api(path, { method: 'POST', body: JSON.stringify(cmd) })
      if (cmd.action !== 'retry') {
        creation.current = { body: '', id: '' }
        choose('')
      }
      setMessage(cmd.action === 'retry' ? '已补登记' : cmd.action === 'delete' ? '视图已删除' : '视图已保存')
    } catch (cause) {
      setMessage(cause instanceof Error ? cause.message : '未确认写入结果，请核对已保存视图。')
    } finally {
      writing.current = false
      setSaving(false)
      setConfirmation(undefined)
      refresh()
    }
  }

  /** 无参数或返回值。网络中断后原样重试复用同一身份，改变条件产生新意图，随机源不可用时停止提交。 */
  function create() {
    const snapshot = portableView(view, name)
    const body = JSON.stringify(snapshot)
    try {
      if (creation.current.body !== body) creation.current = { body, id: operationId() }
      void submit({ action: 'create', id: creation.current.id, view: snapshot })
    } catch {
      setMessage('无法生成视图标识，请检查浏览器环境。')
    }
  }

  /** 接收 action（替换或删除），无返回值。冻结原版本与确认时的筛选，确认期间的实时刷新不能重定向写入。 */
  function prepare(action: Command['action']) {
    if (!selected || stale) return
    setConfirmation({ action, id: selected.id, expected: selected.revision,
      view: action === 'replace' ? portableView(view, name) : undefined })
  }

  /** 无参数或返回值。只对可核对的原版本开放套用，清空本次编辑提示和已过期的确认。 */
  function applySelected() {
    if (!selected || stale || disabled) return
    apply(openView(selected.view))
    setMessage('已套用「' + selected.view.name + '」，搜索和勾选已清空')
  }

  // 同名项追加短标识。先建立一次计数，避免每次按键都对目录逐项嵌套扫描。
  const counts = new Map<string, number>()
  for (const { view: entry } of catalog.items) counts.set(entry.name, (counts.get(entry.name) ?? 0) + 1)

  return (
    <div className="space-y-1.5 text-[12px] text-muted">
      <div className="flex flex-wrap items-center gap-2">
        <select className="ui-select h-8 w-auto max-w-full" aria-label="已保存的项目视图"
          value={selected?.id ?? ''} disabled={locked} onChange={event => choose(event.target.value)}>
          <option value="">已保存视图（{catalog.items.length}）</option>
          {selected && !current && <option value={selected.id} disabled>原视图已删除</option>}
          {catalog.items.map(item => <option key={item.id} value={item.id}>
            {item.view.name}{(counts.get(item.view.name) ?? 0) > 1 ? ' · ' + item.id.slice(0, 8) : ''}
          </option>)}
        </select>
        {selected && !stale && <button type="button" className="ui-btn" disabled={disabled || !!confirmation} onClick={applySelected}>套用</button>}
        <input className="ui-input h-8 w-40 max-w-full" aria-label="项目视图名称" placeholder="为当前视图命名"
          maxLength={64} disabled={locked || !!confirmation} value={name} onChange={event => setName(event.target.value)} />
        <button type="button" className="ui-btn" disabled={disabled || !name.trim() || !!confirmation} onClick={create}>
          {selected ? '另存为新视图' : '保存当前视图'}
        </button>
        {selected && !stale && !confirmation && <>
          <button type="button" className="ui-btn" disabled={disabled || !name.trim()} onClick={() => prepare('replace')}>用当前条件覆盖</button>
          <button type="button" className="ui-btn" disabled={disabled} onClick={() => prepare('delete')}>删除视图</button>
        </>}
      </div>
      {stale ? <div role="alert">原视图已变更，请重新选择后操作。
        <button type="button" className="ui-btn" disabled={locked} onClick={() => choose(selected?.id ?? '')}>{current ? '读取新版' : '取消选择'}</button>
      </div> : confirmation && <div className="flex flex-wrap items-center gap-2" role="group" aria-label="确认视图变更">
        {confirmation.action === 'delete' ? '删除「' + selected?.view.name + '」？项目和分组会保留。'
          : '用刚才选定的条件和列设置覆盖「' + selected?.view.name + '」，保存为「' + confirmation.view?.name + '」？'}
        <button type="button" className="ui-btn" disabled={disabled} onClick={() => void submit(confirmation)}>确认{confirmation.action === 'delete' ? '删除' : '覆盖'}</button>
        <button type="button" className="ui-btn" disabled={saving} onClick={() => setConfirmation(undefined)}>取消</button>
      </div>}
      {readError && <div role="alert">读取视图失败。<button type="button" className="ui-btn" onClick={refresh}>重试读取</button></div>}
      {catalog.pending && <div role="alert">本机变更尚未登记同步。
        <button type="button" className="ui-btn" disabled={locked} onClick={() => void submit({ action: 'retry' })}>重试登记</button>
      </div>}
      {message && <div role="status">{message}</div>}
      <div>随全局偏好同步筛选、排序和列设置。搜索词、折叠组和勾选项不保存。</div>
    </div>
  )
}
