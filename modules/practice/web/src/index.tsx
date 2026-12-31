// 学习模块的工作台入口。页面和首页块分别注册，允许宿主独立控制显隐。
import { PracticeGoalsWidget, PracticeDailyWidget, PracticeKnowledgeWidget, PracticeHeatmapWidget, PracticeReportsWidget } from './PracticeHomeWidgets'
export { PracticeGoalsWidget, PracticeDailyWidget, PracticeKnowledgeWidget, PracticeHeatmapWidget, PracticeReportsWidget }
import { PracticeAdviceWidget } from './PracticeAdviceWidget'
export { PracticeAdviceWidget }
import { PracticeQuickReviewWidget } from './PracticeQuickReviewWidget'
export { PracticeQuickReviewWidget }
import { practiceMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { PracticeTodayWidget } from './PracticeTodayWidget'

export { PracticeModule } from './PracticeModule'
export { PracticeTodayWidget } from './PracticeTodayWidget'
export { PracticeSettingsPane } from './SettingsPane'
export * from './api'

export const practiceWorkbenchModule: WorkbenchModuleUI = {
  ...practiceMeta,
  lazyPage: () => import('./PracticeWorkbenchPage'),
  HomeWidgets: {
    // 八个渲染入口均无参数，返回已启用的学习组件，加载错误由各组件展示。
    'practice-goals': () => <PracticeGoalsWidget />,
    'practice-daily': () => <PracticeDailyWidget />,
    'practice-knowledge': () => <PracticeKnowledgeWidget />,
    'practice-heatmap': () => <PracticeHeatmapWidget />,
    'practice-reports': () => <PracticeReportsWidget />,
    'practice-advice': () => <PracticeAdviceWidget active={true} />,
    'practice-quick-review': () => <PracticeQuickReviewWidget active={true} />,
    'practice-today': () => <PracticeTodayWidget active={true} />,
  },
}

export default practiceWorkbenchModule
