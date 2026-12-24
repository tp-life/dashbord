import { Newspaper, Sparkles } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ArticleRefMode } from './ArticlePickerPanel'
import { bindRSSContext } from './runtime'
import type { RSSFrontendCapabilities as Caps } from './contract'

// Loaded when a note's slash menu first opens it, not with the entry chunk.
const ArticlePickerPanel = lazyComponent(() => import('./ArticlePickerPanel').then((m) => m.ArticlePickerPanel))

/**
 * 阅读's frontend registration: binds the module context and contributes article references to
 * 笔记's editor (notes.editor.slash). Nothing here imports notes; the contributions disappear with
 * the reader switched off and are simply never shown without notes.
 */
export function setupRSS(ctx: WorkbenchModuleContext): CleanupFn {
  bindRSSContext(ctx)
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const picker = (mode: ArticleRefMode) => (insertCtx: { insertMarkdown: (md: string) => void; openPopover: (render: (p: { rect: DOMRect | null; close: () => void }) => any) => void }) =>
    insertCtx.openPopover(({ close }) => <ArticlePickerPanel mode={mode} insertMarkdown={insertCtx.insertMarkdown} onClose={close} />)
  const cleanups: CleanupFn[] = [
    ctx.slots.declareSlot({ id: 'rss.reader.actions', kind: 'panel', title: '阅读器按钮', description: '文章 / 视频阅读器工具栏里由其他模块提供的按钮（如收藏）' }),
    ctx.slots.declareSlot({ id: 'rss.article.marks', kind: 'panel', title: '文章标记', description: '文章列表每篇文章后的小标记（如已收藏）' }),
    ctx.slots.declareSlot({ id: 'rss.collected.list', kind: 'panel', title: '收藏列表', description: '阅读 › 收藏视图的列表栏；没有提供方时列出加星文章' }),
    provide('rss.open_article.v1', async ({ article_id }) => {
      const { openArticle } = await import('./api')
      openArticle(article_id)
      return {}
    }),
    provide('rss.study_collect_item.v1', async ({ collect_item_id }) => {
      const { videoApi } = await import('./api')
      const r = await videoApi.study({ collect_item_id })
      return { article_id: r.article.id }
    }),
    provide('rss.open_collect_book.v1', async ({ collect_item_id }) => {
      const { booksApi } = await import('./books/api')
      const r = await booksApi.fromCollect(collect_item_id)
      window.location.hash = `#rss/books/${r.book.id}`
      return { book_id: r.book.id }
    }),
    provide('rss.reader_prefs.v1', async () => {
      const { rssApi } = await import('./api')
      const s = await rssApi.settings()
      return { font_size: s.font_size || 17, width: s.width === 'wide' ? 'wide' : 'normal' }
    }),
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
