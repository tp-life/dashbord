import { useEffect, useRef, useState } from 'react'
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
import { useShell } from '../../shell/context'
import { uploadImage } from './api'
import { CodeBlockView } from './CodeBlockView'
import { lowlight } from './highlight'
import type { Range } from '@tiptap/core'
import { Bold, CalendarDays, Check, Code, Heading1, Heading2, Italic, Link2, Loader2, Strikethrough, Trash2, Underline, X } from 'lucide-react'
import { filterSlash, SlashCommand, SlashMenu, slashItems, type SlashItem, type SlashState } from './slash'
import { BgColor, caretRect, CalendarBlock, DateChip, DatePickerPanel, dateText, EventChip, EventPickerPanel, insertDate, insertEventChip, quickDates, TextColor } from './rich'
import { ColorButton, EditorToolbar } from './Toolbar'
import { ArticlePickerPanel, type ArticleRefMode } from './articleRef'
import { MarketBlock, MarketPickerPanel } from './marketRef'
import { fmtDay } from '../schedule/dates'
import { parseQuick } from '../schedule/quickParse'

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

function FormatBar({ editor, linking, setLinking }: { editor: Editor; linking: string | null; setLinking: (v: string | null) => void }) {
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
        (linking !== null || !state.selection.empty) && !e.isActive('codeBlock') && !e.isActive('image') && !e.isActive('calendarBlock') && !e.isActive('marketBlock') && !e.isActive('dateChip') && !e.isActive('eventChip')
      }
      className="flex items-center gap-0.5 rounded-lg border border-hairline bg-canvas p-1 shadow-lg"
    >
      {linking !== null ? (
        <form
          className="flex items-center gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            applyLink()
          }}
        >
          <input autoFocus value={linking} onChange={(e) => setLinking(e.target.value)} placeholder="粘贴链接，留空移除" className="ui-input ui-input-sm h-7 w-56" />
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
          <span className="mx-0.5 h-4 w-px bg-hairline" />
          <MenuBtn on={st.bold} label="加粗 (Ctrl+B)" onClick={() => editor.chain().focus().toggleBold().run()}>
            <Bold className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.italic} label="斜体 (Ctrl+I)" onClick={() => editor.chain().focus().toggleItalic().run()}>
            <Italic className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.underline} label="下划线 (Ctrl+U)" onClick={() => editor.chain().focus().toggleUnderline().run()}>
            <Underline className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.strike} label="删除线" onClick={() => editor.chain().focus().toggleStrike().run()}>
            <Strikethrough className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.code} label="行内代码 (Ctrl+E)" onClick={() => editor.chain().focus().toggleCode().run()}>
            <Code className="h-3.5 w-3.5" />
          </MenuBtn>
          <MenuBtn on={st.link} label="链接" onClick={() => setLinking(st.href)}>
            <Link2 className="h-3.5 w-3.5" />
          </MenuBtn>
          <span className="mx-0.5 h-4 w-px bg-hairline" />
          <ColorButton editor={editor} />
        </>
      )}
    </BubbleMenu>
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

/** Items of the "@" date menu for what has been typed after "@". */
function dateMenuItems(query: string, pick: (e: Editor, r: Range) => void): SlashItem[] {
  const q = query.trim().toLowerCase()
  const items: SlashItem[] = []
  const seen = new Set<string>()
  const add = (title: string, d: Date) => {
    const k = d.toDateString()
    if (seen.has(k)) return
    seen.add(k)
    items.push({ id: 'd' + k, title, hint: dateText(d), icon: CalendarDays, keywords: '', run: (e, r) => insertDate(e, d, r) })
  }
  if (q) {
    const p = parseQuick(q)
    if (p && p.matched.length && !p.title) add(fmtDay(p.start), p.start)
  }
  for (const d of quickDates()) if (!q || d.label.includes(q) || d.keys.includes(q)) add(d.label, d.date)
  if (!q || '选择日期 xzrq date pick'.includes(q)) items.push({ id: 'pick', title: '选择日期…', hint: '打开日历', icon: CalendarDays, keywords: '', run: pick })
  return items
}

type Picker = { kind: 'date' | 'event' | 'market'; rect: DOMRect } | { kind: 'article'; rect: DOMRect; mode: ArticleRefMode }

export default function BlockEditor({ markdown, docKey, onChange, onNewSubPage, autoFocus, noteId = '' }: BlockEditorProps) {
  const { notify } = useShell()
  const [picker, setPicker] = useState<Picker | null>(null)
  const [linking, setLinking] = useState<string | null>(null)
  const [dateMenu, setDateMenu] = useState<SlashState | null>(null)
  const dateKeyHandler = useRef<((e: KeyboardEvent) => boolean) | null>(null)
  const noteIdRef = useRef(noteId)
  noteIdRef.current = noteId
  const [uploading, setUploading] = useState(0)
  /** Uploads files and inserts them at pos (or the selection). */
  const insertImages = useRef<(view: EditorView, files: File[], pos?: number) => void>(() => {})
  insertImages.current = (view, files, pos) => {
    for (const f of files) {
      setUploading((n) => n + 1)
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
    }
  }
  const [slash, setSlash] = useState<SlashState | null>(null)
  const keyHandler = useRef<((e: KeyboardEvent) => boolean) | null>(null)
  const changeRef = useRef(onChange)
  changeRef.current = onChange
  const subPageRef = useRef(onNewSubPage)
  subPageRef.current = onNewSubPage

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
        TextColor,
        BgColor,
        DateChip.configure({ noteId: () => noteIdRef.current }),
        EventChip,
        CalendarBlock.configure({ noteId: () => noteIdRef.current }),
        MarketBlock,
        Placeholder.configure({
          placeholder: ({ node }) => (node.type.name === 'heading' ? '标题' : '输入 / 插入内容，或直接开始写…'),
        }),
        Markdown,
        SlashCommand.extend({ name: 'dateMenu' }).configure({
          char: '@',
          key: 'dateMenu',
          prefixes: null,
          onState: setDateMenu,
          onKey: (e: KeyboardEvent) => dateKeyHandler.current?.(e) ?? false,
          items: (q: string) =>
            dateMenuItems(q, (e, r) => {
              e.chain().focus().deleteRange(r).run()
              setPicker({ kind: 'date', rect: caretRect(e) })
            }),
        }),
        SlashCommand.configure({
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
                insertArticle: (e: Editor, r: Range, mode: ArticleRefMode) => {
                  e.chain().focus().deleteRange(r).run()
                  setPicker({ kind: 'article', rect: caretRect(e), mode })
                },
                insertImage: (e: Editor, r: Range) => {
                  e.chain().focus().deleteRange(r).run()
                  pickImages().then((files) => files.length && insertImages.current(e.view, files))
                },
                insertImageLink: (e: Editor, r: Range) => {
                  const url = window.prompt('图片地址（https://…）')
                  e.chain().focus().deleteRange(r).run()
                  if (url && /^https?:/.test(url.trim())) e.chain().focus().setImage({ src: url.trim() }).run()
                },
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
              }),
              q,
            ),
        }),
      ],
      content: markdown,
      contentType: 'markdown',
      autofocus: autoFocus ? 'end' : false,
      editorProps: {
        attributes: { class: 'note-prose', spellcheck: 'false' },
        // Pasted or dropped images are uploaded to the configured image store.
        handlePaste: (view, event) => {
          const files = imageFiles(event.clipboardData?.files)
          if (!files.length) return false
          event.preventDefault()
          insertImages.current(view, files)
          return true
        },
        handleDrop: (view, event, _slice, moved) => {
          const files = imageFiles(event.dataTransfer?.files)
          if (moved || !files.length) return false
          event.preventDefault()
          const pos = view.posAtCoords({
            left: event.clientX,
            top: event.clientY,
          })?.pos
          insertImages.current(view, files, pos)
          return true
        },
        // Ctrl/⌘-click opens links (plain clicks place the caret, as in Notion).
        handleClick: (_view, _pos, event) => {
          const a = (event.target as HTMLElement | null)?.closest?.('a')
          if (!a || !(event.metaKey || event.ctrlKey)) return false
          const href = a.getAttribute('href') || ''
          if (href.startsWith('#')) window.location.hash = href
          else window.open(href, '_blank', 'noopener')
          return true
        },
      },
      onUpdate: ({ editor: e }) => changeRef.current(tidyMarkdown(e.getMarkdown())),
    },
    [docKey],
  )

  useEffect(
    () => () => {
      setSlash(null)
      setDateMenu(null)
      setPicker(null)
    },
    [docKey],
  )

  if (!editor) return null
  return (
    <div className="note-editor">
      <EditorToolbar
        editor={editor}
        actions={{
          insertImage: () => pickImages().then((files) => files.length && insertImages.current(editor.view, files)),
          insertDate: (rect) => setPicker({ kind: 'date', rect }),
          insertEvent: (rect) => setPicker({ kind: 'event', rect }),
          insertMarket: (rect) => setPicker({ kind: 'market', rect }),
          setLink: () => {
            if (editor.state.selection.empty && !editor.isActive('link')) return notify('先选中要加链接的文字')
            if (editor.isActive('link')) editor.chain().focus().extendMarkRange('link').run()
            setLinking((editor.getAttributes('link').href as string) || '')
          },
        }}
      />
      <EditorContent editor={editor} />
      <FormatBar editor={editor} linking={linking} setLinking={setLinking} />
      {slash && <SlashMenu state={slash} keyHandler={keyHandler} />}
      {dateMenu && <SlashMenu state={dateMenu} keyHandler={dateKeyHandler} heading="插入日期" />}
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
          onClose={() => setPicker(null)}
          onDone={(ev) => {
            setPicker(null)
            insertEventChip(editor, ev)
          }}
        />
      )}
      {picker?.kind === 'market' && editor && <MarketPickerPanel rect={picker.rect} editor={editor} noteId={noteId} onClose={() => setPicker(null)} />}
      {picker?.kind === 'article' && editor && <ArticlePickerPanel rect={picker.rect} editor={editor} mode={picker.mode} onClose={() => setPicker(null)} />}
      {uploading > 0 && (
        <div
          className="fixed bottom-5 left-1/2 z-[60] flex -translate-x-1/2 items-center gap-2 rounded-full border border-hairline bg-canvas px-3.5 py-1.5 text-[12px] text-body shadow-lg"
          role="status"
        >
          <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" /> 正在上传 {uploading} 张图片…
        </div>
      )}
    </div>
  )
}
