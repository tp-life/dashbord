import React, { useEffect, useRef, useState } from 'react'
import { Dialog, Field } from '@workbench/ui'
import { getActiveScheduleContext, openLink, useShell } from './runtime'

// ---------------- Optional Sibling Module Contracts (Broker-Decoupled) ----------------

export interface Note {
  id: string
  title: string
  icon?: string
  content?: string
  updated_at?: string
}

export function noteTitle(n: Pick<Note, 'title' | 'icon'>): string {
  const t = (n.title || '').trim() || '无标题笔记'
  return n.icon ? `${n.icon} ${t}` : t
}

export function openNote(noteId: string) {
  if (!noteId) return
  openLink({ module: 'notes', ref: noteId })
}

export const notesApi = {
  async list(): Promise<Note[]> {
    const ctx = getActiveScheduleContext()
    if (!ctx) return []
    const capId = ctx.capabilities.isAvailable('notes.search.v1')
      ? 'notes.search.v1'
      : ctx.capabilities.isAvailable('notes.list.v1')
        ? 'notes.list.v1'
        : ''
    if (!capId) return []
    try {
      const req = capId === 'notes.search.v1' ? {} : { limit: 200 }
      const res = await ctx.capabilities.call<Record<string, any>, { notes?: Note[] } | Note[]>(capId, req)
      if (Array.isArray(res)) return res
      return res?.notes || []
    } catch {
      return []
    }
  },
  async create(input: { title: string; icon?: string; content?: string; markdown?: string }): Promise<Note> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !ctx.capabilities.isAvailable('notes.create.v1')) {
      throw new Error('当前工作台未启用「笔记」模块')
    }
    return ctx.capabilities.call('notes.create.v1', {
      title: input.title,
      markdown: input.markdown ?? input.content ?? '',
    })
  },
}

// ---------------- Projects Optional Broker Bridge ----------------

export type TaskStatus = 'todo' | 'doing' | 'done'

export const STATUS_LABEL: Record<TaskStatus, string> = {
  todo: '待处理',
  doing: '进行中',
  done: '已完成',
}

export interface Milestone {
  id: string
  project_id: string
  title: string
  due_at?: string | null
  done: boolean
}

export interface Task {
  id: string
  project_id: string
  milestone_id: string
  number: number
  title: string
  description: string
  status: TaskStatus
  priority: number
  due_at?: string | null
  all_day: boolean
  remind_minutes: number
  sort_order: number
  created_at: string
  updated_at: string
}

export interface ProjectSummaryItem {
  id: string
  name: string
  archived: boolean
}

const PROJECT_PALETTE = [
  { bg: 'color-mix(in oklab, #3b6cf6 14%, transparent)', fg: '#3b6cf6' },
  { bg: 'color-mix(in oklab, #0d9488 14%, transparent)', fg: '#0d9488' },
  { bg: 'color-mix(in oklab, #7c5ce0 14%, transparent)', fg: '#7c5ce0' },
  { bg: 'color-mix(in oklab, #d97706 14%, transparent)', fg: '#d97706' },
  { bg: 'color-mix(in oklab, #dc2626 14%, transparent)', fg: '#dc2626' },
  { bg: 'color-mix(in oklab, #2563eb 14%, transparent)', fg: '#2563eb' },
]

export function projectColor(seed: string): { bg: string; fg: string } {
  let h = 0
  for (let i = 0; i < seed.length; i++) {
    h = (h * 31 + seed.charCodeAt(i)) >>> 0
  }
  return PROJECT_PALETTE[h % PROJECT_PALETTE.length]
}

export function isOverdue(t: Pick<Task, 'status' | 'due_at' | 'all_day'>, now = new Date()): boolean {
  if (t.status === 'done' || !t.due_at) return false
  const d = new Date(t.due_at)
  if (t.all_day) {
    const end = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1, 0, 0, 0, 0)
    return end <= now
  }
  return d <= now
}

export function taskInput(t: Task) {
  return {
    milestone_id: t.milestone_id || '',
    title: t.title,
    description: t.description || '',
    status: t.status,
    priority: t.priority,
    due_at: t.due_at || null,
    all_day: t.all_day,
    remind_minutes: t.remind_minutes,
  }
}

export async function listProjectsViaBroker(): Promise<ProjectSummaryItem[]> {
  const ctx = getActiveScheduleContext()
  if (!ctx || !ctx.capabilities.isAvailable('projects.list.v1')) {
    return []
  }
  try {
    const res = await ctx.capabilities.call<Record<string, never>, { projects?: ProjectSummaryItem[] } | ProjectSummaryItem[]>(
      'projects.list.v1',
      {},
    )
    if (Array.isArray(res)) return res
    return res?.projects || []
  } catch {
    return []
  }
}

export async function listProjectTasksViaBroker(params: { status?: 'open' | 'done' | 'all'; project_id?: string } = {}): Promise<any[]> {
  const ctx = getActiveScheduleContext()
  if (!ctx || !ctx.capabilities.isAvailable('projects.list_tasks.v1')) {
    return []
  }
  try {
    const res = await ctx.capabilities.call<any, { tasks?: any[] } | any[]>('projects.list_tasks.v1', params)
    if (Array.isArray(res)) return res
    return res?.tasks || []
  } catch {
    return []
  }
}

export const planApi = {
  async get(projectId: string): Promise<{ milestones: Milestone[] }> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !projectId || !ctx.capabilities.isAvailable('projects.get.v1')) {
      return { milestones: [] }
    }
    try {
      const res = await ctx.capabilities.call<any, { milestones?: Milestone[] }>('projects.get.v1', { id: projectId })
      return { milestones: res?.milestones || [] }
    } catch {
      return { milestones: [] }
    }
  },
  async getTask(taskId: string): Promise<Task | null> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !taskId || !ctx.capabilities.isAvailable('projects.get_task.v1')) {
      return null
    }
    try {
      return await ctx.capabilities.call<{ id: string }, Task>('projects.get_task.v1', { id: taskId })
    } catch {
      return null
    }
  },
  async createTask(projectId: string, body: any): Promise<Task> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !ctx.capabilities.isAvailable('projects.create_task.v1')) {
      throw new Error('当前工作台未启用「项目」模块')
    }
    return ctx.capabilities.call('projects.create_task.v1', { ...body, project_id: projectId })
  },
  async updateTask(taskId: string, body: any): Promise<Task> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !ctx.capabilities.isAvailable('projects.update_task.v1')) {
      throw new Error('当前工作台未启用「项目」模块')
    }
    return ctx.capabilities.call('projects.update_task.v1', { ...body, id: taskId })
  },
  async moveTasks(projectId: string, status: TaskStatus, ids: string[]): Promise<void> {
    const ctx = getActiveScheduleContext()
    if (!ctx || !ctx.capabilities.isAvailable('projects.update_task.v1')) {
      throw new Error('当前工作台未启用「项目」模块')
    }
    await Promise.all(ids.map((id) => ctx.capabilities.call('projects.update_task.v1', { id, project_id: projectId, status })))
  },
}

// TaskDialog delegates to Level-3 cross-module UI capability `projects.open_task_editor.v1` when the
// host provides a rich native Projects task editor, falling back to a lightweight self-contained
// dialog in standalone workbenches where `projects` is not installed.
export function TaskDialog({
  projectId,
  projectName,
  task,
  onOpenProject,
  onClose,
  onSaved,
}: {
  projectId: string
  projectName?: string
  task: Task
  onOpenProject?: () => void
  onClose: () => void
  onSaved: () => void
}) {
  const { notify } = useShell()
  const ctx = getActiveScheduleContext()
  const canDelegate = Boolean(ctx?.capabilities.isAvailable('projects.open_task_editor.v1'))
  const [fallback, setFallback] = useState(!canDelegate)
  const [title, setTitle] = useState(task.title)
  const [status, setStatus] = useState<TaskStatus>(task.status)
  const [saving, setSaving] = useState(false)
  const onCloseRef = useRef(onClose)
  const onSavedRef = useRef(onSaved)
  onCloseRef.current = onClose
  onSavedRef.current = onSaved

  useEffect(() => {
    if (!canDelegate || !ctx) return
    let cancelled = false
    void ctx.capabilities
      .call<any, { saved?: boolean } | null>('projects.open_task_editor.v1', {
        project_id: projectId,
        project_name: projectName,
        task,
      })
      .then((res) => {
        if (cancelled) return
        if (res?.saved) onSavedRef.current()
        onCloseRef.current()
      })
      .catch(() => {
        if (!cancelled) setFallback(true)
      })
    return () => {
      cancelled = true
    }
  }, [canDelegate, ctx, projectId, projectName, task])

  if (!fallback) return null

  const save = async () => {
    if (!title.trim()) return notify('请填写任务标题', true)
    setSaving(true)
    try {
      await planApi.updateTask(task.id, { ...taskInput(task), title: title.trim(), status })
      notify('项目任务已更新')
      onSaved()
      onClose()
    } catch (e: any) {
      notify(e.message || '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={`项目任务 #${task.number}`}
      description={projectName ? `所属项目：${projectName}` : projectId}
      footer={
        <>
          {onOpenProject && (
            <button type="button" className="ui-btn mr-auto" onClick={onOpenProject}>
              前往项目看板
            </button>
          )}
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={saving} onClick={() => void save()}>
            保存
          </button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label="标题">
          <input className="ui-input" value={title} onChange={(e) => setTitle(e.target.value)} />
        </Field>
        <Field label="状态">
          <select className="ui-select" value={status} onChange={(e) => setStatus(e.target.value as TaskStatus)}>
            <option value="todo">待处理</option>
            <option value="doing">进行中</option>
            <option value="done">已完成</option>
          </select>
        </Field>
      </div>
    </Dialog>
  )
}

export function openMarketDetail(symbol: string, _meta?: { name?: string }) {
  if (!symbol) return
  openLink({ module: 'market', ref: symbol })
}
