import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { FolderGit2, FolderPlus, GitBranch, LayoutList, Loader2, RefreshCw } from 'lucide-react'
import { readHash, writeHash } from '../../shell/hash'
import { PanelSettingsFooter, ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { OPEN_REF_EVENT, useLiveEvent } from '../../shell/live'
import type { PlanFocus } from './PlanTab'
import { EmptyState, Page, PageHeader, Pill, SearchField, Segmented, Tag, Toolbar } from '../../ui/kit'
import { isDirty, projectsApi, relTime, type HubProject } from './api'
import { ImportDialog } from './ImportDialog'
import { ProjectDetail } from './ProjectDetail'

const ALL = 'all'

/** "项目" module: local repositories as projects (git state, history, remote sync, deploy link). */
export function ProjectsModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [list, setList] = useState<HubProject[] | null>(null)
  const [sel, setSelState] = useState<string>(() => {
    const h = readHash()
    return h.module === 'projects' && h.tab ? h.tab : ALL
  })
  const [importing, setImporting] = useState(false)
  // Task / milestone reference to open in the selected project's plan.
  const [focus, setFocus] = useState<(PlanFocus & { projectId: string }) | null>(null)
  const [refreshing, setRefreshing] = useState(false)

  const select = useCallback((id: string) => {
    setFocus(null)
    setSelState(id)
    writeHash('projects', id)
  }, [])

  const load = useCallback(async () => {
    try {
      setList(await projectsApi.list())
    } catch (e: any) {
      notify(e.message, true)
      setList((l) => l || [])
    }
  }, [notify])
  useEffect(() => {
    load()
  }, [load])

  // Follow hash navigation (workbench alerts link to #projects/<id>).
  useEffect(() => {
    if (!active) return
    const h = readHash()
    if (h.module === 'projects' && h.tab && h.tab !== sel) setSelState(h.tab)
    else writeHash('projects', sel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])
  useEffect(() => {
    const on = () => {
      const h = readHash()
      if (h.module === 'projects' && h.tab) setSelState(h.tab)
    }
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])

  // Task / milestone references from the calendar, reminders and notifications.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; tab?: string; ref: string }>).detail
      if (d.module !== 'projects' || !d.tab) return
      setSelState(d.tab)
      setFocus((f) => ({ projectId: d.tab!, ref: d.ref, seq: (f?.seq || 0) + 1 }))
    }
    window.addEventListener(OPEN_REF_EVENT, on)
    return () => window.removeEventListener(OPEN_REF_EVENT, on)
  }, [])

  const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    const fromTask = m.type.startsWith('task.') && m.task?.module === 'projects'
    if (m.type !== 'projects.changed' && m.type !== 'reset' && !fromTask) return
    if (reloadTimer.current) clearTimeout(reloadTimer.current)
    reloadTimer.current = setTimeout(load, 400)
  })

  const refreshAll = async () => {
    setRefreshing(true)
    try {
      setList(await projectsApi.refreshAll())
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
  const nav = useMemo<NavItem[]>(() => {
    const items: NavItem[] = [{ id: ALL, label: '全部项目', icon: LayoutList }]
    for (const p of visible) {
      const g = p.git
      const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
      items.push({
        id: p.id,
        label: p.name,
        icon: p.git?.is_repo ? GitBranch : FolderGit2,
        section: '项目',
        badge: g?.ahead || undefined,
        alert: !!g?.error,
        dot: dirty > 0,
      })
    }
    // A selected archived project stays reachable in the nav.
    const cur = (list || []).find((p) => p.id === sel && p.archived)
    if (cur) items.push({ id: cur.id, label: cur.name, icon: FolderGit2, section: '已归档' })
    return items
  }, [visible, list, sel])

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'projects.import', category: '项目', title: '导入本地项目', icon: FolderPlus, module: 'projects', run: () => setImporting(true) },
      ...visible.map((p) => ({ id: 'projects.open.' + p.id, category: '项目', title: `打开项目 ${p.name}`, icon: GitBranch, module: 'projects', run: () => select(p.id) })),
    ],
    [visible, select],
  )
  useRegisterCommands('projects', commands)

  if (!active) return null
  const current = list?.find((p) => p.id === sel)

  return (
    <ShellLayout
      actions={
        <button type="button" onClick={() => setImporting(true)} className="ui-btn ui-btn-primary w-full">
          <FolderPlus className="h-3.5 w-3.5" /> 导入本地项目
        </button>
      }
      nav={<SidebarNav items={nav} active={current ? sel : ALL} onSelect={select} />}
      footer={<PanelSettingsFooter label="每 5 分钟检查一次仓库状态" />}
    >
      {list === null ? (
        <div className="flex items-center gap-2 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 加载中…
        </div>
      ) : current ? (
        <ProjectDetail
          key={current.id}
          project={current}
          focus={focus?.projectId === current.id ? focus : null}
          onChanged={upsert}
          onRemoved={(id) => {
            setList((l) => (l || []).filter((p) => p.id !== id))
            select(ALL)
          }}
        />
      ) : (
        <AllProjects list={list} onOpen={select} onImport={() => setImporting(true)} onRefresh={refreshAll} refreshing={refreshing} />
      )}
      {importing && (
        <ImportDialog
          onClose={() => setImporting(false)}
          onImported={(ps) => {
            ps.forEach(upsert)
            if (ps.length) notify(`已纳入 ${ps.length} 个项目`)
            if (ps.length === 1) select(ps[0].id)
          }}
        />
      )}
    </ShellLayout>
  )
}

type Filter = 'all' | 'dirty' | 'ahead' | 'deploy' | 'archived'

function AllProjects({
  list,
  onOpen,
  onImport,
  onRefresh,
  refreshing,
}: {
  list: HubProject[]
  onOpen: (id: string) => void
  onImport: () => void
  onRefresh: () => void
  refreshing: boolean
}) {
  const [q, setQ] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const live = list.filter((p) => !p.archived)
  const count = (f: Filter) => (f === 'archived' ? list.filter((p) => p.archived).length : live.filter((p) => match(p, f)).length)
  const shown = (filter === 'archived' ? list.filter((p) => p.archived) : live.filter((p) => match(p, filter))).filter((p) => {
    const s = q.trim().toLowerCase()
    return !s || p.name.toLowerCase().includes(s) || p.local_dir.toLowerCase().includes(s) || p.github_repo.toLowerCase().includes(s)
  })

  if (list.length === 0)
    return (
      <EmptyState
        icon={FolderGit2}
        title="还没有项目"
        description="扫描本机目录，把 Git 仓库纳入管理：查看状态与提交历史、同步远端，并可直接配置远程部署。"
        action={
          <button type="button" className="ui-btn ui-btn-primary" onClick={onImport}>
            <FolderPlus className="h-3.5 w-3.5" /> 导入本地项目
          </button>
        }
      />
    )

  return (
    <Page>
      <PageHeader
        title="项目"
        description="本地仓库的状态一览。部署项目与「远程部署」共用同一份配置。"
        actions={
          <button type="button" className="ui-btn" onClick={onRefresh} disabled={refreshing}>
            {refreshing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />} 刷新状态
          </button>
        }
      />
      <Toolbar end={<SearchField value={q} onChange={setQ} placeholder="搜索名称、路径或仓库" />}>
        <Segmented
          value={filter}
          onChange={setFilter}
          options={[
            { value: 'all', label: '全部', count: count('all') },
            { value: 'dirty', label: '未提交', count: count('dirty') },
            { value: 'ahead', label: '待推送', count: count('ahead') },
            { value: 'deploy', label: '已配部署', count: count('deploy') },
            { value: 'archived', label: '已归档', count: count('archived') },
          ]}
        />
      </Toolbar>
      <div className="ui-card overflow-hidden">
        {shown.length === 0 && <div className="p-6 text-center text-[13px] text-muted">没有符合条件的项目</div>}
        {shown.map((p) => (
          <ProjectRow key={p.id} p={p} onOpen={() => onOpen(p.id)} />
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
    case 'deploy':
      return p.kind === 'deploy'
    default:
      return true
  }
}

function ProjectRow({ p, onOpen }: { p: HubProject; onOpen: () => void }) {
  const g = p.git
  const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
  return (
    <button type="button" onClick={onOpen} className="flex w-full items-center gap-4 border-b border-hairline-soft px-5 py-3 text-left last:border-b-0 hover:bg-surface">
      <FolderGit2 className="h-5 w-5 shrink-0 text-muted-soft" />
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-2">
          <span className="truncate text-[14px] font-medium text-ink">{p.name}</span>
          {p.kind === 'deploy' && <Tag>部署</Tag>}
          {p.tags.map((t) => (
            <Tag key={t}>{t}</Tag>
          ))}
        </span>
        <span className="mt-0.5 block truncate text-[12px] text-muted">
          {g?.error ? <span className="text-tone-error">{g.error}</span> : g?.head_msg ? `${g.head_msg} · ${g.head_author} · ${relTime(g.head_at)}` : p.local_dir}
        </span>
      </span>
      <span className="flex shrink-0 items-center gap-1.5">
        {g?.branch && (
          <span className="inline-flex items-center gap-1 font-mono text-[12px] text-muted">
            <GitBranch className="h-3.5 w-3.5" />
            {g.branch}
          </span>
        )}
        {dirty > 0 && <Pill tone="warn">{dirty} 改动</Pill>}
        {g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead}</Pill>}
        {g && g.behind > 0 && <Pill tone="info">↓{g.behind}</Pill>}
        {g?.is_repo && dirty === 0 && g.ahead === 0 && g.behind === 0 && <Pill tone="ok" dot>干净</Pill>}
      </span>
    </button>
  )
}
