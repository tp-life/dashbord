import { AssetNoteContext, LegacyAttachmentNotice, useProtectedDownloads } from './protectedAttachments'
/** 笔记详情页负责加载、解锁、编辑和预览，同一渲染流程供列表和搜索等入口复用。 */
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, Bookmark, ChevronRight, Columns2, Copy, Download, FileArchive, Waypoints, Eye, EyeOff, FilePlus2, FileText, FolderInput, History, Info, KeyRound, Layers, Loader2, Lock, LockOpen, Mic, Palette, Paperclip, PenLine, Pin, PinOff, RotateCcw, Send, SmilePlus, Trash2, X } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { useLiveEvent } from './runtime'
import { SlotActionBar } from './runtime'
import { Dialog, Field } from './runtime'
import { Notice, RowMenu } from './runtime'
import { fmtAgo } from './runtime'
import { downloadExport, formatFullDateTime, formatLocalDateTime, isLockedError, lockApi, notesApi, noteTitle, openNote, revisionsApi, trashApi, unlockHeaders, uploadAttachment, uploadImage, type Note, type NotePatch } from './api'
import { AudioBlockCard, audioBlockMarkdown, FileBlockCard, fileBlockMarkdown, isAudioFile, isImageFile, parseAudioAttrsString, parseFileAttrsString, pickFiles, VoiceRecorderBox, type AudioBlockAttrs, type FileBlockAttrs } from './attachments'
import { LockDialog, LockScreen, useIdleLock, type LockDialogMode } from './LockViews'
import { useCodeTheme, useNoteSettings } from './theme'
import { renderMarkdown } from './markdown'
import { DecisionApproval } from './DecisionApproval'
import { LiveReference } from './LiveReference'
import { followNoteLink } from './noteLink'
import { ProseHtml } from './ProseHtml'
import { parseDiagramAttrs } from './diagram/DiagramBlock'
import { DiagramFigure } from './diagram/DiagramFigure'
import { appendTail, isConflictError, applyHunkChoices, threeWayMergeParagraphs, saveNote, saveNoteAndLeave, trackWrite, writesSettled, type MergeHunk, type SaveBase } from './save'
import { getDraftKey, openDraft } from './protectedDraft'
import { countPendingNoteDrafts, clearPlainDraft, clearNoteDraft, isLikelyNetworkError, loadNoteDraft, saveNoteDraft } from './draftStore'
import { MobileEditorBar } from './MobileEditorBar'
import { jumpToProgress, useReadingPosition } from './useReadingPosition'
import { computeWordStats } from './workspaceStore'
import type { ReadingProgress } from './api'
import { hasSearchLocation, useSearchLocation } from './searchLocation'
import { TagEditor, useTagCounts } from './tags'
import { Backlinks } from './noteLink'
import { GraphDialog } from './GraphView'
import { Outline } from './Outline'
import { useWritingOptions, useWritingSession, WritingControls, writingStyle } from './FocusWriting'
import { PublishDialog } from './PublishDialog'
import { HistoryDrawer } from './HistoryDrawer'
import { handleSourceKeyDown, handleSourceUrlPaste, MOD_LABEL } from './shortcuts'
import { copyText } from './runtime'
import { decodeSnapshot, refreshPluginSnapshots, SnapshotCard, useSlotActions, useSlotBlocks } from '@workbench/shell'
import type { BlockSlotContribution } from '@workbench/sdk'
import { ownerOf, parseAttrString } from './blockHtml'
import { ContributedBlock } from './blockView'
import { PreservedReference } from './PreservedReference'
import type { NotesPagePayload } from './contract'

const BlockEditor = lazy(() => import('./BlockEditor'))

type Mode = 'edit' | 'source' | 'preview'
type SaveState = 'saved' | 'pending' | 'saving' | 'offline_draft' | 'memory_only' | 'error'

const SAVE_DELAY = 800
const EMOJIS = [
  '📝',
  '📌',
  '📒',
  '📚',
  '💡',
  '✅',
  '🗓️',
  '🚀',
  '🔧',
  '🛠️',
  '🐛',
  '🔒',
  '🔑',
  '🌐',
  '🖥️',
  '🗄️',
  '☁️',
  '📦',
  '🐳',
  '⚙️',
  '📊',
  '📈',
  '🧪',
  '🎯',
  '⭐',
  '🔥',
  '❗',
  '❓',
  '💬',
  '📎',
  '🏠',
  '✈️',
  '🍀',
  '🎉',
  '📖',
  '🧠',
]

function readMode(): Mode {
  try {
    const m = localStorage.getItem('dashbord_note_mode')
    if (m === 'edit' || m === 'source' || m === 'preview') return m
  } catch {
    // ignore
  }
  return 'edit'
}

/** An embedded block in rendered note HTML: an empty div with a data attribute (notes' own or contributed). */
const BLOCK_DIV_RE = /<div\b([^>]*\bdata-[\w-]+="[^"]*"[^>]*)>\s*<\/div>/g

/** 输入正文 md、笔记标识 noteId 和主题 noteTheme，返回只读预览。缺失的插槽交给保留区块视图处理。 */
function Preview({ md, noteId, noteTheme }: { md: string; noteId: string; noteTheme?: string }) {
  const contributed = useSlotBlocks('notes.content.block')
  const parts = useMemo(() => {
    const html = renderMarkdown(md)
    const out: (
      | { kind: 'html'; html: string }
      | { kind: 'reference'; id:string; anchor:string }
      | { kind: 'plugin'; target: string; ref: string; snapshot: string }
      | { kind: 'slot'; c: BlockSlotContribution; raw: [string, string][] }
      | { kind: 'unowned'; raw: [string, string][] }
      | { kind: 'audio'; attrs: AudioBlockAttrs }
      | { kind: 'file'; attrs: FileBlockAttrs }
      | { kind: 'diagram'; attrs: { diagramId: string; title: string; height: number } }
    )[] = []
    let last = 0
    BLOCK_DIV_RE.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = BLOCK_DIV_RE.exec(html))) {
      if (m.index > last) out.push({ kind: 'html', html: html.slice(last, m.index) })
      const attrs = m[1]
      // 实时引用与插件快照分开处理，预览不复制源文，实时变化由组件核权订阅。
      const reference=/\bdata-note-ref="([A-Za-z0-9_-]{8,64})"/.exec(attrs)
      if(reference){
        out.push({kind:'reference',id:reference[1],anchor:/\bdata-anchor="([A-Za-z0-9_-]{8,64})"/.exec(attrs)?.[1]||''})
        last=m.index+m[0].length
        continue
      }
      const diagram = /\bdata-diagram=/.test(attrs) ? parseDiagramAttrs(attrs) : null
      if (diagram) {
        out.push({ kind: 'diagram', attrs: diagram })
        last = m.index + m[0].length
        continue
      }
      const audio = parseAudioAttrsString(attrs)
      if (audio) {
        out.push({ kind: 'audio', attrs: audio })
        last = m.index + m[0].length
        continue
      }
      const file = parseFileAttrsString(attrs)
      if (file) {
        out.push({ kind: 'file', attrs: file })
        last = m.index + m[0].length
        continue
      }
      const plug = /\bdata-plugin-block="([^"]+)"/.exec(attrs)
      if (plug) {
        out.push({ kind: 'plugin', target: plug[1], ref: /\bdata-ref="([^"]*)"/.exec(attrs)?.[1] || '', snapshot: /\bdata-snapshot="([A-Za-z0-9_-]*)"/.exec(attrs)?.[1] || '' })
        last = m.index + m[0].length
        continue
      }
      // Blocks other modules contribute (notes.content.block); without an enabled contributor they show a placeholder.
      const raw = parseAttrString(attrs)
      const own = ownerOf(raw, contributed)
      out.push(own ? { kind: 'slot', c: own.c, raw } : { kind: 'unowned', raw })
      last = m.index + m[0].length
    }
    if (last < html.length) out.push({ kind: 'html', html: html.slice(last) })
    return out
  }, [md, contributed])
  if (!md.trim()) return <div className="text-[14px] text-muted-soft">（空白页面）</div>
  const onLinkClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const a = (e.target as HTMLElement).closest('a')
    if (!a || a.hasAttribute('download')) return
    const href = a.getAttribute('href') || ''
    if (href.includes('?anchor=') && followNoteLink(href)) {e.preventDefault();return}
    if (!href.startsWith('#')) {
      e.preventDefault()
      window.open(href, '_blank', 'noopener')
    }
  }
  if (parts.length === 1 && parts[0].kind === 'html') {
    return <ProseHtml html={parts[0].html} noteTheme={noteTheme} onClick={onLinkClick} />
  }
  return (
    <div className="space-y-3" onClick={onLinkClick}>
      {parts.map((p, i) =>
        p.kind === 'html' ? (
          <ProseHtml key={i} html={p.html} noteTheme={noteTheme} />
        ) : p.kind === 'diagram' ? (
          <DiagramFigure key={i} {...p.attrs} noteId={noteId} noteTheme={noteTheme} />
        ) : p.kind === 'audio' ? (
          <AudioBlockCard key={i} {...p.attrs} />
        ) : p.kind === 'file' ? (
          <FileBlockCard key={i} {...p.attrs} />
        ) : p.kind === 'reference' ? (
          <LiveReference key={i} noteId={p.id} anchorId={p.anchor} visited={[noteId]} />
        ) : p.kind === 'plugin' ? (
          <SnapshotCard key={i} target={p.target} refId={p.ref} snapshot={decodeSnapshot(p.snapshot)} />
        ) : p.kind === 'slot' ? (
          <Suspense key={i} fallback={<div className="ui-skeleton my-2 h-16 rounded-xl" />}>
            <ContributedBlock c={p.c} raw={p.raw} editable={false} meta={{ noteId }} />
          </Suspense>
        ) : (
          <PreservedReference key={i} raw={p.raw} />
        ),
      )}
    </div>
  )
}

/**
 * 根据 props（标题字符串、样式、只读标志与输入回调）返回自适应高度的标题框。
 * 专注布局切换也会改变换行，观察宽度变化，不改动选区。节点未挂载时跳过，无异常。
 */
function AutoTextarea({ value, onChange, className, placeholder, onEnter, readOnly }: { value: string; readOnly?: boolean; onChange: (v: string) => void; className: string; placeholder?: string; onEnter?: () => void }) {
  const ref = useRef<HTMLTextAreaElement | null>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    let width = -1
    /** 无参数，无返回值。忽略自身调整高度产生的通知，避免反复触发布局。 */
    const resize = () => {
      if (width === el.clientWidth) return
      width = el.clientWidth
      el.style.height = '0px'
      el.style.height = el.scrollHeight + 'px'
    }
    resize()
    const observer = new ResizeObserver(resize)
    observer.observe(el)
    return () => observer.disconnect()
  }, [value])
  return (
    <textarea
      ref={ref}
      rows={1}
      value={value}
      readOnly={readOnly}
      placeholder={placeholder}
      onChange={(e) => onChange(e.target.value.replace(/\n/g, ''))}
      onKeyDown={(e) => {
        if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
          e.preventDefault()
          onEnter?.()
        }
      }}
      className={`block w-full resize-none overflow-hidden border-0 bg-transparent p-0 outline-none ${className}`}
    />
  )
}

export interface NotePageProps {
  id: string
  /** Every note (without content), for breadcrumbs and sub-pages. */
  all: Note[]
  onSaved: (n: Note) => void
  onCreateChild: (parentId: string) => Promise<Note | null>
  onDelete: (n: Note) => void
  onMove: (n: Note) => void
  /** 双栏同篇镜像模式：强制只读，绝不允许同一工作区出现两个可写实例。 */
  forceReadOnly?: boolean
  /** 从布局恢复的对照栏等到首次真实操作时才累计访问。 */
  deferVisit?: boolean
  /** 当内容被用户编辑时通知外层（用于将临时标签页自动转为固定标签页）。 */
  onDirtyEdit?: () => void
}

/** 对 n（Note，之前已解锁的笔记）返回遮蔽后的只读信息。纯函数无异常，失锁时不再显示受保护的标题与图标。 */
function concealLockedPage(n: Note): Note {
  return { ...n, locked: true, unlocked: false, content: '', title: n.hide_metadata ? '已加密笔记' : n.title, icon: n.hide_metadata ? '' : n.icon }
}

/**
 * 根据目标笔记的加载与加锁状态展示详情，并管理编辑、自动保存和发布。
 * @param props {NotePageProps} 笔记标识、目录、编辑限制及保存和导航回调。
 * @returns {JSX.Element} 加载占位、错误提示、解锁表单或笔记详情。
 * @throws 加载失败在页内提示，保存失败由保存流程处理，不向调用方抛出请求错误。
 */
export default function NotePage({ id, all, onSaved, onCreateChild, onDelete, onMove, forceReadOnly, onDirtyEdit, deferVisit }: NotePageProps) {
  const { notify, confirm } = useShell()
  const { settings, open: openSettings } = useNoteSettings()
  const [graphOpen, setGraphOpen] = useState(false)
  useCodeTheme(settings.code_theme)
  const tagCounts = useTagCounts(all)
  const [note, setNote] = useState<Note | null>(null)
  const [loadErr, setLoadErr] = useState('')
  const [content, setContent] = useState('')
  const [title, setTitle] = useState('')
  const [mode, setModeState] = useState<Mode>(() => {
    if (forceReadOnly || hasSearchLocation(id)) return 'preview'
    const existing = all.find(item => item.id === id)
    if (existing && !existing.title && !existing.excerpt && !existing.locked) return 'edit'
    return matchMedia('(max-width: 640px)').matches ? 'preview' : readMode()
  })
  const writing = useWritingSession(!!note && note.id === id && !loadErr && !forceReadOnly && !note.deleted_at && (!note.locked || !!note.unlocked))
  const assetNoteId = note?.id === id && note.locked && note.unlocked ? id : ''
  useProtectedDownloads(writing.root, assetNoteId)
  useSearchLocation(note, writing.root, notify)
  const focusMode = writing.active
  const writingOptions = useWritingOptions(focusMode)
  const { options } = writingOptions
  const [epoch, setEpoch] = useState(0) // bump to rebuild the block editor from `content`
  const [save, setSave] = useState<SaveState>('saved')
  const [publishing, setPublishing] = useState(false)
  const [historyOpen, setHistoryOpen] = useState<string | boolean>(false)
  const [infoOpen, setInfoOpen] = useState(false)
  const [snapshotOpen, setSnapshotOpen] = useState(false)
  const [snapshotLabel, setSnapshotLabel] = useState('')
  const [snapshotBusy, setSnapshotBusy] = useState(false)
  const [dismissedLargeChange, setDismissedLargeChange] = useState('')
  const [iconOpen, setIconOpen] = useState(false)
  const [lockDialog, setLockDialog] = useState<LockDialogMode | null>(null)
  const [sourceVoiceOpen, setSourceVoiceOpen] = useState(false)
  const [sourcePreview, setSourcePreview] = useState(false)
  const frameRef = useRef<HTMLDivElement | null>(null)
  const sheetRef = useRef<HTMLDivElement | null>(null)
  const sourceAreaRef = useRef<HTMLTextAreaElement | null>(null)
  const pending = useRef<NotePatch>({})
  /** The page `pending` belongs to (survives switching pages until it is sent). */
  const pendingFor = useRef(id)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const lastSaved = useRef('')
  /** The server version the edits on screen are based on. */
  const base = useRef<SaveBase | undefined>(undefined)
  /** Last text sent to the server, recognised as ours even when the reply got lost. */
  const lastSent = useRef<string | undefined>(undefined)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])
  const editorAppend = useRef<((md: string) => void) | null>(null)
  /** Text changed both here and on the server: autosave waits for the user's choice. */
  const [conflict, setConflictState] = useState<Note | null>(null)
  const [conflictHunks, setConflictHunks] = useState<MergeHunk[]>([])
  const [hunkChoices, setHunkChoices] = useState<Record<number, 'local' | 'remote' | 'both'>>({})
  const [mergeDialogOpen, setMergeDialogOpen] = useState(false)
  const conflictRef = useRef<Note | null>(null)
  const editSeq = useRef(0)
  const noteLockedRef = useRef(false)
  const draftKey = useRef<CryptoKey | undefined>(undefined)
  const submitted = useRef<NotePatch>({})
  const [otherProgress, setOtherProgress] = useState<ReadingProgress | null>(null)
  const setConflict = useCallback((n: Note | null, hunks: MergeHunk[] = []) => {
    conflictRef.current = n
    setConflictState(n)
    setConflictHunks(hunks)
    if (hunks.length > 0) {
      const defaults: Record<number, 'local' | 'remote' | 'both'> = {}
      for (const h of hunks) {
        if (h.kind === 'conflict') defaults[h.index] = 'local'
      }
      setHunkChoices(defaults)
    } else {
      setHunkChoices({})
      setMergeDialogOpen(false)
    }
  }, [])
  const [resolving, setResolving] = useState(false)
  const modeRef = useRef(mode)
  modeRef.current = mode
  const contentRef = useRef(content)
  contentRef.current = content
  // The more menu also offers what other modules contribute (notes.page.menu, e.g. 生成知识卡片).
  const pagePayload: NotesPagePayload = {
    noteId: note?.id || '',
    title: note?.hide_metadata ? '已加密笔记' : title || (note ? noteTitle(note) : ''),
    locked: !!note?.locked,
    getMarkdown: () => contentRef.current,
    getSelectionText: () => window.getSelection()?.toString().trim() || '',
  }
  const pageMenuActions = useSlotActions<NotesPagePayload>('notes.page.menu', pagePayload)
  const savedFields = useRef<{ id: string; title: string; content: string; icon: string; pinned: boolean }>({
    id: '',
    title: '',
    content: '',
    icon: '',
    pinned: false,
  })
  const saving = useRef<Promise<void> | null>(null)
  const idRef = useRef(id)
  idRef.current = id

  /** 使用 n（Note，服务器确认版本）推进基线与锁状态，无返回值，不写持久存储。 */
  const rememberSaved = useCallback((n: Note) => {
    noteLockedRef.current = !!n.locked
    if (!n.locked || !n.unlocked) draftKey.current = undefined
    savedFields.current = {
      id: n.id,
      title: n.title,
      content: n.content,
      icon: n.icon,
      pinned: n.pinned,
    }
    base.current = { updated_at: n.updated_at, content: n.content }
    lastSaved.current = n.updated_at
  }, [])

  const setMode = (m: Mode) => {
    if (m === 'edit' && mode !== 'edit') setEpoch((e) => e + 1)
    setModeState(m)
    try {
      localStorage.setItem('dashbord_note_mode', m)
    } catch {
      // ignore
    }
  }

  const flush = useCallback(async () => {
    clearTimeout(timer.current)
    if (saving.current) await saving.current
    const patch = pending.current
    if (!Object.keys(patch).length || conflictRef.current || (noteLockedRef.current && !unlockHeaders(idRef.current)['X-Note-Unlock'])) return
    pending.current = {}
    const noteId = pendingFor.current
    submitted.current = patch
    const sentSeq = editSeq.current
    setSave('saving')
    const run = (async () => {
      try {
        const prevSent = lastSent.current
        if (patch.content !== undefined) lastSent.current = patch.content
        const r = await trackWrite(noteId, saveNote(noteId, patch, base.current, [prevSent]))
        submitted.current = {}
        if (r.kind !== 'saved') {
          pending.current = { ...patch, ...pending.current }
          pendingFor.current = noteId
          // 冲突回应只针对当时提交的内容。用户已继续输入时，以最新补丁重新比对，避免合并结果抹掉新输入。
          if (alive.current && sentSeq !== editSeq.current) {
            clearTimeout(timer.current)
            timer.current = setTimeout(() => void flush(), 80)
            return
          }
          if (!alive.current) {
            // 旧请求在卸载后才返回时，整份新补丁已由清理阶段接管，避免旧序号覆盖新内容。
            if (editSeq.current !== sentSeq) return
            const rest = pending.current
            pending.current = {}
            const saved = await trackWrite(noteId, saveNoteAndLeave(noteId, rest, base.current, [prevSent]))
            clearNoteDraft(noteId)
            onSaved(saved)
            return
          }
          if (r.kind === 'append') {
            // Text was added at the end elsewhere: add it here too and save the result on that version.
            base.current = { updated_at: r.server.updated_at, content: r.server.content }
            lastSaved.current = r.server.updated_at
            if (modeRef.current === 'edit' && editorAppend.current) editorAppend.current(r.tail)
            else {
              const merged = appendTail(contentRef.current, r.tail)
              setContent(merged)
              queueRef.current({ content: merged })
            }
            notify('其他地方在这篇笔记末尾追加了内容，已合并进来')
            return
          }
          if (r.kind === 'merged') {
            // 双方修改的段落互不重叠，自动三方合并并推进基线后继续保存。
            base.current = { updated_at: r.server.updated_at, content: r.server.content }
            lastSaved.current = r.server.updated_at
            setContent(r.content)
            setEpoch((e) => e + 1)
            queueRef.current({ content: r.content }, 50)
            notify('已自动合并其他设备的非重叠修改')
            return
          }
          setConflict(r.server, r.hunks)
          setSave('error')
          return
        }
        const n = r.note
        if (alive.current && idRef.current === noteId) {
          // 异步回执可能晚于空闲锁定，禁止重新显示已经遮蔽的正文。
          const hidden = n.locked && !draftKey.current && !unlockHeaders(noteId)['X-Note-Unlock']
          rememberSaved(hidden ? concealLockedPage(n) : n)
          setNote((cur) => cur?.locked && !cur.unlocked ? cur : (cur ? { ...cur, ...n } : n))
          const hasNewer = editSeq.current !== sentSeq || Object.keys(pending.current).length > 0
          // 后端可能把来自普通页的本机附件地址改写为独立密文，确认期间无新增输入时同步更新编辑器。
          if (!hidden && !hasNewer && n.locked && patch.content !== undefined && n.content !== patch.content) {
            setContent(n.content)
            setEpoch((v) => v + 1)
          }
          if (hasNewer) {
            // 在途请求期间产生了更新序号：推进基线后继续保留未确认草稿并自动补交。
            setSave('pending')
            clearTimeout(timer.current)
            timer.current = setTimeout(() => void flush(), 120)
          } else {
            clearNoteDraft(noteId)
            setSave('saved')
          }
        } else if (editSeq.current === sentSeq) {
          clearNoteDraft(noteId)
        }
        onSaved(n)
      } catch (e: any) {
        submitted.current = {}
        if (!alive.current) return
        if (idRef.current === noteId) {
          pendingFor.current = noteId
          pending.current = { ...patch, ...pending.current }
        }
        if (isLockedError(e) && idRef.current === noteId) {
          // 失锁后立即清理可能存在的明文草稿并遮蔽正文，解锁后校验基线继续保存。
          clearPlainDraft(noteId)
          draftKey.current = undefined
          noteLockedRef.current = true
          setSave('pending')
          setContent('')
          setNote((cur) => (cur ? concealLockedPage(cur) : cur))
          notify('笔记已重新锁定，解锁后会继续保存未保存的修改', true)
          return
        }
        if (idRef.current === noteId) {
          const persisted = saveNoteDraft(
            {
              noteId,
              seq: editSeq.current,
              patch: pending.current,
              baseUpdatedAt: base.current?.updated_at,
              baseContent: base.current?.content,
              updatedAt: Date.now(),
            },
            { locked: noteLockedRef.current, key: draftKey.current },
          )
          const seq = editSeq.current
          const durable = persisted.persisted || await persisted.completion
          if (seq !== editSeq.current || !alive.current) return
          if (isLikelyNetworkError(e) && durable) {
            setSave('offline_draft')
            notify('当前离线，修改已暂存本机，联网后将自动重试')
          } else if (!durable) {
            setSave('memory_only')
            notify('笔记保存失败且本机存储不可用，请勿关闭页面：' + e.message, true)
          } else {
            setSave('error')
            notify('笔记保存失败：' + e.message, true)
          }
        }
      }
    })()
    saving.current = run
    await run
    saving.current = null
  }, [notify, onSaved, rememberSaved, setConflict])

  const queueRef = useRef<(p: NotePatch, delay?: number) => void>(() => {})
  const queue = useCallback(
    (p: NotePatch, delay = SAVE_DELAY) => {
      if (forceReadOnly) return
      onDirtyEdit?.()
      if (pendingFor.current !== idRef.current && Object.keys(pending.current).length) {
        // Never merge edits across two different note IDs.
        const prevPatch = pending.current
        const prevId = pendingFor.current
        pending.current = {}
        clearTimeout(timer.current)
        const after = saving.current || Promise.resolve()
        const prevBase = base.current
        void after.then(() => trackWrite(prevId, saveNoteAndLeave(prevId, prevPatch, prevBase, [lastSent.current]))).then(onSaved, (e) => notify('笔记保存失败：' + e.message, true))
      }
      const nextPending: NotePatch = { ...pending.current, ...p }
      // Strip fields that match the last saved server baseline so opening or undoing back
      // to unchanged text never fires a no-op PUT or bumps updated_at.
      // 提交中即使撤回到旧基线也可能是有意的新编辑，必须保留到服务器确认。
      if (!saving.current && savedFields.current.id === idRef.current) {
        const s = savedFields.current
        if (nextPending.title !== undefined && nextPending.title === s.title) delete nextPending.title
        if (nextPending.content !== undefined && nextPending.content === s.content) delete nextPending.content
        if (nextPending.icon !== undefined && nextPending.icon === s.icon) delete nextPending.icon
        if (nextPending.pinned !== undefined && nextPending.pinned === s.pinned) delete nextPending.pinned
      }
      pendingFor.current = idRef.current
      pending.current = nextPending
      if (!Object.keys(nextPending).length) {
        clearTimeout(timer.current)
        clearNoteDraft(idRef.current)
        setSave('saved')
        return
      }
      editSeq.current += 1
      const persisted = saveNoteDraft(
        {
          noteId: idRef.current,
          seq: editSeq.current,
          patch: { ...submitted.current, ...nextPending },
          baseUpdatedAt: base.current?.updated_at,
          baseContent: base.current?.content,
          updatedAt: Date.now(),
        },
        { locked: noteLockedRef.current, key: draftKey.current },
      )
      if (conflictRef.current) {
        // 用户在合并对话框出现后仍可继续输入；基于实时补丁重新计算冲突，不能用旧分段覆盖最新文字。
        const remote = conflictRef.current
        if (nextPending.content !== undefined && base.current) {
          const updated = threeWayMergeParagraphs(base.current.content,nextPending.content,remote.content)
          setConflict(remote, updated.hunks)
        }
        return
      }
      const seq = editSeq.current
      setSave(persisted.persisted || persisted.completion ? 'pending' : 'memory_only')
      void persisted.completion?.then(ok => {
        if (!ok && alive.current && seq === editSeq.current && Object.keys(pending.current).length) setSave('memory_only')
      })
      clearTimeout(timer.current)
      timer.current = setTimeout(() => void flush(), delay)
    },
    [flush, notify, onSaved, forceReadOnly, onDirtyEdit, setConflict],
  )
  queueRef.current = queue

  /**
   * 按 pick（本机、对方或逐段选择）与 mergedContent（可选合并正文）提交冲突处理。
   * 返回 Promise<void>。当前版本再次变化时重开合并面板，保留尚未提交的输入。
   */
  const resolveConflict = useCallback(
    async (pick: 'mine' | 'theirs' | 'merged', mergedContent?: string) => {
      const noteId = idRef.current
      if (!conflictRef.current) return
      setResolving(true)
      const original = pending.current
      const patch = pick === 'merged' && mergedContent !== undefined ? { ...pending.current, content: mergedContent } : pending.current
      pending.current = {}
      try {
        const mine = await notesApi.update(noteId, { ...patch, base_updated_at: base.current?.updated_at, seen_updated_at: conflictRef.current.updated_at, on_conflict: 'snapshot' })
        const n = pick === 'theirs' && mine.conflict_revision_id ? await revisionsApi.restore(noteId, mine.conflict_revision_id,mine.updated_at) : mine
        if (idRef.current !== noteId) return
        rememberSaved(n)
        const newer = Object.keys(pending.current).length > 0
        if (!newer) clearNoteDraft(noteId)
        setConflict(null)
        setNote((cur) => (cur ? { ...cur, ...n } : n))
        if (!newer && (pick === 'theirs' || pick === 'merged')) {
          pending.current = {}
          setTitle(n.title)
          setContent(n.content)
          setEpoch((e) => e + 1)
        }
        setSave(Object.keys(pending.current).length ? 'pending' : 'saved')
        onSaved(n)
        notify(
          pick === 'mine'
            ? '已保留你的版本，对方的版本在「历史版本」里'
            : pick === 'theirs'
              ? '已采用对方的版本，你的版本在「历史版本」里'
              : '已按逐段选择合并并保存，合并前版本留在「历史版本」里',
        )
        void flush()
      } catch (e: any) {
        pending.current = { ...original, ...pending.current }
        if (isConflictError(e)) {
          setConflict(null)
          notify('对方再次更新了笔记，请重新确认合并内容', true)
          void flush()
          return
        }
        if (isLockedError(e)) {
          clearPlainDraft(noteId)
          draftKey.current = undefined
          noteLockedRef.current = true
          setContent('')
          setNote((cur) => (cur ? concealLockedPage(cur) : cur))
        }
        notify('处理冲突失败：' + e.message, true)
      } finally {
        setResolving(false)
      }
    },
    [flush, notify, onSaved, rememberSaved, setConflict],
  )

  /** 装载 n（Note，刚解锁或重新打开的页面），返回 Promise<void>。密文不可用时提示用户，禁止降级明文。 */
  const applyUnlocked = useCallback(async (n: Note) => {
    noteLockedRef.current = true
    clearPlainDraft(n.id)
    const pend = pendingFor.current === n.id ? pending.current : {}
    let recovered = null
    try {
      const key = await getDraftKey(n.id)
      if (!alive.current || n.id !== idRef.current) return
      draftKey.current = key
      if (!Object.keys(pend).length && !forceReadOnly) recovered = await openDraft(n.id, key)
    } catch (error) {
      if (!alive.current || n.id !== idRef.current) return
      if (isLockedError(error)) {
        setNote(concealLockedPage(n))
        return
      }
      notify('本机加密草稿不可用，请检查安全连接、密码和站点存储。', true)
    }
    if (!alive.current || n.id !== idRef.current) return
    if (!Object.keys(pend).length || !base.current) rememberSaved({ ...n, unlocked: true })
    const patch = recovered?.patch ?? pend
    if (recovered) {
      if (recovered.baseUpdatedAt && recovered.baseContent !== undefined) {
        base.current = { updated_at: recovered.baseUpdatedAt, content: recovered.baseContent }
      }
      editSeq.current = Math.max(editSeq.current, recovered.seq)
      notify('已恢复本机加密草稿，正在核对远端版本')
    }
    pending.current = patch
    pendingFor.current = n.id
    setNote({ ...n, unlocked: true })
    setContent(patch.content ?? n.content)
    setTitle(patch.title ?? n.title)
    setEpoch(value => value + 1)
    if (Object.keys(patch).length) void flush()
  }, [flush, forceReadOnly, notify, rememberSaved])

  /** 主动或空闲锁定，无参数，返回 Promise<void>。即使断网也立即遮蔽正文，并保留待确认的加密草稿。 */
  const lockNow = useCallback(async () => {
    const noteId = idRef.current
    clearTimeout(timer.current)
    setNote(cur => cur ? concealLockedPage(cur) : cur)
    setTitle('')
    setContent('')
    setEpoch(value => value + 1)
    // 不能替用户决定冲突结果。锁定后取消自动提交，下一次成功解锁再依据原基线比较。
    draftKey.current = undefined
    await lockApi.relock(noteId).catch(() => {})
  }, [])
  /** 切换密码前提交当前输入，mode（LockDialogMode）指定操作。无返回值，冲突或断网时保留草稿和原密码。 */
  const requestLockChange = async (mode: LockDialogMode) => {
    await flush()
    if (Object.keys(pending.current).length || conflictRef.current) {
      notify('请先保存待提交的修改并处理冲突，再更改密码', true)
      return
    }
    setLockDialog(mode)
  }
  useIdleLock(!!note?.locked && !!note?.unlocked, id, () => void lockNow())

  // Load the page; wait for any in-flight save (including quick switch-back to the same note) first.
  useEffect(() => {
    let cancelled = false
    setNote(null)
    setLoadErr('')
    void writesSettled(id)
      .then(() => {
        if (cancelled) return null
        return notesApi.get(id)
      })
      .then(
        async (n) => {
          if (cancelled || !n) return
          if (n.locked && n.unlocked) return applyUnlocked(n)
          if (n.locked) clearPlainDraft(n.id)
          // 大稿可能异步落盘，在读取结束前不挂载可写编辑器，避免迟到的恢复覆盖新的键入。
          const draft = !n.locked && !forceReadOnly && !n.deleted_at ? await loadNoteDraft(n.id) : null
          if (cancelled) return
          rememberSaved(n)
          setNote(n)
          if (draft && Object.keys(draft.patch).length > 0) {
            if (draft.baseUpdatedAt !== undefined && draft.baseContent !== undefined) {
              base.current = { updated_at: draft.baseUpdatedAt, content: draft.baseContent }
            }
            pendingFor.current = n.id
            pending.current = draft.patch
            editSeq.current = Math.max(editSeq.current, draft.seq)
            setTitle(draft.patch.title !== undefined ? draft.patch.title : n.title)
            setContent(draft.patch.content !== undefined ? draft.patch.content : n.content)
            setSave('offline_draft')
            if (modeRef.current === 'preview') setModeState('edit')
            setEpoch((e) => e + 1)
            notify('已恢复本机未提交草稿，联网后可自动或手动补交')
            if (typeof navigator === 'undefined' || navigator.onLine !== false) {
              clearTimeout(timer.current)
              timer.current = setTimeout(() => void flush(), 250)
            }
            return
          }
          setContent(n.content)
          setTitle(n.title)
          setSave('saved')
          setEpoch((e) => e + 1)
        },
      ).catch((e) => { if (!cancelled) setLoadErr(e.message) })
    return () => {
      cancelled = true
      // Send the previous page's edits now, addressed to that page, tracked in saving.current so a
      // quick switch back waits for the write to commit before reading.
      clearTimeout(timer.current)
      const patch = Object.keys(pending.current).length ? { ...submitted.current, ...pending.current } : {}
      const forId = pendingFor.current
      const key = draftKey.current
      draftKey.current = undefined
      if (conflictRef.current || (noteLockedRef.current && !key)) return
      pending.current = {}
      if (Object.keys(patch).length) {
        const after = saving.current || Promise.resolve()
        const prevBase = base.current
        const run = trackWrite(
          forId,
          after
            .then(() => saveNoteAndLeave(forId, patch, prevBase, [lastSent.current]))
            .then(
              (saved) => {
                clearNoteDraft(forId)
                onSaved(saved)
              },
              (e) => {
                // 离页补交失败时保留持久草稿，下次打开可继续恢复与重试。
                saveNoteDraft(
                  {
                    noteId: forId,
                    seq: editSeq.current,
                    patch,
                    baseUpdatedAt: prevBase?.updated_at,
                    baseContent: prevBase?.content,
                    updatedAt: Date.now(),
                  },
                  { locked: noteLockedRef.current, key },
                )
                notify('笔记保存失败，修改已暂存本机：' + e.message, true)
              },
            ),
        )
        saving.current = run
        void run.finally(() => {
          if (saving.current === run) saving.current = null
        })
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  // Leaving the page with unsaved edits: flush immediately (keepalive only within the 64 KiB spec cap)
  // and prompt the browser to wait so large notes are never silently dropped.
  useEffect(() => {
    const onUnload = (e: BeforeUnloadEvent) => {
      if (!Object.keys(pending.current).length) {
        if (saving.current) e.preventDefault()
        return
      }
      if (pending.current.content !== undefined) lastSent.current = pending.current.content
      // 未解决的冲突只保留本机草稿，不替用户选择覆盖。并发版本由服务端基线保护。
      if (conflictRef.current || saving.current || (noteLockedRef.current && !draftKey.current)) {
        e.preventDefault()
        return
      }
      const body = JSON.stringify({ ...pending.current, base_updated_at: base.current?.updated_at })
      const fitsKeepalive = new Blob([body]).size <= 60 * 1024
      void fetch(`/api/notes/${pendingFor.current}`, {
        method: 'PUT',
        keepalive: fitsKeepalive,
        headers: { 'Content-Type': 'application/json', ...unlockHeaders(pendingFor.current) },
        body,
      })
      e.preventDefault()
    }
    window.addEventListener('beforeunload', onUnload)
    return () => window.removeEventListener('beforeunload', onUnload)
  }, [])

  // Another tab or sync saved this page: reload when nothing is pending here.
  useLiveEvent((m) => {
    if (m.type !== 'notes.changed') return
    // With unsaved edits, the next save notices the change and merges or asks.
    if (Object.keys(pending.current).length || saving.current || !note) return
    const reqId = idRef.current
    notesApi.get(reqId).then(
      (n) => {
        if (reqId !== idRef.current || n.id !== idRef.current || n.updated_at === lastSaved.current || Object.keys(pending.current).length || saving.current) return
        if (n.locked && n.unlocked && !draftKey.current) return void applyUnlocked(n)
        if (n.locked) clearPlainDraft(n.id)
        rememberSaved(n)
        setNote(n)
        setContent(n.content)
        setTitle(n.title)
        setEpoch((e) => e + 1)
      },
      () => {},
    )
  })

  const crumbs = useMemo(() => {
    const byId = new Map(all.map((n) => [n.id, n]))
    const out: Note[] = []
    let cur = byId.get(note?.parent_id || '')
    while (cur && out.length < 12) {
      out.unshift(cur)
      cur = byId.get(cur.parent_id)
    }
    return out
  }, [all, note?.parent_id])
  const children = useMemo(() => all.filter((n) => n.parent_id === id).sort((a, b) => a.sort_order - b.sort_order || a.created_at.localeCompare(b.created_at)), [all, id])
  const descendantCount = useMemo(() => {
    const seen = new Set([id])
    let grew = true
    while (grew) {
      grew = false
      for (const n of all) if (!seen.has(n.id) && seen.has(n.parent_id)) (seen.add(n.id), (grew = true))
    }
    return seen.size - 1
  }, [all, id])
  const wordCount = useMemo(() => content.replace(/\s+/g, '').length, [content])
  const wordStats = useMemo(() => computeWordStats(content), [content])

  // 只读镜像使用主栏的记录，避免重复计数。加锁和回收站页面都不登记访问。
  const readable = !!note && note.id === id && !loadErr && !note.deleted_at && (!note.locked || !!note.unlocked)
  useReadingPosition(id, readable && !forceReadOnly, mode, sheetRef, setOtherProgress, deferVisit)
  useEffect(() => {
    const root = writing.root.current
    if (!root || !readable || forceReadOnly) return
    /** 无参数，无返回值。仅处理本窗格命令，冲突未解决时保留双方，网络错误由保存流程反馈。 */
    const saveNow = () => { void flush() }
    root.addEventListener('notes:save',saveNow)
    return () => root.removeEventListener('notes:save',saveNow)
  },[readable,forceReadOnly,flush,writing.root])

  // 联网恢复时自动重试本机未提交草稿。
  useEffect(() => {
    const onOnline = () => {
      if (Object.keys(pending.current).length && !conflictRef.current && (!noteLockedRef.current || draftKey.current)) {
        void flush()
      }
    }
    window.addEventListener('online', onOnline)
    return () => window.removeEventListener('online', onOnline)
  }, [flush])

  // 提前返回必须放在全部 Hook 之后，否则从加载中切换到详情时 React 会中止渲染。
  if (loadErr) return <div className="ui-card p-6 text-[13px] text-tone-error">打开笔记失败：{loadErr}</div>
  if (!note || note.id !== id) {
    return (
      <div className="mx-auto max-w-[820px] space-y-4 pt-6" aria-busy="true">
        <div className="ui-skeleton h-9 w-1/2" />
        <div className="ui-skeleton h-4 w-full" />
        <div className="ui-skeleton h-4 w-4/5" />
      </div>
    )
  }

  if (note.locked && !note.unlocked) {
    return <LockScreen note={note} onUnlocked={applyUnlocked} />
  }

  const setIcon = (icon: string) => {
    setNote({ ...note, icon })
    setIconOpen(false)
    queue({ icon }, 0)
  }

  const saveLabel =
    save === 'saving'
      ? '保存中…'
      : save === 'offline_draft'
        ? '已暂存本机，等待联网（' + countPendingNoteDrafts() + ' 篇待提交）'
        : save === 'memory_only'
          ? '仅存于内存（未落盘）'
          : save === 'pending'
            ? '未保存'
            : save === 'error'
              ? '保存失败'
              : `最后编辑 ${fmtAgo(note.updated_at)}`
  const dateTip = `创建于 ${formatFullDateTime(note.created_at)}\n最后编辑 ${formatFullDateTime(note.updated_at)}`
  const isTrashed = Boolean(note.deleted_at)
  const exportName = (noteTitle({ title }) || 'note').replace(/[\\/:*?"<>|]+/g, '-') + '.md'
  const subpageCount = children.length

  const openManualSnapshot = () => {
    setSnapshotLabel('')
    setSnapshotOpen(true)
  }

  const saveManualSnapshot = async () => {
    setSnapshotBusy(true)
    try {
      await flush()
      await revisionsApi.create(note.id, snapshotLabel.trim() || '手动保存')
      notify('已保存当前历史版本')
      setNote((cur) => (cur ? { ...cur, revision_count: (cur.revision_count || 0) + 1 } : cur))
      setSnapshotOpen(false)
    } catch (e: any) {
      notify(`保存版本失败：${e.message}`, true)
    } finally {
      setSnapshotBusy(false)
    }
  }

  const restoreFromTrash = async () => {
    const batch = note.trash_batch || note.id
    try {
      await trashApi.restore(batch)
      notify('已从回收站恢复')
      const fresh = await notesApi.get(note.id)
      rememberSaved(fresh)
      setNote(fresh)
      onSaved(fresh)
    } catch (e: any) {
      notify(`恢复失败：${e.message}`, true)
    }
  }

  const purgeFromTrash = () => {
    const batch = note.trash_batch || note.id
    confirm({
      title: `彻底删除「${noteTitle(note)}」？`,
      description: '彻底删除后无法从回收站恢复，并会清除关联日程引用（本机历史版本仍保留 7 天）。',
      confirmLabel: '彻底删除',
      danger: true,
      onConfirm: async () => {
        try {
          await trashApi.purge(batch)
          notify('已彻底删除')
          window.location.hash = '#notes/'
        } catch (e: any) {
          notify(`删除失败：${e.message}`, true)
        }
      },
    })
  }

  return (
    <AssetNoteContext.Provider value={assetNoteId}>
    <div
      ref={writing.root}
      data-note-pane={id}
      data-memory-only={save === 'memory_only' ? '' : undefined}
      data-read-only={!!forceReadOnly || isTrashed || mode === 'preview'}
      className={focusMode ? 'note-writing note-sheet' : 'pb-[calc(2.5rem+env(safe-area-inset-bottom))]'}
      data-theme={focusMode ? settings.theme : undefined}
      style={focusMode ? writingStyle(options) : undefined}
    >
      <div className={focusMode ? 'writing-header' : 'sticky -top-4 z-20 -mx-2 mb-4 flex flex-wrap items-center gap-x-2 gap-y-1.5 bg-page px-2 py-2 sm:-top-8'}>
        <nav className={`flex flex-1 items-center gap-1 text-[12px] text-muted ${focusMode ? 'min-w-[110px] flex-wrap' : 'min-w-[120px]'}`} aria-label={focusMode ? '写作状态' : '页面路径'}>
          {!focusMode && (
            <>
              <a href="#notes/" className="shrink-0 hover:text-ink">
                笔记
              </a>
              {crumbs.map((c) => (
                <span key={c.id} className="flex min-w-0 items-center gap-1">
                  <ChevronRight className="h-3 w-3 shrink-0 text-muted-soft" />
                  <a href={`#notes/${c.id}`} className="truncate hover:text-ink">
                    {c.icon} {noteTitle(c)}
                  </a>
                </span>
              ))}
            </>
          )}
          <span
            title={dateTip}
            className={`ml-2 ${focusMode ? '' : 'shrink-0'} ${save === 'error' || save === 'memory_only' ? 'text-tone-error' : save === 'offline_draft' ? 'text-tone-warn' : focusMode ? 'text-[var(--np-muted)]' : 'text-muted-soft'}`}
            aria-live="polite"
          >
            {forceReadOnly ? '只读镜像（同篇已在主栏打开）' : focusMode && save === 'saved' ? '已保存' : saveLabel}
          </span>
          {!note.locked && (focusMode ? !!options.stats : wordStats.words > 0) && (
            <span className={focusMode ? 'ml-2 text-[var(--np-muted)]' : 'ml-2 hidden shrink-0 text-muted-soft md:inline'}>
              · {wordStats.words} 字 · 约 {wordStats.minutes} 分钟
            </span>
          )}
          {(save === 'offline_draft' || save === 'error' || save === 'memory_only') && !conflict && !forceReadOnly && (
            <button type="button" onClick={() => void flush()} className="ui-btn ui-btn-ghost ui-btn-sm ml-1.5 shrink-0">
              重试保存
            </button>
          )}
        </nav>
        {focusMode && (
          <>
            {mode !== 'source' && <Outline compact frame={frameRef} sheet={sheetRef} rev={`${epoch}:${mode}`} />}
            <WritingControls {...writingOptions} root={writing.root} editing={mode === 'edit'} locked={!!note.locked} />
          </>
        )}
        {!forceReadOnly && !isTrashed && (
          <button
            type="button"
            data-enter-writing={focusMode ? undefined : ''}
            data-exit-writing={focusMode ? '' : undefined}
            onMouseDown={(event) => event.preventDefault()}
            onClick={focusMode ? writing.exit : writing.enter}
            className="ui-btn ui-btn-sm ui-btn-ghost"
            style={focusMode ? { color: 'var(--np-fg)' } : undefined}
            title={focusMode ? '退出专注写作 (Esc)' : '进入专注写作模式'}
          >
            {focusMode ? '退出专注' : '专注'}
          </button>
        )}
        {/* 普通工具条与写作区同级切换，避免重新挂载编辑器导致撤销栈丢失。 */}
        {!focusMode && <>
        <div role="tablist" aria-label="编辑模式" className="inline-flex h-8 items-center rounded-md border border-hairline bg-surface-sunken p-0.5">
          {(
            [
              ['edit', '编辑', PenLine],
              ['source', 'Markdown', Columns2],
              ['preview', '阅读', Eye],
            ] as const
          ).map(([m, label, Icon]) => (
            <button
              key={m}
              type="button"
              role="tab"
              disabled={forceReadOnly && m !== 'preview'}
              aria-selected={(forceReadOnly ? 'preview' : mode) === m}
              onClick={() => setMode(m)}
              className={`inline-flex h-full items-center gap-1 rounded-[5px] px-2.5 text-[12px] ${mode === m ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
            >
              <Icon className="h-3.5 w-3.5" />
              {label}
            </button>
          ))}
        </div>
        {!isTrashed && mode !== 'preview' && (
          <SlotActionBar
            slot="notes.toolbar.actions"
            payload={{ noteId: note.id, title: note.hide_metadata ? '已加密笔记' : title, locked: note.locked }}
          />
        )}
        {!isTrashed && mode !== 'preview' && <button
          type="button"
          className="ui-icon-btn"
          aria-label={note.pinned ? '取消置顶' : '置顶'}
          title={note.pinned ? '取消置顶' : '置顶（显示在首页）'}
          onClick={() => {
            setNote({ ...note, pinned: !note.pinned })
            queue({ pinned: !note.pinned }, 0)
          }}
        >
          {note.pinned ? <PinOff className="h-4 w-4" /> : <Pin className="h-4 w-4" />}
        </button>}
        {note.locked && (
          <button type="button" className="ui-btn" title="已加密 · 立即锁定（空闲 15 分钟也会自动锁定）" onClick={() => void lockNow()}>
            <Lock className="h-3.5 w-3.5 text-primary" /> 锁定
          </button>
        )}
        <button type="button" className="ui-btn" onClick={() => setPublishing(true)}>
          <Send className="h-3.5 w-3.5" /> 发布
        </button>
        <RowMenu
          label="笔记操作"
          items={[
            {
              label: '新建子页面',
              icon: FilePlus2,
              onClick: () => void onCreateChild(note.id),
            },
            {
              label: '移动到…',
              icon: FolderInput,
              onClick: () => onMove(note),
            },
            {
              label: '复制 Markdown',
              icon: Copy,
              onClick: () =>
                copyText(content).then((ok) => (ok ? notify('已复制 Markdown') : notify('复制失败：浏览器不允许访问剪贴板', true))),
            },
            {
              label: '下载 .md',
              icon: Download,
              onClick: () => {
                const url = URL.createObjectURL(new Blob([content], { type: 'text/markdown;charset=utf-8' }))
                const a = document.createElement('a')
                a.href = url
                a.download = exportName
                a.click()
                setTimeout(() => URL.revokeObjectURL(url), 1000)
              },
            },
            {
              label: '关系图谱',
              icon: Waypoints,
              onClick: () => setGraphOpen(true),
            },
            {
              label: '导出 zip（含子页面）',
              icon: FileArchive,
              onClick: () => void flush().then(() => downloadExport(note.id)).catch((e: any) => notify('导出失败：' + e.message, true)),
            },
            ...(note.locked
              ? [
                  { label: '修改密码', icon: KeyRound, separator: true, onClick: () => void requestLockChange('change') },
                  { label: '移除密码', icon: LockOpen, onClick: () => void requestLockChange('remove') },
                ]
              : [{ label: '设置密码（加密）', icon: Lock, separator: true, onClick: () => void requestLockChange('set') }]),
            {
              label: note.ai_exclude ? '允许 AI 规划读取（及子页面）' : '对 AI 隐藏（不参与规划记忆）',
              icon: note.ai_exclude ? Eye : EyeOff,
              separator: true,
              onClick: () => {
                const next = !note.ai_exclude
                notesApi.setAIExclude(note.id, next).then(
                  (r) => {
                    setNote((cur) => (cur ? { ...cur, ai_exclude: next } : cur))
                    onSaved({ ...note, ai_exclude: next })
                    notify(
                      next
                        ? `已对 AI 隐藏此笔记及子页面${r.purged_digests ? `（已清除 ${r.purged_digests} 条旧摘要）` : ''}`
                        : '已恢复允许 AI 规划读取此笔记',
                    )
                  },
                  (e: any) => notify(e.message || '设置失败', true),
                )
              },
            },
            {
              label: '历史版本',
              icon: History,
              separator: true,
              onClick: () => void flush().then(() => setHistoryOpen(true)),
            },
            {
              label: '保存版本',
              icon: Bookmark,
              onClick: openManualSnapshot,
            },
            {
              label: '页面信息',
              icon: Info,
              onClick: () => setInfoOpen(true),
            },
            // Actions other modules contribute to the more menu (notes.page.menu, e.g. 生成知识卡片).
            ...pageMenuActions.map((a) => ({
              label: a.label,
              icon: Layers,
              onClick: () => void Promise.resolve(a.run(pagePayload, undefined as any)).catch(() => {}),
            })),
            {
              label: '主题与图床设置',
              icon: Palette,
              separator: true,
              onClick: openSettings,
            },
            {
              label: '移入回收站',
              icon: Trash2,
              danger: true,
              separator: true,
              onClick: () => onDelete(note),
            },
          ]}
        />
        </>}
      </div>

      {isTrashed && (
        <div className="mx-auto mb-4 max-w-[860px]">
          <Notice
            tone="warn"
            icon={Trash2}
            action={
              <div className="flex items-center gap-2">
                <button type="button" onClick={restoreFromTrash} className="ui-btn ui-btn-primary ui-btn-sm">
                  <RotateCcw className="h-3.5 w-3.5" /> 恢复
                </button>
                <button type="button" onClick={purgeFromTrash} className="ui-btn ui-btn-sm text-tone-error">
                  <Trash2 className="h-3.5 w-3.5" /> 彻底删除
                </button>
              </div>
            }
          >
            此笔记在回收站中（只读）· 删除于 {formatLocalDateTime(note.deleted_at)}
          </Notice>
        </div>
      )}

      {!focusMode && otherProgress && (
        <div className="mx-auto mb-3 max-w-[860px]">
          <Notice
            tone="info"
            action={
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => {
                    jumpToProgress(sheetRef.current, otherProgress)
                    setOtherProgress(null)
                  }}
                  className="ui-btn ui-btn-primary ui-btn-sm"
                >
                  跳转到 {Math.round(otherProgress.scroll_ratio * 100)}%
                </button>
                <button type="button" aria-label="忽略" onClick={() => setOtherProgress(null)} className="ui-icon-btn h-6 w-6">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            }
          >
            其他设备（{otherProgress.client_label || '另一端'}）最近阅读至 {Math.round(otherProgress.scroll_ratio * 100)}%
          </Notice>
        </div>
      )}

      {conflict && (
        <div className={`sticky ${focusMode ? 'top-16' : 'top-8'} z-20 mx-auto mb-4 max-w-[860px]`}>
          <Notice
            tone="warn"
            icon={AlertTriangle}
            action={
              <div className="flex flex-wrap items-center gap-1.5">
                {conflictHunks.some((h) => h.kind === 'conflict') && (
                  <button type="button" disabled={resolving} onClick={() => setMergeDialogOpen((v) => !v)} className="ui-btn ui-btn-sm">
                    {mergeDialogOpen ? '收起逐段合并' : '逐段合并'}
                  </button>
                )}
                <button type="button" disabled={resolving} onClick={() => void resolveConflict('theirs')} className="ui-btn ui-btn-sm">
                  采用对方的
                </button>
                <button type="button" disabled={resolving} onClick={() => void resolveConflict('mine')} className="ui-btn ui-btn-primary ui-btn-sm">
                  保留我的
                </button>
              </div>
            }
          >
            这篇笔记在其他地方也被修改了（{formatLocalDateTime(conflict.updated_at)}），自动保存已暂停。没选用的版本会留在「历史版本」里。
          </Notice>
          {mergeDialogOpen && conflictHunks.length > 0 && (
            <div className="mt-2 space-y-2.5 rounded-lg border border-hairline bg-canvas p-3 shadow-sm">
              <div className="flex items-center justify-between gap-2 border-b border-hairline-soft pb-2">
                <span className="text-[13px] font-medium text-ink">逐段解决冲突（共 {conflictHunks.filter((h) => h.kind === 'conflict').length} 处分歧）</span>
                <button
                  type="button"
                  disabled={resolving}
                  onClick={() => void resolveConflict('merged', applyHunkChoices(conflictHunks, hunkChoices))}
                  className="ui-btn ui-btn-primary ui-btn-sm"
                >
                  应用合并结果并保存
                </button>
              </div>
              {conflictHunks
                .filter((h) => h.kind === 'conflict')
                .map((h) => {
                  const pick = hunkChoices[h.index] || 'local'
                  return (
                    <div key={h.index} className="rounded-md border border-hairline-soft bg-surface/50 p-2.5">
                      <div className="mb-2 flex items-center justify-between gap-2">
                        <span className="text-[12px] text-muted">第 {h.index + 1} 段分歧</span>
                        <div className="flex items-center gap-1">
                          {(['local', 'remote', 'both'] as const).map((opt) => (
                            <button
                              key={opt}
                              type="button"
                              onClick={() => setHunkChoices((prev) => ({ ...prev, [h.index]: opt }))}
                              className={`ui-btn ui-btn-sm ${pick === opt ? 'ui-btn-primary' : 'ui-btn-ghost'}`}
                            >
                              {opt === 'local' ? '用本机' : opt === 'remote' ? '用远端' : '保留两者'}
                            </button>
                          ))}
                        </div>
                      </div>
                      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                        <div className="rounded border border-hairline-soft bg-canvas p-2">
                          <div className="mb-1 text-[11px] font-medium text-muted">本机版本</div>
                          <pre className="whitespace-pre-wrap break-words font-mono text-[12px] text-ink">{h.local || '（空）'}</pre>
                        </div>
                        <div className="rounded border border-hairline-soft bg-canvas p-2">
                          <div className="mb-1 text-[11px] font-medium text-muted">远端版本</div>
                          <pre className="whitespace-pre-wrap break-words font-mono text-[12px] text-ink">{h.remote || '（空）'}</pre>
                        </div>
                      </div>
                    </div>
                  )
                })}
            </div>
          )}
        </div>
      )}

      {!isTrashed && note.large_change && dismissedLargeChange !== note.large_change.revision_id && (
        <div className="mx-auto mb-4 max-w-[860px]">
          <Notice
            tone="warn"
            icon={AlertTriangle}
            action={
              <div className="flex items-center gap-1.5">
                <button type="button" onClick={() => setHistoryOpen(note.large_change!.revision_id)} className="ui-btn ui-btn-sm">
                  查看变化
                </button>
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      const updated = await revisionsApi.restore(note.id, note.large_change!.revision_id, note.updated_at)
                      rememberSaved(updated)
                      setNote(updated)
                      setTitle(updated.title)
                      setContent(updated.content)
                      setEpoch((e) => e + 1)
                      onSaved(updated)
                      notify('已撤销这次修改')
                    } catch (e: any) {
                      notify(`撤销失败：${e.message}`, true)
                    }
                  }}
                  className="ui-btn ui-btn-primary ui-btn-sm"
                >
                  撤销这次修改
                </button>
                <button type="button" aria-label="忽略" onClick={() => setDismissedLargeChange(note.large_change!.revision_id)} className="ui-icon-btn h-6 w-6">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            }
          >
            内容被「{note.large_change.label || (note.large_change.kind === 'sync' ? '多端同步' : '外部写入')}」大幅修改（{note.large_change.prev_size} → {note.large_change.cur_size} 字）。
          </Notice>
        </div>
      )}

      <div ref={frameRef} className="relative">
      {!focusMode && mode !== 'source' && <Outline frame={frameRef} sheet={sheetRef} rev={`${epoch}:${mode}`} />}
      <div
        ref={sheetRef}
        data-theme={settings.theme}
        className={focusMode ? 'writing-paper' : `note-sheet mx-auto rounded-xl border px-4 py-5 shadow-xs sm:px-12 sm:py-10 ${mode === 'source' ? 'max-w-none' : settings.width === 'wide' ? 'max-w-[1120px]' : 'max-w-[860px]'}`}
      >
        {assetNoteId && !isTrashed && !forceReadOnly && (
          <LegacyAttachmentNotice key={assetNoteId} note={note} saved={save === 'saved'} onDone={(fresh) => {
            // 迁移过程中可能换页或继续输入；只接收当前页结果，复用解锁路径保护正在编辑的草稿。
            if (idRef.current !== fresh.id || !alive.current) return
            applyUnlocked(fresh)
            onSaved(fresh)
          }} />
        )}
        {/* 保持标题与正文在同一组件位置，切换专注只收起辅助操作。 */}
        <div className={!focusMode && mode === 'source' ? 'mx-auto max-w-[820px]' : ''}>
          <div className={focusMode ? 'hidden' : 'group relative mb-2'}>
            {isTrashed || mode === 'preview' ? (
              note.icon && <span className="p-1 text-[38px] leading-none sm:text-[44px]">{note.icon}</span>
            ) : note.icon ? (
              <button type="button" className="rounded-md p-1 text-[38px] leading-none hover:bg-[var(--np-soft)] sm:text-[44px]" onClick={() => setIconOpen((v) => !v)} aria-label="更换图标">
                {note.icon}
              </button>
            ) : (
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-md px-1.5 py-1 text-[12px] text-muted-soft opacity-100 hover:bg-surface-strong hover:text-body sm:opacity-0 sm:focus:opacity-100 sm:group-hover:opacity-100"
                onClick={() => setIconOpen((v) => !v)}
              >
                <SmilePlus className="h-3.5 w-3.5" /> 添加图标
              </button>
            )}
            {iconOpen && (
              <div className="ui-pop absolute left-0 top-full z-30 mt-1 w-[min(300px,calc(100vw-2.5rem))] rounded-lg border border-hairline bg-canvas p-2 shadow-xl" onMouseLeave={() => setIconOpen(false)}>
                <div className="grid grid-cols-8 gap-0.5 sm:grid-cols-9">
                  {EMOJIS.map((e) => (
                    <button key={e} type="button" className="flex h-8 w-8 items-center justify-center rounded text-[18px] hover:bg-surface-strong" onClick={() => setIcon(e)}>
                      {e}
                    </button>
                  ))}
                </div>
                {note.icon && (
                  <button type="button" className="ui-btn ui-btn-ghost mt-1 w-full" onClick={() => setIcon('')}>
                    移除图标
                  </button>
                )}
              </div>
            )}
          </div>
          <AutoTextarea
            value={title}
            readOnly={isTrashed || mode === 'preview'}
            placeholder="无标题"
            onChange={(v) => {
              setTitle(v)
              queue({ title: v })
            }}
            onEnter={() => sheetRef.current?.querySelector<HTMLElement>('.note-editor .ProseMirror, .note-source')?.focus()}
            className="note-title mb-2 text-[24px] font-bold leading-tight tracking-[-0.015em] sm:text-[32px]"
          />
          {!focusMode && <TagEditor
            tags={note.tags || []}
            known={tagCounts}
            locked={note.locked}
            readOnly={isTrashed || mode === 'preview'}
            onChange={(tags) => {
              setNote({ ...note, tags })
              queue({ tags }, 0)
            }}
          />}
        </div>

        {isTrashed ? (
          <Preview md={content} noteId={note.id} noteTheme={settings.theme} />
        ) : mode === 'edit' && (
          <Suspense fallback={<div className="ui-skeleton h-32" />}>
            <BlockEditor
              paragraphFocus={focusMode && !!options.paragraph}
              typewriter={focusMode && !!options.typewriter}
              key={`${note.id}:${epoch}`}
              docKey={`${note.id}:${epoch}`}
              noteId={note.id}
              locked={note.locked}
              noteTitle={title}
              appendRef={editorAppend}
              markdown={content}
              autoFocus={!content && !!title}
              onChange={(md) => {
                if (note.id !== idRef.current) return
                setContent(md)
                queue({ content: md })
              }}
              onNewSubPage={async () => {
                const n = await onCreateChild(note.id)
                return n ? { id: n.id, title: noteTitle(n) } : null
              }}
            />
          </Suspense>
        )}
        {!isTrashed && mode === 'source' && !focusMode && (
          <button type="button" className="ui-btn ui-btn-sm mb-2 lg:hidden" aria-pressed={sourcePreview} onClick={() => setSourcePreview(value => !value)}>
            {sourcePreview ? '返回 Markdown 源码' : '预览 Markdown'}
          </button>
        )}
        {!isTrashed && mode === 'source' && (
          <div className={focusMode ? '' : 'grid min-h-[60vh] gap-4 lg:grid-cols-2'}>
            <div className={sourcePreview && !focusMode ? 'hidden flex-col gap-2 lg:flex' : 'flex flex-col gap-2'}>
              <div className={focusMode ? 'hidden' : 'flex flex-wrap items-center gap-1.5'}>
                {!note.locked && !note.ai_exclude && (
                  <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
                    // 源码模式用原始偏移取选区，不能从浏览器全局选择复制其他页面或工具栏的文字。
                    const area = sourceAreaRef.current
                    const text = area?.value.slice(area.selectionStart, area.selectionEnd) || ''
                    window.dispatchEvent(new CustomEvent('notes:ask-selection', { detail: { id: note.id, text } }))
                  }}>询问 AI</button>
                )}
                <button
                  type="button"
                  className="ui-btn ui-btn-sm"
                  onClick={() => setSourceVoiceOpen(true)}
                >
                  <Mic className="h-3.5 w-3.5" /> 录制语音
                </button>
                <button
                  type="button"
                  className="ui-btn ui-btn-sm"
                  onClick={() => {
                    void pickFiles({ multiple: true }).then((files) => {
                      if (!files.length) return
                      const at = sourceAreaRef.current?.selectionStart ?? content.length
                      notify(`正在上传 ${files.length} 个文件…`)
                      Promise.all(
                        files.map((f) =>
                          isImageFile(f)
                            ? uploadImage(f, note.id).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                            : uploadAttachment(f, { noteId: note.id, filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
                                att.kind === 'image'
                                  ? `![${att.name.replace(/\.[^.]+$/, '')}](${att.url})`
                                  : att.kind === 'audio'
                                    ? audioBlockMarkdown({ src: att.url, name: att.name, size: att.size })
                                    : fileBlockMarkdown({ src: att.url, name: att.name, size: att.size, mime: att.mime }),
                              ),
                        ),
                      )
                        .then((parts) => {
                          setContent((cur) => {
                            const v = cur.slice(0, at) + '\n' + parts.join('\n\n') + '\n' + cur.slice(at)
                            queue({ content: v })
                            return v
                          })
                        })
                        .catch((err) => notify('上传失败：' + err.message, true))
                    })
                  }}
                >
                  <Paperclip className="h-3.5 w-3.5" /> 保存文件
                </button>
              </div>
              <textarea
                ref={sourceAreaRef}
                value={content}
                onChange={(e) => {
                  setContent(e.target.value)
                  queue({ content: e.target.value })
                }}
                onKeyDown={(e) => {
                  handleSourceKeyDown(e, (v) => {
                    setContent(v)
                    queue({ content: v })
                  })
                }}
                onDragOver={(e) => {
                  if (e.dataTransfer.types.includes('Files')) e.preventDefault()
                }}
                onDrop={(e) => {
                  const files = Array.from(e.dataTransfer.files || [])
                  if (!files.length) return
                  e.preventDefault()
                  const at = e.currentTarget.selectionStart
                  notify(`正在上传 ${files.length} 个文件…`)
                  Promise.all(
                    files.map((f) =>
                      isImageFile(f)
                        ? uploadImage(f, note.id).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                        : uploadAttachment(f, { noteId: note.id, filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
                            att.kind === 'image'
                              ? `![${att.name.replace(/\.[^.]+$/, '')}](${att.url})`
                              : att.kind === 'audio'
                                ? audioBlockMarkdown({ src: att.url, name: att.name, size: att.size })
                                : fileBlockMarkdown({ src: att.url, name: att.name, size: att.size, mime: att.mime }),
                          ),
                    ),
                  )
                    .then((parts) => {
                      setContent((cur) => {
                        const v = cur.slice(0, at) + '\n' + parts.join('\n\n') + '\n' + cur.slice(at)
                        queue({ content: v })
                        return v
                      })
                    })
                    .catch((err) => notify('上传失败：' + err.message, true))
                }}
                onPaste={(e) => {
                  const files = Array.from(e.clipboardData.files || [])
                  if (!files.length) {
                    handleSourceUrlPaste(e, (v) => {
                      setContent(v)
                      queue({ content: v })
                    })
                    return
                  }
                  e.preventDefault()
                  const el = e.currentTarget
                  const at = el.selectionStart
                  notify(`正在上传 ${files.length} 个文件…`)
                  Promise.all(
                    files.map((f) =>
                      isImageFile(f)
                        ? uploadImage(f, note.id).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                        : uploadAttachment(f, { noteId: note.id, filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
                            att.kind === 'image'
                              ? `![${att.name.replace(/\.[^.]+$/, '')}](${att.url})`
                              : att.kind === 'audio'
                                ? audioBlockMarkdown({ src: att.url, name: att.name, size: att.size })
                                : fileBlockMarkdown({ src: att.url, name: att.name, size: att.size, mime: att.mime }),
                          ),
                    ),
                  )
                    .then((parts) => {
                      setContent((cur) => {
                        const v = cur.slice(0, at) + parts.join('\n\n') + cur.slice(at)
                        queue({ content: v })
                        return v
                      })
                    })
                    .catch((err) => notify('上传失败：' + err.message, true))
                }}
                spellCheck={false}
                placeholder={`# 用 Markdown 书写…（支持 ${MOD_LABEL}+B/I/E/K 快捷键、选中粘贴网址、粘贴或拖入图片/语音/文件）`}
                className="ui-textarea note-source min-h-[60vh] flex-1 resize-y font-mono text-[13px] leading-relaxed"
                aria-label="Markdown 源码"
              />
            </div>
            {!focusMode && <div className={`note-preview-card overflow-auto px-6 py-5 ${sourcePreview ? '' : 'hidden lg:block'}`}>
              <div className="mb-3 text-[11px] opacity-50">实时预览</div>
              <Preview md={content} noteId={note.id} noteTheme={settings.theme} />
            </div>}
          </div>
        )}
        {!isTrashed && mode === 'preview' && (
          <div onDoubleClick={event => {
            if (!forceReadOnly && !(event.target as HTMLElement).closest('button,a,input,textarea')) setMode('edit')
          }}>
            <Preview md={content} noteId={note.id} noteTheme={settings.theme} />
          </div>
        )}

        {/* 未保存、被锁定、发生冲突或只读的页面不能触发人工采纳。用版本作为键撤销过期确认。 */}
        {!focusMode && !forceReadOnly && !isTrashed && !note.locked && !conflict && save === 'saved' &&
          note.parent_id && note.content === content && note.title === title &&
          (content.startsWith('# 架构决策草稿') || (content.startsWith('# 架构决策 · 已采纳') && content.includes('项目任务@'))) &&
          <DecisionApproval key={note.id + note.updated_at} note={note} pages={all} />}
        {!focusMode && children.length > 0 && (
          <section className="mt-10 border-t pt-4" style={{ borderColor: 'var(--np-line)' }}>
            <div className="mb-2 text-[11px] font-medium uppercase tracking-wide opacity-60">子页面</div>
            <div className="grid gap-1 sm:grid-cols-2">
              {children.map((c) => (
                <button key={c.id} type="button" onClick={() => openNote(c.id)} className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-[13px] hover:bg-[var(--np-soft)]">
                  {c.icon ? <span className="text-[15px]">{c.icon}</span> : <FileText className="h-4 w-4 text-muted" />}
                  <span className="truncate">{noteTitle(c)}</span>
                  {c.locked && <Lock className="h-3 w-3 shrink-0 text-muted-soft" aria-label="已加密" />}
                </button>
              ))}
            </div>
          </section>
        )}
        {!focusMode && !isTrashed && <Backlinks noteId={note.id} />}
      </div>
      </div>

      {!isTrashed && mode !== 'preview' && !forceReadOnly && <MobileEditorBar sheet={sheetRef} id={id} status={saveLabel} allowAI={!note.locked && !note.ai_exclude} />}
      {graphOpen && <GraphDialog notes={all} center={note.id} onClose={() => setGraphOpen(false)} />}
      {lockDialog && (
        <LockDialog
          note={{ ...note, title }}
          mode={lockDialog}
          descendantCount={descendantCount}
          onClose={() => setLockDialog(null)}
          onDone={(n) => {
            noteLockedRef.current = !!n.locked
            if (n.locked) void applyUnlocked(n)
            else {
              rememberSaved(n)
              setNote(n)
              setContent(n.content)
              setEpoch(value => value + 1)
            }
            onSaved(n)
          }}
        />
      )}
      {publishing && (
        <PublishDialog
          note={{ ...note, title }}
          onClose={() => setPublishing(false)}
          beforePublish={async () => {
            // Plugin blocks re-render their snapshots so the published card is current.
            await refreshPluginSnapshots()
            await new Promise((r) => setTimeout(r, 0))
            await flush()
            if (saving.current) await saving.current
          }}
        />
      )}
      {historyOpen && (
        <HistoryDrawer
          note={{ ...note, title }}
          currentContent={content}
          initialRevId={typeof historyOpen === 'string' ? historyOpen : undefined}
          onClose={() => setHistoryOpen(false)}
          allowRestore={!forceReadOnly && save==='saved' && !conflict && !isTrashed}
          onRestored={(updated) => {
            if (updated.id !== id) {
              // 恢复为新页后原编辑器仍属于原 id，禁止将副本文本错误写回原页。
              openNote(updated.id)
              return
            }
            rememberSaved(updated)
            setNote(updated)
            setTitle(updated.title)
            setContent(updated.content)
            setEpoch((e) => e + 1)
            onSaved(updated)
          }}
        />
      )}
      <Dialog open={sourceVoiceOpen} title="录制语音" onClose={() => setSourceVoiceOpen(false)}>
        <VoiceRecorderBox
          noteId={note.id}
          onCancel={() => setSourceVoiceOpen(false)}
          onUploaded={({ attachment, duration }) => {
            const snippet = audioBlockMarkdown({ src: attachment.url, name: attachment.name, size: attachment.size, duration })
            const at = sourceAreaRef.current?.selectionStart ?? content.length
            setContent((cur) => {
              const v = cur.slice(0, at) + (at > 0 && !cur.slice(0, at).endsWith('\n') ? '\n' : '') + snippet + '\n' + cur.slice(at)
              queue({ content: v })
              return v
            })
            setSourceVoiceOpen(false)
          }}
        />
      </Dialog>
      <Dialog open={infoOpen} title="页面信息" onClose={() => setInfoOpen(false)}>
        <dl className="space-y-2.5 text-[13px]">
          <div className="flex justify-between gap-2 border-b border-hairline-soft pb-2.5">
            <dt className="text-muted">创建时间</dt>
            <dd className="font-mono tabular-nums text-ink">{formatFullDateTime(note.created_at)}</dd>
          </div>
          <div className="flex justify-between gap-2 border-b border-hairline-soft pb-2.5">
            <dt className="text-muted">最后编辑</dt>
            <dd className="font-mono tabular-nums text-ink">{formatFullDateTime(note.updated_at)}</dd>
          </div>
          <div className="flex justify-between gap-2 border-b border-hairline-soft pb-2.5">
            <dt className="text-muted">字数（不含空白）</dt>
            <dd className="font-mono tabular-nums text-ink">{wordCount.toLocaleString()}</dd>
          </div>
          <div className="flex justify-between gap-2 border-b border-hairline-soft pb-2.5">
            <dt className="text-muted">直接子页面数</dt>
            <dd className="font-mono tabular-nums text-ink">{subpageCount}</dd>
          </div>
          <div className="flex justify-between gap-2">
            <dt className="text-muted">本机历史版本数</dt>
            <dd className="font-mono tabular-nums text-ink">{note.revision_count ?? 0}</dd>
          </div>
        </dl>
      </Dialog>

      <Dialog
        open={snapshotOpen}
        title="保存历史版本"
        description="手动保存的快照会永久保留在本机历史版本中，不受自动清理限制。"
        onClose={() => setSnapshotOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setSnapshotOpen(false)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={snapshotBusy} onClick={() => void saveManualSnapshot()} className="ui-btn ui-btn-primary">
              {snapshotBusy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存版本
            </button>
          </>
        }
      >
        <Field label="版本名称" hint="留空则默认命名为「手动保存」">
          <input
            autoFocus
            value={snapshotLabel}
            onChange={(e) => setSnapshotLabel(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && void saveManualSnapshot()}
            placeholder="例如：架构评审前定稿"
            className="ui-input"
          />
        </Field>
      </Dialog>
    </div>
    </AssetNoteContext.Provider>
  )
}
