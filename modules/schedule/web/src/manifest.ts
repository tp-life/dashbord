import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 日程's pure-metadata frontend manifest (zero React/component imports).
 */
export const scheduleManifest: ModuleFrontendManifest = {
  id: 'schedule',
  provides: [
    { id: 'schedule.get_event.v1', title: '读取单条日程详情', description: '按 ID 获取日程事件信息（供笔记内嵌卡片渲染）' },
    { id: 'schedule.upcoming.v1', title: '查询近期日程列表', description: '返回未来指定天数内的日程发生项' },
    { id: 'schedule.quick_create_event.v1', title: '自然语言快速创建日程', description: '解析选中文本中的时间与标题并创建关联日程' },
    { id: 'schedule.open_event_editor.v1', title: '打开日程编辑弹窗', description: '弹出新建或编辑日程对话框' },
    { id: 'schedule.open_occurrence.v1', title: '打开日程或待办发生项', description: '根据发生项类型打开对应日程或待办编辑弹窗' },
    { id: 'schedule.open_todo_editor.v1', title: '打开待办编辑弹窗', description: '弹出指定待办的编辑对话框（支持转入项目看板）' },
    { id: 'schedule.promote_todo.v1', title: '将待办转入项目看板', description: '弹出待办转入项目任务对话框' },
    { id: 'schedule.reminder_options.v1', title: '读取提醒提前量选项', description: '返回定时与全天日程的提醒选项列表供项目任务复用' },
  ],
  contributes: [
    { id: 'schedule.calendar', target: 'notes.content.block', kind: 'block', title: '日历视图', description: '在笔记正文中内嵌实时日历区块（本周 / 本月 / 未来 7 天）' },
    { id: 'schedule.calendar-week', target: 'notes.editor.slash', kind: 'slash-command', title: '日历 · 本周', description: '实时显示本周日程' },
    { id: 'schedule.calendar-month', target: 'notes.editor.slash', kind: 'slash-command', title: '日历 · 本月', description: '月历格子' },
    { id: 'schedule.calendar-upcoming', target: 'notes.editor.slash', kind: 'slash-command', title: '日历 · 未来 7 天', description: '只列有安排的日子' },
    { id: 'schedule.calendar-pick', target: 'notes.editor.slash', kind: 'slash-command', title: '日历视图…', description: '插入实时显示日程的日历（本周 / 本月 / 未来 7 天）' },
    { id: 'schedule.project-upcoming', target: 'projects.detail.cards', kind: 'panel', title: '近期安排' },
    { id: 'schedule.project-todos', target: 'projects.plan.sections', kind: 'panel', title: '关联的个人待办' },
  ],
  consumes: [
    { id: 'notes.search.v1', optional: true, layer: 'backend', degradation: '日程关联笔记选择器不可用' },
    { id: 'notes.list.v1', optional: true, layer: 'backend', degradation: '日程关联笔记列表不可用' },
    { id: 'notes.create.v1', optional: true, layer: 'backend', degradation: '禁用从日程直接新建关联笔记' },
    { id: 'projects.list.v1', optional: true, layer: 'backend', degradation: '待办与日程不显示关联项目选项' },
    { id: 'projects.list_tasks.v1', optional: true, layer: 'backend', degradation: '日程与今日视图不合并项目看板任务' },
    { id: 'projects.get.v1', optional: true, layer: 'backend', degradation: '待办转入项目时不显示里程碑列表' },
    { id: 'projects.get_task.v1', optional: true, layer: 'backend', degradation: '无法从日程读取单条项目任务详情' },
    { id: 'projects.create_task.v1', optional: true, layer: 'backend', degradation: '禁用待办转入项目看板' },
    { id: 'projects.update_task.v1', optional: true, layer: 'backend', degradation: '无法在日程中直接更新项目任务状态' },
    { id: 'projects.open_task_editor.v1', optional: true, layer: 'frontend', degradation: '点击项目任务时回退为简易编辑弹窗' },
  ],
}
