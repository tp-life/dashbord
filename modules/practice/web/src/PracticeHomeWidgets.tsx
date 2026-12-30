// 五个可选的学习工作台组件只读取当前授权范围。布局由宿主 preferences 维护，回忆揭晓、翻页和日期选择属于页面运行态。
import { useState } from 'react'
import { BookOpen, CalendarDays, FileText, Lightbulb, Target } from 'lucide-react'
import { Pill, Widget } from './runtime'
import { DIFF_META, REASON_LABEL } from './shared'
import { useHomeSummary } from './useHomeSummary'

type Props = { active?: boolean }
const linkStyle = 'block rounded-lg px-2 py-2 hover:bg-primary/5 focus-visible:outline focus-visible:outline-primary'
const accent = 'text-xs font-medium text-primary-ink hover:underline'

/** Pending 接收失败标记及重试函数，返回读状态。读取失败与没有学习记录使用不同提示，避免误导用户重复创建。 */
function Pending({ failed, reload }: { failed: boolean; reload: () => void }) {
  return <div role="status" className="p-4 text-sm text-muted">{failed
    ? <>暂时无法核对学习记录。 <button className={accent} onClick={reload}>重新读取</button></>
    : '正在读取学习记录…'}</div>
}

/** PracticeGoalsWidget 接收可选激活标志，返回至多三个进行中的目标、真实完成比例和下一步。读取失败可重试。 */
export function PracticeGoalsWidget({ active = true }: Props) {
  const { data, ...state } = useHomeSummary('goals', active)
  if (!active) return null
  return <Widget title="学习目标" icon={Target} href="#practice/goals" linkLabel="全部目标"
    meta={data && <span className="text-xs text-muted">{data.items.length} 个进行中</span>}>
    {!data ? <Pending {...state} /> : !data.items.length ?
      <div className="space-y-2 p-4 text-sm text-muted">暂无可继续的目标。<a className={'block ' + accent} href="#practice/goals:start">创建学习目标</a></div> :
      <div className="min-w-0 space-y-1 p-2">{data.items.slice(0, 3).map(row =>
        <a className={linkStyle} key={row.id} href={'#practice/goals:' + row.id}>
          <span className="flex items-baseline justify-between gap-2">
            <strong className="truncate text-sm font-medium">{row.title}</strong>
            <span className="shrink-0 text-xs tabular-nums text-muted">{row.done} / {row.total} 步</span>
          </span>
          <span className="my-2 block h-1 overflow-hidden rounded-full bg-surface-sunken">
            <span className="block h-full rounded-full bg-primary" style={{ width: (row.total ? row.done / row.total * 100 : 0) + '%' }} />
          </span>
          <span className="flex flex-wrap gap-x-2 text-xs text-muted">
            <span className="min-w-0 flex-1 truncate">{row.next ? (row.learning ? '继续 · ' : '下一步 · ') + row.next : '核对路线与验收'}</span>
            {!!row.skipped && <span>已跳过 {row.skipped} 步</span>}{row.deadline && <span>{row.deadline} 截止</span>}
          </span>
        </a>)}</div>}
  </Widget>
}

/** PracticeDailyWidget 接收可选激活标志，返回今日安排中的第一题。保留到期优先和休假规则，不追加题目或改写成绩。 */
export function PracticeDailyWidget({ active = true }: Props) {
  const { data, ...state } = useHomeSummary('today', active)
  if (!active) return null
  const row = data?.items?.[0]
  const difficulty = row && DIFF_META[row.difficulty]
  return <Widget title="每日一题" icon={BookOpen} href="#practice/problems" linkLabel="打开题库"
    meta={data && <span className="text-xs tabular-nums text-muted">{data.date}</span>}>
    {!data ? <Pending {...state} /> : data.review_paused ?
      <a href="#practice/review" className="p-4 text-sm text-muted">复习派题已暂停 · 管理休假</a> :
      !row ? <div className="p-4 text-sm text-muted">今天没有可派发的题目。{data.accepted && <a href="#practice/today" className={accent}>查看已采纳计划 · </a>}<a href="#practice/lists" className={accent}>查看题单</a></div> :
      <a className="flex min-w-0 flex-col gap-3 p-4 hover:bg-primary/5" href={'#practice/daily:' + row.slug}>
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          {difficulty && <Pill tone={difficulty.tone}>{difficulty.label}</Pill>}
          {REASON_LABEL[row.reason]}{!!row.overdue_days && ' · 逾期 ' + row.overdue_days + ' 天'}
        </div>
        <strong className="break-words text-base">{row.frontend_id && row.frontend_id + '. '}{row.title_cn || row.title || row.slug}</strong>
        {!!row.tags?.length && <span className="truncate text-xs text-muted">{row.tags.slice(0, 3).join(' · ')}</span>}
        <span className={accent}>{row.done_today ? '今日已作答 · 回看题目' : '开始解题 →'}</span>
      </a>}
  </Widget>
}

const levels = ['未评估', '接触', '理解', '应用', '熟练', '精通']

/** PracticeKnowledgeWidget 接收可选激活标志，返回按场景区分的主动回忆。揭晓只展示路线语境，正式评分仍需进入训练。 */
export function PracticeKnowledgeWidget({ active = true }: Props) {
  const { data, ...state } = useHomeSummary('knowledge', active)
  const [cursor, select] = useState(0)
  const rows = data?.items ?? []
  const index = rows.length ? cursor % rows.length : 0
  const row = rows[index]
  if (!active) return null
  return <Widget title="知识回顾" icon={Lightbulb} href="#practice/knowledge" linkLabel="知识图谱">
    {!data ? <Pending {...state} /> : !row ? <div className="p-4 text-sm text-muted">
      开始带知识点的路线步骤后，可在这里练习回忆。 <a href="#practice/goals" className={accent}>查看路线</a>
    </div> : <div className="min-w-0 space-y-3 break-words p-4 text-sm" key={JSON.stringify(row)}>
      <div className="flex justify-between gap-2 text-xs text-muted"><span>{row.scene}</span><span>{index + 1} / {rows.length}</span></div>
      <p>怎样用自己的话解释「<strong>{row.name}</strong>」？</p>
      <details className="rounded-lg bg-surface-sunken p-2">
        <summary className="cursor-pointer text-xs">回想后查看路线提示</summary>
        <p className="mt-2">{row.step}</p>
        <p className="mt-1 text-xs text-muted">本场景 · {levels[row.level]}。查看提示不计成绩。</p>
      </details>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <a className={accent} href={'#practice/knowledge:' + encodeURIComponent(row.id)}>查看知识点与依据</a>
        {rows.length > 1 && <button className="ui-btn ui-btn-sm" onClick={() => select(index + 1)}>换一个</button>}
      </div>
    </div>}
  </Widget>
}

const colors = ['bg-surface-sunken', 'bg-teal-500/25', 'bg-teal-500/50', 'bg-teal-600 dark:bg-teal-400']

/** PracticeHeatmapWidget 接收可选激活标志，返回按当地日历排列的十周活动图。颜色之外提供日期、次数和指向当日档案的入口。 */
export function PracticeHeatmapWidget({ active = true }: Props) {
  const { data, ...state } = useHomeSummary('heatmap', active)
  const [selected, pick] = useState('')
  const days = data?.items ?? []
  const current = days.find(day => day.date === selected) ?? days.at(-1)
  if (!active) return null
  return <Widget title="学习热力图" icon={CalendarDays} href="#practice/growth" linkLabel="成长档案"
    meta={data && <span className="text-xs text-muted">近十周 · {days.filter(day => day.count > 0).length} 天有记录</span>}>
    {!data || !current ? <Pending {...state} /> : <div className="min-w-0 space-y-3 p-4 text-xs">
      <div className="flex items-stretch gap-2">
        <div className="grid grid-rows-7 text-muted">{Array.from('一二三四五六日', label => <span className="self-center" key={label}>{label}</span>)}</div>
        <div className="grid min-w-0 flex-1 grid-flow-col grid-cols-10 grid-rows-7 gap-1">
          {days.map(day => {
            const label = day.date + ' · ' + day.count + ' 次活动'
            const tone = day.count >= 6 ? 3 : day.count >= 3 ? 2 : day.count > 0 ? 1 : 0
            return <button key={day.date} aria-label={label} title={label} aria-pressed={day === current}
              className={'min-h-5 rounded-sm border border-hairline-soft hover:ring-1 hover:ring-primary aria-pressed:ring-2 aria-pressed:ring-primary ' + colors[tone]}
              onClick={() => pick(day.date)} />
          })}
        </div>
      </div>
      <div className="flex flex-wrap justify-between gap-2 text-muted">
        <span>{data.zone}</span><span className="inline-flex items-center gap-1">少{colors.map(color => <i key={color} className={'h-2.5 w-2.5 rounded-sm ' + color} />)}多</span>
      </div>
      <a className={accent} href={'#practice/growth:' + current.date}>{current.date} · {current.count} 次活动 · 查看当天</a>
    </div>}
  </Widget>
}

/** PracticeReportsWidget 接收可选激活标志，返回最近三个可见报告入口。只读历史目录，不触发新报告生成、笔记写入或模型调用。 */
export function PracticeReportsWidget({ active = true }: Props) {
  const { data, ...state } = useHomeSummary('reports', active)
  if (!active) return null
  return <Widget title="学习报告" icon={FileText} href="#practice/reports" linkLabel="全部报告">
    {!data ? <Pending {...state} /> : !data.items.length ?
      <div className="p-4 text-sm text-muted">还没有已保存的报告。 <a className={accent} href="#practice/reports">预览学习报告</a></div> :
      <div className="min-w-0 divide-y divide-hairline-soft p-2">
        {data.items.map(row => <a className={linkStyle} key={row.id} href={'#practice/report:' + row.id}>
          <span className="block truncate text-sm font-medium">{row.title}</span>
          <span className="mt-1 block text-xs tabular-nums text-muted">{row.date}{row.through !== row.date && ' 至 ' + row.through}</span>
        </a>)}
      </div>}
  </Widget>
}
