/** 收藏模块的条目能力和收藏回执。仅供本模块内部使用，消费方按版本独立定义消息，v1 只增加可选字段。 */

export interface CollectFrontendCapabilities {
  /** Opens a 收藏 item's detail (tags, note, snapshot). */
  'collect.open_item.v1': { req: { id: string }; res: Record<string, never> }
  /** Which of these RSS articles are collected: article id → item id. */
  'collect.lookup_rss.v1': { req: { article_ids: string[] }; res: { found: Record<string, string> } }
  /**
   * 收藏 on an RSS article, like the reader's 收藏 button: opens the item when it is already
   * collected, otherwise collects it and confirms with a toast.
   */
  'collect.toggle_rss_article.v1': { req: { article_id: string }; res: { item_id: string; created: boolean } }
  /** Saves a passage (an excerpt of an RSS article, or any text) and confirms with a toast. */
  'collect.save_excerpt.v1': {
    req: {
      content: string
      /** The RSS article the passage is from (kept as its source). */
      article_id?: string
      /** Without article_id: title / source / source_label / meta of a text item. */
      title?: string
      note?: string
      source?: string
      source_label?: string
      meta?: Record<string, unknown>
    }
    res: { item_id: string }
  }
}
