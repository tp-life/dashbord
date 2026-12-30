/** 部署运行摘要同时供项目统计和实例详情使用。主机资源、实例运行与主动探活分别计时，禁止从一次部署推断在线。 */
import type { Deployment, Host, OverviewData, RuntimeSignal } from './hostTypes'

export type InspectionView = {
  recovery?: string
  status: Deployment['runtime_status']
  problem: boolean
  unknown: boolean
  reach: string
  check: string
  checkedAt?: string
  healthAt?: string
  pointer?: RuntimeSignal['pointer']
  resources?: Host
  failed?: number
  unverified?: number
}

const lifetime = 300_000

/** 接收 now（校准后的服务器毫秒时间）与 at（可选采样时间），返回剩余有效毫秒，无异常。无效时间或时钟回拨均视为过期。 */
function remaining(now: number, at?: string): number {
  const age = now - Date.parse(at || '')
  return age >= 0 && age < lifetime ? lifetime - age : 0
}

/** 接收 data（概览）、now（服务器毫秒时间）和 localID（本机标识），返回实例、主机、统计及下一次失效等待时间，无网络或存储错误。 */
export function inspectionViews(data: OverviewData | null, now: number, localID: string) {
  const views = new Map<string, InspectionView>()
  const hostStatus = new Map<string, Host['status']>()
  const counts = { online: 0, running: 0, problems: 0, unknown: 0 }
  let wait = Infinity
  // 以服务端出具概览的时刻为上界，时钟回拨时拿到的未来证据不能等页面计时追上后自行变为有效。
  const sampled = data?.sampled_at ? Date.parse(data.sampled_at) : now
  /** 接收 at（可选采样时间字符串），返回有效期剩余毫秒并更新最近到期时间。无效时间返回零，无异常。 */
  function track(at?: string) {
    const ttl = remaining(sampled, at) && remaining(now, at)
    if (ttl) wait = Math.min(wait, ttl)
    return ttl
  }
  const hosts = new Map((data?.hosts || []).map(host => [host.id, host]))
  // 未关联实例的机器也参与总数和定时刷新。实例巡检只提供自己的可达证据，不能刷新整台机器的资源。
  for (const host of hosts.values()) {
    const status = !host.jump_unavailable && track(host.last_checked_at) ? host.status : 'unknown'
    hostStatus.set(host.id, status)
    if (status === 'online') counts.online++
  }
  for (const d of data?.deployments || []) {
    const host = hosts.get(d.host_id)
    const local = d.host_id === localID
    const unavailable = !!d.host_missing || (!local && (!host || !!host.jump_unavailable))
    const signal = data?.signals?.[d.id]
    const instanceTTL = track(signal?.checked_at)
    const healthTTL = track(signal?.health_at)
    const hostState = hostStatus.get(d.host_id)
    // 同一主机上的后续离线检查使先前实例结果失效。新的主机在线记录不能证明该实例也已恢复。
    // 浏览器按毫秒解析。并列时间不能拿在线覆盖离线，保留任一方的连接失败证据。
    const hostTime = Date.parse(host?.last_checked_at || '')
    const instanceTime = Date.parse(signal?.checked_at || '')
    const hostNewer = (hostState === 'online' || hostState === 'offline')
      && (!instanceTTL || hostTime > instanceTime || (hostTime === instanceTime && hostState === 'offline'))
    const connectionFailed = hostNewer ? hostState === 'offline' : !!instanceTTL && !signal?.reachable
    const reachable = !unavailable && !connectionFailed && (!!instanceTTL && !!signal?.reachable || hostState === 'online')
    const current = reachable && !!instanceTTL && !!signal?.reachable
    const status = current ? signal?.status || 'unknown' : 'unknown'
    const pointer = current ? signal?.pointer : undefined
    // 同一地址可能已改由另一个版本提供服务，漂移时不能继续展示旧版本的通过结论。
    const health = current && healthTTL && !(pointer === 'drift' && signal?.health === 'passed') ? signal?.health : undefined
    const configured = !!d.health_check_type && d.health_check_type !== 'none'
    const problem = unavailable || connectionFailed || status === 'failed' || status === 'stopped'
      || health === 'failed' || health === 'invalid' || pointer === 'drift'
    // 到期时间以服务器为准，页面常驻时也需及时撤下授权标记，避免误认为还有后台保护。
    const permit = data?.recovery?.[d.id]
    const expires = Date.parse(permit?.expires || '') - now
    const pause = Date.parse(permit?.pause_until || '') - now
    if (expires > 0) wait = Math.min(wait, expires)
    if (pause > 0) wait = Math.min(wait, pause)
    const recovery = permit?.state === 'manual' ? '需人工处理'
      : expires > 0 ? pause > 0 ? '维护中' : '已授权恢复' : undefined
    // 运行中的服务也可能入口异常。按同一行的判定累计，不能用总数减运行数推断停止或健康。
    const unknown = !problem && (status === 'unknown' || (configured && health !== 'passed'))
    if (status === 'running') counts.running++
    if (problem) counts.problems++
    if (unknown) counts.unknown++
    views.set(d.id, {
      recovery,
      status, problem, pointer,
      unknown,
      reach: unavailable ? (host?.jump_unavailable ? '跳板不可用' : '主机缺失') : connectionFailed ? '不可达' : reachable ? '可达' : '可达性未知',
      check: !configured ? '未配置' : health === 'passed' ? '通过' : health === 'failed' ? '未通过' : health === 'invalid' ? '配置无效' : '未知',
      checkedAt: signal?.checked_at, healthAt: signal?.health_at,
      resources: reachable && hostState === 'online' ? host : undefined,
      failed: signal?.failed, unverified: signal?.unverified,
    })
  }
  return { views, hostStatus, counts, wait }
}
