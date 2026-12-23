import { rssMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { setupRSS } from './setup'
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
  ...rssMeta,
  lazyPage: () => import('./RSSWorkbenchPage'),
  setup: setupRSS,
  HomeWidgets: {
    'highlights-review': () => <HighlightsReviewWidget active={true} />,
    'books-reading': () => <BooksReadingWidget active={true} />,
  },
}

export default rssWorkbenchModule
