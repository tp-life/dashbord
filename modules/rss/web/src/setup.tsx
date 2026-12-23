import { Newspaper, Sparkles } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ArticleRefMode } from './ArticlePickerPanel'
import { bindRSSContext } from './runtime'

// Loaded when a note's slash menu first opens it, not with the entry chunk.
const ArticlePickerPanel = lazyComponent(() => import('./ArticlePickerPanel').then((m) => m.ArticlePickerPanel))

/**
 * 阅读's frontend registration: binds the module context and contributes article references to
 * 笔记's editor (notes.editor.slash). Nothing here imports notes; the contributions disappear with
 * the reader switched off and are simply never shown without notes.
 */
export function setupRSS(ctx: WorkbenchModuleContext): CleanupFn {
  bindRSSContext(ctx)
  const picker = (mode: ArticleRefMode) => (insertCtx: { insertMarkdown: (md: string) => void; openPopover: (render: (p: { rect: DOMRect | null; close: () => void }) => any) => void }) =>
    insertCtx.openPopover(({ close }) => <ArticlePickerPanel mode={mode} insertMarkdown={insertCtx.insertMarkdown} onClose={close} />)
  const cleanups: CleanupFn[] = [
    ctx.slots.contributeSlash({
      id: 'rss.article-ref',
      contributorId: 'rss',
      target: 'notes.editor.slash',
      title: '引用文章',
      hint: '从阅读里选一篇文章，插入引用卡片或全文',
      icon: Newspaper,
      keywords: 'article rss quote yy wz 引用 文章 阅读 订阅',
      group: '媒体与引用',
      run: picker('quote'),
    }),
    ctx.slots.contributeSlash({
      id: 'rss.ai-summary',
      contributorId: 'rss',
      target: 'notes.editor.slash',
      title: 'AI 摘要',
      hint: '为阅读里的一篇文章生成摘要并插入',
      icon: Sparkles,
      keywords: 'ai summary zy 摘要 总结 文章',
      group: '媒体与引用',
      run: picker('summary'),
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    bindRSSContext(null)
  }
}
