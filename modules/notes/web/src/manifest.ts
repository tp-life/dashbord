import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 笔记's pure-metadata frontend manifest (zero React/component imports).
 * Referenced by setup.tsx for slot registration and loaded eagerly by App.tsx for settings UI
 * topology and strict declaration checks without affecting lazy page code-splitting.
 */
export const notesManifest: ModuleFrontendManifest = {
  id: 'notes',
  provides: [
    {
      id: 'notes.pick_and_append.v1',
      title: '选择笔记并追加内容',
      description: '弹出笔记选择器（最近/搜索/新建/今日闪记），将 Markdown 追加到目标笔记',
    },
    {
      id: 'notes.open.v1',
      title: '打开指定笔记',
      description: '跳转到笔记模块并定位到目标笔记',
    },
  ],
  slots: [
    { id: 'notes.toolbar.actions', kind: 'action', title: '笔记编辑器工具栏操作', description: '在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作' },
    { id: 'notes.page.menu', kind: 'action', title: '笔记更多菜单', description: '当前打开笔记「更多」菜单里由其他模块提供的操作（生成知识卡片等）' },
    { id: 'notes.editor.slash', kind: 'slash-command', title: '笔记斜杠命令菜单', description: '在编辑器输入 / 时由其他模块提供的插入项（引用文章、AI 摘要等）' },
    { id: 'notes.content.block', kind: 'block', title: '笔记内嵌区块', description: '其他模块在笔记正文中渲染的引用块，模块关闭时原样保留' },
    { id: 'notes.editor.selection', kind: 'selection-action', title: '笔记选区动作', description: '选中正文后浮出的跨模块动作' },
  ],
  contributes: [
    { id: 'notes.mermaid', target: 'codelab.diagram.renderers', kind: 'panel', title: 'Mermaid 图' },
  ],
  consumes: [
    { id: 'practice.generate_cards.v1', optional: true, layer: 'frontend', degradation: '收件箱不显示生成知识卡片入口' },
    { id: 'assets.list_sources.v1', optional: true, layer: 'frontend', degradation: '设置页隐藏素材中心图床选择项' },
    { id: 'schedule.get_event.v1', optional: true, layer: 'frontend', degradation: '内嵌日程引用不显示事件详情' },
    { id: 'schedule.upcoming.v1', optional: true, layer: 'frontend', degradation: '内嵌日程选择器不可用' },
    { id: 'schedule.quick_create_event.v1', optional: true, layer: 'frontend', degradation: '隐藏选中文本快速创建日程入口' },
    { id: 'schedule.open_event_editor.v1', optional: true, layer: 'frontend', degradation: '隐藏内嵌日程编辑弹窗入口' },
  ],
}
