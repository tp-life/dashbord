import { useEffect, useState } from 'react'
import { Monitor, NotebookPen, PenLine, WifiOff } from 'lucide-react'
import { Logo } from '../ui/Logo'
import { CapturePage } from './CapturePage'
import { NotesListPage } from './NotesListPage'
import { NoteEditPage } from './NoteEditPage'
import { goMobile, readMobileRoute, switchToDesktop, type MobileRoute } from './route'

function useOnline(): boolean {
  const [online, setOnline] = useState(() => navigator.onLine)
  useEffect(() => {
    const up = () => setOnline(true)
    const down = () => setOnline(false)
    window.addEventListener('online', up)
    window.addEventListener('offline', down)
    return () => {
      window.removeEventListener('online', up)
      window.removeEventListener('offline', down)
    }
  }, [])
  return online
}

const TABS: { key: 'capture' | 'notes'; label: string; icon: typeof PenLine; route: MobileRoute }[] = [
  { key: 'capture', label: '记录', icon: PenLine, route: { page: 'capture' } },
  { key: 'notes', label: '笔记', icon: NotebookPen, route: { page: 'notes' } },
]

/**
 * Phone shell ("#m"): a focused layout for writing and reading notes on the go, with a bottom tab
 * bar sized for thumbs. Everything else stays in the full panel ("桌面版").
 */
export default function MobileApp() {
  const [route, setRoute] = useState<MobileRoute>(readMobileRoute)
  const online = useOnline()

  useEffect(() => {
    const onHash = () => setRoute(readMobileRoute())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Lift the shared toast stack above the tab bar while the mobile shell is shown.
  useEffect(() => {
    const root = document.documentElement
    root.style.setProperty('--ticker-h', 'calc(64px + env(safe-area-inset-bottom))')
    root.classList.add('is-mobile-shell')
    return () => {
      root.style.removeProperty('--ticker-h')
      root.classList.remove('is-mobile-shell')
    }
  }, [])

  const activeTab = route.page === 'capture' ? 'capture' : 'notes'
  const editing = route.page === 'note'

  return (
    <div className="ui-page-canvas flex h-[100dvh] flex-col">
      {!editing && (
        <header className="flex shrink-0 items-center justify-between gap-3 px-4 pb-2 pt-[calc(env(safe-area-inset-top)+12px)]">
          <div className="flex items-center gap-2">
            <Logo size={26} />
            <span className="text-[17px] font-semibold tracking-[-0.015em] text-ink">{activeTab === 'capture' ? '记录' : '笔记'}</span>
          </div>
          {!online && (
            <span className="inline-flex items-center gap-1 rounded-full border border-tone-warn-line bg-tone-warn-soft px-2.5 py-0.5 text-[12px] text-tone-warn">
              <WifiOff className="h-3 w-3" /> 离线
            </span>
          )}
        </header>
      )}

      <main className={`min-h-0 flex-1 overflow-y-auto px-4 pb-6 ${editing ? 'pt-[env(safe-area-inset-top)]' : 'pt-2'}`}>
        {route.page === 'capture' && <CapturePage />}
        {route.page === 'notes' && <NotesListPage />}
        {route.page === 'note' && <NoteEditPage key={route.id} id={route.id} />}
      </main>

      <nav className="ui-glass grid shrink-0 grid-cols-3 border-t border-hairline pb-[env(safe-area-inset-bottom)]" aria-label="手机版导航">
        {TABS.map((t) => {
          const on = activeTab === t.key
          const Icon = t.icon
          return (
            <button
              key={t.key}
              type="button"
              onClick={() => goMobile(t.route)}
              aria-current={on ? 'page' : undefined}
              className={`flex h-16 flex-col items-center justify-center gap-1 text-[11px] ${on ? 'text-primary' : 'text-muted'}`}
            >
              <Icon className="h-[22px] w-[22px]" strokeWidth={on ? 2.2 : 1.8} />
              {t.label}
            </button>
          )
        })}
        <button type="button" onClick={switchToDesktop} className="flex h-16 flex-col items-center justify-center gap-1 text-[11px] text-muted">
          <Monitor className="h-[22px] w-[22px]" strokeWidth={1.8} />
          桌面版
        </button>
      </nav>
    </div>
  )
}
