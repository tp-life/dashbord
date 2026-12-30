// 讲解、出题和本地自测分别授权，切换用途时重新读取原件。授权、文字与回答仅在对话框内存中保留，离线不排队、不自动重发。
import { useCallback, useEffect, useRef, useState } from 'react'
import { VariationStudio } from './VariationStudio'
import { useVariationPublication, type TopicSource } from './useVariationPublication'
import { modes } from './Advice'
import type { Item } from './materials'
import { QuoteLine, type Quote } from './TutorBudget'
import { api, Card, Dialog, Notice, useLiveEvent } from './runtime'
import { errText } from './shared'

type Reference = { format: 'notes' | 'projects' | 'codelab'; mark: string; line: number; path: string }
type Props = { scope: string; close: () => void } & ({ item: Item; reference?: never } | { reference: Reference; item?: never })
type Selection = { material: string; heads: string[]; source: Pick<Item['value']['source'], 'format' | 'mark' | 'stamp'> | (Reference & { stamp: string }); text: string }
export type ExercisePassage = Selection & { purpose: 'variation' }
type Question = { purpose: 'coach'; text: string; mode: string; passage: Selection }
type Ticket = {
  id: string; expires: number; quote?: Quote
  route: { provider: string; site: string; model: string; proxy: boolean }
  prompt: { user: string; system: string; limit: number }
}
type Reply = { answer: string; basis: string; inference: string; next: string }
const path = '/api/practice/tutor'

/** revoke 接收本次预览编号，异步停止请求并释放服务端凭据。无编号时直接结束，失败不重试，已发送请求可能产生费用。 */
async function revoke(id: string) {
  if (id) await api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id }), timeoutMs: 8000 })
}

/** PassageExercises 接收原工作区、已选连续文字与关闭回调，返回临时出题及试答面板。来源失效时保留错误提示，不重发。
 * 发布须独立确认。只传定位供服务器复核，不转存摘录、模型请求、参考路径或个人身份。
 */
function PassageExercises({ scope, passage, close }: { scope: string; passage: ExercisePassage; close: () => void }) {
  const workspace = { scope, lock: close }
  const topic: TopicSource = { kind: 'topic', id: '', heads: [] }
  const { save, busy, count, error } = useVariationPublication(workspace, true, topic)
  const { text: _, ...reference } = passage
  return <section className="space-y-2">
    <p>原件仅用于本轮出题。发布前将再核对原件权限与版本，请移除引用原文及敏感信息。正式题目独立保存并随学习同步。</p>
    {error && <Notice tone="warn">{error}</Notice>}
    {!!count && <p role="status">已发布 {count} 道独立练习。</p>}
    <fieldset className="min-w-0" disabled={busy}>
      <VariationStudio source={{ topic, workspace, passage, text: '围绕选段的核心知识，用虚构案例考察理解和应用。' }}
        save={command => save({ ...command, passage: reference })} close={close} />
    </fieldset>
  </section>
}

/** PassageTutor 接收当前资料、工作区与关闭回调，返回只读授权、选段、本次模型核对与回答。版本失效或未配置模型时保留手写问题供复制。 */
export function PassageTutor({ item, reference, scope, close }: Props) {
  const [exercise, setExercise] = useState(false)
  const [version, setVersion] = useState('')
  const source = reference ?? item!.value.source
  const [excerpt, showExcerpt] = useState('')
  const [selected, choose] = useState('')
  const [question, ask] = useState('')
  const [mode, teach] = useState('socratic')
  const [preview, showPreview] = useState<{ ticket: Ticket; input: Question }>()
  const [reply, answer] = useState<Reply>()
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const selection = useRef<HTMLTextAreaElement>(null)
  const active = useRef<AbortController | null>(null)
  const ticketID = useRef('')

  // 同一来源发生变更时清掉临时文字，避免已撤销的原件和推断仍显示在旧页面。不主动读取新版本。
  useLiveEvent(event => {
    const topic = reference ? reference.format + '.changed' : source.format === 'book' ? 'books.changed' : source.format === 'bookmark' ? 'collect.changed' : 'rss.changed'
    if (event.type === 'reset' || event.type === topic) {
      discard()
      showExcerpt(''); choose('')
      report('来源发生变化，请重新核对选段。已发送的内容无法撤回。')
    }
  })

  /** discard 无参数，撤销本次发送许可，清除预览和结果。停止失败时提示核账，迟到响应不会覆盖新操作。 */
  function discard() {
    active.current?.abort()
    active.current = null
    const id = ticketID.current
    ticketID.current = ''
    wait(false); showPreview(undefined); answer(undefined)
    if (id) void revoke(id).catch(() => report('未能确认停止，请在私人导师中核对用量。'))
  }

  useEffect(() => {
    /** hide 无参数，页面隐藏即关闭选段，避免切换工作区后继续展示。无返回值或错误。 */
    function hide() { if (document.hidden) close() }
    // 断网后无法获知来源撤权。立即卸载选段与临时题，重新联网后需主动授权。
    window.addEventListener('offline', close)
    document.addEventListener('visibilitychange', hide)
    // 卸载后清除在途请求和未用授权。原页面已关闭，停止失败由导师调用记录保留待核账状态。
    return () => {
      window.removeEventListener('offline', close)
      document.removeEventListener('visibilitychange', hide)
      active.current?.abort()
      void revoke(ticketID.current).catch(() => {})
    }
  }, [close])
  useEffect(() => {
    if (!preview) return
    // 终端计时只限制页面按钮，授权最终以服务端时钟为准。
    const timer = window.setTimeout(() => {
      discard(); report('预览已过期，请重新核对选文与模型。')
    }, Math.max(0, preview.ticket.expires * 1000 - Date.now()))
    return () => window.clearTimeout(timer)
  }, [preview])

  /** narrow 无参数，读取本人在只读框内的选区，返回前更新待发送文字。空选区不会回退到全文，提示重新选择。 */
  function narrow() {
    const box = selection.current
    const text = box?.value.slice(box.selectionStart, box.selectionEnd)
    if (!text?.trim()) { report('请先在上方原文中选中连续文字。'); return }
    choose(text); report('')
  }

  /** locate 接收目的和当前原件指纹，返回一份最小定位。无额外读取，身份和版本由服务端核对。 */
  function locate(stamp: string): Omit<Selection, 'text'> {
    return reference ? { material: '', heads: [], source: { ...reference, stamp } }
      : { material: item!.material, heads: item!.heads, source: { format: item!.value.source.format, mark: item!.value.source.mark, stamp: item!.value.source.stamp } }
  }

  /** perform 接收读取、预览或发送动作，返回异步任务。逐步授权，确认仅重用冻结输入，超时或失败不重发。 */
  async function perform(action: 'read' | 'preview' | 'run') {
    if (!scope || active.current || (action === 'run' && !preview)) return
    const controller = new AbortController()
    active.current = controller
    wait(true); report('')
    // 仅向工作台提供核对所需的弱引用，不提交整份书目、其他来源、历史版本或个人进度。
    const passage = locate(action === 'read' ? '' : version)
    const options = { method: 'POST', cache: 'no-store', headers: { 'X-Practice-Scope': scope }, signal: controller.signal } as const
    try {
      if (action === 'read') {
        const result = await api<{ text: string; stamp?: string }>('/api/practice/materials/tutor-passage', {
          ...options, body: JSON.stringify({ passage: { ...passage, purpose: exercise ? 'variation' : 'coach' }, allow: true }),
        })
        if (!controller.signal.aborted) { setVersion(result.stamp ?? ""); showExcerpt(result.text); choose(result.text) }
      } else if (action === 'preview') {
        const input: Question = { purpose: 'coach', mode, text: question, passage: { ...passage, text: selected } }
        const ticket = await api<Ticket>(path, { ...options, body: JSON.stringify({ action, input }) })
        if (controller.signal.aborted) { void revoke(ticket.id).catch(() => {}); return }
        ticketID.current = ticket.id
        showPreview({ ticket, input })
      } else if (preview) {
        const result = await api<{ reply: Reply }>(path, { ...options, timeoutMs: 105000,
          body: JSON.stringify({ action, id: preview.ticket.id, input: preview.input, confirm: true }) })
        if (controller.signal.aborted) return
        ticketID.current = ''
        showPreview(undefined); answer(result.reply)
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        discard()
        report(errText(e, '请求未完成，请核对原件与导师设置。也可以继续本地自测。'))
      }
    } finally {
      if (active.current === controller) { active.current = null; wait(false) }
    }
  }

  return <Dialog open title={exercise ? '从已授权选段出题' : '请导师讲解选段'} onClose={close}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="warn">{error}</Notice>}
      {!excerpt ? <>
        <label>本次用途
          <select className="ui-select ml-2" disabled={busy} value={exercise ? 'variation' : 'coach'} onChange={e => setExercise(e.target.value === 'variation')}>
            <option value="coach">讲解选段</option><option value="variation">按选段出题</option>
          </select>
        </label>
        <p>{reference ? '从第 ' + reference.line + ' 行读取最多 500 字，自动隐藏疑似凭据，发送前请再次检查。' : '只读取当前划线的前 500 字。书签和整页快照没有划线文字。'} 可缩小选段，核对问题、模型与费用后再决定是否发送。</p>
        <button type="button" className="ui-btn" disabled={busy} onClick={() => void perform('read')}>允许本次读取选段</button>
      </> : reply ? <>
        <p className="whitespace-pre-wrap">{reply.answer}</p>
        {reply.basis && <p>引用依据 · {reply.basis}</p>}
        {reply.inference && <p>待核对推断 · {reply.inference}</p>}
        {reply.next && <p>练习建议 · {reply.next}</p>}
        <p className="text-muted">关闭后清除本轮内容，不进入长期记忆。</p>
      </> : preview ? <>
        <p>{preview.ticket.route.provider} · {preview.ticket.route.model} · {preview.ticket.route.site}{preview.ticket.route.proxy ? ' · 经代理' : ' · 直连'}</p>
        <p className="max-h-56 overflow-auto whitespace-pre-wrap break-words">{preview.ticket.prompt.user}</p>
        <details><summary>查看完整系统指令</summary>{preview.ticket.prompt.system}</details>
        <QuoteLine quote={preview.ticket.quote} limit={preview.ticket.prompt.limit} />
        <p>请确认有权将所选内容发给上述模型。已经发送的文字和费用无法撤回。</p>
        <button className="ui-btn ui-btn-primary" type="button" disabled={busy} onClick={() => void perform('run')}>仅授权本次发送</button>
        {!busy && <button className="ui-btn ml-2" type="button" onClick={discard}>返回修改</button>}
      </> : <fieldset className="min-w-0 space-y-2" disabled={busy}>
        <textarea className="ui-textarea w-full" aria-label="原文" readOnly rows={4} ref={selection} value={excerpt} />
        <div className="flex flex-wrap gap-2">
          <button type="button" className="ui-btn" onClick={narrow}>仅使用选中文字</button>
          <button type="button" className="ui-btn" onClick={() => choose(excerpt)}>使用整段</button>
        </div>
        <p className="whitespace-pre-wrap break-words text-muted">待发送选段 · {selected}</p>
        {exercise ? <PassageExercises key={JSON.stringify([version, selected])} scope={scope} close={close}
          passage={{ ...locate(version), text: selected, purpose: 'variation' }} /> : <>
        <select className="ui-select" aria-label="教学方式" value={mode} onChange={e => teach(e.target.value)}>
          {Object.entries(modes).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
        <textarea className="ui-textarea w-full" aria-label="本次问题" rows={3} value={question} maxLength={4000}
          placeholder="这段话中，哪个前提最容易被忽略？" onChange={e => ask(e.target.value)} />
        <button className="ui-btn" type="button" disabled={!question.trim() || !selected.trim()} onClick={() => void perform('preview')}>核对本次发送范围</button>
        </>
        }
      </fieldset>}
      {busy && <button type="button" className="ui-btn" onClick={discard}>停止本次请求</button>}
      <button type="button" className="ui-btn" onClick={close}>关闭并清除</button>
    </div>
  </Dialog>
}

/** WorkspaceTutor 接收当前工作区 scope（string），返回单条原件定位表单。未授权不枚举来源，关闭后释放临时引用，不持久化路径。 */
export function WorkspaceTutor({ scope }: { scope: string }) {
  const [format, setFormat] = useState<Reference['format']>('notes')
  const [mark, setMark] = useState('')
  const [file, setFile] = useState('')
  const [line, setLine] = useState(1)
  const [reference, open] = useState<Reference>()
  const close = useCallback(() => { open(undefined); setMark(''); setFile(''); setLine(1) }, [])
  return <Card title="工作台选段讲解与出题" description="只读指定记录，不搜索其他内容。来源停用、权限不足或原件更新后，请重新选择。">
    <fieldset className="flex flex-wrap gap-2" disabled={!!reference}>
      <select className="ui-select" aria-label="来源" value={format} onChange={e => { close(); setFormat(e.target.value as Reference['format']) }}>
        <option value="notes">笔记正文</option><option value="projects">项目名称与说明</option><option value="codelab">本人克隆的源码</option>
      </select>
      <input className="ui-input grow" placeholder="来源记录 ID" aria-label="来源记录 ID" value={mark} onChange={e => setMark(e.target.value)} />
      {format === 'codelab' && <input className="ui-input grow" aria-label="仓库内相对路径" placeholder="仓库内相对路径，例如 src/main.go" value={file} onChange={e => setFile(e.target.value)} />}
      <label>起始行 <input className="ui-input w-24" type="number" min={1} max={1000000} value={line} onChange={e => setLine(Number(e.target.value))} /></label>
      <button type="button" className="ui-btn" disabled={mark.trim().length !== 36 || (format === 'codelab' && !file.trim()) || !Number.isInteger(line) || line < 1 || line > 1000000}
        onClick={() => open({ format, mark: mark.trim(), path: file.trim(), line })}>核对读取范围</button>
    </fieldset>
    {reference && <PassageTutor scope={scope} reference={reference} close={close} />}
  </Card>
}
