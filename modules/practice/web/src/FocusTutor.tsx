/** 专注内的单次辅导。草稿、选段、模型回执和许可仅保留在本页，禁止离线重发。用户明确加入停点的文字沿用学习同步与备份。 */
import { useEffect, useRef, useState, type RefObject } from 'react'
import { FocusInput, SpeakReply } from './FocusTools'
import { modes } from './Advice'
import { QuoteLine, type Quote } from './TutorBudget'
import { api, Notice } from './runtime'
import { errText } from './shared'
import type { Session, StudyData } from './study'
import type { FocusLibrary } from './FocusReading'
import type { NoteAccess } from './FocusNote'

const path = '/api/practice/tutor'
type Mode = keyof typeof modes
type Passage = { material: string; heads: string[]; text: string }
/** 副本时间只用于检查本机是否重新下载，禁止把时间、路径、整本标题或未选正文附加到模型请求。 */
export type ReadingChoice = { at: number; passage: Passage }
type Input = {
  purpose: 'coach'; goal?: string; version?: string; mode: Mode; text: string; previous?: string; quote?: string
  focus: { session: string; title?: string; note?: string; reading?: Passage }
}
type Preview = { id: string; expires: number; quote?: Quote; route: { model: string; provider: string; site: string; proxy: boolean }
  prompt: { user: string; system: string; limit: number } }
type Reply = { answer: string; basis: string; inference: string; next: string }
type Props = {
  goal?: StudyData['goals'][number]; session: Session; offset: number; editor: RefObject<HTMLTextAreaElement | null>; note: string; access: NoteAccess
  reading?: FocusLibrary; offline: boolean; disabled: boolean; waiting: number
  persist: () => Promise<boolean>; append: (text: string) => boolean
}

/** release 接收本机许可 id，异步请求撤销，返回完成信号。已离线时不排队，服务器到期后自动清理。 */
async function release(id: string) {
  if (id && navigator.onLine) await api(path, { method: 'POST', body: JSON.stringify({ action:'stop', id }), timeoutMs:8000 })
}

/** useFocusTutor 接收可选目标、当前任务、服务端校时差 offset（毫秒）、工作区权限、停点编辑器、联网状态和读写回调，返回内嵌面板及阅读选段入口。
 * 只有用户主动预览才访问导师接口。折叠不丢输入，关闭会清除内容，任务切换由父级按会话重新挂载。
 */
export function useFocusTutor({ goal, session, offset, editor, note, access, reading, offline, disabled, waiting, persist, append }: Props) {
  const [open, show] = useState(false)
  const [mode, teach] = useState<Mode>('socratic')
  const [question, ask] = useState('')
  const [summary, selectSummary] = useState<string>()
  const [title, include] = useState(false)
  const [selection, choose] = useState<{ original: string; text: string }>()
  const [book, attach] = useState<ReadingChoice>()
  const [quote, cite] = useState('')
  const [preview, display] = useState<{ input: Input; data: Preview }>()
  const [answer, respond] = useState<Reply>()
  const [consent, allow] = useState(false)
  const [busy, wait] = useState<'preview' | 'run'>()
  const [notice, report] = useState('')
  const previous = useRef('')
  const ticket = useRef('')
  const request = useRef<AbortController | undefined>(undefined)
  const container = useRef<HTMLElement>(null)
  const questionBox = useRef<HTMLTextAreaElement>(null)
  const scope = access.scope
  const owner = useRef(scope)
  const unavailable = offline || !scope
  const changedNote = !!selection && selection.original !== note
  const changedBook = !!book && (!reading?.library.files.some(f => f.book.material === book.passage.material &&
    f.book.range?.at === book.at && !f.book.suspended) || !reading.items?.some(item => item.status === 'active' &&
    item.material === book.passage.material && item.heads.join() === book.passage.heads.join()))
  // 勾选时锁定实际看到的目标版本。同步刷新不可把原选择静默转移到新验收条件上。
  const changedGoal = !!summary && summary !== goal?.version
  const stale = changedBook || changedNote || changedGoal
  const locked = !!busy || !!preview

  /** forget 接收需要释放的服务端票据 id，无返回值。取消失败只提示费用核对，不重复发出原问题。 */
  function forget(id: string) {
    void release(id).catch(() => report('未确认停止，请在私人导师页核对本机记录与服务商用量。'))
  }

  /** detach 无参数，撤销上轮引用并移除本次草稿中的引文。教学方式或材料变动后不能沿用上轮授权。 */
  function detach() {
    forget(previous.current)
    previous.current = ''
    cite('')
  }

  /** reset 接收可选说明 message，撤回当前许可、结束等待并清除回应，无返回值。用户手写的问题保留至主动结束。 */
  function reset(message = '') {
    request.current?.abort()
    request.current = undefined
    forget(ticket.current)
    ticket.current = ''
    wait(undefined); display(undefined); respond(undefined); allow(false); report(message)
  }

  /** close 无参数，结束整次辅导，清除草稿和所有授权。原停点、书目和计时均保持不变。 */
  function close() {
    reset(); detach(); show(false); ask(''); include(false); selectSummary(undefined); choose(undefined); attach(undefined); teach('socratic')
  }

  // 窄屏资料区可能很长。打开时定位导师面板，折叠和每秒计时刷新均不抢焦点或改变滚动位置。
  useEffect(() => {
    if (open) container.current?.scrollIntoView({ block: 'nearest' })
  }, [open])
  useEffect(() => () => {
    // 即便宿主直接跳转也要取消在途操作。无法撤回已经交给服务商的内容，丢弃迟到回执即可。
    request.current?.abort()
    void release(ticket.current).catch(() => undefined)
    void release(previous.current).catch(() => undefined)
  }, [])
  useEffect(() => {
    if (!scope || scope !== owner.current) {
      owner.current = scope
      close()
    } else if (offline || stale) {
      const sent = request.current || preview || previous.current
      if (sent) {
        reset(offline ? '已断网，授权已清除。重连后请重新预览，不会自动发送。' : '引用已变化，请重新选择并核对。')
        detach()
      }
      if (changedGoal) selectSummary(undefined)
      if (changedNote) choose(undefined)
      if (changedBook) attach(undefined)
    }
  }, [scope, offline, stale, changedNote, changedBook, changedGoal])
  useEffect(() => {
    if (!preview || answer || busy) return
    // 到期由服务端最终裁决。前端计时只负责撤下已经过时的确认按钮，不在后台更新许可。
    const timer = window.setTimeout(() => reset('预览已过期，请重新核对。'), Math.max(0, preview.data.expires * 1000 - Date.now() - offset))
    return () => window.clearTimeout(timer)
  }, [preview, answer, busy, offset])

  /** selectNote 无参数，仅引用停点框中真实选中的文字，未选择时提示，不默认附加整份笔记。 */
  function selectNote() {
    const field = editor.current
    const text = field && note.slice(field.selectionStart, field.selectionEnd)
    if (!text?.trim()) { report('请先在停点笔记里选中要讨论的文字。'); return }
    detach(); choose({ original:note, text }); report('')
  }

  /** selectReading 接收本机选段 value，返回是否已带入草稿。核对中的材料不可替换，禁止由阅读按钮直接发起网络请求。 */
  function selectReading(value: ReadingChoice) {
    if (locked || book) return false
    detach(); attach(value); show(true); report('')
    requestAnimationFrame(() => questionBox.current?.focus())
    return true
  }

  /** follow 接收本轮回复 reply，只将本人的问题和回答放入可编辑引文。下一轮需要复核同一范围并单独同意。 */
  function follow(reply: Reply) {
    detach()
    previous.current = ticket.current
    ticket.current = ''
    cite('我：' + question + '\n导师：' + reply.answer)
    ask('')
    reset('请删去不希望继续发送的文字。换教学方式或变更引用会清除上轮引文。')
  }

  /** send 接收本地预览或单次发送动作 action，异步更新预览或结果，无返回值。
   * 先确认所引停点再核对材料。停止与撤权通过请求对象隔离旧响应，网络失败绝不转入计时器的自动补交队列。
   */
  async function send(action: 'preview' | 'run') {
    if (request.current || !scope || offline || !navigator.onLine || stale || disabled ||
      (action === 'run' ? !preview || !consent || !!answer : !!preview || !question.trim())) return
    const controller = new AbortController()
    request.current = controller
    wait(action); report('')
    try {
      if (action === 'preview' && selection && (waiting || !await persist())) {
        report('请等待所选停点保存后再预览。')
        return
      }
      if (controller.signal.aborted || !navigator.onLine) return
      const input: Input = preview?.input ?? { purpose:'coach', mode, text:question,
        goal:summary ? goal?.id : undefined, version:summary,
        focus:{ session:session.id, title:title ? session.task.title : undefined, note:selection?.text, reading:book?.passage },
        previous:previous.current || undefined, quote:quote || undefined }
      const options = { method:'POST', headers:{ 'X-Practice-Scope':scope }, signal:controller.signal, timeoutMs:action === 'preview' ? 12000 : 100000,
        body:JSON.stringify(action === 'preview' ? { action, input } : { action, input, id:preview!.data.id, confirm:true }) }
      if (action === 'preview') {
        const data = await api<Preview>(path, options)
        if (controller.signal.aborted) { forget(data.id); return }
        ticket.current = data.id
        display({ input, data })
      } else {
        const result = await api<{ reply:Reply }>(path, options)
        if (controller.signal.aborted) return
        if (!result.reply?.answer) throw new Error('没有可用回复，请检查本机调用记录。')
        detach(); respond(result.reply)
      }
    } catch (e) {
      if (controller.signal.aborted) return
      const status = (e as { status?: number }).status
      if (status === 401 || status === 403) { access.revoke(); return }
      reset(errText(e,'导师暂不可用。') + (action === 'run' ? ' 请先核对私人导师调用记录与费用，不会自动重发。' : ' 可以继续手动学习。'))
    } finally {
      if (request.current === controller) { request.current = undefined; wait(undefined) }
    }
  }

  const data = preview?.data
  const canPreview = !disabled && !unavailable && !locked && !stale && question.trim() &&
    !(selection && waiting) && (!previous.current || quote.trim() && Array.from(quote).length <= 4000)
  const panel = open && <section ref={container} aria-label="专注导师" className="min-w-0 space-y-3 break-words rounded-lg border border-hairline p-3 text-sm">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>专注导师</strong>
      <button className="ui-btn ui-btn-sm" onClick={close}>{busy ? '停止并清除辅导' : '结束并清除辅导'}</button>
    </div>
    {unavailable && <p className="text-muted">联网核对原工作区后才能发送。问题仅保留在本页。</p>}
    {notice && <Notice>{notice}</Notice>}
    {!data ? <>
      <fieldset disabled={!!busy} className="min-w-0 space-y-2">
        <label className="block">教学方式
          <select aria-label="专注教学方式" className="ui-select ml-2" value={mode} onChange={e => { detach(); teach(e.target.value as Mode) }}>
            {Object.entries(modes).map(([id,label]) => <option key={id} value={id}>{label}</option>)}
          </select>
        </label>
        <textarea className="ui-textarea w-full" aria-label="专注提问" ref={questionBox} rows={4} maxLength={4000}
          placeholder="写下卡住的地方，或试着用自己的话解释一遍。" value={question} onChange={e => ask(e.target.value)} />
        <FocusInput disabled={!!busy || disabled || !open} append={text => {
          const next = [question, text].filter(Boolean).join('\n')
          if (next.length > 4000) return false
          ask(next)
          return true
        }} />
        <p className="text-xs text-muted">默认只用手写问题。预览会把所选文字交给当前工作台，确认后才发给模型。请移除隐私信息，确保有权提供。退出或切换任务将清除辅导。</p>
        <label className="flex items-start gap-2"><input type="checkbox" checked={title} onChange={e => { detach(); include(e.target.checked) }} />
          附上任务名「{session.task.title}」</label>
        {goal?.version && <label className="flex items-start gap-2"><input type="checkbox" aria-label="附上当前目标摘要" checked={!!summary}
          onChange={e => { detach(); selectSummary(e.target.checked ? goal.version : undefined) }} />附上目标「{goal.title}」的标题、学科和验收条件</label>}
        {selection ? <div>
          <p className="max-h-32 overflow-auto whitespace-pre-wrap">停点选段 · {selection.text}</p>
          <button className="underline" onClick={() => { detach(); choose(undefined) }}>移除停点选段</button>
        </div> : <button className="ui-btn ui-btn-sm" disabled={!note.trim()} onClick={selectNote}>引用停点选中文字</button>}
        {book && <div>
          <p className="max-h-32 overflow-auto whitespace-pre-wrap">本机资料 · {book.passage.text}</p>
          <button className="underline" onClick={() => { detach(); attach(undefined) }}>移除资料选段</button>
        </div>}
        {previous.current && <div>
          <label>上轮摘录 · 最多 4000 字<textarea className="ui-textarea w-full" rows={4} aria-label="专注上轮摘录" value={quote} onChange={e => cite(e.target.value)} /></label>
          {Array.from(quote).length > 4000 && <p role="alert">请缩短引用内容。</p>}
          <button className="underline" onClick={detach}>移除上轮摘录</button>
        </div>}
      </fieldset>
      <button className="ui-btn ui-btn-primary" disabled={!canPreview} onClick={() => void send('preview')}>{busy ? '正在核对…' : '预览提问内容'}</button>
    </> : !answer ? <>
      <p>{modes[mode]} · {data.route.provider} / {data.route.model} · {data.route.site}{data.route.proxy && ' · 经代理'}</p>
      <p className="max-h-56 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-subtle p-2">{data.prompt.user}</p>
      <details><summary className="cursor-pointer">查看完整系统指令</summary><p className="whitespace-pre-wrap">{data.prompt.system}</p></details>
      <div className="text-xs text-muted"><QuoteLine quote={data.quote} limit={data.prompt.limit} /></div>
      <label className="flex items-start gap-2"><input aria-label="同意本次专注提问" type="checkbox" checked={consent} disabled={!!busy || stale}
        onChange={e => allow(e.target.checked)} />仅本次同意发给上述模型，已了解可能产生的费用。</label>
      <button className="ui-btn ui-btn-primary" disabled={disabled || unavailable || stale || !!busy || !consent} onClick={() => void send('run')}>
        {busy ? '等待导师回应…' : '确认发送一次'}</button>
    </> : <div className="space-y-2 whitespace-pre-wrap">
      <p className="text-xs text-muted">{modes[mode]} · 模型建议，不计入成绩和掌握度</p>
      <p>{answer.answer}</p>
      <SpeakReply key={answer.answer} text={answer.answer} />
      <p>原文引用 · {answer.basis || '没有直接引用'}</p>
      {answer.inference && <p>推断 · {answer.inference}</p>}
      {answer.next && <p>下一步 · {answer.next}</p>}
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" onClick={() => follow(answer)}>追问或更正</button>
        <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => {
          if (append('【导师回答 · 待核对】\n' + answer.answer)) reset('已加入停点，原问题保留。')
          else report('停点空间不足或正在保存，请稍后再试。')
        }}>将回答加入停点</button>
      </div>
      <p className="text-xs text-muted">仅加入上方回答正文，随学习停点保存、同步和备份。不会自动保存问题或记忆。</p>
    </div>}
    {(busy || data) && <button className="ui-btn ui-btn-sm" onClick={() => reset(busy === 'run' ? '已请求停止。已发送内容和费用无法撤回。' : '')}>
      {busy ? '停止请求' : answer ? '丢弃回答并修改' : '返回修改'}</button>}
  </section>
  return { open, show, panel, selectReading: !locked && !book ? selectReading : undefined }
}
