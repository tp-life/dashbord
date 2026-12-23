import { Suspense, useEffect, useMemo, useRef, useState, type ReactNode, type MutableRefObject } from 'react'
import { EditorContent, useEditor, useEditorState, type Editor } from '@tiptap/react'
import { BubbleMenu } from '@tiptap/react/menus'
import StarterKit from '@tiptap/starter-kit'
import { TaskItem, TaskList } from '@tiptap/extension-list'
import { Table, TableCell, TableHeader, TableRow } from '@tiptap/extension-table'
import Image from '@tiptap/extension-image'
import { Placeholder } from '@tiptap/extensions'
import { Markdown } from '@tiptap/markdown'
import CodeBlockLowlight from '@tiptap/extension-code-block-lowlight'
import { ReactNodeViewRenderer } from '@tiptap/react'
import type { EditorView } from '@tiptap/pm/view'
import { useShell } from './runtime'
import { useLiveEvent } from './runtime'
import { uploadAttachment, uploadImage } from './api'
import { isAudioFile, isImageFile, pickFiles } from './attachments'
import { AudioBlock, FileBlock, VoiceRecorderPanel } from './attachmentNodes'
import { CodeBlockView } from './CodeBlockView'
import { lowlight } from './highlight'
import type { Range } from '@tiptap/core'
import {
  Bold,
  BookmarkPlus,
  Copy,
  CalendarClock,
  CalendarDays,
  CalendarPlus,
  Check,
  Code,
  Heading1,
  Heading2,
  Heading3,
  Italic,
  Link2,
  Loader2,
  Puzzle,
  RemoveFormatting,
  Sparkles,
  Strikethrough,
  Trash2,
  Underline,
  X,
  type LucideIcon,
} from 'lucide-react'
import { filterSlash, findAtMatch, findSlashMatch, SlashCommand, SlashMenu, slashItems, type SlashItem, type SlashState } from './slash'
import {
  BgColor,
  CalendarBlock,
  caretRect,
  DateChip,
  DatePickerPanel,
  dateText,
  EventChip,
  EventPickerPanel,
  getCachedUpcomingEvents,
  insertDate,
  insertEventChip,
  invalidateUpcomingEvents,
  loadUpcomingEvents,
  Floating,
  quickDates,
  TextColor,
} from './rich'
import { ColorButton, EditorToolbar, QuickColorStrip, ShortcutsPanel } from './Toolbar'
import { findNoteLinkMatch, followNoteLink, loadNoteIndex, noteLinkItems, refreshNoteIndex } from './noteLink'
import { hostOpenModal, useFeatures, useSlotSlashItems } from './runtime'
import type { NotesEditorMeta } from './contract'
import type { CommandInsertContext, SlashSlotContribution } from '@workbench/sdk'
import { getNotesIntegrations, type PluginRefPick } from './integrations'
import { BlockHandle } from './BlockHandle'
import { isSingleUrl, MOD_LABEL, NoteShortcuts } from './shortcuts'
import { repeatText, scheduleApi } from '@workbench-modules/schedule/api'
import { fmtDay, isPastDay, PAST_DAY_MSG } from '@workbench-modules/schedule/dates'
import { parseQuick } from '@workbench-modules/schedule/quickParse'
import { quickToInput, whenLabel } from '@workbench-modules/schedule/QuickAdd'
import { useNoteSettings } from './theme'
import { DiagramBlock, DiagramHostContext, ExcalidrawEditorModal, insertDiagramBlock, primeDiagramPreviewCache } from './diagram/DiagramBlock'
import { AiDiagramDialog } from './diagram/AiDiagramDialog'
import { isDarkThemeActive } from './diagram/palette'
import type { DiagramSeed, NoteDiagramDTO } from './diagram/types'


/*
 * Notion-like block editor over Markdown: the note is loaded from and saved as Markdown, so the
 * same text is what the source mode edits and what gets published.
 */

/** Collapses the runs of blank lines the serializer leaves between blocks (code fences untouched). */
export function tidyMarkdown(md: string): string {
  const out: string[] = []
  let fence = ''
  let blank = 0
  for (const line of md.split('\n')) {
    const m = /^\s*(`{3,}|~{3,})/.exec(line)
    if (fence) {
      out.push(line)
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length) fence = ''
      continue
    }
    if (m) fence = m[1]
    if (!line.trim()) {
      if (++blank > 1) continue
    } else blank = 0
    out.push(line)
  }
  const s = out.join('\n').replace(/^\n+/, '').replace(/\n*$/, '\n')
  return s.trim() ? s : ''
}

export interface BlockEditorProps {
  /** Initial Markdown; the editor is re-created when `docKey` changes. */
  markdown: string
  docKey: string
  onChange: (md: string) => void
  onNewSubPage?: () => Promise<{ id: string; title: string } | null>
  autoFocus?: boolean
  /** Current note (events created from the editor are linked to it). */
  noteId?: string
  /** True when the note is password-encrypted (blocks inserting plaintext warnings). */
  locked?: boolean
  /** Optional handler to generate candidate knowledge cards from selected text. */
  onGenerateCards?: (selectedText: string) => void
  /** Note title, used as the source label of excerpts saved to 收藏. */
  noteTitle?: string
  /** Receives a function adding Markdown at the end of the document without moving the caret. */
  appendRef?: MutableRefObject<((md: string) => void) | null>
}

function MenuBtn({ on, label, onClick, children }: { on?: boolean; label: string; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      aria-pressed={on}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={`flex h-7 min-w-7 items-center justify-center rounded px-1 ${on ? 'bg-primary-soft text-primary-ink' : 'text-body hover:bg-surface-strong'}`}
    >
      {children}
    </button>
  )
}

function FormatBar({
  editor,
  linking,
  setLinking,
  onTurnToEvent,
  onCollect,
  onAiDiagram,
}: {
  editor: Editor
  linking: string | null
  setLinking: (v: string | null) => void
  onTurnToEvent: () => void
  /** Saves the selection as a text excerpt in 收藏 (absent when the feature is off or the note is locked). */
  onCollect?: () => void
  onAiDiagram?: () => void
}) {
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      bold: e.isActive('bold'),
      italic: e.isActive('italic'),
      strike: e.isActive('strike'),
      underline: e.isActive('underline'),
      code: e.isActive('code'),
      link: e.isActive('link'),
      h1: e.isActive('heading', { level: 1 }),
      h2: e.isActive('heading', { level: 2 }),
      h3: e.isActive('heading', { level: 3 }),
      href: (e.getAttributes('link').href as string) || '',
    }),
  })
  const applyLink = () => {
    const url = (linking || '').trim()
    if (!url) editor.chain().focus().extendMarkRange('link').unsetLink().run()
    else
      editor
        .chain()
        .focus()
        .extendMarkRange('link')
        .setLink({
          href: /^(https?:|mailto:|#|\/)/.test(url) ? url : 'https://' + url,
        })
        .run()
    setLinking(null)
  }
  return (
    <BubbleMenu
      editor={editor}
      shouldShow={({ editor: e, state }) =>
        (linking !== null || !state.selection.empty) &&
        !e.isActive('codeBlock') &&
        !e.isActive('image') &&
        !e.isActive('audioBlock') &&
        !e.isActive('fileBlock') &&
        !e.isActive('diagramBlock') &&
        !e.isActive('calendarBlock') &&
        !e.isActive('marketBlock') &&
        !e.isActive('dateChip') &&
        !e.isActive('eventChip')
      }
      className="flex flex-wrap items-center gap-0.5 rounded-lg border border-hairline bg-canvas p-1 shadow-lg"
    >
      {linking !== null ? (
        <form
          className="flex items-center gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            applyLink()
          }}
        >
          <input
            autoFocus
            value={linking}
            onChange={(e) => setLinking(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault()
                setLinking(null)
                editor.commands.focus()
              }
            }}
            placeholder="粘贴链接，留空移除"
            className="ui-input ui-input-sm h-7 w-56"
          />
          <MenuBtn label="确定" onClick={applyLink}>
            <Check className="h-3.5 w-3.5" />
          </MenuBtn>
          {st.link && (
            <MenuBtn
              label="移除链接"
              onClick={() => {
                editor.chain().focus().extendMarkRange('link').unsetLink().run()
                setLinking(null)
              }}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </MenuBtn>
          )}
          <MenuBtn label="取消" onClick={() => setLinking(null)}>
            <X className="h-3.5 w-3.5" />
          </MenuBtn>
        </form>
      ) : (
        <>
          <MenuBtn on={st.h1} label="标题 1" onClick={() => editor.chain().focus().toggleHeading({ level: 1 }).run()}>
            <Heading1 className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.h2} label="标题 2" onClick={() => editor.chain().focus().toggleHeading({ level: 2 }).run()}>
            <Heading2 className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.h3} label="标题 3" onClick={() => editor.chain().focus().toggleHeading({ level: 3 }).run()}>
            <Heading3 className="h-3.5 w-3.5" />
          </MenuBtn>
          <span className="mx-0.5 h-4 w-px bg-hairline" />
          <MenuBtn on={st.bold} label={`加粗 (${MOD_LABEL}+B)`} onClick={() => editor.chain().focus().toggleBold().run()}>
            <Bold className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.italic} label={`斜体 (${MOD_LABEL}+I)`} onClick={() => editor.chain().focus().toggleItalic().run()}>
            <Italic className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.underline} label={`下划线 (${MOD_LABEL}+U)`} onClick={() => editor.chain().focus().toggleUnderline().run()}>
            <Underline className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.strike} label={`删除线 (${MOD_LABEL}+Shift+S)`} onClick={() => editor.chain().focus().toggleStrike().run()}>
            <Strikethrough className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.code} label={`行内代码 (${MOD_LABEL}+E)`} onClick={() => editor.chain().focus().toggleCode().run()}>
            <Code className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.link} label={`链接 (${MOD_LABEL}+K)`} onClick={() => setLinking(st.href)}>
            <Link2 className="h-3.5 w-3.5" />
          </MenuBtn>
          <span className="mx-0.5 h-4 w-px bg-hairline" />
          <QuickColorStrip editor={editor} compact />
          <ColorButton editor={editor} />
          <MenuBtn label={`清除格式 (${MOD_LABEL}+\\)`} onClick={() => editor.chain().focus().unsetAllMarks().run()}>
            <RemoveFormatting className="h-3.5 w-3.5" />
          </MenuBtn>
          <span className="mx-0.5 h-4 w-px bg-hairline" />
          <MenuBtn label={`转为日程 (${MOD_LABEL}+Shift+E)`} onClick={onTurnToEvent}>
            <CalendarPlus className="h-3.5 w-3.5 text-primary" />
          </MenuBtn>
          {onCollect && (
            <MenuBtn label="收藏为摘抄" onClick={onCollect}>
              <BookmarkPlus className="h-3.5 w-3.5 text-tone-warn" />
            </MenuBtn>
          )}
          {onAiDiagram && (
            <MenuBtn label="AI 生成图表" onClick={onAiDiagram}>
              <Sparkles className="h-3.5 w-3.5 text-primary" />
            </MenuBtn>
          )}
        </>
      )}
    </BubbleMenu>
  )
}

/** Minimal context menu for a text selection (closes on outside click, Escape or scroll). */
function SelectionContextMenu({ x, y, items, onClose }: { x: number; y: number; items: { label: string; icon: any; run: () => void }[]; onClose: () => void }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const down = (e: MouseEvent) => !ref.current?.contains(e.target as Node) && onClose()
    const key = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    window.addEventListener('mousedown', down, true)
    window.addEventListener('keydown', key, true)
    window.addEventListener('scroll', onClose, true)
    return () => {
      window.removeEventListener('mousedown', down, true)
      window.removeEventListener('keydown', key, true)
      window.removeEventListener('scroll', onClose, true)
    }
  }, [onClose])
  const left = Math.min(x, window.innerWidth - 180)
  const top = Math.min(y, window.innerHeight - items.length * 34 - 12)
  return (
    <div ref={ref} role="menu" style={{ left, top }} className="fixed z-[70] min-w-[160px] rounded-lg border border-hairline bg-canvas p-1 shadow-xl">
      {items.map((it) => (
        <button
          key={it.label}
          type="button"
          role="menuitem"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            onClose()
            it.run()
          }}
          className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-[13px] text-body hover:bg-surface-strong"
        >
          <it.icon className="h-3.5 w-3.5 text-muted" />
          {it.label}
        </button>
      ))}
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted-soft">Shift+右键打开浏览器菜单</div>
    </div>
  )
}

const CodeBlock = CodeBlockLowlight.extend({
  addNodeView() {
    return ReactNodeViewRenderer(CodeBlockView)
  },
}).configure({
  lowlight,
  defaultLanguage: null,
  HTMLAttributes: { class: 'hljs' },
})

/** Image files carried by a paste or drop. */
function imageFiles(list?: FileList | null): File[] {
  return Array.from(list || []).filter((f) => f.type.startsWith('image/'))
}

/** Picks image files with the system file dialog. */
export function pickImages(): Promise<File[]> {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.accept = 'image/png,image/jpeg,image/gif,image/webp'
    input.multiple = true
    input.onchange = () => resolve(imageFiles(input.files))
    input.click()
  })
}

/** Unified "@" menu: create schedule from natural language, insert date, or pick an upcoming event. */
function atMenuItems(
  query: string,
  opts: {
    noteId: () => string
    notify: (msg: string, err?: boolean) => void
    pickDate: (e: Editor, r: Range) => void
    pickEvent: (e: Editor, r: Range, initialText: string) => void
  },
): SlashItem[] {
  const raw = query.trim()
  const q = raw.toLowerCase()
  const items: SlashItem[] = []

  // 1. Direct natural-language event creation (e.g. "@明天 15:00 评审会")
  if (raw) {
    const parsed = parseQuick(raw)
    if (parsed && parsed.title && parsed.matched.length > 0) {
      const past = isPastDay(parsed.start)
      items.push({
        id: 'at-create-event',
        group: '一键创建日程',
        title: `创建日程：${parsed.title}`,
        hint: past
          ? PAST_DAY_MSG
          : `${whenLabel(parsed.start, parsed.end, parsed.allDay)}${parsed.repeat !== 'none' ? ' · ' + repeatText({ repeat: parsed.repeat, repeat_interval: parsed.repeatInterval, repeat_days: parsed.repeatDays }) : ''}`,
        badge: past ? undefined : '回车创建',
        icon: CalendarPlus,
        keywords: '',
        run: (e, r) => {
          if (past) {
            opts.notify(PAST_DAY_MSG, true)
            return
          }
          e.chain().focus().deleteRange(r).run()
          const insertPos = Math.min(r.from, e.state.doc.content.size)
          scheduleApi
            .create({ ...quickToInput(parsed), note_id: opts.noteId() })
            .then((ev) => {
              invalidateUpcomingEvents()
              const safePos = Math.min(insertPos, e.state.doc.content.size)
              insertEventChip(e, ev, { from: safePos, to: safePos })
              opts.notify(`已创建日程：${ev.title}`)
            })
            .catch((err) => opts.notify('创建日程失败：' + err.message, true))
        },
      })
    }
  }

  // 2. Quick & parsed dates
  const seenDate = new Set<string>()
  const addDate = (title: string, d: Date) => {
    const k = d.toDateString()
    if (seenDate.has(k)) return
    seenDate.add(k)
    items.push({
      id: 'd-' + k,
      group: '插入日期',
      title,
      hint: dateText(d),
      icon: CalendarDays,
      keywords: '',
      run: (e, r) => insertDate(e, d, r),
    })
  }
  if (raw) {
    // Check pure date phrase (e.g. "12月10日", "下周三") via sentinel title.
    const dateOnly = parseQuick(raw + ' _')
    if (dateOnly && dateOnly.matched.length > 0 && dateOnly.title === '_') {
      addDate(fmtDay(dateOnly.start), dateOnly.start)
    }
  }
  for (const d of quickDates()) {
    if (!q || d.label.includes(q) || d.keys.includes(q)) addDate(d.label, d.date)
  }

  // 3. Matching upcoming schedule events
  const upcoming = getCachedUpcomingEvents()
  const seenEv = new Set<string>()
  const matchedEvs = upcoming
    .filter((o) => !seenEv.has(o.id) && seenEv.add(o.id) && (!q || o.title.toLowerCase().includes(q)))
    .slice(0, q ? 4 : 3)
  for (const o of matchedEvs) {
    items.push({
      id: 'ev-' + o.id,
      group: '已有日程',
      title: o.title,
      hint: whenLabel(new Date(o.start), new Date(o.end), o.all_day),
      icon: CalendarClock,
      keywords: '',
      run: (e, r) => insertEventChip(e, o, r),
    })
  }

  // 4. Fallback panels
  if (!q || '新建日程 查找日程 event schedule rc 日程'.includes(q) || items.length === 0) {
    items.push({
      id: 'at-open-event',
      group: '更多',
      title: raw ? `打开日程面板「${raw}」…` : '新建或查找日程…',
      hint: '支持自然语言解析与全部日程搜索',
      icon: CalendarClock,
      keywords: '',
      run: (e, r) => opts.pickEvent(e, r, raw),
    })
  }
  if (!q || '选择日期 xzrq date pick'.includes(q)) {
    items.push({
      id: 'at-pick-date',
      group: '更多',
      title: '选择日期…',
      hint: '打开月历选择任意日期',
      icon: CalendarDays,
      keywords: '',
      run: opts.pickDate,
    })
  }

  return items
}

/** A contributed slash command as a notes slash item: `run` gets the editor's insert context. */
function slotSlashItem(c: SlashSlotContribution, meta: NotesEditorMeta, setPicker: (p: Picker | null) => void): SlashItem {
  return {
    id: `slot:${c.contributorId}:${c.id}`,
    title: c.title,
    hint: c.hint || '',
    icon: typeof c.icon === 'function' ? (c.icon as LucideIcon) : Puzzle,
    keywords: c.keywords || c.title,
    group: c.group || '媒体与引用',
    badge: c.badge,
    run: (editor, range) => {
      editor.chain().focus().deleteRange(range).run()
      const rect = caretRect(editor)
      const insertCtx: CommandInsertContext = {
        insertMarkdown: (md) => {
          editor.chain().focus().insertContent(md + '\n\n', { contentType: 'markdown' }).run()
        },
        insertBlock: (blockType, attrs) => {
          editor.chain().focus().insertContent({ type: blockType, attrs }).run()
        },
        openPopover: (render) => setPicker({ kind: 'slot', rect, render }),
        openModal: (render, opts) => {
          hostOpenModal({ title: opts?.title || c.title, width: opts?.width, render })
        },
        rect,
        meta: { ...meta },
      }
      void Promise.resolve(c.run(insertCtx, undefined as any)).catch(() => {})
    },
  }
}

/** Anchors a contributed popover at the caret (a centered panel when there is none). */
function SlotPopover({ rect, onClose, children }: { rect: DOMRect | null; onClose: () => void; children: ReactNode }) {
  const at = rect || new DOMRect(window.innerWidth / 2 - 190, window.innerHeight / 3, 0, 0)
  return (
    <Floating rect={at} onClose={onClose} width={380}>
      {children}
    </Floating>
  )
}

type Picker =
  | { kind: 'date' | 'market' | 'voice'; rect: DOMRect }
  | { kind: 'event'; rect: DOMRect; initialText?: string; replaceRange?: Range; heading?: string }
  | { kind: 'slot'; rect: DOMRect | null; render: (props: { rect: DOMRect | null; close: () => void }) => ReactNode }
  | { kind: 'plugin'; rect: DOMRect; pick: PluginRefPick }
  | { kind: 'collect'; rect: DOMRect }

function extractWarningIds(ed: Editor): Set<string> {
  const ids = new Set<string>()
  ed.state.doc.descendants((node) => {
    if (node.type.name === 'warningBlock' && node.attrs.warningId) {
      ids.add(String(node.attrs.warningId))
    }
  })
  return ids
}

export default function BlockEditor({ markdown, docKey, onChange, onNewSubPage, autoFocus, noteId = '', locked = false, onGenerateCards, noteTitle = '', appendRef }: BlockEditorProps) {
  const { notify } = useShell()
  const { settings: noteSettings } = useNoteSettings()
  const containerRef = useRef<HTMLDivElement | null>(null)
  const [picker, setPicker] = useState<Picker | null>(null)
  const [newDiagramModal, setNewDiagramModal] = useState<{
    title?: string
    seed?: DiagramSeed | null
    /** Set after the first save: the block is in the note, later saves only update the diagram. */
    placed?: boolean
    replaceMermaid?: () => void
    insertAfterMermaid?: (dto: NoteDiagramDTO) => void
  } | null>(null)
  const [aiDiagramModal, setAiDiagramModal] = useState<{ contextText?: string } | null>(null)
  const [warningModal, setWarningModal] = useState<{ defaultText: string } | null>(null)
  const [removedWarningId, setRemovedWarningId] = useState<string | null>(null)
  const prevWarningIdsRef = useRef<Set<string> | null>(null)
  const lockedRef = useRef(locked)
  lockedRef.current = locked
  const collectOn = useFeatures().enabled('collect')
  const assetsOn = useFeatures().enabled('assets')
  const [assetPickerOpen, setAssetPickerOpen] = useState(false)
  const [ctxMenu, setCtxMenu] = useState<{ x: number; y: number } | null>(null)
  const collectOnRef = useRef(collectOn)
  collectOnRef.current = collectOn
  const assetsOnRef = useRef(assetsOn)
  assetsOnRef.current = assetsOn
  const genCardsRef = useRef(onGenerateCards)
  genCardsRef.current = onGenerateCards
  const [shortcutsRect, setShortcutsRect] = useState<DOMRect | null>(null)
  const [linking, setLinking] = useState<string | null>(null)
  const [dateMenu, setDateMenu] = useState<SlashState | null>(null)
  const [linkMenu, setLinkMenu] = useState<SlashState | null>(null)
  const linkKeyHandler = useRef<((e: KeyboardEvent) => boolean) | null>(null)
  const dateKeyHandler = useRef<((e: KeyboardEvent) => boolean) | null>(null)
  const noteIdRef = useRef(noteId)
  noteIdRef.current = noteId
  const notifyRef = useRef(notify)
  notifyRef.current = notify
  const [uploading, setUploading] = useState(0)
  // Slash commands other modules contribute (notes.editor.slash, e.g. 阅读's article references).
  const slotMeta: NotesEditorMeta = { noteId, noteTitle, locked }
  const slotMetaRef = useRef(slotMeta)
  slotMetaRef.current = slotMeta
  const slotSlashRef = useRef<SlashSlotContribution[]>([])
  slotSlashRef.current = useSlotSlashItems('notes.editor.slash', slotMeta)

  // Warm upcoming events cache so the "@" menu can filter events synchronously.
  useEffect(() => {
    void loadUpcomingEvents()
    void loadNoteIndex()
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') {
      invalidateUpcomingEvents()
      void loadUpcomingEvents(true)
    }
    if (m.type === 'notes.changed') refreshNoteIndex()
  })

  /** Uploads dropped/pasted/picked files (images, audio, or general attachments) and inserts them. */
  const insertFiles = useRef<(view: EditorView, files: File[], pos?: number) => void>(() => {})
  insertFiles.current = (view, files, pos) => {
    for (const f of files) {
      setUploading((n) => n + 1)
      if (isImageFile(f)) {
        uploadImage(f)
          .then((url) => {
            const { schema, tr } = view.state
            const node = schema.nodes.image.create({
              src: url,
              alt: f.name.replace(/\.[^.]+$/, ''),
            })
            const at = pos ?? tr.selection.from
            view.dispatch(pos === undefined ? tr.replaceSelectionWith(node) : tr.insert(Math.min(at, tr.doc.content.size), node))
          })
          .catch((e) => notify('图片上传失败：' + e.message, true))
          .finally(() => setUploading((n) => n - 1))
      } else {
        const hint = isAudioFile(f) ? 'audio' : 'file'
        uploadAttachment(f, { filename: f.name, kind: hint })
          .then((att) => {
            const { schema, tr } = view.state
            const node =
              att.kind === 'image'
                ? schema.nodes.image.create({ src: att.url, alt: att.name.replace(/\.[^.]+$/, '') })
                : att.kind === 'audio'
                  ? schema.nodes.audioBlock.create({ src: att.url, name: att.name, size: att.size, duration: 0 })
                  : schema.nodes.fileBlock.create({ src: att.url, name: att.name, size: att.size, mime: att.mime })
            const at = pos ?? tr.selection.from
            view.dispatch(pos === undefined ? tr.replaceSelectionWith(node) : tr.insert(Math.min(at, tr.doc.content.size), node))
          })
          .catch((e) => notify('文件上传失败：' + e.message, true))
          .finally(() => setUploading((n) => n - 1))
      }
    }
  }
  const [slash, setSlash] = useState<SlashState | null>(null)
  const keyHandler = useRef<((e: KeyboardEvent) => boolean) | null>(null)
  const changeRef = useRef(onChange)
  changeRef.current = onChange
  const subPageRef = useRef(onNewSubPage)
  subPageRef.current = onNewSubPage

  const editorRef = useRef<Editor | null>(null)
  const lastEmittedRef = useRef<string>(tidyMarkdown(markdown))
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    lastEmittedRef.current = tidyMarkdown(markdown)
    return () => {
      mountedRef.current = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [docKey])

  const openEventFromSelection = useRef<() => void>(() => {})
  openEventFromSelection.current = () => {
    const e = editorRef.current
    if (!e) return
    const { from, to, empty } = e.state.selection
    const selectedText = empty ? '' : e.state.doc.textBetween(from, to, ' ').trim()
    setPicker({
      kind: 'event',
      rect: caretRect(e),
      initialText: selectedText,
      replaceRange: empty ? undefined : { from, to },
      heading: selectedText ? '选中文字转为日程（回车创建并替换原文）' : undefined,
    })
  }

  const openDateAtCaret = useRef<() => void>(() => {})
  openDateAtCaret.current = () => {
    const e = editorRef.current
    if (!e) return
    setPicker({ kind: 'date', rect: caretRect(e) })
  }

  const openLinkAction = useRef<(onlyIfSelectionOrLink: boolean) => boolean>(() => false)
  openLinkAction.current = (onlyIfSelectionOrLink) => {
    const e = editorRef.current
    if (!e) return false
    const hasSel = !e.state.selection.empty
    const inLink = e.isActive('link')
    if (!hasSel && !inLink) {
      if (onlyIfSelectionOrLink) return false // let global Cmd+K open command palette
      notify('先选中要加链接的文字')
      return true
    }
    if (inLink) e.chain().focus().extendMarkRange('link').run()
    setLinking((e.getAttributes('link').href as string) || '')
    return true
  }

  const toggleShortcutsAction = useRef<() => void>(() => {})
  toggleShortcutsAction.current = () => {
    setShortcutsRect((cur) => {
      if (cur) return null
      const e = editorRef.current
      return e ? caretRect(e) : new DOMRect(window.innerWidth / 2 - 190, 96, 1, 1)
    })
  }

  const editor = useEditor(
    {
      extensions: [
        StarterKit.configure({
          codeBlock: false,
          heading: { levels: [1, 2, 3, 4] },
          link: {
            openOnClick: false,
            autolink: true,
            defaultProtocol: 'https',
          },
        }),
        CodeBlock,
        TaskList,
        TaskItem.configure({ nested: true }),
        Table.configure({ resizable: false }),
        TableRow,
        TableHeader,
        TableCell,
        Image,
        AudioBlock,
        FileBlock,
        DiagramBlock,
        TextColor,
        BgColor,
        DateChip.configure({ noteId: () => noteIdRef.current }),
        EventChip,
        CalendarBlock.configure({ noteId: () => noteIdRef.current }),
        ...(getNotesIntegrations().extraExtensions?.() || []),
        NoteShortcuts.configure({
          openEvent: () => openEventFromSelection.current(),
          openDate: () => openDateAtCaret.current(),
          openLink: (onlyIfSelectionOrLink) => openLinkAction.current(onlyIfSelectionOrLink),
          toggleCheatsheet: () => toggleShortcutsAction.current(),
        }),
        Placeholder.configure({
          placeholder: ({ node }) => (node.type.name === 'heading' ? '标题' : '输入 / 插入块或模板，输入 @ 快速加日期/日程…'),
        }),
        Markdown,
        SlashCommand.extend({ name: 'dateMenu' }).configure({
          char: '@',
          key: 'dateMenu',
          prefixes: null,
          allowSpaces: true,
          trackRecent: false,
          findMatch: findAtMatch,
          onState: setDateMenu,
          onKey: (e: KeyboardEvent) => dateKeyHandler.current?.(e) ?? false,
          items: (q: string) =>
            atMenuItems(q, {
              noteId: () => noteIdRef.current,
              notify: (msg, err) => notifyRef.current(msg, err),
              pickDate: (e, r) => {
                e.chain().focus().deleteRange(r).run()
                setPicker({ kind: 'date', rect: caretRect(e) })
              },
              pickEvent: (e, r, initialText) => {
                e.chain().focus().deleteRange(r).run()
                setPicker({ kind: 'event', rect: caretRect(e), initialText })
              },
            }),
        }),
        SlashCommand.extend({ name: 'noteLinkMenu' }).configure({
          char: '[[',
          key: 'noteLinkMenu',
          prefixes: null,
          allowSpaces: true,
          trackRecent: false,
          findMatch: findNoteLinkMatch,
          onState: setLinkMenu,
          onKey: (e: KeyboardEvent) => linkKeyHandler.current?.(e) ?? false,
          items: (q: string) => noteLinkItems(q, { noteId: () => noteIdRef.current, notify: (msg, err) => notifyRef.current(msg, err) }),
        }),
        SlashCommand.configure({
          char: '/',
          key: 'slashCommand',
          prefixes: null,
          allowSpaces: false,
          trackRecent: true,
          findMatch: findSlashMatch,
          onState: setSlash,
          onKey: (e: KeyboardEvent) => keyHandler.current?.(e) ?? false,
          items: (q: string) =>
            filterSlash(
              slashItems({
                insertDate: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'date', rect: caretRect(e) })
                },
                insertEvent: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'event', rect: caretRect(e) })
                },
                insertMarket: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'market', rect: caretRect(e) })
                },
                insertCollect: collectOnRef.current
                  ? (e: Editor, r: Range) => {
                      e.chain().focus().deleteRange(r).run()
                      setPicker({ kind: 'collect', rect: caretRect(e) })
                    }
                  : undefined,
                insertAsset: assetsOnRef.current
                  ? (e: Editor, r: Range) => {
                      e.chain().focus().deleteRange(r).run()
                      setAssetPickerOpen(true)
                    }
                  : undefined,
                insertWarning: lockedRef.current
                  ? undefined
                  : (e: Editor, r: Range) => {
                      const sel = e.state.doc.textBetween(e.state.selection.from, e.state.selection.to, ' ').trim()
                      e.chain().focus().deleteRange(r).run()
                      setWarningModal({ defaultText: sel })
                    },
                generateCards: genCardsRef.current
                  ? (e: Editor, r: Range) => {
                      e.chain().focus().deleteRange(r).run()
                      const sel = e.state.doc.textBetween(e.state.selection.from, e.state.selection.to, ' ').trim()
                      genCardsRef.current?.(sel || tidyMarkdown(e.getMarkdown()))
                    }
                  : undefined,
                insertDiagram: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setNewDiagramModal({ title: '未命名图表', seed: null })
                },
                insertMermaid: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).setCodeBlock({ language: 'mermaid' }).run()
                },
                insertAiDiagram: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setAiDiagramModal({})
                },
                insertImage: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  pickImages().then((files) => files.length && insertFiles.current(e.view, files))
                },
                insertImageLink: (e: Editor, r: Range) => {
                  const url = window.prompt('图片地址（https://…）')
                  e.chain().focus().deleteRange(r).run()
                  if (url && /^https?:/.test(url.trim())) e.chain().focus().setImage({ src: url.trim() }).run()
                },
                insertVoice: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'voice', rect: caretRect(e) })
                },
                insertFile: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  pickFiles({ multiple: true }).then((files) => files.length && insertFiles.current(e.view, files))
                },
                linkNote: (e: Editor, r: Range) => e.chain().focus().deleteRange(r).insertContent('[[').run(),
                newSubPage: subPageRef.current
                  ? async (e: Editor, r: Range) => {
                      e.chain().focus().deleteRange(r).run()
                      const page = await subPageRef.current?.()
                      if (page)
                        e.chain()
                          .focus()
                          .insertContent({
                            type: 'paragraph',
                            content: [
                              {
                                type: 'text',
                                text: '📄 ' + page.title,
                                marks: [
                                  {
                                    type: 'link',
                                    attrs: { href: `#notes/${page.id}` },
                                  },
                                ],
                              },
                            ],
                          })
                          .run()
                    }
                  : undefined,
              }).concat(
                getNotesIntegrations().pluginSlashItems?.((e: Editor, r: Range, pick: PluginRefPick) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'plugin', rect: caretRect(e), pick })
                }) || [],
                slotSlashRef.current.map((c) => slotSlashItem(c, slotMetaRef.current, setPicker)),
              ),
              q,
            ),
        }),
      ],
      content: markdown,
      contentType: 'markdown',
      autofocus: autoFocus ? 'end' : false,
      editorProps: {
        attributes: { class: 'note-prose', spellcheck: 'false' },
        // Pasted files (images, audio, documents) upload to the configured note storage; pasting a URL over selected text applies a link.
        handlePaste: (view, event) => {
          const files = Array.from(event.clipboardData?.files || [])
          if (files.length) {
            event.preventDefault()
            insertFiles.current(view, files)
            return true
          }
          const { from, to, empty } = view.state.selection
          if (!empty) {
            const pasted = event.clipboardData?.getData('text/plain')?.trim() || ''
            if (isSingleUrl(pasted) && view.state.schema.marks.link) {
              event.preventDefault()
              const mark = view.state.schema.marks.link.create({ href: pasted })
              view.dispatch(view.state.tr.addMark(from, to, mark))
              return true
            }
          }
          return false
        },
        handleDrop: (view, event, _slice, moved) => {
          const files = Array.from(event.dataTransfer?.files || [])
          if (moved || !files.length) return false
          event.preventDefault()
          const pos = view.posAtCoords({
            left: event.clientX,
            top: event.clientY,
          })?.pos
          insertFiles.current(view, files, pos)
          return true
        },
        // Ctrl/⌘-click opens links (plain clicks place the caret, as in Notion).
        handleClick: (_view, _pos, event) => {
          const a = (event.target as HTMLElement | null)?.closest?.('a')
          if (!a) return false
          const href = a.getAttribute('href') || ''
          // Touch screens have no Ctrl/⌘: there a tap on a link to another note opens it.
          const touch = window.matchMedia('(pointer: coarse)').matches
          if (!(event.metaKey || event.ctrlKey) && !(touch && href.startsWith('#notes/'))) return false
          if (followNoteLink(href)) return true
          if (href.startsWith('#')) window.location.hash = href
          else window.open(href, '_blank', 'noopener')
          return true
        },
      },
      onCreate: ({ editor: e }) => {
        prevWarningIdsRef.current = extractWarningIds(e)
        // Lock the initial serialized Markdown baseline so opening a note never triggers
        // spurious autosaves or bumps updated_at when Tiptap normalizes formatting.
        lastEmittedRef.current = tidyMarkdown(e.getMarkdown())
      },
      onUpdate: ({ editor: e }) => {
        if (!mountedRef.current || e.isDestroyed) return
        const curIds = extractWarningIds(e)
        const prevIds = prevWarningIdsRef.current
        if (prevIds) {
          for (const id of prevIds) {
            if (!curIds.has(id)) {
              setRemovedWarningId(id)
            }
          }
          // If the removed warning ID reappeared (e.g. cut + paste move), dismiss the prompt!
          setRemovedWarningId((pending) => (pending && curIds.has(pending) ? null : pending))
        }
        prevWarningIdsRef.current = curIds
        const next = tidyMarkdown(e.getMarkdown())
        if (next === lastEmittedRef.current) return
        lastEmittedRef.current = next
        changeRef.current(next)
      },
    },
    [docKey],
  )
  editorRef.current = editor
  useEffect(() => {
    if (!appendRef || !editor) return
    const add = (md: string) => {
      editor.chain().setMeta('addToHistory', false).insertContentAt(editor.state.doc.content.size, md, { contentType: 'markdown', updateSelection: false }).run()
    }
    appendRef.current = add
    return () => {
      if (appendRef.current === add) appendRef.current = null
    }
  }, [editor, appendRef])

  useEffect(
    () => () => {
      setSlash(null)
      setDateMenu(null)
      setLinkMenu(null)
      setPicker(null)
      setShortcutsRect(null)
    },
    [docKey],
  )

  const diagramHost = useMemo(
    () => ({
      noteId,
      noteTheme: noteSettings.theme,
      onConvertMermaid: (code: string, replaceNode?: () => void, insertAfter?: (dto: NoteDiagramDTO) => void) => {
        void import('./diagram/converters').then(({ parseMermaidToIR }) => {
          const parsed = parseMermaidToIR(code)
          // Excalidraw's own converter draws sequence diagrams.
          const native = /^\s*(?:%%.*\n\s*)*sequenceDiagram\b/.test(code)
          if (!parsed.ok && !native) {
            notify(parsed.reason, true)
            return
          }
          setNewDiagramModal({
            title: (parsed.ok && parsed.ir.title) || 'Mermaid 转换画板',
            seed: parsed.ok ? { ir: parsed.ir } : { mermaid: code },
            replaceMermaid: replaceNode,
            insertAfterMermaid: insertAfter,
          })
        })
      },
    }),
    [noteId, noteSettings.theme, notify],
  )

  if (!editor) return null
  /** Saves the current selection to 收藏 as a text excerpt sourced from this note. */
  const collectSelection =
    collectOn && !locked && getNotesIntegrations().collectApi?.create
      ? () => {
          const { from, to } = editor.state.selection
          const text = editor.state.doc.textBetween(from, to, '\n').trim()
          if (!text) return
          const intg = getNotesIntegrations()
          intg.collectApi
            ?.create?.({ kind: 'text', content: text, source: noteId ? `note:${noteId}` : 'manual', source_label: noteTitle || '笔记', allow_dup: true })
            .then(
              (r: any) => notify('已收藏为摘抄', { onClick: () => intg.openCollectItem?.(r.item.id), actionLabel: '加标签/备注' }),
              (e: any) => notify(`收藏失败：${e.message}`, true),
            )
        }
      : undefined
  const aiDiagramFromSelection = () => {
    const { from, to } = editor.state.selection
    const text = editor.state.doc.textBetween(from, to, '\n').trim()
    setAiDiagramModal({ contextText: text })
  }
  return (
    <DiagramHostContext.Provider value={diagramHost}>
    <div
      ref={containerRef}
      className="note-editor"
      onContextMenu={(e) => {
        // Right-click on a text selection: small menu with 收藏为摘抄 (Shift+right-click keeps the browser menu).
        if (!collectSelection || e.shiftKey || editor.state.selection.empty) return
        if (!(e.target as HTMLElement).closest('.ProseMirror')) return
        e.preventDefault()
        setCtxMenu({ x: e.clientX, y: e.clientY })
      }}
    >
      {ctxMenu && collectSelection && (
        <SelectionContextMenu
          x={ctxMenu.x}
          y={ctxMenu.y}
          onClose={() => setCtxMenu(null)}
          items={[
            { label: '收藏为摘抄', icon: BookmarkPlus, run: collectSelection },
            {
              label: '复制',
              icon: Copy,
              run: () => {
                const { from, to } = editor.state.selection
                void navigator.clipboard?.writeText(editor.state.doc.textBetween(from, to, '\n'))
              },
            },
            { label: '转为日程', icon: CalendarPlus, run: () => openEventFromSelection.current() },
          ]}
        />
      )}
      <EditorToolbar
        editor={editor}
        actions={{
          insertImage: () => pickImages().then((files) => files.length && insertFiles.current(editor.view, files)),
          insertVoice: (rect) => setPicker({ kind: 'voice', rect }),
          insertFile: () => pickFiles({ multiple: true }).then((files) => files.length && insertFiles.current(editor.view, files)),
          insertDate: (rect) => setPicker({ kind: 'date', rect }),
          insertEvent: () => openEventFromSelection.current(),
          insertMarket: (rect) => setPicker({ kind: 'market', rect }),
          setLink: () => {
            openLinkAction.current(false)
          },
          toggleShortcuts: (rect) => setShortcutsRect((cur) => (cur ? null : rect)),
          shortcutsOpen: !!shortcutsRect,
        }}
      />
      <BlockHandle editor={editor} containerRef={containerRef} />
      <EditorContent editor={editor} />
      <FormatBar
        editor={editor}
        linking={linking}
        setLinking={setLinking}
        onTurnToEvent={() => openEventFromSelection.current()}
        onCollect={collectSelection}
        onAiDiagram={aiDiagramFromSelection}
      />
      {slash && <SlashMenu state={slash} keyHandler={keyHandler} />}
      {dateMenu && <SlashMenu state={dateMenu} keyHandler={dateKeyHandler} heading="日期与日程" width={310} />}
      {linkMenu && <SlashMenu state={linkMenu} keyHandler={linkKeyHandler} heading="链接到笔记" width={310} />}
      {shortcutsRect && <ShortcutsPanel rect={shortcutsRect} onClose={() => setShortcutsRect(null)} />}
      {picker?.kind === 'date' && (
        <DatePickerPanel
          rect={picker.rect}
          onClose={() => setPicker(null)}
          onPick={(d) => {
            setPicker(null)
            insertDate(editor, d)
          }}
        />
      )}
      {picker?.kind === 'event' && (
        <EventPickerPanel
          rect={picker.rect}
          noteId={noteId}
          initialText={picker.initialText}
          heading={picker.heading}
          onClose={() => setPicker(null)}
          onDone={(ev) => {
            const replace = picker.replaceRange
            setPicker(null)
            if (replace) {
              const size = editor.state.doc.content.size
              insertEventChip(editor, ev, { from: Math.min(replace.from, size), to: Math.min(replace.to, size) })
            } else {
              insertEventChip(editor, ev)
            }
          }}
        />
      )}
      {picker?.kind === 'market' && editor && (() => {
        const MarketPickerPanel = getNotesIntegrations().MarketPickerPanel
        return MarketPickerPanel ? <MarketPickerPanel rect={picker.rect} editor={editor} noteId={noteId} onClose={() => setPicker(null)} /> : null
      })()}
      {picker?.kind === 'voice' && editor && <VoiceRecorderPanel rect={picker.rect} editor={editor} onClose={() => setPicker(null)} />}
      {picker?.kind === 'plugin' && editor && (() => {
        const PluginRefPicker = getNotesIntegrations().PluginRefPicker
        return PluginRefPicker ? <PluginRefPicker rect={picker.rect} editor={editor} pick={picker.pick} onClose={() => setPicker(null)} /> : null
      })()}
      {picker?.kind === 'collect' && editor && (() => {
        const CollectPickerPanel = getNotesIntegrations().CollectPickerPanel
        return CollectPickerPanel ? <CollectPickerPanel rect={picker.rect} editor={editor} onClose={() => setPicker(null)} /> : null
      })()}
      {editor && (() => {
        const AssetPickerModal = getNotesIntegrations().AssetPickerModal
        if (!AssetPickerModal) return null
        return (
          <AssetPickerModal
            open={assetPickerOpen}
            onClose={() => setAssetPickerOpen(false)}
            onPick={({ item, url }: any) => {
              setAssetPickerOpen(false)
              if (item.kind === 'image') {
                editor.chain().focus().setImage({ src: url, alt: item.title }).run()
              } else {
                const badge = item.kind === 'video' ? '🎬 ' : item.kind === 'audio' ? '🎵 ' : '📎 '
                editor
                  .chain()
                  .focus()
                  .insertContent({
                    type: 'text',
                    text: badge + item.title,
                    marks: [{ type: 'link', attrs: { href: url } }],
                  })
                  .run()
              }
            }}
          />
        )
      })()}
      {picker?.kind === 'slot' && (
        <SlotPopover rect={picker.rect} onClose={() => setPicker(null)}>
          {picker.render({ rect: picker.rect, close: () => setPicker(null) })}
        </SlotPopover>
      )}
      {warningModal && editor && (() => {
        const WarningEditorModal = getNotesIntegrations().WarningEditorModal
        if (!WarningEditorModal) return null
        return (
          <WarningEditorModal
            sourceNoteId={noteId}
            defaultText={warningModal.defaultText}
            onClose={() => setWarningModal(null)}
            onSaved={(w: any) => {
              editor.chain().focus().insertContent({ type: 'warningBlock', attrs: { warningId: w.id } }).run()
            }}
          />
        )
      })()}
      {removedWarningId && (
        <div className="fixed bottom-5 left-1/2 z-[60] flex -translate-x-1/2 flex-wrap items-center gap-2 rounded-xl border border-hairline bg-canvas px-4 py-2.5 text-[12.5px] text-ink shadow-xl">
          <span>已移除警示块。</span>
          <button
            type="button"
            onClick={async () => {
              const id = removedWarningId
              setRemovedWarningId(null)
              try {
                await getNotesIntegrations().warningsApi?.remove?.(id, true)
                notify('已同时删除该警示')
              } catch (e: any) {
                notify(`删除警示失败：${e.message}`, true)
              }
            }}
            className="ui-btn ui-btn-sm text-tone-error"
          >
            同时删除警示
          </button>
          <button
            type="button"
            onClick={async () => {
              const id = removedWarningId
              setRemovedWarningId(null)
              try {
                await getNotesIntegrations().warningsApi?.detach?.(id)
                notify('已保留为首页独立警示')
              } catch (e: any) {
                notify(`操作失败：${e.message}`, true)
              }
            }}
            className="ui-btn ui-btn-sm"
          >
            保留为独立警示
          </button>
          <button
            type="button"
            onClick={() => {
              setRemovedWarningId(null)
              editor.chain().focus().undo().run()
            }}
            className="ui-btn ui-btn-primary ui-btn-sm"
          >
            撤销
          </button>
        </div>
      )}
      {uploading > 0 && (
        <div
          className="fixed bottom-5 left-1/2 z-[60] flex -translate-x-1/2 items-center gap-2 rounded-full border border-hairline bg-canvas px-3.5 py-1.5 text-[12px] text-body shadow-lg"
          role="status"
        >
          <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" /> 正在上传 {uploading} 个文件…
        </div>
      )}
      {newDiagramModal && (
        <Suspense
          fallback={
            <div className="fixed inset-0 z-[1150] flex items-center justify-center bg-black/50 text-sm text-white">
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              正在加载画板引擎…
            </div>
          }
        >
          <ExcalidrawEditorModal
            diagramId={null}
            noteId={noteId}
            initialTitle={newDiagramModal.title}
            seed={newDiagramModal.seed}
            darkMode={isDarkThemeActive(noteSettings.theme)}
            notify={notify}
            onSaved={(dto) => {
              primeDiagramPreviewCache(dto)
              if (newDiagramModal.placed) return
              setNewDiagramModal((m) => m && { ...m, placed: true })
              const rep = newDiagramModal.replaceMermaid
              const insAfter = newDiagramModal.insertAfterMermaid
              if (insAfter) {
                insAfter(dto)
                if (rep) {
                  notify('已转为可编辑自由画板', { actionLabel: '移除原 Mermaid', onClick: rep })
                }
              } else {
                insertDiagramBlock(editor, dto)
              }
            }}
            onClose={() => setNewDiagramModal(null)}
          />
        </Suspense>
      )}
      {aiDiagramModal && (
        <AiDiagramDialog
          noteId={noteId}
          initialContext={aiDiagramModal.contextText}
          darkMode={isDarkThemeActive(noteSettings.theme)}
          onClose={() => setAiDiagramModal(null)}
          onInsertBoard={(ir) => {
            setAiDiagramModal(null)
            setNewDiagramModal({ title: ir.title || 'AI 生成图表', seed: { ir } })
          }}
          onInsertMermaid={(code) => {
            setAiDiagramModal(null)
            editor
              .chain()
              .focus()
              .insertContent({
                type: 'codeBlock',
                attrs: { language: 'mermaid' },
                content: [{ type: 'text', text: code }],
              })
              .run()
          }}
        />
      )}
    </div>
    </DiagramHostContext.Provider>
  )
}
