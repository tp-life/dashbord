import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowUpRight, BookText, ChevronDown, ChevronRight, FilePlus2, FileText, Link2, Loader2, Plus, Search, Unlink } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { api, openLink, useLiveEvent } from './runtime'
import { Card } from './runtime'
import { notesLink, type NoteHit } from './notesLink'
import { projectsApi, relTime, type HubProject, type ProjectNoteTree } from './api'

/**
 * Displays the project's linked primary note (`projects.note_id`) and its nested child notes.
 * Renders nothing when the `notes` feature switch is disabled.
 */
export function ProjectNoteCard({ project, onChanged }: { project: HubProject; onChanged: (p: HubProject) => void }) {
  const notesEnabled = useFeatures().enabled('notes')
  const { notify } = useShell()
  const [tree, setTree] = useState<ProjectNoteTree | null>(null)
  const [picking, setPicking] = useState(false)
  const [allNotes, setAllNotes] = useState<NoteHit[]>([])
  const [noteQuery, setNoteQuery] = useState('')
  const [crossRefs, setCrossRefs] = useState<Array<{ entity: { module: string; type: string; id: string }; relation: string; title: string; subtitle?: string; link: { module: string; tab?: string; ref?: string } }>>([])

  useEffect(() => {
    let live = true
    api<{ inbound?: any[]; outbound?: any[] }>(`/api/refs?module=projects&type=project&id=${encodeURIComponent(project.id)}`)
      .then((res) => {
        if (!live) return
        const all = [...(res.inbound || []), ...(res.outbound || [])].filter((x) => !(x.entity?.module === 'notes' && x.entity?.id === project.note_id))
        setCrossRefs(all)
      })
      .catch(() => {})
    return () => {
      live = false
    }
  }, [project.id, project.note_id])
  const [creatingChild, setCreatingChild] = useState(false)
  const [childTitle, setChildTitle] = useState('')
  const [expanded, setExpanded] = useState(false)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    if (!notesEnabled || !project.id) return
    try {
      setTree(await projectsApi.noteTree(project.id))
    } catch {
      setTree({ status: 'unlinked', note_id: '', root: null, children: [] })
    }
  }, [notesEnabled, project.id])

  useEffect(() => {
    setPicking(false)
    setCreatingChild(false)
    setChildTitle('')
    setExpanded(false)
    void load()
  }, [load, project.note_id])

  useLiveEvent((ev) => {
    if (notesEnabled && (ev.type === 'notes.changed' || ev.type === 'projects.changed' || ev.type === 'reset')) {
      void load()
    }
  })

  const openPicker = async () => {
    if (picking) {
      setPicking(false)
      return
    }
    setPicking(true)
  }
  // The picker searches notes by title (notes.search.v1 returns active notes only, at most 50).
  useEffect(() => {
    if (!picking) return
    let alive = true
    const t = setTimeout(() => {
      notesLink.search(noteQuery.trim()).then(
        (list) => alive && setAllNotes(list),
        () => alive && setAllNotes([]),
      )
    }, 150)
    return () => {
      alive = false
      clearTimeout(t)
    }
  }, [picking, noteQuery])

  const filteredNotes = useMemo(() => {
    const q = noteQuery.trim().toLowerCase()
    return allNotes
      .filter((n) => !q || (n.title || '无标题').toLowerCase().includes(q))
      .slice(0, 20)
  }, [allNotes, noteQuery])

  if (!notesEnabled) return null

  const createRootNote = async () => {
    setBusy(true)
    try {
      const content = `# ${project.name}\n\n${project.description ? `${project.description}\n\n` : ''}## 概览\n\n- 架构与设计决策\n- 环境与排障记录\n`
      const created = await notesLink.create({ title: `${project.name} · 项目文档`, icon: '📘', markdown: content })
      const updated = await projectsApi.meta(project.id, { note_id: created.id })
      onChanged(updated)
      notify(`已创建并关联项目笔记「${created.title}」`, {
        actionLabel: '打开笔记',
        onClick: () => openLink({ module: 'notes', tab: created.id }),
      })
      void load()
    } catch (e: any) {
      notify('创建项目笔记失败：' + (e.message || e), true)
    } finally {
      setBusy(false)
    }
  }

  const bindNote = async (noteId: string, title?: string) => {
    setBusy(true)
    try {
      const updated = await projectsApi.meta(project.id, { note_id: noteId })
      onChanged(updated)
      setPicking(false)
      setNoteQuery('')
      notify(noteId ? `已关联项目笔记「${title || '无标题'}」` : '已解除项目笔记关联')
      void load()
    } catch (e: any) {
      notify('更新关联笔记失败：' + (e.message || e), true)
    } finally {
      setBusy(false)
    }
  }

  const createSubNote = async () => {
    const title = childTitle.trim()
    if (!title || !tree?.root) return
    setBusy(true)
    try {
      const created = await notesLink.create({
        title,
        parent_id: tree.root.id,
        markdown: `# ${title}\n\n`,
      })
      setChildTitle('')
      setCreatingChild(false)
      notify(`已新建子笔记「${created.title}」`, {
        actionLabel: '打开',
        onClick: () => openLink({ module: 'notes', tab: created.id }),
      })
      void load()
    } catch (e: any) {
      notify('新建子笔记失败：' + (e.message || e), true)
    } finally {
      setBusy(false)
    }
  }

  const children = tree?.children || []
  const shownChildren = expanded ? children : children.slice(0, 8)

  return (
    <Card
      title="项目笔记"
      description="绑定一篇主笔记作为项目文档根目录，自动展示其下所有子笔记"
      actions={
        <div className="flex items-center gap-1.5">
          {tree?.status === 'linked' && tree.root && (
            <button
              type="button"
              className="ui-btn ui-btn-sm text-xs"
              disabled={busy}
              onClick={() => setCreatingChild((v) => !v)}
            >
              <FilePlus2 className="h-3 w-3" /> 新建子笔记
            </button>
          )}
          <button
            type="button"
            className="ui-btn ui-btn-sm text-xs"
            disabled={busy}
            onClick={() => void openPicker()}
          >
            <Link2 className="h-3 w-3" /> {tree?.status === 'linked' ? '更换' : '关联已有'}
          </button>
          {tree?.status !== 'linked' && (
            <button
              type="button"
              className="ui-btn ui-btn-primary ui-btn-sm text-xs"
              disabled={busy}
              onClick={() => void createRootNote()}
            >
              {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />} 新建项目文档
            </button>
          )}
        </div>
      }
    >
      {picking && (
        <div className="mb-3 space-y-2 rounded-lg border border-hairline-soft bg-surface p-2.5 text-xs">
          <div className="flex items-center gap-2">
            <Search className="h-3.5 w-3.5 shrink-0 text-muted" />
            <input
              className="ui-input h-7 flex-1 text-xs"
              value={noteQuery}
              onChange={(e) => setNoteQuery(e.target.value)}
              placeholder="搜索笔记标题…"
              autoFocus
            />
          </div>
          {filteredNotes.length === 0 ? (
            <div className="py-2 text-center text-muted">没有匹配的笔记</div>
          ) : (
            <div className="flex max-h-44 flex-wrap gap-1.5 overflow-y-auto">
              {filteredNotes.map((n) => (
                <button
                  key={n.id}
                  type="button"
                  disabled={busy}
                  onClick={() => void bindNote(n.id, n.title)}
                  className="inline-flex max-w-[240px] items-center gap-1 rounded-md border border-hairline-soft bg-canvas px-2 py-1 text-left text-ink hover:border-primary hover:text-primary"
                >
                  {n.icon && <span>{n.icon}</span>}
                  <span className="truncate">{n.title || '无标题'}</span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      {creatingChild && tree?.root && (
        <div className="mb-3 flex items-center gap-2 rounded-lg border border-hairline-soft bg-surface p-2">
          <input
            className="ui-input h-8 flex-1 text-[13px]"
            value={childTitle}
            onChange={(e) => setChildTitle(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) void createSubNote()
              if (e.key === 'Escape') setCreatingChild(false)
            }}
            placeholder="输入子笔记标题，如 架构设计 / 2026-12 复盘"
            autoFocus
          />
          <button type="button" className="ui-btn ui-btn-primary h-8 px-2.5 text-[12px]" disabled={busy || !childTitle.trim()} onClick={() => void createSubNote()}>
            创建
          </button>
          <button type="button" className="ui-btn h-8 px-2 text-[12px]" onClick={() => setCreatingChild(false)}>
            取消
          </button>
        </div>
      )}

      {!tree ? (
        <div className="text-[12.5px] text-muted">加载中…</div>
      ) : tree.status === 'unlinked' ? (
        <div className="flex items-center gap-1.5 text-[12.5px] text-muted">
          <BookText className="h-4 w-4 opacity-60" /> 尚未关联项目笔记（适合沉淀架构文档、接口约定、排障与复盘）
        </div>
      ) : tree.status === 'missing' ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-tone-warn-line bg-tone-warn-soft/40 px-3 py-2 text-[12.5px] text-tone-warn">
          <span>原关联笔记在本机不存在或已在回收站，可重新绑定或解除关联。</span>
          <button type="button" className="ui-btn h-7 px-2 text-[12px]" disabled={busy} onClick={() => void bindNote('')}>
            <Unlink className="h-3 w-3" /> 解除关联
          </button>
        </div>
      ) : (
        tree.root && (
          <div className="space-y-2">
            <div className="group flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 hover:border-primary/60">
              <button
                type="button"
                onClick={() => openLink({ module: 'notes', tab: tree.root!.id })}
                className="flex min-w-0 flex-1 items-center gap-2 text-left"
              >
                <span className="shrink-0 text-[15px]">{tree.root.icon || '📘'}</span>
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13.5px] font-medium text-ink group-hover:text-primary">{tree.root.title || '无标题'}</div>
                  <div className="text-[11.5px] text-muted">
                    主笔记 · 更新于 {relTime(tree.root.updated_at)}
                    {children.length > 0 ? ` · ${children.length} 篇子笔记` : ''}
                  </div>
                </div>
                <ArrowUpRight className="h-3.5 w-3.5 shrink-0 text-muted group-hover:text-primary" />
              </button>
              <button
                type="button"
                title="解除关联"
                disabled={busy}
                onClick={() => void bindNote('')}
                className="rounded p-1 text-muted opacity-100 transition hover:bg-surface-strong hover:text-tone-error sm:opacity-0 sm:group-hover:opacity-100"
              >
                <Unlink className="h-3.5 w-3.5" />
              </button>
            </div>

            {children.length > 0 && (
              <div className="space-y-1 pl-1">
                {shownChildren.map((ch) => (
                  <button
                    key={ch.id}
                    type="button"
                    onClick={() => openLink({ module: 'notes', tab: ch.id })}
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-[12.5px] text-body hover:bg-surface hover:text-ink"
                    style={{ paddingLeft: `${8 + Math.min(ch.depth - 1, 4) * 14}px` }}
                  >
                    {ch.icon ? <span className="shrink-0 text-[12px]">{ch.icon}</span> : <FileText className="h-3.5 w-3.5 shrink-0 text-muted-soft" />}
                    <span className="min-w-0 flex-1 truncate">{ch.title || '无标题'}</span>
                    <span className="shrink-0 text-[11px] text-muted-soft">{relTime(ch.updated_at)}</span>
                  </button>
                ))}
                {children.length > 8 && (
                  <button
                    type="button"
                    onClick={() => setExpanded((v) => !v)}
                    className="inline-flex items-center gap-1 px-2 py-1 text-[12px] text-muted hover:text-ink"
                  >
                    {expanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                    {expanded ? '收起子笔记' : `展开其余 ${children.length - 8} 篇子笔记`}
                  </button>
                )}
              </div>
            )}
          </div>
        )
      )}
      {crossRefs.length > 0 && (
        <div className="mt-3 border-t border-hairline-soft pt-3 space-y-1">
          <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted">
            <Link2 className="h-3.5 w-3.5" />
            <span>跨模块关联实体 · {crossRefs.length}</span>
          </div>
          {crossRefs.map((r) => (
            <button
              key={`${r.entity.module}:${r.entity.type}:${r.entity.id}:${r.relation}`}
              type="button"
              onClick={() => openLink(r.link)}
              className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-[12.5px] text-body hover:bg-surface hover:text-ink"
            >
              <span className="truncate">{r.title}</span>
              <span className="shrink-0 text-[11px] text-muted">{r.subtitle || r.entity.module}</span>
            </button>
          ))}
        </div>
      )}
    </Card>
  )
}
