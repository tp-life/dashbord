import { useEffect, type ReactNode } from 'react'
import { moduleContextFor } from '@workbench/shell'
import { bindScheduleContext, ScheduleEnvProvider, setSchedulePushAdapter } from '@workbench-modules/schedule/runtime'
import { disablePush, enablePush, pushStatus, pushSupport, testPush } from './push'

/**
 * Gives 日程 its module context app-wide (reminders, home blocks and the page all read it): the
 * kernel shell's context for "schedule", plus the flagship's Web Push client for its settings pane.
 */
export function WorkbenchScheduleHost({ children }: { children: ReactNode }) {
  useEffect(() => {
    setSchedulePushAdapter({ pushSupport, pushStatus, enablePush, disablePush, testPush })
    return () => setSchedulePushAdapter(null)
  }, [])

  const ctx = moduleContextFor('schedule')
  bindScheduleContext(ctx)
  return <ScheduleEnvProvider ctx={ctx}>{children}</ScheduleEnvProvider>
}
