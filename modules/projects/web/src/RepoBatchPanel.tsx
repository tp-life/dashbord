/** 项目组及当前筛选共用多仓库操作。预览按项目展示，用户勾选后才派发，回执与本机批准始终只保存在当前页。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { CAP, useCapability, useLiveEvent, useShell } from './runtime'
import { projectAccessDenied } from './projectPages'
import { useResourceSuspension, useResourceWindow } from './useResourceVisibility'
import { useExecutionScope } from './useExecutionScope'
import { runGroupedQueue, type PullProgress } from './pullQueue'
import { inspectRepo, repoResult } from './repoBatch'
import { repoActions, repoReady, repoVisible, repoReportRows, retryRepos, type RepoAction, type RepoResult, type RepoRow, type RepoTarget } from './repoBatchState'

const results: Record<RepoResult['outcome'], string> = {
  failed: '失败', success: '成功', skipped: '跳过', unconfirmed: '待核对', running: '运行中',
}
type Props = {
  visible: RepoTarget[]; blocked: boolean; scope: string; reload: () => Promise<void>; setBusy: (busy: boolean) => void
}

/** 接收 visible（当前展开或已选目标）、blocked（页面不可操作）、scope（范围提示）、reload（重读项目）和 setBusy（互斥通知）。
 * 返回逐仓预览及本机回执。读取可以撤销，写请求发出后只停止后续派发并保留在途结果。 */
export function RepoBatchPanel({ visible, blocked, scope, reload, setBusy }: Props) {
  const { notify } = useShell()
  const scripts = useCapability(CAP.projectScripts)
  const [action, setAction] = useState<RepoAction>('fetch')
  const [branch, setBranch] = useState('')
  const [rows, setRows] = useState<RepoRow[]>([])
  const [phase, setPhase] = useState<'idle' | 'preview' | 'review' | 'writing' | 'report'>('idle')
  const [progress, setProgress] = useState<PullProgress>()
  const active = useRef<AbortController | null>(null)
  // 预检期间保留整份范围，写入时只跟踪尚未派发的目标。离开范围后即使同一项目重新出现也不能恢复旧批准。
  const remaining = useRef(new Map<string, RepoTarget>())
  const querying = useRef(new Set<string>())
  const generation = useRef(0)
  const page = useResourceWindow()
  const authorized = useExecutionScope('repo-batch', scripts.available)
  // 重新预览时暂存完整回执。取消、改选或撤权都不能丢失此前成功、失败与尚待核对的结果。
  const prior = useRef<RepoRow[]>([])
  const unavailable = blocked || !scripts.available
  useLayoutEffect(() => () => {
    active.current?.abort()
    active.current = null
    setBusy(false)
  }, [setBusy])

  /** 无参数和返回值。只中止读请求与后续派发，保留已发送命令的结果。恢复权限后仍须重新预检。 */
  function invalidate() {
    active.current?.abort()
    if (phase !== 'review' && phase !== 'preview') return
    remaining.current.clear()
    active.current = null
    setProgress(undefined)
    setRows(prior.current)
    setPhase(prior.current.length ? 'report' : 'idle')
    setBusy(false)
  }
  /** 无参数、返回值或异常。权限变化时额外撤回补查许可，用户只取消排队时仍接收已启动项目的回执。 */
  function revoke() {
    generation.current++
    invalidate()
  }
  useResourceSuspension(revoke)
  useLiveEvent(event => {
    if (event.type === 'features.changed' || event.type === 'reset') revoke()
  })
  // 恢复联网可能没有先发出离线事件。每次窗口周期改变都释放旧批准，不能在新连接上继续派发。
  useLayoutEffect(() => { revoke() }, [scripts.available, page.visibility])
  useLayoutEffect(() => {
    if (!remaining.current.size) return
    const scope = new Map(visible.map(target => [target.id, target]))
    for (const [id, source] of remaining.current) {
      const current = scope.get(id)
      if (!unavailable && current && repoVisible(source, [current])) continue
      // 确认前不能悄悄缩减用户看到的清单。确认后各仓库独立推进，某一项变化只跳过该项。
      if (phase !== 'writing') { invalidate(); return }
      remaining.current.delete(id)
    }
  }, [visible, unavailable, phase])

  /** 无参数，返回发起请求时的授权与窗口是否仍然有效，页面失效时禁止补查本机回执。 */
  function canQuery() {
    return authorized() && page.isCurrent()
  }

  /** 接收 initial（新预览的目标行）及 keep（是否保留其他项目的结果），返回预览结束通知。取消时不保留部分选中的旧计划。 */
  async function preview(initial: RepoRow[], keep = false) {
    if (active.current || unavailable || !page.isCurrent() || !authorized() || !initial.length) return
    if (phase === 'report') prior.current = rows
    if (phase !== 'review') remaining.current = new Map(initial.map(row => [row.source.id, row.source]))
    // 换目标和失败重试都需要重新批准。即使项目版本和命令恰好相同，也不能复用旧报告里的票据。
    const issued = new Set([...prior.current, ...rows].map(row => row.plan?.ticket))
    const ctl = new AbortController()
    active.current = ctl
    setBusy(true)
    setProgress(undefined)
    setPhase('preview')
    const next = [...initial]
    try {
      // 预览阶段尚无公共路径，以项目为单位限制并发。此阶段不启动任何 Git 写入或脚本。
      await runGroupedQueue(next.map(row => ({ group: row.source.id, name: row.source.name })), ctl.signal, async i => {
        next[i] = await inspectRepo(action, next[i], ctl)
      }, progress => { if (active.current === ctl) setProgress(progress) })
      if (active.current !== ctl) return
      if (ctl.signal.aborted || !canQuery()) {
        if (projectAccessDenied(ctl.signal.reason)) notify('项目或命令权限已变化，请恢复后重新预览', true)
        remaining.current.clear()
        setRows(prior.current)
        setPhase(prior.current.length ? 'report' : 'idle')
        setBusy(false)
        return
      }
      // 同一轮两个目标收到相同票据时无法判断哪一项有效，必须一起阻止，不能按返回顺序选择其一。
      const seen = new Set<string>()
      for (const { plan } of next) {
        if (!plan?.ticket) continue
        if (seen.has(plan.ticket)) issued.add(plan.ticket)
        seen.add(plan.ticket)
      }
      for (const row of next) {
        const ticket = row.plan?.ticket
        if (!ticket) continue
        if (issued.has(ticket)) {
          row.error = '预览票据重复，请重新预览'
          row.selected = false
        }
      }
      const changes = new Map(next.map(row => [row.source.id, row]))
      // 失败重试只展示本轮候选。切换某一行的命令选项时才合并同一份预览。
      setRows(keep && phase === 'review' ? rows.map(row => changes.get(row.source.id) ?? row) : next)
      setPhase('review')
    } finally {
      if (active.current === ctl) { active.current = null; setProgress(undefined) }
    }
  }

  /** 无参数或返回值。释放当前选择，不撤销已完成项目，未完成写入不允许关闭回执。 */
  function close() {
    if (active.current) return
    const restore = phase === 'review' ? prior.current : []
    remaining.current.clear()
    prior.current = []
    setRows(restore)
    setBusy(false)
    setPhase(restore.length ? 'report' : 'idle')
  }

  /** 接收 id（项目）及 patch（仅界面状态），按稳定标识合并单行结果，无返回值。避免并行回执覆盖其他仓库。 */
  function update(id: string, patch: Partial<RepoRow>) {
    setRows(old => old.map(row => row.source.id === id ? { ...row, ...patch } : row))
  }

  const chosen = rows.filter(row => row.selected && repoReady(row))
  const retry = retryRepos(rows, visible)
  const stale = chosen.some(row => !repoVisible(row.source, visible))

  /** 无参数，返回本轮执行结束通知。仅使用确认时冻结的目标，后续筛选变化不能扩大范围。同仓上一步未知时停止该仓后续步骤。 */
  async function execute() {
    if (active.current || unavailable || !page.isCurrent() || !authorized() || stale || !chosen.length ||
      chosen.some(row => !remaining.current.has(row.source.id))) return
    remaining.current = new Map(chosen.map(row => [row.source.id, row.source]))
    setRows(repoReportRows(prior.current.length ? prior.current : rows, chosen))
    prior.current = []
    const ctl = new AbortController()
    active.current = ctl
    setPhase('writing')
    const started = generation.current
    /** 无参数，返回本轮是否仍允许补查。恢复同一个开关后不能继续已经撤回的轮询。 */
    function canPoll() {
      return generation.current === started && active.current === ctl && canQuery()
    }
    /** 无参数和返回值。只停止本轮尚未派发的请求，迟到的拒绝不得清除后续预览。 */
    function denied() {
      if (active.current === ctl && generation.current === started) {
        generation.current++
        ctl.abort()
      }
    }
    const uncertain = new Set<string>()
    const dispatched = new Set<string>()
    // 未开始的项先标记为待派发，取消后统一转为跳过。已有回执的项目不参与更新。
    const waiting = new Set(chosen.map(row => row.source.id))
    try {
      await runGroupedQueue(chosen.map(row => ({ group: row.plan!.group, name: row.source.name })), ctl.signal, async i => {
        const row = chosen[i]
        const plan = row.plan!
        const id = row.source.id
        waiting.delete(id)
        if (!remaining.current.delete(id) || !canPoll() || uncertain.has(plan.group)) {
          update(id, { result: { id, outcome: 'skipped', message: '项目已不在确认范围内，或同仓上一项待核对' } })
          return
        }
        // 多个项目可绑定同一目录。相同工作树的相同命令只发一次，其他项目保留明确跳过的回执。
        const signature = JSON.stringify([plan.root, plan.target, plan.command])
        if (dispatched.has(signature)) {
          update(id, { result: { id, outcome: 'skipped', message: '相同工作树与操作已派发' } })
          return
        }
        dispatched.add(signature)
        update(id, { result: { id, outcome: 'running' } })
        let result = await repoResult(plan, canPoll, action, denied)
        // 长命令或超时后只轮询原票据，直到终态。离开页面后放弃轮询，服务端保留当前回执。
        while (result.outcome === 'running' && canPoll()) {
          update(id, { result })
          await new Promise(resolve => setTimeout(resolve, 1500))
          if (canPoll()) result = await repoResult(plan, canPoll, undefined, denied)
        }
        if (result.outcome === 'unconfirmed' || result.outcome === 'running') uncertain.add(plan.group)
        if (active.current === ctl) update(id, { result })
      }, setProgress)
      if (active.current !== ctl) return
      for (const id of waiting) update(id, { result: { id, outcome: 'skipped', message: '已取消，未发送请求' } })
      if (canPoll()) {
        try { await reload() } catch { notify('已保留操作回执，列表刷新失败', true) }
      }
    } finally {
      if (active.current === ctl) {
        remaining.current.clear()
        active.current = null
        setProgress(undefined)
        setBusy(false)
        setPhase('report')
      }
    }
  }

  /** 输入 row（原回执行），返回查询完成通知。仅查询原票据，无法确认时继续保留待核对状态。 */
  async function refresh(row: RepoRow) {
    const plan = row.plan
    if (!plan?.ticket || !row.result || !canQuery() || active.current || querying.current.has(plan.ticket)) return
    // 同票据最多一个在途查询，防止较早的运行中回执抢先替换行对象，导致后续终态被忽略。
    querying.current.add(plan.ticket)
    const started = generation.current
    try {
      const result = await repoResult(plan, canQuery)
      if (generation.current !== started || !canQuery() || active.current) return
      setRows(old => old.map(item => item.plan?.ticket === plan.ticket && item.result === row.result ? { ...item, result } : item))
    } finally {
      querying.current.delete(plan.ticket)
    }
  }

  const locked = phase === 'preview' || phase === 'writing'
  if (!scripts.available) return null
  return <section className="space-y-2 rounded-lg border border-hairline bg-surface p-3 text-[13px]" aria-label="多仓库操作">
    <div className="flex flex-wrap items-center gap-2">
      <strong>多仓库操作</strong>
      {phase === 'idle' ? <>
        <select className="ui-input max-w-full" aria-label="仓库操作" value={action} onChange={e => setAction(e.target.value as RepoAction)}>
          {(Object.keys(repoActions) as RepoAction[]).map(key => <option key={key} value={key}
            disabled={!scripts.available}>{repoActions[key]}</option>)}
        </select>
        {action === 'switch' && <input className="ui-input max-w-full" value={branch} aria-label="目标本地分支" placeholder="留空使用各项目默认分支" onChange={e => setBranch(e.target.value)} />}
        <button type="button" className="ui-btn ui-btn-sm" disabled={unavailable || !visible.length} onClick={() => void preview(visible.map(({ id, name, updated_at, local_dir }) => ({
          source: { id, name, updated_at, local_dir }, selected: false, wanted: action === 'switch' ? branch.trim() : '',
        })))}>预览{repoActions[action]} · {visible.length}</button>
        <span className="text-xs text-muted">{scope}</span>
      </> : <span>{repoActions[action]}</span>}
      {progress && <span role="status" className="break-all text-xs text-muted">
        {progress.stopping ? '停止排队，等待在途结果' : phase === 'preview' ? '正在预检' : '正在执行'} · {progress.completed}/{progress.total} {progress.running.join('、')}
      </span>}
      {locked && <button type="button" className="ui-btn ui-btn-sm ml-auto" disabled={progress?.stopping}
        onClick={invalidate}>{phase === 'preview' ? '取消读取' : '取消未开始项'}</button>}
      {phase === 'report' && !!retry.length && <button type="button" className="ui-btn ui-btn-sm" disabled={unavailable} onClick={() => void preview(retry, true)}>重新预览失败项 · {retry.length}</button>}
      {(phase === 'report' || phase === 'review') && <button type="button" className="ui-btn ui-btn-sm ml-auto" onClick={close}>关闭</button>}
    </div>
    {phase !== 'idle' && phase !== 'preview' && <>
      {phase === 'review' && <p className="text-xs text-muted">
        同仓依次执行，最多并发三个仓库。{action === 'push' ? '仅推送已提交内容，请核对目标上游。' :
          action === 'build' || action === 'test' ? '项目命令会执行本机代码，请先确认所选工作树可信。运行中可在命令页查看输出或停止。' : ''}
      </p>}
      <ul className="max-h-96 divide-y divide-hairline overflow-auto">
        {rows.map(row => {
          const { source, plan, result } = row
          const changed = !repoVisible(source, visible)
          return <li key={source.id} className="space-y-1 py-2">
            <div className="flex flex-wrap items-center gap-2">
              {phase === 'review' && !result && <input type="checkbox" aria-label={'选择 ' + source.name} checked={row.selected} disabled={!repoReady(row) && !row.selected}
                onChange={e => update(source.id, { selected: e.target.checked })} />}
              <strong className="break-all">{source.name}</strong>
              {plan?.root && <span className="break-all text-xs text-muted">{plan.branch || '游离提交'} · {plan.upstream || '无上游'} · 领先 {plan.ahead} / 落后 {plan.behind} · 变更 {plan.changes}</span>}
              {result && <span className={result.outcome === 'success' ? 'text-ink' : 'text-tone-warn'}>{results[result.outcome]} {result.message}</span>}
              {phase === 'report' && !result && <span className="text-muted">未执行</span>}
              {phase === 'report' && (result?.outcome === 'unconfirmed' || result?.outcome === 'running') &&
                <button type="button" className="ui-btn ui-btn-sm" disabled={!scripts.available} onClick={() => void refresh(row)}>查询回执</button>}
            </div>
            {plan?.root && <div className="select-text break-all font-mono text-xs text-muted">
              {plan.root} · {plan.head}
              {plan.destination && <span> · 远端 {plan.destination}</span>}
              {plan.to && <span> · {action === 'push' ? '原上游' : '目标'} {plan.to}</span>}
            </div>}
            {phase === 'review' && !result && !!plan?.options?.length && <select aria-label={source.name + ' 的操作目标'} className="ui-input max-w-full"
              value={plan.options.some(item => item.id === plan.target) ? plan.target : ''} disabled={changed} onChange={e => void preview([{ source, selected: false, wanted: e.target.value }], true)}>
              <option value="" disabled>重新选择目标</option>
              {plan.options.map(option => <option value={option.id} key={option.id}>{option.label}</option>)}
            </select>}
            {plan?.command && <code className="block select-text break-all text-xs">{plan.command}</code>}
            {(row.error || plan?.reason || (changed && phase === 'review' && !result)) && <p className="text-xs text-tone-warn">{row.error || plan?.reason || '项目范围或版本已变化，请重新预览'}</p>}
          </li>
        })}
      </ul>
      {phase === 'review' && <button type="button" className="ui-btn ui-btn-primary" disabled={unavailable || stale || !chosen.length} onClick={() => void execute()}>
        确认{repoActions[action]} · {chosen.length} 个仓库
      </button>}
    </>}
  </section>
}
