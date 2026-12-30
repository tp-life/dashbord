/** 岗位文字与语音面试。转写须另行确认，保存复盘时只提交已展示的题目、作答文字或口述标记、本人自评和主动整理的候选卡，录音仅供本场回放。 */
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { errText } from './shared'
import type { PracticeInterview } from './api'
import { JobCandidates, type JobCandidate } from './JobCandidates'
import { JobPlayback, JobVoice } from './JobVoice'
import { JobTutor } from './JobTutor'
import { JobSetup } from './JobSetup'
import type { Pattern } from './algorithmTrace'
import { dimensions, followJob, jobTime, type JobSession, type JobTurn, type JobAccess } from './jobModel'

const endpoint = '/api/practice/interviews/job-review'
type Props = { initialPattern?: Pattern; weak: string[]; back: () => void; saved: (value: PracticeInterview) => void }
type Closing = { turns: JobTurn[]; seconds: number; end: string }

/** JobInterview 接收初始专题 initialPattern（Pattern）、弱项、退出和保存回调，返回独立面试页。工作区锁定或注销时卸载所有私密输入，身份变更时禁止把旧复盘写入新账号。 */
export function JobInterview({ initialPattern, weak, back, saved }: Props) {
  // 导航命令在首次渲染后即被消费。先留住静态专题号，等本机工作区核对完成再展示选题。
  const [pattern] = useState(initialPattern)
  const [access, setAccess] = useState<JobAccess>()
  const identity = useRef('')
  const [session, start] = useState<JobSession>()
  const [error, fail] = useState('')
  const [rev, refresh] = useState(0)
  useEffect(() => {
    const ctl = new AbortController()
    fail('')
    api<JobAccess>(endpoint, { signal: ctl.signal, cache: 'no-store' }).then(next => {
      if (ctl.signal.aborted) return
      if (identity.current && next.scope !== identity.current) { back(); return }
      identity.current = next.scope
      setAccess(next)
    }).catch(e => { if (!ctl.signal.aborted) fail(errText(e, '无法核对当前工作区')) })
    return () => ctl.abort()
  }, [rev])
  return <Page>
    <PageHeader title="岗位面试" description="文字或语音作答 · 本机组卷与规则追问，可按次授权模型 · 由你决定是否保存" />
    {error && <Notice tone="error">{error} <button className="ui-btn" onClick={() => refresh(rev + 1)}>重新核对</button></Notice>}
    {access && session ? <JobRounds session={session} access={access} saved={saved} back={back} refresh={() => refresh(rev + 1)} /> :
      <div className="space-y-3">
        <button className="ui-btn" onClick={back}>返回模拟面试</button>
        {access && <JobSetup pattern={pattern} scope={access.scope} weak={weak} start={start} />}
      </div>}
  </Page>
}

/** JobRounds 接收已固定场次和当前授权、回调，返回单轮作答或复盘。切换标签页后按经过时间重新计算，超时不会自动上传。 */
function JobRounds({ session, access, saved, back, refresh }: Omit<Props, 'weak'> & { session: JobSession; access: JobAccess; refresh: () => void }) {
  const [queue, setQueue] = useState(session.questions)
  const [turns, record] = useState<JobTurn[]>([])
  const [answer, write] = useState('')
  // 录音单独由本场页面持有，严禁附在 JobTurn 上。轮次按实际提交顺序编号，插入追问不会错配较早的录音。
  const [recordings, store] = useState<Record<number, Blob>>({})
  const number = turns.length + 1
  const ready = !!answer.trim() || !!recordings[number]
  /** retain 接收轮次与可选试听文件，更新或撤销该轮回放授权，无返回值。清除后保留已有文字和自评。 */
  function retain(index: number, audio?: Blob) {
    const updated = { ...recordings }
    if (audio) updated[index] = audio
    else delete updated[index]
    store(updated)
  }
  const [seconds, tick] = useState(0)
  const [closed, finish] = useState<Closing>()
  const [ratings, rate] = useState<Record<string, number>>({})
  const [weak, tag] = useState('')
  const [next, plan] = useState('')
  const [cards, compose] = useState<JobCandidate[]>([])
  const complete = cards.every(card => card.front.trim() && card.back.trim())
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const request = useRef<AbortController | null>(null)
  const elapsed = useRef(0)
  const limit = session.minutes * 60
  const previous = turns.reduce((n, t) => n + t.seconds, 0)
  const current = queue[0]
  const tags = [...new Set(weak.split(/[,，、\n]/).map(t => t.trim()).filter(Boolean))]
  useEffect(() => () => request.current?.abort(), [])
  /** clock 无参数，返回开场以来经过的整秒。系统时间回拨不能延长已用时间，单次练习最多计一天。 */
  function clock() {
    elapsed.current = Math.min(86400, Math.max(elapsed.current, Math.floor((Date.now() - session.began) / 1000)))
    return elapsed.current
  }
  /** advance 接收本轮处理方式，无返回值。到期优先锁定当前文字，手动停止也可保留未交的非空回答。每轮后最多插入一道规则追问或经本人核对的追问（reviewed，可选字符串）。 */
  function advance(action: 'next' | 'follow' | 'stop', reviewed?: string) {
    if (closed) return
    const now = clock()
    const expired = session.strict && now >= limit
    const used = expired ? limit : now
    // 仅在本人明确保留本轮回放时允许无文字提交。未采用的识别稿和未完成的录音均不作为已答内容。
    const entry: JobTurn = { ...current, answer: answer.trim(), seconds: used - previous }
    if (!entry.answer && recordings[number]) entry.voice_only = true
    const all = ready ? [...turns, entry] : turns
    if (expired || action === 'stop' || (queue.length === 1 && action === 'next')) {
      finish({ turns: all, seconds: used, end: expired ? '计时结束' : action === 'stop' ? '主动停止' : '正常完成' })
      return
    }
    if (!ready) return
    record(all); write(''); tick(used)
    const rest = queue.slice(1)
    // 只有点击采用后才保存模型问题，回答变更会卸载先前的预览。超时分支已提前结束，不能追加迟到的问题。
    if (action === 'follow' && turns.length + queue.length < 16) {
      const next = reviewed ? { topic: '追问 · 模型建议', prompt: reviewed } : followJob(entry, session.style)
      setQueue([next, ...rest])
    } else setQueue(rest)
  }
  /** allowed 无参数，在申请权限、授权转写和采用结果前重算计时，返回本轮能否继续。到期时只通过最新回调进入复盘。 */
  function allowed() {
    if (session.strict && clock() >= limit) { timeout.current('stop'); return false }
    return !closed
  }
  // 定时器独立于文字输入，避免连续输入不断推迟刷新。到期回调通过引用读取最新一轮的文字。
  const timeout = useRef(advance)
  useEffect(() => { timeout.current = advance })
  useEffect(() => {
    if (closed) return
    // 每次真正操作时也检查截止时间，避免后台标签页定时器被浏览器节流后继续答题。
    const timer = window.setInterval(() => {
      const now = clock()
      if (session.strict && now >= limit) timeout.current('stop')
      else tick(now)
    }, 500)
    return () => window.clearInterval(timer)
  }, [closed, session, limit])
  /** leave 无参数，退出时询问是否丢弃未保存的回答，无返回值。正在保存期间不允许重复操作。 */
  function leave() {
    if (!busy && (!(closed?.turns.length || turns.length || answer || recordings[number]) || window.confirm('离开后将清除本场未保存的回答和自评，确定退出？'))) back()
  }
  /** save 无参数，返回异步保存任务。严格按白名单构造提交，禁止携带未提问的题目、材料原文和浏览器授权信息。失败保留原场次编号。 */
  async function save() {
    if (!closed || !complete || request.current) return
    const ctl = request.current = new AbortController()
    wait(true); fail('')
    const { role, level, mode, style, minutes, strict, id } = session
    try {
      const value = await api<PracticeInterview>(endpoint, {
        method: 'POST', headers: { 'X-Practice-Scope': access.scope }, signal: ctl.signal, timeoutMs: 15000,
        body: JSON.stringify({ role, level, mode, style, minutes, strict, id, ...closed, cards, ratings, next: next.trim(), weak: tags, sync: access.sync, backup: access.backup }),
      })
      if (!ctl.signal.aborted) saved(value)
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '面试复盘保存失败')) }
    finally { request.current = null; wait(false) }
  }
  /** cite 接收原始轮号和确切摘录，追加到改进计划，无返回值。超长时保留原输入并提示用户缩短引文。 */
  function cite(index: number, quote: string) {
    const text = [next, '第 ' + index + ' 轮「' + quote + '」'].filter(Boolean).join('\n')
    if (text.length > 1000) { fail('引用后超过 1000 字，请缩短下一次改进计划或选中更短的原话。'); return }
    fail(''); plan(text)
  }
  const heading = session.role + ' · ' + session.level + ' · ' + session.mode + ' · ' + session.style
  if (!closed) return <div className="mx-auto max-w-3xl space-y-4 text-sm">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>{heading}</strong>
      <button className="ui-btn" onClick={() => advance('stop')}>立即停止并复盘</button>
    </div>
    <Card title={'第 ' + (turns.length + 1) + ' 轮 · ' + current.topic} description={(session.strict ? '严格计时' : '建议时长') + ' · ' + session.minutes + ' 分钟 · ' + (seconds < limit ? '剩余 ' : '超出 ') + jobTime(Math.abs(limit - seconds))}>
      <div className="space-y-3">
        {seconds >= limit && !session.strict && <Notice tone="warn">已到建议时间，可以继续作答或结束复盘。</Notice>}
        {!session.strict && <p className="text-xs text-muted">本轮已用 {jobTime(Math.max(0, seconds - previous))}</p>}
        <p className="whitespace-pre-wrap break-words text-base leading-7">{current.prompt}</p>
        <JobVoice key={number} turn={number} session={session.id} scope={access.scope} allowed={allowed} answer={answer} write={write}
          retained={!!recordings[number]} retain={audio => retain(number, audio)} />
        <textarea className="ui-textarea w-full" rows={7} aria-label="岗位面试回答" placeholder="先说结论，再说明理由、取舍和可验证的结果。" autoComplete="off" spellCheck={false} maxLength={4000} value={answer} onChange={e => {
          if (session.strict && clock() >= limit) advance('stop')
          else write(e.target.value)
        }} />
        {!current.topic.startsWith('追问') && turns.length + queue.length < 16 && answer.trim() && <JobTutor
          scope={access.scope} config={session} allowed={allowed} source="本轮回答" text={answer}
          round={{ session: session.id, turn: number, prompt: current.prompt }}
          useQuestion={prompt => { if (allowed()) advance('follow', prompt) }} />}
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!ready} onClick={() => advance('next')}>{queue.length > 1 ? '提交并进入下一轮' : '提交并复盘'}</button>
          {!current.topic.startsWith('追问') && turns.length + queue.length < 16 && <button className="ui-btn" disabled={!ready} onClick={() => advance('follow')}>提交并追问</button>}
          <button className="ui-btn" onClick={leave}>放弃本场</button>
        </div>
      </div>
    </Card>
    {!!turns.length && <details><summary className="cursor-pointer">已答 {turns.length} 轮</summary><Transcript turns={turns} recordings={recordings} discard={retain} /></details>}
  </div>
  return <fieldset disabled={busy} className="mx-auto min-w-0 max-w-3xl space-y-4 text-sm">
    <Card title={closed.end + ' · ' + jobTime(closed.seconds)} description={heading + ' · ' + (session.strict ? '严格' : '建议') + session.minutes + ' 分钟'}>
      {closed.turns.length ? <Transcript turns={closed.turns} recordings={recordings} discard={retain} cite={cite} /> : <Notice>没有已填写的回答，未产生面试记录。</Notice>}
    </Card>
    {closed.turns.length > 0 && <JobCandidates turns={closed.turns} cards={cards} change={compose} />}
    {closed.turns.length > 0 && <Card title="核对回答与自评" description="逐轮对照上方原话，1 分表示无法解释，3 分表示能说明做法，5 分表示有依据并能解释取舍。">
      <div className="space-y-3">
        {dimensions.map((key, i) => <label key={key} className="block">
          <strong>{key}</strong>　{['有没有先给结论，再说明理由？', '边界、实现和失败处理是否具体？', '有没有数据、反例或比较过备选方案？'][i]}
          <select aria-label={key} className="ui-select mt-1 w-full" value={ratings[key] || ''} onChange={e => rate({ ...ratings, [key]: Number(e.target.value) })}>
            <option value="">选择自评分</option>{[1,2,3,4,5].map(n => <option key={n} value={n}>{n} 分</option>)}
          </select>
          {ratings[key] > 0 && ratings[key] <= 3 && <p className="mt-1 text-xs text-muted">{['尝试用「结论、依据、限制」三句话重答。', '举一次具体输入和一次失败，逐步解释状态变化。', '给出一个基线和可量化的成功标准。'][i]}</p>}
        </label>)}
        <input className="ui-input w-full" aria-label="待加强考点" value={weak} onChange={e => tag(e.target.value)} placeholder="可选，待加强考点用逗号分隔，最多 6 个" />
        <textarea className="ui-textarea w-full" aria-label="下一次改进" value={next} onChange={e => plan(e.target.value)} rows={3} maxLength={1000} placeholder="引用需要改进的轮次，写下次要怎样回答" />
        {!!Object.keys(recordings).length && <button className="ui-btn ui-btn-sm" onClick={() => store({})}>清除本场全部录音</button>}
        <p>将保存本场设置、上方问答、用时、自评和改进计划。录音与未采用的转写草稿不会保存。回答和指定题目中的敏感信息也会保存，请先核对。不会自动发送给模型或加入长期记忆。</p>
        <div className="flex flex-wrap items-center gap-2">
          <span>本机面试同步{access.sync ? '已开启' : '已关闭'} · 备份{access.backup ? '已开启' : '已关闭'}</span>
          <button className="ui-btn ui-btn-sm" onClick={refresh}>刷新授权</button>
        </div>
        {error && <Notice tone="error">{error}</Notice>}
        {!complete && <Notice tone="warn">请补齐所选卡片的问题和答案，或取消对应轮次的制卡选择。</Notice>}
        <button className="ui-btn ui-btn-primary" disabled={!complete || !next.trim() || !dimensions.every(key => ratings[key])} onClick={save}>{cards.length ? '确认保存复盘和 ' + cards.length + ' 张候选卡' : '确认保存至面试历史'}</button>
      </div>
    </Card>}
    <button className="ui-btn" onClick={leave}>不保存并返回</button>
  </fieldset>
}

/** Transcript 接收固定问答、各轮回放许可、清除与可选引用回调，返回按序复盘。正文始终作为纯文本展示，不访问回答中的远程资源。 */
function Transcript({ turns, recordings, discard, cite }: {
  turns: JobTurn[]; recordings: Record<number, Blob>; discard: (turn: number) => void
  cite?: (turn: number, text: string) => void
}) {
  return <ol className="space-y-3 break-words">{turns.map((t, i) => <li key={i} className="space-y-2 border-b border-hairline py-2">
    <strong>{i + 1} · {t.topic} · {jobTime(t.seconds)}</strong>
    <p className="whitespace-pre-wrap text-muted">{t.prompt}</p>
    {t.voice_only ? <p>本轮仅作语音练习，未保存录音或转写。</p> : cite ?
      <AnswerQuote turn={i + 1} answer={t.answer} cite={cite} /> : <p className="whitespace-pre-wrap">{t.answer}</p>}
    {recordings[i + 1] && <JobPlayback recording={recordings[i + 1]} turn={i + 1} discard={() => discard(i + 1)} />}
  </li>)}</ol>
}

/** AnswerQuote 接收已提交轮次、回答和引用操作，返回只读原话与摘录按钮。只允许从该轮正文截取，不从全局页面读取选区。 */
function AnswerQuote({ turn, answer, cite }: { turn: number; answer: string; cite: (turn: number, text: string) => void }) {
  const [range, select] = useState('')
  const [choosing, choose] = useState(false)
  return <div className="space-y-1">
    {choosing ? <textarea className="ui-textarea w-full" aria-label={'第 ' + turn + ' 轮原话'} readOnly rows={5} value={answer}
      onSelect={e => select(answer.slice(e.currentTarget.selectionStart, e.currentTarget.selectionEnd).trim())} /> :
      <p className="whitespace-pre-wrap">{answer}</p>}
    <div className="flex flex-wrap gap-2">
      <button className="ui-btn ui-btn-sm" onClick={() => { select(''); choose(!choosing) }}>{choosing ? '取消选取' : '选取部分原话'}</button>
      <button className="ui-btn ui-btn-sm" disabled={choosing && !range} onClick={() => cite(turn, range || answer)}>
        {choosing ? '引用选中原话' : '引用本轮回答'}到改进计划</button>
    </div>
  </div>
}
