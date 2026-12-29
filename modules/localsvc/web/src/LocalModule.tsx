import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { FileCog, HardDrive, LayoutDashboard, ListChecks, Play, Plus, RotateCw, ScrollText, Search, Settings, Square } from 'lucide-react'
import { api } from './runtime'
import type { NavItem } from './runtime'
import { openRefEvent } from './runtime'
import { Segmented } from './runtime'
import { useRegisterCommands, useRegisterSearch, useShell, type CommandItem } from './runtime'
import { ACTION_LABEL, localApi } from './api'
import type { DrawerTab } from './components/LocalServiceDrawer'
import type { RunProject, RunScript } from './components/ProjectRunModal'
import { isAbnormal, KIND_META } from './shared'
import type { DiscoverResponse, LocalAction, LocalCandidate, LocalCapabilities, LocalOverview, LocalSnapshot } from './types'
import { startPolling } from './runtime'
import { CAP, useCapability, useHostLabel } from './runtime'
import { CapabilityUnavailable } from './runtime'
import { LazyMount } from './runtime'

// Code-split: pages load with their tab, dialogs when first opened.
const LocalOverviewPage = lazy(() => import('./pages/LocalOverviewPage').then((m) => ({ default: m.LocalOverviewPage })))
const LocalServicesPage = lazy(() => import('./pages/LocalServicesPage').then((m) => ({ default: m.LocalServicesPage })))
const LocalSettingsPage = lazy(() => import('./pages/LocalSettingsPage').then((m) => ({ default: m.LocalSettingsPage })))
const AddLocalServiceModal = lazy(() => import('./components/AddLocalServiceModal').then((m) => ({ default: m.AddLocalServiceModal })))
const LocalServiceDrawer = lazy(() => import('./components/LocalServiceDrawer').then((m) => ({ default: m.LocalServiceDrawer })))
const ProjectRunModal = lazy(() => import('./components/ProjectRunModal').then((m) => ({ default: m.ProjectRunModal })))

export type LocalTab = 'overview' | 'services' | 'settings'

/** URL tabs of the local pages inside the projects module ("#projects/local-services"). */
export const LOCAL_KEYS: Record<string, LocalTab> = { local: 'overview', 'local-services': 'services', 'local-settings': 'settings' }

export interface LocalActions {
  control: (svc: LocalSnapshot, action: LocalAction) => Promise<void>
  busy: Record<string, LocalAction | 'rebuild' | undefined>
  /** 重新构建并重启 (process with spec.build). */
  rebuild: (svc: LocalSnapshot) => Promise<void>
  openDrawer: (svc: LocalSnapshot, tab?: DrawerTab) => void
  openAdd: (prefill?: LocalCandidate | null) => void
  openEdit: (svc: LocalSnapshot) => void
  remove: (svc: LocalSnapshot) => void
  refresh: () => Promise<void>
  /** Process services: start together with dashbord (spec.autostart). */
  setAutostart: (svc: LocalSnapshot, on: boolean) => Promise<void>
  projectName: (id: string) => string | undefined
  openProject: (id: string) => void
}

export interface LocalController {
  /** Sidebar entry 「本机」 (section 机器). */
  navItem: NavItem
  page: (tab: LocalTab) => ReactNode
  overlays: ReactNode
  openAdd: () => void
  hostname?: string
  services: LocalSnapshot[]
  loaded: boolean
  actions: LocalActions
  /** 项目 › 本机运行: run a project command as a supervised process linked to the project. */
  openProjectRun: (project: RunProject, script?: RunScript | null) => void
}

export interface LocalControllerOptions {
  /** A page showing local services is open (本机 pages, a project): poll fast, keep the drawer. */
  visible: boolean
  navigate: (t: LocalTab) => void
  projectName: (id: string) => string | undefined
  openProject: (id: string) => void
}

/**
 * 本机服务 (services and processes on the machine running dashbord), hosted by the projects module
 * as 机器 › 本机. Owns the data, polling, dialogs, drawer and ⌘K commands; `navigate` switches the
 * projects module to one of its pages.
 */
export function useLocalController({ visible, navigate, projectName, openProject }: LocalControllerOptions): LocalController {
  const shell = useShell()
  const { notify, confirm } = shell
  const refreshAuthRef = useRef(shell.refreshAuth)
  refreshAuthRef.current = shell.refreshAuth
  // On a server-profile panel 本机服务 acts on the server and is off unless DASHBORD_ALLOW_EXEC is set.
  const cap = useCapability(CAP.localServices)
  const { label: hostLabel } = useHostLabel()
  const usable = cap.available
  const active = visible
  const setTab = navigate

  const [data, setData] = useState<LocalOverview | null>(null)
  const [caps, setCaps] = useState<LocalCapabilities | null>(null)
  const [busy, setBusy] = useState<Record<string, LocalAction | 'rebuild' | undefined>>({})
  const [addState, setAddState] = useState<{ prefill: LocalCandidate | null; edit: LocalSnapshot | null } | null>(null)
  const [drawer, setDrawer] = useState<{ id: string; tab: DrawerTab } | null>(null)
  const [projectRun, setProjectRun] = useState<{ project: RunProject; script: RunScript | null } | null>(null)
  // The drawer belongs to the 本机 pages: leaving them (another projects page / module) closes it.
  useEffect(() => {
    if (!visible) setDrawer(null)
  }, [visible])
  const visibleRef = useRef(visible)
  visibleRef.current = visible
  /** Opens a service's drawer from anywhere (⌘K), going to the service list first. */
  const showDrawer = useCallback(
    (id: string, tab: DrawerTab) => {
      if (!visibleRef.current) navigate('services')
      setDrawer({ id, tab })
    },
    [navigate],
  )

  const refresh = useCallback(async () => {
    try {
      setData(await api<LocalOverview>('/api/local/overview'))
    } catch (e: any) {
      if (String(e.message).includes('口令')) refreshAuthRef.current()
    }
  }, [])

  const refreshCaps = useCallback(async () => {
    try {
      setCaps(await api<LocalCapabilities>('/api/local/capabilities'))
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (usable) refreshCaps()
  }, [refreshCaps, usable])

  // Poll only while a local-services view is visible; load once on mount for the Projects sidebar badge.
  // Stopping background polling lets the backend sampler enter idle mode when the user is elsewhere.
  useEffect(() => {
    if (!usable) return
    if (active) return startPolling(refresh, 5000)
    if (!data) void refresh()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, refresh, usable])

  const services = data?.services
  const upsertSnapshot = useCallback((snap: LocalSnapshot) => {
    setData((prev) => {
      if (!prev) return prev
      const exists = prev.services.some((s) => s.id === snap.id)
      return { ...prev, services: exists ? prev.services.map((s) => (s.id === snap.id ? snap : s)) : [...prev.services, snap] }
    })
  }, [])

  const control = useCallback(
    async (svc: LocalSnapshot, action: LocalAction) => {
      setBusy((b) => ({ ...b, [svc.id]: action }))
      try {
        const snap = await localApi.control(svc.id, action)
        upsertSnapshot(snap)
        notify(`${svc.name}：已${ACTION_LABEL[action]}`)
      } catch (e: any) {
        notify(`${svc.name} ${ACTION_LABEL[action]}失败：${e.message}`, true)
      } finally {
        setBusy((b) => ({ ...b, [svc.id]: undefined }))
      }
    },
    [notify, upsertSnapshot],
  )

  const remove = useCallback(
    (svc: LocalSnapshot) => {
      const spawned = svc.kind === 'process'
      confirm({
        title: `移除纳管：${svc.name}`,
        description: spawned
          ? '这是由 dashbord 托管启动的进程，移除时会先停止它。'
          : '只会从面板中移除，不会卸载或修改该服务本身。',
        options: spawned
          ? []
          : [{ id: 'stop', label: '同时停止该服务', hint: '默认保持服务当前运行状态', danger: true }],
        confirmLabel: '移除',
        danger: true,
        onConfirm: async (checked: Record<string, boolean>) => {
          try {
            await localApi.remove(svc.id, Boolean(checked.stop))
            notify(`已移除：${svc.name}`)
            setDrawer((d) => (d?.id === svc.id ? null : d))
            refresh()
          } catch (e: any) {
            notify('移除失败：' + e.message, true)
          }
        },
      })
    },
    [confirm, notify, refresh],
  )

  /** 接收 svc（LocalSnapshot，列表快照）和 on（布尔开关），返回完成状态。版本过期时提示刷新，不重放旧配置。 */
  const setAutostart = useCallback(
    async (svc: LocalSnapshot, on: boolean) => {
      try {
        const snap = await localApi.update(svc.id, {
          name: svc.name,
          group_name: svc.group_name,
          kind: svc.kind,
          ref: svc.ref,
          scope: svc.scope,
          notes: svc.notes,
          config_paths: svc.config_paths,
          env_vars: svc.env_vars,
          project_id: svc.project_id || '',
          sort_order: svc.sort_order,
          updated_at: svc.updated_at,
          spec: { ...svc.spec, autostart: on },
        })
        upsertSnapshot({ ...snap, status: svc.status, usage: svc.usage })
        notify(on ? `${svc.name}：Dashbord 启动时会自动拉起` : `${svc.name}：已取消开机启动`)
      } catch (e: any) {
        notify('保存失败：' + e.message, true)
      }
    },
    [notify, upsertSnapshot],
  )

  const rebuild = useCallback(
    async (svc: LocalSnapshot) => {
      setBusy((b) => ({ ...b, [svc.id]: 'rebuild' }))
      try {
        const snap = await localApi.rebuild(svc.id)
        upsertSnapshot(snap)
        notify(`${svc.name}：已重新构建并${svc.status.state === 'running' ? '重启' : '启动'}`)
      } catch (e: any) {
        // The build output is in the service log.
        notify(`${svc.name}：${e.message}`, true)
        refresh()
      } finally {
        setBusy((b) => ({ ...b, [svc.id]: undefined }))
      }
    },
    [notify, upsertSnapshot, refresh],
  )

  const nameRef = useRef(projectName)
  nameRef.current = projectName
  const openProjRef = useRef(openProject)
  openProjRef.current = openProject

  const actions: LocalActions = useMemo(
    () => ({
      control,
      busy,
      remove,
      refresh,
      setAutostart,
      rebuild,
      projectName: (id) => nameRef.current(id),
      openProject: (id) => {
        setDrawer(null)
        openProjRef.current(id)
      },
      openDrawer: (svc, t = 'overview') => setDrawer({ id: svc.id, tab: t }),
      openAdd: (prefill = null) => setAddState({ prefill, edit: null }),
      openEdit: (svc) => setAddState({ prefill: null, edit: svc }),
    }),
    [busy, control, refresh, remove, setAutostart, rebuild],
  )

  // ---------- ⌘K ----------
  const commands = useMemo<CommandItem[]>(() => {
    const go = (t: LocalTab) => () => setTab(t)
    const all: CommandItem[] = [
      { id: 'local-add', module: 'projects', category: '本机服务', title: '纳管本机服务 / 进程', sub: '搜索已安装的 systemd / launchd / brew / 容器，或添加自定义进程', icon: Plus, run: () => setAddState({ prefill: null, edit: null }) },
      { id: 'local-nav-overview', module: 'projects', category: '页面跳转', title: '前往：本机概览', icon: LayoutDashboard, run: go('overview') },
      { id: 'local-nav-services', module: 'projects', category: '页面跳转', title: '前往：本机服务列表', icon: ListChecks, run: go('services') },
      { id: 'local-nav-settings', module: 'projects', category: '页面跳转', title: '前往：本机服务设置', icon: Settings, run: go('settings') },
    ]
    for (const s of services || []) {
      const sub = `${KIND_META[s.kind]?.label || s.kind}${s.ref ? ' · ' + s.ref : ''}`
      const running = s.status.state === 'running'
      all.push(
        running
          ? { id: `local-stop-${s.id}`, module: 'projects', category: '本机服务', title: `停止 · ${s.name}`, sub, icon: Square, run: () => control(s, 'stop') }
          : { id: `local-start-${s.id}`, module: 'projects', category: '本机服务', title: `启动 · ${s.name}`, sub, icon: Play, run: () => control(s, 'start') },
        { id: `local-restart-${s.id}`, module: 'projects', category: '本机服务', title: `重启 · ${s.name}`, sub, icon: RotateCw, run: () => control(s, 'restart') },
        { id: `local-logs-${s.id}`, module: 'projects', category: '本机日志', title: `查看日志 · ${s.name}`, sub, icon: ScrollText, run: () => showDrawer(s.id, 'logs') },
        { id: `local-config-${s.id}`, module: 'projects', category: '本机配置', title: `编辑配置 · ${s.name}`, sub, icon: FileCog, run: () => showDrawer(s.id, 'config') },
      )
    }
    return all
  }, [control, services, setTab, showDrawer])
  useRegisterCommands('local', commands)

  useRegisterSearch('local', async (q, signal) => {
    const res = await api<DiscoverResponse>(`/api/local/discover?q=${encodeURIComponent(q)}&limit=40`, { signal })
    // Only installed services here; matching arbitrary running processes is too noisy for the palette.
    return res.candidates.filter((c) => c.kind !== 'attach').slice(0, 15).map<CommandItem>((c, i) => {
      const sub = `${KIND_META[c.kind]?.label || c.kind}${c.scope ? ' · ' + c.scope : ''}${c.description ? ' · ' + c.description : ''}`
      if (c.managed_id) {
        return { id: `disc-m-${c.managed_id}`, module: 'projects', category: '本机已纳管', title: `查看 · ${c.name}`, sub, icon: HardDrive, run: () => showDrawer(c.managed_id!, 'overview') }
      }
      return { id: `disc-${c.kind}-${c.scope}-${c.ref}-${c.pid ?? i}`, module: 'projects', category: '本机已安装（未纳管）', title: `纳管 · ${c.name}`, sub, icon: Search, run: () => setAddState({ prefill: c, edit: null }) }
    })
  })

  // Links with a service reference (workbench alerts: {module:'local', ref:<id>}) open its drawer.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; ref?: string }>).detail
      if (d.module === 'local' && d.ref) setDrawer({ id: d.ref, tab: 'overview' })
    }
    const refEv = openRefEvent()
    window.addEventListener(refEv, on)
    return () => window.removeEventListener(refEv, on)
  }, [])

  const abnormal = (services || []).filter((s) => isAbnormal(s.status.state)).length
  const drawerSvc = drawer ? services?.find((s) => s.id === drawer.id) || null : null
  const openAdd = useCallback(() => setAddState({ prefill: null, edit: null }), [])

  const page = (tab: LocalTab) => (usable ? (
    <>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
        <Segmented<LocalTab>
          value={tab}
          onChange={setTab}
          options={[
            { value: 'overview', label: '概览' },
            { value: 'services', label: '服务列表', count: services?.length || 0 },
            { value: 'settings', label: '设置' },
          ]}
        />
        <button type="button" onClick={openAdd} className="ui-btn ui-btn-primary" title="搜索已安装的 systemd / launchd / brew / 容器，或添加自定义进程">
          <Plus className="h-3.5 w-3.5" /> 纳管本机服务
        </button>
      </div>
      <Suspense fallback={<div className="py-12 text-center text-xs text-muted">加载中...</div>}>
        {tab === 'overview' && <LocalOverviewPage data={data} actions={actions} />}
        {tab === 'services' && <LocalServicesPage services={services || []} loaded={Boolean(data)} actions={actions} />}
        {tab === 'settings' && <LocalSettingsPage caps={caps} onChanged={refreshCaps} />}
      </Suspense>
    </>
  ) : (
    <CapabilityUnavailable cap={CAP.localServices} title="本机服务" icon={HardDrive} />
  ))

  const overlays = (
    <>
      <LazyMount when={Boolean(addState)}>
        <AddLocalServiceModal
          open={Boolean(addState)}
          prefill={addState?.prefill || null}
          edit={addState?.edit || null}
          caps={caps}
          onClose={() => setAddState(null)}
          onSaved={(snap, created) => {
            upsertSnapshot(snap)
            setAddState(null)
            notify(created ? `已纳管：${snap.name}` : `已保存：${snap.name}`)
            if (created) setDrawer({ id: snap.id, tab: 'overview' })
          }}
        />
      </LazyMount>

      {projectRun && (
        <Suspense fallback={null}>
          <ProjectRunModal
            key={projectRun.project.id}
            project={projectRun.project}
            script={projectRun.script}
            onClose={() => setProjectRun(null)}
            onSaved={(snap, start) => {
              upsertSnapshot(snap)
              setProjectRun(null)
              if (!start) {
                notify(`已添加到本机服务：${snap.name}`)
                return
              }
              // Builds can take minutes: run in the background (spinner on the service, task tray).
              if (snap.spec.build) rebuild(snap)
              else control(snap, 'start')
            }}
          />
        </Suspense>
      )}

      <LazyMount when={Boolean(drawerSvc)}>
        <LocalServiceDrawer
          service={drawerSvc}
          initialTab={drawer?.tab || 'overview'}
          actions={actions}
          onClose={() => setDrawer(null)}
          covered={Boolean(addState)}
        />
      </LazyMount>
    </>
  )

  return {
    navItem: { id: 'local', label: hostLabel === '本机' ? '本机' : '服务器本机', icon: HardDrive, section: '机器', badge: abnormal || undefined, alert: abnormal > 0 },
    page,
    overlays,
    openAdd,
    hostname: data?.host?.hostname,
    services: services || [],
    loaded: Boolean(data),
    actions,
    openProjectRun: useCallback((project: RunProject, script?: RunScript | null) => setProjectRun({ project, script: script || null }), []),
  }
}
