/** 私人导师的手动授权与草案页面。输入和模型结果只属于本次会话，用户逐次预览并确认用途，正式保存交给原编辑器。 */
import { TutorBudget, QuoteLine, cost, type Quote } from './TutorBudget'
import { feedbackNames } from './TutorFeedback'
import { ManualAdvice, modes } from './Advice'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Field, Notice, Page, PageHeader } from './runtime'
import { memoryPath, type MemoryDraft, type MemoryList } from './MemoryView'
import { errText } from './shared'
import type { Goal } from './GoalsView'
import { ResponseInput, type Question } from './ExerciseFields'

const path = '/api/practice/tutor'
const purposes = { coach: '提问与讲解', diagnose: '起点诊断', route: '规划目标', exercise: '生成练习' }
export type TutorPurpose = keyof typeof purposes
const examples: Record<TutorPurpose, string> = {
  coach: '例如，我能解释通道的缓冲区，但不理解关闭后为什么还可以接收数据。请只追问我一个问题。',
  diagnose: '例如，我会写简单的 Go 程序，想知道从哪里开始学习并发。请先问我一个小问题。',
  route: '例如，我希望独立写出一个可取消的 Go 协程池，每天 30 分钟。验收时需要演示如何安全退出。',
  exercise: '例如，出一道关于协程退出的中等难度多选题，考察取消信号与阻塞发送，附带验证方法。',
}
const callLabels = { ...purposes, ...feedbackNames, caption_translation: '字幕翻译', speech: '选段转写', job_speech: '面试转写', english_speech: '英语转写' }
const states = { unknown: '等待回执或费用待核对', done: '已收到', invalid: '内容未通过校验', discarded: '已停止或丢弃', skipped: '未发送',
  done_free: '已收到 · 已核对未计费', done_charged: '已收到 · 已核对计费',
  invalid_free: '校验失败 · 已核对未计费', invalid_charged: '校验失败 · 已核对计费',
  unknown_free: '回执未知 · 已核对未计费', unknown_charged: '回执未知 · 已核对计费',
  discarded_free: '已丢弃 · 已核对未计费', discarded_charged: '已丢弃 · 已核对计费' }
type Route = { site: string; model: string; provider: string; proxy: boolean }
type Call = { micros: number; reserved: number; running?: boolean; id: string; provider: string; model: string; started: number; purpose: keyof typeof callLabels; state: keyof typeof states; duration: number; input_tokens: number; output_tokens: number }
type Usage = { calls: number; input: number; output: number; missing: number }
type Info = { route: Route | null; calls: Call[]; totals: { today: Usage; month: Usage } }
type Choice = { id: string; version: string; goal: Goal }
type Selection = { id: string; version: string }
type Input = { memories?: Selection[]; access?: string; previous?: string; quote?: string; text: string; purpose: TutorPurpose; mode?: string; goal?: string; version?: string }
type Preview = { quote?: Quote; id: string; expires: number; route: Route; prompt: { system: string; user: string; limit: number } }
type Reply = { answer: string; basis: string; inference: string; next: string }
type Result = { goal?: Goal; reply?: Reply; exercise?: Omit<Question, 'id' | 'version'> }
type Props = { englishQuestion?: string; labQuestion?: string; reportQuestion?: string; draftMemory: (m: MemoryDraft) => void; initial?: TutorPurpose; rev: number; draftCard: (card: { front: string; back: string }) => void; draftGoal: (g: Goal) => void; draftQuestion: (q: Question) => void }

/** release 接收本轮操作号，异步销毁服务端授权与临时结果，返回停止请求。失败时调用方提示用户，授权仍有服务端到期保护。 */
function release(id: string) {
  return api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id }), timeoutMs: 8000 })
}

/** Trial 接收临时题 q 及编辑回调 edit，返回本次试做控件。不提交答案、不生成成绩，显示依据后才允许转入正式编辑。 */
function Trial({ q, edit }: { q: Question; edit: Props['draftQuestion'] }) {
  const [answer, setAnswer] = useState('')
  const [show, setShow] = useState(false)
  return <Card title="试做临时题" description="请核对模型提供的答案和依据。试做不会保存回答或增加成绩。">
    <div className="space-y-3 break-words text-sm">
      <p className="whitespace-pre-wrap font-medium">{q.prompt}</p>
      <ResponseInput q={q} value={answer} change={setAnswer} />
      {show ? <>
        <p className="whitespace-pre-wrap">提示 · {q.hint}{'\n'}参考答案 · {q.key}{'\n'}依据 · {q.reason}</p>
        <button className="ui-btn ui-btn-primary" onClick={() => edit(q)}>带入题目编辑器</button>
      </> : <button className="ui-btn" onClick={() => setShow(true)}>核对答案与依据</button>}
    </div>
  </Card>
}

/** CallList 接收本机用量及流水、待核对筛选状态和刷新回调。返回账单核对控件，更新失败时保留记录，不触发外部请求。 */
function CallList({ info, pending, filter, refresh }: { info: Info; pending: boolean; filter: (v: boolean) => void; refresh: () => void }) {
  const [selected, setSelected] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  /** reconcile 接收待确认的操作号及计费结论，返回写入任务。发生并发修改时显示错误，禁止自动重试。 */
  async function reconcile(id: string, action: 'charged' | 'free') {
    if (busy) return
    setBusy(true); setError('')
    try {
      await api(path, { method: 'POST', body: JSON.stringify({ action, id, confirm: true }) })
      setSelected('')
      refresh()
    } catch (e) { setError(errText(e, '核对记录保存失败')) }
    finally { setBusy(false) }
  }

  return <details className="rounded-lg border border-hairline p-3 text-sm">
    <summary className="cursor-pointer font-medium">本机调用记录 · 今日 {info.totals.today.calls} 次 · 本月 {info.totals.month.calls} 次</summary>
    <p className="my-2 text-xs text-muted">按服务端本地时间统计私人导师请求。不含提问和回答。用量缺失不代表免费，费用请以服务商账单为准。</p>
    {(['today', 'month'] as const).map(key => {
      const v = info.totals[key]
      return <p key={key}>{key === 'today' ? '今日' : '本月'} · 输入 {v.input} / 输出 {v.output} tokens · {v.missing} 次用量不完整</p>
    })}
    <div className="my-2 flex flex-wrap items-center gap-2">
      <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => { setSelected(''); setError(''); filter(!pending) }}>{pending ? '显示所有记录' : '只看待核对记录'}</button>
      <span className="text-xs text-muted">{pending ? '待核对' : '最近调用'} · 最多显示 20 条</span>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {!info.calls.length && <p>暂无记录</p>}
    {info.calls.map(c => <div className="space-y-1 border-t border-hairline py-2" key={c.id}>
      <div className="flex flex-wrap justify-between gap-2"><span>{callLabels[c.purpose]} · {c.provider} / {c.model}</span><span>{c.running ? '调用中' : states[c.state]}</span></div>
      <div className="text-xs text-muted">{new Date(c.started * 1000).toLocaleString()} · {c.duration} ms · {(c.purpose === 'speech' || c.purpose === 'job_speech' || c.purpose === 'english_speech') ? '按次转写' : c.input_tokens || c.output_tokens ? '输入 ' + (c.input_tokens || '未知') + ' / 输出 ' + (c.output_tokens || '未知') + ' tokens' : '用量未提供'} · {c.state.endsWith('_free') || c.state === 'skipped' ? '不占额度' : cost(c.micros)} · {c.id.slice(0, 8)}</div>
      {!c.running && (c.state === 'unknown' || c.state === 'discarded' || (c.state === 'done' || c.state === 'invalid') && (!c.input_tokens || !c.output_tokens)) && (selected === c.id
        ? <div className="space-y-2"><p>请先核对服务商账单。确认未计费会释放额度，确认计费时缺少的用量仍按预留占用。核对后不能更改，不会重发请求。</p>
          <div className="flex flex-wrap gap-2">
            <button disabled={busy} className="ui-btn ui-btn-sm" onClick={() => reconcile(c.id, 'charged')}>确认已计费</button>
            <button disabled={busy} className="ui-btn ui-btn-sm" onClick={() => reconcile(c.id, 'free')}>确认未计费</button>
            <button disabled={busy} className="ui-btn ui-btn-sm" onClick={() => setSelected('')}>暂不确认</button>
          </div></div>
        : <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setSelected(c.id)}>核对账单</button>)}
    </div>)}
  </details>
}

/** TutorView 接收本地实验点评或报告追问草稿、初始用途、资料刷新序号与草案编辑入口，返回单次辅导页面。关闭、撤销和切换上下文均会废止上一轮。 */
export function TutorView({ englishQuestion, labQuestion, reportQuestion, initial = 'coach', rev, draftGoal, draftQuestion, draftCard, draftMemory }: Props) {
  const [info, setInfo] = useState<Info>()
  const [pending, setPending] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const [enabled, setEnabled] = useState(false)
  const [browse, setBrowse] = useState(false)
  const [memories, setMemories] = useState<MemoryList>()
  const [picks, setPicks] = useState<Selection[]>([])
  const [choices, setChoices] = useState<Choice[]>([])
  const [purpose, setPurpose] = useState<TutorPurpose>(initial)
  const [mode, setMode] = useState('socratic')
  const [goal, setGoal] = useState('')
  const [text, setText] = useState(englishQuestion ?? labQuestion ?? reportQuestion ?? '')
  // 父页面在挂载后清除一次性导航载荷，仅保留来源标记，避免依赖已经撤回的属性。
  const [fromEnglish] = useState(!!englishQuestion)
  const [fromLab] = useState(!!labQuestion)
  const [fromReport] = useState(!!reportQuestion)
  const [preview, setPreview] = useState<{ data: Preview; input: Input }>()
  const [output, setOutput] = useState<Result>()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState<'preview' | 'run'>()
  const [consent, setConsent] = useState(false)
  // 上一轮与当前请求使用不同操作号，返回修改时允许保留用户已写的追问，关闭整个会话时同时撤销。
  const previous = useRef('')
  const [quote, setQuote] = useState('')
  const ticket = useRef('')
  const request = useRef<AbortController | null>(null)

  useEffect(() => {
    let stale = false
    api<Info>(pending ? path + '?pending=1' : path).then(v => { if (!stale) setInfo(v) }).catch(e => {
      if (!stale) { setInfo(undefined); setError(errText(e, '无法读取模型配置')) }
    })
    return () => { stale = true }
  }, [refresh, pending])
  useEffect(() => {
    if (!enabled) return
    let stale = false
    api<{ items: Choice[] }>('/api/practice/goals').then(v => {
      if (!stale) setChoices(v.items.filter(item => item.goal.status !== 'trashed'))
    }).catch(() => { if (!stale) { setChoices([]); setError('读取目标失败，仍可只使用手填内容。') } })
    return () => { stale = true }
  }, [enabled, rev])
  useEffect(() => () => {
    // 卸载时先阻断迟到的响应，再废止服务器票据。断网时服务端仍会在到期时清除，不能自动重发。
    request.current?.abort()
    if (previous.current) void release(previous.current).catch(() => undefined)
    if (ticket.current) void release(ticket.current).catch(() => undefined)
  }, [])

  // 不主动获取记忆。用户展开选择器后才读取本次可用条目，撤权或读取失败时清掉旧选择与依赖的回复。
  useEffect(() => {
    if (!enabled || !browse) { setMemories(undefined); return }
    let stale = false
    api<MemoryList>(memoryPath + '?select=' + purpose + '&goal=' + encodeURIComponent(goal)).then(v => {
      if (!stale) setMemories(v)
    }).catch(() => {
      if (!stale) { setMemories(undefined); setError('无法读取记忆，请重新检查权限。') }
    })
    return () => { stale = true }
  }, [rev, enabled, browse, refresh, purpose, goal])
  // 记忆到期时即使没有新的学习事件也要移除预览。长时间的计时器分段执行，避免浏览器整数溢出导致循环刷新。
  useEffect(() => {
    if (!memories?.items.length) return
    const expires = Math.min(...memories.items.map(item => item.heads[0].expires * 1000))
    const timer = window.setTimeout(() => setRefresh(v => v + 1), Math.max(1000, Math.min(expires - Date.now(), 86400000)))
    return () => window.clearTimeout(timer)
  }, [memories])
  const available = memories?.items.filter(item => {
    const h = item.heads[0]
    return item.heads.length === 1 && h.expires * 1000 > Date.now() && h.purpose === purpose && (!h.goal || h.goal === goal)
  }) || []
  const revoked = picks.length > 0 && (!memories?.access.enabled || picks.some(p => !available.some(m => m.id === p.id && m.version === p.version)) ||
    !!preview && preview.input.access !== memories.access.revision)
  useEffect(() => {
    if (revoked) {
      setPicks([]); detach()
      reset('先前选用的记忆已过期或权限、版本发生变化。已丢弃相关结果，请重新预览。')
    }
  }, [revoked])

  const selected = choices.find(c => c.id === goal)
  const destination = preview?.data.route
  const changed = !!preview && (revoked || preview.input.version !== selected?.version || preview.input.goal !== selected?.id ||
    destination?.model !== info?.route?.model || destination?.provider !== info?.route?.provider ||
    destination?.proxy !== info?.route?.proxy || destination?.site !== info?.route?.site)

  /** detach 无参数，移除上一轮摘录和对应服务端许可，保留当前输入，无返回值。网络异常只影响旧授权的回收。 */
  function detach() {
    const id = previous.current
    previous.current = ''
    setQuote('')
    if (id) void release(id).catch(() => setError('未能确认上轮关闭，授权到期后自动失效。'))
  }

  /** pickMode 接收推荐模式，只替换教学方式并移除旧上下文，无返回值。不可在预览、发送和查看结果时切换。 */
  function pickMode(value: keyof typeof modes) {
    if (value !== mode) { detach(); setMode(value) }
    setNotice('本次已选用' + modes[value] + '。学习建议和原作答不会自动附加到提问中。')
  }

  /** follow 接收经过核对的回复，返回空。摘录单独编辑，不把此前的目标摘要、系统指令或整段历史自动拼入下轮。 */
  function follow(reply: Reply) {
    detach()
    previous.current = ticket.current
    ticket.current = ''
    setQuote('我：' + text + '\n导师：' + reply.answer)
    setText('')
    reset('请核对上轮摘录。仅保留希望继续讨论的部分，新问题需重新确认发送。')
  }

  /** reset 接收可选说明，立即停止本轮并清除模型输出，保留用户自己的文本，无返回值。停止接口失败明确提示。 */
  function reset(message = '') {
    request.current?.abort()
    request.current = null
    const old = ticket.current
    ticket.current = ''
    setOutput(undefined); setPreview(undefined); setConsent(false); setBusy(undefined); setError(''); setNotice(message)
    if (old) void release(old).then(() => setRefresh(v => v + 1)).catch(() => setError('停止请求未确认，请核对服务商用量。授权到期后自动失效。'))
  }

  /** submit 接收动作 action，异步获取本地预览或确认一次外发。两次请求使用同一输入快照。失败保留用户原文，不自动重试。 */
  async function submit(action: 'preview' | 'run') {
    if (request.current || !enabled || revoked || !info?.route || (action === 'run' && (!preview || !consent || changed))) return
    const controller = new AbortController()
    request.current = controller
    setBusy(action); setError(''); setNotice('')
    const input: Input = { memories: picks.length ? picks : undefined, access: picks.length ? memories?.access.revision : undefined, previous: previous.current || undefined, quote: quote || undefined, purpose, mode: purpose === 'coach' ? mode : undefined, text, goal: selected?.id, version: selected?.version }
    try {
      if (action === 'preview') {
        const data = await api<Preview>(path, { method: 'POST', signal: controller.signal, body: JSON.stringify({ action, input }) })
        if (controller.signal.aborted) { void release(data.id).catch(() => undefined); return }
        ticket.current = data.id
        setPreview({ data, input })
      } else if (preview) {
        const result = await api<Result>(path, { method: 'POST', timeoutMs: 100000, signal: controller.signal,
          body: JSON.stringify({ action, id: preview.data.id, input: preview.input, confirm: true }) })
        if (!controller.signal.aborted) { detach(); setOutput(result) }
      }
    } catch (e) {
      if (controller.signal.aborted) return
      setError(errText(e, '操作未确认，请先核对本机记录与服务商用量'))
      setConsent(false)
      if (action === 'run') {
        // 请求可能已到达模型。保留原操作号以便核对已完成的回执，失效时服务器会拒绝，不另建调用。
        setNotice('请核对本机记录。再次确认同一预览只能读取已完成回执，或继续尚未发出的请求。')
      }
    } finally {
      if (request.current === controller) {
        request.current = null; setBusy(undefined); setRefresh(v => v + 1)
      }
    }
  }

  const route = preview?.data.route ?? info?.route
  return <Page>
    <PageHeader title="私人导师" description="按次确认发送范围。记忆需主动选择，离开本页结束本次辅导。" actions={
      <button className="ui-btn" onClick={() => { setError(''); setRefresh(v => v + 1) }}>刷新配置与记录</button>} />
    {error && <Notice tone="error">{error}</Notice>}
    {notice && <Notice>{notice}</Notice>}
    <TutorBudget rev={rev} refresh={refresh} model={info?.route?.model} saved={() => {
      reset('导师预算已保存，旧授权已撤销。')
      detach()
      setRefresh(v => v + 1)
    }} />
    {(fromEnglish || fromLab || fromReport) && !enabled && <Card title={fromEnglish ? "来自英语学习的分析草稿" : fromLab ? "来自实验室的点评草稿" : "来自学习报告的追问草稿"} description="仅带入当前页面，可以编辑或清空。开启辅导后还需核对预览并确认发送。">
      <textarea aria-label={fromEnglish ? "英语分析草稿" : fromLab ? "实验点评草稿" : "报告追问草稿"} className="ui-input min-h-40 w-full" maxLength={4000} value={text} onChange={e => setText(e.target.value)} />
    </Card>}
    <Card title={enabled ? '本次辅导已开启' : '导师已关闭'} description="只有确认发送才会访问模型。手动目标、模板和练习随时可用。">
      <div className="space-y-3 text-sm">
        {route ? <p className="break-all">{route.provider} / {route.model} · {route.site} · {route.proxy ? '经本机代理' : '直连'}</p>
          : info && <p>请在「设置 → AI 模型」中配置可用服务。</p>}
        <div className="flex flex-wrap gap-2">
          {enabled ? <button className="ui-btn" onClick={() => { reset('已停止本次辅导。已经发送给模型的内容无法撤回。'); detach(); setPicks([]); setBrowse(false); setEnabled(false); setGoal(''); setChoices([]) }}>关闭并撤销本次授权</button>
            : <button className="ui-btn ui-btn-primary" disabled={!info?.route} onClick={() => { setEnabled(true); setNotice('') }}>开启本次辅导</button>}
          <a className="ui-btn" href="#practice/memories">管理导师记忆</a>
          <a className="ui-btn" href="#practice/goals">手动规划</a><a className="ui-btn" href="#practice/training">自主练习</a>
        </div>
        <ManualAdvice rev={rev} choose={enabled && purpose === 'coach' && !preview && !busy && !output ? pickMode : undefined} />
      </div>
    </Card>
    {enabled && <Card title="选择本次用途" description="默认只使用手填文字。不会自动读取历史对话、笔记、仓库、作答或面试内容。">
      <fieldset disabled={!!busy || !!preview} className="min-w-0 space-y-3 text-sm">
        <div className="flex flex-wrap gap-2">{Object.entries(purposes).map(([key, label]) =>
          <button className={'ui-btn ui-btn-sm ' + (purpose === key ? 'ui-btn-primary' : '')} key={key} aria-pressed={purpose === key} onClick={() => { if (key !== purpose) { detach(); setPicks([]) } setPurpose(key as TutorPurpose) }}>{label}</button>)}</div>
        <div className="grid gap-3 sm:grid-cols-2">
          {purpose === 'coach' && <Field label="教学方式"><select className="ui-select w-full" value={mode} onChange={e => { detach(); setMode(e.target.value) }}>
            {Object.entries(modes).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select></Field>}
          <Field label="可选资料 · 仅目标、学科和验收条件"><select className="ui-select w-full" value={goal} onChange={e => { detach(); setPicks([]); setGoal(e.target.value) }}>
            <option value="">不附加资料</option>
            {choices.map(item => <option key={item.id} value={item.id}>{item.goal.title}</option>)}
          </select></Field>
        </div>
        {browse ? <div className="space-y-2 rounded-lg border border-hairline p-3">
          <div className="flex flex-wrap items-center justify-between gap-2"><strong>选用记忆 · {picks.length} / 5</strong>
            <button className="ui-btn ui-btn-sm" onClick={() => { if (picks.length) detach(); setPicks([]); setBrowse(false) }}>清除并收起</button>
          </div>
          {memories && !memories.access.enabled && <p>本机记忆已关闭。可前往「管理导师记忆」开启。</p>}
          {memories?.access.enabled && !available.length && <p>没有符合当前用途、目标和期限的已复核记忆。</p>}
          {available.map(m => {
            const h = m.heads[0]
            const checked = picks.some(p => p.id === m.id)
            return <label key={m.id} className="flex items-start gap-2 break-words">
              <input type="checkbox" disabled={!checked && picks.length >= 5} checked={checked} onChange={() => {
                detach()
                setPicks(checked ? picks.filter(p => p.id !== m.id) : [...picks, { id: m.id, version: m.version }])
              }} />
              <span>{h.inferred ? '推断 · 不确定' : '本人确认'} · {h.text}{m.insight && <span className="block text-xs text-muted">学习记录推断（不确定）· {m.insight}</span>}</span>
            </label>
          })}
        </div> : <button className="ui-btn ui-btn-sm" onClick={() => setBrowse(true)}>选择本次使用的记忆</button>}
        {purpose === 'diagnose' && <p className="text-muted">描述想学习的主题，再回答导师的问题。诊断只建议起点，不计入掌握度或正式成绩。</p>}
        {previous.current && !output && <div className="space-y-2">
          <Field label="上轮摘录 · 可删改，最多 4000 字"><textarea className="ui-textarea w-full" rows={4} value={quote} onChange={e => setQuote(e.target.value)} /></Field>
          {Array.from(quote).length > 4000 && <Notice tone="warn">请缩短上轮摘录。</Notice>}
          <button className="ui-btn ui-btn-sm" onClick={detach}>移除上轮摘录</button>
        </div>}
        <Field label={previous.current ? '本轮回答、追问或更正' : '学习需求'}><textarea className="ui-textarea w-full" rows={5} maxLength={4000} value={text} onChange={e => setText(e.target.value)} placeholder={examples[purpose]} /></Field>
        {!preview && <button className="ui-btn ui-btn-primary" disabled={!text.trim() || !!previous.current && (!quote.trim() || Array.from(quote).length > 4000) || !!goal && !selected || !info?.route} onClick={() => submit('preview')}>{busy === 'preview' ? '正在准备…' : '预览发送内容'}</button>}
      </fieldset>
    </Card>}
    {enabled && preview && !output && <Card title="核对发送范围" description={purposes[purpose] + ' · 预览有效至 ' + new Date(preview.data.expires * 1000).toLocaleTimeString()}>
      <div className="space-y-3 break-words text-sm">
        <p className="whitespace-pre-wrap">{preview.data.prompt.user}</p>
        <details><summary className="cursor-pointer">查看发送给模型的完整系统指令</summary><p className="whitespace-pre-wrap">{preview.data.prompt.system}</p></details>
        {changed && <Notice tone="warn">模型配置或所选目标已变化，请返回修改后重新预览。</Notice>}
        <QuoteLine quote={preview.data.quote} limit={preview.data.prompt.limit} />
        <label className="flex items-start gap-2"><input type="checkbox" checked={consent} disabled={!!busy || changed} onChange={e => setConsent(e.target.checked)} />同意仅本次将上述内容发给 {preview.data.route.model}（{preview.data.route.site}），已了解费用可能未知。</label>
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!consent || !!busy || changed || !info?.route} onClick={() => submit('run')}>{busy === 'run' ? '等待模型回应…' : '确认发送一次'}</button>
          <button className="ui-btn" onClick={() => reset(busy ? '已请求停止。已经发送的内容无法撤回，请核对服务商用量。' : '')}>{busy ? '停止请求' : '返回修改'}</button>
        </div>
      </div>
    </Card>}
    {output && changed && <Notice tone="warn">模型配置或目标版本已更新，请重新预览。旧结果已隔离。</Notice>}
    {output && !changed && <>
      {output.goal && <Card title={output.goal.title} description={'待确认路线 · ' + output.goal.nodes.length + ' 步 · 共 ' + output.goal.nodes.reduce((n, s) => n + s.minutes, 0) + ' 分钟'}>
        <p className="whitespace-pre-wrap text-sm">验收条件 · {output.goal.criteria}</p>
        <ol className="my-3 list-inside list-decimal text-sm">{output.goal.nodes.map(n => <li key={n.id}>{n.title} · {n.minutes} 分钟</li>)}</ol>
        <button className="ui-btn ui-btn-primary" onClick={() => draftGoal(output.goal!)}>带入目标编辑器</button>
      </Card>}
      {output.exercise && <Trial q={{ ...output.exercise, id: '', version: 0 }} edit={draftQuestion} />}
      {output.reply && <Card title={purpose === 'diagnose' ? '起点诊断 · 仅供参考' : '导师回应'} description="模型生成内容，仅供学习参考。不会自动写入成绩或计划。">
        <div className="space-y-3 whitespace-pre-wrap break-words text-sm">
          <p>{output.reply.answer}</p>
          <p>原文引用 · {output.reply.basis || '没有直接引用'}</p>
          {output.reply.inference && <p>推断 · {output.reply.inference}</p>}
          {output.reply.next && <p>下一步 · {output.reply.next}</p>}
          <div className="flex flex-wrap gap-2">
            <button className="ui-btn" onClick={() => follow(output.reply!)}>{purpose === 'diagnose' ? '继续回答' : '追问或更正'}</button>
            {output.reply.inference && !picks.length && <button className="ui-btn" onClick={() => draftMemory({ text: output.reply!.inference, goal, source: '导师推断 · ' + route?.model + ' · 请补充可核对的依据' })}>带入记忆复核</button>}
            <button className="ui-btn" onClick={() => draftCard({ front: text, back: output.reply!.answer })}>带入知识卡片编辑器</button>
          </div>
          <p className="text-xs text-muted">仅带入本轮问题和回答。请核对后再保存，正式卡片按学习设置同步和备份。</p>
        </div>
      </Card>}
    </>}
    {output && <button className="ui-btn" onClick={() => reset()}>丢弃结果，修改原需求</button>}
    {info && <CallList info={info} pending={pending} filter={setPending} refresh={() => setRefresh(v => v + 1)} />}
  </Page>
}
