import { useCallback, useEffect, useMemo, useState } from 'react'
import { Cable, Gauge, Laptop, Layers, LayoutDashboard, ListFilter, Loader2, Monitor, Network, Rss, ScrollText, Settings, Stethoscope, Waypoints } from 'lucide-react'
import { api } from '../../api'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, type CommandItem } from '../../shell/context'
import { ConnectorStateBanner, useConnectorSpec, useModuleTab } from '../connectorKit'
import { ConnectionsTab, LogsTab } from './ActivityPages'
import { DiagnosticsPage } from './DiagnosticsPage'
import { DesktopPage } from './remote/DesktopPage'
import { RemoteAccessPage } from './remote/RemoteAccessPage'
import { GroupsPage } from './GroupsPage'
import { NodesPage } from './NodesPage'
import { MODES, OverviewPage } from './OverviewPage'
import { PortsPage } from './PortsPage'
import { RulesPage } from './RulesPage'
import { SettingsPage } from './SettingsPage'
import { SubscriptionsPage } from './SubscriptionsPage'
import { BASE, ErrorBox, normalizeOverview, useAct, type Overview } from './shared'

type Tab = 'overview' | 'nodes' | 'subs' | 'ports' | 'groups' | 'rules' | 'conns' | 'settings' | 'logs' | 'diagnostics' | 'remote' | 'desktop'
const TABS: readonly Tab[] = ['overview', 'nodes', 'subs', 'ports', 'groups', 'rules', 'conns', 'settings', 'logs', 'diagnostics', 'remote', 'desktop']

/** proxyd connector module: every proxy feature natively, remote access and desktop as native pages over the relay. */
export function ProxydModule({ active }: { active: boolean }) {
  const [tab, setTab] = useModuleTab<Tab>('proxyd', TABS, 'overview', active)
  const [ov, setOv] = useState<Overview | null>(null)
  const [err, setErr] = useState('')
  const { services } = useConnectorSpec('proxyd')

  const refresh = useCallback(async () => {
    try {
      setOv(normalizeOverview(await api<Overview>(`${BASE}/overview`)))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])
  const { busy, act } = useAct(refresh)

  // The overview drives most pages; poll faster while a speed test runs. Embedded pages don't need it.
  const embedded = tab === 'remote' || tab === 'desktop'
  useEffect(() => {
    if (!active || embedded) return
    refresh()
    const t = setInterval(refresh, ov?.testing ? 2000 : 5000)
    return () => clearInterval(t)
  }, [active, embedded, refresh, ov?.testing])

  const commands = useMemo<CommandItem[]>(
    () => [
      ...MODES.map((m) => ({
        id: 'proxyd-mode-' + m.id,
        category: 'proxyd',
        title: `代理模式切换为「${m.label}」`,
        icon: Waypoints,
        module: 'proxyd',
        run: () => act('mode', 'POST', '/mode', { mode: m.id }, `已切换为${m.label}模式`),
      })),
      { id: 'proxyd-test', category: 'proxyd', title: 'proxyd 全部测速', icon: Gauge, module: 'proxyd', run: () => act('test', 'POST', '/test', {}, '已开始测速') },
      { id: 'proxyd-refresh', category: 'proxyd', title: 'proxyd 同步全部订阅', icon: Rss, module: 'proxyd', run: () => act('refresh-all', 'POST', '/refresh', {}, '已开始同步全部订阅') },
    ],
    [act],
  )
  useRegisterCommands('proxyd', commands)

  if (!active) return null

  const P = '代理'
  const nav: NavItem<Tab>[] = [
    { id: 'overview', label: '概览', icon: LayoutDashboard },
    { id: 'nodes', label: '节点', icon: Network, badge: ov?.nodes.length, section: P },
    { id: 'subs', label: '订阅', icon: Rss, badge: ov?.subscriptions.length, alert: ov?.subscriptions.some((s) => s.state === 'error'), section: P },
    { id: 'ports', label: '代理入口', icon: Gauge, section: P },
    { id: 'groups', label: '策略分组', icon: Layers, section: P },
    { id: 'rules', label: '访问规则', icon: ListFilter, badge: ov?.custom_rules.length, section: P },
    { id: 'conns', label: '活动连接', icon: Cable, section: P },
    { id: 'remote', label: '远程访问', icon: Laptop, section: '远程' },
    { id: 'desktop', label: '远程桌面', icon: Monitor, section: '远程' },
    { id: 'settings', label: '设置', icon: Settings, section: '系统' },
    { id: 'diagnostics', label: '诊断中心', icon: Stethoscope, section: '系统' },
    { id: 'logs', label: '运行日志', icon: ScrollText, section: '系统' },
  ]

  const needsOv = !['conns', 'logs', 'diagnostics', 'remote', 'desktop'].includes(tab)
  return (
    <ShellLayout nav={<SidebarNav items={nav} active={tab} onSelect={setTab} />} footer={ov?.version_check?.current ? <span>proxyd {ov.version_check.current}</span> : <span>proxyd</span>}>
      <ConnectorStateBanner id="proxyd" />
      {needsOv && err && !ov && <ErrorBox msg={err} />}
      {needsOv && !ov && !err && <Loader2 className="h-5 w-5 animate-spin text-slate-500" />}
      {ov && tab === 'overview' && <OverviewPage ov={ov} busy={busy} act={act} services={services} onRefresh={refresh} active={active} onNavigate={(t) => setTab(t as Tab)} />}
      {ov && tab === 'nodes' && <NodesPage ov={ov} act={act} busy={busy} active={active} />}
      {ov && tab === 'subs' && <SubscriptionsPage ov={ov} act={act} busy={busy} />}
      {ov && tab === 'ports' && <PortsPage ov={ov} act={act} busy={busy} />}
      {ov && tab === 'groups' && <GroupsPage ov={ov} act={act} busy={busy} />}
      {ov && tab === 'rules' && <RulesPage ov={ov} act={act} busy={busy} active={active} />}
      {ov && tab === 'settings' && <SettingsPage ov={ov} act={act} busy={busy} active={active} />}
      {tab === 'conns' && <ConnectionsTab active={active} />}
      {tab === 'logs' && <LogsTab active={active} />}
      {tab === 'diagnostics' && <DiagnosticsPage active={active} />}
      {tab === 'remote' && <RemoteAccessPage active={active} />}
      {tab === 'desktop' && <DesktopPage active={active} />}
    </ShellLayout>
  )
}
