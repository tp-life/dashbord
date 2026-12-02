import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject } from 'react'
import { Extension, type Editor, type Range } from '@tiptap/core'
import Suggestion from '@tiptap/suggestion'
import { PluginKey } from '@tiptap/pm/state'
import { insertCalendar } from './rich'
import {
  CalendarClock,
  CalendarDays,
  CalendarRange,
  CheckSquare,
  Code2,
  FilePlus2,
  Heading1,
  Heading2,
  Heading3,
  ImageIcon,
  Link2,
  List,
  ListOrdered,
  Minus,
  Pilcrow,
  Quote,
  Table2,
  TrendingUp,
  type LucideIcon,
  Newspaper,
  Sparkles,
} from 'lucide-react'

/*
 * Notion-style "/" menu: typing "/" opens a block picker at the caret; typing filters it
 * (Chinese names, English and short aliases), ↑↓ choose, Enter inserts, Esc closes.
 */

export interface SlashItem {
  id: string
  title: string
  hint: string
  icon: LucideIcon
  keywords: string
  run: (editor: Editor, range: Range) => void
}

export interface SlashState {
  items: SlashItem[]
  rect: DOMRect | null
  command: (item: SlashItem) => void
}

export function slashItems(extra: {
  newSubPage?: (editor: Editor, range: Range) => void
  insertImage?: (editor: Editor, range: Range) => void
  insertImageLink?: (editor: Editor, range: Range) => void
  insertDate?: (editor: Editor, range: Range) => void
  insertEvent?: (editor: Editor, range: Range) => void
  /** Market integration: embed an asset's live price and trend chart. */
  insertMarket?: (editor: Editor, range: Range) => void
  /** Reader integration: quote an article / insert an AI summary of one. */
  insertArticle?: (editor: Editor, range: Range, mode: 'quote' | 'summary') => void
}): SlashItem[] {
  const chain = (e: Editor, r: Range) => e.chain().focus().deleteRange(r)
  const items: SlashItem[] = [
    {
      id: 'p',
      title: '正文',
      hint: '普通段落',
      icon: Pilcrow,
      keywords: 'text paragraph zw 正文 段落',
      run: (e, r) => chain(e, r).setParagraph().run(),
    },
    {
      id: 'h1',
      title: '标题 1',
      hint: '大标题',
      icon: Heading1,
      keywords: 'h1 heading bt 标题 一级',
      run: (e, r) => chain(e, r).setHeading({ level: 1 }).run(),
    },
    {
      id: 'h2',
      title: '标题 2',
      hint: '中标题',
      icon: Heading2,
      keywords: 'h2 heading bt 标题 二级',
      run: (e, r) => chain(e, r).setHeading({ level: 2 }).run(),
    },
    {
      id: 'h3',
      title: '标题 3',
      hint: '小标题',
      icon: Heading3,
      keywords: 'h3 heading bt 标题 三级',
      run: (e, r) => chain(e, r).setHeading({ level: 3 }).run(),
    },
    {
      id: 'todo',
      title: '待办列表',
      hint: '可勾选的任务',
      icon: CheckSquare,
      keywords: 'todo task check db 待办 任务 清单',
      run: (e, r) => chain(e, r).toggleTaskList().run(),
    },
    {
      id: 'ul',
      title: '无序列表',
      hint: '圆点列表',
      icon: List,
      keywords: 'ul bullet list lb 列表 无序',
      run: (e, r) => chain(e, r).toggleBulletList().run(),
    },
    {
      id: 'ol',
      title: '有序列表',
      hint: '编号列表',
      icon: ListOrdered,
      keywords: 'ol ordered number list yx 列表 有序 编号',
      run: (e, r) => chain(e, r).toggleOrderedList().run(),
    },
    {
      id: 'quote',
      title: '引用',
      hint: '引用一段文字',
      icon: Quote,
      keywords: 'quote blockquote yy 引用',
      run: (e, r) => chain(e, r).toggleBlockquote().run(),
    },
    {
      id: 'code',
      title: '代码块',
      hint: '命令、配置、代码',
      icon: Code2,
      keywords: 'code pre dm 代码 命令 shell',
      run: (e, r) => chain(e, r).toggleCodeBlock().run(),
    },
    {
      id: 'table',
      title: '表格',
      hint: '3 × 3 表格',
      icon: Table2,
      keywords: 'table bg 表格',
      run: (e, r) => chain(e, r).insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(),
    },
    {
      id: 'hr',
      title: '分割线',
      hint: '水平分隔',
      icon: Minus,
      keywords: 'hr divider line fgx 分割 分隔',
      run: (e, r) => chain(e, r).setHorizontalRule().run(),
    },
  ]
  if (extra.insertImage)
    items.push({
      id: 'img',
      title: '上传图片',
      hint: '从电脑选择，也可直接粘贴或拖入',
      icon: ImageIcon,
      keywords: 'image img upload tp sc 图片 上传',
      run: extra.insertImage,
    })
  if (extra.insertImageLink)
    items.push({
      id: 'imglink',
      title: '图片链接',
      hint: '插入网络图片地址',
      icon: Link2,
      keywords: 'image img link url tp lj 图片 链接',
      run: extra.insertImageLink,
    })
  if (extra.insertDate)
    items.push({
      id: 'date',
      title: '日期',
      hint: '插入日期标签，也可直接输入 @明天',
      icon: CalendarDays,
      keywords: 'date day rq 日期 今天 明天',
      run: extra.insertDate,
    })
  if (extra.insertEvent)
    items.push({
      id: 'event',
      title: '日程',
      hint: '新建或插入日程，带提醒',
      icon: CalendarClock,
      keywords: 'event schedule reminder rc tx 日程 提醒 会议',
      run: extra.insertEvent,
    })
  items.push(
    {
      id: 'cal-week',
      title: '日历 · 本周',
      hint: '实时显示本周日程',
      icon: CalendarRange,
      keywords: 'calendar week rl bz 日历 本周 周视图',
      run: (e, r) => insertCalendar(e, 'week', r),
    },
    {
      id: 'cal-month',
      title: '日历 · 本月',
      hint: '月历格子',
      icon: CalendarDays,
      keywords: 'calendar month rl by 日历 本月 月视图 月历',
      run: (e, r) => insertCalendar(e, 'month', r),
    },
    {
      id: 'cal-upcoming',
      title: '日历 · 未来 7 天',
      hint: '只列有安排的日子',
      icon: CalendarClock,
      keywords: 'calendar agenda upcoming rl wl 日历 未来 议程',
      run: (e, r) => insertCalendar(e, 'upcoming', r),
    },
  )
  if (extra.insertMarket)
    items.push({
      id: 'market',
      title: '行情走势',
      hint: '引用某个资产的实时价格与走势图',
      icon: TrendingUp,
      keywords: 'market stock crypto quote chart kline hq zs gp jg zc 行情 走势 股票 加密 资产 价格 K线 引用',
      run: extra.insertMarket,
    })
  if (extra.insertArticle) {
    const insertArticle = extra.insertArticle
    items.push(
      {
        id: 'article',
        title: '引用文章',
        hint: '从阅读里选一篇文章，插入引用卡片或全文',
        icon: Newspaper,
        keywords: 'article rss quote yy wz 引用 文章 阅读 订阅',
        run: (e, r) => insertArticle(e, r, 'quote'),
      },
      {
        id: 'ai-summary',
        title: 'AI 摘要',
        hint: '为阅读里的一篇文章生成摘要并插入',
        icon: Sparkles,
        keywords: 'ai summary zy 摘要 总结 文章',
        run: (e, r) => insertArticle(e, r, 'summary'),
      },
    )
  }
  if (extra.newSubPage)
    items.push({
      id: 'page',
      title: '子页面',
      hint: '在此页下新建页面并插入链接',
      icon: FilePlus2,
      keywords: 'page sub zym 页面 子页面',
      run: extra.newSubPage,
    })
  return items
}

export function filterSlash(items: SlashItem[], query: string): SlashItem[] {
  const q = query.trim().toLowerCase()
  if (!q) return items
  return items.filter((i) => i.title.toLowerCase().includes(q) || i.keywords.includes(q))
}

export const SlashCommand = Extension.create<{
  /** Trigger character and plugin key (one extension instance per trigger). */
  char: string
  key: string
  /** Characters allowed before the trigger (null: any). */
  prefixes: string[] | null
  items: (query: string) => SlashItem[]
  onState: (s: SlashState | null) => void
  /** Called with keys pressed while the menu is open (a function, not a ref: options are deep-merged copies). */
  onKey: (e: KeyboardEvent) => boolean
}>({
  name: 'slashCommand',
  // Above the list / paragraph keymaps so Enter picks a menu item instead of splitting the block.
  priority: 1000,
  addOptions() {
    return { char: '/', key: 'slashCommand', prefixes: [' '], items: () => [], onState: () => {}, onKey: () => false }
  },
  addProseMirrorPlugins() {
    const opts = this.options
    return [
      Suggestion<SlashItem, SlashItem>({
        editor: this.editor,
        char: opts.char,
        pluginKey: new PluginKey(opts.key),
        allowedPrefixes: opts.prefixes,
        allowSpaces: false,
        // Do not open inside code blocks, where "/" is just a path separator.
        allow: ({ state, range }) => !state.doc.resolve(range.from).parent.type.spec.code,
        items: ({ query }) => opts.items(query),
        command: ({ editor, range, props }) => props.run(editor, range),
        render: () => ({
          onStart: (p) =>
            opts.onState({
              items: p.items,
              rect: p.clientRect?.() ?? null,
              command: p.command,
            }),
          onUpdate: (p) =>
            opts.onState({
              items: p.items,
              rect: p.clientRect?.() ?? null,
              command: p.command,
            }),
          onKeyDown: ({ event }) => {
            if (event.key === 'Escape') {
              opts.onState(null)
              return true
            }
            return opts.onKey(event)
          },
          onExit: () => opts.onState(null),
        }),
      }),
    ]
  },
})

/** The floating list rendered for a SlashState. */
export function SlashMenu({ state, keyHandler, heading = '插入块' }: { state: SlashState; keyHandler: MutableRefObject<((e: KeyboardEvent) => boolean) | null>; heading?: string }) {
  const [index, setIndex] = useState(0)
  const listRef = useRef<HTMLDivElement | null>(null)
  const { items, command, rect } = state
  useEffect(() => setIndex(0), [items])
  useEffect(() => {
    keyHandler.current = (e) => {
      if (!items.length) return false
      if (e.key === 'ArrowDown') {
        setIndex((i) => (i + 1) % items.length)
        return true
      }
      if (e.key === 'ArrowUp') {
        setIndex((i) => (i - 1 + items.length) % items.length)
        return true
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        command(items[Math.min(index, items.length - 1)])
        return true
      }
      return false
    }
    return () => {
      keyHandler.current = null
    }
  }, [items, index, command, keyHandler])
  useLayoutEffect(() => {
    listRef.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [index])

  if (!rect || !items.length) return null
  const below = rect.bottom + 320 < window.innerHeight
  const style = below ? { top: rect.bottom + 6, left: rect.left } : { bottom: window.innerHeight - rect.top + 6, left: rect.left }
  return (
    <div
      ref={listRef}
      role="listbox"
      aria-label={heading}
      className="ui-pop fixed z-[70] max-h-[300px] w-[260px] overflow-y-auto rounded-lg border border-hairline bg-canvas p-1 shadow-xl"
      style={style}
      onMouseDown={(e) => e.preventDefault()}
    >
      <div className="px-2 pb-1 pt-1.5 text-[11px] text-muted-soft">{heading}</div>
      {items.map((it, i) => {
        const Icon = it.icon
        return (
          <button
            key={it.id}
            type="button"
            role="option"
            aria-selected={i === index}
            data-active={i === index}
            onMouseEnter={() => setIndex(i)}
            onClick={() => command(it)}
            className={`flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left ${i === index ? 'bg-surface-strong' : ''}`}
          >
            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-hairline bg-canvas text-body">
              <Icon className="h-4 w-4" strokeWidth={1.8} />
            </span>
            <span className="min-w-0">
              <span className="block text-[13px] text-ink">{it.title}</span>
              <span className="block truncate text-[11px] text-muted">{it.hint}</span>
            </span>
          </button>
        )
      })}
    </div>
  )
}
