import { useCallback, useEffect, useMemo, useState } from 'react'
import { FileCog, HardDrive, LayoutDashboard, ListChecks, Play, Plus, RotateCw, ScrollText, Search, Settings, Square } from 'lucide-react'
import { api } from '../../api'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { PanelSettingsFooter, ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useRegisterSearch, useShell, type CommandItem } from '../../shell/context'
import { ACTION_LABEL, localApi } from './api'
import { AddLocalServiceModal } from './components/AddLocalServiceModal'
import { LocalServiceDrawer, type DrawerTab } from './components/LocalServiceDrawer'
import { LocalOverviewPage } from './pages/LocalOverviewPage'
import { LocalServicesPage } from './pages/LocalServicesPage'
import { LocalSettingsPage } from './pages/LocalSettingsPage'
import { isAbnormal, KIND_META } from './shared'
import type { DiscoverResponse, LocalAction, LocalCandidate, LocalCapabilities, LocalOverview, LocalSnapshot } from './types'

export type LocalTab = 'overview' | 'services' | 'settings'
const VALID_TABS: readonly LocalTab[] = ['overview', 'services', 'settings']

export interface LocalActions {
  control: (svc: LocalSnapshot, action: LocalAction) => Promise<void>
  busy: Record<string, LocalAction | undefined>
  openDrawer: (svc: LocalSnapshot, tab?: DrawerTab) => void
  openAdd: (prefill?: LocalCandidate | null) => void
  openEdit: (svc: LocalSnapshot) => void
  remove: (svc: LocalSnapshot) => void
  refresh: () => Promise<void>
}

/** "本机服务" module: services and processes on the machine running dashbord. */
export function LocalModule({ active }: { active: boolean }) {
  const shell = useShell()
  const { notify, confirm, setModule } = shell

  const [tab, setTabState] = useState<LocalTab>(() => initialTab('local', VALID_TABS, 'overview'))
  const setTab = useCallback((next: LocalTab) => {
    setTabState(next)
    writeHash('local', next)
  }, [])
  useEffect(() => {
    if (!active) return
    // Becoming active through a link / hash edit: follow the tab it names instead of overwriting it.
    const h = readHash()
    if (h.module === 'local' && h.tab !== tab && VALID_TABS.includes(h.tab as LocalTab)) {
      setTabState(h.tab as LocalTab)
      return
    }
    writeHash('local', tab)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, tab])
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'local' && VALID_TABS.includes(h.tab as LocalTab)) setTabState(h.tab as LocalTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const [data, setData] = useState<LocalOverview | null>(null)
  const [caps, setCaps] = useState<LocalCapabilities | null>(null)
  const [busy, setBusy] = useState<Record<string, LocalAction | undefined>>({})
  const [addState, setAddState] = useState<{ prefill: LocalCandidate | null; edit: LocalSnapshot | null } | null>(null)
  const [drawer, setDrawer] = useState<{ id: string; tab: DrawerTab } | null>(null)

  const refresh = useCallback(async () => {
    try {
      setData(await api<LocalOverview>('/api/local/overview'))
    } catch (e: any) {
      if (String(e.message).includes('口令')) shell.refreshAuth()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const refreshCaps = useCallback(async () => {
    try {
      setCaps(await api<LocalCapabilities>('/api/local/capabilities'))
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    refreshCaps()
  }, [refreshCaps])

  // Poll quickly while visible, slowly in the background (keeps sidebar badge + ⌘K list fresh).
  useEffect(() => {
    refresh()
    const timer = setInterval(refresh, active ? 5000 : 60000)
    return () => clearInterval(timer)
  }, [active, refresh])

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
        onConfirm: async (checked) => {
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

  const actions: LocalActions = useMemo(
    () => ({
      control,
      busy,
      remove,
      refresh,
      openDrawer: (svc, t = 'overview') => setDrawer({ id: svc.id, tab: t }),
      openAdd: (prefill = null) => setAddState({ prefill, edit: null }),
      openEdit: (svc) => setAddState({ prefill: null, edit: svc }),
    }),
    [busy, control, refresh, remove],
  )

  // ---------- ⌘K ----------
  const commands = useMemo<CommandItem[]>(() => {
    const go = (t: LocalTab) => () => {
      setModule('local')
      setTab(t)
    }
    const all: CommandItem[] = [
      { id: 'local-add', module: 'local', category: '本机服务', title: '纳管本机服务 / 进程', sub: '搜索已安装的 systemd / launchd / brew / 容器，或添加自定义进程', icon: Plus, run: () => setAddState({ prefill: null, edit: null }) },
      { id: 'local-nav-overview', module: 'local', category: '页面跳转', title: '前往：本机概览', icon: LayoutDashboard, run: go('overview') },
      { id: 'local-nav-services', module: 'local', category: '页面跳转', title: '前往：本机服务列表', icon: ListChecks, run: go('services') },
      { id: 'local-nav-settings', module: 'local', category: '页面跳转', title: '前往：本机服务设置', icon: Settings, run: go('settings') },
    ]
    for (const s of services || []) {
      const sub = `${KIND_META[s.kind]?.label || s.kind}${s.ref ? ' · ' + s.ref : ''}`
      const running = s.status.state === 'running'
      all.push(
        running
          ? { id: `local-stop-${s.id}`, module: 'local', category: '本机服务', title: `停止 · ${s.name}`, sub, icon: Square, run: () => control(s, 'stop') }
          : { id: `local-start-${s.id}`, module: 'local', category: '本机服务', title: `启动 · ${s.name}`, sub, icon: Play, run: () => control(s, 'start') },
        { id: `local-restart-${s.id}`, module: 'local', category: '本机服务', title: `重启 · ${s.name}`, sub, icon: RotateCw, run: () => control(s, 'restart') },
        { id: `local-logs-${s.id}`, module: 'local', category: '本机日志', title: `查看日志 · ${s.name}`, sub, icon: ScrollText, run: () => setDrawer({ id: s.id, tab: 'logs' }) },
        { id: `local-config-${s.id}`, module: 'local', category: '本机配置', title: `编辑配置 · ${s.name}`, sub, icon: FileCog, run: () => setDrawer({ id: s.id, tab: 'config' }) },
      )
    }
    return all
  }, [control, services, setModule, setTab])
  useRegisterCommands('local', commands)

  useRegisterSearch('local', async (q, signal) => {
    const res = await api<DiscoverResponse>(`/api/local/discover?q=${encodeURIComponent(q)}&limit=40`, { signal })
    // Only installed services here; matching arbitrary running processes is too noisy for the palette.
    return res.candidates.filter((c) => c.kind !== 'attach').slice(0, 15).map<CommandItem>((c, i) => {
      const sub = `${KIND_META[c.kind]?.label || c.kind}${c.scope ? ' · ' + c.scope : ''}${c.description ? ' · ' + c.description : ''}`
      if (c.managed_id) {
        return { id: `disc-m-${c.managed_id}`, module: 'local', category: '本机已纳管', title: `查看 · ${c.name}`, sub, icon: HardDrive, run: () => setDrawer({ id: c.managed_id!, tab: 'overview' }) }
      }
      return { id: `disc-${c.kind}-${c.scope}-${c.ref}-${c.pid ?? i}`, module: 'local', category: '本机已安装（未纳管）', title: `纳管 · ${c.name}`, sub, icon: Search, run: () => setAddState({ prefill: c, edit: null }) }
    })
  })

  const abnormal = (services || []).filter((s) => isAbnormal(s.status.state)).length
  const drawerSvc = drawer ? services?.find((s) => s.id === drawer.id) || null : null

  if (!active) return null

  const navItems: NavItem<LocalTab>[] = [
    { id: 'overview', label: '本机概览', icon: LayoutDashboard, badge: abnormal, alert: true },
    { id: 'services', label: '服务列表', icon: ListChecks, badge: services?.length || 0 },
    { id: 'settings', label: '设置', icon: Settings, dot: Boolean(caps?.sudo.stored_password || caps?.sudo.passwordless || caps?.sudo.root) },
  ]

  return (
    <>
      <ShellLayout
        actions={
          <button
            onClick={() => setAddState({ prefill: null, edit: null })}
            title="纳管本机服务 / 进程"
            className="flex h-9 w-full items-center justify-center gap-2 whitespace-nowrap rounded-xl bg-gradient-to-r from-teal-600 to-emerald-600 px-2.5 text-xs font-semibold text-white shadow-md shadow-teal-600/20 transition hover:from-teal-500 hover:to-emerald-500"
          >
            <Plus className="h-3.5 w-3.5 shrink-0" />
            {!shell.sidebarCollapsed && <span>纳管本机服务</span>}
          </button>
        }
        nav={<SidebarNav items={navItems} active={tab} onSelect={setTab} />}
        footer={<PanelSettingsFooter label={data?.host ? `本机 · ${data.host.hostname}` : '本机服务'} />}
      >
        {tab === 'overview' && <LocalOverviewPage data={data} actions={actions} />}
        {tab === 'services' && <LocalServicesPage services={services || []} loaded={Boolean(data)} actions={actions} />}
        {tab === 'settings' && <LocalSettingsPage caps={caps} onChanged={refreshCaps} />}
      </ShellLayout>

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

      <LocalServiceDrawer
        service={drawerSvc}
        initialTab={drawer?.tab || 'overview'}
        actions={actions}
        onClose={() => setDrawer(null)}
        covered={Boolean(addState)}
      />
    </>
  )
}
