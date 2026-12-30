/** 学习目标初始化只在用户主动打开时展示。引导步骤和示例在页面内生成，确认时由目标编辑器统一保存修订。 */
import { useState } from 'react'
import { GoalDiagnosis } from './GoalDiagnosis'
import { Card, Field } from './runtime'
import { newID } from './shared'
import { focusNames, type Focus } from './study'
import type { Edit, Step } from './GoalsView'

export const templates = {
  go: { concepts: ['goroutine 生命周期', 'Channel 关闭规则', '互斥锁', '协程池'], title: '掌握 Go 并发', subject: 'Go 编程', criteria: '独立实现协程池并通过取消和关闭测试\n解释如何避免数据竞争', steps: ['梳理 goroutine 生命周期', '练习 Channel 关闭规则', '用互斥锁保护共享状态', '实现可取消的协程池'] },
  english: { concepts: ['汇报词汇', '听读理解', '进度表述', '临场问答'], title: '完成一次英语工作汇报', subject: '英语', criteria: '脱稿介绍项目进度三分钟\n回答两个临场问题', steps: ['整理汇报词汇', '听读一段项目汇报', '脱稿复述进度', '模拟现场问答'] },
}

/** newStep 接收标题和可选前置标识（字符串），返回独立节点。随机源不可用时浏览器抛出异常。 */
export function newStep(title = '', previous?: string): Step {
  return { id: newID(), title, minutes: 15, requires: previous ? [previous] : [], concept: '', source: '' }
}

/** createEdit 接收可选模板名，返回可预览草案。每次复制重建节点身份，不复用成绩或私有引用。 */
export function createEdit(template?: keyof typeof templates): Edit {
  const model = template && templates[template]
  const id = newID()
  const nodes: Step[] = []
  // 模板共享文字，复制时重新分配知识点身份。只有用户明确选用已有知识点才会共享证据。
  for (const title of model?.steps || ['']) {
    const step = newStep(title, nodes.at(-1)?.id)
    if (model) { step.concept = model.concepts[nodes.length]; step.concept_id = newID() }
    nodes.push(step)
  }
  return { id, operation: id, version: '', goal: {
    title: model?.title || '', subject: model?.subject || '', deadline: '', minutes: 45, criteria: model?.criteria || '',
    accepted: [], assessment: '', status: 'active', template: template || '', nodes,
  } }
}

/** GoalStart 接收可选工作区标识字符串 scope、刷新序号 rev 和交付草案的回调 proceed，返回可逐步退出的学习引导。退出和预览均不请求模型或保存用户输入。 */
export function GoalStart({ scope, rev, proceed }: { scope?: string; rev: number; proceed: (value: Edit) => void }) {
  const [step, setStep] = useState(0)
  const [topic, setTopic] = useState<keyof typeof templates | 'custom'>('go')
  const [subject, setSubject] = useState('')
  const [assessment, setAssessment] = useState('')
  const [minutes, setMinutes] = useState(30)
  const [mode, setMode] = useState<Focus['mode']>('free')
  const [manual, setManual] = useState(false)
  const titles = ['选一个方向', '安排学习节奏', '预览第一条路线']
  const model = topic === 'custom' ? undefined : templates[topic]
  const name = model?.subject ?? subject.trim()
  const example = model ?? {
    title: '完成一次' + name + '练习', criteria: '能用自己的话说明核心概念\n独立完成一项练习并解释过程',
    steps: ['选取一份入门资料，记下一个问题', '合上资料，复述关键概念', '独立练习并检查遗漏'],
  }
  const duration = Math.min(minutes, 15)
  const valid = Number.isInteger(minutes) && minutes >= 1 && minutes <= 1440
  /** build 无参数，将已预览内容交给编辑器，无返回值。仅此时生成独立标识，随机源不可用时由浏览器报错。 */
  function build() {
    const draft = createEdit(manual || topic === 'custom' ? undefined : topic)
    const goal = draft.goal
    goal.subject = name
    goal.minutes = minutes
    goal.assessment = assessment
    goal.focus_mode = mode
    if (!manual && !model) {
      // 自定义学科不搬用编程或英语的知识点。只提供通用步骤骨架，后续由用户指定具体概念。
      goal.template = 'guided'
      goal.title = example.title
      goal.criteria = example.criteria
      goal.nodes = []
      for (const title of example.steps) goal.nodes.push(newStep(title, goal.nodes.at(-1)?.id))
    }
    // 第一项放得进首次预算，避免选 5 分钟却只能得到空白计划。
    for (const node of goal.nodes) node.minutes = duration
    proceed(draft)
  }
  return <Card title={titles[step]} description={'第 ' + (step + 1) + ' 步，共 3 步'} actions={<a className="ui-btn ui-btn-sm" href="#practice/today">退出引导</a>}>
    <div className="space-y-5 text-sm">
      <div className="flex gap-2" aria-hidden>{titles.map((title, i) => <div key={title} className={'h-1 flex-1 rounded-full ' + (i <= step ? 'bg-primary' : 'bg-hairline')} />)}</div>
      {step === 0 ? <>
        <div className="grid gap-3 sm:grid-cols-3">
          {(['go', 'english', 'custom'] as const).map(id => <button key={id} aria-pressed={topic === id}
            className={'min-w-0 rounded-xl border px-4 py-3 text-left ' + (topic === id ? 'border-primary bg-primary-soft' : 'border-hairline')}
            onClick={() => setTopic(id)}>
            <strong className="block text-ink">{id === 'custom' ? '其他学科' : templates[id].subject}</strong>
            <span className="mt-1 block text-xs text-muted">{id === 'custom' ? '填写想学的内容，自定练习' : templates[id].title}</span>
          </button>)}
        </div>
        {topic === 'custom' && <Field label="学科名称"><input className="ui-input w-full" aria-label="学科名称" placeholder="例如，摄影构图" maxLength={80}
          value={subject} onChange={e => setSubject(e.target.value)} /></Field>}
        <Field label="当前基础" hint="可以跳过，自评不会计入成绩或掌握度。">
          <select className="ui-select" aria-label="当前基础" value={assessment} onChange={e => setAssessment(e.target.value)}>
            <option value="">暂不评估</option><option value="beginner">刚入门</option><option value="familiar">了解基础</option><option value="experienced">有实践经验</option>
          </select>
        </Field>
        {scope && <GoalDiagnosis key={scope} scope={scope} subject={name} rev={rev} value={assessment} choose={setAssessment} />}
      </> : step === 1 ? <>
        <div className="flex flex-wrap items-center gap-2">
          <span>每天可用时间</span>
          {[5, 15, 30, 45, 60].map(value => <button key={value} aria-pressed={minutes === value} onClick={() => setMinutes(value)}
            className={'ui-btn ui-btn-sm ' + (minutes === value ? 'ui-btn-primary' : '')}>{value} 分钟</button>)}
          <label className="flex items-center gap-1">自定 <input className="ui-input w-20" aria-label="自定每日分钟" type="number" value={minutes || ''} onChange={e => setMinutes(Number(e.target.value))} min={1} max={1440} /> 分钟</label>
        </div>
        {!valid && <p role="alert">请填写 1 到 1440 之间的整数。</p>}
        <Field label="偏好的专注方式">
          <select aria-label="偏好的专注方式" className="ui-select" value={mode} onChange={e => setMode(e.target.value as Focus['mode'])}>
            {Object.entries(focusNames).map(([key, title]) => <option key={key} value={key}>{title}</option>)}
          </select>
        </Field>
        <p className="text-muted">{({ free: '从开始正计时，可以随时暂停。', pomodoro: '交替学习与休息，开始前可以调整间隔。', timed: '开始后按固定截止时间倒计时，暂停不会延长时限。', deep: '专注当前步骤，减少学习提醒。' })[mode]}</p>
      </> : <>
        <p className="break-words text-muted">{name} · 每天 {minutes} 分钟 · {focusNames[mode]}</p>
        <div className="flex flex-wrap gap-2">
          <button className={'ui-btn ' + (!manual ? 'ui-btn-primary' : '')} aria-pressed={!manual} onClick={() => setManual(false)}>使用示例模板</button>
          <button className={'ui-btn ' + (manual ? 'ui-btn-primary' : '')} aria-pressed={manual} onClick={() => setManual(true)}>手动规划</button>
        </div>
        {manual ? <p className="text-muted">保留学科、基础和学习节奏，下一步自行填写目标、验收条件和路线。</p> :
          <div className="space-y-3 rounded-xl border border-hairline p-4">
            <strong className="block break-words">{example.title}</strong>
            <ol className="space-y-2">{example.steps.map((title, i) => <li key={title} className="flex items-baseline justify-between gap-2">
              <span>{i + 1}. {title}</span><span className="shrink-0 text-xs text-muted">{duration} 分钟</span>
            </li>)}</ol>
            <p className="whitespace-pre-wrap border-t border-hairline pt-3 text-muted">验收条件{'\n'}{example.criteria}</p>
          </div>}
      </>}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline pt-3">
        <a className="text-muted underline" href="#practice/training">跳过引导，自由练习</a>
        <div className="flex flex-wrap gap-2">
          {step > 0 && <button className="ui-btn" onClick={() => setStep(step - 1)}>上一步</button>}
          {step === 2 ? <button className="ui-btn ui-btn-primary" onClick={build}>进入目标编辑器</button> :
            <button className="ui-btn ui-btn-primary" disabled={!name || (step === 1 && !valid)} onClick={() => setStep(step + 1)}>下一步</button>}
        </div>
      </div>
    </div>
  </Card>
}
