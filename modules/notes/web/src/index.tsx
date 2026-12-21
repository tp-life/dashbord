import React from 'react'
import { FileText } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindNotesContext } from './runtime'

export { configureNotesRuntime, bindNotesContext, dispatchNotesLiveEvent } from './runtime'
export type { NotesHostRuntime } from './runtime'
export { configureNotesIntegrations, getNotesIntegrations } from './integrations'
export type { NotesHostIntegrations, ArticleRefMode, PluginRefPick, HostAssetSource } from './integrations'
export { NotesModule } from './NotesModule'
export { NotesSettingsPane } from './SettingsPane'
export { QuickNote } from './QuickNote'
export { notesApi, noteTitle } from './api'
export type { Note, NotesSettings } from './api'

export const notesWorkbenchModule: WorkbenchModuleUI = {
  id: 'notes',
  title: '笔记',
  icon: 'FileText',
  iconComponent: FileText,
  lazyPage: () => import('./NotesWorkbenchPage'),
  commands: [
    {
      id: 'notes.open',
      title: '打开笔记知识库',
      sub: '管理树状 Markdown 文档、图表与每日闪记',
      run: (ctx) => ctx.navigate({ module: 'notes' }),
    },
  ],
  HomeWidgets: {
    notes: ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindNotesContext(ctx)
      return (
        <div
          className="ui-card"
          style={{ padding: 16, cursor: 'pointer' }}
          onClick={() => ctx.navigate({ module: 'notes' })}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontWeight: 600, fontSize: 14 }}>
            <FileText size={16} />
            <span>笔记</span>
          </div>
          <div style={{ marginTop: 8, fontSize: 12.5, color: 'var(--color-muted)' }}>
            点击进入 Markdown 知识库、图表与每日闪记
          </div>
        </div>
      )
    },
  },
}

export default notesWorkbenchModule
