/** 单份作答的按次点评及资料出题。文字、预览和模型结果只在面板内存中，跨端只保存用户通过原编辑入口确认的归因。 */
import { useEffect, useRef, useState } from 'react'
import { QuoteLine, type Quote } from './TutorBudget'
import type { Question, ReadingLines } from './ExerciseFields'
import type { ExercisePassage } from './PassageTutor'
import type { Attribution, CauseRevision } from './api'
import { CauseEditor, type SaveCauses } from './CauseEditor'
import { modes } from './Advice'
import { api, Notice } from './runtime'
import { errText } from './shared'

const path = '/api/practice/tutor'
export const feedbackNames = { hint: '推荐提示', variation: '出变式题', guidance: '训练讲解', cause: '错因建议', critique: '讲解点评', project_review: '项目点评' }
type Source = { goal_node?: string; self_topic?: boolean; weak_point?: number; reading?: ReadingLines; kind: 'goal_step' | 'topic' | 'interview_weak' | 'reading' | 'hint_focus' | 'hint_check' | 'variation' | 'revealed' | 'algorithm' | 'drill' | 'short' | 'teach' | 'project' | 'explain' | 'retell'; id: string; heads: string[] }
export type VariationPlan = { kind: Question['kind']; count: number; step: string; minutes: number; difficulty: string }
/** 推荐结果必须命中服务端提供的当级方法，确认选用后交由训练写入回调登记，模型不能代替用户保存。 */
type HintChoice = { code: string; title: string }
type Props = { passage?: ExercisePassage; workspace?: { scope: string; lock: () => void }; hints?: HintChoice[]; chooseHint?: (code: string) => Promise<void>; variants?: VariationPlan; accept?: (items: Omit<Question, 'version' | 'id' | 'variation'>[]) => void; source: Source; excerpt: string; attribution?: Attribution; history?: CauseRevision[]; confirmCause?: SaveCauses }
type Preview = { quote?: Quote; id: string; route: { model: string; site: string; provider: string; proxy: boolean }; prompt: { system: string; user: string; limit: number } }
type Feedback = { hint?: HintChoice; answer?: string; basis: string; doubt: string; next: string; causes?: string[]
  points?: { dimension: string; verdict: string; strength: string; gap: string; question: string; answer: string; next: string }[] }

/** release 接收本机许可编号，异步释放当前预览或取消在途调用。离页失败时由五分钟有效期兜底，不重试发送。 */
function release(id?: string) {
  if (id) void api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id }) }).catch(() => undefined)
}

/** TutorFeedback 接收原记录版本、可删改的本地节选及可选归因确认函数，返回按需打开的点评入口。版本更新时卸载旧面板，防止误用旧建议。 */
export function TutorFeedback(props: Props) {
  const [open, setOpen] = useState(false)
  const { kind, id, heads } = props.source
  const purpose = kind === 'hint_focus' || kind === 'hint_check' ? 'hint' : ['variation', 'reading', 'topic', 'interview_weak', 'goal_step'].includes(kind) ? 'variation' : kind === 'revealed' ? 'guidance' : kind === 'algorithm' || kind === 'drill' ? 'cause' : kind === 'project' ? 'project_review' : 'critique'
  if (!open) return <button type="button" className="ui-btn ui-btn-sm" onClick={() => setOpen(true)}>导师{feedbackNames[purpose]}</button>
  return <Panel key={[kind, id, ...heads, props.source.goal_node, props.source.weak_point, props.source.self_topic, JSON.stringify(props.variants), JSON.stringify(props.source.reading), props.workspace?.scope].join('/')} {...props} purpose={purpose} close={() => setOpen(false)} />
}

/** Panel 接收单个版本和关闭回调，返回内容选择、授权与参考意见。用户点击预览前不会发起任何请求，失败保留本人输入。 */
function Panel({ passage, workspace, source, hints, chooseHint, variants, accept, excerpt, attribution, history, confirmCause, purpose, close }: Props & { purpose: keyof typeof feedbackNames; close: () => void }) {
  const [text, setText] = useState(() => Array.from(excerpt).slice(0, 4000).join(''))
  const guidance = purpose === 'guidance'
  const hint = purpose === 'hint'
  const [mode, setMode] = useState('principles')
  const [preview, setPreview] = useState<Preview>()
  const [result, setResult] = useState<Feedback>()
  const [consent, setConsent] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | undefined>(undefined)
  const ticket = useRef<string | undefined>(undefined)
  useEffect(() => () => { active.current?.abort(); release(ticket.current) }, [])

  /** change 无参数，取消旧许可并回到本机编辑状态，无返回值。停止外部请求无法撤销已发生费用。 */
  function change() {
    active.current?.abort(); active.current = undefined
    release(ticket.current); ticket.current = undefined
    setConsent(false); setPreview(undefined); setBusy(false); setResult(undefined); setError('')
  }

  // 断网后作废本次许可，重连不会自动发出原文。需要核对工作区的出题入口均使用此策略。
  useEffect(() => {
    if (!workspace?.scope) return
    window.addEventListener('offline', change)
    return () => window.removeEventListener('offline', change)
  }, [workspace?.scope])

  /** submit 接收预览或发送操作，返回异步完成状态。并发重复点击在首个等待前拦截，网络失败或回执不明时不重发。 */
  async function submit(action: 'preview' | 'run') {
    if (active.current || (action === 'run' && (!preview || !consent))) return
    if (['reading', 'interview_weak', 'topic', 'goal_step'].includes(source.kind) && (!workspace?.scope || !navigator.onLine)) {
      change()
      setError('请联网核对出题范围后重新预览，未发送出题请求。')
      return
    }
    const headers = workspace ? { 'X-Practice-Scope': workspace.scope } : undefined
    const controller = new AbortController()
    active.current = controller
    setBusy(true); setError('')
    const input = { text, purpose, source, variants, passage, mode: guidance ? mode : undefined }
    try {
      if (action === 'preview') {
        const v = await api<Preview>(path, { method: 'POST', headers, signal: controller.signal, body: JSON.stringify({ action, input }) })
        if (controller.signal.aborted) { release(v.id); return }
        ticket.current = v.id
        setPreview(v)
      } else {
        const out = await api<{ guide?: string; items?: Parameters<NonNullable<Props['accept']>>[0]; feedback?: Feedback; reply?: { answer: string; inference: string; basis: string; next: string } }>(path, { method: 'POST', headers, timeoutMs: 100000, signal: controller.signal,
          body: JSON.stringify({ action, id: preview?.id, confirm: true, input }) })
        if (!controller.signal.aborted) {
          if (hint) {
            // 展示本机方法名，外部响应中的其他内容一律不渲染。即便服务商返回答案也不能跳过揭晓步骤。
            const method = hints?.find(item => item.code === out.guide)
            if (!method) throw new Error('导师未选出可用方法，请直接选择本地提示。')
            setResult({ hint: method, basis: '', next: '', doubt: '' })
          } else if (out.items && accept && variants) { accept(out.items); close() }
          else if (out.reply && guidance) setResult({ answer: out.reply.answer, basis: out.reply.basis, next: out.reply.next, doubt: out.reply.inference })
          else if (out.feedback && !guidance) setResult(out.feedback)
          else throw new Error('未收到对应的导师回应，请核对调用记录。')
        }
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        const status = (e as { status?: number }).status
        if (workspace && (status === 401 || status === 403)) { workspace.lock(); return }
        change()
        setError(errText(e, '未取得点评，请先核对导师调用记录。'))
      }
    } finally {
      if (active.current === controller) { active.current = undefined; setBusy(false) }
    }
  }

  return <section className="my-2 w-full min-w-0 space-y-2 rounded-xl border border-hairline p-3 text-sm">
    <div className="flex items-center justify-between"><strong>导师{feedbackNames[purpose]}</strong>
      <button type="button" className="ui-btn ui-btn-sm" onClick={close}>{busy ? '停止并关闭' : '关闭'}</button>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {!preview ? <>
      {hint && <p className="text-muted">导师只从当前的方法中推荐一项。选用后才保存提示，仍需独立复测。也可以关闭此处，直接选择本地方法。</p>}
      {guidance && <label className="flex flex-wrap items-center gap-2">讲解方式
        <select className="ui-select" disabled={busy} value={mode} onChange={e => setMode(e.target.value)}>
          {Object.entries(modes).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select>
        <span className="text-xs text-muted">这次作答已记录查看答案，仍需独立复测。</span>
      </label>}
      {source.kind === 'goal_step' && <p className="text-xs text-muted">只发送你核对过的考察点。不会附加目标、验收条件、关联资料或其他步骤。</p>}
      {source.kind === 'interview_weak' && <p className="text-xs text-muted">只发送你为这一项核对的文字。请先移除身份、公司与项目细节。面试题、对话、评分和复盘报告不会自动附加。</p>}
      {source.kind === 'reading' && <p className="text-xs text-muted">请确认有权提供下方选段。预览时将文字交给工作台，单独确认后才发给模型。资料名称和行号不会自动外发。</p>}
      <p>请删去私密内容，{variants ? '写明要考察的知识和约束。更改出题设置将清空编辑并重新预览。' : '按需补充解题过程。'}{passage ? '将同时发送上方选段和下方考察要求，不附加出处标识或其他资料。' : '只发送下方文字，不附加其他作答、记忆或代码。'}最多 4000 字。</p>
      <textarea className="ui-textarea w-full" aria-label={hint ? '本次提示材料' : variants ? '本次出题材料' : '本次点评材料'} rows={5} value={text} disabled={busy} onChange={e => setText(e.target.value)} />
      <button type="button" className="ui-btn" disabled={busy || !text.trim() || Array.from(text).length > 4000} onClick={() => submit('preview')}>{hint ? '预览提示材料' : variants ? '预览出题内容' : guidance ? '预览讲解内容' : '预览点评内容'}</button>
    </> : !result ? <>
      {passage && <p>{preview.route.provider} · {preview.route.model} · {preview.route.site} · {preview.route.proxy ? '经代理' : '直连'}</p>}
      <p className="whitespace-pre-wrap break-words">{preview.prompt.user}</p>
      <details><summary>查看系统指令</summary>{preview.prompt.system}</details>
      <QuoteLine quote={preview.quote} limit={preview.prompt.limit} />
      <label className="flex gap-2"><input type="checkbox" disabled={busy} checked={consent} onChange={e => setConsent(e.target.checked)} />
        同意仅本次发给 {preview.route.model}（{preview.route.site}）并承担可能的费用</label>
      <button type="button" className="ui-btn ui-btn-primary" disabled={!consent || busy} onClick={() => submit('run')}>{hint ? '确认请求推荐' : variants ? '确认发送出题' : guidance ? '确认发送讲解' : '确认发送点评'}</button>
      <button type="button" className="ui-btn ml-2" onClick={change}>{busy ? '停止请求' : '返回修改'}</button>
    </> : <>
      {result.hint && chooseHint ? <>
        <p>导师建议先试「{result.hint.title}」。选用会同时保存当前回答和引导方法。</p>
        <button type="button" className="ui-btn ui-btn-primary" disabled={busy}
          onClick={() => void chooseHint(result.hint!.code)}>选用并查看提示</button>
      </> : <p className="text-xs text-muted">仅供参考，不计入成绩或掌握度。主观评价仍需人工复核。</p>}
      {result.answer && <p className="whitespace-pre-wrap">{result.answer}</p>}
      {result.basis && <p>本次引用　{result.basis}</p>}{result.doubt && <p>推断与局限　{result.doubt}</p>}
      {purpose === 'cause' && <div className="flex flex-wrap items-center gap-2">
        {result.causes?.length && confirmCause && attribution ? <>
          <p className="w-full">候选错因 · {result.causes.join('、')}</p>
          {/* 快捷确认仅在尚未归因时显示，已有分类必须先核对合并结果，防止一次点击丢弃此前选择。 */}
          {!attribution.kinds.length && attribution.heads.length <= 1 && result.causes.map(kind =>
            <button key={kind} type="button" className="ui-btn ui-btn-sm" disabled={busy}
              onClick={async () => { setBusy(true); try { await confirmCause([kind]) } finally { setBusy(false) } }}>确认错因「{kind}」</button>)}
          <CauseEditor suggestions={result.causes} current={attribution} history={history} disabled={busy} save={confirmCause} />
        </> : '材料不足，暂不归因。'}
      </div>}
      {result.points?.map(p => <details key={p.dimension} className="border-t border-hairline py-2">
        <summary className="cursor-pointer">{p.dimension} · {p.verdict}</summary>
        <p>正确处　{p.strength}</p><p>遗漏或限制　{p.gap}</p><p>追问　{p.question}</p><p>参考回答　{p.answer}</p><p>下一步　{p.next}</p>
      </details>)}
      {result.next && <p>建议验证　{result.next}</p>}
      <button type="button" className="ui-btn" onClick={change}>丢弃建议并修订材料</button>
    </>}
  </section>
}
