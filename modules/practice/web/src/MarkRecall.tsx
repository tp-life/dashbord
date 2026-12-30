/** 原件划线的临时自测。来源只授权单次显示，练习在页面内生成。选文、输入和结果均不送模型、不进题库、同步或备份。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import type { Source } from './materials'

type Gap = { before: string; answer: string; after: string }
type Trial = { gap: Gap; typed: string; revealed: boolean }
type Props = { scope: string; source: Source; close: () => void }

/** blanks 接收授权片段字符串，返回不重复的候选填空题。按词界定位原文，不切分组合字符。不支持分词时仍能整段复述。 */
function blanks(text: string): Gap[] {
  const found = new Set<string>()
  const result: Gap[] = []
  if (typeof Intl.Segmenter !== 'function') return result
  for (const { segment, index, isWordLike } of new Intl.Segmenter('zh-CN',{ granularity:'word' }).segment(text)) {
    // 过滤单字、重复词和超长链接。若相同答案在别处可见，挖空会直接泄题，跳过该候选。
    const word = segment.toLowerCase()
    const size = Array.from(word).length
    if (!isWordLike || size < 2 || size > 36 || found.has(word)) continue
    found.add(word)
    const before = text.slice(0,index)
    const after = text.slice(index + segment.length)
    if (!before.trim() && !after.trim() || before.toLowerCase().includes(word) || after.toLowerCase().includes(word)) continue
    result.push({ before, answer:segment, after })
  }
  return result
}

/** RecallSheet 接收已核验的短文本字符串，返回填空、复述和自查控件。无外部调用，未作答不显示答案，切换题型会清除本次输入。 */
function RecallSheet({ text }: { text: string }) {
  const [gaps] = useState(() => blanks(text))
  const [trial, setTrial] = useState<Trial>()
  const [index, select] = useState(0)
  const [results, record] = useState<boolean[]>([])
  const correct = results.filter(Boolean).length
  const recall = trial && !trial.gap.before && !trial.gap.after

  /** start 接收候选缺口 Gap，启动本次独立作答，无返回值和异常。题干不保留预览区域，避免读屏时提前揭示答案。 */
  function start(gap: Gap) { setTrial({ gap, typed:'', revealed:false }) }

  /** next 接收本次自查结果布尔值，累计临时统计并继续下一道填空或返回预览。复述由本人对照，不使用字符串相等替代语义判断。 */
  function next(ok: boolean) {
    record(previous => [...previous,ok])
    if (!recall && index + 1 < gaps.length) {
      select(index+1)
      start(gaps[index+1])
    } else {
      setTrial(undefined)
      select(0)
    }
  }

  return <div className="min-w-0 space-y-3 text-sm">
    {!!results.length && <p role="status">本次自查 · 想起 {correct} 次 · 仍需练习 {results.length-correct} 次</p>}
    {!trial ? <>
      <p className="max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-hairline p-3">{text}</p>
      {!!gaps.length && <label className="block">选择填空起点
        <select className="ui-select mt-1 w-full" value={index} onChange={e => select(Number(e.target.value))}>
          {gaps.map(({ answer },i) => <option key={i} value={i}>{i+1} · {answer}</option>)}
        </select>
      </label>}
      <div className="flex flex-wrap gap-2">
        {!!gaps.length && <button type="button" className="ui-btn ui-btn-primary" onClick={() => start(gaps[index])}>开始填空 · {gaps.length-index} 题</button>}
        <button type="button" className="ui-btn" onClick={() => start({ before:'',answer:text,after:'' })}>隐藏划线并复述</button>
      </div>
    </> : <>
      <p className="whitespace-pre-wrap break-words rounded-lg border border-hairline p-3">{recall ? '请用自己的话复述刚才的划线内容。' :
        <>{trial.gap.before}<strong className="text-primary">［填空］</strong>{trial.gap.after}</>}</p>
      <textarea className="ui-textarea w-full" rows={recall ? 4 : 2} autoComplete="off" spellCheck={false}
        aria-label="本次自测回答" maxLength={2000} readOnly={trial.revealed} value={trial.typed}
        onChange={e => setTrial({ ...trial,typed:e.target.value })} />
      {trial.revealed ? <>
        <p className="whitespace-pre-wrap break-words">原文对照 · {trial.gap.answer}</p>
        {!recall && <p>{trial.typed.trim() === trial.gap.answer ? '与原文一致' : '用词与原文不同，请自行判断含义是否一致。'}</p>}
        <div className="flex flex-wrap gap-2">
          <button type="button" className="ui-btn" onClick={() => next(false)}>仍需练习</button>
          <button type="button" className="ui-btn ui-btn-primary" onClick={() => next(true)}>已想起</button>
        </div>
      </> : <button type="button" className="ui-btn ui-btn-primary" disabled={!trial.typed.trim()} onClick={() => setTrial({ ...trial,revealed:true })}>对照划线</button>}
      <button type="button" className="ui-btn ml-2" onClick={() => setTrial(undefined)}>返回选题</button>
    </>}
  </div>
}

/** MarkRecall 接收工作区、已登记的原件定位及关闭回调，返回单次授权和本地练习窗口。拒权、换版、空标记或断网时不沿用旧内容。 */
export function MarkRecall({ scope, source, close }: Props) {
  const [text, display] = useState('')
  const [busy, wait] = useState(false)
  const [error, report] = useState('')
  const pending = useRef<AbortController | null>(null)
  useEffect(() => {
    /** hide 无参数，标签隐藏或即将离开时撤销读取并卸载临时题。无返回值或网络重试。 */
    function hide() {
      if (document.hidden) { pending.current?.abort(); close() }
    }
    document.addEventListener('visibilitychange',hide)
    return () => {
      pending.current?.abort()
      document.removeEventListener('visibilitychange',hide)
    }
  }, [scope, source.mark, source.stamp, close])

  /** read 无参数，只在本人授权时异步请求一次选文。请求按资料指纹核对，失败只返回通用原因，无自动降级和重试。 */
  async function read() {
    if (busy || !scope || !source.stamp) return
    const controller = new AbortController()
    pending.current = controller
    wait(true); report('')
    try {
      const result = await api<{ excerpt:string }>('/api/practice/materials/original',{
        method:'POST', headers:{'X-Practice-Scope':scope}, signal:controller.signal, cache:'no-store',
        body:JSON.stringify({ action:'recall',format:source.format,mark:source.mark,stamp:source.stamp }),
      })
      if (!controller.signal.aborted && !document.hidden) display(result.excerpt)
    } catch (reason) {
      if (!controller.signal.aborted) report(errText(reason,'暂时无法预览这条划线。'))
    } finally { if (pending.current === controller) wait(false) }
  }
  return <Dialog open title="划线自测" onClose={close}>
    <div className="space-y-3 text-sm">
      <p className="text-muted">仅读取这一条划线，最多 500 字。题目和作答只在当前页使用，不发给模型，不记录成绩。关闭或切到后台后清空。</p>
      {text ? <RecallSheet text={text} /> : <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void read()}>
        {busy ? '正在核对版本…' : '允许本次预览并在本机自测'}</button>}
      {error && <Notice tone="warn">{error}</Notice>}
      <button type="button" className="ui-btn" onClick={close}>结束并清空</button>
    </div>
  </Dialog>
}
