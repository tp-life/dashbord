import React from 'react'
import { BookOpen } from 'lucide-react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { HighlightsReviewWidget } from './HighlightsWidget'
import { BooksReadingWidget } from './books/Widgets'

export { configureRSSIntegrations, type RSSIntegrations } from './runtime'
export { RSSModule } from './RSSModule'
export { CompanionPanel, SELECTION_PROMPTS, useSelectionToolbar } from './Companion'
export { PushFeedAccess } from './PushFeed'
export { RSSSettingsPane } from './SettingsPane'
export { HighlightsReviewWidget } from './HighlightsWidget'
export { BooksReadingWidget } from './books/Widgets'
export { BookFilesOverviewPanel } from './books/Settings'
export { articleFragment } from './articleHtml'
export * from './api'

export const rssWorkbenchModule: WorkbenchModuleUI = {
  id: 'rss',
  title: '阅读',
  icon: 'BookOpen',
  iconComponent: BookOpen,
  lazyPage: () => import('./RSSWorkbenchPage'),
  commands: [
    {
      id: 'rss.open',
      title: '打开阅读器',
      sub: 'RSS 订阅、视频精读、播客听读与本地书架',
      run: (ctx) => ctx.navigate({ module: 'rss' }),
    },
  ],
  HomeWidgets: {
    'highlights-review': () => <HighlightsReviewWidget active={true} />,
    'books-reading': () => <BooksReadingWidget active={true} />,
  },
}

export default rssWorkbenchModule
