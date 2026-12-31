/** 两个回收站共用预检，解散组、整批项目和独立计划项分别确认。用户主动展开后才核对设备，恢复不依赖网络核对结果。 */
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { checkedCleanup, type CleanupReport } from './recycleReceipt'
import { useResourceSuspension } from './useResourceVisibility'
import { ReferenceImpact } from './ReferenceImpact'
import { api, Notice, useLiveEvent } from './runtime'

/** 接收 r（CleanupReport 预检结果），返回阻塞原因到核对步骤的映射。无异常，未知原因由页面兜底。 */
function reasons(r: CleanupReport): Record<string, string> {
  return {
    restoring: '项目数据正在恢复，请等待恢复结束。',
    invalid_link: '里程碑关联异常，请先核对任务归属。',
    members_changed: '回收后有 ' + r.changed + ' 项成员或归属变化，请先恢复项目并核对。',
    independent: '有 ' + r.independent + ' 项单独回收的记录，请先恢复项目并分别处理。',
    deployment_unknown: '部署状态未核实，请在部署模块检查关联实例。',
    deployment_bound: '仍有 ' + r.deployment?.instances + ' 个部署实例依赖项目配置，请先到部署模块处理关联。',
    peer_deployment: '有 ' + r.peers.unsafe + ' 台设备尚未确认部署实例和运行任务已清空，请在对应设备核对后重新同步。',
    baseline_size: '项目成员清单超过同步上限，已保留完整项目。请恢复项目后分批处理计划项。',
    busy: '项目操作或部署任务仍在运行，请稍后复查。',
    sync_paused: '项目同步尚未就绪，请先检查同步状态。',
    pending: '项目有 ' + r.pending + ' 项待同步修改。',
    conflicts: '请先处理该项目的 ' + r.conflicts + ' 个同步冲突。',
    baseline: '有 ' + r.unconfirmed + ' 项缺少同步基线，请完成一次项目同步。',
    unknown_devices: '暂时无法核实设备，请确认项目同步已启用且可连接。',
    upgrade: '有 ' + (r.peers.missing + r.peers.incompatible) + ' 台设备缺少兼容回执，请升级后同步。',
    lag: '有 ' + r.peers.behind + ' 台设备尚未读完变更，请在各端同步。',
    diverged: '有 ' + r.peers.different + ' 台设备尚未确认相同的项目内容，请核对冲突并同步。',
  }
}

/** 接收 url（带批次的地址）、wholeProject（是否整批）、group（是否解散组）、title（目标名）、disabled（是否正在写入）和可选清理回调，返回预检面板。
 * 关闭或复查时取消上次读取。只有明确二次确认才向父组件提交摘要，失败后需要重新检查。 */
function CleanupPanel({ url, wholeProject, group, title, disabled, onCleanup }: {
  url: string; wholeProject: boolean; group: boolean; title: string; disabled: boolean; onCleanup?: (confirmation: string) => void
}) {
  const [confirming, setConfirming] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  const [report, setReport] = useState<CleanupReport>()
  const [error, setError] = useState('')
  const [seq, setSeq] = useState(0)
  const reading = useRef<AbortController | null>(null)
  // 仅展开的面板监听窗口失效，避免长列表按行订阅。回到前台后由用户决定是否重新访问设备。
  useResourceSuspension(() => {
    reading.current?.abort()
    setConfirming(false)
    setReport(undefined)
    setError('页面已离开，请重新检查同步和清理范围')
  })
  useLayoutEffect(() => {
    if (document.hidden) return
    const controller = new AbortController()
    reading.current = controller
    setConfirming(false)
    setSubmitted(false)
    setReport(undefined)
    setError('')
    void api<CleanupReport>(url, { signal: controller.signal, cache: 'no-store' }).then(data => {
      if (!controller.signal.aborted) setReport(checkedCleanup(data))
    }).catch(e => {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : '清理检查失败')
    })
    return () => controller.abort()
  }, [url, seq])
  // 远端更新后旧结论应失效，避免沿用已经被恢复或改绑前的清单。只在明确点击复查时重新访问对象服务。
  useLiveEvent(event => {
    if (!['projects.changed', 'features.changed', 'reset'].includes(event.type)) return
    reading.current?.abort()
    setConfirming(false)
    setReport(undefined)
    setError('项目状态有变化，请重新检查')
  })
  const copy = report && reasons(report)
  const confirmation = report?.confirmation
  /** 无参数或返回值。立即让本次确认作废，防止提交期间连续点击或沿用失败请求的旧摘要。 */
  function cleanup() {
    if (document.hidden || reading.current?.signal.aborted || !confirmation || !onCleanup || disabled || !confirming || error) return
    setConfirming(false)
    setReport(undefined)
    reading.current?.abort()
    setSubmitted(true)
    onCleanup(confirmation)
  }
  return <div className="mt-2 space-y-2 rounded-lg bg-black/[.035] p-3 text-xs leading-relaxed dark:bg-white/5" aria-live="polite">
    {submitted ? <p role="status">{disabled ? '正在复核清理条件…' : '本次确认已使用，请刷新或重新检查。'}</p> : error ? <Notice tone="error">{error}</Notice> : !report ? <p role="status">正在核对项目范围和同步设备…</p> : <>
      <p className="font-medium">{report.expired ? '保留期已到' : '仍在保留期内'} · 涉及 {report.affected} 条记录
        {report.peers.verified && ' · 已知 ' + report.peers.known + ' 台设备'}</p>
      {wholeProject && <p>项目包含 {report.requirements ?? 0} 个需求、{report.iterations} 个迭代、{report.tasks} 个任务、{report.milestones} 个里程碑、{report.workflows} 个工作流版本、{report.profiles} 个运行配置版本、{report.plans} 个版本计划和 {report.scripts} 个自定义脚本。清理不会删除仓库文件、笔记或部署产物。</p>}
      {wholeProject && <ReferenceImpact value={report.references} permanent disabled={disabled} />}
      {group && <p>只删除项目组，解除 {report.detach} 个项目的原组关联（含归档和回收中的项目）。项目、计划和仓库文件全部保留。</p>}
      {!group && report.detach > 0 && <p>清理里程碑会解除 {report.detach} 条任务关联，任务本身保留。</p>}
      {report.blockers.length > 0
        ? <ul className="list-disc space-y-1 pl-4">{report.blockers.map(code => <li key={code}>{copy?.[code] || '有尚未核实的条件，请升级后复查。'}</li>)}</ul>
        : <p>当前检查未发现阻塞项。</p>}
      {confirmation && onCleanup && !report.blockers.length
        ? confirming ? <div className="space-y-2">
          <p className="break-words text-red-600 dark:text-red-400">永久清理「{title}」后，同步设备将移除{group ? '此组及原组关联' : wholeProject ? '项目、配置及上述全部成员' : '此记录'}，回收站和旧备份都无法还原原标识。确定继续吗？</p>
          <div className="flex flex-wrap gap-2">
            <button type="button" className="ui-btn" disabled={disabled} onClick={() => setConfirming(false)}>取消</button>
            <button type="button" className="ui-btn text-red-600 dark:text-red-400" disabled={disabled} onClick={cleanup}>确认永久清理</button>
          </div>
        </div> : <button type="button" className="ui-btn text-red-600 dark:text-red-400" disabled={disabled} onClick={() => setConfirming(true)}>永久清理…</button>
        : <p className="text-muted">检查不会删除数据，仍可恢复。</p>}
    </>}
    {(submitted || error || (report && !confirming)) && <button disabled={disabled} type="button" className="ui-btn" onClick={() => setSeq(n => n + 1)}>重新检查</button>}
  </div>
}

/** 接收原项目、类型、对象与回收批次（字符串），标题、时间、禁用状态、可选清理回调和恢复按钮，返回可展开行。写入由外层处理。 */
export function RecycleRow({ project, kind, id, batch, title, at, expires, disabled, onCleanup, children }: {
  project: string; kind: 'group' | 'project' | 'task' | 'milestone' | 'requirement' | 'iteration'; id: string; batch: string
  onCleanup?: (confirmation: string) => void
  title: string; at: string; expires: string; disabled: boolean; children: ReactNode
}) {
  const [expanded, setExpanded] = useState(false)
  const panel = useId()
  // 组没有父项目，使用独立路径。所有入口都将检查结果绑定到选中身份和当前回收批次。
  const path = kind === 'group' ? 'groups/' + encodeURIComponent(id) + '/cleanup' : encodeURIComponent(project) + '/recycle/cleanup'
  const url = '/api/projects-hub/' + path + '?' + new URLSearchParams({ kind, id, batch })
  return <div>
    <div className="flex flex-wrap items-center gap-2">
      <div className="min-w-0 flex-1 basis-36">
        <div className="truncate text-sm" title={title}>{title}</div>
        <p className="mt-1 text-xs text-muted">{new Date(at).toLocaleDateString()} 回收 · {Date.parse(expires) <= Date.now() ? '已到期，仍可恢复' : new Date(expires).toLocaleDateString() + ' 到期'}</p>
      </div>
      <div className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-2">
        <button type="button" className="ui-btn" disabled={disabled} aria-expanded={expanded} aria-controls={panel}
          onClick={() => setExpanded(value => !value)}>{expanded ? '收起检查' : '清理预检'}</button>
        {children}
      </div>
    </div>
    <div id={panel}>{expanded && <CleanupPanel url={url} wholeProject={kind === 'project'} group={kind === 'group'} title={title} disabled={disabled} onCleanup={onCleanup} />}</div>
  </div>
}
