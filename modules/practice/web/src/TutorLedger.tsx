// 私人导师与任务中心共用同一份本机回执。核账只更新调用状态，不读取问题、回答、私有资料或重新请求模型。
import { useEffect, useState } from 'react'
import { api, Notice } from './runtime'
import { feedbackNames } from './TutorFeedback'
import { cost } from './TutorBudget'
import { errText } from './shared'

const path = '/api/practice/tutor'
export const purposes = { coach: '提问与讲解', diagnose: '起点诊断', route: '规划目标', exercise: '生成练习' }
const callLabels = { ...purposes, ...feedbackNames, passage_coach: '划线讲解', caption_translation: '字幕翻译', speech: '选段转写', job_speech: '面试转写', english_speech: '英语转写' }
const states = { unknown: '等待回执或费用待核对', done: '已收到', invalid: '内容未通过校验', discarded: '已停止或丢弃', skipped: '未发送',
  done_free: '已收到 · 已核对未计费', done_charged: '已收到 · 已核对计费',
  invalid_free: '校验失败 · 已核对未计费', invalid_charged: '校验失败 · 已核对计费',
  unknown_free: '回执未知 · 已核对未计费', unknown_charged: '回执未知 · 已核对计费',
  discarded_free: '已丢弃 · 已核对未计费', discarded_charged: '已丢弃 · 已核对计费' }
export type Route = { site: string; model: string; provider: string; proxy: boolean }
type Call = { micros: number; reserved: number; running?: boolean; id: string; provider: string; model: string; started: number; purpose: keyof typeof callLabels; state: keyof typeof states; duration: number; input_tokens: number; output_tokens: number }
type Usage = { calls: number; input: number; output: number; missing: number }
export type Info = { route: Route | null; calls: Call[]; totals: { today: Usage; month: Usage } }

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
      <div className="text-xs text-muted">{new Date(c.started * 1000).toLocaleString()} · {c.duration} ms · {(c.purpose === 'speech' || c.purpose === 'job_speech' || c.purpose === 'english_speech') ? '按次转写' : c.input_tokens || c.output_tokens ? '输入 ' + (c.input_tokens || '未知') + ' / 输出 ' + (c.output_tokens || '未知') + ' tokens' : '用量未提供'} · {c.state.endsWith('_free') || c.state === 'skipped' ? '不占额度' : cost(c.micros)} · {c.id.slice(0, 8)}</div>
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
      {info ? <CallList info={info} pending={pending} filter={value => { display(undefined); filter(value) }} refresh={reload} />
        : !error && <p>正在核对调用状态…</p>}
    </>}
  </section>
}
