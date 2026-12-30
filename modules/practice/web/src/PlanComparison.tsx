// 日计划核对仅在本次页面保留，所有采纳均交回原计划编辑器。切换工作区、版本或规划日后卸载并丢弃预览。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import { modeNames } from './DispatchEditor'
import type { Allocation, Plan, StudyData, Task } from './study'

type Decision = { title: string; reason: string }
type Review = { plan: Plan; cost: number; kept: Decision[]; excluded: Decision[]; uncertain: boolean }
type Props = {
  data: StudyData; scope?: string; draft?: Plan; disabled: boolean
  apply: (value: Plan) => void; refresh: () => void; revoke: () => void
}

/** budget 接收非负分钟数，返回明确区分不限时的预算文案，无副作用或异常。 */
function budget(minutes: number) { return minutes ? minutes + ' 分钟' : '不限时' }

/** quota 接收可选的目标分配设置，返回本次授权说明。历史缺省值沿用当时的目标投入，不用今天的数据猜测旧权重。 */
function quota(value?: Allocation) {
  if (!value) return '跟随目标投入'
  return [['低优先级', '普通', '高优先级'][value.priority], '权重 ' + value.weight, value.auto ? '已勾选自动安排' : '未授权增减'].join(' · ')
}

/** changes 接收同一任务的新旧快照，返回内容和锁定上的变化。资料只提示位置变化，避免把完整来源重复显示在历史对照里。 */
function changes(a: Task, b: Task) {
  const labels: string[] = []
  if (a.title !== b.title) labels.push('原名「' + a.title + '」')
  if (a.locked !== b.locked) labels.push(b.locked ? '锁定' : '解锁')
  if (a.minutes !== b.minutes) labels.push(a.minutes + ' → ' + b.minutes + ' 分钟')
  if (a.kind !== b.kind) labels.push(b.kind === 'review' ? '转为复习' : '转为练习')
  if (a.source !== b.source) labels.push('资料位置变化')
  if (a.reason !== b.reason) labels.push('理由更新为「' + b.reason + '」')
  return labels
}

/** PlanDiff 接收同一天的两份计划与目标目录，返回按标识对齐的任务、预算和调度差异。无写入或网络错误。
 * 只比较共有任务之间的相对次序，移除首项导致的自然前移不算换位。未提交的手填任务可能都没有编号，必须逐项显示。
 */
export function PlanDiff({ before, after, goals }: { before: Plan; after: Plan; goals: StudyData['goals'] }) {
  // 手填项的服务器编号在核对时才分配，来源号在提交前后不变，避免把同一项误报成删除后新增。
  /** key 接收一项任务快照，返回用于本次对照的字符串标识，无异常。 */
  function key(t: Task) { return t.kind === 'manual' ? 'manual:' + t.ref : t.id }
  const prior = new Map(before.items.map((t, i) => [key(t), { task: t, index: i }]))
  const current = new Set(after.items.map(key))
  const common = before.items.filter(t => current.has(key(t))).map(key)
  const rows: string[] = []
  let cursor = 0
  if (before.budget !== after.budget) rows.push('预算 · ' + budget(before.budget) + ' → ' + budget(after.budget))
  const oldMode = before.dispatch?.mode ?? 'assist'
  const newMode = after.dispatch?.mode ?? 'assist'
  if (oldMode !== newMode) rows.push('调度 · ' + modeNames[oldMode] + ' → ' + modeNames[newMode])
  if (before.allow_over !== after.allow_over) rows.push(after.allow_over ? '允许本次超时' : '取消上次的超时许可')
  for (const id of new Set([...Object.keys(before.dispatch?.goals ?? {}), ...Object.keys(after.dispatch?.goals ?? {})])) {
    const old = quota(before.dispatch?.goals?.[id]), next = quota(after.dispatch?.goals?.[id])
    if (old !== next) rows.push((goals.find(g => g.id === id)?.title ?? '原目标 ' + id.slice(0, 8)) + ' · ' + old + ' → ' + next)
  }
  for (const t of before.items) if (!current.has(key(t))) rows.push('移出 · ' + t.title + ' · ' + t.minutes + ' 分钟')
  after.items.forEach((t, i) => {
    const old = prior.get(key(t))
    if (!old) {
      rows.push('加入第 ' + (i + 1) + ' 项 · ' + t.title + ' · ' + t.minutes + ' 分钟' + (t.locked ? ' · 锁定' : ''))
      return
    }
    const labels = changes(old.task, t)
    if (common[cursor++] !== key(t)) labels.unshift('顺序调整 · 第 ' + (old.index + 1) + ' → 第 ' + (i + 1) + ' 项')
    if (labels.length) rows.push(t.title + ' · ' + labels.join(' · '))
  })
  return rows.length ? <ul className="list-disc space-y-1 break-words pl-5 text-sm">
    {rows.map((line, i) => <li key={i}>{line}</li>)}
  </ul> : <p className="text-sm text-muted">任务、预算和调度设置没有变化。</p>
}

/** needsProgressReview 接收当前日投影与草案，返回是否遗漏或打乱了新近开始的任务。只提示重新核对，最终保护由服务端执行。 */
export function needsProgressReview(a: StudyData['agenda'], draft: Plan) {
  let cursor = 0
  for (const item of a.plan?.items ?? []) {
    if (!a.started[item.id] && !item.locked) continue
    const pos = draft.items.findIndex((task, i) => i >= cursor && task.id === item.id)
    // 显式解锁是合法调整，任务内容与相对次序仍需保持原样。不要依赖界面文案判断字段差异。
    const next = draft.items[pos]
    if (!next || next.minutes !== item.minutes || next.kind !== item.kind || next.source !== item.source ||
        next.title !== item.title || next.reason !== item.reason) return true
    cursor = pos + 1
  }
  return false
}

/** PlanComparison 接收学习日快照、身份范围、可选过期草案、忙碌标志和编辑、刷新、撤权回调，返回修订核对入口。
 * 历史选择和本地草案均先在服务器读取同一事务内的有效路线和停点。用户关窗时取消请求，失败不替换原稿。
 */
export function PlanComparison({ data, scope, draft, disabled, apply, refresh, revoke }: Props) {
  const a = data.agenda
  const [expanded, expand] = useState(false)
  const [details, inspect] = useState<string>()
  const [selection, choose] = useState<string>()
  const [review, show] = useState<Review>()
  const [error, warn] = useState('')
  const active = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => active.current?.abort(), [])
  if (!a.plan) return null
  const current = a.plan
  const history = a.history
  const row = history.find(e => e.id === selection)
  const source = draft ?? row?.plan
  /** close 无参数，取消未完成请求并撤掉对照窗口，无返回值，不影响编辑器内原稿。 */
  function close() {
    active.current?.abort()
    choose(undefined); show(undefined); warn('')
  }
  /** compare 接收可选修订编号，空串表示核对当前草案，返回异步完成信号。身份失效立即清除，版本冲突需刷新重选。 */
  async function compare(revision = '') {
    active.current?.abort()
    const ctl = new AbortController()
    active.current = ctl
    choose(revision); warn(''); show(undefined)
    try {
      const result = await api<Review>('/api/practice/study-day/compare', {
        method: 'POST', cache: 'no-store', signal: ctl.signal, timeoutMs: 12000,
        headers: scope ? { 'X-Practice-Scope': scope } : undefined,
        body: JSON.stringify({ day: a.day, version: a.version, revision: revision || undefined, draft })
      })
      if (!ctl.signal.aborted) show(result)
    } catch (e) {
      if (ctl.signal.aborted) return
      const status = (e as { status?: number }).status
      if (status === 401 || status === 403) { revoke(); return }
      warn(errText(e, '暂时无法核对，请稍后重试。'))
    }
  }
  return <>
    {draft ? <button type="button" className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => void compare()}>合并本机草案</button> :
      <details className="rounded-xl border border-hairline px-3 py-2" onToggle={e => expand(e.currentTarget.open)}>
        <summary className="cursor-pointer text-muted">调整历史 · 预览撤销（{history.length} 版）</summary>
        <ol className="divide-y divide-hairline">
          {expanded && [...history].reverse().map(({ id, plan }, offset) => {
            const number = history.length - offset
            const previous = history[number - 2]?.plan
            const latest = !offset && !a.merged
            return <li key={id} className="space-y-2 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <strong className="min-w-0 break-words font-medium">第 {number} 版 · {plan.reason}</strong>
                {latest ? <span className="text-xs text-muted">当前版本</span> :
                  <button type="button" className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => void compare(id)}>预览恢复</button>}
              </div>
              <p className="text-xs text-muted">{budget(plan.budget)} · {plan.items.length} 项 · {modeNames[plan.dispatch?.mode ?? 'assist']}</p>
              {/* 只计算正在查看的差异。自动调度频繁时，收起历史不会给每条记录构建任务索引。 */}
              <details open={details === id} onToggle={e => {
                if (e.currentTarget.open) inspect(id)
                else inspect(current => current === id ? undefined : current)
              }}><summary className="cursor-pointer">{previous ? '与上一条记录对比' : '查看初始安排'}</summary>
                {details === id && <div className="mt-2 space-y-2">
                  {previous && <PlanDiff before={previous} after={plan} goals={data.goals} />}
                  <p className="break-words text-xs text-muted">{plan.items.map(t => t.title).join(' → ') || '空计划'}</p>
                </div>}
              </details>
            </li>
          })}
        </ol>
      </details>}
    <Dialog open={selection !== undefined} onClose={close} title={draft ? '合并本机草案' : '恢复计划预览'}
      description="仅调整当天任务。保留当前调度授权和学习记录，不会修改日历。"
      footer={<><button className="ui-btn" onClick={close}>返回</button>
        <button className="ui-btn ui-btn-primary" disabled={!review || disabled} onClick={() => {
          if (review) { close(); apply(review.plan) }
        }}>带入草案</button></>}>
      {error ? <Notice tone="error">{error} <button className="underline" onClick={() => { close(); refresh() }}>刷新计划</button></Notice>
        : !review ? <p role="status">正在核对任务与学习进度…</p> :
        <div className="min-w-0 space-y-4 break-words text-sm">
          {row && <p>所选安排 · {row.plan.reason || '未填写调整原因'}</p>}
          <div className="rounded-xl bg-surface-subtle p-3">
            <strong>预计共 {review.cost} 分钟 · 预算 {budget(review.plan.budget)}</strong>
            {review.plan.budget > 0 && review.cost > review.plan.budget &&
              <p className="mt-1 text-tone-warn">超出 {review.cost - review.plan.budget} 分钟，请在草案中调整或重新允许超时。</p>}
            {source && source.budget !== review.plan.budget && <p>原草案预算为 {budget(source.budget)}，本次保留最新预算。</p>}
          </div>
          {review.uncertain && <Notice tone="warn">无法还原草案开始时的版本，已保留当前任务。请逐项核对新增内容。</Notice>}
          <section className="space-y-1">
            <strong>核对后 · {modeNames[review.plan.dispatch?.mode ?? 'assist']}调度</strong>
            <ol className="list-decimal pl-5">{review.plan.items.map(t =>
              <li key={t.id}>{t.title} · {t.minutes} 分钟{a.done[t.id] ? ' · 已完成' : a.started[t.id] ? ' · 已开始' : t.locked ? ' · 已锁定' : ''}</li>)}</ol>
            {!review.plan.items.length && <p>没有安排任务</p>}
          </section>
          <section className="space-y-2"><strong>相对当前计划的变化</strong>
            <PlanDiff before={current} after={review.plan} goals={data.goals} />
          </section>
          {review.kept.length > 0 && <section><strong>保留当前进度与安排</strong>
            {review.kept.map((r, i) => <p key={i}>{r.title} · {r.reason}</p>)}
          </section>}
          {review.excluded.length > 0 && <section><strong>未带回的任务</strong>
            {review.excluded.map((r, i) => <p key={i}>{r.title} · {r.reason}</p>)}
          </section>}
          {source && <details><summary className="cursor-pointer">与{draft ? '本机原稿' : '所选历史版本'}对比</summary>
            <PlanDiff before={source} after={review.plan} goals={data.goals} />
          </details>}
          <p className="text-xs text-muted">带入后可继续编辑，点击「确认调整」才会保存新版本。</p>
        </div>}
    </Dialog>
  </>
}
