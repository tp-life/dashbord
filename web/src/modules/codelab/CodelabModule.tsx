import { useCallback, useEffect, useMemo, useState } from 'react'
import { FolderGit2, Plus, Settings, Sparkles } from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, type CommandItem } from '../../shell/context'
import { OPEN_REF_EVENT, useLiveEvent } from '../../shell/live'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'
import { RecommendedView } from './RecommendedView'
import { RepoReader } from './RepoReader'
import { ReposOverview } from './ReposOverview'

type TopTab = 'repos' | 'recommended' | 'settings'
const VALID_TABS: readonly TopTab[] = ['repos', 'recommended', 'settings']

const NAV: NavItem<TopTab>[] = [
  { id: 'repos', label: '我的仓库', icon: FolderGit2 },
  { id: 'recommended', label: '推荐清单', icon: Sparkles },
  { id: 'settings', label: '设置', icon: Settings },
]

export function CodelabModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<TopTab>(() => initialTab('codelab', VALID_TABS, 'repos'))
  const [activeRepoId, setActiveRepoId] = useState<string | null>(null)
  const [addOpen, setAddOpen] = useState(false)
  const [rev, setRev] = useState(0)

  const reload = useCallback(() => setRev((n) => n + 1), [])
  // 「设置」 opens 设置 › this module in the settings center.
  useModuleSettingsTab('codelab', tab, setTab, 'repos', reload)
  useLiveEvent((ev) => {
    if (ev.type === 'codelab.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'codelab' && VALID_TABS.includes(h.tab as TopTab)) {
        setActiveRepoId(null)
        setTab(h.tab as TopTab)
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (active) writeHash('codelab', tab)
  }, [active, tab])

  // Links to one repo's reader (e.g. from 今日规划): {module:'codelab', ref:'repo:<id>'}.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; ref?: string }>).detail
      if (d?.module !== 'codelab' || !d.ref?.startsWith('repo:')) return
      const id = d.ref.slice('repo:'.length)
      if (!id) return
      setTab('repos')
      setActiveRepoId(id)
    }
    window.addEventListener(OPEN_REF_EVENT, on)
    return () => window.removeEventListener(OPEN_REF_EVENT, on)
  }, [])

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `codelab.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' ? '源码 · 设置' : item.label,
        sub: `源码 · ${item.label}`,
        keywords: ['codelab', '源码', item.id],
        icon: item.icon,
        module: 'codelab',
        run: () => {
          setActiveRepoId(null)
          setTab(item.id)
        },
      })),
    [],
  )
  useRegisterCommands('codelab', commands)

  if (!active) return null

  return (
    <ShellLayout
      bleed={Boolean(activeRepoId)}
      actions={
        <button
          type="button"
          onClick={() => {
            setActiveRepoId(null)
            setTab('repos')
            setAddOpen(true)
          }}
          className="ui-btn ui-btn-primary w-full"
        >
          <Plus className="h-3.5 w-3.5" /> 添加源码仓库
        </button>
      }
      nav={
        <SidebarNav
          items={NAV}
          active={tab}
          onSelect={(next) => {
            setActiveRepoId(null)
            setTab(next)
          }}
        />
      }
    >
      {activeRepoId ? (
        <RepoReader repoId={activeRepoId} rev={rev} onBack={() => setActiveRepoId(null)} onReload={reload} />
      ) : (
        <>
          {tab === 'repos' && (
            <ReposOverview
              rev={rev}
              addOpen={addOpen}
              onOpenAdd={() => setAddOpen(true)}
              onCloseAdd={() => setAddOpen(false)}
              onOpen={setActiveRepoId}
              onReload={reload}
            />
          )}
          {tab === 'recommended' && (
            <RecommendedView
              onAdded={(repo) => {
                reload()
                setTab('repos')
                if (repo.cloned) setActiveRepoId(repo.id)
              }}
            />
          )}
        </>
      )}
    </ShellLayout>
  )
}
