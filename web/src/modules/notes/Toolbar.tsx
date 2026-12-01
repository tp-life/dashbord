import { useState } from 'react'
import { useEditorState, type Editor } from '@tiptap/react'
import {
  Baseline,
  Bold,
  CalendarClock,
  CalendarDays,
  CheckSquare,
  ChevronDown,
  Code,
  Code2,
  ImageIcon,
  Italic,
  Link2,
  List,
  ListOrdered,
  Quote,
  Redo2,
  Strikethrough,
  Table2,
  Underline,
  Undo2,
} from 'lucide-react'
import { applyColor, caretRect, Floating, insertCalendar, NOTE_COLORS, type CalendarView } from './rich'

export function ToolBtn({
  on,
  label,
  onClick,
  disabled,
  children,
}: {
  on?: boolean
  label: string
  onClick: (e: React.MouseEvent<HTMLButtonElement>) => void
  disabled?: boolean
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      aria-pressed={on}
      disabled={disabled}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={`flex h-7 min-w-7 shrink-0 items-center justify-center gap-0.5 rounded px-1 disabled:opacity-35 ${on ? 'bg-primary-soft text-primary-ink' : 'text-body hover:bg-surface-strong'}`}
    >
      {children}
    </button>
  )
}

const Sep = () => <span className="mx-0.5 h-4 w-px shrink-0 bg-hairline" />

/** Text and background colour swatches (Notion-style). */
export function ColorPalette({ editor, onDone }: { editor: Editor; onDone: () => void }) {
  const cur = useEditorState({
    editor,
    selector: ({ editor: e }) => ({ fg: (e.getAttributes('textColor').color as string) || '', bg: (e.getAttributes('bgColor').color as string) || '' }),
  })
  const swatch = (kind: 'textColor' | 'bgColor', id: string | null, label: string) => {
    const on = (kind === 'textColor' ? cur.fg : cur.bg) === (id || '')
    return (
      <button
        key={kind + (id || '')}
        type="button"
        title={label}
        aria-label={label}
        aria-pressed={on}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => {
          applyColor(editor, kind, id)
          onDone()
        }}
        className={`flex h-7 w-7 items-center justify-center rounded-md border text-[13px] font-semibold ${on ? 'border-primary ring-1 ring-primary' : 'border-hairline hover:border-hairline-strong'}`}
      >
        {kind === 'textColor' ? (
          <span className="note-swatch" data-color={id || undefined}>
            A
          </span>
        ) : (
          <span className="note-swatch-bg h-full w-full rounded-[5px]" data-color={id || undefined} />
        )}
      </button>
    )
  }
  return (
    <div className="note-palette">
      <div className="px-0.5 pb-1 text-[11px] text-muted-soft">文字颜色</div>
      <div className="grid grid-cols-5 gap-1">
        {swatch('textColor', null, '默认颜色')}
        {NOTE_COLORS.map((c) => swatch('textColor', c.id, c.label))}
      </div>
      <div className="px-0.5 pb-1 pt-2 text-[11px] text-muted-soft">背景色</div>
      <div className="grid grid-cols-5 gap-1">
        {swatch('bgColor', null, '无背景')}
        {NOTE_COLORS.map((c) => swatch('bgColor', c.id, c.label + '背景'))}
      </div>
    </div>
  )
}

/** "A" button that opens the colour palette. */
export function ColorButton({ editor }: { editor: Editor }) {
  const [rect, setRect] = useState<DOMRect | null>(null)
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({ fg: (e.getAttributes('textColor').color as string) || '', bg: (e.getAttributes('bgColor').color as string) || '' }),
  })
  return (
    <>
      <ToolBtn label="文字颜色 / 背景色" on={!!rect} onClick={(e) => setRect(rect ? null : e.currentTarget.getBoundingClientRect())}>
        <span className="note-swatch-bg relative flex h-5 w-5 items-center justify-center rounded" data-color={st.bg || undefined}>
          <Baseline className="note-swatch h-3.5 w-3.5" data-color={st.fg || undefined} />
        </span>
        <ChevronDown className="h-3 w-3 text-muted" />
      </ToolBtn>
      {rect && (
        <Floating rect={rect} onClose={() => setRect(null)} width={196}>
          <ColorPalette editor={editor} onDone={() => setRect(null)} />
        </Floating>
      )}
    </>
  )
}

export interface ToolbarActions {
  insertImage: () => void
  insertDate: (rect: DOMRect) => void
  insertEvent: (rect: DOMRect) => void
  setLink: () => void
}

const BLOCKS = [
  { id: 'p', label: '正文' },
  { id: 'h1', label: '标题 1' },
  { id: 'h2', label: '标题 2' },
  { id: 'h3', label: '标题 3' },
] as const

/** Formatting toolbar pinned above the block editor. */
export function EditorToolbar({ editor, actions }: { editor: Editor; actions: ToolbarActions }) {
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      block: e.isActive('heading', { level: 1 }) ? 'h1' : e.isActive('heading', { level: 2 }) ? 'h2' : e.isActive('heading', { level: 3 }) ? 'h3' : 'p',
      bold: e.isActive('bold'),
      italic: e.isActive('italic'),
      underline: e.isActive('underline'),
      strike: e.isActive('strike'),
      code: e.isActive('code'),
      link: e.isActive('link'),
      ul: e.isActive('bulletList'),
      ol: e.isActive('orderedList'),
      todo: e.isActive('taskList'),
      quote: e.isActive('blockquote'),
      codeBlock: e.isActive('codeBlock'),
      undo: e.can().undo(),
      redo: e.can().redo(),
    }),
  })
  const [calMenu, setCalMenu] = useState<DOMRect | null>(null)
  const c = () => editor.chain().focus()
  const cal = (v: CalendarView) => {
    insertCalendar(editor, v)
    setCalMenu(null)
  }
  return (
    <div className="note-toolbar" role="toolbar" aria-label="格式">
      <ToolBtn label="撤销 (Ctrl+Z)" disabled={!st.undo} onClick={() => c().undo().run()}>
        <Undo2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="重做 (Ctrl+Shift+Z)" disabled={!st.redo} onClick={() => c().redo().run()}>
        <Redo2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <select
        aria-label="段落样式"
        value={st.block}
        onChange={(e) => {
          const v = e.target.value
          if (v === 'p') c().setParagraph().run()
          else
            c()
              .setHeading({ level: Number(v[1]) as 1 | 2 | 3 })
              .run()
        }}
        className="h-7 shrink-0 cursor-pointer rounded border-0 bg-transparent px-1 text-[12.5px] text-body hover:bg-surface-strong focus:outline-none"
      >
        {BLOCKS.map((b) => (
          <option key={b.id} value={b.id}>
            {b.label}
          </option>
        ))}
      </select>
      <Sep />
      <ToolBtn on={st.bold} label="加粗 (Ctrl+B)" onClick={() => c().toggleBold().run()}>
        <Bold className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.italic} label="斜体 (Ctrl+I)" onClick={() => c().toggleItalic().run()}>
        <Italic className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.underline} label="下划线 (Ctrl+U)" onClick={() => c().toggleUnderline().run()}>
        <Underline className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.strike} label="删除线 (Ctrl+Shift+S)" onClick={() => c().toggleStrike().run()}>
        <Strikethrough className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.code} label="行内代码 (Ctrl+E)" onClick={() => c().toggleCode().run()}>
        <Code className="h-3.5 w-3.5" />
      </ToolBtn>
      <ColorButton editor={editor} />
      <ToolBtn on={st.link} label="链接" onClick={actions.setLink}>
        <Link2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <ToolBtn on={st.ul} label="无序列表" onClick={() => c().toggleBulletList().run()}>
        <List className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.ol} label="有序列表" onClick={() => c().toggleOrderedList().run()}>
        <ListOrdered className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.todo} label="待办列表" onClick={() => c().toggleTaskList().run()}>
        <CheckSquare className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.quote} label="引用" onClick={() => c().toggleBlockquote().run()}>
        <Quote className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.codeBlock} label="代码块" onClick={() => c().toggleCodeBlock().run()}>
        <Code2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="表格" onClick={() => c().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()}>
        <Table2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="上传图片" onClick={actions.insertImage}>
        <ImageIcon className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <ToolBtn label="插入日期（也可输入 @）" onClick={() => actions.insertDate(caretRect(editor))}>
        <CalendarDays className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="插入日程" onClick={() => actions.insertEvent(caretRect(editor))}>
        <CalendarClock className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="插入日历视图" on={!!calMenu} onClick={(e) => setCalMenu(calMenu ? null : e.currentTarget.getBoundingClientRect())}>
        <span className="text-[12px]">日历</span>
        <ChevronDown className="h-3 w-3 text-muted" />
      </ToolBtn>
      {calMenu && (
        <Floating rect={calMenu} onClose={() => setCalMenu(null)} width={200}>
          <div className="px-1 pb-1 text-[11px] text-muted-soft">插入日历视图（实时显示日程）</div>
          {(
            [
              ['week', '本周', '按天列出本周安排'],
              ['month', '本月', '月历格子'],
              ['upcoming', '未来 7 天', '只列有安排的日子'],
            ] as const
          ).map(([v, t, h]) => (
            <button key={v} type="button" className="flex w-full flex-col rounded-md px-2 py-1.5 text-left hover:bg-surface-strong" onClick={() => cal(v)}>
              <span className="text-[13px] text-ink">{t}</span>
              <span className="text-[11px] text-muted">{h}</span>
            </button>
          ))}
        </Floating>
      )}
    </div>
  )
}
