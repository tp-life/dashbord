/** 项目保留主笔记和共享资料标识。笔记读写通过授权能力完成，资料草稿不会重放创建或追加操作。 */
import { useCallback, useContext, useLayoutEffect, useRef, useState } from 'react'
import { ArrowUpRight, BookText, ChevronDown, ChevronRight, FilePlus2, FileText, Link2, Loader2, Plus, Search, Unlink } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { api, openLink, useLiveEvent } from './runtime'
import { Card } from './runtime'
import { useResourceWindow } from './useResourceVisibility'
import { matchesNoteTree } from './knowledgePage'
import { ProjectKnowledge } from './ProjectKnowledge'
import { PlanSubmission } from './TaskDrafts'
import { operationId } from './taskRequests'
import { notesLink, type NoteHit } from './notesLink'
import { projectsApi, relTime, type HubProject, type ProjectNoteTree } from './api'

/** 接收项目快照 project 与保存回调 onChanged，返回关联面板。停用或读取失败时保留原关联，不展示失效目录。 */
export function ProjectNoteCard({ project, onChanged }: { project: HubProject; onChanged: (p: HubProject) => void }) {
  const { visibility, isCurrent } = useResourceWindow()
  const [session, setSession] = useState(0)
  const directoryRequest = useRef<AbortController | null>(null)
  const notesEnabled = useFeatures().enabled('notes')
  const { notify } = useShell()
  const { profile } = useContext(PlanSubmission)
  const sequence = useRef(0)
  // 点击和回车可在同一次渲染内触发。同步占用写入入口，单独记录当前会话，避免旧请求释放新写入的占用。
  const writing = useRef(false)
  const epoch = useRef(0)
  const rootOperation = useRef('')
  const childOperation = useRef('')
  const [readFailed, setReadFailed] = useState(false)
  const [createdRoot, setCreatedRoot] = useState('')
  const [tree, setTree] = useState<ProjectNoteTree | null>(null)
  const [picking, setPicking] = useState(false)
  const [allNotes, setAllNotes] = useState<NoteHit[]>([])
  const [noteQuery, setNoteQuery] = useState('')
  const [searchState, setSearchState] = useState<'loading' | 'ready' | 'failed'>('loading')
  const [accessVersion, setAccessVersion] = useState(0)
  const [crossRefs, setCrossRefs] = useState<Array<{ entity: { module: string; type: string; id: string }; relation: string; title: string; subtitle?: string; link: { module: string; tab?: string; ref?: string } }>>([])

  useLayoutEffect(() => {
    setCrossRefs([])
    if (!notesEnabled || !visibility) return
    const controller = new AbortController()
    api<{ inbound?: any[]; outbound?: any[] }>(`/api/refs?module=projects&type=project&id=${encodeURIComponent(project.id)}`, { cache: 'no-store', signal: controller.signal })
      .then((res) => {
        if (controller.signal.aborted) return
        // 笔记关联只由已授权的目录和选择器展示，通用引用不能把锁定后隐藏的标题带回页面。
        const all = [...(res.inbound || []), ...(res.outbound || [])].filter((x) => x.entity?.module !== 'notes')
        setCrossRefs(all)
      })
      .catch(() => {})
    return () => controller.abort()
  }, [project.id, project.note_id, notesEnabled, accessVersion, visibility])
  const [creatingChild, setCreatingChild] = useState(false)
  const [childTitle, setChildTitle] = useState('')
  const [expanded, setExpanded] = useState(false)
  const [busy, setBusy] = useState(false)

  /** 无参数，返回读取结果的完成状态。切换关联或收到多次通知后，只有最后一轮可以更新当前面板。 */
  const load = useCallback(async () => {
    directoryRequest.current?.abort()
    if (!visibility || !notesEnabled || !project.id) return
    const controller = new AbortController()
    directoryRequest.current = controller
    const request = ++sequence.current
    try {
      const next = await projectsApi.noteTree(project.id, controller.signal)
      if (controller.signal.aborted || request !== sequence.current) return
      // 目录和项目详情分别读取。详情尚未接收改绑事件时，不允许把新目录下的操作提交给旧项目快照。
      if (!matchesNoteTree(next, project.id, project.note_id || '')) {
        setTree(null)
        setReadFailed(true)
        return
      }
      setReadFailed(false)
      setTree(next)
      if (next.status !== 'linked') setCreatingChild(false)
    } catch {
      // 失联时不能把原关联显示为不存在，更不能据此引导用户再建一篇笔记。
      if (!controller.signal.aborted && request === sequence.current) {
        setTree(null)
        setCreatingChild(false)
        setReadFailed(true)
      }
    }
  }, [notesEnabled, project.id, project.note_id, visibility])

  // 仅在关联或会话切换时清除人工输入。切到别的标签页核对原文时须保留尚未完成的创建回执。
  useLayoutEffect(() => {
    setPicking(false)
    setNoteQuery('')
    setCreatingChild(false)
    setChildTitle('')
    setExpanded(false)
    setCreatedRoot('')
    rootOperation.current = ''
    childOperation.current = ''
    writing.current = false
    setBusy(false)
    return () => { epoch.current++ }
  }, [project.id, project.note_id, session, notesEnabled])

  // 绘制前移除上一个可见周期的目录和候选。取消网络请求不能代替代次判断，旧宿主仍可能送达迟到结果。
  useLayoutEffect(() => {
    setTree(null)
    setAllNotes([])
    setReadFailed(false)
    void load()
    return () => {
      sequence.current++
      directoryRequest.current?.abort()
    }
  }, [load, accessVersion])

  useLiveEvent((ev) => {
    if (ev.type === 'reset' || ev.type === 'features.changed') {
      epoch.current++
      setSession(value => value + 1)
    }
    if (['notes.changed', 'projects.changed', 'reset', 'features.changed'].includes(ev.type)) {
      // 项目也可能已改绑或回收，不能等目录查询成功才撤下旧标题。
      setAccessVersion(version => version + 1)
    }
  })

  /** 无参数，切换当前项目的笔记选择区，返回完成状态，不发起写入。 */
  const openPicker = async () => {
    if (picking) {
      setPicking(false)
      return
    }
    setPicking(true)
  }
  // 只有目录授权、关键词和弹窗状态都未变时才接纳搜索结果。连续输入等待 150 毫秒以合并请求。
  useLayoutEffect(() => {
    setAllNotes([])
    setSearchState('loading')
    if (!visibility || !picking || !notesEnabled) return
    let alive = true
    /** 无参数，查询当前可关联目录，返回完成状态。拒绝访问与确实没有匹配项分别显示。 */
    const search = async () => {
      try {
        const list = await notesLink.search(noteQuery.trim())
        if (!alive) return
        setAllNotes(list.slice(0, 20))
        setSearchState('ready')
      } catch {
        if (alive) setSearchState('failed')
      }
    }
    const timer = setTimeout(search, 150)
    return () => {
      alive = false
      clearTimeout(timer)
    }
  }, [picking, noteQuery, accessVersion, notesEnabled, visibility])

  /** 接收 write（当前代次的异步命令），返回完成状态。调用方处理各步错误，切换项目后丢弃旧命令的清理动作。 */
  const withWrite = async (write: (current: number) => Promise<void>) => {
    if (writing.current || !isCurrent()) return
    const current = epoch.current
    writing.current = true
    setBusy(true)
    try {
      await write(current)
    } finally {
      if (epoch.current === current) {
        writing.current = false
        setBusy(false)
      }
    }
  }

  /** 接收 noteId（关联标识，空串解除）与 current（当前会话序号），返回提交完成状态。项目草稿失败不改变笔记。 */
  const submitBinding = async (noteId: string, current: number) => {
    try {
      const updated = await profile(project, { note_id: noteId })
      if (current !== epoch.current) return
      onChanged(updated)
      setPicking(false)
      setNoteQuery('')
      notify(noteId ? '已关联项目笔记' : '已解除项目笔记关联')
    } catch {
      if (current === epoch.current) notify('关联结果未确认，请先核对项目草稿和当前关联', true)
    }
  }

  /** 接收 noteId（目标标识或空串），返回手动关联完成状态。重复点击只提交一次，失败可单独重试关联。 */
  const bindNote = (noteId: string) => withWrite(current => submitBinding(noteId, current))

  /** 无参数，返回创建与关联完成状态。仅在当前会话继续第二步，创建回执丢失时沿用原标识。 */
  const createRootNote = () => withWrite(async current => {
    if (createdRoot || project.note_id || tree?.status !== 'unlinked') return
    try {
      const content = `# ${project.name}\n\n${project.description ? `${project.description}\n\n` : ''}## 概览\n\n- 架构与设计决策\n- 环境与排障记录\n`
      rootOperation.current ||= operationId()
      const created = await notesLink.create({ id: rootOperation.current, title: `${project.name} · 项目文档`, icon: '📘', markdown: content })
      if (current !== epoch.current) return
      // 创建可能已成功，但跨窗口周期不能沿用原授权自动更新项目。保留同一回执，交给用户核对后手动关联。
      setCreatedRoot(created.id)
      if (!isCurrent()) return
      await submitBinding(created.id, current)
    } catch {
      if (current === epoch.current) notify('笔记创建结果未确认，请先检查已有笔记。重试将核对同一篇笔记。', true)
    }
  })

  /** 无参数，返回创建子笔记的完成状态。保持标题时重试使用原标识，已改绑时不再展示旧目录的操作入口。 */
  const createSubNote = () => withWrite(async current => {
    const title = childTitle.trim()
    if (!title || !tree?.root || tree.root.id !== project.note_id) return
    try {
      childOperation.current ||= operationId()
      const created = await notesLink.create({
        id: childOperation.current, title, parent_id: tree.root.id, markdown: `# ${title}\n\n`,
      })
      if (current !== epoch.current) return
      childOperation.current = ''
      setChildTitle('')
      setCreatingChild(false)
      // 成功回执可结束本次输入。跨周期不能再用旧目录刷新或跳转，通知存留期间同样重新核对。
      if (!isCurrent()) return
      notify('已新建子笔记', {
        actionLabel: '打开',
        onClick: () => {
          if (current === epoch.current && isCurrent()) openLink({ module: 'notes', tab: created.id })
          else notify('请从当前项目笔记目录重新打开')
        },
      })
      void load()
    } catch {
      if (current === epoch.current) notify('创建结果未确认，请先核对目录。保留标题重试会沿用原标识。', true)
    }
  })

  // 停用只影响目标解析。项目仍持有稳定标识，用户可主动解除，不触发任何笔记侧写入。
  if (!notesEnabled) {
    return (
      <Card title="项目笔记" description="笔记模块未启用，已保留原关联。">
        {project.note_id && <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void bindNote('')}>
          <Unlink className="h-3 w-3" /> 解除关联
        </button>}
        <ProjectKnowledge key={session} project={project.id} isCurrent={isCurrent} visibility={visibility} />
      </Card>
    )
  }

  const children = tree?.children || []
  const shownChildren = expanded ? children : children.slice(0, 8)

  return (
    <Card
      title="项目笔记"
      description="关联一篇主笔记，展示其下六层可见目录"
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
            <Link2 className="h-3 w-3" /> {project.note_id ? '更换' : '关联已有'}
          </button>
          {tree?.status === 'unlinked' && !createdRoot && !project.note_id && !readFailed && (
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
      {createdRoot && !project.note_id && (
        <div className="mb-3 flex flex-wrap items-center gap-2 text-[13px] text-tone-warn" role="status">
          笔记已创建，请先核对项目草稿。
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy || tree?.status !== 'unlinked'} onClick={() => void bindNote(createdRoot)}>重试关联</button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => openLink({ module: 'notes', tab: createdRoot })}>打开原笔记</button>
        </div>
      )}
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
          {searchState === 'failed' ? (
            <div role="status" className="py-2 text-tone-warn">暂时无法查询可关联笔记，请确认笔记模块版本和权限。</div>
          ) : searchState === 'loading' ? (
            <div role="status" className="py-2 text-muted">正在查找可关联笔记…</div>
          ) : allNotes.length === 0 ? (
            <div className="py-2 text-center text-muted">没有匹配的可关联笔记</div>
          ) : (
            <div className="flex max-h-44 flex-wrap gap-1.5 overflow-y-auto">
              {allNotes.map((n) => (
                <button
                  key={n.id}
                  type="button"
                  disabled={busy}
                  onClick={() => void bindNote(n.id)}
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
            disabled={busy}
            onChange={(e) => {
              if (e.target.value.trim() !== childTitle.trim()) childOperation.current = ''
              setChildTitle(e.target.value)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.repeat && !e.nativeEvent.isComposing) void createSubNote()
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

      {readFailed ? (
        <div role="status" className="flex items-center gap-2 text-[13px] text-tone-warn">
          暂时无法核对笔记关联。
          <button className="ui-btn ui-btn-sm" type="button" onClick={() => void load()}>重新读取</button>
        </div>
      ) : !tree ? (
        <div className="text-[12.5px] text-muted">加载中…</div>
      ) : tree.status === 'unlinked' ? (
        <div className="flex items-center gap-1.5 text-[12.5px] text-muted">
          <BookText className="h-4 w-4 opacity-60" /> 尚未关联项目笔记（适合沉淀架构文档、接口约定、排障与复盘）
        </div>
      ) : tree.status !== 'linked' ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-tone-warn-line bg-tone-warn-soft/40 px-3 py-2 text-[12.5px] text-tone-warn">
          <span>{tree.status === 'denied'
            ? '当前无权读取，已保留关联。请检查笔记及上级目录的锁定状态。'
            : tree.status === 'missing'
              ? '未找到原笔记，请检查回收站和同步状态。'
              : '暂时无法读取笔记目录，已保留关联。'}</span>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load()}>重新读取</button>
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
      <ProjectKnowledge key={session} project={project.id} binding={project.note_id || undefined} treeScope={tree?.scope} root={tree?.root} isCurrent={isCurrent} visibility={visibility} />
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
