/** 项目内发布中心。版本计划、历史回执和当前部署摘要分别展示，切换计划只读本机记录。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { CAP, Card, Notice, useCapability, useLiveEvent, useSettingsChanged } from './runtime'
import { releaseApi, shortSha, type GitStatus, type ReleaseCenterData, type ReleaseEntry, type ReleaseIntent } from './api'
import { ProjectVersion } from './ProjectSections'
import { releaseStates } from './projectList'
import { releaseGoal, ReleaseSnapshotError } from './releaseIntent'
import { useResourceWindow, useResourceSuspension } from './useResourceVisibility'
import type { ProjectRunStats } from './contract'

/** 宿主通过导航回调提供当前可用入口。统计缺失时不能推断实例数量为零。 */
interface CenterProps {
  projectId: string
  selectedPlan?: string
  status: GitStatus | null
  seq: number
  /** 仅具备项目执行权限时提供，缺席时保留只读计划、回执与当前提交。 */
  preview?: (saved?: ReleaseIntent) => void
  openCI?: (saved?: ReleaseIntent) => void
  openDeploy?: () => void
  stats?: ProjectRunStats
}

/** 接收 project（所属项目）、plan（待核对计划）、reload（刷新本机列表），返回只核对已有请求的按钮和错误提示。
 * 计划切换、授权变化或卸载时取消请求。任务号只来自选中记录，断线后不调用发布、保存或重试接口。
 */
function ReconcileRelease({ project, plan, reload }: { project: string; plan: string; reload: () => void }) {
  const permission = useCapability(CAP.projectScripts)
  const current = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')

  /** 无参数和返回值。授权失效或账号切换时撤销正在等待的请求，不保留上一个账号的提示。 */
  function invalidate() {
    current.current?.abort()
    current.current = null
    setBusy(false)
    setProblem('')
  }
  useSettingsChanged('git', invalidate)
  useResourceSuspension(invalidate)
  useLiveEvent(event => {
    if (event.type === 'features.changed' || event.type === 'reset') invalidate()
  })
  useLayoutEffect(() => {
    if (!permission.available) invalidate()
    return () => current.current?.abort()
  }, [permission.available])

  /** 无参数，返回 Promise<void>。当前请求成功后只刷新本机记录，异常时保留核对入口并显示人工处理建议。 */
  async function reconcile() {
    if (!permission.available || current.current || document.hidden) return
    const request = new AbortController()
    current.current = request
    setBusy(true)
    setProblem('')
    try {
      const receipt = await releaseApi.reconcile(project, plan, request.signal)
      if (request.signal.aborted) return
      if (receipt.id !== plan || receipt.platform !== 'done') throw new Error('返回的回执与所选计划不一致')
      reload()
    } catch (error) {
      if (!request.signal.aborted) setProblem(error instanceof Error ? error.message : '查询未完成')
    } finally {
      if (current.current === request && !request.signal.aborted) {
        current.current = null
        setBusy(false)
      }
    }
  }

  return <div className="space-y-2 rounded-lg border border-line p-3">
    <p>平台请求结果未知。核对会读取当前仓库的标签和已有平台版本，匹配后更新本机回执。不会重发发布请求。</p>
    <button type="button" className="ui-btn ui-btn-sm" disabled={busy || !permission.available}
      onClick={() => void reconcile()}>{busy ? '正在核对…' : '仅核对发布结果'}</button>
    {!permission.available && <p className="text-muted">{permission.reason || '当前无法读取本机仓库。'}</p>}
    {problem && <Notice tone="warn">{problem}。可刷新本机记录或前往平台人工核对。</Notice>}
  </div>
}

/** 接收 project（项目）、entry（已选完整计划）、preview（可选预览回调）与 reload（重读本机记录），
 * 返回本机证据和说明。时间缺失或回执异常时不猜测结果，待核对入口只处理本机已经受理的请求。
 */
function PlanEvidence({ project, entry, preview, reload }: {
  project: string; entry: ReleaseEntry; preview?: CenterProps['preview']; reload: () => void
}) {
  const p = entry.plan
  return (
    <div className="min-w-0 space-y-3 break-words text-[13px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong className="break-all">{p.version} · {releaseGoal(p)}</strong>
        {preview && entry.state !== 'unknown' && (
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => preview(p)}>打开预览并核对</button>
        )}
      </div>
      <div className="space-y-1 break-all text-muted">
        <div>完整提交 <code>{p.sha}</code></div>
        <div>仓库目标摘要 <code>{p.target}</code></div>
      </div>
      {entry.conflict && <Notice tone="warn">同一目标和版本还有其他提交，不能按原版本继续。请在预览中核对提交并改用其他版本号。</Notice>}
      {entry.state === 'unknown' ? <Notice tone="warn">本机回执与计划不一致，无法判断哪些步骤已完成。</Notice> : (
        <div className="space-y-1">
          <p>本地标签 · {entry.local ? '有核实记录' : '本机未核实'}</p>
          <p>远端标签 · {entry.remote ? '有核实记录' : p.push ? '本机未核实' : '不在计划内'}</p>
          <p>平台版本 · {entry.platform ? releaseStates[entry.state] : p.create_release ? '本机未核实' : '不在计划内'}</p>
          {entry.platform === 'pending' && (preview
            ? <ReconcileRelease project={project} plan={entry.id} reload={reload} />
            : <Notice tone="warn">平台请求结果未知。请先刷新记录，在具备权限的设备上核对本机仓库。</Notice>)}
          {entry.local && <p className="text-muted">本机核实记录时间 · {!entry.verified_at ? '旧回执未记录时间'
            : Number.isFinite(Date.parse(entry.verified_at)) ? new Date(entry.verified_at).toLocaleString() : '回执时间无效'}</p>}
        </div>
      )}
      <p className="whitespace-pre-wrap break-all">{p.notes || '未填写版本说明'}</p>
    </div>
  )
}

/** 接收 CenterProps（项目、仓库状态、刷新序号、可选预览及授权导航），返回发布中心。
 * 读取失败时标记上次快照并暂停续办。执行权限与仓库可读性分开判断，避免把权限问题误报为路径失效。
 */
export function ReleaseCenter({ projectId, selectedPlan, status, seq, preview, openCI, openDeploy, stats }: CenterProps) {
  const [data, setData] = useState<ReleaseCenterData>()
  const [selected, setSelected] = useState(selectedPlan || '')
  // 深链只选择不可变计划，消费导航后保留用户正在核对的条目，绝不自动打开执行预览。
  useLayoutEffect(() => {
    if (selectedPlan) {
      setQuery('')
      setSelected(selectedPlan)
    }
  }, [selectedPlan])
  const [query, setQuery] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const { visibility, isCurrent } = useResourceWindow()
  const [observed, setObserved] = useState('')
  // 保留选择以便恢复后只读重查。旧正文、回执和核对时间不能跨项目或可见周期使用。
  useLayoutEffect(() => {
    setData(undefined)
    setObserved('')
  }, [projectId, visibility])

  /** 无参数、无返回值。通知只触发本机记录重读，不打开执行预览或访问平台。 */
  const reload = () => setRefresh(value => value + 1)
  useSettingsChanged('git', reload)
  useLiveEvent(event => {
    if (event.type === 'projects.changed' || event.type === 'reset' || event.type === 'features.changed') reload()
  })
  useLayoutEffect(() => {
    // 计划切换、同步与手动刷新可能交错。窗口事件先于 React 清理请求，回执到达时还须同步核对可见周期。
    setLoading(true)
    setError('')
    if (!visibility) return
    const request = new AbortController()
    void releaseApi.center(projectId, selected, request.signal).then(
      result => {
        if (request.signal.aborted || !isCurrent()) return
        setData(result)
        setObserved(new Date().toLocaleString())
        setLoading(false)
      },
      failure => {
        if (request.signal.aborted || !isCurrent()) return
        // 选择无效、已撤权或项目消失时不能把历史正文当作离线副本。短时断连可保留当前窗口已核对的快照供只读查看。
        if (failure instanceof ReleaseSnapshotError || [400, 401, 403, 404, 410].includes(failure?.status)) {
          setData(undefined)
          setObserved('')
        }
        setError(failure.message || '版本记录读取失败')
        setLoading(false)
      },
    )
    return () => request.abort()
  }, [projectId, selected, refresh, seq, visibility])

  const filter = query.trim().toLowerCase()
  const shown = data?.entries.filter(({ plan }) =>
    [plan.version, plan.sha, plan.target].some(text => text.toLowerCase().includes(filter))) ?? []
  const active = selected && data?.selected === selected ? data.entries.find(item => item.id === selected) : undefined
  const ready = !!visibility && !loading && !error && !!data
  return (
    <div className="space-y-4">
      <Card title="版本计划" actions={<button type="button" className="ui-btn ui-btn-sm" onClick={reload}>刷新记录</button>}>
        <div className="space-y-3 text-[13px]">
          <p className="text-muted">计划随项目同步。本机回执只反映历史核实结果，实际运行版本请在部署中查看。</p>
          {loading && <p role="status">正在读取计划…</p>}
          {error && <Notice tone="warn">{error}{data && '。以下为 ' + observed + ' 读取的本机记录，暂时不能续办。'}</Notice>}
          {!!data?.unreadable && <Notice tone="warn">有 {data.unreadable} 条记录无法核对归属或内容，已跳过。</Notice>}
          {selected && ready && !active && <Notice tone="warn" action={<button type="button" className="ui-btn ui-btn-sm"
            onClick={() => setSelected('')}>清除选择</button>}>所选计划已不可用，请重新选择。</Notice>}
          {data && !data.entries.length && !data.unreadable && <p>还没有已确认的版本计划。</p>}
          {data && data.entries.length > 0 && (
            <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(14rem,2fr)_minmax(0,3fr)]">
              <div className="min-w-0 space-y-2">
                <input type="search" className="ui-input w-full" aria-label="筛选版本计划" placeholder="版本、提交或仓库目标" value={query}
                  onChange={event => { setQuery(event.target.value); setSelected('') }} />
                <div className="max-h-96 space-y-1 overflow-auto">
                  {shown.map(item => (
                    <button key={item.id} type="button" aria-pressed={selected === item.id} onClick={() => setSelected(item.id)}
                      className="block w-full space-y-1 rounded-lg border border-line p-3 text-left hover:bg-surface-2 aria-pressed:border-primary">
                      <span className="block break-all font-medium">{item.plan.version} · {releaseGoal(item.plan)}</span>
                      <span className="block break-all text-xs text-muted">{shortSha(item.plan.sha)} · 目标 {item.plan.target.slice(0, 10)} · 计划 {item.id.slice(0, 8)}</span>
                      <span className="block text-xs">{releaseStates[item.state]}{item.conflict && ' · 同名异提交'}</span>
                    </button>
                  ))}
                  {!shown.length && <p>没有匹配的计划。</p>}
                </div>
              </div>
              {active ? <PlanEvidence key={active.id} project={projectId} entry={active} reload={reload}
                preview={ready && status?.head_sha && preview ? plan => { if (isCurrent()) preview(plan) } : undefined} />
                : <p className="text-muted">选择计划查看完整提交、版本说明及分步回执。</p>}
            </div>
          )}
        </div>
      </Card>
      {/* 新建时丢弃按钮点击事件，只有从历史记录续办时才传入已有计划。 */}
      {status ? <ProjectVersion status={status} preview={preview ? () => preview() : undefined} />
        : <Notice tone="info">本机 Git 仓库尚不可用。仍可查看计划，创建或续办前请在项目设置中核对本机路径。</Notice>}
      <Card title="项目交付">
        <div className="space-y-3 text-[13px]">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>{openCI ? '在 CI 中核对运行对应的完整提交。' : '当前未提供 CI 入口。'}</span>
            {openCI && <button type="button" className="ui-btn ui-btn-sm" disabled={!!selected && (!ready || !active)}
              onClick={() => { if (isCurrent()) openCI(active?.plan) }}>{active ? `查看 ${shortSha(active.plan.sha)} 的 CI` : '查看 CI'}</button>}
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>{!openDeploy ? '部署入口未启用或已隐藏，版本计划仍可独立查看。'
              : stats ? `项目实例共 ${stats.total} 个，确认运行 ${stats.running} 个，异常 ${stats.bad} 个${stats.unknown === undefined ? '' : '，运行未知 ' + stats.unknown + ' 个'}。` : '部署摘要暂不可用。'}</span>
            {openDeploy && <button type="button" className="ui-btn ui-btn-sm" onClick={openDeploy}>查看实例与巡检</button>}
          </div>
        </div>
      </Card>
    </div>
  )
}
