/** 今日学习的双周趋势。只展示工作区内已确认的事实。选中的日期和指标只影响当前页面，离线、退出或撤权后不保留明文。 */
import { useCallback, useEffect, useState } from 'react'
import { api, Card, Notice } from './runtime'
import { RecordInfo, useRecords, type RecordRef } from './GoalRecords'
import { errText } from './shared'
import { useReviewRollover } from './useReviewRollover'

type Counts = { seconds: number; rest: number; finished: number; attempts: number; verified: number; passed: number; recalls: number }
type DateRow = Counts & { date: string; recent?: RecordRef[] }
type Week = Counts & { days: DateRow[] }
type Series = { today: { zone: string; date: string }; minimum: number; weeks: [Week, Week]; refresh_after: number }
type Snapshot = Series | { hold: string; refresh_after?: number }
const metrics = { seconds: '有效专注', passed: '独立通过', recalls: '卡片复习' }
type Metric = keyof typeof metrics
const weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']

/** duration 接收非负整数秒数 seconds，返回简短时长。保留不足一分钟的有效时间，避免短时复习显示为零。 */
function duration(seconds: number) {
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours && hours + ' 小时', minutes && minutes + ' 分', seconds % 60 && seconds % 60 + ' 秒'].filter(Boolean).join(' ') || '0 秒'
}

/** metricText 接收统计行 row 和指标 metric，返回完整读屏文字。没有的未来日期由上层单独渲染。 */
function metricText(row: Counts, metric: Metric) {
  return metric === 'seconds' ? duration(row.seconds) : row[metric] + ' 次'
}

/** WeekDetails 接收已核对的双周数据 data 和刷新序号 rev，返回可按周、指标与日期切换的明细。
 * 日期直接使用规划时区的自然日字符串。点击原日再次返回整周，刷新后旧日期失效则自动显示整周。
 */
function WeekDetails({ data, rev }: { data: Series; rev: number }) {
  const [period, choose] = useState(1)
  const [metric, setMetric] = useState<Metric>('seconds')
  const [selected, select] = useState('')
  const week = data.weeks[period]
  const day = week.days.find(d => d.date === selected)
  const end = period ? data.today.date : week.days[6].date
  const summary = day ?? week
  const max = Math.max(1, ...week.days.map(d => d[metric]))
  // 后端只下发每个自然日最近三条授权记录的稳定键。按日期倒序截取后再解析，不能将答题正文复制进图表数据。
  const recent = (day ? [day] : [...week.days].reverse()).flatMap(d => (d.recent ?? []).map(record => ({ record, date: d.date }))).slice(0, 3)
  const sources = useRecords(recent, rev)
  const sufficient = summary.verified >= data.minimum && summary.verified > 0
  const heading = day ? day.date : week.days[0].date + ' 至 ' + end
  return <div className="min-w-0 space-y-4 text-sm">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div role="group" aria-label="统计周" className="flex gap-1">
        {['上周', '本周'].map((name, i) => <button key={name} className={'ui-btn ui-btn-sm ' + (i === period ? 'ui-btn-primary' : '')}
          aria-pressed={i === period} onClick={() => { choose(i); select('') }}>{name}</button>)}
      </div>
      <span className="break-words text-xs text-muted">{heading} · {data.today.zone}</span>
    </div>
    <div aria-live="polite" className="grid grid-cols-2 gap-3 md:grid-cols-4">
      <div><p className="text-muted">有效专注</p><strong className="text-base tabular-nums">{duration(summary.seconds)}</strong>
        <p className="text-xs text-muted">休息 {duration(summary.rest)}</p></div>
      <div><p className="text-muted">完成会话</p><strong className="text-base tabular-nums">{summary.finished} 次</strong>
        <p className="text-xs text-muted">卡片复习 {summary.recalls} 次</p></div>
      <div><p className="text-muted">独立完成率</p><strong className="text-base tabular-nums">{sufficient ? (100 * summary.passed / summary.verified).toFixed(1) + '%' : '样本不足'}</strong>
        <p className="text-xs text-muted">独立通过 {summary.passed} / 已核验 {summary.verified}</p></div>
      <div><p className="text-muted">作答次数</p><strong className="text-base tabular-nums">{summary.attempts} 次</strong>
        <p className="text-xs text-muted">未计入比率 {summary.attempts - summary.verified} 次</p></div>
    </div>

    <div className="flex flex-wrap items-center justify-between gap-2">
      <label className="flex items-center gap-2 text-xs text-muted">每日趋势
        <select aria-label="趋势指标" className="ui-select" value={metric} onChange={e => setMetric(e.target.value as Metric)}>
          {Object.entries(metrics).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
      </label>
      {day ? <button className="text-primary underline" onClick={() => select('')}>查看整周</button> :
        <span className="text-xs text-muted">选择一天查看明细</span>}
    </div>
    <div role="group" aria-label="每日学习趋势" className="grid grid-cols-7 gap-1">
      {week.days.map((d, i) => {
        const future = d.date > data.today.date
        const today = d.date === data.today.date
        const amount = d[metric]
        const value = future ? '尚未到来' : metrics[metric] + ' ' + metricText(d, metric)
        // 保持每个日期均有键盘焦点和可读数值。未来日期禁用，短于一分钟的记录保留最小可见柱高。
        return <button key={d.date} title={d.date + ' · ' + value} aria-label={d.date + ' ' + value}
          aria-pressed={day === d} disabled={future} onClick={() => select(day === d ? '' : d.date)}
          className={'min-w-0 rounded-lg px-0.5 py-2 text-center text-xs tabular-nums disabled:opacity-50 ' +
            (day === d ? 'bg-primary/10 text-primary ring-1 ring-inset ring-primary' : 'enabled:hover:bg-surface-subtle')}>
          <span aria-hidden className="block">{future ? '—' : metric !== 'seconds' ? amount : amount > 0 && amount < 60 ? '<1' : Math.floor(amount / 60)}</span>
          <span aria-hidden className="mx-auto my-2 flex h-16 w-1/2 max-w-10 items-end rounded-md bg-surface-subtle">
            {!future && amount > 0 && <span className={'block w-full rounded-md ' + (today || day === d ? 'bg-primary' : 'bg-primary/60')}
              style={{ height: 100 * amount / max + '%', minHeight: 3 }} />}
          </span>
          <span>{today ? '今天' : weekdays[i]}</span>
        </button>
      })}
    </div>
    <p className="text-xs text-muted">{metrics[metric]}按{metric === 'seconds' ? '分钟' : '次数'}显示 · {period ? '本周截至今天' : '上周全周'}共 {metricText(week, metric)}</p>
    <details className="text-xs leading-5 text-muted"><summary className="cursor-pointer">统计范围与计算方式</summary>
      <p>每周从周一开始。只计已保存的专注区间，重叠时间只计一次，学习优先于休息。会话完成归到最后一个记录时段，卡片只计未撤销的普通评分。</p>
      <p>统计普通算法题与已交卷专项的每次作答。独立完成率为独立通过次数除以可核验次数，至少 {data.minimum} 次才展示。使用辅助且已有确定判定的作答计入分母，不能算独立通过。</p>
      <p>缺少题面用例、验证晚于提交、超时或尚待复核的作答不计入比率。起点诊断、面试、卡片和手动完成不计作答。近期成果最多展示三条独立通过或已完成的专注。</p>
    </details>
    {!!recent.length && <div className="space-y-2 border-t border-hairline pt-3">
      <h3 className="font-medium">{day ? '当日成果' : '最近成果'}</h3>
      {recent.map(({ record, date }) => <div className="flex flex-wrap items-center gap-2 md:flex-nowrap" key={record.kind + record.id}>
        <span className="shrink-0 text-xs text-muted">{date.slice(5)} · {record.kind === 'session' ? '完成专注' : '独立通过'}</span>
        <RecordInfo record={record} state={sources} navigate brief />
      </div>)}
    </div>}
    {!summary.attempts && !summary.finished && !summary.recalls && !summary.seconds && <p className="text-muted">这段时间还没有已确认的学习记录。</p>}
  </div>
}

/** StudyWeekPanel 接收学习事件序号 rev，返回在线趋势。按规划日跨日刷新，失败保留更新时间和重试入口，撤权或考试暂停则清空旧值。 */
export function StudyWeekPanel({ rev }: { rev: number }) {
  const [snapshot, show] = useState<Snapshot>()
  const [error, warn] = useState('')
  const [updated, stamp] = useState('')
  const [retry, refresh] = useState(0)
  /** reload 无参数，触发一次只读查询，无返回值。只有最新请求才可替换已显示内容。 */
  const reload = useCallback(() => refresh(n => n + 1), [])
  useReviewRollover(snapshot, reload)
  useEffect(() => {
    let stale = false
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    api<Snapshot>('/api/practice/study-week?device_zone=' + encodeURIComponent(zone), { cache: 'no-store', timeoutMs: 12000 })
      .then(data => {
        if (stale) return
        show(data); stamp(new Date().toLocaleString()); warn('')
      }).catch(e => {
        if (stale) return
        if (e?.status === 401 || e?.status === 403) { show(undefined); stamp('') }
        warn(errText(e, '学习趋势暂时无法加载。'))
      })
    return () => { stale = true }
  }, [rev, retry])

  return <Card title="学习趋势" actions={<a className="ui-btn ui-btn-sm" href="#practice/reports">学习报告</a>}>
    {error && <Notice tone="warn">{error}{updated && ' · 上次更新 ' + updated} <button className="underline" onClick={reload}>重新读取趋势</button></Notice>}
    {!snapshot && !error && <p className="text-sm text-muted" role="status">正在统计学习记录…</p>}
    {snapshot && ('hold' in snapshot ? <p role="status" className="text-sm text-muted">{snapshot.hold}</p> :
      <WeekDetails data={snapshot} rev={rev} />)}
  </Card>
}
