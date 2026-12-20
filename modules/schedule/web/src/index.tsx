import React, { useEffect } from 'react'
import type { WorkbenchModuleContext, WorkbenchModuleUI, WorkbenchPageProps } from '@workbench/sdk'
import { ScheduleModule, type ScheduleTab } from './ScheduleModule'
import { ScheduleSettingsPane } from './SettingsPane'
import { TodayFocusHomeWidget } from './TodayFocusWidget'
import {
  bindScheduleContext,
  dispatchScheduleLiveEvent,
  formatToastCall,
  OPEN_REF_EVENT,
  openLink,
  pageNotificationsEnabled,
  ScheduleEnvProvider,
  type ActivityItem,
} from './runtime'
import { canSnooze, SNOOZE_CHOICES, snoozeReminder } from './snooze'

const VALID_TABS: readonly ScheduleTab[] = ['today', 'goals', 'todos', 'agenda', 'week', 'month']

function ScheduleWorkbenchPage({ ctx, activeTab, activeRef, onSelectTab, onClearRef }: WorkbenchPageProps) {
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
        active
        controlledTab={resolvedTab}
        onControlledTabChange={(next) => onSelectTab(next)}
      />
    </ScheduleEnvProvider>
  )
}

function ScheduleWorkbenchSettingsPane({ ctx }: { ctx: WorkbenchModuleContext }) {
  return (
    <ScheduleEnvProvider ctx={ctx}>
      <ScheduleSettingsPane />
    </ScheduleEnvProvider>
  )
}

/**
 * Standalone, directly reusable Workbench UI Module definition for `schedule` ("日程").
 * Zero imports from `web/src/*` or sibling business modules; ready for direct use in both
 * standalone apps (`examples/schedule-workbench`) and future split repositories.
 */
export const scheduleModule: WorkbenchModuleUI = {
  id: 'schedule',
  title: '日程',
  subtitle: '今日 · 日历 · 待办 · 目标',
  icon: 'calendar',
  group: '效率',
  fullBleed: true,
  activationEvents: ['onStartup'],
  commands: [
    {
      id: 'today',
      title: '日程：打开今日聚焦规划',
      sub: '今日规划 · WhatNow',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'today' }),
    },
    {
      id: 'goals',
      title: '日程：管理远期与短期目标',
      sub: '目标进度与拆解',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'goals' }),
    },
    {
      id: 'todos',
      title: '日程：打开 GTD 待办清单',
      sub: '收集箱 · 今天 · 自定义清单',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'todos' }),
    },
    {
      id: 'agenda',
      title: '日程：打开日程列表视图',
      sub: '日历',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'agenda' }),
    },
    {
      id: 'week',
      title: '日程：打开周视图',
      sub: '日历 · 拖拽排期',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'week' }),
    },
    {
      id: 'month',
      title: '日程：打开月视图（含农历与法定节假日调休）',
      sub: '日历',
      run: (ctx) => ctx.navigate({ module: 'schedule', tab: 'month' }),
    },
  ],
  setup(ctx) {
    bindScheduleContext(ctx)
    return ctx.events.subscribe((ev) => {
      const act: ActivityItem | undefined =
        ev.type === 'schedule.reminder'
          ? {
              seq: ev.seq,
              type: ev.type,
              title: ev.summary || '日程提醒',
              detail: ev.detail,
              link: ev.link,
            }
          : undefined

      dispatchScheduleLiveEvent({ ...ev, activity: act })

      if (ev.type === 'schedule.reminder' && act) {
        const link = act.link || { module: 'schedule', tab: 'agenda' }
        const notify = (msg: string, isErr?: boolean) => formatToastCall(ctx, msg, isErr)
        ctx.media.playSfx('chime')
        ctx.ui.toast({
          tone: 'info',
          message: act.title,
          detail: act.detail,
          durationMs: 20000,
          link,
          actionLabel: link.tab === 'todos' ? '查看待办' : '查看日程',
          onAction: () => openLink(link),
          buttons: canSnooze(act)
            ? SNOOZE_CHOICES.map((c) => ({
                label: c.label,
                onClick: () => void snoozeReminder(act, c.id, notify),
              }))
            : undefined,
        })
        try {
          if (pageNotificationsEnabled() && 'Notification' in window && Notification.permission === 'granted') {
            const n = new Notification(act.title.replace(/^(日程|待办)提醒：/, ''), {
              body: act.detail || '',
              tag: `${ctx.brand.app_id}-reminder-${act.seq || Date.now()}`,
            })
            n.onclick = () => {
              window.focus()
              openLink(link)
              n.close()
            }
          }
        } catch {
          // ignore notification errors in restricted contexts
        }
      }
    })
  },
  Page: ScheduleWorkbenchPage,
  SettingsPane: ScheduleWorkbenchSettingsPane,
  HomeWidgets: {
    'today-focus': TodayFocusHomeWidget,
  },
}

export * from './api'
export * from './dates'
export { ScheduleModule, ScheduleSettingsPane, TodayFocusHomeWidget }
