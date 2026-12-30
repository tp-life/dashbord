// 只在用户操作时读取原件。检索、自测与独立的划线讲解分别申请授权，禁止沿用自测预览向模型发送。
import { PassageTutor } from './PassageTutor'
import type { Item } from './materials'
import { MarkRecall } from './MarkRecall'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useFeatures } from './runtime'
import { errText, newID } from './shared'
import { blankSource, locationOf, type Source } from './materials'

type Owner = 'book' | 'rss' | 'bookmark'
type Option = { mark: string; kind: 'highlight' | 'bookmark' | 'snapshot'; title: string; label: string; stamp?: string; excerpt?: string }

/** useOwners 无参数，按宿主开关返回可选择的来源与首选值。临时不可用时不自动读取其他来源。 */
function useOwners() {
  const { enabled } = useFeatures()
  const rss = enabled('rss')
  const collect = enabled('collect')
  const fallback: Owner = rss ? 'rss' : 'bookmark'
  const choices = <>
    {rss && <><option value="rss">文章划线</option><option value="book">书籍书签与划线</option></>}
    {collect && <option value="bookmark">收藏快照与划线</option>}
  </>
  return { rss, collect, fallback, choices }
}

/** optionText 接收只读候选，返回已授权的标题和简短定位。收藏的标签已有类型，避免重复展示。 */
function optionText(o: Option) {
  const kind = o.kind === 'bookmark' ? '书签' : '划线'
  return [o.title, ...(['网页快照', '快照划线'].includes(o.label) ? [] : [kind]), o.label, o.mark.slice(0, 8)].join(' · ')
}

/** request 接收工作区标识、最小命令和取消信号，返回指定类型的异步结果。撤权、失效和超时交由控件展示。 */
function request<T>(scope: string, body: object, signal: AbortSignal) {
  return api<T>('/api/practice/materials/original', { method: 'POST', signal, headers: { 'X-Practice-Scope': scope }, body: JSON.stringify(body) })
}

/** OpenMark 接收资料定位、工作区、可选自测开关与当前书目版本，返回按次核验入口。页面离开后禁止迟到的响应触发导航，失败时仍保留自填资料。 */
export function OpenMark({ source, scope, practice, item }: { source: Source; scope: string; practice?: boolean; item?: Item }) {
  const [testing, toggle] = useState(false)
  const [explaining, explain] = useState(false)
  // 使用稳定回调，目录刷新不应误取消正在核对的同版本选文。停用来源后清除入口，下次须再次主动选择。
  const close = useCallback(() => { toggle(false); explain(false) }, [])
  const active = useFeatures().enabled(source.format === 'bookmark' ? 'collect' : 'rss')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef<AbortController | null>(null)
  useEffect(() => () => pending.current?.abort(), [scope, source.mark, source.stamp, active])
  useEffect(() => { if (!active) close() }, [active,close])
  if (!source.mark) return null
  if (!active) return <p className="text-muted">{source.format === 'bookmark' ? '收藏' : '阅读'}已停用，原件引用已保留</p>
  /** open 无参数，异步打开已核对的单个原件。仅允许预定义的宿主路由和受限标识，不采纳来源提供的任意链接。 */
  async function open() {
    if (busy || !scope) return
    const controller = new AbortController()
    pending.current = controller
    setError(''); setBusy(true)
    try {
      const { mark, stamp, format } = source
      const { target } = await request<{target: string}>(scope, { action: 'open', mark, stamp, format }, controller.signal)
      if (controller.signal.aborted) return
      const uuid = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/
      if (!mark || !uuid.test(target) || !uuid.test(mark) || !['book','rss','bookmark'].includes(format)) throw new Error('阅读器定位无效')
      if (format === 'bookmark') {
        // 收藏只接受版本和标记号，自行校验它们指向的快照，避免旧目标被回收后仍然打开。
        if (!stamp || !/^[a-f0-9]{64}$/.test(stamp)) throw new Error('收藏版本无效')
        window.location.hash = '#collect/snapshot/' + mark + '/' + stamp
        return
      }
      window.location.hash = '#rss/' + (format === 'book' ? 'books/' : 'all/') + target + '/mark:' + mark
    } catch (e) {
      if (!controller.signal.aborted) setError(errText(e, '请重新核对阅读标记'))
    } finally { if (pending.current === controller) setBusy(false) }
  }
  return <div className="space-y-1">
    <button type="button" className="ui-btn ui-btn-sm" disabled={busy || !scope} onClick={open}>{busy ? '正在核对…' : '核对并打开原件'}</button>
    {practice && <button type="button" className="ui-btn ui-btn-sm ml-2" disabled={busy || !scope || !source.stamp}
      onClick={() => toggle(true)}>划线自测</button>}
    {item && active && scope && source.stamp && <button type="button" className="ui-btn ui-btn-sm ml-2"
      disabled={busy || testing} onClick={() => explain(true)}>请导师讲解划线或出题</button>}
    {explaining && item && active && scope && <PassageTutor key={scope + item.material + item.heads.join()} item={item} scope={scope} close={close} />}
    {testing && active && scope && <MarkRecall key={scope + source.mark + source.stamp} source={source} scope={scope} close={close} />}
    {(!scope || error) && <Notice tone="warn">{error || '请回到已授权的工作区打开原件'}</Notice>}
  </div>
}

/** MarkPicker 接收当前书目引用、工作区与替换回调，返回只读搜索和单条确认控件。关闭、切换范围和失焦隐藏页面均销毁临时数据。 */
export function MarkPicker({ source, scope, change }: { source: Source; scope: string; change: (s: Source) => void }) {
  const [shown, show] = useState(false)
  const { rss, collect, fallback, choices } = useOwners()
  const [format, choose] = useState<Owner>(source.format === 'bookmark' && collect ? 'bookmark' : source.format === 'book' && rss ? 'book' : fallback)
  const [query, setQuery] = useState('')
  const [options, setOptions] = useState<Option[]>()
  const [selected, select] = useState<Option>()
  const active = format === 'bookmark' ? collect : rss
  const nextOwner = active ? format : fallback
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef<AbortController | null>(null)
  /** clear 无参数，清除临时授权结果，无返回值。取消请求不向用户显示网络报错。 */
  function clear() {
    pending.current?.abort()
    setBusy(false); select(undefined); setOptions(undefined); setError('')
  }
  /** close 无参数，清空标题检索、预览并收起面板，无返回值或持久化操作。 */
  function close() { clear(); setQuery(''); show(false) }
  useEffect(() => {
    /** hide 无参数，仅在页面隐藏时清除选文，页面恢复后需重新选择，无外部异常。 */
    function hide() { if (document.hidden) close() }
    // 功能停用时主动清除仍在屏幕上的结果，并使已发出的请求失效。
    if (!active) { close(); choose(nextOwner); return }
    document.addEventListener('visibilitychange', hide)
    return () => { pending.current?.abort(); document.removeEventListener('visibilitychange', hide) }
  }, [scope, active, nextOwner])
  /** read 接收可选标记号和一次性摘录许可，返回异步加载任务。来源切换时丢弃旧结果，服务出错时不沿用旧标题。 */
  async function read(mark?: string, excerpt = false) {
    const controller = new AbortController()
    clear(); pending.current = controller; setBusy(true)
    try {
      const data = mark ? { action: 'inspect', format, mark, excerpt } : { action: 'find', format, query: query.trim() }
      const { items } = await request<{items: Option[]}>(scope, data, controller.signal)
      if (!controller.signal.aborted) {
        if (mark) select(items[0])
        else setOptions(items)
      }
    } catch (e) {
      if (!controller.signal.aborted) setError(errText(e, '暂时无法读取标记'))
    } finally { if (!controller.signal.aborted) setBusy(false) }
  }
  /** bind 无参数，将确认的格式、标记和版本交给编辑器，未核对时无操作。仅保存资料时才产生修订。 */
  function bind() {
    if (!selected?.stamp) return
    change({ ...blankSource(format), mark: selected.mark, stamp: selected.stamp })
    close()
  }
  return <div className="space-y-2 rounded-lg border border-hairline p-3">
    {source.mark && <p>{locationOf(source)} · {source.mark.slice(0, 8)} · 版本 {source.stamp?.slice(0, 8)}</p>}
    <div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn ui-btn-sm" disabled={!active || !scope} onClick={() => shown ? close() : show(true)}>{shown ? '收起标记选择' : source.mark ? '重新关联阅读标记' : '关联书签或划线'}</button>
      {source.mark && <button type="button" className="ui-btn ui-btn-sm" onClick={() => { close(); change(blankSource(source.format)) }}>解除原件关联</button>}
    </div>
    {!active ? <p className="text-muted">阅读和收藏均已停用，可保留或解除引用</p> : !scope && <p className="text-muted">核对工作区后可选择原件</p>}
    {shown && active && <>
      <p className="text-xs text-muted">仅本次查阅标题和位置。选择后会替换手填定位，请自填资料名。原文、批注和权限不会随资料保存。</p>
      <div className="flex flex-wrap gap-2">
        <select className="ui-select" aria-label="标记来源" value={format} onChange={e => { clear(); setQuery(''); choose(e.target.value as Owner) }}>
          {choices}
        </select>
        <input className="ui-input min-w-0 flex-1" aria-label="原件标题" placeholder="按标题搜索，留空看最近 20 条" maxLength={100} value={query} onChange={e => { clear(); setQuery(e.target.value) }} />
        <button type="button" className="ui-btn" disabled={busy} onClick={() => read()}>查询标记</button>
      </div>
      {source.mark && source.format === format && <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => read(source.mark)}>核对当前标记</button>}
      {busy && <p role="status">正在核对原件…</p>}
      {error && <Notice tone="warn">{error}</Notice>}
      {options && <div className="max-h-52 overflow-auto">
        {!options.length && <p className="text-muted">{format === 'bookmark' ? '没有找到可用快照。请先保存网页正文，同网址有多份快照时仅可选择整页。' : '没有找到标记，可先在阅读中添加书签或划线。'}</p>}
        {options.map(o => <button type="button" className="block min-h-10 w-full border-b border-hairline py-2 text-left hover:bg-canvas" key={o.mark} onClick={() => read(o.mark)}>
          {optionText(o)}
        </button>)}
      </div>}
      {selected && <div className="space-y-2">
        <p className="font-medium">{selected.title} · {selected.label}</p>
        {source.mark === selected.mark && source.stamp !== selected.stamp && <Notice tone="warn">原件版本已变化，关联新版不会改写旧卡片的出处。</Notice>}
        {selected.excerpt && <blockquote className="whitespace-pre-wrap border-l-2 border-primary pl-3">{selected.excerpt}</blockquote>}
        <div className="flex flex-wrap gap-2">
          {selected.kind === 'highlight' && !selected.excerpt && <button type="button" className="ui-btn ui-btn-sm" onClick={() => read(selected.mark, true)}>仅本次预览划线（最多 500 字）</button>}
          <button type="button" className="ui-btn ui-btn-primary ui-btn-sm" onClick={bind}>确认使用此标记</button>
        </div>
      </div>}
    </>}
  </div>
}

// 待登记行仅保留自填别名和弱引用。不同来源共用一份待确认清单，每条的操作号在断网重试时保持不变。
type PendingMark = { id: string; title: string; source: Source }

/** MarkBatch 接收工作区、关闭与完成回调，返回跨书籍、文章和收藏的批量登记窗口。失效时保留未提交的清单，允许单独移除并重选。 */
export function MarkBatch({ scope, close, saved }: { scope: string; close: () => void; saved: () => void }) {
  const { rss, collect, fallback, choices } = useOwners()
  const [format, setFormat] = useState<Owner>(fallback)
  const [query, setQuery] = useState('')
  const [options, setOptions] = useState<Option[]>()
  // 每次只在当前候选下展示一个选段。待登记行只含本人的别名、标记与版本，不持有选文和原件标题。
  const [preview, setPreview] = useState<Option>()
  const [rows, setRows] = useState<PendingMark[]>([])
  const [busy, setBusy] = useState(false)
  const active = format === 'bookmark' ? collect : rss
  const nextOwner = active ? format : fallback
  const [error, setError] = useState('')
  const controller = useRef<AbortController | null>(null)
  const submitting = useRef(false)
  useEffect(() => {
    /** hide 无参数，清理临时标题和搜索词，保留自填别名。已确认的写操作不因切入后台而重复发送。 */
    function hide() {
      if (!document.hidden) return
      if (!submitting.current) { controller.current?.abort(); setBusy(false) }
      setOptions(undefined); setPreview(undefined); setQuery('')
    }
    if (!active) {
      // 临时停用时仍保留用户填写的别名，允许移除不可用条目，再继续登记其他来源。
      controller.current?.abort()
      setPreview(undefined); setOptions(undefined); setQuery(''); setBusy(false)
      if (rss || collect) setFormat(nextOwner)
      else close()
      return
    }
    document.addEventListener('visibilitychange', hide)
    return () => { controller.current?.abort(); document.removeEventListener('visibilitychange', hide) }
  }, [active, scope, nextOwner])

  /** load 接收可选标记号与仅本次预览许可，异步查询、预览或选入清单。来源失效清除候选，改版需重新核对。 */
  async function load(mark?: string, excerpt = false) {
    if (busy || submitting.current) return
    controller.current?.abort()
    const c = new AbortController()
    controller.current = c
    setBusy(true); setError(''); setPreview(undefined)
    try {
      const body = mark ? { action: 'inspect', mark, format, excerpt } : { action: 'find', format, query: query.trim() }
      const { items } = await request<{items: Option[]}>(scope, body, c.signal)
      if (c.signal.aborted) return
      if (!mark) { setOptions(items); return }
      const selected = items[0]
      if (excerpt) {
        if (!selected.excerpt) throw new Error('这处划线没有可预览的文字')
        setPreview(selected)
        return
      }
      // 选择时不再请求选文。用户正在查看的内容和待登记版本必须相同，提交前服务端还会独立复核。
      if (preview?.mark === mark && preview.stamp !== selected.stamp) throw new Error('预览后原件已变化，请重新查询并核对')
      const next = { id: newID(), title: '', source: { ...blankSource(format), mark, stamp: selected.stamp } }
      setRows([...rows, next])
    } catch (e) {
      if (!c.signal.aborted) { setOptions(undefined); setError(errText(e, '阅读标记暂不可用')) }
    } finally { if (!c.signal.aborted) setBusy(false) }
  }

  const unavailable = rows.some(r => r.source.format === 'bookmark' ? !collect : !rss)
  const ready = !unavailable && rows.length > 0 && rows.every(r => !!r.title.trim())
  /** submit 无参数，返回整批提交任务。只提交自填内容和已核验的弱引用。提交期间锁住清单，失败后原样重试沿用操作号。 */
  async function submit() {
    if (!ready || busy || submitting.current) return
    submitting.current = true
    setBusy(true); setError(''); setOptions(undefined); setPreview(undefined)
    const c = new AbortController()
    controller.current = c
    try {
      await api('/api/practice/materials/marks', { method: 'POST', signal: c.signal, headers: { 'X-Practice-Scope': scope },
        body: JSON.stringify({ confirm: true, items: rows }) })
      if (!c.signal.aborted) saved()
    } catch (e) {
      if (!c.signal.aborted) setError(errText(e, '请保留原选择并重试'))
    } finally { submitting.current = false; setBusy(false) }
  }

  return <Dialog open wide mobileFullscreen title="批量登记阅读标记" onClose={() => { if (!submitting.current) close() }}>
    <fieldset disabled={busy} className="min-w-0 space-y-3 break-words text-sm">
      <p className="text-muted">可混选文章划线、书中标记和收藏快照或划线，每处独立登记。请为每项自填名称。每次只预览一处划线，最多 500 字，原文和权限不随资料保存。</p>
      <div className="flex flex-wrap gap-2">
        <select aria-label="批量标记来源" className="ui-select" value={format} onChange={e => { setFormat(e.target.value as Owner); setOptions(undefined); setQuery(''); setPreview(undefined) }}>
          {choices}
        </select>
        <input aria-label="批量原件标题" className="ui-input min-w-0 flex-1" maxLength={100} placeholder="按标题查找最近 20 项" value={query} onChange={e => { setQuery(e.target.value); setOptions(undefined); setPreview(undefined) }} />
        <button type="button" className="ui-btn" onClick={() => load()}>查询标记</button>
      </div>
      {options && <div className="max-h-48 space-y-1 overflow-auto">
        {!options.length && <p className="text-muted">没有匹配的阅读标记</p>}
        {options.map(o => {
          const index = rows.findIndex(r => r.source.mark === o.mark && r.source.format === format)
          const expanded = preview?.mark === o.mark
          return <div key={o.mark} className="rounded-lg bg-canvas px-2 py-1">
            <div className="flex items-center gap-2">
              <button type="button" className="flex min-h-10 min-w-0 flex-1 items-center justify-between gap-2 text-left" disabled={index >= 0 || rows.length >= 10} onClick={() => load(o.mark)}>
                <span className="min-w-0 break-words">{optionText(o)}</span>
                <span className="shrink-0 text-primary">{index >= 0 ? '已选 ' + (index+1) : '选择'}</span>
              </button>
              {o.kind === 'highlight' && <button type="button" className="ui-btn ui-btn-sm shrink-0" aria-expanded={expanded}
                aria-label={(expanded ? '收起划线 ' : '预览划线 ') + o.mark.slice(0,8)}
                onClick={() => expanded ? setPreview(undefined) : load(o.mark, true)}>{expanded ? '收起' : '预览'}</button>}
            </div>
            {expanded && <blockquote className="mb-2 whitespace-pre-wrap break-words border-l-2 border-primary pl-3">{preview.excerpt}</blockquote>}
          </div>
        })}
      </div>}
      {unavailable && <Notice tone="warn">部分来源已停用，请先移除对应条目或重新启用来源。</Notice>}
      <h3 className="font-medium">待登记 · {rows.length} / 10</h3>
      {rows.map((row,i) => <div className="space-y-1 rounded-lg border border-hairline p-2" key={row.id}>
        <p className="text-xs text-muted">第 {i+1} 项 · {locationOf(row.source)} · {row.source.mark?.slice(0,8)} · 版本 {row.source.stamp?.slice(0,8)}</p>
        <div className="flex gap-2">
          <input className="ui-input min-w-0 flex-1" aria-label={'第 '+(i+1)+' 项资料名称'} maxLength={160} placeholder="填写学习资料名称" value={row.title}
            onChange={e => setRows(rows.map(r => r === row ? { ...r, title: e.target.value } : r))} />
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => { setRows(rows.filter(r => r !== row)); setError('') }}>移除第 {i+1} 项</button>
        </div>
      </div>)}
      {error && <Notice tone="warn">{error}</Notice>}
      <div className="flex flex-wrap justify-end gap-2">
        <button type="button" className="ui-btn" onClick={close}>取消</button>
        <button type="button" className="ui-btn ui-btn-primary" disabled={!ready} onClick={submit}>{busy ? '核对中…' : '确认登记 '+rows.length+' 项'}</button>
      </div>
    </fieldset>
  </Dialog>
}
