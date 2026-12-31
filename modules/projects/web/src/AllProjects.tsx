/** 全部项目页面。展示设置、导航位置、批量选择和服务端预览各自维护生命周期。 */
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Archive, ArchiveRestore, CheckSquare, Download, FolderGit2, FolderPlus, Loader2, Plus, RefreshCw } from 'lucide-react'
import { api, EmptyState, Page, PageHeader } from './runtime'
import type { ProjectSummary } from './api'
import type { ProjectRunStats } from './contract'
import { groupOf, projectList, type ListSession, type ListView, type ProjectActivity, type ListRelease } from './projectList'
import { SavedProjectViews } from './SavedProjectViews'
import { ProjectListControls } from './ProjectListControls'
import { ProjectListRows } from './ProjectListRows'
import { ProjectGroups, useProjectGroups } from './ProjectGroups'
import { ProjectRecycle } from './ProjectRecycle'
import { FieldConflicts } from './FieldConflicts'
import { canPull, visibleSelection } from './batchTargets'
import { RepoBatchPanel } from './RepoBatchPanel'
import { ProjectBatchReceipt } from './ProjectBatchReceipt'
import { useProjectBatch } from './useProjectBatch'

/**
 * 接收 list（当前项目数组）与 path（本模块摘要路径），返回只属于该清单的索引、加载状态和重试入口。
 * 任务和发布分开读取，一方出错不影响另一方。清单切换后旧响应立即失效，避免在下一次请求返回前误用旧范围。
 */
function useListIndex<T extends { project_id: string }>(list: ProjectSummary[], path: string) {
  const [seq, setSeq] = useState(0)
  const [result, setResult] = useState<{ list: ProjectSummary[]; seq: number; items?: Map<string, T> }>()
  const empty = useMemo(() => new Map<string, T>(), [])
  useEffect(() => {
    if (!list.length) return
    const control = new AbortController()
    void api<T[]>(path, { signal: control.signal, cache: 'no-store', timeoutMs: 5000 })
      .then(items => {
        if (!control.signal.aborted) setResult({ list, seq, items: new Map(items.map(item => [item.project_id, item])) })
      })
      .catch(() => {
        if (!control.signal.aborted) setResult({ list, seq })
      })
    return () => control.abort()
  }, [list, path, seq])

  /** 无参数和返回值。仅重新读取当前索引，不自动重试或写入发布计划。 */
  function retry() {
    setSeq(n => n + 1)
  }
  const latest = result?.list === list && result.seq === seq ? result : undefined
  const state = !list.length ? 'ready' : !latest ? 'pending' : latest.items ? 'ready' : 'failed'
  return { items: latest?.items ?? empty, state, retry }
}

/**
 * 接收列表参数对象中的项目、筛选与授权回调，返回全部项目的 JSX.Element。操作错误由预览流程提示。
 * 选择范围取自本次渲染，不能让异步刷新或隐藏项扩大归档与拉取范围。
 */
export function AllProjects({
  list,
  session,
  archivedOnly = false,
  instanceStats,
  statsReady,
  stale,
  onOpen,
  onImport,
  onCreate,
  onCreateService,
  onRefresh,
  onReload,
  refreshing,
}: {
  list: ProjectSummary[]
  session: ListSession
  archivedOnly?: boolean
  instanceStats?: ReadonlyMap<string, ProjectRunStats>
  statsReady: boolean
  stale: boolean
  onOpen: (id: string) => void
  onImport?: () => void
  onCreate: () => void
  onCreateService?: () => void
  onRefresh: () => void
  onReload: () => Promise<void>
  refreshing: boolean
}) {
  const [view, setView] = useState<ListView>(() => session.view)
  const activity = useListIndex<ProjectActivity>(list, '/api/projects-hub/list-activity')
  const releases = useListIndex<ListRelease>(list, '/api/projects-hub/list-releases')
  const stats = useMemo(() => {
    const index = new Map(instanceStats)
    // 仅完整实例清单可以把缺项补为零。旧插槽未声明完整性时只能信任其显式提供的计数。
    if (statsReady) {
      for (const p of list) if (!index.has(p.id)) index.set(p.id, { total: 0, running: 0, bad: 0 })
    }
    return index
  }, [instanceStats, statsReady, list])
  /** 接收 patch（局部视图配置），无返回值。只保留本次会话的视图，手动筛选覆盖尚未完成的自动定位。 */
  function change(patch: Partial<ListView>) {
    session.anchor = undefined
    // 独立归档入口只处理已归档项目，重置筛选时也不能切到活动项目或扩大批量范围。
    session.view = { ...view, ...patch, archived: archivedOnly || (patch.archived ?? view.archived) }
    setView(session.view)
  }
  const [selecting, setSelecting] = useState(false)
  const [picked, setPicked] = useState<Set<string>>(() => new Set())
  const batch = useProjectBatch()
  const [repoBusy, setRepoBusy] = useState(false)
  const batchBusy = batch.busy || repoBusy
  const { run } = batch

  /** 接收 next（选中的完整视图），无返回值或异常。切换范围先退出批量模式，避免保留不可见目标。 */
  function applyView(next: ListView) {
    setPicked(new Set())
    setSelecting(false)
    change(next)
  }

  const groups = useProjectGroups(onReload)
  const { sections, total, shown } = useMemo(() => projectList(list, view, groups, stats, activity.items, releases.items),
    [list, view, groups.groups, groups.labels, groups.members, groups.loaded, groups.error, stats, activity.items, releases.items])
  const needsGroups = view.group !== '*' || view.layout === 'groups'
  const needsRelease = view.release !== 'any'
  const releaseMismatch = needsRelease && releases.state === 'ready' &&
    list.some(p => !!p.archived === view.archived && releases.items.get(p.id)?.updated_at !== p.updated_at)
  const pending = (needsRelease && releases.state === 'pending') || (needsGroups && !groups.loaded && !groups.error) ||
    (view.sort === 'activity' && activity.state === 'pending')
  const mismatch = needsGroups && groups.loaded && !groups.error &&
    list.some(p => !!p.archived === view.archived && groupOf(p, groups) === null)
  const blocked = stale || mismatch || releaseMismatch || (needsRelease && releases.state !== 'ready') || (needsGroups && (!groups.loaded || !!groups.error || groups.busy))
  const selected = useMemo(() => visibleSelection(shown, picked), [shown, picked])
  // 多仓库操作与快进共享折叠、项目组和勾选范围。未绑定项目仍显示单独的预检原因，不能静默扩大到其他仓库。
  const repositoryScope = selecting ? selected : shown
  const pullable = blocked ? [] : repositoryScope.filter(canPull)
  const current = useRef<{ archive: ProjectSummary[]; pull: ProjectSummary[] } | null>(null)
  useLayoutEffect(() => {
    // 确认框由宿主管理，列表卸载后仍可能收到确认。只向回调提供最后一次已提交渲染的目标。
    current.current = { archive: blocked ? [] : selected, pull: pullable }
    return () => { current.current = null }
  }, [blocked, selected, pullable])

  /** 接收 count（即将执行的项数），返回跨分页完整匹配范围和排除数量。已折叠或未选中、不可快进的项目绝不扩入目标。 */
  function impact(count: number): string {
    return `匹配 ${total} 个 · 折叠 ${total - shown.length} 个 · 其余排除 ${shown.length - count} 个 · 本次 ${count} 个`
  }
  const allSelected = shown.length > 0 && selected.length === shown.length

  // 输入搜索词、切换标签和实时刷新均可能移除目标。渲染和提交直接使用交集，随后清除隐藏选择。
  useEffect(() => {
    if (selected.length !== picked.size) setPicked(new Set(selected.map((p) => p.id)))
  }, [picked.size, selected])

  /** archive（boolean）指定归档方向，返回预览 Promise。仅明确失败的目标保持选中，登记待处理的本机写入不能重放。 */
  const runBatchArchive = (archive: boolean) =>
    run(archive ? 'archive' : 'unarchive', selected, async (items) => {
      const failed = items.filter((item) => item.outcome === 'failed').map((item) => item.id)
      setPicked(new Set(failed))
      setSelecting(failed.length > 0)
      await onReload()
    }, () => current.current?.archive ?? [], impact(selected.length))

  /** 接收 id（当前可见项目标识），无返回值。空选择不能暗示全选，过期快照不得发起新操作。 */
  const togglePick = (id: string) =>
    setPicked((cur) => {
      if (blocked || batchBusy) return cur
      const next = new Set(cur)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })

  if (list.length === 0)
    return (
      <EmptyState
        icon={FolderGit2}
        title="还没有项目"
        description={onImport ? '只需名称就能开始规划。已有代码可以导入本机目录、登记远端仓库或克隆到本机。' : '只需名称就能开始规划。当前环境不允许从仓库导入项目。'}
        action={
          <div className="flex flex-wrap gap-2">
            <FieldConflicts onReload={onReload} />
            <ProjectGroups projects={list} model={groups} stale={stale} />
            <ProjectRecycle onReload={onReload} groups={groups} />
            <button type="button" className="ui-btn ui-btn-primary" onClick={onCreate}>
              <Plus className="h-3.5 w-3.5" /> 新建空项目
            </button>
            {onImport && <button type="button" className="ui-btn" onClick={onImport}>
              <FolderPlus className="h-3.5 w-3.5" /> 导入项目
            </button>}
            {onCreateService && <button type="button" className="ui-btn" onClick={onCreateService}>
              <Plus className="h-3.5 w-3.5" /> 新建服务
            </button>}
          </div>
        }
      />
    )

  return (
    <Page>
      <PageHeader
        title={archivedOnly ? "已归档项目" : "项目"}
        description="组合条件需同时满足。批量操作仅包含当前展开的项目，提交前可预览范围。"
        actions={
          <>
            <FieldConflicts onReload={onReload} />
            <ProjectGroups projects={list} model={groups} stale={stale} />
            <ProjectRecycle onReload={onReload} groups={groups} />
            {pullable.length > 0 && (
              <button type="button" className="ui-btn" onClick={() => void run('pull_behind', pullable, onReload, () => current.current?.pull ?? [], impact(pullable.length))} disabled={batchBusy || !batch.canPull} title="预览当前范围内工作区干净且可快进的仓库">
                {batchBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />} 拉取落后仓库 ({pullable.length})
              </button>
            )}
            <button
              type="button"
              className={`ui-btn ${selecting ? 'border-primary text-primary' : ''}`}
              onClick={() => {
                setSelecting((v) => !v)
                setPicked(new Set())
              }}
            >
              <CheckSquare className="h-3.5 w-3.5" /> {selecting ? '退出多选' : '批量管理'}
            </button>
            {onCreateService && <button type="button" className="ui-btn" onClick={onCreateService} title="没有本地仓库的服务：Docker 镜像、纳管已有服务等">
              <Plus className="h-3.5 w-3.5" /> 新建服务
            </button>}
            <button type="button" className="ui-btn" onClick={onRefresh}>
              {refreshing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />} {refreshing ? '取消检查' : '刷新状态'}
            </button>
          </>
        }
      />
      {/* 活动索引刷新只影响顺序，不改变展开范围。分组和发布筛选未就绪时由 blocked 阻止预检与派发。 */}
      {!view.archived && <RepoBatchPanel visible={repositoryScope} scope={impact(repositoryScope.length)}
        blocked={blocked || batch.busy} reload={onReload} setBusy={setRepoBusy} />}
      <ProjectBatchReceipt batch={batch} disabled={repoBusy} visible={pullable} current={() => current.current?.pull ?? []} reload={onReload} />
      {!archivedOnly && <SavedProjectViews view={view} busy={batchBusy} apply={applyView} />}
      <ProjectListControls archivedOnly={archivedOnly} list={list} groups={groups} view={view} change={change} total={total} visible={shown.length} />
      {activity.state === 'pending' && <p role="status" className="text-xs text-muted">正在读取进行中任务…</p>}
      {(releases.state === 'failed' || releaseMismatch) && <p role="status" className="text-sm text-tone-warn">
        {releaseMismatch ? '发布记录与项目版本不一致。' : '本机发布记录暂不可用。'}{needsRelease && '已暂停当前筛选下的批量操作。'}
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => {
          releases.retry()
          if (releaseMismatch) void onReload()
        }}>重新核对</button>
      </p>}
      {activity.state === 'failed' && <p className="text-sm text-tone-warn" role="status">
        进行中任务暂不可用，最近活动仅包含项目编辑和提交。
        <button type="button" className="ui-btn ui-btn-sm" onClick={activity.retry}>重试</button>
      </p>}
      {selecting && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-hairline bg-surface px-3.5 py-2 text-[12.5px]">
          <span className="text-muted">跨全部分页匹配 {total} 个 · 已折叠 {total - shown.length} 个 · 展开未选 {shown.length - selected.length} 个 · 已选 {selected.length} 个</span>
          <button
            type="button"
            className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
            disabled={!shown.length || batchBusy || blocked}
            onClick={() => setPicked(allSelected ? new Set() : new Set(shown.map((p) => p.id)))}
          >
            {allSelected ? '取消全选' : '全选展开项'}
          </button>
          <div className="ml-auto flex items-center gap-1.5">
            {view.archived ? (
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={selected.length === 0 || batchBusy || blocked} onClick={() => void runBatchArchive(false)}>
                <ArchiveRestore className="h-3.5 w-3.5" /> 取消归档
              </button>
            ) : (
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={selected.length === 0 || batchBusy || blocked} onClick={() => void runBatchArchive(true)}>
                <Archive className="h-3.5 w-3.5" /> 批量归档
              </button>
            )}
          </div>
        </div>
      )}
      {mismatch && <p className="text-sm text-tone-warn" role="status">
        部分项目的分组尚未核实，已暂停批量操作。
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => void Promise.all([groups.load(), onReload()])}>重新核对</button>
      </p>}
      {groups.error && <p className="text-sm text-tone-warn" role="status">分组暂不可用。
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => void groups.load()}>重新加载分组</button></p>}
      <ProjectListRows sections={sections} shown={shown} session={session} view={view} groups={groups}
        stats={stats} tasks={activity.items} releases={releases.items} pending={pending} selecting={selecting} picked={picked}
        change={change} toggle={togglePick} open={onOpen} />
    </Page>
  )
}
