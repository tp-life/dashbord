// 私人导师与任务中心共用同一份本机回执。核账只更新调用状态，不读取问题、回答、私有资料或重新请求模型。
import { useEffect, useState } from 'react'
import { api, Notice } from './runtime'
import { MediaBatchList } from './MediaBatchView'
import { feedbackNames } from './TutorFeedback'
import { cost } from './TutorBudget'
import { errText } from './shared'

const path = '/api/practice/tutor'
export const purposes = { coach: '提问与讲解', diagnose: '起点诊断', route: '规划目标', exercise: '生成练习' }
const callLabels = { material_compare: "书目语义比对", job_focus: "岗位材料分析", job_follow: "单轮追问", code_review: '作答点评', code_hint: '算法提示', code_answer: '算法解答', code_question: '算法提问', card_generation: '提取卡片', interview_turn: '面试追问', interview_report: '面试报告', ...purposes, ...feedbackNames, passage_coach: '来源选段讲解', passage_variation: '来源选段出题', caption_translation: '字幕翻译', speech: '选段转写', job_speech: '面试转写', english_speech: '英语转写' }
const states = { local: '本机处理完成', unknown: '等待回执或费用待核对', done: '已收到', invalid: '内容未通过校验', discarded: '已停止或丢弃', skipped: '未发送',
  done_free: '已收到 · 已核对未计费', done_charged: '已收到 · 已核对计费',
  invalid_free: '校验失败 · 已核对未计费', invalid_charged: '校验失败 · 已核对计费',
  unknown_free: '回执未知 · 已核对未计费', unknown_charged: '回执未知 · 已核对计费',
  discarded_free: '已丢弃 · 已核对未计费', discarded_charged: '已丢弃 · 已核对计费' }
export type Route = { base_model?: string; site: string; model: string; provider: string; proxy: boolean }
type Call = { micros: number; reserved: number; running?: boolean; id: string; provider: string; model: string; started: number; purpose: keyof typeof callLabels; state: keyof typeof states; duration: number; input_tokens: number; output_tokens: number }
type Usage = { calls: number; input: number; output: number; missing: number }
export type Info = { scope?: string; route: Route | null; calls: Call[]; totals: { today: Usage; month: Usage } }

/** CallList 接收本机用量及流水、待核对筛选状态和刷新回调。返回账单核对控件，更新失败时保留记录，不触发外部请求。 */
export function CallList({ info, pending, filter, refresh }: { info: Info; pending: boolean; filter: (v: boolean) => void; refresh: () => void }) {
  const [selected, setSelected] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  /** stop 接收已显示为运行中的操作号，返回停止任务。只有本人尚未完成的操作可取消，保留已发生用量，失败不重发。 */
  async function stop(id: string) {
    if (busy) return
    setBusy(true); setError('')
    try {
      await api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id }), timeoutMs: 8000 })
      setSelected('')
      refresh()
    } catch (e) { setError(errText(e, '未能确认停止，请核对用量')) }
    finally { setBusy(false) }
  }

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
      <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={refresh}>刷新调用状态</button>
      <span className="text-xs text-muted">{pending ? '待核对' : '最近调用'} · 最多显示 20 条</span>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {!info.calls.length && <p>暂无记录</p>}
    {info.calls.map(c => <div className="space-y-1 border-t border-hairline py-2" key={c.id}>
      <div className="flex flex-wrap justify-between gap-2"><span>{callLabels[c.purpose]} · {c.provider} / {c.model}</span><span>{c.running ? '调用中' : states[c.state]}</span></div>
      <div className="text-xs text-muted">{new Date(c.started * 1000).toLocaleString()} · {c.duration} ms · {(c.purpose === 'speech' || c.purpose === 'job_speech' || c.purpose === 'english_speech') ? '按次转写' : c.input_tokens || c.output_tokens ? '输入 ' + (c.input_tokens || '未知') + ' / 输出 ' + (c.output_tokens || '未知') + ' tokens' : '用量未提供'} · {c.state === 'local' ? '本机不计费' : c.state.endsWith('_free') || c.state === 'skipped' ? '不占额度' : cost(c.micros)} · {c.id.slice(0, 8)}</div>
      {c.running && <div className="flex flex-wrap items-center gap-2">
        <span>{c.reserved > 0 ? `已预留 ${c.reserved} tokens，` : ''}停止后仍可能计费。</span>
        {selected === 'stop:' + c.id ? <>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void stop(c.id)}>确认停止调用</button>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setSelected('')}>保持运行</button>
        </> : <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setSelected('stop:' + c.id)}>停止调用</button>}
      </div>}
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

/** TutorTasks 无参数，返回按需展开的调用与费用清单。只在已知有在途调用时短暂轮询本机状态，失败等待手动刷新，无模型请求。 */
export function TutorTasks() {
  const [shown, show] = useState(false)
  const [pending, filter] = useState(true)
  const [revision, refresh] = useState(0)
  const [info, display] = useState<Info>()
  const [error, report] = useState('')

  useEffect(() => {
    if (!shown) return
    const controller = new AbortController()
    let timer: number | undefined
    /** read 无参数，异步读取本人调用。仅上一轮结束后再安排下一次，切换筛选、关闭或离开时放弃旧响应。 */
    async function read() {
      try {
        const result = await api<Info>(pending ? path + '?pending=1' : path, { signal: controller.signal, cache: 'no-store' })
        if (controller.signal.aborted) return
        display(result); report('')
        if (result.calls.some(c => c.running)) timer = window.setTimeout(read, 2500)
      } catch (e) {
        if (!controller.signal.aborted) report(errText(e, '无法核对本机调用'))
      }
    }
    void read()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [shown, pending, revision])

  /** reload 无参数，发起新的本机快照读取，无返回值。上次记录可在同一筛选下保持展开，错误由读取流程提示。 */
  function reload() { refresh(n => n + 1) }

  return <section className="mt-3 space-y-2 text-sm">
    <button type="button" className="ui-btn ui-btn-sm" aria-expanded={shown}
      onClick={() => { show(!shown); display(undefined); report('') }}>{shown ? '收起导师任务' : '查看导师任务与费用'}</button>
    {shown && <>
      <p className="text-muted">本机可停止在途调用。中断或重启后请先核对账单，系统不会自动重发。</p>
      {error && <Notice tone="warn">{error} <button type="button" className="underline" onClick={reload}>刷新</button></Notice>}
      {info?.scope && <MediaBatchList scope={info.scope} />}
      {info?.scope && <TutorQueue key={info.scope} scope={info.scope} revision={revision} />}
      {info ? <CallList info={info} pending={pending} filter={value => { display(undefined); filter(value) }} refresh={reload} />
        : !error && <p>正在核对调用状态…</p>}
    </>}
  </section>
}

const queueStates = { queued: '排队中', running: '正在请求', paused: '已暂停，继续前请核对并发和额度', ready: '等待核对结果', review: '请核对授权和费用，未自动重试', expired: '许可失效，仅保留账单', cancelled: '已取消' }
type Job = { id: string; state: keyof typeof queueStates; purpose: keyof typeof purposes; priority: boolean; micros: number; receipt?: keyof typeof states; expires: number }

/** TutorQueue 接收工作区标识与刷新序号，返回本机控制和结果面板。列表只轮询元数据，原文结果须手动领取，遇错不重发。 */
export function TutorQueue({ scope, revision }: { scope: string; revision: number }) {
  const [jobs, list] = useState<Job[]>([])
  const [error, report] = useState('')
  const [version, refresh] = useState(0)
  const [busy, wait] = useState(false)
  const [result, show] = useState<{ id: string; text: string }>()
  // 页面隐藏即清除已读结果，避免后台暂停轮询后跨身份显示旧草稿。
  useEffect(() => {
    const hide = () => { if (document.hidden) show(undefined) }
    document.addEventListener('visibilitychange', hide)
    return () => document.removeEventListener('visibilitychange', hide)
  }, [])
  useEffect(() => {
    const ctl = new AbortController()
    let timer: number | undefined
    /** read 无参数，异步获取任务状态。离开工作区时停止轮询，网络失败交给手动刷新。 */
    async function read() {
      try {
        const rows = await api<Job[]>(path + '/queue', { cache: 'no-store', signal: ctl.signal, headers: { 'X-Practice-Scope': scope } })
        if (ctl.signal.aborted) return
        list(rows)
        show(old => rows.some(j => j.id === old?.id && j.state === 'ready') ? old : undefined)
        if (rows.some(j => ['queued','running','ready','paused'].includes(j.state))) timer = window.setTimeout(read, 3000)
      } catch (e) { if (!ctl.signal.aborted) { show(undefined); report(errText(e, '请刷新后台任务')) } }
    }
    void read()
    return () => { ctl.abort(); window.clearTimeout(timer) }
  }, [scope, version, revision])

  /** act 接收动作 action 与操作号 id（string），异步控制单笔任务。失败时保持原检查点，禁止用另一个编号重发。 */
  async function act(action: string, id: string) {
    wait(true); report(''); show(undefined)
    try {
      const data = await api<{ reply?: { answer: string; basis: string; inference: string; next: string } }>(path + '/queue', {
        method: 'POST', cache: 'no-store', headers: { 'X-Practice-Scope': scope }, body: JSON.stringify({ action, id }),
      })
      if (action === 'result' && !document.hidden) show({ id, text: data.reply ? Object.values(data.reply).filter(Boolean).join('\n\n') : JSON.stringify(data, null, 2) })
    } catch (e) { report(errText(e, '操作未确认，请核对用量')) }
    finally { wait(false); refresh(v => v + 1) }
  }
  if (!jobs.length && !error) return null
  return <details className="space-y-2 text-sm" open>
    <summary>后台导师任务 · {jobs.filter(j => j.receipt?.startsWith('done')).length} / {jobs.length} 已收到回执</summary>
    <p>按次执行。取消可丢弃结果，已发送的请求可能计费。许可过期或服务重启后不再提供结果。</p>
    {error && <Notice tone="warn">{error}</Notice>}
    <button className="ui-btn ui-btn-sm" onClick={() => { report(''); refresh(v => v + 1) }}>刷新任务</button>
    {jobs.map(j => <fieldset disabled={busy} key={j.id} className="space-y-1 border-t border-hairline py-2">
      <p>{purposes[j.purpose]} · {j.id.slice(0, 8)} · {queueStates[j.state]} · {cost(j.micros)} · {j.receipt ? states[j.receipt] : '无调用记录'}</p>
      <div className="flex flex-wrap gap-2">
        {['queued','paused'].includes(j.state) && <>
          <button className="ui-btn ui-btn-sm" onClick={() => act(j.state === 'queued' ? 'pause' : 'resume', j.id)}>{j.state === 'queued' ? '暂停' : '继续'}</button>
          <button className="ui-btn ui-btn-sm" onClick={() => act('priority', j.id)}>{j.priority ? '恢复普通优先级' : '优先处理'}</button>
        </>}
        {j.state === 'ready' && <button className="ui-btn ui-btn-sm" onClick={() => act('result', j.id)}>核对草稿 · {new Date(j.expires * 1000).toLocaleTimeString()} 前可看</button>}
        {['queued','paused','ready','running'].includes(j.state) && <button className="ui-btn ui-btn-sm" onClick={() => act('cancel', j.id)}>取消并丢弃</button>}
      </div>
      {result?.id === j.id && <textarea className="ui-textarea w-full" readOnly rows={8} aria-label="待核对草稿" value={result.text} />}
    </fieldset>)}
  </details>
}
