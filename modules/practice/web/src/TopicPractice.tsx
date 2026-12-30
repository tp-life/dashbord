/** 从单个路线步骤、已结束面试的弱项或自定义考察范围出题。离开页面即清除私人来源，普通题库只接收逐题核对过的内容。 */
import { useEffect, useRef, useState } from 'react'
import { api, Notice } from './runtime'
import { errText } from './shared'
import { VariationStudio, type TopicSeed } from './VariationStudio'
import { useVariationPublication, type PublicationWorkspace, type TopicSource } from './useVariationPublication'

type WeakRange = { scope: string; points: { head: string; tags: string[] } }
/** 路线选题只接收渲染选择器所需字段，不携带验收条件、步骤出处、关联成绩或其他目标。 */
type GoalRange = { id: string; version: string; steps: { id: string; title: string; concept: string }[] }
type Props = { goal?: GoalRange; workspace: PublicationWorkspace; close: () => void; saved: (id: string) => void; interview?: { id: string; range: WeakRange } }

/** TopicPractice 接收当前身份、退出回调、成功通知与可选的复盘或目标范围，返回一次选题和编辑流程。
 * 不自动选择或拼接标签。新选题重建整个编辑器，避免上一轮临时试答与导师授权沿用；校验失败保留本人输入。
 */
export function TopicPractice({ workspace, close, saved, interview, goal }: Props) {
  const [position, choose] = useState(0)
  const [text, edit] = useState('')
  const [seed, prepare] = useState<TopicSeed>()
  const { save, busy, error } = useVariationPublication(workspace, !!seed, seed?.topic, saved)
  const step = goal?.steps[position - 1]
  const valid = (!goal || !!step) && (!interview || position !== 0) && !!text.trim() && Array.from(text).length <= 4000

  /** begin 无参数，把当前单一位置和可编辑考察点固定在本页，无返回值。空标签、选择失效或内容超长时不进入编辑。 */
  function begin() {
    if (!valid) return
    const topic: TopicSource = goal && step
      ? { kind: 'goal_step', id: goal.id, heads: [goal.version], goal_node: step.id }
      : interview
        ? { kind: 'interview_weak', id: interview.id, heads: [interview.range.points.head], weak_point: position > 0 ? position : undefined, self_topic: position === -1 || undefined }
        : { kind: 'topic', id: '', heads: [] }
    prepare({ topic, text: text.trim(), workspace })
  }

  return <fieldset className="min-w-0 space-y-3 rounded-xl border border-hairline bg-surface p-3 text-sm" disabled={busy}>
    {seed ? <>
      <p className="whitespace-pre-wrap break-words">本次考察点 · {seed.text}</p>
      <p className="text-xs text-muted">临时题仅供本人试做。发布的题目独立保存，随普通学习数据同步与备份。{interview && '不保存面试关联，删除面试不会删除已发布题目。'}{goal && '不保存路线关联，也不会自动完成步骤。'}</p>
      <VariationStudio source={seed} save={save} close={close} />
      {error && <Notice tone="error">{error}</Notice>}
    </> : <>
      {goal && <label className="block">路线步骤
        <select className="ui-select block w-full" aria-label="选择出题步骤" value={position} onChange={event => {
          const n = Number(event.target.value)
          const selected = goal.steps[n - 1]
          choose(n)
          edit(selected ? [selected.title, selected.concept].filter(Boolean).join(' · ') : '')
        }}>
          <option value={0}>请选择一个步骤</option>
          {goal.steps.map((item, i) => <option key={item.id} value={i + 1}>{i + 1}. {item.title}{item.concept && ' · ' + item.concept}</option>)}
        </select>
        <span className="text-xs text-muted">仅带入所选步骤的标题和知识点，可在下方改写。已跳过的步骤不参与出题。</span>
      </label>}
      {interview && <label className="block">复盘薄弱项
        <select className="ui-select block w-full" aria-label="选择复盘薄弱项" value={position} onChange={event => {
          const n = Number(event.target.value)
          choose(n)
          edit(interview.range.points.tags[n - 1]?.trim() ?? '')
        }}>
          <option value={0}>请选择一项</option>
          <option value={-1}>手填本次薄弱项</option>
          {interview.range.points.tags.map((tag, i) => tag.trim() && <option key={i} value={i + 1}>{tag}</option>)}
        </select>
      </label>}
      <label className="block">考察点与约束
        <textarea className="ui-textarea mt-1 w-full" aria-label="考察点与约束" rows={3} value={text} disabled={!!(goal || interview) && !position}
          placeholder="例如，缓冲通道关闭后的读取顺序，覆盖空队列和非空队列" onChange={event => edit(event.target.value)} />
      </label>
      <p className="text-xs text-muted">最多 4000 字。请移除姓名、公司和私有项目细节。准备出题只在本页操作，导师外发与正式发布分别确认。</p>
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-primary" disabled={!valid} onClick={begin}>准备出题</button>
        <button className="ui-btn" onClick={close}>取消出题</button>
      </div>
    </>}
  </fieldset>
}

/** InterviewPractice 接收已完成面试编号 id，返回主动加载的弱项选择器。身份失效、窗口卸载时取消加载并清除私人输入。
 * 只从最新复盘投影读取标签，避免在服务端记录被删除后信任缓存的面试报告。网络失败由本人手动重试。
 */
export function InterviewPractice({ id }: { id: string }) {
  const [range, show] = useState<WeakRange>()
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const [count, published] = useState(0)
  const pending = useRef<AbortController | undefined>(undefined)

  /** lock 无参数，作废旧授权和正在读取的标签，清除界面，无返回值或外部错误。 */
  function lock() {
    pending.current?.abort()
    pending.current = undefined
    show(undefined); wait(false); report('请重新核对面试记录和工作区。')
  }
  useEffect(() => {
    window.addEventListener('dashbord:logout', lock)
    return () => { window.removeEventListener('dashbord:logout', lock); pending.current?.abort() }
  }, [])

  /** load 无参数，异步读取本次单选范围，无返回值。避免双击重复请求，撤权后晚到的响应不能恢复旧面板。 */
  async function load() {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    wait(true); report('')
    try {
      const data = await api<WeakRange>('/api/practice/interviews/' + encodeURIComponent(id) + '/weaknesses', { cache: 'no-store', signal: controller.signal })
      if (!controller.signal.aborted) show(data)
    } catch (e) {
      if (!controller.signal.aborted) report(errText(e, '暂时无法读取薄弱项。'))
    } finally {
      if (pending.current === controller) { pending.current = undefined; wait(false) }
    }
  }

  return <div className="min-w-0 space-y-2">
    {count > 0 && <p role="status" className="text-sm">已发布 {count} 道独立变式。<a className="underline" href="#practice/training">去训练组卷</a></p>}
    {range ? <TopicPractice workspace={{ scope: range.scope, lock }} interview={{ id, range }} close={() => show(undefined)} saved={() => published(n => n + 1)} />
      : <button className="ui-btn ui-btn-sm" disabled={busy} onClick={load}>{busy ? '核对复盘中…' : '从薄弱项出题'}</button>}
    {error && <Notice tone="error">{error}</Notice>}
  </div>
}

/** GoalPractice 接收当前工作区 workspace 和已有目标的单一版本 goal，返回可展开的路线出题入口。
 * 父级按工作区和目标版本重建。撤权或并发更新即清除编辑器和导师许可，网络错误由原编辑器保留并展示。
 */
export function GoalPractice({ workspace, goal }: { workspace: PublicationWorkspace; goal: GoalRange }) {
  const [open, toggle] = useState(false)
  const [count, published] = useState(0)
  return <div className="min-w-0 space-y-2">
    {count > 0 && <p role="status" className="text-sm">已发布 {count} 道独立变式。<a className="underline" href="#practice/training">去训练组卷</a></p>}
    {open ? <TopicPractice workspace={workspace} goal={goal} close={() => toggle(false)} saved={() => published(n => n + 1)} />
      : <button className="ui-btn ui-btn-sm" onClick={() => toggle(true)}>从路线步骤出题</button>}
  </div>
}
