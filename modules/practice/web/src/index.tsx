import React from 'react'
import { GraduationCap } from 'lucide-react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { PracticeTodayWidget } from './PracticeTodayWidget'

export { configurePracticeIntegrations, type PracticeIntegrations } from './runtime'
export { PracticeModule } from './PracticeModule'
export { PracticeTodayWidget } from './PracticeTodayWidget'
export { PracticeSettingsPane } from './SettingsPane'
export * from './api'

export const practiceWorkbenchModule: WorkbenchModuleUI = {
  id: 'practice',
  title: '学习',
  icon: 'GraduationCap',
  iconComponent: GraduationCap,
  lazyPage: () => import('./PracticeWorkbenchPage'),
  commands: [
    {
      id: 'practice.open',
      title: '打开学习与刷题',
      sub: 'LeetCode 刷题、SM-2 复习卡片与 AI 模拟面试',
      run: (ctx) => ctx.navigate({ module: 'practice' }),
    },
  ],
  HomeWidgets: {
    'practice-today': () => <PracticeTodayWidget active={true} />,
  },
}

export default practiceWorkbenchModule
