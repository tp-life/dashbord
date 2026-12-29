/** 知识库问答与建议面板。所有授权、历史、索引开关只存在当前工作区内存，不持久化、不跨设备同步。 */
import { useEffect, useMemo, useRef, useState, type MutableRefObject } from 'react'
import { ExternalLink, Loader2, RotateCcw, Send, ShieldCheck, Sparkles } from 'lucide-react'
import { Dialog, computeLineDiff, openLink, useLiveEvent, useShell } from './runtime'
import { aiKbApi, noteTitle, openNote, type AIEvidenceItem, type AIEvidenceReq, type AIEvidenceRes, type AIProof, type AIScopeKind, type AIUndo, type AIWritePreview, type AIWriteRequest, type Note } from './api'
import { openSearchLocation } from './searchLocation'

export interface AIEntry { id?: string; text?: string; query?: string; question?: string }
export interface AIHistoryItem { scopeKey: string; proof: AIProof; time: number }
interface DialogProps {
  entry: AIEntry
  history: MutableRefObject<AIHistoryItem[]>
  notes: Note[]
  activeNote?: Note
  onClose: () => void
  onMutated: () => void
}
type WriteMode = AIWriteRequest['mode']
type VerifiedAnswer = { proof: AIProof; citations: AIEvidenceItem[]; model?: string }

const scopes: Record<AIScopeKind, string> = {
  selection: '当前选区', note: '当前笔记', notes: '指定多篇', folder: '指定目录', search: '搜索结果', kb: '全知识库', workbench: '全工作台',
}
const modes: Record<WriteMode, string> = {
  new_note: '新建笔记', append: '追加到当前笔记', insert_after: '保留原文并插入', replace_selection: '替换选区', replace_body: '替换整篇正文',
}

/** 输入 notes（目录元数据数组），返回允许在本地选择器中显示的页面。先过滤祖先，未知、循环或过深均隐藏，后端仍独立核验。 */
function visibleNotes(notes: Note[]) {
  const lookup = new Map(notes.map(n => [n.id, n]))
  return notes.filter(n => {
    let page: Note | undefined = n
    for (let depth = 0; page && depth <= 64; depth++) {
      if (page.ai_exclude || page.locked || page.deleted_at) return false
      if (!page.parent_id) return true
      page = lookup.get(page.parent_id)
    }
    return false
  })
}

/** 接收原始答案字符串，返回可独立勾选的段落；空行不作为建议，不会触发写入。 */
function answerParts(answer: string) {
  return answer.split('\n\n').map(p => p.trim()).filter(Boolean)
}

/** 接收 DialogProps（来源、当前页、目录、会话及宿主回调），返回问答对话框；权限变化、网络和版本错误在框内显示。 */
export function NotesAIDialog({ entry, notes, activeNote, history, onClose, onMutated }: DialogProps) {
  const { notify } = useShell()
  const visible = useMemo(() => visibleNotes(notes), [notes])
  const current = visible.find(n => n.id === activeNote?.id)
  const [scope, setScope] = useState<AIScopeKind>(entry.query !== undefined ? 'search' : entry.text ? 'selection' : 'note')
  const [question, setQuestion] = useState(entry.question || '')
  const [search, setSearch] = useState(entry.query || '')
  const [selection, setSelection] = useState(entry.text || '')
  const [folder, setFolder] = useState(current?.parent_id || current?.id || '')
  const [picked, setPicked] = useState<string[]>([])
  const [filter, setFilter] = useState('')
  const [semantic, setSemantic] = useState(false)
  const [preview, setPreview] = useState<AIEvidenceRes | null>(null)
  const [approved, setApproved] = useState(false)
  const [answer, setAnswer] = useState<VerifiedAnswer | null>(null)
  const [accepted, setAccepted] = useState<number[]>([])
  const [mode, setMode] = useState<WriteMode>('new_note')
  const [plan, setPlan] = useState<{ request: AIWriteRequest; diff: AIWritePreview } | null>(null)
  const [undo, setUndo] = useState<AIUndo | null>(null)
  const [busy, setBusy] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const inFlight = useRef<AbortController | null>(null)
  const token = useRef('')
  const committing = useRef(false)

  const local = scope === 'note' || scope === 'selection'
  const request: AIEvidenceReq = {
    scope, question: question.trim(), semantic: scope !== 'selection' && semantic,
    ...(local ? { note_id: current?.id } : {}),
    ...(scope === 'selection' ? { selection_text: selection.trim() } : {}),
    ...(scope === 'folder' ? { folder_id: folder } : {}),
    ...(scope === 'notes' ? { note_ids: [...picked].sort() } : {}),
    ...(scope === 'search' ? { search_query: search.trim() } : {}),
  }
  // 仅在完全相同的资料范围中提供回看入口。对话不自动作为下一次发送的上下文。
  const scopeKey = JSON.stringify({ ...request, question: '' })
  const recent = history.current.filter(h => h.scopeKey === scopeKey && Date.now() - h.time < 1800000)
  const ready = !!question.trim() && (!local || !!current) && (scope !== 'selection' || !!selection.trim()) &&
    (scope !== 'notes' || !!picked.length) && (scope !== 'folder' || !!folder) && (scope !== 'search' || !!search.trim())
  const tasks = scope === 'selection' ? ['解释这段内容', '润色这段文字', '翻译为英文'] :
    scope === 'note' ? ['摘要', '提炼大纲', '提取待办'] : ['比较异同', '整理共识与分歧', '提取行动项']
  const parts = answerParts(answer?.proof.answer || '')

  /** 无参数，取消当前请求并销毁未用票据，无返回值；断网时过期时间仍会令授权失效。 */
  function cancel() {
    inFlight.current?.abort()
    inFlight.current = null
    const id = token.current
    token.current = ''
    if (id) void aiKbApi.revoke(id).catch(() => {})
  }

  /** message 为可选提示字符串。问题、范围和权限发生变化时清除派生视图，无返回值，无业务写入。 */
  function invalidate(message = '') {
    cancel()
    setBusy(false)
    setPreview(null)
    setApproved(false)
    setAnswer(null)
    setPlan(null)
    setError(message)
  }

  useEffect(() => cancel, [])
  useLiveEvent(event => {
    if (event.type !== 'notes.changed' && event.type !== 'reset') return
    // 自己的提交也会收到刷新。保留撤销票据，提交结束时统一清除预览，避免重复请求或提前丢失撤销。
    if (!committing.current && (preview || answer || busy)) invalidate('资料发生变化，请重新预览或核验历史。')
    if (event.type === 'reset') history.current = []
  })

  /** 接收异步读取任务（参数为 AbortSignal），返回完成承诺。切换范围后丢弃迟到结果，异常转成界面提示。 */
  async function read<T>(task: (signal: AbortSignal) => Promise<T>, done: (value: T) => void) {
    inFlight.current?.abort()
    const ctrl = new AbortController()
    inFlight.current = ctrl
    setBusy(true)
    setError('')
    try {
      const value = await task(ctrl.signal)
      if (!ctrl.signal.aborted) done(value)
    } catch (e) {
      if (!ctrl.signal.aborted) invalidate(e instanceof Error ? e.message : '读取失败，请重新预览')
    } finally {
      if (inFlight.current === ctrl) {
        inFlight.current = null
        setBusy(false)
      }
    }
  }

  /** 无参数，按当前表单生成本机预览。返回异步任务，失败时不创建客户端授权。 */
  function inspect() {
    invalidate()
    return read(signal => aiKbApi.evidence(request, signal), result => {
      token.current = result.preview_id || ''
      setPreview(result)
    })
  }

  /** result 为已验证的回答，初始化段落选择和写入方式，无返回值；默认新建，避免误覆盖原文。 */
  function show(result: VerifiedAnswer) {
    setQuestion(result.proof.request.question)
    setAnswer(result)
    setAccepted(answerParts(result.proof.answer).map((_, i) => i))
    setMode('new_note')
    setPlan(null)
  }

  /** 无参数，发送本次已确认预览。返回异步任务或提前结束；无证据的回答不进入历史、不提供写入。 */
  function ask() {
    if (!approved || !token.current || busy) return
    const id = token.current
    setApproved(false)
    return read(signal => aiKbApi.ask(request, id, signal), result => {
      token.current = ''
      setPreview(null)
      if (result.insufficient_evidence || !result.receipt) {
        setError(result.answer)
        return
      }
      const proof = { request, answer: result.answer, receipt: result.receipt }
      history.current = [{ scopeKey, proof, time: Date.now() }, ...history.current].slice(0, 15)
      show({ proof, citations: result.citations, model: result.model })
    })
  }

  /** proof 为历史凭据，id 为可选证据编号。返回核验任务；权限或版本变化时不回显旧标题、摘要或回答。 */
  function verify(proof: AIProof, id?: string) {
    invalidate()
    return read(signal => aiKbApi.verify(proof, signal), citations => {
      if (!id) return show({ proof, citations })
      const item = citations.find(c => c.evidence_id === id)
      if (!item) return setError('引用已失效。')
      onClose()
      if (item.link) openLink(item.link)
      else openSearchLocation(item.note_id, { ...item, updated_at: item.note_updated_at })
    })
  }

  /** 无参数，返回后端计算的写入预览任务。只提交勾选段落，目标需要版本，差异确认前不产生修订。 */
  function previewWrite() {
    if (!answer) return
    const req: AIWriteRequest = {
      mode, proof: answer.proof, content: parts.filter((_, i) => accepted.includes(i)).join('\n\n'),
      ...(mode === 'new_note' ? { title: 'AI 整理 · ' + question.trim().slice(0, 36) } :
        { target_note_id: current?.id, base_updated_at: current?.updated_at }),
    }
    return read(signal => aiKbApi.preview(req, signal), diff => setPlan({ request: { ...req, write_id: diff.write_id }, diff }))
  }

  /** isUndo 为是否撤销的布尔值。返回写入任务；提交期间防重入，冲突时不尝试自动重放或强制覆盖。 */
  async function commit(isUndo: boolean) {
    if (committing.current) return
    committing.current = true
    setSaving(true)
    try {
      if (isUndo && undo) {
        await aiKbApi.undo(undo)
        setUndo(null)
        notify('已撤销本次写入')
      } else if (!isUndo && plan) {
        const saved = await aiKbApi.apply(plan.request)
        setUndo({ note_id: saved.note.id, revision_id: saved.revision_id, undo_id: saved.undo_id })
        notify('已保存所选建议')
      }
      invalidate()
      onMutated()
    } catch (e) {
      invalidate(e instanceof Error ? e.message : '保存失败，请重新核验')
    } finally {
      committing.current = false
      setSaving(false)
    }
  }

  return (
    <Dialog open onClose={() => { if (!saving) onClose() }} title="知识库 AI 问答" wide>
      <div className="space-y-3 text-[13px] text-body">
        <fieldset disabled={saving} className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <select aria-label="资料范围" className="ui-input max-w-44" value={scope} onChange={e => {
              invalidate()
              setScope(e.target.value as AIScopeKind)
              setQuestion('')
              setSemantic(false)
            }}>
              {Object.entries(scopes).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            </select>
            <span className="inline-flex items-center gap-1 text-xs text-muted"><ShieldCheck className="h-3.5 w-3.5" /> 已排除加锁、回收站及禁止 AI 的笔记和子页</span>
          </div>
          {local && <div className="truncate text-xs text-muted">{current ? noteTitle(current) : '当前页面不可用于 AI，请选择可用笔记。'}</div>}
          {scope === 'selection' && current && <textarea aria-label="当前选区" className="ui-textarea w-full" placeholder="请输入当前笔记中的原文" value={selection} onChange={e => { invalidate(); setSelection(e.target.value) }} />}
          {scope === 'folder' && <select aria-label="指定目录" className="ui-input w-full" value={folder} onChange={e => { invalidate(); setFolder(e.target.value) }}>
            <option value="">选择页面及其下级目录</option>
            {visible.map(n => <option key={n.id} value={n.id}>{noteTitle(n)}</option>)}
          </select>}
          {scope === 'search' && <input aria-label="搜索条件" className="ui-input w-full" value={search} placeholder="输入搜索条件" onChange={e => { invalidate(); setSearch(e.target.value) }} />}
          {scope === 'notes' && <div className="space-y-1">
            <input className="ui-input w-full" placeholder={'筛选可用笔记 · 已选 ' + picked.length + ' 篇'} value={filter} onChange={e => setFilter(e.target.value)} />
            <div className="grid max-h-36 gap-1 overflow-auto sm:grid-cols-2">
              {visible.filter(n => noteTitle(n).toLowerCase().includes(filter.toLowerCase())).slice(0, 100).map(n => (
                <label key={n.id} className="flex min-w-0 items-center gap-2 p-1">
                  <input type="checkbox" checked={picked.includes(n.id)} onChange={e => {
                    invalidate()
                    setPicked(e.target.checked ? [...picked, n.id] : picked.filter(id => id !== n.id))
                  }} /><span className="truncate">{noteTitle(n)}</span>
                </label>
              ))}
            </div>
          </div>}
          {scope === 'workbench' && <p className="text-xs text-muted">通过工作台公开检索获取其他已启用模块的标题与摘要，发送前可核对全部资料。</p>}
          <div className="flex flex-wrap gap-1.5">
            {tasks.map(text => <button key={text} type="button" className="ui-btn ui-btn-sm" onClick={() => { invalidate(); setQuestion(text) }}>{text}</button>)}
          </div>
          <textarea aria-label="提问" rows={2} className="ui-textarea w-full" value={question} maxLength={4000} placeholder="想了解什么？" onChange={e => { invalidate(); setQuestion(e.target.value) }} />
          <div className="flex flex-wrap items-center justify-between gap-2">
            {scope !== 'selection' && <label className="flex items-center gap-2 text-xs text-muted">
              <input type="checkbox" checked={semantic} onChange={e => { invalidate(); setSemantic(e.target.checked) }} />
              启用本地语义检索（不向外部发送向量）
            </label>}
            <button className="ui-btn ui-btn-sm ml-auto" disabled={!ready || busy} onClick={inspect}><Sparkles className="h-3.5 w-3.5" /> 预览证据</button>
          </div>
          {busy && <div className="flex items-center gap-2 text-muted"><Loader2 className="h-4 w-4 animate-spin" /> 正在处理… <button className="ui-btn ui-btn-sm" onClick={() => invalidate('已取消请求并撤销发送授权。')}>取消并撤权</button></div>}
          {error && <p role="alert" className="text-tone-warn">{error}</p>}
          {preview && <section className="space-y-2 rounded-lg border border-hairline p-3">
            <div className="font-medium text-ink">{preview.provider} · {scopes[scope]} · {preview.evidence.length} 条证据 · {preview.total_chars} 字</div>
            {preview.semantic_model && <p className="text-xs text-muted">{preview.semantic_model}</p>}
            {preview.insufficient_evidence ? <p>没有足够的可读资料。若刚编辑过笔记，请等待保存后再试。</p> : <>
              <div className="max-h-64 space-y-2 overflow-auto rounded-md bg-canvas p-2">
                {preview.evidence.map(item => <div key={item.evidence_id} className="break-words">
                  <div className="font-medium">[{item.evidence_id}] {item.note_title} · {item.link?.module || '第 ' + (item.paragraph_index + 1) + ' 段'}</div>
                  <p className="whitespace-pre-wrap text-xs leading-5">{item.snippet}</p>
                </div>)}
              </div>
              <p className="whitespace-pre-wrap break-words text-xs">问题 · {request.question}</p>
              <p className="text-xs text-muted">授权仅限本次。撤销可停止后续请求，已经发送的内容无法保证从外部服务撤回。</p>
              {preview.configured && <div className="flex flex-wrap items-center gap-2">
                <label className="flex items-center gap-1.5"><input type="checkbox" checked={approved} disabled={busy} onChange={e => setApproved(e.target.checked)} /> 允许向上述模型发送这些资料</label>
                <button className="ui-btn ui-btn-sm" onClick={() => invalidate('已撤销本次授权。')}>撤销授权</button>
                <button className="ui-btn ui-btn-sm ui-btn-primary ml-auto" disabled={busy || !approved} onClick={ask}><Send className="h-3.5 w-3.5" /> 发送</button>
              </div>}
            </>}
          </section>}
          {answer && <section className="space-y-2 border-t border-hairline pt-3">
            <div className="font-medium text-ink">{answer.model || '已核验的回答'} · 勾选要保留的段落</div>
            {parts.map((part, i) => <label key={i} className="flex items-start gap-2 rounded-md bg-canvas p-2">
              <input type="checkbox" className="mt-1" checked={accepted.includes(i)} onChange={e => {
                setPlan(null)
                setAccepted(e.target.checked ? [...accepted, i] : accepted.filter(index => index !== i))
              }} />
              <span className="min-w-0 whitespace-pre-wrap break-words">{part}</span>
            </label>)}
            <div className="flex flex-wrap gap-2">
              {answer.citations.map(item => <button key={item.evidence_id} className="ui-btn ui-btn-sm max-w-full" disabled={busy} onClick={() => verify(answer.proof, item.evidence_id)}>
                <ExternalLink className="h-3.5 w-3.5" /><span className="truncate">[{item.evidence_id}] {item.note_title}</span>
              </button>)}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <select aria-label="写入方式" className="ui-input max-w-48" value={mode} onChange={e => { setMode(e.target.value as WriteMode); setPlan(null) }}>
                {Object.entries(modes).filter(([key]) => key === 'new_note' || current && (key === 'append' || (key === 'replace_body' ? scope === 'note' : scope === 'selection'))).map(([k, name]) => <option key={k} value={k}>{name}</option>)}
              </select>
              <button className="ui-btn ui-btn-sm" disabled={!accepted.length || busy} onClick={previewWrite}>预览差异</button>
              <button className="ui-btn ui-btn-sm ui-btn-ghost" onClick={() => invalidate()}>拒绝建议</button>
            </div>
            {plan && <div className="space-y-2 rounded-md border border-hairline p-2">
              <div>{modes[plan.request.mode]} · {plan.diff.title}</div>
              <div className="max-h-52 overflow-auto font-mono text-xs">
                {computeLineDiff(plan.diff.before, plan.diff.after).map((line, i) => <div key={i} className={'whitespace-pre-wrap break-words p-1 ' + (line.kind === 'add' ? 'bg-tone-ok-soft text-tone-ok' : line.kind === 'del' ? 'bg-tone-error-soft text-tone-error line-through' : '')}>
                  {line.kind === 'add' ? '+ ' : line.kind === 'del' ? '− ' : '  '}{line.text}
                </div>)}
              </div>
              <button className="ui-btn ui-btn-primary ui-btn-sm" disabled={busy} onClick={() => commit(false)}>接受所选建议并写入</button>
            </div>}
          </section>}
          {undo && <div className="flex items-center gap-2">
            <button className="ui-btn ui-btn-sm" onClick={() => { onClose(); openNote(undo.note_id) }}>查看写入的笔记</button>
            <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => commit(true)}><RotateCcw className="h-3.5 w-3.5" /> 撤销写入</button>
          </div>}
          {!!recent.length && <details className="text-xs text-muted">
            <summary className="cursor-pointer">当前范围的本机会话 · {recent.length} 条（30 分钟内可核验）</summary>
            <div className="mt-2 flex flex-wrap gap-1.5">
              {recent.map(item => <button key={item.proof.receipt} className="ui-btn ui-btn-sm" disabled={busy} onClick={() => verify(item.proof)}>核验并回看 {new Date(item.time).toLocaleTimeString()}</button>)}
              <button className="ui-btn ui-btn-sm" onClick={() => {
                recent.forEach(item => void aiKbApi.revoke(item.proof.receipt).catch(() => {}))
                history.current = history.current.filter(item => item.scopeKey !== scopeKey)
                invalidate('已清除当前范围的会话。')
              }}>清除当前会话</button>
            </div>
          </details>}
        </fieldset>
      </div>
    </Dialog>
  )
}
