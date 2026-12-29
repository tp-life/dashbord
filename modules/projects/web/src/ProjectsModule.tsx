/** 项目页面拥有研发入口和稳定的项目深链。可选运维页面由已挂载的导航插槽解析。 */
import { SlotPanels, useCapabilityAvailable } from '@workbench/shell'
import { PlanSubmission, TaskSubmission, useTaskDrafts } from './TaskDrafts'
import { ProjectGroups, useProjectGroups } from './ProjectGroups'
import { ProjectRecycle } from './ProjectRecycle'
import { FieldConflicts } from './FieldConflicts'
import { DevOverviewSection } from './DevOverviewSection'
import { canPull, visibleSelection } from './batchTargets'
import { useProjectBatch } from './useProjectBatch'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Archive, ArchiveRestore, ArrowLeft, CheckSquare, Cloud, Download, FolderGit2, FolderOpen, FolderPlus, GitBranch, LayoutDashboard, LayoutList, Loader2, Pin, Plus, RefreshCw, Square, Zap } from 'lucide-react'
import { readHash, writeHash } from './runtime'
import { ShellLayout, SidebarNav, type NavItem } from './runtime'
import { useRegisterCommands, useShell, type CommandItem } from './runtime'
import { openRefEvent, openTaskEvent, useLiveEvent, type LiveTask } from './runtime'
import type { PlanFocus } from './PlanTab'
import { Dialog } from './runtime'
import { EmptyState, Page, PageHeader, Pill, SearchField, Segmented, Tag, Toolbar } from './runtime'
import { isDirty, isLocalNonGit, isRemoteRef, projectsApi, relTime, remoteApi, type CloneTask, type HubProject } from './api'
import { CloneProgressView } from './CloneProgressView'
import { createService, ServiceTypeBadge } from './hostLinks'
import { useNavSections } from './navSections'
import type { ProjectsNavSection } from './contract'
import { ProjectDetail, TABS as DETAIL_TABS, type DetailTab } from './ProjectDetail'
import { useModuleLabel } from './runtime'
import { ProjectAvatar, projectTone, TONE_STRIPE } from './visual'
import { ProjectsFooterSettings } from './FooterSettings'
import { AllTasksPage } from './AllTasksPage'

const ImportDialog = lazy(() => import('./ImportDialog').then((m) => ({ default: m.ImportDialog })))

// 旧版 overview 属于部署巡检。新默认键独立保留，部署异步加载后也不能抢占研发页面。
const DEVELOPMENT = 'development'
const ALL = 'all'
const TASKS = 'tasks'

/** 接收导航分区列表和页面键，返回匹配的分区和标签，未注册或命中内置页时返回空值。 */
function ownerOf(sections: ProjectsNavSection[], key: string): { section: ProjectsNavSection; nav: string; label: string } | null {
  if (key === DEVELOPMENT || key === ALL || key === TASKS) return null
  for (const section of sections) {
    const o = section.owns(key)
    if (o) return { section, ...o }
  }
  return null
}

const RECENT_KEY = 'dashbord.projects.recent'
const RECENT_MAX = 5

/** 无参数，返回本机最近打开的项目 ID，存储受限或格式错误时返回空数组。 */
function readRecent(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(RECENT_KEY) || '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

/** 接收页面是否激活的标志，返回项目侧栏和当前页面。加载失败时保留可用的入口和重试操作。 */
export function ProjectsModule({ active }: { active: boolean }) {
  const { notify, setModule, module: shellModule } = useShell()
  const moduleLabel = useModuleLabel()
  const canCreateService = useCapabilityAvailable('deploy.open_service_editor.v1')
  const [listFailed, setListFailed] = useState('')
  const [loadedAt, setLoadedAt] = useState('')
  const [recent, setRecent] = useState<string[]>(readRecent)
  const [list, setList] = useState<HubProject[] | null>(null)
  const [sel, setSelState] = useState<string>(() => {
    const h = readHash()
    return h.module === 'projects' && h.tab ? h.tab : DEVELOPMENT
  })
  const [importing, setImporting] = useState(false)
  const [viewedCloneTask, setViewedCloneTask] = useState<CloneTask | null>(null)
  // Task / milestone reference to open in the selected project's plan.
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

  // "← 返回": where a jump (instance → machine, overview → project, link from another module) came from.
  const [back, setBack] = useState<{ module?: string; sel?: string; tab?: DetailTab } | null>(null)
  const detailTab = useRef<DetailTab | undefined>(undefined)
  const here = useRef({ module: shellModule, sel })
  here.current = { module: shellModule, sel }
  const onDetailTab = useCallback((t: DetailTab) => {
    detailTab.current = t
  }, [])
  // The shell may switch to this module before our hashchange listener runs (its listener is older and
  // React flushes in between), so remember where we came from for the rest of that task.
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
    else setBack({ sel: h.sel, tab: detailTab.current })
  }, [])

  const sectionsRef = useRef<ProjectsNavSection[]>([])
  const select = useCallback((id: string) => {
    setFocus(null)
    setSelState(id)
    writeHash('projects', id)
    if (id !== DEVELOPMENT && id !== ALL && id !== TASKS && id !== 'services' && !ownerOf(sectionsRef.current, id)) {
      setRecent((cur) => {
        const next = [id, ...cur.filter((x) => x !== id)].slice(0, 20)
        try {
          localStorage.setItem(RECENT_KEY, JSON.stringify(next))
        } catch {
          // ignore
        }
        return next
      })
    }
  }, [])
  // 部署 and 本机服务 contribute their pages as sidebar sections (projects.nav.sections).
  const navigate = useCallback(
    (key: string, opts?: { jump?: boolean }) => {
      const h = here.current
      if (h.module !== 'projects' || entry.current.from || (opts?.jump !== false && h.sel !== key)) remember()
      setModule('projects')
      select(key)
    },
    [setModule, select, remember],
  )
  const openProject = useCallback(
    (id: string, ref?: string) => {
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
  const { host: sectionHost, sections } = useNavSections(navPayload)
  sectionsRef.current = sections
  const refreshSections = useCallback(() => sectionsRef.current.forEach((x) => x.refresh?.()), [])
  const projectStats = useMemo(() => {
    const m: InstanceStats = new Map()
    for (const x of sections) x.projectStats?.forEach((v, k) => m.set(k, v))
    return m
  }, [sections])

  // 多次刷新可能乱序返回。仅最新请求可以改变可见集合，避免旧结果恢复已归档的项目。
  const listSeq = useRef(0)
  const load = useCallback(async () => {
    const seq = ++listSeq.current
    try {
      const next = await projectsApi.list()
      if (seq !== listSeq.current) return
      setList(next)
      setLoadedAt(new Date().toLocaleString())
      setListFailed('')
    } catch (e) {
      if (seq !== listSeq.current) return
      // 本地宿主可以在外网断开时正常运行。仅根据项目接口的实际结果区分断连、权限与业务错误。
      const failure = e as { status?: number; timeout?: boolean }
      if (failure?.status === 401 || failure?.status === 403) setList(null)
      setListFailed(e instanceof TypeError || failure?.timeout
        ? '暂时无法连接工作台宿主，请检查服务和本机网络。'
        : e instanceof Error ? e.message : '项目列表读取失败。')
    }
  }, [])
  const drafts = useTaskDrafts(list, load)
  useEffect(() => {
    void load()
    // 连接变化仅重读列表，不在此处触发写入、脚本执行或草稿补交。
    window.addEventListener('online', load)
    window.addEventListener('offline', load)
    return () => {
      listSeq.current++
      window.removeEventListener('online', load)
      window.removeEventListener('offline', load)
    }
  }, [load])

  // Follow hash navigation (workbench alerts link to #projects/<id>).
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
      // Old "#deploy/<tab>" links: show the canonical address.
      if (!window.location.hash.startsWith('#projects')) writeHash('projects', h.tab)
    }
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])

  // Task / milestone references from the calendar, reminders and notifications.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; tab?: string; ref: string }>).detail
      if (d.module !== 'projects' || !d.tab) return
      if (here.current.sel !== d.tab) remember()
      setSelState(d.tab)
      setFocus({
        projectId: d.tab!,
        ref: d.ref,
        seq: ++focusSeq.current,
      })
    }
    const refEv = openRefEvent()
    window.addEventListener(refEv, on)
    return () => window.removeEventListener(refEv, on)
  }, [])

  // Reopen a minimized background clone task when clicked from the global Task Tray.
  useEffect(() => {
    const on = (e: Event) => {
      const t = (e as CustomEvent<LiveTask>).detail
      if (t.module !== 'projects' || t.kind !== 'clone') return
      remoteApi
        .cloneTask(t.id, 0)
        .then((res) => setViewedCloneTask(res.task))
        .catch((err) => notify(err.message, true))
    }
    const taskEv = openTaskEvent()
    window.addEventListener(taskEv, on)
    return () => window.removeEventListener(taskEv, on)
  }, [notify])

  const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    const fromTask = m.type.startsWith('task.') && m.task?.module === 'projects'
    if (m.type !== 'projects.changed' && m.type !== 'reset' && !fromTask) return
    if (reloadTimer.current) clearTimeout(reloadTimer.current)
    reloadTimer.current = setTimeout(load, 400)
  })

  /** 无参数，主动刷新仓库并记录成功时间，返回 Promise<void>。失败保留上次读取的数据。 */
  const refreshAll = async () => {
    setRefreshing(true)
    try {
      const seq = ++listSeq.current
      const next = await projectsApi.refreshAll()
      if (seq === listSeq.current) {
        setList(next)
        setLoadedAt(new Date().toLocaleString())
        setListFailed('')
      }
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setRefreshing(false)
    }
  }

  const upsert = useCallback((p: HubProject) => {
    setList((l) => {
      if (!l) return [p]
      const i = l.findIndex((x) => x.id === p.id)
      if (i < 0) return [...l, p].sort((a, b) => a.name.localeCompare(b.name))
      const n = l.slice()
      n[i] = p
      return n
    })
  }, [])

  const visible = useMemo(() => (list || []).filter((p) => !p.archived), [list])
  const allTags = useMemo(() => {
    const s = new Set<string>()
    for (const p of list || []) for (const t of p.tags || []) s.add(t)
    return Array.from(s).sort((a, b) => a.localeCompare(b))
  }, [list])
  const nav = useMemo<NavItem[]>(() => {
    const toNav = (it: ProjectsNavSection['items'][number]): NavItem => ({ id: it.id, label: it.label, icon: it.icon as NavItem['icon'], section: it.section, badge: it.badge, alert: it.alert, pulse: it.pulse, dot: it.dot })
    const contributed = sections.flatMap((x) => x.items)
    const items: NavItem[] = [{ id: DEVELOPMENT, label: '研发概览', icon: LayoutDashboard }]
    items.push(...contributed.filter((it) => it.place === 'lead').map(toNav))
    items.push({ id: ALL, label: '全部项目', icon: LayoutList })
    items.push({ id: TASKS, label: '全部任务', icon: CheckSquare })
    const toProjectNav = (p: HubProject, section: string): NavItem => {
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
    // Recently opened non-pinned projects, filled up to RECENT_MAX; the open one is always listed.
    const nonPinned = visible.filter((p) => !pinnedSet.has(p.id))
    const byId = new Map(nonPinned.map((p) => [p.id, p]))
    const shown: HubProject[] = []
    for (const id of recent) {
      const p = byId.get(id)
      if (p && shown.length < RECENT_MAX) shown.push(p)
    }
    for (const p of nonPinned) if (shown.length < RECENT_MAX && !shown.includes(p)) shown.push(p)
    const cur = byId.get(sel)
    if (cur && !shown.includes(cur)) shown.push(cur)
    for (const p of shown) items.push(toProjectNav(p, '最近项目'))
    // A selected archived project stays reachable in the nav.
    const archived = (list || []).find((p) => p.id === sel && p.archived)
    if (archived)
      items.push({
        id: archived.id,
        label: archived.name,
        icon: FolderGit2,
        section: '已归档',
      })
    // The sections' other entries; one with `after` goes right after that entry (本机 after 机器).
    const tail = contributed.filter((it) => it.place !== 'lead')
    const placed = new Set<string>()
    const push = (it: (typeof tail)[number]) => {
      if (placed.has(it.id)) return
      placed.add(it.id)
      items.push(toNav(it))
      for (const f of tail) if (f.after === it.id) push(f)
    }
    for (const it of tail) if (!it.after || !tail.some((x) => x.id === it.after)) push(it)
    return items
  }, [visible, list, sel, recent, sections])

  const commands = useMemo<CommandItem[]>(
    () => [
      {
        id: 'projects.development',
        category: '项目',
        title: '前往研发概览',
        icon: LayoutDashboard,
        module: 'projects',
        run: () => select(DEVELOPMENT),
      },
      {
        id: 'projects.import',
        category: '项目',
        title: '导入项目（本地 / Git URL / GitHub / 自建 Git）',
        icon: FolderPlus,
        module: 'projects',
        run: () => setImporting(true),
      },
      ...visible.map((p) => ({
        id: 'projects.open.' + p.id,
        category: '项目',
        title: `打开项目 ${p.name}`,
        icon: GitBranch,
        module: 'projects',
        run: () => select(p.id),
      })),
    ],
    [visible, select],
  )
  useRegisterCommands('projects', commands)

  if (!active) return <>{sectionHost}</>
  const current = list?.find((p) => p.id === sel)
  // Plain navigation (sidebar, list) forgets the jump origin.
  const pick = (id: string) => {
    setBack(null)
    select(id)
  }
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
  const owner = current ? null : ownerOf(sections, sel)
  const navActive = current || sel === TASKS || sel === DEVELOPMENT ? sel : owner ? owner.nav : ALL
  const sideActions = sections.flatMap((x) => x.actions || [])
  const footerExtra = sections.map((x) => x.footer).filter(Boolean)
  // 本机运行只接收当前项目的路径与显示名，切换项目时不复用其他项目的配置。
  const localRuntime = current
    ? sections.map((x) => x.localRuntime?.({ id: current.id, name: current.name, local_dir: current.local_dir })).find(Boolean)
    : undefined
  const deploySection = sections.find((x) => x.deployTab)

  return (
    <PlanSubmission.Provider value={drafts.plan}>
    <TaskSubmission.Provider value={drafts.submit}>
      {sectionHost}
      <ShellLayout
        actions={
          <div className={`grid gap-2 ${sideActions.length ? 'grid-cols-2' : 'grid-cols-1'}`}>
            <button type="button" onClick={() => setImporting(true)} className="ui-btn ui-btn-primary" title="添加本地目录/二进制文件（无需 Git）、扫描 Git 仓库或从远程平台导入">
              <FolderPlus className="h-3.5 w-3.5 shrink-0" /> <span className="truncate">导入项目</span>
            </button>
            {sideActions.map((a) => {
              const Icon = a.icon || Zap
              return (
                <button key={a.id} type="button" onClick={a.run} className="ui-btn" title={a.title}>
                  <Icon className="h-3.5 w-3.5 shrink-0" /> <span className="truncate">{a.label}</span>
                </button>
              )
            })}
          </div>
        }
        nav={<SidebarNav items={nav} active={navActive} onSelect={pick} />}
        footer={<ProjectsFooterSettings extra={footerExtra.length ? <>{footerExtra}</> : undefined} refreshing={refreshing} onRefreshAll={() => void refreshAll()} onOpenOverview={ownerOf(sections, 'overview') ? () => pick('overview') : undefined} />}
      >
        <div className="ui-vivid">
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
        {list === null && listFailed && !owner ? null : sel === DEVELOPMENT ? (
          <Page>
            <PageHeader title="研发概览" description="查看临近截止的任务、仓库改动和里程碑进度。" />
            <DevOverviewSection projects={list ? visible : null} onReload={load} onOpenProject={openProject} onOpenProjects={() => navigate(ALL)} onOpenTasks={() => navigate(TASKS)} />
            <SlotPanels slot="projects.overview.sections" payload={{ openProject, openProjects: () => navigate(ALL) }} />
          </Page>
        ) : owner ? (
          owner.section.page(sel)
        ) : ['overview', 'deployments', 'hosts', 'init', 'cloudflare'].includes(sel) ? (
          <EmptyState icon={LayoutDashboard} title="部署页面暂不可用" description="部署模块尚未加载或未启用。页面就绪后会自动显示，也可以先返回研发概览。"
            action={<button type="button" className="ui-btn" onClick={() => pick(DEVELOPMENT)}>研发概览</button>} />
        ) : list === null ? (
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 加载中…
          </div>
        ) : sel === TASKS ? (
          <AllTasksPage
            projects={list}
            onOpenProject={(pid, ref) => {
              remember()
              select(pid)
              if (ref) setFocus({ projectId: pid, ref, seq: ++focusSeq.current })
            }}
          />
        ) : current ? (
          <ProjectDetail
            key={current.id}
            project={current}
            suggestedTags={allTags}
            focus={focus?.projectId === current.id ? focus : null}
            onConsumeFocus={consumeFocus}
            onTab={onDetailTab}
            onChanged={upsert}
            onRecycled={() => {
              // 只在服务端提交后移除原目标，立即失效先前列表请求，避免回收最后一个项目后没有恢复入口。
              ++listSeq.current
              setList(previous => previous?.filter(item => item.id !== current.id) ?? null)
              pick(ALL)
              void load()
            }}
            local={localRuntime}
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
        ) : (
          <AllProjects
            key={sel}
            list={list}
            stats={projectStats}
            initialFilter={sel === 'services' ? 'deploy' : 'all'}
            onOpen={pick}
            onImport={() => setImporting(true)}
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
        {importing && (
          <Suspense fallback={null}>
            <ImportDialog
              onClose={() => setImporting(false)}
              onImported={(ps) => {
                ps.forEach(upsert)
                refreshSections()
                if (ps.length) notify(`已纳入 ${ps.length} 个项目`)
                if (ps.length === 1) select(ps[0].id)
              }}
              onOpenProject={(id) => {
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
              initialTasks={[viewedCloneTask]}
              onTaskUpdated={(t) => {
                setViewedCloneTask(t)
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
      </ShellLayout>
    </TaskSubmission.Provider>
    </PlanSubmission.Provider>
  )
}

type Filter = 'all' | 'dirty' | 'ahead' | 'behind' | 'error' | 'remote' | 'deploy' | 'archived'
type SortKey = 'recent' | 'name' | 'dirty'

type InstanceStats = Map<string, { total: number; running: number; bad: number }>

/**
 * 按列表属性中的项目、筛选与回调展示全部项目，返回 JSX.Element。操作错误由预览流程提示。
 * 选择范围取自本次渲染，不能让异步刷新或隐藏项扩大归档与拉取范围。
 */
function AllProjects({
  list,
  stats,
  initialFilter,
  onOpen,
  onImport,
  onCreateService,
  onRefresh,
  onReload,
  refreshing,
}: {
  list: HubProject[]
  stats: InstanceStats
  initialFilter: Filter
  onOpen: (id: string) => void
  onImport: () => void
  onCreateService?: () => void
  onRefresh: () => void
  onReload: () => Promise<void>
  refreshing: boolean
}) {
  const [q, setQ] = useState('')
  const [filter, setFilter] = useState<Filter>(initialFilter)
  const [tagFilter, setTagFilter] = useState<string>('')
  const [sortBy, setSortBy] = useState<SortKey>('recent')
  const [selecting, setSelecting] = useState(false)
  const [picked, setPicked] = useState<Set<string>>(() => new Set())
  const { busy: batchBusy, run } = useProjectBatch()

  const groups = useProjectGroups(onReload)
  const [groupFilter, setGroupFilter] = useState('*')
  // 目录读取失败或当前组被其他设备解散时，不能将批量操作自动扩展到全部项目。保留筛选，允许手动清除。
  const scoped = useMemo(() => {
    if (groupFilter === '*') return list
    if (groups.error || !groups.loaded) return []
    return list.filter(project => {
      const member = groups.members.get(project.id)
      if (!member) return false
      const active = groups.groups.has(member.group_id) ? member.group_id : ''
      return groupFilter === active
    })
  }, [groupFilter, list, groups.groups, groups.members, groups.error, groups.loaded])
  const live = useMemo(() => scoped.filter((p) => !p.archived), [scoped])
  const count = (f: Filter) => (f === 'archived' ? scoped.filter((p) => p.archived).length : live.filter((p) => match(p, f)).length)
  const tagCounts = useMemo(() => {
    const m = new Map<string, number>()
    const pool = filter === 'archived' ? scoped.filter((p) => p.archived) : live
    for (const p of pool) {
      for (const t of p.tags || []) m.set(t, (m.get(t) || 0) + 1)
    }
    return Array.from(m.entries()).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
  }, [scoped, live, filter])

  const shown = useMemo(() => {
    const s = q.trim().toLowerCase()
    const base = (filter === 'archived' ? scoped.filter((p) => p.archived) : live.filter((p) => match(p, filter))).filter((p) => {
      if (tagFilter && !(p.tags || []).includes(tagFilter)) return false
      if (!s) return true
      return (
        p.name.toLowerCase().includes(s) ||
        (p.description || '').toLowerCase().includes(s) ||
        p.local_dir.toLowerCase().includes(s) ||
        p.github_repo.toLowerCase().includes(s) ||
        (p.repo_remote || '').toLowerCase().includes(s) ||
        (p.tags || []).some((t) => t.toLowerCase().includes(s))
      )
    })
    return base.slice().sort((a, b) => {
      if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1
      if (sortBy === 'dirty') {
        const da = a.git ? a.git.changed + a.git.untracked + (a.git.conflicted || 0) : 0
        const db = b.git ? b.git.changed + b.git.untracked + (b.git.conflicted || 0) : 0
        if (da !== db) return db - da
      } else if (sortBy === 'recent') {
        const ta = a.git?.head_at ? new Date(a.git.head_at).getTime() : 0
        const tb = b.git?.head_at ? new Date(b.git.head_at).getTime() : 0
        if (ta !== tb) return tb - ta
      }
      return a.name.localeCompare(b.name)
    })
  }, [scoped, live, filter, tagFilter, q, sortBy])

  const behindCount = count('behind')

  const selected = useMemo(() => visibleSelection(shown, picked), [shown, picked])
  const pullable = (selecting ? selected : shown).filter(canPull)
  const allSelected = shown.length > 0 && selected.length === shown.length

  // 输入搜索词、切换标签和实时刷新均可能移除目标。渲染和提交直接使用交集，随后清除隐藏选择。
  useEffect(() => {
    if (selected.length !== picked.size) setPicked(new Set(selected.map((p) => p.id)))
  }, [picked.size, selected])

  /** archive（boolean）指定归档方向，返回预览 Promise。未完成目标保持选中，失败由批量流程报告。 */
  const runBatchArchive = (archive: boolean) =>
    run(archive ? 'archive' : 'unarchive', selected, async (items) => {
      const failed = items.filter((item) => !item.ok).map((item) => item.id)
      setPicked(new Set(failed))
      setSelecting(failed.length > 0)
      await onReload()
    })

  const togglePick = (id: string) =>
    setPicked((cur) => {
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
        description="支持扫描本机目录、通过 Git URL 克隆，或对接 GitHub / 自建 GitLab / Gitea 批量导入项目；没有本地仓库的服务也可以直接新建。"
        action={
          <div className="flex flex-wrap gap-2">
            <FieldConflicts onReload={onReload} />
            <ProjectGroups projects={list} model={groups} />
            <ProjectRecycle onReload={onReload} groups={groups} />
            <button type="button" className="ui-btn ui-btn-primary" onClick={onImport}>
              <FolderPlus className="h-3.5 w-3.5" /> 导入项目
            </button>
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
        title="项目"
        description="按项目组和标签筛选代码仓库与部署服务，预览后可批量快进拉取。"
        actions={
          <>
            <FieldConflicts onReload={onReload} />
            <ProjectGroups projects={list} model={groups} />
            <ProjectRecycle onReload={onReload} groups={groups} />
            {pullable.length > 0 && (
              <button type="button" className="ui-btn" onClick={() => void run('pull_behind', pullable, onReload)} disabled={batchBusy} title="预览当前范围内工作区干净且可快进的仓库">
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
            <button type="button" className="ui-btn" onClick={onRefresh} disabled={refreshing}>
              {refreshing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />} 刷新状态
            </button>
          </>
        }
      />
      <Toolbar
        end={
          <div className="flex flex-wrap items-center gap-2">
            <select className="ui-select h-8 w-auto max-w-[13rem] text-[12.5px]" aria-label="筛选项目组"
              value={groupFilter} onChange={e => { setGroupFilter(e.target.value); setTagFilter(''); setPicked(new Set()) }}>
              <option value="*">全部分组</option>
              <option value="" disabled={!groups.loaded || !!groups.error}>未分组</option>
              {groupFilter && groupFilter !== '*' && !groups.groups.has(groupFilter) && <option value={groupFilter} disabled>原分组已失效</option>}
              {[...groups.groups.values()].map(group => <option key={group.id} value={group.id}>{groups.labels.get(group.id)}</option>)}
            </select>
            <select
              className="ui-select h-8 w-auto text-[12.5px]"
              value={sortBy}
              onChange={(e) => setSortBy(e.target.value as SortKey)}
              aria-label="排序方式"
            >
              <option value="recent">按最近提交</option>
              <option value="name">按名称</option>
              <option value="dirty">按改动数</option>
            </select>
            <SearchField value={q} onChange={setQ} placeholder="搜索名称、简介、标签、路径" />
          </div>
        }
      >
        <Segmented
          value={filter}
          onChange={(f) => {
            setFilter(f)
            setPicked(new Set())
          }}
          options={[
            { value: 'all', label: '全部', count: count('all') },
            { value: 'dirty', label: '未提交', count: count('dirty') },
            { value: 'ahead', label: '待推送', count: count('ahead') },
            ...(behindCount > 0 || filter === 'behind' ? [{ value: 'behind' as Filter, label: '落后', count: behindCount }] : []),
            ...(count('error') > 0 || filter === 'error' ? [{ value: 'error' as Filter, label: '异常', count: count('error') }] : []),
            ...(count('remote') > 0 || filter === 'remote' ? [{ value: 'remote' as Filter, label: '仅远程', count: count('remote') }] : []),
            { value: 'deploy', label: '已配部署', count: count('deploy') },
            { value: 'archived', label: '已归档', count: count('archived') },
          ]}
        />
      </Toolbar>
      {tagCounts.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setTagFilter('')}
            className={`rounded-full border px-2.5 py-0.5 text-[12px] ${!tagFilter ? 'border-ink bg-ink text-canvas' : 'border-hairline text-muted hover:text-ink'}`}
          >
            全部标签
          </button>
          {tagCounts.map(([t, c]) => (
            <button
              key={t}
              type="button"
              onClick={() => setTagFilter(tagFilter === t ? '' : t)}
              className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[12px] ${tagFilter === t ? 'border-primary bg-primary-soft text-primary font-medium' : 'border-hairline text-muted hover:text-ink'}`}
            >
              {t} <span className="font-mono text-[10.5px] opacity-70">{c}</span>
            </button>
          ))}
        </div>
      )}
      {selecting && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-hairline bg-surface px-3.5 py-2 text-[12.5px]">
          <span className="text-muted">已选 {selected.length} 个项目</span>
          <button
            type="button"
            className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
            disabled={!shown.length || batchBusy}
            onClick={() => setPicked(allSelected ? new Set() : new Set(shown.map((p) => p.id)))}
          >
            {allSelected ? '取消全选' : '全选当前列表'}
          </button>
          <div className="ml-auto flex items-center gap-1.5">
            {filter === 'archived' ? (
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={selected.length === 0 || batchBusy} onClick={() => void runBatchArchive(false)}>
                <ArchiveRestore className="h-3.5 w-3.5" /> 取消归档
              </button>
            ) : (
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={selected.length === 0 || batchBusy} onClick={() => void runBatchArchive(true)}>
                <Archive className="h-3.5 w-3.5" /> 批量归档
              </button>
            )}
          </div>
        </div>
      )}
      {groups.error && <p className="text-sm text-tone-warn" role="status">分组暂不可用。
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => void groups.load()}>重新加载分组</button></p>}
      <div className="ui-card overflow-hidden">
        {shown.length === 0 && <div className="p-6 text-center text-[13px] text-muted">没有符合条件的项目</div>}
        {shown.map((p) => (
          <ProjectRow
            key={p.id}
            p={p}
            groupName={!groups.error ? groups.groups.get(groups.members.get(p.id)?.group_id ?? '')?.name : undefined}
            stats={stats.get(p.id)}
            selecting={selecting}
            checked={picked.has(p.id)}
            onToggle={() => togglePick(p.id)}
            onOpen={() => onOpen(p.id)}
          />
        ))}
      </div>
    </Page>
  )
}

function match(p: HubProject, f: Filter): boolean {
  const g = p.git
  switch (f) {
    case 'dirty':
      return isDirty(g)
    case 'ahead':
      return !!g && g.ahead > 0
    case 'behind':
      return !!g && g.behind > 0
    case 'error':
      return !isRemoteRef(p) && !!g?.error
    case 'remote':
      return isRemoteRef(p)
    case 'deploy':
      return p.kind === 'deploy'
    default:
      return true
  }
}

/** 按 p（项目）、groupName（可见组名）及选择、打开回调渲染一行。组不可用时仍可打开项目。 */
function ProjectRow({
  p,
  groupName,
  stats,
  selecting,
  checked,
  onToggle,
  onOpen,
}: {
  p: HubProject
  groupName?: string
  stats?: { total: number; running: number; bad: number }
  selecting?: boolean
  checked?: boolean
  onToggle?: () => void
  onOpen: () => void
}) {
  const g = p.git
  const remoteOnly = isRemoteRef(p)
  const localPlain = isLocalNonGit(p)
  const repoless = !p.local_dir && !remoteOnly
  const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
  const tone = projectTone(p, stats)
  return (
    <button
      type="button"
      onClick={selecting ? onToggle : onOpen}
      className={`relative flex w-full flex-wrap items-center gap-x-3 gap-y-2 border-b border-hairline-soft px-3.5 py-3 text-left last:border-b-0 hover:bg-surface before:absolute before:inset-y-1.5 before:left-0 before:w-[3px] before:rounded-r-full sm:flex-nowrap sm:gap-4 sm:px-5 ${TONE_STRIPE[tone]} ${checked ? 'bg-primary-soft/20' : ''}`}
    >
      {selecting && (
        <span className="shrink-0 text-primary">
          {checked ? <CheckSquare className="h-4 w-4" /> : <Square className="h-4 w-4 text-muted" />}
        </span>
      )}
      <ProjectAvatar project={p} size={34} dim={p.archived} />
      <span className="min-w-0 flex-1 basis-[180px]">
        <span className="flex flex-wrap items-center gap-1.5 sm:gap-2">
          {p.pinned && <Pin className="h-3.5 w-3.5 shrink-0 text-tone-warn" aria-label="已置顶" />}
          <span className="truncate text-[14px] font-medium text-ink">{p.name}</span>
          {groupName && <span className="max-w-44 truncate rounded bg-surface px-1.5 text-xs text-muted" title={groupName}>{groupName}</span>}
          {p.kind === 'deploy' && (repoless || localPlain ? <ServiceTypeBadge type={p.service_type} /> : <Tag>部署</Tag>)}
          {p.tags.map((t) => (
            <Tag key={t}>{t}</Tag>
          ))}
        </span>
        <span className="mt-0.5 block truncate text-[12px] text-muted">
          {remoteOnly ? (
            <span className="font-mono">{p.github_repo || p.repo_remote}</span>
          ) : repoless ? (
            p.description || '没有本地仓库的服务'
          ) : g?.error ? (
            <span className="text-tone-error">{g.error}</span>
          ) : g?.head_msg ? (
            `${g.head_msg} · ${g.head_author} · ${relTime(g.head_at)}`
          ) : (
            <span className="font-mono">{p.local_dir}</span>
          )}
        </span>
      </span>
      <span className="flex shrink-0 flex-wrap items-center gap-1.5 pl-11 sm:pl-0">
        {stats && stats.total > 0 && (
          <Pill tone={stats.bad > 0 ? 'error' : stats.running === stats.total ? 'ok' : 'neutral'} dot title={`${stats.total} 个部署实例，${stats.running} 个运行中`}>
            {stats.running}/{stats.total} 运行
          </Pill>
        )}
        {remoteOnly && (
          <Pill tone="info" title="仅登记远程引用，尚未克隆到本地">
            <Cloud className="h-3 w-3" /> 仅远程
          </Pill>
        )}
        {localPlain && (
          <Tag title="非 Git 本地目录或二进制文件">本地路径</Tag>
        )}
        {!remoteOnly && g?.branch && (
          <span className="inline-flex items-center gap-1 rounded-full border border-hairline bg-surface px-2 font-mono text-[12px] leading-[20px] text-body">
            <GitBranch className="h-3 w-3 text-tone-info-bright" />
            {g.branch}
          </span>
        )}
        {(g?.conflicted || 0) > 0 && (
          <Pill tone="error" dot>
            {g!.conflicted} 冲突
          </Pill>
        )}
        {dirty > 0 && <Pill tone="warn" dot>{dirty} 改动</Pill>}
        {g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead}</Pill>}
        {g && g.behind > 0 && <Pill tone="info">↓{g.behind}</Pill>}
        {g?.is_repo && dirty === 0 && g.ahead === 0 && g.behind === 0 && (
          <Pill tone="ok" dot>
            干净
          </Pill>
        )}
      </span>
    </button>
  )
}
