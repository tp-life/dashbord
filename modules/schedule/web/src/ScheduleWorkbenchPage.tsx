import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { ScheduleModule, type ScheduleTab } from './ScheduleModule'
import { OPEN_REF_EVENT, ScheduleEnvProvider } from './runtime'

const VALID_TABS: readonly ScheduleTab[] = ['today', 'goals', 'todos', 'agenda', 'week', 'month']

export function ScheduleWorkbenchPage({
  ctx,
  active,
  activeTab,
  activeRef,
  onSelectTab,
  onClearRef,
}: WorkbenchPageProps) {
  const resolvedTab: ScheduleTab = VALID_TABS.includes(activeTab as ScheduleTab) ? (activeTab as ScheduleTab) : 'agenda'

  useEffect(() => {
    if (!activeRef) return
    const timer = setTimeout(() => {
      window.dispatchEvent(
        new CustomEvent(OPEN_REF_EVENT, {
          detail: { module: 'schedule', tab: resolvedTab, ref: activeRef },
        }),
      )
      onClearRef?.()
    }, 30)
    return () => clearTimeout(timer)
  }, [activeRef, onClearRef, resolvedTab])

  return (
    <ScheduleEnvProvider ctx={ctx}>
      <ScheduleModule
        active={active ?? true}
        controlledTab={resolvedTab}
        onControlledTabChange={(next) => onSelectTab(next)}
      />
    </ScheduleEnvProvider>
  )
}

export default ScheduleWorkbenchPage
