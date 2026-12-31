/** 项目运行概览使用已有插槽和同一组实例。查看与定位只改变页面状态，主动检查必须由用户点选。 */
import { useEffect, useRef, useState } from 'react'
import { sameTarget } from '../operationEvidence'
import { RecoveryDialog } from './RecoveryDialog'
import type { InspectionView } from '../inspection'
import { environmentLabel } from '../environments'
import { api, Card, formatTime, isLocalHost, type Deployment } from '../runtime'

type Props = {
  deployments: Deployment[]
  views: ReadonlyMap<string, InspectionView>
  localAllowed: boolean
  locate: (id: string) => void
  refresh: () => void
}

const states = { running: '运行中', stopped: '已停止', failed: '运行失败', unknown: '运行未知' }
const filters = { all: '全部', issues: '当前异常', unknown: '待核实', recent: '近期失败' }
type Filter = keyof typeof filters

/** 接收 value（百分比数值），返回百分比文本。超出合理范围时返回未知，无异常。 */
function percent(value: number) {
  return Number.isFinite(value) && value >= 0 && value <= 100 ? Math.round(value) + '%' : '未知'
}

/** 接收 Props（本项目实例及运行摘要、授权状态、定位与刷新回调），返回运行概览。失败只显示固定提示，不转发命令输出。 */
export function ProjectHealth({ deployments, views, localAllowed, locate, refresh }: Props) {
  const [recovery, setRecovery] = useState<Deployment>()
  const [filter, setFilter] = useState<Filter>('all')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const inFlight = useRef(false)
  // 实例被改绑、删除或同步更新后，关闭依赖旧快照的授权面板。重新打开时必须使用当前版本重新核对。
  useEffect(() => {
    if (recovery && !deployments.some(d => sameTarget(recovery, d))) setRecovery(undefined)
  }, [deployments, recovery])
  if (!deployments.length) return null

  // 分开展示当前异常和近期交付记录，旧的失败不能替代本次状态。缺失的查询结果不能参与成功计数。
  const rows = deployments.map(dep => ({ dep, view: views.get(dep.id) }))
  const groups = {
    all: rows,
    issues: rows.filter(row => row.view?.problem),
    unknown: rows.filter(row => !row.view || row.view.unknown),
    recent: rows.filter(row => (row.view?.failed || 0) > 0 || (row.view?.unverified || 0) > 0),
  }
  const missing = rows.some(row => row.view?.failed === undefined)
  const visible = groups[filter]
  const resources = new Set(rows.filter(row => row.view?.resources).map(row => row.dep.host_id))
  const passed = rows.filter(row => row.view?.check === '通过').length
  const configured = deployments.filter(d => d.health_check_type && d.health_check_type !== 'none').length
  const reachable = rows.filter(row => row.view?.reach === '可达').length
  const recent = [...deployments].filter(d => d.last_deployed_at).sort((a, b) => Date.parse(b.last_deployed_at || '') - Date.parse(a.last_deployed_at || ''))[0]

  /** 接收 dep（当前实例），返回 Promise<void>。重复点击不重放检查，版本不明或请求失败时只刷新本机摘要。 */
  async function inspect(dep: Deployment) {
    if (inFlight.current || !navigator.onLine || (!isLocalHost(dep.host_id) && !dep.route_key)) return
    inFlight.current = true
    setBusy(dep.id)
    setError('')
    try {
      await api('/api/deployments/' + encodeURIComponent(dep.id) + '/inspect-health', {
        method: 'POST', body: JSON.stringify({ project_id: dep.project_id, host_id: dep.host_id, route_key: dep.route_key, updated_at: dep.updated_at }),
      })
    } catch {
      setError('巡检未完成，请核对实例版本、目标连接及本机权限。')
    } finally {
      inFlight.current = false
      setBusy('')
      refresh()
    }
  }

  return (
    <Card title="运行概览" description="运行、探活和资源数据分别保留 5 分钟。近期记录统计本机过去 24 小时内失败或待核实的交付。">
      <div className="space-y-3 text-[12px]">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-muted">
          <span>可达 {reachable}/{rows.length}</span>
          <span>{configured ? '探活通过 ' + passed + '/' + configured : '未配置探活'}</span>
          <span>有资源数据的主机 {resources.size} 台</span>
          {recent?.last_deployed_at && <button type="button" className="hover:underline" onClick={() => locate(recent.id)}>
            最近部署 {formatTime(recent.last_deployed_at)} · {recent.instance_name || recent.host_name || '查看实例'}
          </button>}
          <button type="button" className="ui-btn ui-btn-sm ml-auto" onClick={refresh}>刷新记录</button>
        </div>
        <div className="flex flex-wrap gap-2">
          {(Object.keys(filters) as Filter[]).map(key => (
            <button key={key} type="button" className={'ui-btn ui-btn-sm ' + (filter === key ? 'ui-btn-primary' : '')}
              aria-pressed={filter === key} onClick={() => setFilter(key)}>
              {filters[key]} {key === 'recent' && missing ? '未知' : groups[key].length}
            </button>
          ))}
        </div>
        {missing && <p className="text-tone-warn">部分本机巡检记录不可用，请刷新后核对。</p>}
        {error && <p className="text-tone-warn" role="alert">{error}</p>}
        <div className="max-h-96 divide-y divide-border overflow-auto">
          {visible.map(({ dep, view }) => {
            const host = view?.resources
            const disabled = !!busy || !view || dep.host_missing || (isLocalHost(dep.host_id) ? !localAllowed : !dep.route_key)
            return (
              <div key={dep.id} className="flex flex-wrap items-center gap-x-5 gap-y-2 py-3">
                <div className="min-w-36 flex-1 break-all">
                  <button type="button" className="text-left font-medium text-ink hover:underline" onClick={() => locate(dep.id)}>
                    {dep.instance_name || dep.service_name || dep.id}
                  </button>
                  <div className="text-muted">{environmentLabel(dep)} · {dep.host_name || (isLocalHost(dep.host_id) ? '本机' : '主机未知')}</div>
                </div>
                <div className="min-w-44 flex-1">
                  <p className={view?.problem ? 'text-tone-warn' : 'text-body'}>
                    {view?.reach || '可达性未知'} · {states[view?.status || 'unknown']} · 探活{view?.check || '未知'}
                  </p>
                  <p className="text-muted">巡检 {view?.checkedAt ? formatTime(view.checkedAt) : '暂无记录'}</p>
                  {view?.healthAt && <p className="text-muted">探活 {formatTime(view.healthAt)}</p>}
                </div>
                <div className="min-w-44 flex-1 break-all">
                  <p className={view?.pointer === 'drift' ? 'text-tone-warn' : 'text-body'}>
                    {view?.pointer === 'matched' ? '当前指向' : view?.pointer === 'drift' ? '指向不符，记录为' : '记录版本'} {dep.current_release || '未知'}
                  </p>
                  <p className="text-muted">部署 {dep.last_deployed_at ? formatTime(dep.last_deployed_at) : '暂无记录'}</p>
                  <p className="text-muted">失败 {view?.failed ?? '未知'} · 待核实 {view?.unverified ?? '未知'}</p>
                </div>
                <div className="min-w-36 text-muted">
                  {host ? <>
                    <p>CPU {percent(host.cpu_usage)} · 内存 {percent(host.mem_usage)}</p>
                    <p>磁盘 {percent(host.disk_usage)} · {formatTime(host.last_checked_at || '')}</p>
                  </> : '暂无有效主机资源数据'}
                </div>
                <div className="flex flex-wrap gap-2">
                  {(view?.recovery || dep.process_mode === 'systemd' && !isLocalHost(dep.host_id)) &&
                    <button type="button" className="ui-btn ui-btn-sm" onClick={() => setRecovery(dep)}>{view?.recovery || '有限恢复'}</button>}
                  <button type="button" className="ui-btn ui-btn-sm" onClick={() => locate(dep.id)}>定位实例</button>
                  <button type="button" className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => void inspect(dep)}>
                    {busy === dep.id ? '检查中…' : dep.process_mode === 'legacy' ? '执行检查命令' : '立即检查'}
                  </button>
                </div>
              </div>
            )
          })}
          {!visible.length && <p className="py-3 text-muted">{missing ? '没有可核实的匹配记录' : '当前筛选下没有实例'}</p>}
        </div>
        <p className="text-muted">立即检查会连接所选目标，读取运行状态并执行已配置的探活。主机资源来自机器巡检。</p>
      </div>
      {recovery && <RecoveryDialog key={recovery.id} dep={recovery} close={() => setRecovery(undefined)} refresh={refresh} />}
    </Card>
  )
}
