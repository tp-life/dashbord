/** 阅读模块的文章能力和阅读器插槽。仅供本模块内部使用，消费方按版本独立定义消息，v1 只增加可选字段。 */

export interface RSSFrontendCapabilities {
  /** Opens an article (or a study video / episode) in the reader. */
  'rss.open_article.v1': { req: { article_id: string }; res: Record<string, never> }
  /** Creates (or finds) the 转写学习 article for a 收藏 item's video / audio and returns it. */
  'rss.study_collect_item.v1': { req: { collect_item_id: string }; res: { article_id: string } }
  /** Adds a 收藏 item's EPUB / PDF to 书架 (deduplicated) and opens it. */
  'rss.open_collect_book.v1': { req: { collect_item_id: string }; res: { book_id: string } }
  /** The reader's typography, for other reading views (e.g. 收藏 snapshots). */
  'rss.reader_prefs.v1': { req: Record<string, never>; res: { font_size: number; width: 'normal' | 'wide' } }
}

/** Slots the reader declares (`panel` slots). */
export type RSSSlotId =
  /** Buttons in the article / video reader's toolbar (e.g. 收藏). */
  | 'rss.reader.actions'
  /** A small mark after an article in the list (e.g. 已收藏). */
  | 'rss.article.marks'
  /** The list column of the 收藏 view (#rss/starred); without a contribution the reader lists starred articles. */
  | 'rss.collected.list'

/** Payload of `rss.reader.actions` and `rss.article.marks`. */
export interface RSSArticlePayload {
  article_id: string
  /** Toolbar button class (rss.reader.actions). */
  className?: string
}

/** Payload of `rss.collected.list`. */
export interface RSSCollectedListPayload {
  /** The open article, for highlighting its row. */
  active_article_id: string
  /** Opens an article of the list in the reader (video: it is a 转写学习 item). */
  openArticle: (articleId: string, opts: { video: boolean }) => void
}
