/** 专项训练使用服务端固定的题目版本。页面仅维护未确认输入和当前导航，不自行计算通过资格。 */
import { Extension } from './StudyExtensions'
import { ObjectiveFeedback, trainingGrades as grades, type ObjectiveCheck } from './ObjectiveFeedback'
import { intervalText } from './mediaTimeline'
import { ContinuePaper, DrillDownload, OfflineDrill } from './OfflineDrill'
import { useDrillOutbox, type DrillTicket } from './drillOutbox'
import type { Attribution, CauseRevision, ReviewAccess, RetrySelection } from './api'
import { CauseEditor, causes } from './CauseEditor'
import { AlgorithmLab, type AlgorithmPool, type AlgorithmPaper } from './AlgorithmLab'
import type { Pattern } from './algorithmTrace'
import { SpotCheck, type SpotPool } from './SpotCheck'
import { TopicPractice } from './TopicPractice'
import { VariationStudio } from './VariationStudio'
import { allQuestions, paperSelection, QuestionFilters, SelectedPaper, subjectLabel } from './PaperSelection'
import { ExercisePack, PackRecords, type PackHistory } from './ExercisePack'
import { ExerciseEditor, ResponseInput, kinds, useSubmitKey, type Question, type Save } from './ExerciseFields'
import { TutorFeedback } from './TutorFeedback'
import { FinishAdvice } from './Advice'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Field, Notice, Page, PageHeader } from './runtime'
import { errText, newID } from './shared'

const path = '/api/practice/training'
const modes = { exam: '限时考试', strict: '严格训练', read: '轻松学习', diagnose: '起点诊断', retest: '独立复测' }
const outcomes: Record<string, string> = { passed: '独立通过', failed: '未通过', pending: '待复核', assisted: '需独立复测', conflict: '意见冲突', appeal: '申诉中', future: '时间异常', incomplete: '待同步' }
type Paper = { rubric?: string[]; requirement?: string; spot?: boolean; minutes?: number; title: string; mode: keyof typeof modes; scene: string; concept?: string; items: string[]; retry?: string[] }
/** 引导选项只含方法编号和名称，确认后的步骤才带有按题型生成的正文。 */
type Guide = { code: string; title: string; text: string }
type Session = { guides?: Guide[]; guide_choices?: Omit<Guide, 'text'>[]; deadline?: number; raw?: string; unsure?: boolean; session: string; head: string; set: Paper; results: string[]; current?: Question; at: number; answer: string; paused: boolean; help: number }
type Attempt = { check?: ObjectiveCheck; rubric?: string[]; marks?: number[]; guides?: Guide[]; attribution: Attribution; cause_history?: CauseRevision[]; previewed?: boolean; retry_of?: string; overtime?: boolean; id: string; at: number; question: Question; concept?: string; scene: string; answer: string; raw: string; grade: string; help: number; unsure: boolean; status: string; cause?: string; cause_head: string; resolved: boolean; resolution?: string; resolved_at?: number; diagnostic: boolean }
type Weakness = { cause: string; state: string; sample: string; first: number; last: number; history: string[] }
type VariationGroup = { concept: string; scene: string; cause: string; ready: boolean; retry?: string[]; items: string[]; minutes: number }
/** 建议只携带作答号，实际可选的同类题与未结束分支由当前工作区重算。 */
type WeakFocus = { id: string; active: string[]; choices: { cause: string; ids: string[] }[] }
type ReadingReference = { title?: string; edition?: string; status: 'current' | 'changed' | 'unavailable' }
type Board = { weekly?: AlgorithmPaper; patterns?: AlgorithmPool[]; reading_refs?: Record<string, ReadingReference>; weak?: WeakFocus; packs?: PackHistory[]; spot_pools: SpotPool[]; variations: VariationGroup[]; weaknesses: Weakness[]; catalog: Question[]; starter: string[]; sessions: Session[]; attempts: Record<string, Attempt>; incomplete: boolean; targets: { id: string; name: string; scenes: string[] }[] }
type Props = { interview: (pattern: Pattern) => void; preset?: 'exam' | 'diagnose'; paperID?: string; pattern?: Pattern; weakID?: string; fromMistakes?: boolean; retrySelection?: RetrySelection; feedbackID?: string; initialDraft?: Question; initial?: string; initialScene?: string; rev: number; reload: () => void; mastery: (id: string, scene?: string) => void }

 /** Deadline 接收服务端截止秒数 at，返回当前设备的倒计时提示。页面重新激活后按绝对时间补偿，实际成绩由服务端核对。 */
function Deadline({ at }: { at: number }) {
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    // 定时器只负责刷新显示，卸载或切题时销毁，避免多个会话重复计时。
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  const remaining = Math.ceil(at - now / 1000)
  return <p className="mb-3 text-sm font-medium tabular-nums">{remaining > 0 ? '剩余 ' + Math.floor(remaining / 60) + ' 分 ' + remaining % 60 + ' 秒 · 暂停不延长截止时间' : '已到截止时间，仍可提交自查，超时作答不计独立通过。'}</p>
}

/** TicketPanel 接收当前设备待交状态、可接续的分支和恢复回调，返回冲突对照与重试入口。恢复只填入原题编辑区，需再次确认。 */
function TicketPanel({ queue, sessions, restore }: {
  queue: ReturnType<typeof useDrillOutbox>; sessions: Session[]; restore: (ticket: DrillTicket, target: Session) => void
}) {
  const labels = { submit: '提交回答', draft: '保存进度', pause: '暂停', hint: '请求提示', reveal: '查看答案' }
  return <>
    {queue.message && <Notice>{queue.message}</Notice>}
    {!!queue.broken && <Notice tone="warn">有 {queue.broken} 份本机训练副本无法读取。已保留原件，请勿清理站点数据。</Notice>}
    {!!queue.tickets.length && <Card title={'本机待确认 · ' + queue.tickets.length}
      description="回答已加密保存在此浏览器。收到服务端回执前不计成绩，清理站点数据会丢失未提交的回答。"
      actions={<button className="ui-btn ui-btn-sm" disabled={queue.sending} onClick={() => void queue.drain()}>{queue.sending ? '正在补交…' : '重试补交'}</button>}>
      {queue.tickets.map(ticket => {
        const cmd = ticket.command
        // 不按题名或序号猜测分支。原题已有新作答时保留文字供复制，不能借恢复动作改写另一题。
        const targets = sessions.filter(s => s.session === ticket.session && !s.paused && s.current?.id === ticket.question)
        return <div key={cmd.id} className="space-y-2 border-t border-hairline py-2 text-sm">
          <p className="break-words">{ticket.title} · {labels[cmd.action]} · {new Date(ticket.order).toLocaleString()}</p>
          {ticket.rejected ? <>
            <Notice tone="warn">补交未通过 · {ticket.rejected}</Notice>
            <label className="block">本机回答 · {grades[cmd.raw] || '未自评'}{cmd.unsure && ' · 不确定'}
              <textarea className="ui-textarea w-full" rows={3} readOnly value={cmd.answer} /></label>
            {targets.map(s => <div className="space-y-2" key={s.head}>
              <p className="whitespace-pre-wrap break-words">分支 {s.head.slice(0, 6)} · 已保存回答 · {s.answer || '空'}</p>
              <button className="ui-btn" onClick={() => restore(ticket, s)}>带回原题编辑</button>
            </div>)}
            {!targets.length && <p className="text-muted">没有同一版本的可编辑题目，请先核对训练进度或复制回答。</p>}
            <button className="ui-btn ui-btn-sm" onClick={() => queue.discard(cmd.id)}>删除本机副本</button>
          </> : <p role="status" className="text-xs text-muted">等待服务器确认 · 联网后自动补交</p>}
        </div>
      })}
    </Card>}
  </>
}

/** Workbench 接收本机保护标记、已确认会话 s、写入函数与打开回调，返回作答卡。版本变化时保留旧输入并禁止跨版本自动提交。 */
function Workbench({ s, save, open, changed, protectedCopy, pendingDraft }: { protectedCopy: boolean; pendingDraft: boolean; s: Session; save: Save; open: (id: string) => void; changed: boolean }) {
  const [answer, setAnswer] = useState(s.answer)
  const [raw, setRaw] = useState(s.raw || '')
  const [unsure, setUnsure] = useState(!!s.unsure)
  // 分项自评属于本次提交。部分填写时请先补齐或清空，不能把空白偷偷当成最低分。
  const [marks, rate] = useState<number[]>(() => (s.set.rubric || []).map(() => 0))
  const partial = marks.some(Boolean) && marks.includes(0)
  const q = s.current!
  const read = s.set.mode === 'read'
  const attempted = !!answer.trim()
  const { submit, submitKey } = useSubmitKey()
  /** act 接收事件类型 action 和可选方法编号 guide，返回确认进度的异步任务。回答和辅助同次保存，失败保留输入，暂停成功后回列表。 */
  async function act(action: string, guide?: string) {
    if (action === 'submit' && partial) return
    const id = await save({ action, guide, marks: action === 'submit' && marks.some(Boolean) ? marks : undefined, base: s.head, answer: action === 'resume' ? undefined : answer, ...(action === 'resume' ? {} : { raw, unsure }) })
    if (id) open(action === 'pause' ? '' : id)
  }
  return <Card title={s.set.title + ' · ' + (s.results.length + 1) + ' / ' + s.set.items.length} description={modes[s.set.mode] + ' · ' + (q.subject ? q.subject + ' · ' : '') + kinds[q.kind] + ' · 第 ' + q.version + ' 版'}>
    {s.deadline && <Deadline at={s.deadline} />}
    {protectedCopy && <p className="mb-3 text-xs text-muted">离线可保存、暂停和提交当前题。确认后才能查看反馈或进入下一题。{s.deadline && '考试以服务器收到作答的时间为准，离线不会延长时限。'}</p>}
    {s.paused ? <button className="ui-btn ui-btn-primary" onClick={() => act('resume')}>恢复训练</button> :
      <div className="space-y-4 break-words text-sm">
        <p className="whitespace-pre-wrap text-base font-medium">{q.prompt}</p>
        {s.set.requirement && <p>证据要求 · {s.set.requirement}</p>}
        <div onKeyDown={submitKey}><ResponseInput q={q} value={answer} change={setAnswer} /></div>
        {changed && <Notice>另一端已更新这次训练。请复制保留当前回答，再返回列表核对最新分支。</Notice>}
        <fieldset disabled={changed} className="min-w-0 space-y-3">
          {!s.deadline && s.set.mode !== 'diagnose' && <div className="flex flex-wrap items-center gap-2">
            {!q.hint && <button className="ui-btn ui-btn-sm" disabled={pendingDraft || (!read && !attempted)} onClick={() => act('hint')}>看提示</button>}
            {!q.key && <button className="ui-btn ui-btn-sm" disabled={pendingDraft || (!read && (!attempted || !s.help))} onClick={() => act('reveal')}>看答案</button>}
            <span className="text-xs text-muted">{!read && '先尝试，再看提示和答案。'}提示最高评为困难，看答案计为没想起来。</span>
          </div>}
          {q.hint && <Notice>提示 · {q.hint}</Notice>}
          {s.guides?.map((guide, i) => <div key={guide.code} className="border-l-2 border-primary/40 pl-3">
            <strong>{i === 0 ? '找思路' : '验证推理'} · {guide.title}</strong>
            <p className="mt-1 leading-relaxed">{guide.text}</p>
          </div>)}
          {!!s.guide_choices?.length && !changed && !pendingDraft && <section className="space-y-2 rounded-xl border border-hairline p-3">
            <strong>{s.guides?.length ? '验证推理' : '找思路'}</strong>
            <p className="text-xs text-muted">{attempted ? '选择一种方法，保存当前回答并查看下一步引导。手动选择不会调用模型。' : '先填写自己的尝试，再选一种方法。'}</p>
            <div className="flex flex-wrap gap-2">
              {s.guide_choices.map(method => <button type="button" key={method.code} className="ui-btn ui-btn-sm"
                disabled={!attempted} onClick={() => act('hint', method.code)}>{method.title}</button>)}
            </div>
            {attempted && !s.answer.trim() && <p className="text-xs text-muted">保存进度后，也可请导师推荐方法。</p>}
            {attempted && !!s.answer.trim() && <TutorFeedback key={s.head}
              source={{ kind: s.guides?.length ? 'hint_check' : 'hint_focus', id: s.session, heads: [s.head] }}
              hints={s.guide_choices} chooseHint={code => act('hint', code)}
              excerpt={['题目 · ' + q.prompt, q.options?.map((option, i) => String.fromCharCode(65 + i) + '. ' + option).join(' / '),
                '我的尝试 · ' + answer, '已看提示 · ' + q.hint, ...(s.guides?.map(g => g.title) || [])].filter(Boolean).join('\n')} />}
          </section>}
          {q.key && <p className="whitespace-pre-wrap">参考 · {q.key}{'\n'}依据 · {q.reason}</p>}
          {q.key && s.help === 2 && !s.deadline && s.set.mode !== 'diagnose' && <TutorFeedback
            source={{ kind: 'revealed', id: s.session, heads: [s.head] }}
            excerpt={'题目 · ' + q.prompt + '\n' + (q.options?.join(' / ') || '') + '\n我的回答 · ' + answer + '\n参考答案 · ' + q.key + '\n依据 · ' + q.reason} />}
          {!!s.set.rubric?.length && <div className="space-y-2">
            <p>分项自评 · 可选，随提交保存，不改变客观判分</p>
            {s.set.rubric.map((label,i)=><label className="flex flex-wrap items-center gap-2" key={label}>{label}
              <select className="ui-select" aria-label={'自评维度'+(i+1)} value={marks[i] || 0} onChange={e=>rate(marks.map((v,n)=>n===i?Number(e.target.value):v))}>
                {['未评','1 · 需重练','2 · 尚有缺漏','3 · 基本达到','4 · 能独立解释'].map((v,n)=><option value={n} key={v}>{v}</option>)}
              </select>
            </label>)}
            {partial && <Notice>请评完所有维度，或全部改为未评。</Notice>}
          </div>}
          <div onKeyDown={submitKey} className="flex flex-wrap items-center gap-2">自评
            {Object.entries(grades).map(([id, label]) => <button key={id} aria-pressed={raw === id} className={'ui-btn ui-btn-sm ' + (raw === id ? 'ui-btn-primary' : '')} onClick={() => setRaw(id)}>{label}</button>)}
          </div>
          <label className="flex gap-2"><input type="checkbox" checked={unsure} onChange={e => setUnsure(e.target.checked)} />不确定或参考了外部资料，稍后独立复测</label>
          <div className="flex flex-wrap gap-2">
            <button ref={submit} aria-keyshortcuts="Control+Enter Meta+Enter" className="ui-btn ui-btn-primary" disabled={!attempted || !raw || partial} onClick={() => act('submit')}>提交回答</button>
            <button className="ui-btn" onClick={() => act('draft')}>保存进度</button>
            <button className="ui-btn" onClick={() => act('pause')}>保存并暂停</button>
          </div>
        </fieldset>
        <p className="text-xs text-muted">回答和自评后可按 Ctrl / ⌘ + Enter 提交。保存、查看辅助和提交都会同步当前回答。离开前请先保存。</p>
      </div>}
  </Card>
}

/** readingTitle 接收当前书目解析结果与资料号，返回选题标签，无异常。同名资料按号区分，缺失时不尝试按名字重连。 */
function readingTitle(ref: ReadingReference | undefined, id: string) {
  return [ref?.title || '原资料不可用', ref?.edition, id.slice(0, 8)].filter(Boolean).join(' · ')
}

/** ReadingOrigin 接收原题和当前解析结果，返回发布时行号或时间片段与版本提示，无来源时不渲染。原件不随题目传输。 */
function ReadingOrigin({ q, reference }: { q: Question; reference?: ReadingReference }) {
  const v = q.variation
  if (!v?.reading) return null
  return <span className="block text-xs text-muted">{reference?.status === 'changed' && '当前书目 · '}{readingTitle(reference, v.origin)} · 出题时{v.reading.clip ? intervalText(v.reading.clip) : '第 ' + v.reading.from + ' 至 ' + v.reading.to + ' 行'} · 建议 {v.minutes} 分钟
    {reference?.status === 'changed' && ' · 书目已更新，请核对原定位'}</span>
}

/** Feedback 接收可选的专题面试入口 oral（无参回调）、来源定位 reference、原始作答 a、保存与导航函数，返回可核对的评分明细。归因只追加修订，失败保留上次确认值。 */
function Feedback({ oral, a, save, mastery, retry, source, reference, active, submitted = true }: { oral?: () => void; submitted?: boolean; active: boolean; reference?: ReadingReference; source?: Attempt; a: Attempt; save: Save; mastery: Props['mastery']; retry: (rows: Attempt[]) => void }) {
  const q = a.question
  const [studio, setStudio] = useState(false)
  /** classify 接收全部已选分类，返回保存后的修订号。明确携带已见分支，陈旧编辑须刷新后重试。 */
  function classify(kinds: string[]) {
    return save({ action: 'cause', base: a.cause_head, cause: kinds[0] ?? '', more: kinds.slice(1), merge_heads: a.attribution.heads.slice(1) })
  }
  const weak = !a.diagnostic && (a.status === 'failed' || a.status === 'assisted')
  return <article className="space-y-2 break-words py-3 text-sm">
    <div className="flex flex-wrap justify-between gap-2">
      <strong>{q.subject && q.subject + ' · '}{kinds[q.kind]} · {a.diagnostic && a.status === 'pending' ? '对照参考自查' : outcomes[a.status]}{a.resolved && ' · 已解决'}</strong>
      <span className="text-xs text-muted">第 {q.version} 版 · {a.scene} · {new Date(a.at * 1000).toLocaleString()}</span>
    </div>
    <p className="whitespace-pre-wrap">{q.prompt}</p>
    {q.options && <p>{q.options.map((x, i) => String.fromCharCode(65 + i) + '. ' + x).join('　')}</p>}
    <p className="whitespace-pre-wrap">我的回答 · {a.answer}{'\n'}参考答案 · {q.key}{'\n'}依据 · {q.reason}</p>
    {a.check && <ObjectiveFeedback check={a.check} />}
    {submitted && oral && <Extension name="algorithm"><Extension name="job">
      <div className="flex flex-wrap items-center gap-2">
        <span>陌生变式首练独立通过 · 仅核对数值结果</span>
        <button className="ui-btn ui-btn-sm" onClick={oral}>用本专题练面试</button>
      </div>
    </Extension></Extension>}
    {a.resolved && a.resolution && <p className="text-muted">
      已通过独立复测{a.resolved_at ? ' · ' + new Date(a.resolved_at * 1000).toLocaleString() : ''}
      <a className="ml-2 underline" href={'#practice/feedback:' + a.resolution}>查看复测依据</a>
    </p>}
    {a.retry_of && <a className="underline" href={'#practice/feedback:' + a.retry_of}>核对原作答</a>}
    <ReadingOrigin q={q} reference={reference} />
    {a.marks && a.rubric && <p>分项自评 · {a.rubric.map((label,n) => label+' '+a.marks![n]+'/4').join(' · ')}</p>}
    {!q.variation && a.previewed && <p>模板含参考答案，首次作答按已看答案记录，可再次独立练习。</p>}
    {q.variation && <p>{q.variation.step}变式 · {q.variation.difficulty}{a.previewed && ' · 发布时核对过答案，本版首练按已看答案记录'}</p>}
    <p className="text-muted">自评 {grades[a.raw]} → 有效 {grades[a.grade]} · {['未使用内置辅助', '看过提示', '看过答案'][a.help]}{a.unsure && ' · 自报不确定或外部辅助'}{a.overtime && ' · 超时或时钟异常'}</p>
    {!!a.guides?.length && <details>
      <summary className="cursor-pointer">用过的引导 · {a.guides.map(g => g.title).join('、')}</summary>
      {a.guides.map(g => <p key={g.code} className="mt-1">{g.title} · {g.text}</p>)}
    </details>}
    {submitted && <div className="flex flex-wrap items-center gap-2">
      {weak && <CauseEditor key={a.attribution.heads.join()} current={a.attribution} history={a.cause_history} save={classify} />}
      {weak && !a.diagnostic && <TutorFeedback source={{ kind: 'drill', id: a.id, heads: a.attribution.heads }}
        excerpt={'题目 · ' + q.prompt + '\n' + (q.options?.join(' / ') || '') + '\n我的回答 · ' + a.answer + '\n参考答案 · ' + (q.key ?? '')}
        attribution={a.attribution} history={a.cause_history} confirmCause={classify} />}
      {!a.diagnostic && (q.kind === 'short' || q.kind === 'teach') && <TutorFeedback source={{ kind: q.kind, id: a.id, heads: a.attribution.heads }}
        excerpt={'题目 · ' + q.prompt + '\n我的回答 · ' + a.answer} />}
      {weak && !a.resolved && (active
        ? <a className="ui-btn ui-btn-sm" href={'#practice/weak:' + a.id}>继续已有复测</a>
        : <button className="ui-btn ui-btn-sm" onClick={() => retry([a])}>独立复测</button>)}
      {source && !studio && <button className="ui-btn ui-btn-sm" onClick={() => setStudio(true)}>{source.resolved ? '原题已过，练变式' : '从此题出变式'}</button>}
      {!a.diagnostic && <button className="ui-btn ui-btn-sm" onClick={() => mastery(a.concept || '', a.scene)}>{!a.concept ? '关联知识点' : q.kind === 'teach' || q.kind === 'short' ? '人工复核与申诉' : '查看掌握度'}</button>}
    </div>}
    {source && studio && <VariationStudio key={source.id + source.attribution.heads.join()} source={source} save={save} close={() => setStudio(false)} />}
  </article>
}

/** TrainingView 接收面试导航 interview（专题号回调）、初始模式预设（考试或诊断，只预选规则，绝不自动开考）、可选训练场次、专题、作答编号、知识点与初始场景（字符串）、刷新序号和导航回调，返回组卷、接续与反馈页面。失败保留上次快照和请求号。 */
export function TrainingView({ interview, preset, paperID, pattern, weakID, fromMistakes, retrySelection, feedbackID, initial, initialScene, initialDraft, rev, reload, mastery }: Props) {
  const [board, setBoard] = useState<Board>()
  // 预选来自错题本，关闭、退出或开启训练后不再自动弹出。刷新地址不会重放任何写操作。
  const [selection, preview] = useState(retrySelection)
  // 初次进入同步限定组卷和补弱的场景，随后两者可单独调整，后台刷新不能覆盖手动选择。
  const [issueScene, narrow] = useState(initialScene ?? '')
  const initialized = useRef(false)
  const [concept, setConcept] = useState(initial ?? '')
  const [scene, setScene] = useState(initialScene ?? '')
  const [mode, setMode] = useState<Paper['mode']>(preset ?? 'strict')
  const [minutes, setMinutes] = useState(15)
  const [title, setTitle] = useState('')
  const [material, selectMaterial] = useState('')
  const [paperFilter, filterPaper] = useState(allQuestions)
  const [picked, setPicked] = useState<string[]>([])
  const [byTopic, selectTopic] = useState(false)
  const [importing, setImporting] = useState(false)
  const [editor, setEditor] = useState<Question | 'new' | undefined>(initialDraft)
  const [stage, setStage] = useState('未解决')
  const [filter, setFilter] = useState('')
  const [focus, setFocus] = useState('')
  const [baseline, setBaseline] = useState<Session>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef<{ body: string; id: string } | undefined>(undefined)
  const locked = useRef(false)
  const [refresh, setRefresh] = useState(0)
  const [copy, setCopy] = useState<{ ticket: DrillTicket; head: string }>()
  const [signedOut, setSignedOut] = useState(false)
  // 本人明确进入已下载试卷后，确认回执只更新背后的服务器进度，不能卸载正在输入的下一题。
  const [offlineSession, continuePaper] = useState('')
  const [editingPaper, protectPaper] = useState(false)
  const queue = useDrillOutbox(
    // 回执只能推进仍在查看的原分支。切到另一题或返回列表后，后台补交不能把页面切回原题。
    ({ command }) => {
      setFocus(current => current === command.base ? command.action === 'pause' ? '' : command.id : current)
      setError('')
    },
    // 身份切换后立即销毁已解密内容与上次查询结果。用户回到原工作区后再重新认证。
    () => {
      setImporting(false)
      selectTopic(false)
      selectMaterial('')
      setSignedOut(true)
      preview(undefined)
      initialized.current = false
      narrow('')
      setFilter('')
      continuePaper('')
      setBoard(undefined)
      setCopy(undefined)
      setEditor(undefined)
      setFocus('')
      setBaseline(undefined)
      setPicked([])
      filterPaper(allQuestions)
      setTitle('')
      setScene('')
      setConcept('')
      pending.current = undefined
      setError('当前训练身份已变化，请回到原工作区后重新读取。')
    },
    () => { setRefresh(n => n + 1); reload() },
  )
  const { connect, clear } = queue
  useEffect(() => {
    if (signedOut) return
    let stale = false
    api<Board & { access?: ReviewAccess }>(path + '?protect=1' + (weakID ? '&weak=' + encodeURIComponent(weakID) : '')).then(async ({ access, ...data }) => {
      if (stale || !(await connect(access)) || stale) return
      setBoard(data)
      // 片段入口只按训练场次号恢复唯一分支。已交卷显示结果，有离线竞争时留在列表由本人选择。
      if (paperID && !initialized.current) {
        initialized.current = true
        const branches = data.sessions.filter(s => s.session === paperID)
        if (branches.length === 1) setFocus(branches[0].head)
        else setError(branches.length ? '自测存在多份进度，请从训练列表选择。' : '未找到该场自测，请核对同步进度。')
      }
      // 首次打开只预选原题。后续推送不得扩大题量或丢掉手动选择，过期时由核对区域提示。
      const source = data.weak && data.weak.id === weakID ? data.attempts[data.weak.id] : undefined
      if (source && !initialized.current) {
        initialized.current = true
        const choice = data.weak?.choices[0]
        setConcept(source.concept || '')
        setScene(source.scene)
        narrow(source.scene)
        setFilter(choice?.cause || '')
        if (choice) preview({ concept: source.concept || '', scene: source.scene, cause: choice.cause, ids: [source.id] })
      }
      // 只移除已撤销的导入首版，保留同一批中的后续修订和其他选题。迟到的旧视图不能用于重新开卷。
      const retired = new Set(data.packs?.filter(p => p.hidden).flatMap(p => p.items.filter(q => !q.shared).map(q => q.id)))
      if (retired.size) setPicked(ids => ids.filter(id => !retired.has(id)))
      const found = data.sessions.find(s => s.head === focus)
      if (found) setBaseline(found)
    }).catch(e => {
      if (stale) return
      if (e?.status === 401 || e?.status === 403) clear()
      else setError(errText(e, '训练记录读取失败'))
    })
    return () => { stale = true }
  }, [rev, refresh, focus, signedOut, connect, clear, weakID, paperID])

  /** open 接收会话头标识，切换到该分支或列表，无返回值。等待新版本期间不让用户重复操作旧题。 */
  function open(id: string) {
    continuePaper('')
    setCopy(undefined)
    setBaseline(board?.sessions.find(s => s.head === id))
    if (id) preview(undefined)
    setFocus(id)
    setError('')
  }

  /** save 接收操作内容，返回服务端确认的版本号。同步互斥防双击，超时重试相同内容复用原操作号，错误在页面显示。 */
  const save: Save = async command => {
    if (locked.current) return
    locked.current = true
    setBusy(true)
    setError('')
    try {
      const active = board?.sessions.find(row => row.head === command.base)
      if (['draft', 'submit', 'pause', 'hint', 'reveal'].includes(command.action)) {
        if (!active?.current) throw new Error('当前进度已变化，请核对要继续的分支。')
        if (!navigator.onLine && (command.action === 'hint' || command.action === 'reveal')) {
          throw new Error('离线时无法查看提示或答案，可先保存当前回答。')
        }
        if (await queue.enqueue({ session: active.session, question: active.current.id,
          title: active.set.title + ' · 第 ' + (active.results.length + 1) + ' 题',
          command: { base: active.head, action: command.action as DrillTicket['command']['action'],
            marks: Array.isArray(command.marks) ? command.marks : undefined,
            guide: typeof command.guide === 'string' ? command.guide : undefined,
            answer: String(command.answer ?? ''), raw: String(command.raw ?? ''), unsure: !!command.unsure } })) return
      }
      const body = JSON.stringify(command)
      if (pending.current?.body !== body) pending.current = { body, id: newID() }
      const response = await api<{ id: string }>(path, { method: 'POST', body: JSON.stringify({ ...command, id: pending.current.id }) })
      pending.current = undefined
      reload()
      return response.id
    } catch (e) {
      setError(errText(e, '训练保存失败，可用原内容重试'))
    } finally {
      locked.current = false
      setBusy(false)
    }
  }

  /** changePack 接收所见批次记录，按当前版本切换可见性，返回异步完成信号。仅确认后刷新，失败保留原选择。 */
  async function changePack(record: PackHistory) {
    const saved = await save({ action: record.hidden ? 'pack_restore' : 'pack_hide', base: record.head })
    if (saved) setRefresh(n => n + 1)
  }

  /** start 接收固定题序、模式和场景，返回开启训练的异步任务。操作失败时保留选题和已有会话。 */
  async function start(set: Paper) {
    const id = await save({ action: 'start', set })
    if (id) open(id)
  }

  /** startChallenge 接收本次挑战方式和已核对的试卷，返回开卷任务。失败保留当前预览，同号重试不会延长考试时间。 */
  async function startChallenge(kind: 'weekly' | 'mixed', set: AlgorithmPaper) {
    const id = await save({ action: 'start', set, check_pattern: kind })
    if (id) open(id)
  }

  /** startPattern 接收专题、确认题序、可选知识点和未开卷要求，返回开卷任务。并发冲突由服务端拒绝，不能改为其他题。 */
  async function startPattern(pool: AlgorithmPool, items: string[], concept: string, fresh: boolean) {
    const set: Paper = { title: pool.name + (fresh ? ' · 迁移练习' : ' · 重练'), items, mode: 'strict', scene: pool.name, concept: concept || undefined }
    const id = await save({ action: 'start', set, check_pattern: fresh ? pool.key : undefined })
    if (id) open(id)
  }

  /** retry 接收同场景的错题，引用每条原作答并固定旧题版本。已移除的知识点改为自由练习，不向失效目标追加证据。 */
  function retry(rows: Attempt[], kind?: string) {
    const first = rows[0]
    if (!first) return
    const target = board?.targets.find(t => t.id === first.concept)
    const set: Paper = { title: (kind || first.cause || '错题') + ' · 独立复测', mode: 'retest', scene: first.scene, concept: target?.id,
      items: rows.map(a => a.question.id), retry: rows.map(a => a.id) }
    // 已失效的知识点只能直接自由复测。其他分组带上实际选中的错因（包括未归因），服务端在开卷事务内再次核对。
    if (kind === undefined || first.concept && !target) void start(set)
    else void save({ action: 'start', set, check_cause: kind }).then(id => { if (id) open(id) })
  }

  const s = board?.sessions.find(row => row.head === focus) ?? baseline
  // 两端可能在同一场的同一道题分别产生分支。只追踪所见版本的后继，不能在另一条分支填入待交答案。
  const local: DrillTicket[] = []
  let parent = s?.head
  for (const ticket of queue.tickets) {
    if (ticket.rejected || ticket.session !== s?.session || ticket.question !== s.current?.id || ticket.command.base !== parent) continue
    local.push(ticket)
    parent = ticket.command.id
  }
  const waiting = local.some(t => t.command.action !== 'draft')
  const restored = copy?.head === s?.head ? copy?.ticket : undefined
  const seed = (restored ?? local.at(-1))?.command
  // 待交回答只在同一会话的同一题预填。参考答案、辅助次数、剩余时间与成绩继续使用服务端快照。
  // 草稿回执推进版本时保留正在输入的新内容。切题、辅助揭晓、恢复训练和明确恢复原稿时再初始化编辑器。
  const editorKey = [s?.session, s?.current?.id, s?.help, s?.paused, copy?.ticket.command.id].join(':')
  const working = s && seed ? { ...s, answer: seed.answer, raw: seed.raw, unsure: seed.unsure } : s
  // 普通练习与诊断保留逐题反馈。考试、抽查和独立复测统一在交卷后展示，未交卷前只能继续当前试卷。
  const deferFeedback = s?.current && (s.set.mode === 'exam' || s.set.mode === 'retest' || s.set.spot)
  const results = s?.results.map(id => board!.attempts[id]).filter(Boolean) ?? []
  const objective = results.filter(a => !['short', 'teach'].includes(a.question.kind))
  const passed = objective.filter(a => a.status === 'passed').length
  const left = results.filter(a => !a.resolved && (a.status === 'failed' || a.status === 'assisted')).length
  const target = board?.targets.find(t => t.id === concept)
  const selectedScene = scene.trim() || target?.scenes[0] || '通用'
  const weak = board?.weak
  const source = weak && weak.id === weakID ? board?.attempts[weak.id] : undefined
  const scenes = new Set((board?.weaknesses ?? []).map(w => board!.attempts[w.sample].scene))
  if (issueScene) scenes.add(issueScene)
  const issues = (board?.weaknesses ?? []).filter(w => {
    const a = board!.attempts[w.sample]
    return (!concept || a.concept === concept) && (!issueScene || a.scene === issueScene) && (!filter || w.cause === filter)
      && (stage === '未解决' ? w.state !== '已解决' : stage === w.state)
  })
  // 前几题已答仍需继续原卷。按原作答号识别复测，避免同一题的另一条独立失败被错误地隐藏。
  const active = new Set(board?.sessions.filter(row => row.current && row.set.mode === 'retest').flatMap(row => row.set.retry ?? []))
  const openIssues = issues.filter(w => w.state !== '已解决' && !active.has(w.sample))
  const groupCause = openIssues[0]?.cause
  const mistakes = openIssues.filter(w => w.cause === groupCause).map(w => board!.attempts[w.sample])
  // 只有交卷后才能用该题出变式。复测通过时回到原始错题，复用更正后的归因。
  const finished = new Set(board?.sessions.filter(row => !row.current).flatMap(row => row.results))
  // 仅解析已交卷的非诊断记录，不能借深链提前打开正在训练的题目反馈。
  const linked = feedbackID && finished.has(feedbackID) && !board?.attempts[feedbackID]?.diagnostic ? board?.attempts[feedbackID] : undefined
  // 预览重新取已交卷的原题。如果跳转期间有更正、撤回或复测，禁止静默缩减题量。服务端开卷前再次核对。
  const requested = selection?.ids.map(id => board?.attempts[id]).filter((a): a is Attempt => !!a && finished.has(a.id) && !active.has(a.id)
    && !a.diagnostic && !a.resolved && ['failed', 'assisted'].includes(a.status)
    && (a.concept || '') === selection.concept && a.scene === selection.scene
    && (selection.cause ? a.attribution.kinds.includes(selection.cause) : !a.attribution.kinds.length)) ?? []
  // 另一端可能已开卷或改因。沿用用户看到的顺序，不能用刚到达的候选自动替换旧选择。
  const canConfirm = !board?.incomplete && !!selection && !!requested.length && requested.length === selection.ids.length &&
    (!weakID || weak?.choices.some(choice => choice.cause === selection.cause && selection.ids.every(id => choice.ids.includes(id))))
  const currentTarget = board?.targets.find(t => t.id === selection?.concept)
  /** confirmGroup 无参数，按已核对顺序提交开卷命令，返回异步完成信号。冲突时保留预选与原始报错。 */
  async function confirmGroup() {
    if (!selection || !canConfirm || (selection.concept && !currentTarget)) return
    const set: Paper = { title: (selection.cause || '未归因') + ' · 独立复测', mode: 'retest', scene: selection.scene,
      concept: selection.concept || undefined, items: requested.map(a => a.question.id), retry: selection.ids }
    const id = await save({ action: 'start', set, check_cause: selection.cause })
    if (id) open(id)
  }
  /** oralFor 接收作答号 id（字符串），仅对服务端核定的独立首练返回导航回调，资料不全时没有入口，无写入或异常。 */
  function oralFor(id: string) {
    const pool = board?.patterns?.find(p => p.proofs?.includes(id))
    return pool ? () => interview(pool.key) : undefined
  }
  /** sourceFor 接收一次作答，返回可制作变式的交卷来源。诊断、未交卷和缺失引用在下一次同步前不开放。 */
  function sourceFor(a: Attempt) {
    if (a.diagnostic || !finished.has(a.id) || board?.incomplete) return
    return a.status === 'passed' && a.retry_of ? board?.attempts[a.retry_of] : a
  }
  // 筛选只改变候选列表，保留跨资料的手工选择。只有用户主动点击整组选题才替换试卷。
  const books = new Map<string, string>()
  for (const q of board?.catalog ?? []) {
    if (q.variation?.reading) books.set(q.variation.origin, readingTitle(board?.reading_refs?.[q.id], q.variation.origin))
  }
  // 独立题有意不保留私人出处，跨端只按通用标志集合展示。资料号固定为 UUID，不会与该筛选值重合。
  const hasIndependent = board?.catalog.some(q => q.variation?.detached)
  const selectedBook = books.has(material) || material === 'independent' && hasIndependent ? material : ''
  const paper = paperSelection(board?.catalog ?? [], board?.starter ?? [], picked, paperFilter)
  const candidates = paper.candidates.filter(q => selectedBook === 'independent'
    ? q.variation?.detached : !selectedBook || q.variation?.reading && q.variation.origin === selectedBook)
  const variations = (board?.variations ?? []).filter(g => (!concept || g.concept === concept) && (!issueScene || g.scene === issueScene) && (!filter || g.cause === filter))
  // 不同目标、场景和错因不能混用同一份成绩。按最前一条的场景组卷，同一版本仅取最近的一份，保留其他历史供单独复测。
  const group = mistakes.filter(a => a.scene === mistakes[0].scene && a.concept === mistakes[0].concept)
    .filter((a, i, all) => all.findIndex(b => b.question.id === a.question.id) === i).slice(0, 50)
  return <Page>
    <PageHeader title={preset === 'exam' ? '模拟考试' : preset === 'diagnose' ? '学习诊断' : '专项训练'} description="按题目版本保存进度，复盘回答和辅助记录。无需配置模型。" />
    {error && <Notice tone="error">{error} <button className="underline" onClick={() => { setError(''); setSignedOut(false); setRefresh(x => x + 1) }}>重新读取</button></Notice>}
    {board && <TicketPanel sessions={board.sessions} queue={queue} restore={(ticket, target) => {
      if (!window.confirm('将本机回答带回此分支的编辑区？当前未保存的输入会被替换，已保存的记录保持不变。')) return
      open(target.head)
      setCopy({ ticket, head: target.head })
    }} />}
    {board?.incomplete && <Notice>部分题目或进度尚未同步完整。请同步后核对记录。</Notice>}
    {!board && !error && <div className="ui-skeleton h-40 rounded-xl" />}
    {board && offlineSession && queue.scope ? <>
      <button className="ui-btn ui-btn-sm" onClick={() => {
        if (!editingPaper || window.confirm('当前回答尚未保存，确认放弃并返回训练列表？')) open('')
      }}>返回训练列表</button>
      <OfflineDrill scope={queue.scope} queue={queue} session={offlineSession} rev={refresh} protect={protectPaper} />
    </> : board && <fieldset disabled={busy} className="min-w-0 space-y-4">
      {initialScene && initial && !focus && <button className="ui-btn ui-btn-sm" onClick={() => mastery(initial, initialScene)}>返回掌握度 · {initialScene}</button>}
      {weakID && !focus && <Card title="薄弱点专项" actions={<a className="ui-btn ui-btn-sm" href="#practice/today">返回今日学习</a>}>
        {!source || !weak ? <Notice>这条作答尚未交卷、已失效或尚未同步。请返回今日学习查看最新建议。</Notice>
          : source.resolved ? <Notice>这次困难已解决，无需再次复测。</Notice>
          : weak.active.length ? <div className="space-y-2">
            <p className="text-sm">{source.scene} · 这道题已有复测进度，可继续原来的训练。</p>
            {weak.active.map(head => <button key={head} className="ui-btn ui-btn-primary" onClick={() => open(head)}>
              继续复测{weak.active.length > 1 && ' · ' + head.slice(0, 8)}</button>)}
          </div> : <>
            <p className="mb-2 break-words text-sm">{source.scene} · 默认只复测原题。{weak.choices.some(c => c.ids.length > 1) && '也可按错因加入同一知识点、同一场景的其他题目。'}</p>
            {weak.choices.map(choice => {
              const { concept: linkedConcept, scene: linkedScene } = source
              /** choose 接收要核对的作答号数组，切换候选和下方筛选，无写入。服务端会在确认后再次校验。 */
              function choose(ids: string[]) {
                preview({ concept: linkedConcept || '', scene: linkedScene, cause: choice.cause, ids })
                setConcept(linkedConcept || '')
                narrow(linkedScene)
                setFilter(choice.cause)
              }
              return <div key={choice.cause} className="mt-2 flex flex-wrap items-center gap-2 text-sm">
                <span>{choice.cause || '未归因'}</span>
                <button className="ui-btn ui-btn-sm" aria-pressed={selection?.cause === choice.cause && selection.ids.length === 1}
                  onClick={() => choose([source.id])}>仅原题</button>
                {choice.ids.length > 1 && <button className="ui-btn ui-btn-sm" aria-pressed={selection?.cause === choice.cause && selection.ids.length > 1}
                  onClick={() => choose(choice.ids)}>含同类题 · {choice.ids.length} 题</button>}
              </div>
            })}
          </>}
      </Card>}
      {selection && !focus && (!weakID || !!weak?.choices.length) && <Card title="核对错题复测" description={(currentTarget?.name || (selection.concept ? '知识点不可用' : '自由练习')) + ' · ' + selection.scene + ' · ' + (selection.cause || '未归因')}>
        {!canConfirm || (selection.concept && !currentTarget)
          ? <Notice tone="warn">知识点、作答或归因已变化，请重新选择。</Notice>
          : <ol className="list-inside list-decimal space-y-1 break-words text-sm">{requested.map(a =>
            <li key={a.id}>第 {a.question.version} 版 · {a.question.prompt}</li>)}</ol>}
        <div className="mt-3 flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!canConfirm || (!!selection.concept && !currentTarget)}
            onClick={() => void confirmGroup()}>开始本组复测 · {requested.length} 题</button>
          <button className="ui-btn" onClick={() => preview(undefined)}>取消预选</button>
          {!weakID && <a className="ui-btn" href="#practice/mistakes:groups">返回错题本</a>}
        </div>
      </Card>}
      {feedbackID && !focus && <Card title="关联的专项作答" actions={<a className="ui-btn ui-btn-sm" href={fromMistakes ? '#practice/mistakes:groups' : '#practice/goals'}>{fromMistakes ? '返回错题本' : '返回目标'}</a>}>
        {linked && !linked.diagnostic ? <Feedback oral={oralFor(linked.id)} active={active.has(linked.id)} key={linked.id} reference={board.reading_refs?.[linked.question.id]} source={sourceFor(linked)} a={linked} save={save} mastery={mastery} retry={retry} /> :
          <p className="text-sm text-muted">作答尚未交卷、不可用或尚未同步。</p>}
      </Card>}
      {/* 只向下载面板传递选择范围，题面和首题进度由服务端重新核对。 */}
      <DrillDownload queue={queue} range={s?.current && focus === s.head && !s.deadline && !s.paused &&
        !local.length && !s.set.spot && s.set.mode !== 'exam' && s.set.mode !== 'diagnose' && board.sessions.some(row => row.head === s.head)
        ? { session: s.session, head: s.head, position: s.results.length + 1, total: s.set.items.length, question: s.current.id } : undefined} />
      {focus ? <>
        <button className="ui-btn ui-btn-sm" onClick={() => open('')}>返回训练列表</button>
        {weakID && !s?.current && <a className="ui-btn ui-btn-sm" href="#practice/today">返回今日学习</a>}
        {retrySelection && !s?.current && <a className="ui-btn ui-btn-sm" href="#practice/mistakes:groups">返回错题本</a>}
        {!s ? <Notice>正在核对训练进度。如已从另一台设备继续，请返回列表选择最新分支。</Notice> : <>
          {s.current ? <>
            {waiting && <Notice>本题操作已存本机，等待确认。可返回列表处理其他训练。</Notice>}
            {local.at(-1)?.command.action === 'submit' && queue.scope &&
              <ContinuePaper queue={queue} submitted={local.at(-1)!.command.id} open={() => continuePaper(s.session)} />}
            <fieldset hidden={waiting} disabled={waiting} className="min-w-0">
              <Workbench key={editorKey} s={working!} save={save} open={open} protectedCopy={queue.protected}
                pendingDraft={!!local.length} changed={focus !== s.head || !board.sessions.some(row => row.head === s.head)} />
            </fieldset>
          </> : <Card title={s.set.title + ' · 已完成'} description={'完成 ' + results.length + ' 题 · 客观题独立答对 ' + passed + ' / ' + objective.length + ' · 主观题 ' + (results.length - objective.length) + ' 题 · 待补弱 ' + left + ' 题'}>
              {s.set.mode === 'diagnose' ? <p className="text-sm">仅建议起点，不计入掌握度。{passed < objective.length ? '先复习答错的概念，再独立复测。' : '试着独立讲解原理和边界，再做应用题。'}</p>
                : <FinishAdvice key={s.head} head={s.head} />}
              <a href={'#practice/reports:' + s.head} className="ui-btn ui-btn-sm mt-2">查看会话报告</a>
            </Card>}
          {deferFeedback && s.results.length > 0 && <p className="text-sm text-muted">已保存 {s.results.length} 题，交卷后统一查看判分、参考答案与复测结果。</p>}
          {!deferFeedback && results.length > 0 && <Card title="作答反馈" description="最近提交排在前面。主观题自评不计为独立通过。">
            <div className="divide-y divide-hairline">{[...results].reverse().map(a => <Feedback submitted={!s.current} oral={oralFor(a.id)} active={active.has(a.id)} key={a.id} reference={board.reading_refs?.[a.question.id]} source={sourceFor(a)} a={a} save={save} mastery={mastery} retry={retry} />)}</div>
          </Card>}
        </>}
      </> : byTopic && queue.scope ? <TopicPractice key={queue.scope} workspace={{ scope: queue.scope, lock: clear }}
        close={() => selectTopic(false)} saved={id => {
          // 独立变式不属于任何资料。回到全库以便立即核对新题，已有的五十题不能被新发布挤掉。
          selectMaterial('')
          filterPaper(allQuestions)
          setPicked(ids => ids.length < 50 && !ids.includes(id) ? [...ids, id] : ids)
          setRefresh(n => n + 1)
        }} /> : importing ? <ExercisePack remaining={50 - picked.length} scope={queue.scope} close={ids => {
        if (ids) setPicked(previous => [...new Set([...previous, ...ids])].slice(0, 50))
        setImporting(false)
        setRefresh(n => n + 1)
      }} /> : editor ? <ExerciseEditor q={editor === 'new' ? undefined : editor} save={save} close={id => {
        // 修订只原位替换当前草稿中的对应版本；已满时保留新发布的题目，不能挤掉用户核对过的题序。
        if (id) setPicked(ids => {
          if (editor !== 'new' && ids.includes(editor.id)) return ids.map(old => old === editor.id ? id : old)
          return ids.length < 50 ? [...ids, id] : ids
        })
        setEditor(undefined)
      }} /> : <>
        {pattern && (board.patterns?.length ? <AlgorithmLab weekly={board.weekly} challenge={startChallenge} selected={pattern} pools={board.patterns} targets={board.targets} start={startPattern}
          pending={board.sessions} resume={open} /> : <Notice>考试中或记录不完整，暂不能进入算法专题。</Notice>)}
        {preset !== 'exam' && <Card title="Go Channel 起点诊断" description="4 道题覆盖缓冲、关闭、nil 通道与生产者协作。全程无提示，只建议起点。">
          <button className="ui-btn ui-btn-primary" onClick={() => start({ title: 'Go Channel 起点诊断', mode: 'diagnose', scene: 'Go 并发', items: board.starter })}>开始诊断</button> <a className="ui-btn" href="#practice/tutor:diagnose">对话诊断其他主题</a>
        </Card>}
        <Card title="组建训练" actions={!pattern && <Extension name="algorithm"><a href="#practice/pattern:dp" className="ui-btn ui-btn-sm">算法专题</a></Extension>} description="按勾选顺序作答，最多 50 题。可先自由练习，日后再关联知识点。">
          <div className="grid gap-3 text-sm sm:grid-cols-2">
            <Field label="知识点"><select className="ui-select w-full" value={concept} onChange={e => { setConcept(e.target.value); setScene(''); narrow('') }}>
              <option value="">自由练习</option>{board.targets.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select></Field>
            <Field label="使用场景"><input className="ui-input" value={scene} placeholder={target?.scenes[0] || '通用'} maxLength={80} onChange={e => setScene(e.target.value)} /></Field>
            <Field label="训练名称"><input className="ui-input" placeholder="自选练习" maxLength={100} value={title} onChange={e => setTitle(e.target.value)} /></Field>
            <Field label="辅助规则"><select className="ui-select w-full" value={mode} onChange={e => setMode(e.target.value as Paper['mode'])}>
              <option value="strict">严格训练 · 先尝试再提示</option><option value="read">轻松学习 · 可直接看答案</option><option value="exam">限时考试 · 无辅助，暂停仍计时</option><option value="diagnose">起点诊断 · 不计入掌握度</option>
            </select></Field>
            {mode === 'exam' && <Field label="限时分钟数（1 至 240）"><input type="number" className="ui-input" value={minutes || ''} min={1} max={240} onChange={e => setMinutes(Number(e.target.value))} /></Field>}
          </div>
          <QuestionFilters filter={paperFilter} subjects={paper.subjects} count={candidates.length} change={filterPaper} />
          {(!!books.size || hasIndependent) && <div className="mt-3 flex flex-wrap items-end gap-2 text-sm">
            <label className="min-w-0 flex-1">按出题来源筛选
              <select className="ui-select block w-full" value={selectedBook} onChange={e => selectMaterial(e.target.value)}>
                <option value="">全部题目</option>
                {hasIndependent && <option value="independent">独立命题</option>}
                {[...books].map(([id, label]) => <option key={id} value={id}>{label}</option>)}
              </select>
            </label>
            {selectedBook && <button className="ui-btn ui-btn-sm" onClick={() => setPicked(candidates.slice(0, 50).map(q => q.id))}>
              {selectedBook === 'independent' ? '仅选独立命题' : '仅选本资料'}{candidates.length > 50 ? '前 50' : ' ' + candidates.length} 题</button>}
          </div>}
          {!candidates.length && <p className="mt-2 text-sm text-muted">没有匹配的题目。可调整筛选、自建题目或导入题包。</p>}
          <div className="my-3 max-h-80 divide-y divide-hairline overflow-y-auto">{candidates.map(q => <div className="flex items-center gap-2 py-2 text-sm" key={q.id}>
            <label className="flex min-w-0 flex-1 cursor-pointer items-start gap-2"><input className="mt-1" type="checkbox" checked={picked.includes(q.id)} disabled={picked.length >= 50 && !picked.includes(q.id)}
              onChange={e => setPicked(e.target.checked ? [...picked, q.id] : picked.filter(v => v !== q.id))} />
              <span className="min-w-0 break-words"><span className="text-muted">{subjectLabel(paper.keys.get(q.id)!)} · {q.variation?.detached && '独立命题 · 建议 ' + q.variation.minutes + ' 分钟 · '}{q.variation && q.variation.step + '变式 · ' + q.variation.difficulty + ' · '}{kinds[q.kind]} · 第 {q.version} 版　</span>{q.prompt}<ReadingOrigin q={q} reference={board.reading_refs?.[q.id]} /></span>
            </label>
            {!board.starter.includes(q.id) && !board.patterns?.some(p => p.items.includes(q.id)) && <button className="ui-btn ui-btn-sm" onClick={() => setEditor(q)}>修订</button>}
          </div>)}</div>
          <SelectedPaper selection={paper} linked={!!concept && mode !== 'diagnose'} change={setPicked} />
          <div className="flex flex-wrap gap-2">
            <button className="ui-btn ui-btn-primary" disabled={!picked.length || paper.stale || !!concept && !target} onClick={() => start({ title: title.trim() || '自选练习', mode, minutes: mode === 'exam' ? minutes : undefined, scene: selectedScene, concept, items: picked })}>开始训练 · {picked.length} 题</button>
            <button className="ui-btn" onClick={() => setEditor('new')}>自建题目</button>
            {queue.scope && <button className="ui-btn" disabled={board.incomplete} onClick={() => selectTopic(true)}>自定考察点出题</button>}
            <button className="ui-btn" disabled={board.incomplete} onClick={() => setImporting(true)}>批量导入题目</button>
            <a className="ui-btn" href="#practice/tutor:exercise">请导师出题</a>
          </div>
          {!board.incomplete && !!board.packs?.length && <PackRecords records={board.packs} change={changePack} />}
        </Card>
        <Card title={'错题补弱 · ' + issues.length + ' 组'} description="同次失败可归入多个错因组，只记录一次成绩。成组复测从最近一项开始，仅包含同一知识点、场景和错因，每版一道。">
          <div className="flex flex-wrap gap-2">
            <select className="ui-select" aria-label="按处理状态筛选" value={stage} onChange={e => setStage(e.target.value)}>
              {['未解决', '待分析', '补弱中', '待独立复测', '已解决'].map(v => <option key={v}>{v}</option>)}
            </select>
            <select className="ui-select min-w-0 max-w-full" aria-label="按补弱场景筛选" value={issueScene} onChange={e => narrow(e.target.value)}>
              <option value="">全部场景</option>{[...scenes].filter(Boolean).sort().map(v => <option key={v}>{v}</option>)}
            </select>
            <select className="ui-select" aria-label="按错因筛选" value={filter} onChange={e => setFilter(e.target.value)}>
              <option value="">所有错因</option>{causes.map(c => <option key={c}>{c}</option>)}
            </select>
            <button className="ui-btn" disabled={!group.length} onClick={() => retry(group, groupCause)}>成组复测{groupCause && ' · ' + groupCause} · {group.length} 题</button>
          </div>
          {issues.map(w => {
            const a = board.attempts[w.sample]
            return <details key={w.sample + w.cause} className="mt-3 text-sm">
              <summary className="cursor-pointer break-words">{w.state} · {w.cause || '未归因'} · {a.scene} · {w.history.length} 次 · {a.question.prompt}</summary>
              <p className="my-2 text-xs text-muted">首次 {new Date(w.first * 1000).toLocaleString()} · 最近 {new Date(w.last * 1000).toLocaleString()}</p>
              {w.history.map(id => <Feedback oral={oralFor(id)} active={active.has(id)} key={id} reference={board.reading_refs?.[board.attempts[id].question.id]} source={sourceFor(board.attempts[id])} a={board.attempts[id]} save={save} mastery={mastery} retry={retry} />)}
            </details>
          })}
        </Card>
        {variations.length > 0 && <Card title="变式专项" description="按上方知识点和错因筛选。优先练习已解决原题的变式，每组最多 50 题。各版本首次作答按辅助记录，独立通过后移出推荐。">
          {variations.map(g => {
            const target = board.targets.find(t => t.id === g.concept)
            // 只引用当前变式的作答进行复测。目标已删除时保留自由练习，避免创建失效关联。
            const paper = { title: (g.cause || '迁移练习') + ' · 变式专项', concept: target?.id, scene: g.scene, items: g.items }
            return <div key={g.items[0] + g.cause} className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline py-3 text-sm">
              <div><strong>{g.cause || '待归因'} · {g.scene} · {target?.name || '自由练习'}</strong>
                <p className="text-xs text-muted">{g.ready ? '原题已通过' : '建议先复测原题'} · {g.items.length} 题 · 约 {g.minutes} 分钟</p>
              </div>
              <div className="flex gap-2">
                {g.retry ? <button className="ui-btn ui-btn-sm" onClick={() => start({ ...paper, mode: 'retest', retry: g.retry })}>独立复测变式</button> :
                  <button className="ui-btn ui-btn-sm" onClick={() => start({ ...paper, mode: 'strict' })}>开始变式专项</button>}
                {!g.retry && g.minutes <= 240 && <button className="ui-btn ui-btn-sm" onClick={() => start({ ...paper, mode: 'exam', minutes: g.minutes })}>限时练习</button>}
              </div>
            </div>
          })}
        </Card>}
        <SpotCheck pools={board.spot_pools.filter(p => !concept || p.concept === concept)} labels={new Map(board.targets.map(t => [t.id, t.name]))}
          start={pool => start({ ...pool, title: '随机抽查', mode: 'strict', spot: true })} />
        <Card title="继续与回顾" description="同一训练出现多个分支时，可分别核对。共用的作答只计算一次。">
          {!board.sessions.length && <p className="text-sm text-muted">开始训练后，在这里接续上次进度。</p>}
          {board.sessions.map(row => <button key={row.head} className="flex w-full flex-wrap items-center justify-between gap-1 border-b border-hairline py-3 text-left text-sm" onClick={() => open(row.head)}>
            <span>{row.set.title} · {row.results.length}/{row.set.items.length} · {row.set.scene}</span>
            <span className="text-muted">{new Date(row.at * 1000).toLocaleString()} · {row.head.slice(0, 6)} · {row.paused ? '已暂停' : row.current ? '继续' : '查看结果'} →</span>
          </button>)}
        </Card>
      </>}
    </fieldset>}
  </Page>
}
