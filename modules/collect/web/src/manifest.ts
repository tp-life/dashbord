import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 收藏's pure-metadata frontend manifest (zero React/component imports).
 */
export const collectManifest: ModuleFrontendManifest = {
  id: 'collect',
  provides: [
    { id: 'collect.open_item.v1', title: '打开指定收藏条目', description: '跳转到收藏模块并定位到目标条目' },
    { id: 'collect.lookup_rss.v1', title: '批量查询阅读文章收藏状态', description: '返回已收藏阅读文章 ID 到收藏条目 ID 的映射' },
    { id: 'collect.toggle_rss_article.v1', title: '收藏或打开阅读文章', description: '未收藏时收藏该阅读文章，已收藏时直接打开对应条目' },
    { id: 'collect.save_excerpt.v1', title: '保存摘抄到收藏', description: '将文章或外部选中文本保存为带出处的收藏摘抄' },
  ],
  contributes: [
    { id: 'collect.rss-button', target: 'rss.reader.actions', kind: 'panel', title: '收藏' },
    { id: 'collect.rss-mark', target: 'rss.article.marks', kind: 'panel', title: '已收藏' },
    { id: 'collect.rss-list', target: 'rss.collected.list', kind: 'panel', title: '收藏' },
    { id: 'collect.note-block', target: 'notes.content.block', kind: 'block', title: '收藏引用卡片', description: '在笔记正文中内嵌随收藏更新的卡片区块' },
    { id: 'collect.embed', target: 'notes.editor.slash', kind: 'slash-command', title: '收藏', description: '从收藏里选一条，嵌入为卡片（随收藏更新）' },
    { id: 'collect.excerpt', target: 'notes.editor.selection', kind: 'action', title: '收藏为摘抄' },
    { id: 'collect.hot-item', target: 'hot.item.actions', kind: 'action', title: '收藏' },
  ],
  consumes: [
    { id: 'notes.pick_and_append.v1', optional: true, layer: 'frontend', degradation: '隐藏快照阅读器「引用到笔记」入口' },
    { id: 'rss.open_article.v1', optional: true, layer: 'frontend', degradation: '无法从收藏直接跳转回阅读文章' },
    { id: 'rss.study_collect_item.v1', optional: true, layer: 'frontend', degradation: '隐藏视频/音频收藏的「精读」入口' },
    { id: 'rss.open_collect_book.v1', optional: true, layer: 'frontend', degradation: '隐藏电子书收藏的「在书架打开」入口' },
    { id: 'rss.reader_prefs.v1', optional: true, layer: 'frontend', degradation: '快照阅读器使用默认排版字号与宽度' },
    { id: 'assets.save_from_collect.v1', optional: true, layer: 'frontend', degradation: '隐藏「转存到素材中心」入口' },
    { id: 'practice.generate_cards.v1', optional: true, layer: 'frontend', degradation: '隐藏从收藏摘录生成学习记忆卡片入口' },
  ],
}
