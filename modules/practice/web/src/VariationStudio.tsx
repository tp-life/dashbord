/** 从已交卷题目、阅读选段或本人选定的考察点制作递进变式。未确认的题面、试答和解析只在本页内存中，退出即丢弃，不进入备份与同步。 */
import type { ExercisePassage } from './PassageTutor'
import type { PublicationWorkspace, TopicSource } from './useVariationPublication'
import type { Attribution } from './api'
import { useState } from 'react'
import { ExerciseEditor, ResponseInput, kinds, type Question, type ReadingLines, type Save } from './ExerciseFields'
import { TutorFeedback, type VariationPlan } from './TutorFeedback'
import { Field } from './runtime'

const steps = ['数据', '边界', '场景', '组合']
const tips = ['替换输入，保留原有解法', '改变极端条件，检查成立范围', '把同一原理放进真实问题', '加入第二个知识点，说明两者如何配合']
type Source = { attribution: Attribution; id: string; cause_head: string; question: Question; cause?: string }
/** 仅在本页暂存的出题范围。设备身份用于核验，节选只送给主动打开的预览控件，两者均不进入题目。 */
export type ReadingSeed = { reading: ReadingLines; id: string; heads: string[]; text: string; workspace: PublicationWorkspace }
export type TopicSeed = { passage?: ExercisePassage; topic: TopicSource; text: string; workspace: PublicationWorkspace }
type Draft = Omit<Question, 'version' | 'id' | 'variation'>

/** Trial 接收临时题 q 和正式写入函数 save，返回独立的试答与发布区域。试答只供核对，参考答案不参与正式评分。 */
function Trial({ q: initial, save }: { q: Question; save: Save }) {
  const [q, replace] = useState(initial)
  const [answer, setAnswer] = useState('')
  const [show, setShow] = useState(false)
  const [edit, setEdit] = useState(false)
  const [saved, setSaved] = useState('')
  if (saved) return <p className="py-2 text-muted">{q.variation?.step}变式已发布 · 回到训练列表即可组卷</p>
  if (edit) return <ExerciseEditor q={q} save={save}
    tryDraft={revision => { replace(revision); setAnswer(''); setShow(false); setEdit(false) }} close={id => { if (id) setSaved(id); setEdit(false) }} />
  return <div className="space-y-2 border-t border-hairline py-3">
    <strong>{q.variation?.step}变式 · {kinds[q.kind]} · {q.variation?.minutes} 分钟</strong>
    <p className="whitespace-pre-wrap">{q.prompt}</p>
    <fieldset disabled={show} className="min-w-0"><ResponseInput q={q} value={answer} change={setAnswer} /></fieldset>
    {show && <p className="whitespace-pre-wrap">参考答案 · {q.key}{'\n'}验证依据 · {q.reason}</p>}
    <div className="flex flex-wrap gap-2">
      {show ? <button className="ui-btn ui-btn-sm" onClick={() => { setAnswer(''); setShow(false) }}>重新试做</button> :
        <button className="ui-btn ui-btn-sm" disabled={!answer.trim()} onClick={() => setShow(true)}>核对试答</button>}
      <button className="ui-btn ui-btn-sm" onClick={() => setEdit(true)}>编辑并核对发布</button>
    </div>
  </div>
}

/** VariationStudio 接收已交卷题目、阅读选段或考察点来源、发布函数和关闭回调，返回手动制题或授权生成的编辑区。父级按来源版本重建，旧许可不能用于新错因。 */
export function VariationStudio({ source, save, close }: { source: Source | ReadingSeed | TopicSeed; save: Save; close: () => void }) {
  const q = 'question' in source ? source.question : undefined
  const topic = 'topic' in source ? source.topic : undefined
  const reading = 'reading' in source ? source.reading : undefined
  const local = 'topic' in source ? source.topic : 'reading' in source
    ? { kind: 'reading' as const, id: source.id, heads: source.heads, reading }
    : { kind: 'variation' as const, id: source.id, heads: source.attribution.heads }
  const excerpt = 'text' in source ? source.text : ['题面 · ' + source.question.prompt, source.question.options?.join(' / '),
    source.cause && '已确认错因 · ' + source.attribution.kinds.join('、')].filter(Boolean).join('\n')
  const [plan, setPlan] = useState<VariationPlan>({ step: steps[0], count: 1, difficulty: '进阶', minutes: 5, kind: q?.kind ?? 'short' })
  const [manual, setManual] = useState(false)
  const [batch, setBatch] = useState<Question[]>([])
  const index = steps.indexOf(plan.step)
  const valid = Number.isInteger(plan.minutes) && plan.minutes >= 1 && plan.minutes <= 60
  /** draft 接收本地或模型题面及其顺序，返回带本机来源的未发布题。层次和难度只能来自用户设置，模型无法指定标识或修改原题。 */
  function draft(item: Draft, offset: number): Question {
    // 独立变式从草稿阶段就不绑定私人编号，防止后续试答、编辑或再次出题复制来源。
    const link = topic ? { detached: true as const }
      : { reading, origin: local.id, head: 'cause_head' in source ? source.cause_head : local.heads[0], merge_heads: local.heads.slice(1) }
    return { ...item, version: 0, id: '', variation: { ...link,
      step: steps[index + offset], difficulty: plan.difficulty, minutes: plan.minutes } }
  }
  return <section className="@container min-w-0 space-y-3 break-words rounded-xl border border-hairline p-3 text-sm">
    <div className="flex items-center justify-between"><strong>{q ? '从第 ' + q.version + ' 版出变式' : topic ? '围绕考察点出变式' : '从资料出变式'}</strong>
      <button className="ui-btn ui-btn-sm" onClick={close}>关闭变式编辑</button></div>
    <p className="text-xs text-muted">临时试做不留记录，离开即丢弃草稿。发布前请核对答案和依据。已看过答案的首练计为辅助，之后可独立复测。</p>
    {manual ? <ExerciseEditor q={draft({ kind: plan.kind, prompt: '' }, 0)} save={save}
      tryDraft={item => { setManual(false); setBatch([item]) }}
      close={id => { if (id) close(); else setManual(false) }} /> : batch.length ? <>
      {batch.map(item => <Trial key={item.variation!.step} q={item} save={save} />)}
      <button className="ui-btn ui-btn-sm" onClick={() => setBatch([])}>丢弃未发布题并重新设置</button>
    </> : <>
      <div className="grid gap-2 @min-[28rem]:grid-cols-2 @min-[46rem]:grid-cols-3">
        <Field label="起始层次"><select className="ui-select w-full" value={plan.step}
          onChange={e => setPlan({ ...plan, step: e.target.value, count: Math.min(plan.count, steps.length - steps.indexOf(e.target.value)) })}>
          {steps.map(step => <option key={step}>{step}</option>)}</select></Field>
        {!reading?.clip && <Field label="导师出题数量"><select className="ui-select w-full" value={plan.count} onChange={e => setPlan({ ...plan, count: Number(e.target.value) })}>
          {steps.slice(index).map((step, i) => <option key={step} value={i + 1}>{i + 1} 题 · 至{step}</option>)}</select></Field>}
        <Field label="变式题型"><select className="ui-select w-full" value={plan.kind} onChange={e => setPlan({ ...plan, kind: e.target.value as Question['kind'] })}>
          {Object.entries(kinds).map(([id, label]) => <option key={id} value={id}>{label}</option>)}</select></Field>
        <Field label="难度"><select className="ui-select w-full" value={plan.difficulty} onChange={e => setPlan({ ...plan, difficulty: e.target.value })}>
          {['基础', '进阶', '挑战'].map(v => <option key={v}>{v}</option>)}</select></Field>
        <Field label="每题建议分钟数"><input type="number" className="ui-input" min={1} max={60} value={plan.minutes || ''} onChange={e => setPlan({ ...plan, minutes: Number(e.target.value) })} /></Field>
      </div>
      <p className="text-muted">{valid ? tips.slice(index, index + plan.count).join(' → ') : '请输入 1 至 60 的整数分钟数'}</p>
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" disabled={!valid} onClick={() => setManual(true)}>手写一道{plan.step}变式</button>
        {/* 媒体文件只授权本机播放。即使已有全局导师设置，也不把本机轨道交给出题服务。 */}
        {valid && !reading?.clip && <TutorFeedback passage={'topic' in source ? source.passage : undefined} variants={plan} source={local}
          workspace={'workspace' in source ? source.workspace : undefined} excerpt={excerpt}
          accept={items => setBatch(items.map(draft))} />}
      </div>
    </>}
  </section>
}
