/** 研发概览的风险卡片。只在打开概览时读取本机证据，所有处理入口均复用项目的显式导航。 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ProjectSummary } from './api'
import type { ProjectRunStats } from './contract'
import { api, Card, useLiveEvent } from './runtime'
import { useResourceVisibility } from './useResourceVisibility'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { referenceTab } from './projectVisits'
import { PlanRiskDetails } from './PlanRiskDetails'
import {
  projectRisks, pruneReminders, readReminders, retainReminders, setReminder, updateReminderStorage, type Reminder, type Risk, type RiskReadTimes, type RiskReport,
} from './projectRisks'

/** 无参数，返回风险快照、失败状态、当前时间和手动重读回调。取消的请求不回写，撤权时立即清除先前的证据。 */
function useRiskReport() {
  const visibility = useResourceVisibility()
  const [report, setReport] = useState<RiskReport | null>(null)
  const [planReadAt, setPlanReadAt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [now, setNow] = useState(Date.now)
  const pending = useRef<AbortController | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  /** 无参数，返回本轮读取的 Promise。仅可见页面轮询本机接口，失败保留旧证据供核对，不能覆盖更新的成功读数。 */
  const reload = useCallback(async () => {
    if (!visibility || document.hidden) return
    pending.current?.abort()
    const current = new AbortController()
    pending.current = current
    const started = Date.now()
    setNow(started)
    try {
      const data = await api<RiskReport>('/api/projects-hub/development/risks', {
        signal: current.signal, cache: 'no-store', timeoutMs: 15000,
      })
      if (current.signal.aborted) return
      setReport(data)
      setPlanReadAt(started)
      setFailed(false)
    } catch (error) {
      if (current.signal.aborted) return
      const status = (error as { status?: number })?.status
      // 改绑与撤权都不能保留之前工作流的摘要。普通网络故障才允许将旧证据标为待核实。
      if (status === 401 || status === 403 || status === 409) setReport(null)
      setFailed(true)
    }
  }, [visibility])
  // 休眠、历史恢复和切网均可能错过撤权事件。先在绘制前移除旧证据，再按分钟轮询。
  // 缺少计划快照时不能判断风险已解除，原有本机提醒由下一次成功读取决定是否清理。
  useLayoutEffect(() => {
    setReport(null)
    setPlanReadAt(0)
    setFailed(false)
    if (!visibility) return
    void reload()
    const interval = setInterval(reload, 60_000)
    return () => {
      clearInterval(interval)
      clearTimeout(timer.current)
      pending.current?.abort()
    }
  }, [reload, visibility])
  useLiveEvent(event => {
    if (!['projects.changed', 'projects.ci', 'preferences.changed', 'features.changed', 'reset'].includes(event.type)) return
    // 项目改绑、运行完成或功能撤权均可能令当前明细失效。先卸载明细并取消旧响应，再合并事件重读。
    // 此时来源暂缺，清理逻辑会保留尚未核实的提醒，避免快速事件使用户刚设置的延后消失。
    pending.current?.abort()
    setReport(null)
    clearTimeout(timer.current)
    setPlanReadAt(0)
    if (visibility) timer.current = setTimeout(reload, 350)
  })
  return { report, failed, now, reload, setNow, planReadAt }
}

/** 接收 key（当前身份的本机通知键），返回通知记录。无身份或浏览器拒绝访问时只在当前卡片内使用，不抛存储异常。 */
function loadLocal(key: string) {
  try {
    return key ? readReminders(localStorage.getItem(key), Date.now()) : []
  } catch {
    return []
  }
}

/** 接收 scope（工作台身份摘要）、items（本轮证据）、complete（来源完整性）、now（当前毫秒）、readAt（各来源读取时间）和 reload（重读回调），返回提醒索引与操作回调。
 * 卡片按 scope 重新挂载。只持久化一小时内的本机通知标识，不进入同步、快照和整机备份。 */
function useReminders(scope: string | null, items: Risk[], complete: (record: Reminder) => boolean, now: number, readAt: RiskReadTimes, reload: () => Promise<void>) {
  const key = scope ? 'dashbord.projects.risks.v1.' + scope : ''
  const [records, setRecords] = useState(() => loadLocal(key))
  const [temporary, setTemporary] = useState(!key)
  const lifetime = useRef<AbortController | null>(null)
  // 同一工作台的所有写入共用页面存活信号，卸载和身份切换时一并放弃尚未取得锁的操作。
  useEffect(() => {
    const current = new AbortController()
    lifetime.current = current
    return () => {
      current.abort()
      lifetime.current = null
    }
  }, [key])
  /** 接收 next（提醒数组），无返回值。持久化异常降级到页面内存，避免存储失败影响进入详情。 */
  const save = useCallback((next: Reminder[]) => {
    setRecords(next)
    if (!key || temporary) return
    try {
      if (next.length) localStorage.setItem(key, JSON.stringify(next))
      else localStorage.removeItem(key)
      setTemporary(false)
    } catch {
      setTemporary(true)
    }
  }, [key, temporary])
  useEffect(() => {
    if (!key || temporary) return
    /** 接收 event（其他标签页的存储事件），无返回值。只读取当前工作台的最新值，迟到事件不能恢复其他身份的记录。 */
    const sync = (event: StorageEvent) => {
      if (event.key === key || event.key === null) setRecords(loadLocal(key))
    }
    window.addEventListener('storage', sync)
    return () => window.removeEventListener('storage', sync)
  }, [key, temporary])
  useEffect(() => {
    const next = retainReminders(records, items, complete, now, readAt)
    if (next.length === records.length) return
    if (temporary) {
      save(next)
      return
    }
    const current = lifetime.current
    if (!current) return
    // 清理和用户点击共用一把锁。只有取得锁后才能读取最新记录，合并时保留别的页面刚更新的版本。
    void updateReminderStorage(key, current.signal, () => {
      // 读取异常时不能把存储误判为空数组并覆盖其他记录。本页降级到内存，保留已知的有效项。
      let latest: Reminder[]
      try {
        latest = readReminders(localStorage.getItem(key), Date.now(), true)
      } catch {
        setTemporary(true)
        setRecords(next)
        return
      }
      const merged = pruneReminders(latest, records, next).filter(entry => entry.until > now)
      if (merged.length !== latest.length) save(merged)
      else setRecords(latest)
    })
  }, [records, items, complete, now, save, readAt, key, temporary])
  /** 接收 risk（本次证据）和 defer（延后或恢复），无返回值。操作前读取其他页面最新记录，减少覆盖并行修改。 */
  function change(risk: Risk, defer: boolean) {
    const seen = records.find(record => record.key === risk.key)
    if (!defer && !seen) return
    if (temporary) {
      setRecords(previous => setReminder(previous, risk, Date.now(), defer, undefined, seen))
      return
    }
    const current = lifetime.current
    if (!current) return
    // 锁内只访问本地存储和内存，不发送请求。延后从点击时刻计算，排队期间不延长有效时间。
    const clicked = Date.now()
    let superseded = false
    void updateReminderStorage(key, current.signal, () => {
      let latest: Reminder[]
      try {
        latest = readReminders(localStorage.getItem(key), Date.now())
      } catch {
        setTemporary(true)
        setRecords(previous => setReminder(previous, risk, clicked, defer, undefined, seen))
        return
      }
      const updated = setReminder(latest, risk, clicked, defer, readAt[risk.source], seen)
      if (updated === latest) {
        setRecords(latest)
        superseded = true
        return
      }
      save(updated)
    }).then(() => {
      // 在锁外重读。身份已切换时屏蔽旧页面的后续动作，避免给新的工作台发起请求。
      if (superseded && !current.signal.aborted) void reload()
    })
  }
  return { deferred: new Map(records.map(record => [record.key, record])), change, temporary }
}

/** 接收全量项目、工作台身份、目录状态、可选部署统计与导航回调，返回本机关注项。来源未就绪时单独交代核实范围。 */
export function ProjectRiskCard({ projects, scope, stale, stats, ready, canDeploy, onOpen }: {
  projects: ProjectSummary[]
  scope: string | null
  stale: boolean
  stats?: ReadonlyMap<string, ProjectRunStats>
  ready: boolean
  canDeploy: boolean
  onOpen: (id: string, ref?: string) => void
}) {
  const { report, failed, now, reload, setNow, planReadAt } = useRiskReport()
  const hidden = useHiddenFeatures()
  const [limit, setLimit] = useState(4)
  const [later, setLater] = useState(false)
  // 插槽只提供计数，没有实例探活时间。这里记录本页收到整批统计的时间，不能伪装成服务最后检查时间。
  const received = useMemo(() => ready && stats ? Date.now() : 0, [ready, stats])
  const { items, byID, pendingGit, complete } = useMemo(() => projectRisks({
    projects, stale, stats, ready, report, failed, received, now,
  }), [projects, stale, stats, ready, report, failed, received, now])
  // 计划轮询不能替旧项目列表或部署统计续期。分别记录收到这些快照的时间，旧标签页不能清掉新窗口的延后。
  const gitReceived = useMemo(() => stale ? 0 : Date.now(), [projects, stale])
  const readAt = useMemo<RiskReadTimes>(() => ({ plan: planReadAt, ci: planReadAt, git: gitReceived, deploy: received }),
    [planReadAt, gitReceived, received])
  const { deferred, change, temporary } = useReminders(scope, items, complete, now, readAt, reload)
  // 提醒到期只重算页面，无须等待下一次计划轮询。只注册最早的时间点，多个提醒不会创建大量计时器。
  const nextDue = Math.min(...Array.from(deferred.values(), record => record.until))
  useEffect(() => {
    if (!Number.isFinite(nextDue)) return
    const wake = setTimeout(() => setNow(Date.now()), Math.max(0, nextDue - Date.now()))
    return () => clearTimeout(wake)
  }, [nextDue, setNow])
  const active: Risk[] = []
  const postponed: Risk[] = []
  for (const risk of items) {
    const record = deferred.get(risk.key)
    if (record && record.stamp === risk.stamp && record.until > now) postponed.push(risk)
    else active.push(risk)
  }
  // 自动到期后退出延后列表，下一次点击延后时仍留在当前提醒。
  useEffect(() => { if (!postponed.length) setLater(false) }, [postponed.length])
  const showingLater = later && postponed.length > 0
  const rows = showingLater ? postponed : active
  const hints = [
    failed ? '计划和 CI 读取失败' : !report ? '正在读取计划和 CI' : '',
    report?.unverified_ci.length ? report.unverified_ci.length + ' 个项目的 CI 待核实' : '',
    pendingGit ? pendingGit + ' 个仓库待核实' : '',
    canDeploy && !(ready && stats) ? '部署统计待核实' : '',
  ].filter(Boolean)
  return (
    <Card title="风险提醒" flush>
      <div className="flex flex-wrap items-center gap-2 px-4 py-2 text-[12px] text-muted">
        <span role="status">当前 {active.length} 项{report && ' · 本机汇总于 ' + new Date(report.observed_at).toLocaleString()}</span>
        {!!postponed.length && <button type="button" className="ui-btn ui-btn-sm" aria-pressed={showingLater}
          onClick={() => { setLater(!showingLater); setLimit(4) }}>
          {showingLater ? '返回当前提醒' : '稍后提醒 (' + postponed.length + ')'}
        </button>}
        <button type="button" className="ui-btn ui-btn-sm ml-auto" onClick={reload}>重读计划与 CI 缓存</button>
      </div>
      {!!hints.length && <p className="px-4 pb-2 text-[12px] text-muted">{hints.join(' · ')}</p>}
      {temporary && !!postponed.length && <p className="px-4 pb-2 text-[12px] text-tone-warn">稍后提醒仅在当前页面有效。</p>}
      {rows.slice(0, limit).map(risk => {
        const project = byID.get(risk.project)!
        const tabHidden = hidden.has(referenceTab(risk.ref))
        return (
          <div key={risk.key} className="flex flex-wrap items-center gap-2 border-t border-hairline-soft px-4 py-2.5">
            <button type="button" data-project-key-item className="min-w-0 flex-[1_1_16rem] text-left text-[13px] hover:underline"
              onClick={() => onOpen(risk.project, risk.ref)}>
              <span className={risk.urgent && !risk.uncertain ? 'text-tone-error' : 'text-tone-warn'}>
                {risk.uncertain && '待核实 · '}{risk.label}
              </span>
              <span className="ml-2 break-all font-medium text-ink">{project.name}{project.archived && '（已归档）'}</span>
              <span className="block break-words text-[12px] text-muted">{risk.evidence}</span>
              <span className="block text-[12px] text-muted">{risk.time} · {tabHidden ? '打开已隐藏的页签' : '查看详情'}
                {showingLater && ' · 提醒时间 ' + new Date(deferred.get(risk.key)!.until).toLocaleString()}
              </span>
            </button>
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
              change(risk, !showingLater)
              if (showingLater && postponed.length === 1) setLater(false)
            }}>{showingLater ? '立即恢复' : '1 小时后提醒'}</button>
            {risk.group && report && !failed && !stale && <PlanRiskDetails key={risk.stamp}
              project={risk.project} group={risk.group} observed={report.observed_at} onOpen={onOpen} refresh={reload} />}
          </div>
        )
      })}
      {rows.length > limit && <button type="button" className="ui-btn ui-btn-ghost mx-3 mb-2" onClick={() => setLimit(limit + 20)}>
        更多提醒（剩余 {rows.length - limit} 项）
      </button>}
    </Card>
  )
}
