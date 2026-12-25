/*
 * Quick-add parser for Chinese natural language (明天 15:00 周会 / 每周一 10点 例会 提前10分钟 / 待办 …):
 * shared via @workbench/ui/datetime so other modules (项目任务, 笔记) parse the same phrases.
 */
export { cnNum, hasTodoPrefix, parseQuick, parseQuickTodo, stripTodoPrefix, type QuickEvent, type QuickTodo } from '@workbench/ui/datetime'
