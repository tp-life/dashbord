import { useMemo } from 'react'
import { Rocket } from 'lucide-react'
import { configureShellHome, type ActivityItem } from '@workbench/shell'
import { lazyComponent } from '@workbench/ui'
import { canSnooze, SnoozeButtons } from '@workbench-modules/schedule/snooze'
import { allStepsDone, GETTING_STARTED_BLOCK, GettingStartedWidget, useOnboarding } from './GettingStarted'
import './homeRegistry'

const CriticalWarningsBanner = lazyComponent(() => import('@workbench-modules/warnings/WarningsUI').then((m) => m.CriticalWarningsBanner))

/** Modules rendered as rich interactive widgets on the home page rather than summary metric cards. */
const WIDGET_MODULES = ['schedule', 'notes', 'rss', 'collect', 'assets', 'hot', 'practice', 'codelab', 'devtools', 'github', 'network', 'tailscale', 'frp']

/*
 * The flagship's pieces of the kernel home page and notification center (docs/plans/shell-convergence.md
 * C5): onboarding as the lead block, the critical-warnings banner, the summary-card icon tints, and
 * snoozing a recent reminder from the notification center.
 */

/** Older reminders are history; their items have usually passed. */
const SNOOZE_WINDOW = 24 * 3600_000

function SnoozeActions({ item, markRead }: { item: ActivityItem; markRead: () => void }) {
  if (!canSnooze(item) || Date.now() - new Date(item.at).getTime() >= SNOOZE_WINDOW) return null
  return <SnoozeButtons a={item} onDone={markRead} />
}

function useGettingStarted(active: boolean) {
  const { steps, hidden, layoutLoaded } = useOnboarding(active)
  return useMemo(
    () => ({
      // Keep the block registered while explicitly hidden so 「编辑布局」 can still unhide it,
      // without issuing any network requests while hidden.
      visible: layoutLoaded && (hidden || (!!steps && !allStepsDone(steps))),
      render: (_editing: boolean, dismiss?: () => void) => (steps ? <GettingStartedWidget steps={steps} onDismiss={dismiss} /> : null),
    }),
    [steps, hidden, layoutLoaded],
  )
}

configureShellHome({
  widgetModules: WIDGET_MODULES,
  iconTints: {
    projects: 'bg-primary-soft text-primary border-tone-info-line/70',
    deploy: 'bg-violet-500/10 text-violet-400 border-violet-500/20',
    local: 'bg-tone-ok-soft text-tone-ok border-tone-ok-line/70',
    proxyd: 'bg-cyan-500/10 text-cyan-400 border-cyan-500/20',
    tailscale: 'bg-sky-500/10 text-sky-400 border-sky-500/20',
  },
  Banner: CriticalWarningsBanner,
  leadBlock: { id: GETTING_STARTED_BLOCK, title: '开始使用', icon: Rocket, useLead: useGettingStarted },
  ActivityActions: SnoozeActions,
})
