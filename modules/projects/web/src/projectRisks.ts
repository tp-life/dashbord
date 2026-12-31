/** 研发风险只读投影。风险来自本模块和公开运行统计，稍后提醒属于本机通知流水，不写入偏好、同步或备份。 */
import type { ProjectSummary } from './api'
import type { ProjectRunStats } from './contract'

/** 本机计划与 CI 的证据协议。标题只用于当前页面，提醒凭据中不保存标题、路径、分支或错误正文。 */
export type Evidence = {
  project_id: string
  kind: 'task' | 'milestone' | 'upcoming' | 'ci' | 'stalled' | 'dependency' | 'override' | 'unresolved'
  target: string
  count: number
  title?: string
  number?: number
  workflow?: string
  attempt?: number
  conclusion?: 'failure' | 'timed_out' | 'startup_failure'
  changed_at: string
  due_at?: string
  all_day?: boolean
  pending?: number
  revision?: string
  unverified?: boolean
}
export type RiskReport = { observed_at: string; items: Evidence[]; unverified_ci: string[] }
type Source = 'plan' | 'ci' | 'git' | 'deploy'
/** 各来源按本机收到数据的时间独立比较。没有外部采样时间时只使用本窗口收到快照的时刻。 */
export type RiskReadTimes = Record<Source, number>
export type Risk = {
  key: string
  stamp: string
  project: string
  source: Source
  ref: string
  label: string
  evidence: string
  time: string
  urgent: boolean
  uncertain: boolean
  // 计划分组和可核实的连续失败可展开。延后记录从不保存明细。
  group?: { kind: Exclude<Evidence['kind'], 'ci'>; count: number; revision?: string }
    | { kind: 'ci'; count: number; workflow: string; revision: string }
}
type Inputs = {
  projects: ProjectSummary[]
  stale: boolean
  report: RiskReport | null
  failed: boolean
  stats?: ReadonlyMap<string, ProjectRunStats>
  ready: boolean
  received: number
  now: number
}
export type Reminder = Pick<Risk, 'key' | 'stamp' | 'source' | 'project'> & { until: number }

const hour = 3600_000

/** 接收 value（时间字符串或毫秒数），返回本机展示时间。空值、格式错误和服务端零时间均不伪造更新时间。 */
function timeLabel(value: string | number): string {
  const date = new Date(value)
  return date.getTime() > 0 ? date.toLocaleString() : '时间未知'
}

/** 接收 item（计划或运行证据），返回明确的导航目标与展示依据。全天截止使用工作区日期，时间无效时不推断具体时刻。 */
function describe(item: Evidence) {
  const { kind, count, target, number, title, due_at } = item
  if (kind === 'ci') return {
    ref: 'run:' + target, label: 'CI 连续失败',
    evidence: `默认分支 · 工作流 ${item.workflow} 连续失败 ${count} 次，最近一次 #${number}`,
  }
  const due = due_at && (item.all_day ? due_at.slice(0, 10) : timeLabel(due_at))
  if (kind === 'unresolved') return {
    ref: 'task:' + target, label: '前置关系无法核实',
    evidence: count + ' 项存在不可见或成环的前置关系 · #' + number + ' ' + (title || ''),
  }
  if (kind === 'override') return {
    ref: 'task:' + target, label: '核对曾越过的条件',
    evidence: count + ' 项当前命中曾越过的条件 · #' + number + ' ' + (title || ''),
  }
  if (kind === 'stalled') return {
    ref: 'task:' + target, label: '阻塞或等待已久',
    evidence: count + ' 项至少七天未更新 · #' + number + ' ' + (title || ''),
  }
  if (kind === 'dependency') return {
    ref: 'task:' + target, label: '临期任务仍有前置工作',
    evidence: count + ' 项依赖未完成 · 最早截止 ' + due + ' · #' + number + ' ' + (title || ''),
  }
  const task = kind === 'task'
  return {
    ref: (task ? 'task:' : 'milestone:') + target,
    label: task ? '任务逾期' : kind === 'milestone' ? '里程碑逾期' : '里程碑临期',
    evidence: `${count} 项未完成 · 最早截止 ${due || '未知'} · ${task ? '#' + number + ' ' : ''}${title || ''}`,
  }
}

/** 接收 item（当前页单项证据），返回本项目内的导航位置和依据。缺失目标不展示关联标识或原因，无异常。 */
export function riskDetail(item: Evidence) {
  const { ref } = describe(item)
  if (item.kind === 'ci') {
    const reason = item.conclusion === 'timed_out' ? '超时' : item.conclusion === 'startup_failure' ? '启动失败' : '失败'
    const attempt = item.attempt && item.attempt > 0 ? ' · 第 ' + item.attempt + ' 次尝试' : ''
    return { ref, title: (item.number ? '运行 #' + item.number : '运行') + attempt + ' · ' + reason,
      detail: '更新于 ' + timeLabel(item.changed_at) }
  }
  const title = (item.number ? '#' + item.number + ' ' : '') + (item.title || '未命名')
  const updated = '更新于 ' + timeLabel(item.changed_at)
  const due = item.due_at && (item.all_day ? item.due_at.slice(0, 10) : timeLabel(item.due_at))
  let reason = due ? '截止 ' + due : ''
  if (item.kind === 'unresolved') reason = '前置不可见或存在循环，请核对任务关系'
  if (item.kind === 'stalled') reason = '阻塞或等待，至少七天未更新'
  if (item.kind === 'override') reason = '当前条件与历史越过记录重合'
  if (item.pending && !item.unverified) reason += ' · ' + item.pending + ' 项前置未交付'
  return { ref, title, detail: [reason, updated].filter(Boolean).join(' · ') }
}

/**
 * 接收 inputs（全量项目、独立读取的计划及缓存、部署统计、可用性和时间），返回按紧急程度排列的风险与未核实仓库数。
 * 每轮从有效快照重建，同一主体只有一个位置。轮询时间不参与证据版本，数量、目标或版本变化会立即重新提示。无外部操作或异常。
 */
export function projectRisks(inputs: Inputs) {
  const { projects, stale, report, failed, stats, ready, received, now } = inputs
  const byID = new Map(projects.map(p => [p.id, p]))
  const rows = new Map<string, Risk>()
  const pendingGit = new Set<string>()
  const pendingCI = new Set(report?.unverified_ci)
  /** 接收 project（项目）、kind（风险身份）、version（事实版本）及 detail（展示字段），无返回值。重复样本只替换同一项。 */
  function add(project: ProjectSummary, kind: string, version: unknown[], detail: Omit<Risk, 'key' | 'stamp' | 'project'>) {
    const key = JSON.stringify([project.id, kind])
    rows.set(key, { ...detail, key, stamp: JSON.stringify(version), project: project.id, uncertain: stale || detail.uncertain })
  }

  for (const item of report?.items ?? []) {
    const p = byID.get(item.project_id)
    const ci = item.kind === 'ci'
    if (!p || p.archived || (ci && !p.github_repo)) continue
    // 计划和 CI 按整组摘要延后。旧响应沿用首项版本，避免轮询时间变化使同一证据重复弹出。
    const version: unknown[] = item.revision ? [item.revision] : [item.target, item.count, item.changed_at, item.due_at]
    if (!item.revision && item.pending) version.push(item.pending)
    // 旧版摘要缺少工作流或版本时只能导航到最近运行，过期缓存不能展开成当前事实。
    let group: Risk['group']
    if (item.count > 1) {
      if (item.kind !== 'ci') group = { kind: item.kind, count: item.count, ...(item.revision && { revision: item.revision }) }
      else if (item.workflow && item.revision && !item.unverified && !stale && !failed) {
        group = { kind: 'ci', count: item.count, workflow: item.workflow, revision: item.revision }
      }
    }
    add(p, ci ? 'ci:' + item.workflow : item.kind, version, {
      group,
      ...describe(item), source: ci ? 'ci' : 'plan', urgent: ci, uncertain: failed || !!item.unverified,
      time: '更新于 ' + timeLabel(item.changed_at),
    })
  }
  for (const p of projects) {
    // 归档及暂停都不代表服务已停止。部署摘要只标出异常数量，无法判断具体原因，需进入实例核对。
    const state = ready && stats?.get(p.id)
    if (state && state.bad > 0) {
      add(p, 'deploy', [state.bad, state.total, state.running], {
        ref: 'tab:deploy', source: 'deploy', label: '部署待检查', urgent: true, uncertain: false,
        evidence: `${state.total} 个实例中 ${state.bad} 个存在运行异常或连接问题`, time: '收到统计于 ' + timeLabel(received),
      })
    }
    if (p.archived || !p.local_dir) continue
    const g = p.git
    const checked = Date.parse(g?.checked_at || '')
    const uncertain = !(checked > 0) || checked > now + 60_000 || now - checked > 24 * hour
    if (!g || uncertain || g.error) pendingGit.add(p.id)
    if (!g) continue
    const time = '检查于 ' + timeLabel(checked)
    if (g.error) {
      add(p, 'git-error', [p.updated_at], {
        source: 'git', ref: 'tab:settings', label: '仓库检查失败', urgent: false, uncertain: true, time,
        evidence: '请核对本机目录绑定与访问权限',
      })
      continue
    }
    if (!g.is_repo) continue
    const conflicts = g.conflicted || 0
    const changes = g.changed + g.untracked
    const since = Date.parse(g.dirty_since || '')
    // 冲突优先，避免同一工作区同时催办。未提交时长只从首次发现算起，不能用最后提交时间代替。
    if (conflicts > 0 || (changes > 0 && since > 0 && now - since >= 72 * hour)) {
      // 两个分支可以共享 HEAD 和改动数。只允许固定格式的摘要进入通知存储，不能写入分支名或路径。
      // 旧宿主缺少摘要时保留原版本格式，升级后首次读到新证据即重新提示。
      const version = [conflicts, changes, g.dirty_since, g.head_sha]
      if (g.risk_binding && /^[a-f0-9]{64}$/.test(g.risk_binding)) version.push(g.risk_binding)
      add(p, conflicts ? 'conflict' : 'dirty', version, {
        source: 'git', ref: 'tab:changes', label: conflicts ? '合并冲突' : '长期未提交', urgent: !!conflicts, uncertain, time,
        evidence: conflicts ? `${conflicts} 个文件有冲突` : `${changes} 个改动或未跟踪文件 · 首次发现于 ${timeLabel(since)}`,
      })
    }
  }
  /** 接收旧提醒 record，返回此项目的来源是否足以判断风险解除。不能因其他项目缺失而保留本项目已失效的提醒，无异常。 */
  function complete(record: Reminder): boolean {
    if (stale) return false
    const p = byID.get(record.project)
    if (!p) return true
    if (record.source === 'deploy') return !!(ready && stats)
    if (p.archived) return true
    if (record.source === 'git') return !pendingGit.has(p.id)
    return !!report && !failed && (record.source !== 'ci' || !pendingCI.has(p.id))
  }
  return { byID, complete, pendingGit: pendingGit.size, items: [...rows.values()].sort((a, b) =>
    Number(a.uncertain) - Number(b.uncertain) || Number(b.urgent) - Number(a.urgent) || a.key.localeCompare(b.key)) }
}

/** 接收 raw（浏览器通知记录）、now（毫秒）和 cleaning（是否为清理而读取过期项）。
 * 返回最近的通知，默认仅取一小时内有效项。损坏、超限及异常未来时间直接忽略，不抛解析错误。
 */
export function readReminders(raw: string | null, now: number, cleaning = false): Reminder[] {
  try {
    const items = JSON.parse(raw || '[]')
    if (!Array.isArray(items)) return []
    return items.slice(-200).filter(item => item && typeof item.project === 'string' && typeof item.key === 'string' && typeof item.stamp === 'string' &&
      ['plan', 'ci', 'git', 'deploy'].includes(item.source) && Number.isFinite(item.until) && (cleaning || item.until > now) && item.until <= now + hour)
  } catch {
    return []
  }
}

/** 接收 records（本机提醒）、risk（当前证据）、now（点击时间）、defer（是否延后）、readAt（读取发起时间）和 seen（恢复时用户看到的提醒快照）。
 * 返回新的有限记录。若其他页面已延后新版本或操作晚于本次点击，原样返回输入数组，供调用者重读，不抛异常。
 */
export function setReminder(records: Reminder[], risk: Risk, now: number, defer: boolean, readAt = Number.POSITIVE_INFINITY, seen?: Reminder): Reminder[] {
  // 锁只能串行化写入，不能保证拿到锁的页面拥有最新证据。过时快照不可覆盖其他页面已延后的新版本。
  const previous = records.find(entry => entry.key === risk.key && entry.until > now)
  if (previous) {
    // 延后同一证据不会改变版本。恢复操作还要核对截止时间，才能区分刚才看到的提醒和另一窗口后续续期的提醒。
    if (!defer && seen && (seen.key !== previous.key || seen.stamp !== previous.stamp || seen.until !== previous.until)) return records
    const saved = previous.until - hour
    if (saved > now || (previous.stamp !== risk.stamp && (!defer || saved >= readAt || risk.uncertain))) return records
  }
  // 旧页点击立即恢复时，不能误删其他标签页对新一轮证据设置的延后。
  const next = records.filter(entry => entry.until > now && (entry.key !== risk.key || (!defer && entry.stamp !== risk.stamp)))
  if (defer) next.push({ key: risk.key, project: risk.project, stamp: risk.stamp, source: risk.source, until: now + hour })
  return next.slice(-200)
}

/**
 * 接收 records（旧提醒）、items（本轮证据）、complete（按项目核对来源的函数）、now（毫秒）及
 * readAt（各来源在浏览器中的读取时间，数字表示同一批读取），返回仍应保留的提醒。
 * 来源失效不等于解除。有效来源确认解除后清除延后状态，同样的问题随后再次出现时应立即提示，无异常。
 */
export function retainReminders(records: Reminder[], items: Risk[], complete: (record: Reminder) => boolean, now: number, readAt: number | RiskReadTimes = Number.POSITIVE_INFINITY): Reminder[] {
  const current = new Map(items.map(item => [item.key, item.stamp]))
  return records.filter(entry => {
    if (entry.until <= now) return false
    // 只有在设置提醒后发起且成功的读取才能作废该记录。时间一律来自浏览器，避免混用服务器时钟。
    // 来源不完整时保留存储中的版本；渲染端仍只延后与当前证据完全一致的风险。
    const observed = typeof readAt === 'number' ? readAt : readAt[entry.source]
    if (entry.until - hour >= observed || !complete(entry)) return true
    return current.get(entry.key) === entry.stamp
  })
}

/** 接收 latest（最新通知）、seen（本页参与清理的快照）和 kept（本次应保留项），返回合并后的通知，无异常。
 * 清理只针对仍与旧快照完全相同的记录，不能用旧页面整份数组覆盖其他标签页刚新增、续期或更新的提醒。
 */
export function pruneReminders(latest: Reminder[], seen: Reminder[], kept: Reminder[]): Reminder[] {
  const keep = new Set(kept.map(item => item.key))
  const removed = new Map(seen.filter(item => !keep.has(item.key)).map(item => [item.key, item]))
  return latest.filter(entry => {
    const old = removed.get(entry.key)
    return !old || old.stamp !== entry.stamp || old.until !== entry.until
  })
}

/** 接收 key（本机工作台通知键）、signal（页面存活信号）及 update（单次同步读改写），返回完成时结束的 Promise。
 * 支持 Web Locks 时按工作台互斥。页面卸载后取消排队，不能让旧身份的操作迟到写入。
 * 旧浏览器或锁申请被拒时沿用同步读改写。回调自身异常向调用方传播，绝不重复执行已经进入的修改。
 */
export async function updateReminderStorage(key: string, signal: AbortSignal, update: () => void): Promise<void> {
  if (signal.aborted || !key) return
  let entered = false
  try {
    if (typeof navigator !== 'undefined' && navigator.locks) {
      await navigator.locks.request(key, { signal }, () => {
        if (signal.aborted) return
        entered = true
        update()
      })
      return
    }
  } catch (error) {
    if (entered) throw error
    if (signal.aborted) return
  }
  update()
}
