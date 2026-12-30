// 错题本只展示服务端从作答事实重算的状态。分类由用户确认，不允许直接把错题勾成已解决。
import { Extension } from './StudyExtensions'
import { suggestPattern, guides } from './algorithmTrace'
import { SolutionComparison } from './SolutionComparison'
import { MistakeGroups, type MistakeActions } from './MistakeGroups'
import { CauseEditor, causes, describe } from './CauseEditor'
import { TutorFeedback } from './TutorFeedback'
import { useEffect, useState } from 'react'
import { Card, Notice, Page, PageHeader, Tag } from './runtime'
import { errText, GRADE_LABEL, newID } from './shared'
import { practiceApi, type AttemptAssessment, type MistakeReport } from './api'

const states = ['未解决', '待分析', '补弱中', '待独立复测', '已解决', '全部']

/** verification 接收可选评估记录，返回可读的用例结论。旧记录不推断运行情况。 */
export function verification(a?: AttemptAssessment): string {
  const run = a?.run
  if (!run) return '未验证'
  if (run.result === 'compile') return '编译未通过'
  return (run.samples ? '含题面用例' : '仅自定义用例') + ' · 通过 ' + run.passed + '/' + run.total
}

/** when 接收 UTC 秒，返回当前设备时区的日期和时间。无外部请求或副作用。 */
function when(at: number) {
  return new Date(at * 1000).toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
}

/** MistakesView 接收刷新序号、重测导航及刷新回调，返回错因筛选和证据列表。保存失败维持原状态，允许重试。 */
export function MistakesView({ rev, retest, reload, mastery, feedback, retryGroup, grouped, setGrouped }: MistakeActions & {
  rev: number; grouped: boolean; setGrouped: (grouped: boolean) => void
}) {
  const [report, setReport] = useState<MistakeReport>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [state, setState] = useState('未解决')
  const [cause, setCause] = useState('')
  const [search, setSearch] = useState('')

  useEffect(() => {
    if (grouped) return
    let stale = false
    practiceApi.mistakes().then(r => {
      if (!stale) { setReport(r); setError('') }
    }).catch(e => { if (!stale) setError(errText(e, '加载错题本失败')) })
    return () => { stale = true }
  }, [rev, grouped])

  /** classify 接收要更正的作答和分类，异步追加修订。空分类撤销最近选择，失败时显示错误。 */
  async function classify(id: string, kinds: string[], heads: string[]) {
    setBusy(true)
    try {
      await practiceApi.assignCause(id, newID(), kinds, heads)
      reload()
    } catch (e) { setError(errText(e, '归因未能保存')) }
    finally { setBusy(false) }
  }

  const rows = report?.items.filter(item => {
    if (state === '未解决' ? item.state === '已解决' : state !== '全部' && item.state !== state) return false
    if (cause && (cause === '未归因' ? item.attribution.kinds.length > 0 : !item.attribution.kinds.includes(cause))) return false
    return (item.slug + ' ' + report.titles[item.slug]).toLowerCase().includes(search.trim().toLowerCase())
  }) ?? []
  return <Page>
    <PageHeader title="错题本" description={grouped ? "把算法题和已交卷的专项按知识点、场景与错因放在一起，按待处理次数排序。" : "算法题独立复测需要重新运行并通过题面用例，使用提示、查看答案或仅自评会保留待复测状态。"} />
    <div className="flex flex-wrap gap-2" role="group" aria-label="错题视图">
      <button className={'ui-btn ' + (!grouped ? 'ui-btn-primary' : '')} aria-pressed={!grouped} onClick={() => setGrouped(false)}>算法单题</button>
      <button className={'ui-btn ' + (grouped ? 'ui-btn-primary' : '')} aria-pressed={grouped} onClick={() => setGrouped(true)}>跨题补弱</button>
    </div>
    {grouped ? <MistakeGroups rev={rev} retest={retest} reload={reload} mastery={mastery} feedback={feedback} retryGroup={retryGroup} /> : <>
    {error && <Notice tone="error">{error} <button className="underline" onClick={reload}>重试</button></Notice>}
    {report ? <>
      <Card title="作答依据" description="统计所有已保存的算法题作答。独立通过需要无辅助、题面用例通过，且有效评分为有卡顿或秒杀。">
        <div className="flex flex-wrap gap-4 text-sm tabular-nums">
          <span>独立通过 {report.independent} / {report.total} 次</span>
          <span>缺少题面验证 {report.unverified} 次</span>
          {report.future > 0 && <span>另有 {report.future} 次时间在未来，暂未计入，请核对设备时间</span>}
        </div>
      </Card>
      <div className="flex flex-wrap gap-2">
        <input className="ui-input min-w-0 flex-1" aria-label="搜索错题" placeholder="搜索题名或标识" value={search} onChange={e => setSearch(e.target.value)} />
        <select className="ui-select" aria-label="解决状态" value={state} onChange={e => setState(e.target.value)}>
          {states.map(s => <option key={s}>{s}</option>)}
        </select>
        <select className="ui-select" aria-label="按最新错因筛选" value={cause} onChange={e => setCause(e.target.value)}>
          <option value="">全部错因</option>{['未归因', ...causes].map(c => <option key={c}>{c}</option>)}
        </select>
      </div>
      {!rows.length && <p className="py-6 text-sm text-muted">{report.items.length ? '没有符合筛选条件的题目。' : '还没有错题。提交遇到困难或使用辅助的作答后，会在这里显示。'}</p>}
      {rows.map(item => {
        const pattern = suggestPattern(report.tags?.[item.slug] ?? [])
        return <Card key={item.slug} title={report.titles[item.slug] || item.slug}
        description={'共 ' + item.count + ' 次遇到困难 · 首次 ' + when(item.first) + ' · 最近 ' + when(item.last)}>
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <Tag>{item.state}</Tag>
          <CauseEditor key={item.latest + item.attribution.heads.join()} current={item.attribution} disabled={busy}
            history={item.facts.find(f => f.id === item.latest)?.assessment?.causes}
            save={kinds => classify(item.latest, kinds, item.attribution.heads)} />
          <Extension name="algorithm"><a className="ui-btn ui-btn-sm" href={'#practice/pattern:' + (pattern || 'dp')}>{pattern ? guides[pattern].title + '专题' : '选择算法专题'}</a></Extension>
          <button className="ui-btn ui-btn-primary ml-auto" onClick={() => retest(item.slug)}>独立复测</button>
        </div>
        <SolutionComparison slug={item.slug} rev={rev} />
        <details className="mt-3 text-sm">
          <summary className="cursor-pointer text-muted">查看作答和归因记录（{item.facts.length}）</summary>
          {item.facts.slice().reverse().map(f => <div key={f.id} className="space-y-1 border-b border-hairline py-3">
            <div>{when(f.at)} · {f.answer ? '看过答案' : f.hints > 0 ? '使用提示' : '未记录辅助'} · {verification(f.assessment)}</div>
            <div className="text-muted">自评 {GRADE_LABEL[f.assessment?.raw ?? ''] || '无原始记录'} · 有效评分 {GRADE_LABEL[f.grade] || f.grade}
              {f.assessment?.run && ' · 题目版本 ' + f.assessment.run.version.slice(0, 10)}</div>
            {f.id === item.latest && <TutorFeedback source={{ kind: 'algorithm', id: f.id, heads: item.attribution.heads }}
              excerpt={'题目 · ' + (report.titles[item.slug] || item.slug) + '\n验证情况 · ' + verification(f.assessment) + '\n我的分析 · '}
              attribution={item.attribution} history={f.assessment?.causes} confirmCause={kinds => classify(f.id, kinds, item.attribution.heads)} />}
            {f.id !== item.latest && !!f.assessment?.causes?.length && <div>归因记录 · {f.assessment.causes.map(describe).join(' → ')}</div>}
          </div>)}
        </details>
      </Card>})}
    </> : !error && <div className="ui-skeleton h-48 rounded-xl" />}
    </>}
  </Page>
}
