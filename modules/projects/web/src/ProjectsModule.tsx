/** 项目页面拥有研发入口和稳定的项目深链。可选运维页面由已挂载的导航插槽解析。 */
import { SlotPanels, useCapabilityAvailable } from '@workbench/shell'
import { PlanSubmission, TaskSubmission, useTaskDrafts } from './TaskDrafts'
import { ProjectDisplay, useDisplaySettings } from './ProjectDisplaySettings'
// 明确组件扩展名，避免在大小写不敏感的文件系统误选同名的纯函数文件。
import { useProjectShortcuts } from './ProjectShortcuts.tsx'
import { NewProjectDialog } from './NewProjectDialog'
import { ProjectRiskCard } from './ProjectRiskCard'
import { DevOverviewSection } from './DevOverviewSection'
import { RepositoryChecks, type CheckControl } from './RepositoryChecks'
import { DeferredSection, DetailBoundary } from './DeferredSection'
import { ProjectPreview } from './ProjectPreview'
import { projectAccessDenied, projectSummary } from './projectPages'
import { useProjectRecord } from './useProjectRecord'
import { useProjectVisits } from './useProjectVisits'
import { lazy, Suspense, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Archive, Trash2, ArrowLeft, CalendarDays, CheckSquare, Cloud, Flag, FolderPlus, FolderTree, FolderGit2, FolderOpen, GitBranch, LayoutDashboard, LayoutList, Loader2, Pin, Plus, Zap } from 'lucide-react'
import { CAP, readHash, useCapability, writeHash } from './runtime'
import { ProjectSidebar } from './ProjectSidebar'
import { ProjectRecyclePage } from './ProjectRecycle'
import { ShellLayout, useInShellFrame, type NavItem } from './runtime'
import { useRegisterCommands, useShell, type CommandItem } from './runtime'
import { openRefEvent, openTaskEvent, useLiveEvent, type LiveTask } from './runtime'
import type { PlanFocus } from './PlanTab'
import { Dialog } from './runtime'
import { EmptyState, Page, PageHeader } from './runtime'
import { isLocalNonGit, isRemoteRef, projectsApi, remoteApi, type CloneTask, type HubProject, type ProjectSummary } from './api'
import { CloneProgressView } from './CloneProgressView'
import { createService } from './hostLinks'
import { SectionPage, sectionNavItem, useNavSections } from './navSections'
import { invokeSection, localSection, projectDestination, projectReference, sectionItems, sectionOwner } from './navigationProtocol'
import type { ProjectsNavSection } from './contract'
import { TABS as DETAIL_TABS, type DetailTab } from './projectVisits'
import { useModuleLabel } from './runtime'
import { AllProjects } from './AllProjects'
import { defaultView, type ListSession } from './projectList'
import { ProjectsFooterSettings } from './FooterSettings'
import { agendaSession } from './agendaModel'
import { ProjectAgendaPage } from './ProjectAgenda'
import { AllTasksPage } from './AllTasksPage'

// 详情与导入仅在实际进入时加载。导航标签来自纯路由定义，不能因为旧书签需要标题就加载所有工作树面板。
const ProjectDetail = lazy(() => import('./ProjectDetail').then(m => ({ default: m.ProjectDetail })))
const ImportDialog = lazy(() => import('./ImportDialog').then((m) => ({ default: m.ImportDialog })))

// 旧版 overview 属于部署巡检。新默认键独立保留，部署异步加载后也不能抢占研发页面。
const DEVELOPMENT = 'development'
const ALL = 'all'
const TASKS = 'tasks'
const TODAY = 'today'
const MILESTONES = 'milestones'
const GROUPS = 'groups'
const ARCHIVED = 'archived'
const RECYCLE = 'recycle'
// 这些页面由项目模块直接提供。页签、旧书签、贡献区判定与详情读取使用同一个集合，避免把页面键当作项目标识查询。
const builtinPages = new Set([DEVELOPMENT, ALL, TASKS, TODAY, MILESTONES, GROUPS, ARCHIVED, RECYCLE])

/** 接收导航分区列表和页面键，返回匹配的分区和标签，未注册或命中内置页时返回空值。 */
function ownerOf(sections: ProjectsNavSection[], key: string): { section: ProjectsNavSection; nav: string; label: string } | null {
  return builtinPages.has(key) ? null : sectionOwner(sections, key)
}

const RECENT_MAX = 5

/** 接收 active（布尔值，标识页面是否激活），返回项目侧栏和当前页面。
 * 加载失败时保留可用的入口和重试操作。宿主未授权时不挂载导入表单，仍可新建空项目。
 */
export function ProjectsModule({ active }: { active: boolean }) {
  const { notify, setModule, module: shellModule } = useShell()
  const inFrame = useInShellFrame()
  const [consoleDock, setConsoleDock] = useState<HTMLDivElement | null>(null)
  const moduleLabel = useModuleLabel()
  const canCreateService = useCapabilityAvailable('deploy.open_service_editor.v1')
  const canImport = useCapability(CAP.fileBrowser).available
  const [listFailed, setListFailed] = useState('')
  const [loadedAt, setLoadedAt] = useState('')
  const [list, setList] = useState<ProjectSummary[] | null>(null)
  const [preview, setPreview] = useState<ProjectSummary[]>([])
  const [denied, setDenied] = useState(false)
  const [sel, setSelState] = useState<string>(() => {
    const h = readHash()
    return h.module === 'projects' && h.tab ? h.tab : DEVELOPMENT
  })
  const [creating, setCreating] = useState(false)
  const [importing, setImporting] = useState(false)
  // 文件能力同时约束目录扫描、批量导入和远端导入。撤权后清掉打开意图，恢复能力不自动重建表单。
  useEffect(() => {
    if (!canImport) setImporting(false)
  }, [canImport])
  const [viewedCloneTask, setViewedCloneTask] = useState<CloneTask | null>(null)
  // 仅在当前项目计划中消费指定的任务或里程碑引用。
  const [focus, setFocus] = useState<(PlanFocus & { projectId: string }) | null>(null)
  const focusSeq = useRef(0)
  const consumeFocus = useCallback((seq: number) => {
    setFocus((f) => (f && f.seq === seq ? null : f))
  }, [])
  const wasActive = useRef(active)
  useEffect(() => {
    if (wasActive.current && !active) setFocus(null)
    wasActive.current = active
  }, [active])
  const [refreshing, setRefreshing] = useState(false)

  // 记录一次跳转的来源，支持跨模块链接和项目内的返回操作。
  const [back, setBack] = useState<{ module?: string; sel?: string; tab?: DetailTab } | null>(null)
  // 目录直达项目的详情加载可能晚于下一次跳转。返回位置必须来自同一个项目，不能借用上个项目的页签。
  const detailTab = useRef<{ id: string; tab: DetailTab } | null>(null)
  const here = useRef({ module: shellModule, sel })
  here.current = { module: shellModule, sel }
  // 宿主监听器可能先完成模块切换，本次事件循环内暂存原模块，供随后到达的页面定位事件读取。
  const entry = useRef<{ last: string; from?: string }>({ last: shellModule })
  if (entry.current.last !== shellModule) entry.current = { last: shellModule, from: shellModule === 'projects' ? entry.current.last : undefined }
  useEffect(() => {
    if (!entry.current.from) return
    const t = setTimeout(() => (entry.current.from = undefined), 0)
    return () => clearTimeout(t)
  }, [shellModule])
  const remember = useCallback(() => {
    const h = here.current
    const from = h.module !== 'projects' ? h.module : entry.current.from
    if (from) setBack({ module: from })
    else setBack({ sel: h.sel, tab: detailTab.current?.id === h.sel ? detailTab.current.tab : undefined })
  }, [])

  // 同一挂载周期内禁止解锁。即使迟到的成功回执先于下一次渲染到达，也不能重新导航或恢复目录。
  const sessionLost = useRef(false)
  const sectionsRef = useRef<ProjectsNavSection[]>([])
  const select = useCallback((id: string) => {
    if (sessionLost.current) return
    setFocus(null)
    setSelState(id)
    writeHash('projects', id)
  }, [])
  // 部署与本机服务通过导航插槽提供页面，未装配时项目入口仍可独立使用。
  const navigate = useCallback(
    (key: string, opts?: { jump?: boolean }) => {
      if (sessionLost.current) return
      const h = here.current
      if (h.module !== 'projects' || entry.current.from || (opts?.jump !== false && h.sel !== key)) remember()
      setModule('projects')
      select(key)
    },
    [setModule, select, remember],
  )
  const openProject = useCallback(
    (id: string, ref?: string) => {
      if (sessionLost.current) return
      if (here.current.module !== 'projects' || here.current.sel !== (id || ALL)) remember()
      setModule('projects')
      select(id || ALL)
      if (id && ref) setFocus({ projectId: id, ref, seq: ++focusSeq.current })
    },
    [setModule, select, remember],
  )
  const navPayload = useMemo(
    () => ({
      active,
      selected: sel,
      projectSelected: !!list?.some((p) => p.id === sel),
      // 导航只展示名称，不能把完整目录、构建配置或仓库凭据广播给所有插槽贡献者。
      projects: (list || []).map(({ id, name }) => ({ id, name })),
      navigate,
      openProject,
    }),
    [active, sel, list, navigate, openProject],
  )
  // 多次刷新可能乱序返回。仅最新请求可以改变可见集合，避免旧结果恢复已归档的项目。
  const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const listSeq = useRef(0)
  const listRequest = useRef<AbortController | null>(null)
  /** 无参数和返回值。项目接口确认拒绝后同步阻止旧回调，再由草稿管理器清除密钥并通知同一工作区。 */
  const denyAccess = useCallback(() => {
    sessionLost.current = true
    setDenied(true)
  }, [])
  /** 无参数，返回本轮分页读取 Promise。后续刷新会取消旧请求，任何一页失败都不把残缺目录交给批量操作。 */
  const load = useCallback(async () => {
    if (sessionLost.current) return
    const seq = ++listSeq.current
    setPreview([])
    try {
      listRequest.current?.abort()
      const control = new AbortController()
      listRequest.current = control
      // 第一页的只读入口与完整列表分开保存。操作范围、插槽和命令面板只读最终收齐的列表。
      const next = await projectsApi.pagedProjects(control.signal, items => {
        if (!sessionLost.current && seq === listSeq.current && !control.signal.aborted) setPreview(items)
      })
      if (sessionLost.current || seq !== listSeq.current) return
      setPreview([])
      setList(next)
      setLoadedAt(new Date().toLocaleString())
      setListFailed('')
    } catch (e) {
      if (sessionLost.current || seq !== listSeq.current) return
      // 本地宿主可以在外网断开时正常运行。仅根据项目接口的实际结果区分断连、权限与业务错误。
      const failure = e as { status?: number; timeout?: boolean }
      setPreview([])
      if (projectAccessDenied(e)) return denyAccess()
      setListFailed(e instanceof TypeError || failure?.timeout
        ? '暂时无法连接工作台宿主，请检查服务和本机网络。'
        : e instanceof Error ? e.message : '项目列表读取失败。')
    }
  }, [denyAccess])
  const drafts = useTaskDrafts(list, load, denied)
  const locked = denied || drafts.workspaceScope === ''
  const { host: sectionHost, sections } = useNavSections(navPayload, drafts.workspaceScope, locked)
  // 只刷新已提交渲染的提供方，未完成的并发渲染不能提前替换正在执行的导入回调。
  useLayoutEffect(() => {
    sectionsRef.current = sections
    return () => { sectionsRef.current = [] }
  }, [sections])
  /** 无参数和返回值。项目更新已完成，每个扩展独立刷新，某个回调失败不能中断后续回调或诱导重复导入。 */
  const refreshSections = useCallback(() => {
    for (const section of sectionsRef.current) {
      if (section.refresh) invokeSection(() => section.refresh?.(), () => notify('项目已更新，部分扩展未能刷新', true))
    }
  }, [notify])
  const { visits, visit } = useProjectVisits(drafts.workspaceScope)
  // 退出工作台时清空旧身份的可见摘要，取消仍在读的后续页。未取得草稿能力的普通在线客户端继续使用目录。
  useLayoutEffect(() => {
    if (!locked) return
    sessionLost.current = true
    listSeq.current++
    listRequest.current?.abort()
    clearTimeout(reloadTimer.current ?? undefined)
    setList(null)
    setPreview([])
    setListFailed('')
    setViewedCloneTask(null)
    setBack(null)
    setCreating(false)
    setImporting(false)
  }, [locked])
  // 仅当前工作区的模块实例保留列表位置，退出身份后不能把上个用户的搜索词和项目标识带给下一位。
  const sessions = useMemo<{
    today: ReturnType<typeof agendaSession>
    milestones: ReturnType<typeof agendaSession>
    archived: ListSession
    groups: ListSession
    all: ListSession
    services: ListSession
  }>(() => ({
    today: agendaSession(), milestones: agendaSession(),
    archived: { view: { ...defaultView(), archived: true } },
    groups: { view: { ...defaultView(), layout: 'groups' } },
    all: { view: defaultView() }, services: { view: defaultView(true) },
  }), [drafts.workspaceScope])
  /** 接收 id（组标识、空串表示未分组、星号表示全部），无返回值。进入新的组合范围时清除旧位置，保留全部项目页的独立筛选。 */
  const openGroup = useCallback((id: string) => {
    sessions.groups.view = { ...defaultView(), layout: 'groups', group: id }
    sessions.groups.anchor = undefined
    navigate(GROUPS)
  }, [sessions, navigate])
  const selected = (list ?? preview).find(p => p.id === sel)
  // 仅记住当前已经解析过的页面键，不缓存扩展组件、页面标题或业务数据。卸载后避免把原路由误发为项目详情请求。
  const lastPage = useRef<string | null>(null)
  const destination = projectDestination(sel, builtinPages, !!selected, sections, lastPage.current)
  const owner = destination.kind === 'extension' ? destination.owner : null
  useLayoutEffect(() => {
    lastPage.current = !locked && (destination.kind === 'extension' || destination.kind === 'missing') ? sel : null
    // 地址栏、后退和宿主切换不会经过 select。离开后不能在下次重访时回放尚未被面板领取的定位。
    if (focus && (locked || focus.projectId !== sel)) setFocus(null)
    if (locked || detailTab.current?.id !== sel) detailTab.current = null
  }, [locked, sel, destination.kind, focus])
  // 旧项目链接与首批入口可直接按标识打开，不等待全目录。旧 services 链接仍可回退到本地项目列表。
  const projectRoute = destination.kind === 'project'
  const detail = useProjectRecord(active && projectRoute && !locked ? sel : '', selected, !!list && !selected, denyAccess)
  const current = detail.current
  // 只接收已挂载详情的报告，列表刷新、归档与授权变化本身不算访问。
  const trackable = useRef<string | undefined>(undefined)
  trackable.current = active && current && !current.archived ? current.id : undefined
  /** 接收 t（详情页签）和 ref（可选计划项标识），无返回值。切走后收到的旧回调不得污染新项目。 */
  const onDetailTab = useCallback((t: DetailTab, ref?: string) => {
    if (here.current.sel !== sel) return
    detailTab.current = { id: sel, tab: t }
    if (trackable.current === sel) visit(sel, t, ref)
  }, [sel, visit])
  useEffect(() => {
    void load()
    // 连接变化仅重读列表，不在此处触发写入、脚本执行或草稿补交。
    window.addEventListener('online', load)
    window.addEventListener('offline', load)
    return () => {
      listSeq.current++
      listRequest.current?.abort()
      if (reloadTimer.current) clearTimeout(reloadTimer.current)
      window.removeEventListener('online', load)
      window.removeEventListener('offline', load)
    }
  }, [load])

  // 工作台提醒可通过项目标识直接进入详情，重新激活时以浏览器地址为准。
  useEffect(() => {
    if (!active) return
    const h = readHash()
    if (h.module === 'projects' && h.tab && h.tab !== sel) {
      setSelState(h.tab)
      writeHash('projects', h.tab)
    } else writeHash('projects', sel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])
  useEffect(() => {
    const on = () => {
      const h = readHash()
      if (h.module !== 'projects') return
      if (here.current.module !== 'projects' || entry.current.from || here.current.sel !== (h.tab || DEVELOPMENT)) remember()
      setSelState(h.tab || DEVELOPMENT)
      // 旧部署书签解析后回填统一项目地址。
      if (!window.location.hash.startsWith('#projects')) writeHash('projects', h.tab)
    }
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])

  // 宿主先改变地址，再异步投递实体引用。只有当前地址可以决定项目，事件不得覆盖后来的导航。
  useEffect(() => {
    /** 接收 e（Event，宿主定位事件），无返回值。消息格式不符、访问失效或用户已离开目标时静默丢弃。 */
    const on = (e: Event) => {
      if (locked) return
      const target = projectReference((e as CustomEvent<unknown>).detail, readHash())
      if (!target) return
      // 首次挂载时排队的事件可能比 hashchange 先到，使用已核实的当前地址同步选择。
      if (here.current.sel !== target.projectId) {
        remember()
        setSelState(target.projectId)
      }
      setFocus({ ...target, seq: ++focusSeq.current })
    }
    const refEv = openRefEvent()
    window.addEventListener(refEv, on)
    return () => window.removeEventListener(refEv, on)
  }, [locked, remember])

  // 宿主任务栏仅恢复已有克隆任务窗口。撤权和下一次打开都会中止上次读取，后台克隆本身不受影响。
  useLayoutEffect(() => {
    if (locked) return
    let pending: AbortController | undefined
    /** 接收 e（Event，宿主任务栏事件），无返回值。仅当前请求可打开日志或提示失败，授权失效时撤下工作区。 */
    const on = async (e: Event) => {
      const t = (e as CustomEvent<LiveTask>).detail
      if (sessionLost.current || t?.module !== 'projects' || t.kind !== 'clone' || !t.id) return
      pending?.abort()
      const control = new AbortController()
      pending = control
      try {
        const res = await remoteApi.cloneTask(t.id, 0, control.signal)
        if (!control.signal.aborted && !sessionLost.current && res.task.id === t.id) setViewedCloneTask(res.task)
      } catch (error) {
        if (control.signal.aborted || sessionLost.current) return
        if (projectAccessDenied(error)) return denyAccess()
        notify(error instanceof Error ? error.message : '克隆任务暂时无法读取', true)
      }
    }
    const taskEv = openTaskEvent()
    window.addEventListener(taskEv, on)
    return () => {
      pending?.abort()
      window.removeEventListener(taskEv, on)
    }
  }, [locked, denyAccess, notify])

  useLiveEvent((m) => {
    if (sessionLost.current) return
    const fromTask = m.type.startsWith('task.') && m.task?.module === 'projects'
    if (m.type !== 'projects.changed' && m.type !== 'reset' && !fromTask) return
    if (reloadTimer.current) clearTimeout(reloadTimer.current)
    reloadTimer.current = setTimeout(load, 400)
  })

  const checks = useRef<CheckControl | null>(null)
  /** 无参数，无返回值。侧栏与列表共用同一个请求，执行中再次点击只取消本页的订阅。 */
  const refreshAll = () => {
    if (refreshing) checks.current?.cancel()
    else checks.current?.start()
  }

  /** 接收 p（已确认的完整项目），无返回值。详情独立接受写入回执，目录仅更新摘要，不把单项补丁当作全部项目。 */
  const upsert = useCallback((p: HubProject) => {
    if (sessionLost.current) return
    const summary = projectSummary(p)
    setList((l) => {
      if (!l) return null
      const i = l.findIndex((x) => x.id === p.id)
      if (i < 0) return [...l, summary].sort((a, b) => a.name.localeCompare(b.name))
      const n = l.slice()
      n[i] = summary
      return n
    })
  }, [])

  /** 接收 project（单项保存回执），无返回值。离开原页面后丢弃旧回调，正在分页时按新代数重新读取。 */
  const onProjectChanged = useCallback((project: HubProject) => {
    if (here.current.sel !== project.id || here.current.module !== 'projects' || sessionLost.current) return
    detail.accept(project)
    upsert(project)
    if (!list) void load()
  }, [detail.accept, upsert, list, load])

  const visible = useMemo(() => (list || []).filter((p) => !p.archived), [list])
  const allTags = useMemo(() => {
    const s = new Set<string>()
    for (const p of list || []) for (const t of p.tags || []) s.add(t)
    return Array.from(s).sort((a, b) => a.localeCompare(b))
  }, [list])
  // 预设仅作用于入口投影。保留完整的插槽注册、深链所有权和装配结果，避免隐藏操作清空编辑上下文。
  // 部分手机浏览器没有加密草稿能力。显示偏好只依赖已授权的项目接口，退回挂载期间的内存标识，
  // 不把它当作草稿身份、写入存储或发送给服务端。登录失效时和普通工作区一样立即停用。
  const transientScope = useId()
  const preferenceScope = active && !locked ? drafts.workspaceScope ?? (globalThis.crypto?.subtle ? '' : transientScope) : ''
  const display = useDisplaySettings(preferenceScope)
  const showOperations = !display.hidden.has('operations')
  const nav = useMemo<NavItem[]>(() => {
    // 内置页面和现有项目保留自己的导航标识。扩展间同名、缺少锚点和循环引用都不能复制入口或吞掉项目。
    const reserved = new Set(builtinPages)
    for (const project of list ?? []) reserved.add(project.id)
    const { lead, ordered } = sectionItems(showOperations ? sections : [], reserved)
    const items: NavItem[] = [{ id: DEVELOPMENT, label: '研发概览', icon: LayoutDashboard }]
    items.push(...lead.map(sectionNavItem))
    items.push({ id: ALL, label: '全部项目', icon: LayoutList })
    items.push({ id: GROUPS, label: '项目分组', icon: FolderTree })
    items.push({ id: TODAY, label: '今日截止', icon: CalendarDays })
    items.push({ id: TASKS, label: '全部任务', icon: CheckSquare })
    items.push({ id: MILESTONES, label: '里程碑', icon: Flag })
    const toProjectNav = (p: ProjectSummary, section: string): NavItem => {
      const g = p.git
      const remoteOnly = isRemoteRef(p)
      const localPlain = isLocalNonGit(p)
      const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
      return {
        id: p.id,
        label: p.name,
        icon: p.pinned ? Pin : remoteOnly ? Cloud : p.git?.is_repo ? GitBranch : localPlain ? FolderOpen : FolderGit2,
        section,
        badge: g?.ahead || undefined,
        alert: !remoteOnly && !!g?.error,
        dot: dirty > 0,
      }
    }
    const pinnedList = visible.filter((p) => p.pinned).sort((a, b) => a.name.localeCompare(b.name))
    const pinnedSet = new Set(pinnedList.map((p) => p.id))
    for (const p of pinnedList) items.push(toProjectNav(p, '置顶项目'))
    // 只列实际访问过的项目。置顶项已有独立入口，不能用字母序或后台刷新的仓库补足数量。
    const nonPinned = visible.filter((p) => !pinnedSet.has(p.id))
    const byId = new Map(nonPinned.map((p) => [p.id, p]))
    const shown: ProjectSummary[] = []
    for (const { id } of visits) {
      const p = byId.get(id)
      if (p && shown.length < RECENT_MAX) shown.push(p)
    }
    const cur = byId.get(sel)
    for (const p of shown) items.push(toProjectNav(p, '最近项目'))
    if (cur && !shown.includes(cur)) items.push(toProjectNav(cur, '当前项目'))
    // 已选中的归档项目仍可返回，但不参与最近项目排序。
    const archived = (list || []).find((p) => p.id === sel && p.archived)
    if (archived)
      items.push({
        id: archived.id,
        label: archived.name,
        icon: FolderGit2,
        section: '已归档',
      })
    items.push(...ordered.map(sectionNavItem))
    items.push({ id: ARCHIVED, label: '已归档项目', section: '项目管理', icon: Archive, badge: (list?.length ?? 0) - visible.length || undefined })
    items.push({ id: RECYCLE, label: '项目回收站', section: '项目管理', icon: Trash2 })
    return items
  }, [visible, list, sel, visits, sections, showOperations])

  /** 无参数和返回值。跨项目快速添加仍复用全部任务页的归属选择和草稿提交，不执行任何写操作。 */
  const openAllTasks = useCallback(() => navigate(TASKS), [navigate])
  const shortcuts = useProjectShortcuts({
    scope: owner ? '' : preferenceScope,
    hidden: display.hidden, current: current?.id ?? selected?.id, projects: list ? visible : null, open: openProject, allTasks: openAllTasks,
  })
  const commands = useMemo<CommandItem[]>(
    () => locked ? [] : [
      ...shortcuts.commands,
      ...[
        { id: TODAY, title: '查看今日截止的任务与里程碑', icon: CalendarDays },
        { id: MILESTONES, title: '查看跨项目里程碑', icon: Flag },
        { id: ARCHIVED, title: '查看已归档项目', icon: Archive },
        { id: RECYCLE, title: '打开项目回收站', icon: Trash2 },
        { id: GROUPS, title: '按分组查看项目', icon: FolderTree },
      ].map(item => ({ ...item, id: 'projects.' + item.id, category: '项目', module: 'projects' as const, run: () => select(item.id) })),
      ...(display.open ? [{ id: 'projects.display-options', category: '项目', title: '项目功能预设与显示设置',
        icon: LayoutList, module: 'projects' as const, run: display.open }] : []),
      {
        id: 'projects.development',
        category: '项目',
        title: '前往研发概览',
        icon: LayoutDashboard,
        module: 'projects',
        run: () => select(DEVELOPMENT),
      },
      {
        id: 'projects.empty',
        category: '项目',
        title: '新建空项目',
        icon: Plus,
        module: 'projects',
        run: () => setCreating(true),
      },
      ...(canImport ? [{
        id: 'projects.import',
        category: '项目',
        title: '导入项目（本地 / Git URL / GitHub / 自建 Git）',
        icon: FolderPlus,
        module: 'projects' as const,
        run: () => setImporting(true),
      }] : []),
      ...visible.map((p) => ({
        id: 'projects.open.' + p.id,
        category: '项目',
        title: `打开项目 ${p.name}`,
        icon: GitBranch,
        module: 'projects',
        run: () => select(p.id),
      })),
    ],
    [locked, visible, select, shortcuts.commands, display.open, canImport],
  )
  useRegisterCommands('projects', commands)

  // 在所有钩子之后一次卸载侧栏、检查流、扩展和弹窗。只隐藏正文会让挂到页面根节点的表单继续显示并接收输入。
  if (locked) return active
    ? <p role="alert" className="p-4 text-sm text-tone-warn">项目访问已失效，请重新登录后刷新。</p>
    : null

  // 激活状态变化时保持贡献者的挂载位置，避免一次普通的模块切换触发两轮注册和统计读取。
  if (!active) return <ProjectDisplay.Provider value={display.hidden}>
    <PlanSubmission.Provider value={drafts.plan}>
      <TaskSubmission.Provider value={drafts.submit}>{sectionHost}</TaskSubmission.Provider>
    </PlanSubmission.Provider>
  </ProjectDisplay.Provider>
  /** 接收 id（侧栏目标标识），无返回值。直接选取新入口才清除上一次跳转来源。 */
  const pick = (id: string) => {
    setBack(null)
    select(id)
  }
  /** 无参数、无返回值。返回项目时恢复具体页签，返回列表时由该入口的会话恢复焦点。 */
  const goBack = () => {
    if (!back) return
    setBack(null)
    if (back.module) {
      setModule(back.module as any)
      return
    }
    const to = back.sel || ALL
    select(to)
    if (back.tab && list?.some((p) => p.id === to)) setFocus({ projectId: to, ref: 'tab:' + back.tab, seq: ++focusSeq.current })
  }
  const backLabel = !back
    ? ''
    : back.module
    ? moduleLabel(back.module)
    : !back.sel || back.sel === ALL
    ? '全部项目'
    : (() => {
        const p = list?.find((x) => x.id === back.sel)
        if (p) return back.tab && back.tab !== 'overview' ? `${p.name} · ${DETAIL_TABS.find((t) => t.value === back.tab)?.label || ''}` : p.name
        return ownerOf(sections, back.sel)?.label || nav.find((n) => n.id === back.sel)?.label || '上一页'
      })()
  const navActive = projectRoute || builtinPages.has(sel) ? sel : owner ? owner.nav : ALL
  const sideActions = showOperations ? sections.flatMap((x) => x.actions || []) : []
  const footerExtra = showOperations ? sections.map((section, index) => section.footer && (
    <DetailBoundary key={index} message="扩展设置暂不可用">
      <Suspense fallback={null}>{section.footer}</Suspense>
    </DetailBoundary>
  )).filter(Boolean) : []
  // 本机运行只接收当前项目的路径与显示名，切换项目时不复用其他项目的配置。
  const localRuntime = current
    ? localSection(sections, { id: current.id, name: current.name, local_dir: current.local_dir },
        () => notify('本机运行入口未确认，请先核对服务状态', true))
    : undefined
  const deploySection = sections.find((x) => x.deployTab)

  return (
    <ProjectDisplay.Provider value={display.hidden}>
    <PlanSubmission.Provider value={drafts.plan}>
    <TaskSubmission.Provider value={drafts.submit}>
      {sectionHost}
      <ShellLayout
        bleed={inFrame}
        actions={
          <div className="grid grid-cols-2 gap-2">
            <button type="button" onClick={() => setCreating(true)} className="ui-btn" title="新建空项目，无需绑定仓库">
              <Plus className="h-3.5 w-3.5 shrink-0" /> <span className="truncate">新建项目</span>
            </button>
            {canImport && <button type="button" onClick={() => setImporting(true)} className="ui-btn ui-btn-primary" title="添加本地目录/二进制文件（无需 Git）、扫描 Git 仓库或从远程平台导入">
              <FolderPlus className="h-3.5 w-3.5 shrink-0" /> <span className="truncate">导入项目</span>
            </button>}
            {sideActions.map((a, index) => {
              const Icon = a.icon || Zap
              return (
                <button key={a.id + '/' + index} type="button" className="ui-btn" title={a.title}
                  onClick={() => invokeSection(a.run, () => notify('扩展操作未确认，请先核对实际状态', true))}>
                  <DetailBoundary message={null}><Suspense fallback={null}><Icon className="h-3.5 w-3.5 shrink-0" /></Suspense></DetailBoundary>
                  <span className="truncate">{a.label}</span>
                </button>
              )
            })}
          </div>
        }
        nav={<ProjectSidebar key={drafts.workspaceScope} items={nav} projects={list} active={navActive} onSelect={pick} />}
        footer={<ProjectsFooterSettings onDisplay={display.open} onShortcuts={shortcuts.help} extra={footerExtra.length ? <>{footerExtra}</> : undefined} refreshing={refreshing} onRefreshAll={() => void refreshAll()} onOpenOverview={showOperations && ownerOf(sections, 'overview') ? () => pick('overview') : undefined} />}
      >
        <div className={inFrame ? 'ui-vivid flex h-full min-h-0 flex-col' : 'ui-vivid'} ref={shortcuts.root}>
        <div className={inFrame ? 'min-h-0 flex-1 overflow-y-auto px-3.5 pb-8 pt-4 sm:px-6 sm:pb-14 sm:pt-8 lg:px-10' : undefined}>
        <div className={inFrame ? 'mx-auto w-full max-w-7xl' : undefined}>
        {display.panel}
        {owner && !showOperations && <div role="status" className="mb-3 flex flex-wrap items-center gap-2 text-[13px] text-muted">
          运维侧栏已隐藏，当前页面仍可使用。
          <button type="button" className="ui-btn ui-btn-sm" onClick={display.open}>功能预设</button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => pick(DEVELOPMENT)}>回到研发概览</button>
        </div>}
        {shortcuts.overlay}
        {/* 常驻检查器与全部任务、回收站是同级节点。保留身份切换时的重建语义，同时避免复用页面键。 */}
        <RepositoryChecks key={JSON.stringify(['repository-checks', drafts.workspaceScope])} ref={checks} list={list} current={current?.id} busy={setRefreshing} reload={load} />
        {back && (
          <button type="button" onClick={goBack} className="mb-4 inline-flex items-center gap-1 text-[13px] text-muted hover:text-ink">
            <ArrowLeft className="h-3.5 w-3.5" /> 返回 {backLabel}
          </button>
        )}
        {!owner && drafts.inbox}
        {listFailed && !owner && (
          <div role="alert" className="mb-3 flex items-center gap-3 text-[13px] text-tone-warn">
            {listFailed} {list ? '当前显示上次读取的项目（' + loadedAt + '）。' : '尚未取得项目列表。'}
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load()}>重试</button>
          </div>
        )}
        {(sel === DEVELOPMENT || sel === ALL) && (
          <ProjectPreview items={preview} complete={list} recent={visits.map(v => v.id)} open={openProject} />
        )}
        {detail.failed && projectRoute && (
          <div role="alert" className="mb-3 flex flex-wrap items-center gap-2 text-sm text-tone-warn">
            {detail.failed} {current && detail.loadedAt && '当前显示上次读取的详情（' + detail.loadedAt + '）。'}
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => void detail.retry()}>重试详情</button>
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => pick(ALL)}>全部项目</button>
          </div>
        )}
        {sel === DEVELOPMENT ? (
          <Page>
            <PageHeader title="研发概览" description="回到上次查看的位置，核对任务、仓库改动和里程碑进度。" />
            <DevOverviewSection stale={!!listFailed} key={drafts.workspaceScope}
              onToday={() => navigate(TODAY)} onMilestones={() => navigate(MILESTONES)} onGroup={openGroup}
              risks={active && list && <ProjectRiskCard key={drafts.workspaceScope} scope={drafts.workspaceScope}
                projects={list} stale={!!listFailed} stats={deploySection?.projectStats} ready={!!deploySection?.projectStatsReady}
                canDeploy={!!deploySection} onOpen={openProject} />}
              visits={visits} canDeploy={!!deploySection} canUseServices={sections.some(section => !!section.localRuntime)} projects={list ? visible : null} onReload={load} onOpenProject={openProject} onOpenProjects={() => navigate(ALL)} onOpenTasks={() => navigate(TASKS)} />
            {list && !display.hidden.has('extensions') && <DeferredSection>
              <div data-project-key-scope="external" className="contents">
                <SlotPanels slot="projects.overview.sections" payload={{ openProject, openProjects: () => navigate(ALL) }} />
              </div>
            </DeferredSection>}
          </Page>
        ) : owner ? (
          <DetailBoundary key={sel} message="这个扩展页面暂时无法打开，可重试或从侧栏返回研发概览。">
            <Suspense fallback={<p role="status" className="text-sm text-muted">正在加载扩展页面…</p>}>
              <SectionPage section={owner.section} pageKey={sel} />
            </Suspense>
          </DetailBoundary>
        ) : destination.kind === 'missing' ? (
          <EmptyState icon={LayoutDashboard} title={destination.title}
            description="对应功能未加载、已停用或暂时无法打开。页面就绪后会自动显示，也可以先返回研发概览。"
            action={<button type="button" className="ui-btn" onClick={() => pick(DEVELOPMENT)}>研发概览</button>} />
        ) : current ? (
          <DetailBoundary key={current.id}>
          <Suspense fallback={<p role="status" className="text-sm text-muted">正在打开项目…</p>}>
          <ProjectDetail
            key={current.id}
            project={current}
            consoleDock={inFrame ? consoleDock : undefined}
            suggestedTags={allTags}
            onDisplay={display.open}
            focus={focus?.projectId === current.id ? focus : null}
            onConsumeFocus={consumeFocus}
            onTab={onDetailTab}
            onChanged={onProjectChanged}
            reloadProjects={load}
            openExisting={id => openProject(id, 'tab:settings')}
            onRecycled={() => {
              // 只在服务端提交后移除原目标，立即失效先前列表请求，避免回收最后一个项目后没有恢复入口。
              ++listSeq.current
              setList(previous => previous?.filter(item => item.id !== current.id) ?? null)
              pick(ALL)
              void load()
            }}
            local={localRuntime}
            deploymentStats={deploySection?.projectStats?.get(current.id) ??
              (deploySection?.projectStatsReady ? { total: 0, running: 0, bad: 0 } : undefined)}
            renderDeploy={deploySection ? (f, extras) =>
              deploySection?.deployTab?.({
                // 只交付编辑所需的初始字段与版本，仓库快照、关联账号及默认环境变量不进入插槽。
                project: {
                  id: current.id, name: current.name, slug: current.slug, description: current.description,
                  local_dir: current.local_dir, updated_at: current.updated_at,
                },
                onChanged: () => {
                  load()
                  refreshSections()
                },
                focusRef: f?.ref,
                focusSeq: f?.seq,
                ...extras,
              }) ?? null : undefined
            }
          />
          </Suspense>
          </DetailBoundary>
        ) : projectRoute ? (
          detail.failed ? null : <p role="status" className="text-sm text-muted">正在读取项目详情…</p>
        ) : sel === RECYCLE ? (
          <ProjectRecyclePage key={drafts.workspaceScope} onReload={load} />
        ) : sel === TODAY || sel === MILESTONES ? (
          <ProjectAgendaPage key={JSON.stringify([sel, drafts.workspaceScope])} view={sel} session={sessions[sel]}
            projects={visible} onOpen={openProject} />
        ) : list === null && listFailed ? null : list === null ? (
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 加载中…
          </div>
        ) : sel === TASKS ? (
          <AllTasksPage
            key={drafts.workspaceScope}
            projects={list}
            onOpenProject={(pid, ref) => {
              remember()
              select(pid)
              if (ref) setFocus({ projectId: pid, ref, seq: ++focusSeq.current })
            }}
          />
        ) : (
          <AllProjects
            key={JSON.stringify([sel, drafts.workspaceScope])}
            list={list}
            archivedOnly={sel === ARCHIVED}
            session={destination.kind === 'services' ? sessions.services : sel === GROUPS ? sessions.groups : sel === ARCHIVED ? sessions.archived : sessions.all}
            instanceStats={deploySection?.projectStats}
            statsReady={!!deploySection?.projectStatsReady}
            stale={!!listFailed}
            onOpen={openProject}
            onCreate={() => setCreating(true)}
            onImport={canImport ? () => setImporting(true) : undefined}
            onCreateService={!canCreateService ? undefined : () =>
              void createService().then((id) => {
                if (!id) return
                refreshSections()
                load().then(() => select(id))
              })
            }
            onRefresh={refreshAll}
            onReload={load}
            refreshing={refreshing}
          />
        )}
        {creating && (
          <NewProjectDialog onDenied={denyAccess} onClose={() => setCreating(false)} onCreated={project => {
            if (sessionLost.current) return
            // 比创建回执更早发起的列表读取可能没有此项目，不能让它覆盖刚确认的记录。
            ++listSeq.current
            upsert(project)
            setCreating(false)
            openProject(project.id, 'tab:plan')
            void load()
          }} />
        )}
        {canImport && importing && (
          <Suspense fallback={null}>
            <ImportDialog
              onClose={() => setImporting(false)}
              onImported={(ps) => {
                if (sessionLost.current) return
                ps.forEach(upsert)
                void load()
                refreshSections()
                if (ps.length) notify(`已纳入 ${ps.length} 个项目`)
                if (ps.length === 1) select(ps[0].id)
              }}
              onOpenProject={(id) => {
                if (sessionLost.current) return
                setImporting(false)
                refreshSections()
                load().then(() => select(id))
              }}
            />
          </Suspense>
        )}
        {viewedCloneTask && (
          <Dialog
            title={`克隆任务 · ${viewedCloneTask.name}`}
            description="查看后台 git clone 实时日志与状态"
            onClose={() => setViewedCloneTask(null)}
            wide
            footer={
              <button type="button" className="ui-btn ui-btn-primary" onClick={() => setViewedCloneTask(null)}>
                {viewedCloneTask.status === 'running' ? '关闭（后台继续）' : '关闭'}
              </button>
            }
          >
            <CloneProgressView
              key={viewedCloneTask.id}
              initialTasks={[viewedCloneTask]}
              onTaskUpdated={(t) => {
                if (sessionLost.current) return
                setViewedCloneTask(previous => previous?.id === t.id ? t : previous)
                if (t.status === 'success') void load()
              }}
              onOpenProject={(pid) => {
                setViewedCloneTask(null)
                load().then(() => select(pid))
              }}
            />
          </Dialog>
        )}
        </div>
        </div>
        {/* 控制台停靠槽位于独立滚动正文下方，避免以粘性浮层遮挡页面内容。 */}
        {inFrame && <div ref={setConsoleDock} className="flex max-h-[55%] min-h-0 shrink-0 flex-col" />}
        </div>
      </ShellLayout>
    </TaskSubmission.Provider>
    </PlanSubmission.Provider>
    </ProjectDisplay.Provider>
  )
}
