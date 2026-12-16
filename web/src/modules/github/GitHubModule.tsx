import { useCallback, useEffect, useMemo, useState } from 'react'
import { Bell, Settings, Star } from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, type CommandItem } from '../../shell/context'
import { useLiveEvent, useModuleSummary } from '../../shell/live'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'
import { InboxView } from './InboxView'
import { StarsView } from './StarsView'

type TopTab = 'stars' | 'inbox' | 'settings'
const VALID_TABS: readonly TopTab[] = ['stars', 'inbox', 'settings']

export function GitHubModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<TopTab>(() => initialTab('github', VALID_TABS, 'stars'))
  const [rev, setRev] = useState(0)
  const reload = useCallback(() => setRev((n) => n + 1), [])
  // 「设置」 opens 设置 › this module in the settings center.
  useModuleSettingsTab('github', tab, setTab, 'inbox', reload)
  useLiveEvent((ev) => {
    if (ev.type === 'github.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'github' && VALID_TABS.includes(h.tab as TopTab)) setTab(h.tab as TopTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  useEffect(() => {
    if (active) writeHash('github', tab)
  }, [active, tab])

  const unread = Number(useModuleSummary('github')?.metrics.find((m) => m.key === 'unread')?.value || 0)
  const nav = useMemo<NavItem<TopTab>[]>(
    () => [
      { id: 'stars', label: 'Star 仓库', icon: Star },
      { id: 'inbox', label: '动态', icon: Bell, badge: unread || undefined },
      { id: 'settings', label: '设置', icon: Settings },
    ],
    [unread],
  )
  const commands = useMemo<CommandItem[]>(
    () =>
      (
        [
          ['stars', 'GitHub Star 仓库', Star],
          ['inbox', 'GitHub 动态', Bell],
          ['settings', 'GitHub · 设置', Settings],
        ] as const
      ).map(([id, title, icon]) => ({
        id: `github.page.${id}`,
        category: '页面跳转',
        title,
        keywords: ['github', 'star', 'release', 'pr', id],
        icon,
        module: 'github',
        run: () => setTab(id),
      })),
    [],
  )
  useRegisterCommands('github', commands)

  if (!active) return null
  return (
    <ShellLayout nav={<SidebarNav items={nav} active={tab} onSelect={setTab} />}>
      {tab === 'stars' && <StarsView rev={rev} />}
      {tab === 'inbox' && <InboxView rev={rev} />}
    </ShellLayout>
  )
}
