/** 交付确认只展示服务端核对的计划与本次请求。关闭或返回编辑时丢弃确认号，不向浏览器存储写入内容。 */
import { useEffect, useState } from 'react'
import { deliveryImpact } from '../deliveryImpact'
import { risks, type Risk } from '../environments'

export type ReviewLevel = 'L1' | 'L2' | 'L3'
type Finding = { level: 'warning' | 'info'; message: string }

export type ReviewPlan = {
  device: string
  findings: Finding[]
  request_id: string
  confirmation: string
  expires_at: string
  level: ReviewLevel
  project_id: string
  project: string
  artifact_id?: string
  artifact_version?: string
  artifact_arch?: string
  artifact_commit?: string
  build_digest?: string
  input_sha256?: string
  source: string
  target_version?: string
  action: 'deploy' | 'config_sync' | 'rollback'
  sha256?: string
  schedule?: { from: string; until: string }
  ci?: {
    provider: 'github' | 'gitlab'
    run: string
    workflow: string
    attempt: number
    branch: string
    commit: string
    updated: string
    matched: boolean
    branch_head?: boolean
  }
  waves?: { batches: string[][]; limit: number; observe_seconds: number; failure_threshold: number }
  targets: Array<{
    id: string
    instance: string
    host_id: string
    host: string
    account: string
    platform: string
    environment_id?: string
    environment: string
    risk: Risk | ''
    directory: string
    current: string
    commit?: string
    destination?: string
    configuration: string
    dependencies: string
    findings: Finding[]
  }>
}

type ReviewProps = {
  plan: ReviewPlan
  body: Record<string, unknown>
  cancel: () => void
  confirm: (acknowledged: boolean) => void
}

/** 接收 items（预检结论列表），返回分级提示。仅展示服务端脱敏文案，无异常或请求副作用。 */
function Findings({ items }: { items: Finding[] }) {
  return (
    <ul className="space-y-1">
      {items.map(item => (
        <li key={item.message} className={item.level === 'warning' ? 'text-tone-warn' : 'text-muted'}>
          {item.level === 'warning' ? '警告' : '提示'} · {item.message}
        </li>
      ))}
    </ul>
  )
}

/** 接收 plan（本机计划）、body（请求快照）及取消和确认回调，返回只读确认区。倒计时只用于提示，最终时限由服务端复核。 */
export function DeliveryReview({ plan, body, cancel, confirm }: ReviewProps) {
  const [expired, setExpired] = useState(false)
  const [authorizeOnce, setAuthorizeOnce] = useState(false)
  const [acknowledged, setAcknowledged] = useState(false)
  const warnings = [...plan.findings, ...plan.targets.flatMap(target => target.findings)].filter(item => item.level === 'warning')
  useEffect(() => {
    const delay = Date.parse(plan.expires_at) - Date.now()
    if (!Number.isFinite(delay) || delay <= 0) { setExpired(true); return }
    const timer = window.setTimeout(() => setExpired(true), delay)
    return () => window.clearTimeout(timer)
  }, [plan.expires_at])
  const action = { deploy: '发布', config_sync: '同步配置并重启', rollback: '回滚' }[plan.action]
  const changes = [body.override_configs, body.fill_missing_paths, body.reinit_paths].flatMap(paths =>
    Array.isArray(paths) ? paths.map(String) : [],
  )
  // 服务端计划决定先后次序。若返回的批次与目标集合不一致，禁止用户确认不完整的计划。
  const targets = new Map(plan.targets.map(target => [target.id, target]))
  const { groups, mismatch, counts, hosts } = deliveryImpact(plan, body)
  const needCheck = warnings.length > 0 || counts.production + counts.staging + counts.unknown > 0 || plan.action === 'rollback'
  const blocked = expired || mismatch || (plan.level === 'L3' && !authorizeOnce) || (needCheck && !acknowledged)
  /** 无参数、无返回值。浏览器休眠可能延迟到期定时器，点击时再核对时钟，服务端仍独立验证确认范围。 */
  const send = () => {
    if (blocked) return
    if (!(Date.parse(plan.expires_at) > Date.now())) { setExpired(true); return }
    confirm(acknowledged)
  }
  return (
    <section aria-label="核对发布计划" tabIndex={0} className="max-h-[55dvh] min-w-0 shrink-0 space-y-2 overflow-y-auto overscroll-contain break-all border-b border-hairline bg-surface px-3 py-3 text-xs sm:max-h-[43vh] sm:px-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong className="text-sm text-ink">{plan.project} · {action} {plan.targets.length} 个实例 · {hosts} 台主机</strong>
        <span className="text-muted">{expired ? '确认已过期，请返回重新预览' : '本次确认有效至 ' + new Date(plan.expires_at).toLocaleTimeString()}</span>
      </div>
      <div className="space-y-1 rounded-lg border border-hairline bg-surface-sunken p-2">
        <p className="font-medium text-ink">{plan.artifact_id ? `归档 ${plan.artifact_version} · ${plan.artifact_arch}` : plan.source}</p>
        <p className={counts.production + counts.staging + counts.unknown ? 'text-tone-warn' : 'text-body'}>
          生产 {counts.production} · 预发 {counts.staging} · 开发和测试 {counts.other} · 待核实 {counts.unknown}
        </p>
        <p>执行设备 {plan.device} · {plan.level === 'L3' ? 'L3 定时一次' : plan.level === 'L1' ? 'L1 手动' : 'L2 辅助'} · {expired || mismatch ? '不可授权' : '待本次确认'}</p>
        {plan.action === 'rollback' && <p className="text-tone-warn">回滚应用版本不会还原数据库或共享数据，请另行核实兼容性。</p>}
      </div>
      <p className="text-muted">远端操作需要目标机管理权限，将登记实例锁与任务回执。若连接中断，请用原任务号核对，勿重复提交。</p>
      <Findings items={plan.findings} />
      {plan.waves && (
        <p className="text-body">
          {body.strategy === 'canary' && '指定实例金丝雀 · '}
          共 {plan.waves.batches.length} 批，每批最多切换 {plan.waves.limit} 台，观察 {plan.waves.observe_seconds} 秒。
          全批激活并通过所配置的检查后继续，失败或待核实达到 {plan.waves.failure_threshold} 台即停止后续批次。
          本机回执按下方批次和批内序号展示，请保留任务号和对应顺序。
        </p>
      )}
      {plan.input_sha256 && <p className="break-all font-mono">输入文件 SHA-256 {plan.input_sha256}</p>}
      {plan.artifact_id && <p className="break-all font-mono">归档标识 {plan.artifact_id}</p>}
      {plan.sha256 && <p className="break-all font-mono">归档 SHA-256 {plan.sha256}</p>}
      {plan.build_digest && <p className="break-all font-mono">构建配置摘要 {plan.build_digest}</p>}
      {plan.ci && !mismatch && (
        <section aria-label="指定 CI 运行" className="space-y-1 rounded-lg border border-hairline bg-surface p-2">
          <p className="font-medium text-ink">
            {plan.ci.provider === 'github' ? 'GitHub 运行' : 'GitLab 管线'} #{plan.ci.run} · 已通过
            {plan.ci.provider === 'github' && ' · 工作流 ' + plan.ci.workflow + ' · 第 ' + plan.ci.attempt + ' 次尝试'}
          </p>
          <p className="font-mono"><bdi>{plan.ci.branch}</bdi> · {plan.ci.commit}</p>
          <p className="text-muted">平台更新时间 {new Date(plan.ci.updated).toLocaleString()} · 确认时将再次核对{plan.waves && plan.waves.batches.length > 1 && '，后续每批开始前复核'}</p>
          <p className={plan.ci.matched ? 'text-body' : 'text-tone-warn'}>
            {plan.ci.matched ? '该运行有一份有效产物的 SHA-256 与所选归档一致。' : '已核对提交，尚未核实包内容一致。'}
          </p>
        </section>
      )}
      {plan.schedule && !mismatch && (
        <section className="space-y-2 rounded-lg border border-hairline bg-surface-sunken p-3">
          <strong>仅授权 {plan.device} 定时发布一次</strong>
          <p>已核对同一仓库的推送运行和当前分支提交。其他必需检查仍需人工确认。</p>
          <p>允许开始的时段（本地时间）{new Date(plan.schedule.from).toLocaleString()} 至 {new Date(plan.schedule.until).toLocaleString()}</p>
          <p>任务号 <code className="select-all">{plan.request_id}</code></p>
          <p>关闭窗口后仍会等待。可在部署任务中止。到时复核分支、工作流、归档和目标，条件失效、服务重启或错过窗口均不补发。受理后即使撤销，也不能用同一运行和同一包再次定时发布。</p>
          <label className="flex min-h-11 items-center gap-2 font-medium text-tone-warn">
            <input type="checkbox" checked={authorizeOnce} onChange={event => setAuthorizeOnce(event.target.checked)} />
            允许此设备在上述时段内自动开始一次全量发布
          </label>
        </section>
      )}
      {!!body.override_path && <p className="break-all">本机来源 {String(body.override_path)}</p>}
      {changes.length > 0 && <p className="break-all text-tone-warn">涉及共享路径变更 · {changes.join('、')}</p>}
      <ol className="divide-y divide-hairline-soft">
        {groups.map((batch, wave) => batch.map((id, index) => {
          const target = targets.get(id)
          if (!target) return null
          return (
            <li key={target.id} className="space-y-1 break-all py-2">
              {plan.waves && index === 0 && (
                <div className="text-tone-info">第 {wave + 1} 批{wave === 0 && body.strategy === 'canary' ? ' · 首发' : ''}</div>
              )}
              <div className="font-medium text-ink">{index + 1}. {target.host || target.host_id} · {target.instance || target.id}
                <span className="ml-2 text-tone-warn">{target.environment} · {target.risk && Object.prototype.hasOwnProperty.call(risks, target.risk) ? risks[target.risk] + '风险' : '人工核对'}</span>
              </div>
              <div className="text-muted">{target.account || '默认账号'} · {target.platform} · {target.directory}</div>
              <div className="text-muted">主机标识 {target.host_id} · 实例标识 {target.id}</div>
              <div className="font-medium text-ink">当前 {target.current || '未发布'}
                {plan.action === 'rollback' && <span className="text-tone-warn"> → 回滚到 {plan.target_version}</span>}
                {plan.action === 'config_sync' && ' · 仅重启并更新配置'}
              </div>
              <div className="text-body">提交 <code>{target.commit || '未知'}</code> → <code>{target.destination || '未核实'}</code></div>
              <div className="text-muted">{target.dependencies} · {target.configuration}</div>
              <Findings items={target.findings} />
            </li>
          )
        }))}
      </ol>
      {mismatch && <p role="alert" className="text-tone-error">操作、主机、版本或批次与选择不一致，请返回重新生成。</p>}
      <div className="flex flex-wrap items-center justify-end gap-2 bg-surface py-1 sm:sticky sm:bottom-0">
        {needCheck && (
          <label className="mr-auto flex min-h-11 items-center gap-2 text-tone-warn">
            <input type="checkbox" checked={acknowledged} onChange={event => setAcknowledged(event.target.checked)} />
            我已核对 {hosts} 台主机、{plan.targets.length} 个实例的环境与版本{warnings.length ? '、' + warnings.length + ' 项警告' : ''}和恢复方案
          </label>
        )}
        <button type="button" className="ui-btn min-h-11" onClick={cancel}>返回编辑</button>
        <button type="button" className="ui-btn ui-btn-primary min-h-11" disabled={blocked} onClick={send}>{plan.schedule ? '授权定时发布' : '确认' + action}</button>
      </div>
    </section>
  )
}
