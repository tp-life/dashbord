import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 阅读's pure-metadata frontend manifest (zero React/component imports).
 */
export const rssManifest: ModuleFrontendManifest = {
  id: 'rss',
  provides: [
    { id: 'rss.open_article.v1', title: '打开指定文章', description: '在阅读模块中打开指定 ID 的文章' },
    { id: 'rss.study_collect_item.v1', title: '精读收藏视频', description: '将收藏条目转为阅读视频精读任务并返回文章 ID' },
    { id: 'rss.open_collect_book.v1', title: '打开收藏电子书', description: '从收藏条目打开或导入本地书架电子书' },
    { id: 'rss.reader_prefs.v1', title: '读取阅读排版偏好', description: '返回阅读器字号与版面宽度设置供其他阅读视图复用' },
  ],
  slots: [
    { id: 'rss.reader.actions', kind: 'panel', title: '阅读器按钮', description: '文章 / 视频阅读器工具栏里由其他模块提供的按钮（如收藏）' },
    { id: 'rss.article.marks', kind: 'panel', title: '文章标记', description: '文章列表每篇文章后的小标记（如已收藏）' },
    { id: 'rss.collected.list', kind: 'panel', title: '收藏列表', description: '阅读 › 收藏视图的列表栏；没有提供方时列出加星文章' },
  ],
  contributes: [
    { id: 'rss.article-ref', target: 'notes.editor.slash', kind: 'slash-command', title: '引用文章', description: '从阅读里选一篇文章，插入引用卡片或全文' },
    { id: 'rss.ai-summary', target: 'notes.editor.slash', kind: 'slash-command', title: 'AI 摘要', description: '为阅读里的一篇文章生成摘要并插入' },
  ],
  consumes: [
    { id: 'notes.pick_and_append.v1', optional: true, layer: 'frontend', degradation: '隐藏「引用到笔记」与伴读摘录写入入口' },
    { id: 'notes.open.v1', optional: true, layer: 'frontend', degradation: '隐藏跳转到已关联笔记的入口' },
    { id: 'collect.open_item.v1', optional: true, layer: 'frontend', degradation: '无法从阅读跳转打开对应收藏条目' },
    { id: 'collect.toggle_rss_article.v1', optional: true, layer: 'frontend', degradation: '隐藏文章收藏切换按钮' },
    { id: 'collect.save_excerpt.v1', optional: true, layer: 'frontend', degradation: '隐藏划线摘抄保存到收藏入口' },
    { id: 'collect.lookup_rss.v1', optional: true, layer: 'frontend', degradation: '文章列表不显示已收藏状态标记' },
    { id: 'practice.generate_cards.v1', optional: true, layer: 'frontend', degradation: '隐藏从文章/划线生成学习记忆卡片入口' },
  ],
}
