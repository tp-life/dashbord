import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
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
import { ProseHtml } from './ProseHtml'
import { parseDiagramAttrs } from './diagram/DiagramBlock'
import { DiagramFigure } from './diagram/DiagramFigure'
import { appendTail, saveNote, saveNoteAndLeave, trackWrite, writesSettled, type SaveBase } from './save'
import { TagEditor, useTagCounts } from './tags'
import { Backlinks } from './noteLink'
import { GraphDialog } from './GraphView'
import { Outline } from './Outline'
import { PublishDialog } from './PublishDialog'
import { HistoryDrawer } from './HistoryDrawer'
import { handleSourceKeyDown, handleSourceUrlPaste, MOD_LABEL } from './shortcuts'
import { copyText } from './runtime'
import { getNotesIntegrations, withNotesEditorIntegrations } from './integrations'

const BlockEditor = lazy(withNotesEditorIntegrations(() => import('./BlockEditor')))
const CalendarCard = lazy(() => import('./rich').then((m) => ({ default: m.CalendarCard })))

type Mode = 'edit' | 'source' | 'preview'
type SaveState = 'saved' | 'pending' | 'saving' | 'error'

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

const MARKET_DIV_RE = /<div\b([^>]*\bdata-(?:market|plugin-block|warning|audio|file|collect|calendar|diagram)="[^"]+"[^>]*)>\s*<\/div>/g

function Preview({ md, noteId, noteTheme }: { md: string; noteId: string; noteTheme?: string }) {
  const parts = useMemo(() => {
    const html = renderMarkdown(md)
    const out: (
      | { kind: 'html'; html: string }
      | { kind: 'market'; ref: string; period?: string }
      | { kind: 'plugin'; target: string; ref: string; snapshot: string }
      | { kind: 'warning'; id: string }
      | { kind: 'audio'; attrs: AudioBlockAttrs }
      | { kind: 'file'; attrs: FileBlockAttrs }
      | { kind: 'collect'; id: string }
      | { kind: 'calendar'; view: 'week' | 'month' | 'upcoming' }
      | { kind: 'diagram'; attrs: { diagramId: string; title: string; height: number } }
    )[] = []
    let last = 0
    MARKET_DIV_RE.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = MARKET_DIV_RE.exec(html))) {
      if (m.index > last) out.push({ kind: 'html', html: html.slice(last, m.index) })
      const attrs = m[1]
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
      const collect = /\bdata-collect="([A-Za-z0-9_-]{8,64})"/.exec(attrs)
      if (collect) {
        out.push({ kind: 'collect', id: collect[1] })
        last = m.index + m[0].length
        continue
      }
      const cal = /\bdata-calendar="(week|month|upcoming)"/.exec(attrs)
      if (cal) {
        out.push({ kind: 'calendar', view: cal[1] as 'week' | 'month' | 'upcoming' })
        last = m.index + m[0].length
        continue
      }
      const warn = /\bdata-warning="([A-Za-z0-9_-]{8,64})"/.exec(attrs)
      if (warn) {
        out.push({ kind: 'warning', id: warn[1] })
        last = m.index + m[0].length
        continue
      }
      const plug = /\bdata-plugin-block="([^"]+)"/.exec(attrs)
      if (plug) {
        out.push({ kind: 'plugin', target: plug[1], ref: /\bdata-ref="([^"]*)"/.exec(attrs)?.[1] || '', snapshot: /\bdata-snapshot="([A-Za-z0-9_-]*)"/.exec(attrs)?.[1] || '' })
        last = m.index + m[0].length
        continue
      }
      const refM = /\bdata-market="([A-Za-z0-9:._-]{3,64})"/.exec(attrs)
      const perM = /\bdata-period="(intraday|1m|5m|15m|1h|4h|1d|1w|1M)"/.exec(attrs)
      if (refM) out.push({ kind: 'market', ref: refM[1], period: perM?.[1] })
      last = m.index + m[0].length
    }
    if (last < html.length) out.push({ kind: 'html', html: html.slice(last) })
    return out
  }, [md])
  if (!md.trim()) return <div className="text-[14px] text-muted-soft">（空白页面）</div>
  const onLinkClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const a = (e.target as HTMLElement).closest('a')
    if (!a || a.hasAttribute('download')) return
    const href = a.getAttribute('href') || ''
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
        ) : p.kind === 'collect' ? (
          (() => {
            const CollectBlockCard = getNotesIntegrations().CollectBlockCard
            return CollectBlockCard ? (
              <Suspense key={i} fallback={<div className="ui-skeleton h-16" />}>
                <CollectBlockCard collectId={p.id} />
              </Suspense>
            ) : (
              <div key={i} className="ui-card px-3 py-2 text-[12px] text-muted">收藏引用：{p.id}</div>
            )
          })()
        ) : p.kind === 'calendar' ? (
          <div key={i} className="note-cal-block">
            <Suspense fallback={<div className="ui-skeleton h-20" />}>
              <CalendarCard view={p.view} noteId={noteId} />
            </Suspense>
          </div>
        ) : p.kind === 'warning' ? (
          (() => {
            const WarningBlockCard = getNotesIntegrations().WarningBlockCard
            return WarningBlockCard ? (
              <WarningBlockCard key={i} warningId={p.id} />
            ) : (
              <div key={i} className="ui-card px-3 py-2 text-[12px] text-muted">警示引用：{p.id}</div>
            )
          })()
        ) : p.kind === 'plugin' ? (
          (() => {
            const intg = getNotesIntegrations()
            const SnapshotCard = intg.SnapshotCard
            return SnapshotCard ? (
              <SnapshotCard key={i} target={p.target} refId={p.ref} snapshot={intg.decodeSnapshot?.(p.snapshot)} />
            ) : (
              <div key={i} className="ui-card px-3 py-2 text-[12px] text-muted">插件快照：{p.target}</div>
            )
          })()
        ) : (
          <div key={i} className="note-market-block">
            {(() => {
              const MarketCard = getNotesIntegrations().MarketCard
              return MarketCard ? (
                <Suspense fallback={<div className="ui-skeleton h-[280px]" />}>
                  <MarketCard refCode={p.ref} period={p.period} />
                </Suspense>
              ) : (
                <div className="ui-card px-3 py-2 text-[12px] text-muted">行情卡片：{p.ref}</div>
              )
            })()}
          </div>
        ),
      )}
    </div>
  )
}

function AutoTextarea({ value, onChange, className, placeholder, onEnter, readOnly }: { value: string; readOnly?: boolean; onChange: (v: string) => void; className: string; placeholder?: string; onEnter?: () => void }) {
  const ref = useRef<HTMLTextAreaElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.style.height = '0px'
    el.style.height = el.scrollHeight + 'px'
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
}

/** One notebook page: title, icon, block editor / Markdown source / preview, autosave, publish. */
export default function NotePage({ id, all, onSaved, onCreateChild, onDelete, onMove }: NotePageProps) {
  const { notify, confirm } = useShell()
  const { enabled: featureEnabled } = useFeatures()
  const { settings, open: openSettings } = useNoteSettings()
  const [graphOpen, setGraphOpen] = useState(false)
  const [cardsOpen, setCardsOpen] = useState(false)
  const [cardsText, setCardsText] = useState('')
  useCodeTheme(settings.code_theme)
  const tagCounts = useTagCounts(all)
  const [note, setNote] = useState<Note | null>(null)
  const [loadErr, setLoadErr] = useState('')
  const [content, setContent] = useState('')
  const [title, setTitle] = useState('')
  const [mode, setModeState] = useState<Mode>(readMode)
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
  const conflictRef = useRef<Note | null>(null)
  const setConflict = useCallback((n: Note | null) => {
    conflictRef.current = n
    setConflictState(n)
  }, [])
  const [resolving, setResolving] = useState(false)
  const modeRef = useRef(mode)
  modeRef.current = mode
  const contentRef = useRef(content)
  contentRef.current = content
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

  const rememberSaved = useCallback((n: Note) => {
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
    if (!Object.keys(patch).length || conflictRef.current) return
    pending.current = {}
    const noteId = pendingFor.current
    setSave('saving')
    const run = (async () => {
      try {
        const prevSent = lastSent.current
        if (patch.content !== undefined) lastSent.current = patch.content
        const r = await trackWrite(noteId, saveNote(noteId, patch, base.current, [prevSent]))
        if (r.kind !== 'saved') {
          pending.current = { ...patch, ...pending.current }
          pendingFor.current = noteId
          if (!alive.current) {
            // The page was left while this request was running: nobody to ask any more.
            const rest = pending.current
            pending.current = {}
            onSaved(await trackWrite(noteId, saveNoteAndLeave(noteId, rest, base.current, [prevSent])))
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
          setConflict(r.server)
          setSave('error')
          return
        }
        const n = r.note
        if (idRef.current === noteId) {
          rememberSaved(n)
          setNote((cur) => (cur ? { ...cur, ...n } : n))
          setSave(Object.keys(pending.current).length ? 'pending' : 'saved')
        }
        onSaved(n)
      } catch (e: any) {
        if (idRef.current === noteId) {
          pendingFor.current = noteId
          pending.current = { ...patch, ...pending.current }
        }
        if (isLockedError(e) && idRef.current === noteId) {
          // The unlock session ended: keep the edits and send them after unlocking again.
          setSave('pending')
          setNote((cur) => (cur ? { ...cur, unlocked: false } : cur))
          notify('笔记已重新锁定，解锁后会继续保存未保存的修改', true)
          return
        }
        if (idRef.current === noteId) setSave('error')
        notify('笔记保存失败：' + e.message, true)
      }
    })()
    saving.current = run
    await run
    saving.current = null
  }, [notify, onSaved, rememberSaved, setConflict])

  const queueRef = useRef<(p: NotePatch, delay?: number) => void>(() => {})
  const queue = useCallback(
    (p: NotePatch, delay = SAVE_DELAY) => {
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
      if (savedFields.current.id === idRef.current) {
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
        setSave('saved')
        return
      }
      if (conflictRef.current) return // kept in `pending` until the user picks a version
      setSave('pending')
      clearTimeout(timer.current)
      timer.current = setTimeout(() => void flush(), delay)
    },
    [flush, notify, onSaved],
  )
  queueRef.current = queue

  /**
   * Ends a conflict. Either way the page's text is written first (the server keeps the version it
   * replaces in the history); 采用对方的 then restores that version, leaving ours in the history.
   */
  const resolveConflict = useCallback(
    async (pick: 'mine' | 'theirs') => {
      const noteId = idRef.current
      if (!conflictRef.current) return
      setResolving(true)
      const patch = pending.current
      pending.current = {}
      try {
        const mine = await notesApi.update(noteId, { ...patch, base_updated_at: base.current?.updated_at, on_conflict: 'snapshot' })
        const n = pick === 'theirs' && mine.conflict_revision_id ? await revisionsApi.restore(noteId, mine.conflict_revision_id) : mine
        if (idRef.current !== noteId) return
        rememberSaved(n)
        setConflict(null)
        setNote((cur) => (cur ? { ...cur, ...n } : n))
        if (pick === 'theirs') {
          pending.current = {}
          setTitle(n.title)
          setContent(n.content)
          setEpoch((e) => e + 1)
        }
        setSave(Object.keys(pending.current).length ? 'pending' : 'saved')
        onSaved(n)
        notify(pick === 'mine' ? '已保留你的版本，对方的版本在「历史版本」里' : '已采用对方的版本，你的版本在「历史版本」里')
        void flush()
      } catch (e: any) {
        pending.current = { ...patch, ...pending.current }
        if (isLockedError(e)) setNote((cur) => (cur ? { ...cur, unlocked: false } : cur))
        notify('处理冲突失败：' + e.message, true)
      } finally {
        setResolving(false)
      }
    },
    [flush, notify, onSaved, rememberSaved, setConflict],
  )

  /** A locked note was unlocked: show it, keeping edits that could not be saved meanwhile. */
  const applyUnlocked = useCallback(
    (n: Note) => {
      const pend = pendingFor.current === n.id ? pending.current : {}
      // Unsaved edits stay based on the version they were made on, so changes made meanwhile are noticed.
      if (!Object.keys(pend).length || !base.current) rememberSaved(n)
      setNote({ ...n, unlocked: true })
      if (pend.content === undefined) {
        setContent(n.content)
        setEpoch((e) => e + 1)
      }
      if (pend.title === undefined) setTitle(n.title)
      if (Object.keys(pend).length) void flush()
    },
    [flush, rememberSaved],
  )

  /** Locks the page now (idle timeout or the lock button): pending edits are saved first. */
  const lockNow = useCallback(async () => {
    const noteId = idRef.current
    if (conflictRef.current) await resolveConflict('mine')
    await flush()
    await lockApi.relock(noteId).catch(() => {})
    if (idRef.current !== noteId || Object.keys(pending.current).length) return
    setNote((cur) => (cur ? { ...cur, unlocked: false, content: '' } : cur))
    setContent('')
    setEpoch((e) => e + 1)
  }, [flush, resolveConflict])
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
        (n) => {
          if (cancelled || !n) return
          rememberSaved(n)
          setNote(n)
          setContent(n.content)
          setTitle(n.title)
          setSave('saved')
          setEpoch((e) => e + 1)
        },
        (e) => !cancelled && setLoadErr(e.message),
      )
    return () => {
      cancelled = true
      // Send the previous page's edits now, addressed to that page, tracked in saving.current so a
      // quick switch back waits for the write to commit before reading.
      clearTimeout(timer.current)
      const patch = pending.current
      const forId = pendingFor.current
      pending.current = {}
      if (Object.keys(patch).length) {
        const after = saving.current || Promise.resolve()
        const run = trackWrite(
          forId,
          after
            .then(() => saveNoteAndLeave(forId, patch, base.current, [lastSent.current]))
            .then(onSaved, (e) => notify('笔记保存失败：' + e.message, true)),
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
      if (!Object.keys(pending.current).length) return
      if (pending.current.content !== undefined) lastSent.current = pending.current.content
      // Nobody can be asked while the page closes: a newer version goes to the history.
      const body = JSON.stringify({ ...pending.current, base_updated_at: base.current?.updated_at, on_conflict: 'snapshot' })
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
    if (Object.keys(pending.current).length || saving.current) return
    const reqId = idRef.current
    notesApi.get(reqId).then(
      (n) => {
        if (reqId !== idRef.current || n.id !== idRef.current || n.updated_at === lastSaved.current || Object.keys(pending.current).length) return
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
  const saveLabel = save === 'saving' ? '保存中…' : save === 'pending' ? '未保存' : save === 'error' ? '保存失败' : `最后编辑 ${fmtAgo(note.updated_at)}`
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
    <div className="pb-10">
      {/* page toolbar: cancels the scroll area's top padding so it sticks flush to the top */}
      <div className="sticky -top-4 z-20 -mx-2 mb-4 flex flex-wrap items-center gap-x-2 gap-y-1.5 bg-page px-2 py-2 sm:-top-8">
        <nav className="flex min-w-[120px] flex-1 items-center gap-1 text-[12px] text-muted" aria-label="页面路径">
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
          <span
            title={dateTip}
            className={`ml-3 hidden shrink-0 sm:inline ${save === 'error' ? 'text-tone-error' : 'text-muted-soft'}`}
            aria-live="polite"
          >
            创建于 {formatLocalDateTime(note.created_at)} · {saveLabel}
          </span>
        </nav>
        <div role="tablist" aria-label="编辑模式" className="inline-flex h-8 items-center rounded-md border border-hairline bg-surface-sunken p-0.5">
          {(
            [
              ['edit', '编辑', PenLine],
              ['source', 'Markdown', Columns2],
              ['preview', '预览', Eye],
            ] as const
          ).map(([m, label, Icon]) => (
            <button
              key={m}
              type="button"
              role="tab"
              aria-selected={mode === m}
              onClick={() => setMode(m)}
              className={`inline-flex h-full items-center gap-1 rounded-[5px] px-2.5 text-[12px] ${mode === m ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
            >
              <Icon className="h-3.5 w-3.5" />
              {label}
            </button>
          ))}
        </div>
        {!isTrashed && (
          <SlotActionBar
            slot="notes.toolbar.actions"
            payload={{ noteId: note.id, title, locked: note.locked }}
          />
        )}
        {!isTrashed && <button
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
                  { label: '修改密码', icon: KeyRound, separator: true, onClick: () => setLockDialog('change') },
                  { label: '移除密码', icon: LockOpen, onClick: () => setLockDialog('remove') },
                ]
              : [{ label: '设置密码（加密）', icon: Lock, separator: true, onClick: () => void flush().then(() => setLockDialog('set')) }]),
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
            ...(featureEnabled('practice')
              ? [
                  {
                    label: '生成知识卡片',
                    icon: Layers,
                    onClick: () => {
                      const sel = window.getSelection()?.toString().trim()
                      setCardsText(sel && sel.length > 10 ? sel : content)
                      setCardsOpen(true)
                    },
                  },
                ]
              : []),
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

      {conflict && (
        <div className="sticky top-8 z-20 mx-auto mb-4 max-w-[860px]">
          <Notice
            tone="warn"
            icon={AlertTriangle}
            action={
              <div className="flex items-center gap-1.5">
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
                      const updated = await revisionsApi.restore(note.id, note.large_change!.revision_id)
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
      {mode !== 'source' && <Outline frame={frameRef} sheet={sheetRef} rev={`${epoch}:${mode}`} />}
      <div
        ref={sheetRef}
        data-theme={settings.theme}
        className={`note-sheet mx-auto rounded-xl border px-4 py-5 shadow-xs sm:px-12 sm:py-10 ${mode === 'source' ? 'max-w-none' : settings.width === 'wide' ? 'max-w-[1120px]' : 'max-w-[860px]'}`}
      >
        {/* icon + title */}
        <div className={mode === 'source' ? 'mx-auto max-w-[820px]' : ''}>
          <div className="group relative mb-2">
            {isTrashed ? (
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
            readOnly={isTrashed}
            placeholder="无标题"
            onChange={(v) => {
              setTitle(v)
              queue({ title: v })
            }}
            onEnter={() => (document.querySelector('.note-editor .ProseMirror') as HTMLElement | null)?.focus()}
            className="note-title mb-2 text-[24px] font-bold leading-tight tracking-[-0.015em] sm:text-[32px]"
          />
          <TagEditor
            tags={note.tags || []}
            known={tagCounts}
            locked={note.locked}
            readOnly={isTrashed}
            onChange={(tags) => {
              setNote({ ...note, tags })
              queue({ tags }, 0)
            }}
          />
        </div>

        {isTrashed ? (
          <Preview md={content} noteId={note.id} noteTheme={settings.theme} />
        ) : mode === 'edit' && (
          <Suspense fallback={<div className="ui-skeleton h-32" />}>
            <BlockEditor
              key={`${note.id}:${epoch}`}
              docKey={`${note.id}:${epoch}`}
              noteId={note.id}
              locked={note.locked}
              noteTitle={title}
              appendRef={editorAppend}
              onGenerateCards={
                featureEnabled('practice')
                  ? (text) => {
                      setCardsText(text)
                      setCardsOpen(true)
                    }
                  : undefined
              }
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
        {!isTrashed && mode === 'source' && (
          <div className="grid min-h-[60vh] gap-4 lg:grid-cols-2">
            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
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
                            ? uploadImage(f).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                            : uploadAttachment(f, { filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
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
                        ? uploadImage(f).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                        : uploadAttachment(f, { filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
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
                        ? uploadImage(f).then((url) => `![${f.name.replace(/\.[^.]+$/, '')}](${url})`)
                        : uploadAttachment(f, { filename: f.name, kind: isAudioFile(f) ? 'audio' : 'file' }).then((att) =>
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
            <div className="note-preview-card overflow-auto px-6 py-5">
              <div className="mb-3 text-[11px] opacity-50">实时预览</div>
              <Preview md={content} noteId={note.id} noteTheme={settings.theme} />
            </div>
          </div>
        )}
        {!isTrashed && mode === 'preview' && <Preview md={content} noteId={note.id} noteTheme={settings.theme} />}

        {children.length > 0 && (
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
        {!isTrashed && <Backlinks noteId={note.id} />}
      </div>
      </div>

      {graphOpen && <GraphDialog notes={all} center={note.id} onClose={() => setGraphOpen(false)} />}
      {lockDialog && (
        <LockDialog
          note={{ ...note, title }}
          mode={lockDialog}
          descendantCount={descendantCount}
          onClose={() => setLockDialog(null)}
          onDone={(n) => {
            setNote((cur) => (cur ? { ...cur, locked: n.locked, unlocked: n.locked, updated_at: n.updated_at } : cur))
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
            await getNotesIntegrations().refreshPluginSnapshots?.()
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
          onRestored={(updated) => {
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
      {cardsOpen && (() => {
        const GenerateCardsModal = getNotesIntegrations().GenerateCardsModal
        if (!GenerateCardsModal) return null
        return (
          <GenerateCardsModal
            open
            onClose={() => setCardsOpen(false)}
            title={title || noteTitle(note)}
            text={cardsText || content}
            sourceKind="note"
            sourceId={note.id}
          />
        )
      })()}
    </div>
  )
}
