import React from 'react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { ScheduleSettingsPane } from './SettingsPane'
import { TodayFocusHomeWidget } from './TodayFocusWidget'
import {
  bindScheduleContext,
  configureScheduleLayout,
  dispatchScheduleLiveEvent,
  formatToastCall,
  openLink,
  pageNotificationsEnabled,
  ScheduleEnvProvider,
  setSchedulePushAdapter,
  type ActivityItem,
  type ScheduleEnvOverrides,
  type ScheduleLayoutOverrides,
  type SchedulePushAdapter,
} from './runtime'
import { canSnooze, SNOOZE_CHOICES, SnoozeButtons, snoozeReminder } from './snooze'

function ScheduleWorkbenchSettingsPane({ ctx }: { ctx: WorkbenchModuleContext }) {
  return (
    <ScheduleEnvProvider ctx={ctx}>
      <ScheduleSettingsPane />
    </ScheduleEnvProvider>
  )
}

/**
 * Standalone, directly reusable Workbench UI Module definition for `schedule` ("日程").
 * Uses `lazyPage` for automatic code splitting and zero imports from `web/src/*` or sibling
 * business modules; ready for direct use in both standalone apps and flagship Dashbord.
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
  lazyPage: () => import('./ScheduleWorkbenchPage'),
  SettingsPane: ScheduleWorkbenchSettingsPane,
  HomeWidgets: {
    'today-focus': TodayFocusHomeWidget,
  },
}

// Re-export portable primitives, widgets, and dialogs for flagship host composition
export * from './api'
export * from './dates'
export { openPlanItem, planItemHasTarget } from './planItemLink'
export { canSnooze, SNOOZE_CHOICES, SnoozeButtons, snoozeReminder } from './snooze'
export { parseQuickTodo } from './quickParse'
export { QuickAdd, quickToTodoInput, todoDueLabel } from './QuickAdd'
export { moveToDay, patchTodos, tomorrow } from './postpone'
export { shiftDays } from './RepeatField'
export { RepeatScopeDialog } from './RepeatScopeDialog'
export { OccurrenceRow, ProjectChip } from './views'
export { EventDialog } from './EventDialog'
export { TodoDialog, PromoteTodoDialog } from './TodoDialog'
export { WhatNowModal } from './WhatNowModal'
export { ScheduleModule, ScheduleReminders, type ScheduleTab } from './ScheduleModule'
export {
  ScheduleSettingsPane,
  TodayFocusHomeWidget,
  ScheduleEnvProvider,
  bindScheduleContext,
  configureScheduleLayout,
  dispatchScheduleLiveEvent,
  setSchedulePushAdapter,
  type ScheduleEnvOverrides,
  type ScheduleLayoutOverrides,
  type SchedulePushAdapter,
}
