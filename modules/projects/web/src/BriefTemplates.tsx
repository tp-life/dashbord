/** 项目交接模板只接受用户填写的静态文字。编辑状态仅留在窗口中，不读取任务、附件或本机工作区。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useLiveEvent } from './runtime'
import { useResourceWindow } from './useResourceVisibility'

const kinds = { feature: '功能开发', fix: '缺陷修复', review: '只读审阅' }
type Draft = { kind: keyof typeof kinds; name: string; text: string }
type Item = Draft & { id: string }
type Library = { scope: string; items: Item[]; updated_at: string }
const empty: Draft = { kind: 'feature', name: '', text: '' }

/** 接收 item（已保存的项目模板），返回选项名称，无异常。以短标识区分两端离线修改后保留的同名副本。 */
export function templateLabel(item: Item) {
  return item.name + ' · ' + kinds[item.kind] + ' · ' + item.id.slice(0, 8)
}

/** 接收 root（项目接口前缀）和 signal（取消信号），返回模板集合的 Promise。请求失败或服务版本不兼容时拒绝。 */
export async function readTemplates(root: string, signal: AbortSignal) {
  const result = await api<Library>(root + '/handoff-templates', { cache: 'no-store', signal })
  // 模板标识由内容决定，重复标识或未知基础类型会使下拉框显示和实际提交的授权范围不一致。
  if (!result.updated_at || typeof result.scope !== 'string' || !/^[a-f0-9]{64}$/.test(result.scope) ||
      !Array.isArray(result.items) || result.items.some(item => !item || typeof item.id !== 'string' ||
        !/^[a-f0-9]{64}$/.test(item.id) || !Object.hasOwn(kinds, item.kind) ||
        typeof item.name !== 'string' || typeof item.text !== 'string') ||
      new Set(result.items.map(item => item.id)).size !== result.items.length) throw new Error('无法读取项目交接模板')
  return result
}

/** 接收 root（项目接口前缀）与 close（关闭回调），返回项目模板管理窗口。读取失败保留手稿，提交失败须手动核对。 */
export function BriefTemplates({ root, close }: { root: string; close: () => void }) {
  // 空串表示首次加载，null 表示本窗口已永久失效。切回原身份也不能让迟到的旧保存回执重新生效。
  const scope = useRef<string | null>('')
  const { visibility, isCurrent } = useResourceWindow()
  const [verified, setVerified] = useState(0)
  const [expired, setExpired] = useState(false)
  const [library, setLibrary] = useState<Library>()
  const [revision, setRevision] = useState(0)
  const [source, setSource] = useState<Item>()
  const [draft, setDraft] = useState(empty)
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(true)
  const [readError, setReadError] = useState('')
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const missing = source && !library?.items.some(row => row.id === source.id)
  const original = source ?? empty
  const dirty = draft.kind !== original.kind || draft.name !== original.name || draft.text !== original.text
  const bytes = new TextEncoder().encode(draft.text.trim()).length
  const valid = !!draft.name.trim() && bytes > 0 && bytes <= 6000 && draft.text.trim().split('\n').length <= 100

  /** 无参数刷新列表，无返回或异常。编辑对象按不可变标识匹配，刷新不以同名模板覆盖本次输入。 */
  function refresh() {
    if (scope.current === null) return
    setLoading(true)
    setRevision(value => value + 1)
  }

  /** 接收宿主事件，无返回值。项目同步后刷新可用选项，功能权限更新时退出当前会话。 */
  useLiveEvent(event => {
    if (event.type === 'features.changed') close()
    else if (event.type === 'projects.changed' || event.type === 'reset') refresh()
  })

  /** 无参数读取当前项目并返回取消函数。刷新重叠时丢弃旧响应，读取失败后禁止沿用旧版本写入。 */
  useEffect(() => {
    if (!visibility || scope.current === null) return
    const ctrl = new AbortController()
    /** 无参数加载项目版本与列表，返回 Promise<void>，错误在窗口内提示。 */
    async function load() {
      try {
        const result = await readTemplates(root, ctrl.signal)
        if (ctrl.signal.aborted || !isCurrent()) return
        // 只有原身份可以在项目同步后继续编辑。换账号或服务重启时清空旧窗口，不能将旧手稿另存到新会话。
        if (scope.current && scope.current !== result.scope) {
          scope.current = null
          setExpired(true)
          setLibrary(undefined)
          setDraft(empty)
          setSource(undefined)
          setMessage('')
          setError('')
          return
        }
        scope.current = result.scope
        setLibrary(result)
        setVerified(visibility)
        setReadError('')
      } catch (e) {
        if (!ctrl.signal.aborted && isCurrent()) setReadError(e instanceof Error ? e.message : '读取模板失败')
      } finally {
        if (!ctrl.signal.aborted) setLoading(false)
      }
    }
    void load()
    return () => ctrl.abort()
  }, [root, revision, visibility])

  /** 接收 item（模板或空白），无返回值。仅复制允许编辑的字段，避免把旧内容标识随新正文写回。 */
  function edit(item?: Item) {
    if (dirty && !window.confirm('放弃未保存的模板修改？')) return
    setSource(item)
    setDraft(item ? { kind: item.kind, name: item.name, text: item.text } : empty)
    setMessage('')
    setError('')
  }

  /** 无参数关闭窗口，无返回值。失效窗口不再接收旧回执，其他情况先等待写入完成。 */
  function dismiss() {
    if (expired || (!busy && (!dirty || window.confirm('放弃未保存的模板修改并关闭？')))) close()
  }

  /** 接收 action（保存、另存或删除），返回 Promise<void>。失败只重读项目，不能重放写操作或静默丢弃正在编辑的内容。 */
  async function apply(action: 'save' | 'copy' | 'remove') {
    if (!library || scope.current !== library.scope || !isCurrent() || verified !== visibility ||
        busy || loading || readError || (missing && action !== 'copy')) return
    const remove = action === 'remove'
    if (remove && (!source || !window.confirm('移除项目模板「' + templateLabel(source) + '」并放弃当前修改？此操作会随项目同步。'))) return
    setBusy(true)
    setError('')
    setMessage('')
    try {
      const result = await api<{ saved: boolean; scope: string }>(root + '/handoff-templates', {
        method: 'POST',
        body: JSON.stringify({ scope: library.scope, action: remove ? 'remove' : 'save', expected: library.updated_at,
          id: action === 'copy' ? undefined : source?.id, template: remove ? undefined : draft }),
      })
      if (scope.current !== library.scope || !isCurrent()) return
      if (result.saved !== true || result.scope !== library.scope) throw new Error('未收到保存回执，请核对模板列表')
      setMessage(remove ? '模板已移除' : '模板已保存，可在手工交接中选择')
      setSource(undefined)
      setDraft(empty)
    } catch (e) {
      if (scope.current === library.scope && isCurrent()) setError(e instanceof Error ? e.message : '无法保存，请核对模板列表')
    } finally {
      setBusy(false)
      // 写入可能已经提交。恢复前台后只能重读列表，不得自动重交或用上一周期的回执清空手稿。
      if (scope.current === library.scope) {
        if (!isCurrent()) setError('保存期间窗口状态已变化，请先核对模板列表，再决定是否继续编辑。')
        refresh()
      }
    }
  }

  // 保留同一身份的手稿，但在重新确认之前不把旧窗口中的表单和模板正文挂回页面。
  const ready = !expired && visibility !== 0 && verified === visibility
  return <Dialog title="项目交接模板" onClose={dismiss}
    description="模板随项目同步和备份。只填写可共享的说明，避免凭据、本机路径和私有资料。"
    footer={<button type="button" className="ui-btn" disabled={busy && !expired} onClick={dismiss}>关闭</button>}>
    {expired && <Notice tone="error">编辑身份或项目数据已变化，请关闭后重新打开模板。</Notice>}
    {!expired && !ready && (!readError || loading) && <p role="status">正在核对模板编辑身份…</p>}
    {!expired && readError && !loading && <Notice tone="error">{readError} <button type="button" className="ui-btn" onClick={refresh}>重试</button></Notice>}
    {ready && <fieldset disabled={busy} className="space-y-3 text-[13px]">
      {error && <Notice tone="error">{error}</Notice>}
      {message && <p role="status">{message}</p>}
      <label className="block">项目模板
        <select className="ui-select w-full" value={source?.id ?? ''} disabled={loading || !!readError}
          onChange={e => edit(library?.items.find(item => item.id === e.target.value))}>
          <option value="">{loading ? '正在读取…' : '新建模板'}</option>
          {missing && <option value={source.id} disabled>原模板已变更</option>}
          {library?.items.map(item => <option key={item.id} value={item.id}>{templateLabel(item)}</option>)}
        </select>
      </label>
      {missing && <p role="status">原模板已被替换或移除。可另存当前内容，或重新选择。</p>}
      <label className="block">名称
        <input className="ui-input w-full" placeholder="例如，接口变更复核" value={draft.name}
          onChange={e => setDraft({ ...draft, name: e.target.value })} />
      </label>
      <label className="block">基础模板
        <select className="ui-select w-full" value={draft.kind} onChange={e => setDraft({ ...draft, kind: e.target.value as Draft['kind'] })}>
          {Object.entries(kinds).map(([kind, name]) => <option key={kind} value={kind}>{name}</option>)}
        </select>
      </label>
      <label className="block">补充说明（Markdown）
        <textarea className="ui-textarea w-full" rows={8} value={draft.text} placeholder="写下范围、注意事项或验收样例"
          onChange={e => setDraft({ ...draft, text: e.target.value })} />
      </label>
      <p className="text-xs text-muted">名称最多 60 个字符，说明最多 100 行，已用 {bytes} / 6000 字节。模板不会自动读取资料或执行命令。</p>
      <fieldset disabled={loading || !!readError || !library} className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn" disabled={!!missing || !valid || !dirty} onClick={() => void apply('save')}>保存模板</button>
        {source && <>
          <button type="button" className="ui-btn" disabled={!valid || (!missing && !dirty)} onClick={() => void apply('copy')}>另存为新模板</button>
          <button type="button" className="ui-btn" disabled={!!missing} onClick={() => void apply('remove')}>移除原模板</button>
        </>}
      </fieldset>
    </fieldset>}
  </Dialog>
}
