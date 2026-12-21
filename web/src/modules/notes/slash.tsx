import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject } from 'react'
import { Extension, type Editor, type Range } from '@tiptap/core'
import Suggestion, { type SuggestionMatch, type Trigger } from '@tiptap/suggestion'
import { PluginKey } from '@tiptap/pm/state'
import { toDateInput } from '@workbench-modules/schedule/dates'
import { insertCalendar } from './rich'
import {
  BookmarkPlus,
  CalendarClock,
  CalendarDays,
  CalendarRange,
  CheckSquare,
  ClipboardList,
  Clock,
  Code2,
  FilePlus2,
  FileText,
  Heading1,
  Heading2,
  Heading3,
  ImageIcon,
  Images,
  Link2,
  List,
  ListChecks,
  ListOrdered,
  Mic,
  Minus,
  Newspaper,
  NotebookPen,
  Paperclip,
  Pilcrow,
  Quote,
  ShieldAlert,
  Sparkles,
  Table2,
  TrendingUp,
  Workflow,
  type LucideIcon,
} from 'lucide-react'

/*
 * Notion-style "/" & "／" block menu + "@" date/event menu:
 * - Supports "/" right after Chinese text/punctuation (not only after space) and full-width "／".
 * - Remembers top 3 recently used slash items in browser localStorage.
 *   Explicitly excluded from multi-device sync (local editor UX preference, not persisted in SQLite).
 */

export interface SlashItem {
  id: string
  title: string
  hint: string
  icon: LucideIcon
  keywords: string
  /** Optional section header shown above the first item of each contiguous group. */
  group?: string
  /** Optional compact right-side badge (e.g. shortcut or action hint). */
  badge?: string
  run: (editor: Editor, range: Range) => void
}

export interface SlashState {
  items: SlashItem[]
  rect: DOMRect | null
  command: (item: SlashItem) => void
}

const RECENT_SLASH_KEY = 'dashbord_note_recent_slash'
const MAX_RECENT_SLASH = 3

export function loadRecentSlashIds(): string[] {
  try {
    const raw = JSON.parse(localStorage.getItem(RECENT_SLASH_KEY) || '[]')
    if (Array.isArray(raw)) return raw.filter((x): x is string => typeof x === 'string').slice(0, MAX_RECENT_SLASH)
  } catch {
    // ignore
  }
  return []
}

export function recordRecentSlash(id: string) {
  if (!id) return
  const next = [id, ...loadRecentSlashIds().filter((x) => x !== id)].slice(0, MAX_RECENT_SLASH)
  try {
    localStorage.setItem(RECENT_SLASH_KEY, JSON.stringify(next))
  } catch {
    // ignore
  }
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

function formatNow(d = new Date()): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

function formatTime(d = new Date()): string {
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

function taskItemNode(text: string) {
  return {
    type: 'taskItem',
    attrs: { checked: false },
    content: [{ type: 'paragraph', content: text ? [{ type: 'text', text }] : [] }],
  }
}

function bulletItemNode(label: string, body = '') {
  const content: any[] = [{ type: 'text', text: label, marks: [{ type: 'bold' }] }]
  if (body) content.push({ type: 'text', text: body })
  return {
    type: 'listItem',
    content: [{ type: 'paragraph', content }],
  }
}

export function slashItems(extra: {
  /** Opens the "[[" menu to link another note. */
  linkNote?: (editor: Editor, range: Range) => void
  newSubPage?: (editor: Editor, range: Range) => void
  insertImage?: (editor: Editor, range: Range) => void
  insertImageLink?: (editor: Editor, range: Range) => void
  insertVoice?: (editor: Editor, range: Range) => void
  insertFile?: (editor: Editor, range: Range) => void
  insertDate?: (editor: Editor, range: Range) => void
  insertEvent?: (editor: Editor, range: Range) => void
  /** Market integration: embed an asset's live price and trend chart. */
  insertMarket?: (editor: Editor, range: Range) => void
  /** Reader integration: quote an article / insert an AI summary of one. */
  insertArticle?: (editor: Editor, range: Range, mode: 'quote' | 'summary') => void
  /** Collect integration: pick a collect item and embed it as a block. */
  insertCollect?: (editor: Editor, range: Range) => void
  /** Assets integration: pick an image/video/audio/file from 素材中心. */
  insertAsset?: (editor: Editor, range: Range) => void
  /** Self-warning integration: create a linked warning and insert a warning block (hidden on locked notes). */
  insertWarning?: (editor: Editor, range: Range) => void
  /** Practice integration: generate candidate knowledge cards from selected/current text. */
  generateCards?: (editor: Editor, range: Range) => void
  /** Excalidraw board (flowchart, architecture, UML, ER). */
  insertDiagram?: (editor: Editor, range: Range) => void
  /** Mermaid fenced code block with live Feishu preview. */
  insertMermaid?: (editor: Editor, range: Range) => void
  /** AI diagram generator dialog (board or Mermaid). */
  insertAiDiagram?: (editor: Editor, range: Range) => void
}): SlashItem[] {
  const chain = (e: Editor, r: Range) => e.chain().focus().deleteRange(r)
  const items: SlashItem[] = [
    {
      id: 'p',
      title: '正文',
      hint: '普通段落',
      icon: Pilcrow,
      keywords: 'text paragraph zw 正文 段落',
      group: '基础块',
      run: (e, r) => chain(e, r).setParagraph().run(),
    },
    {
      id: 'h1',
      title: '标题 1',
      hint: '大标题',
      icon: Heading1,
      keywords: 'h1 heading bt 标题 一级',
      group: '基础块',
      run: (e, r) => chain(e, r).setHeading({ level: 1 }).run(),
    },
    {
      id: 'h2',
      title: '标题 2',
      hint: '中标题',
      icon: Heading2,
      keywords: 'h2 heading bt 标题 二级',
      group: '基础块',
      run: (e, r) => chain(e, r).setHeading({ level: 2 }).run(),
    },
    {
      id: 'h3',
      title: '标题 3',
      hint: '小标题',
      icon: Heading3,
      keywords: 'h3 heading bt 标题 三级',
      group: '基础块',
      run: (e, r) => chain(e, r).setHeading({ level: 3 }).run(),
    },
    {
      id: 'todo',
      title: '待办列表',
      hint: '可勾选的任务（行首输入 【】 也可触发）',
      icon: CheckSquare,
      keywords: 'todo task check db 待办 任务 清单',
      group: '基础块',
      run: (e, r) => chain(e, r).toggleTaskList().run(),
    },
    {
      id: 'ul',
      title: '无序列表',
      hint: '圆点列表',
      icon: List,
      keywords: 'ul bullet list lb 列表 无序',
      group: '基础块',
      run: (e, r) => chain(e, r).toggleBulletList().run(),
    },
    {
      id: 'ol',
      title: '有序列表',
      hint: '编号列表',
      icon: ListOrdered,
      keywords: 'ol ordered number list yx 列表 有序 编号',
      group: '基础块',
      run: (e, r) => chain(e, r).toggleOrderedList().run(),
    },
    {
      id: 'quote',
      title: '引用',
      hint: '引用一段文字（行首输入 》 也可触发）',
      icon: Quote,
      keywords: 'quote blockquote yy 引用',
      group: '基础块',
      run: (e, r) => chain(e, r).toggleBlockquote().run(),
    },
    {
      id: 'code',
      title: '代码块',
      hint: '命令、配置、代码',
      icon: Code2,
      keywords: 'code pre dm 代码 命令 shell',
      group: '基础块',
      run: (e, r) => chain(e, r).toggleCodeBlock().run(),
    },
    {
      id: 'table',
      title: '表格',
      hint: '3 × 3 表格',
      icon: Table2,
      keywords: 'table bg 表格',
      group: '基础块',
      run: (e, r) => chain(e, r).insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(),
    },
    {
      id: 'hr',
      title: '分割线',
      hint: '水平分隔（行首输入 —— 也可触发）',
      icon: Minus,
      keywords: 'hr divider line fgx 分割 分隔',
      group: '基础块',
      run: (e, r) => chain(e, r).setHorizontalRule().run(),
    },
  ]

  // Diagrams & visual charts
  if (extra.insertDiagram)
    items.push({
      id: 'diagram',
      title: '流程图 / 架构图画板',
      hint: 'Excalidraw 画板，内置架构图、UML、流程图图形库',
      icon: Workflow,
      keywords: 'diagram flowchart architecture er uml excalidraw draw board lct jgt gxt hb 画板 绘图 流程图 架构图 关系图 泳道 类图 时序图 白板',
      group: '绘图与图表',
      run: extra.insertDiagram,
    })
  if (extra.insertMermaid)
    items.push({
      id: 'mermaid',
      title: 'Mermaid 文本绘图',
      hint: '代码驱动流程图、时序图、状态图、思维导图，支持一键转画板',
      icon: Code2,
      keywords: 'mermaid chart sequence mindmap wbht 文本绘图 时序图 状态图 思维导图',
      group: '绘图与图表',
      run: extra.insertMermaid,
    })
  if (extra.insertAiDiagram)
    items.push({
      id: 'ai-diagram',
      title: 'AI 智能绘图',
      hint: '一句话描述自动生成可编辑架构图 / 流程图',
      icon: Sparkles,
      keywords: 'ai diagram generate flow arch ai绘图 智能画图 自动生成流程图 架构图',
      group: '绘图与图表',
      run: extra.insertAiDiagram,
    })

  // Schedule, date & time items
  if (extra.insertEvent)
    items.push({
      id: 'event',
      title: '日程',
      hint: '新建或插入日程（也可按 ⌘⇧E 或输入 @）',
      icon: CalendarClock,
      keywords: 'event schedule reminder rc tx 日程 提醒 会议 安排',
      group: '日程与时间',
      run: extra.insertEvent,
    })
  if (extra.insertDate)
    items.push({
      id: 'date',
      title: '日期',
      hint: '插入日期标签，也可直接输入 @明天',
      icon: CalendarDays,
      keywords: 'date day rq 日期 今天 明天',
      group: '日程与时间',
      run: extra.insertDate,
    })
  items.push(
    {
      id: 'now',
      title: '当前时间',
      hint: '插入当前日期与时间（YYYY-MM-DD HH:mm）',
      icon: Clock,
      keywords: 'now datetime timestamp sj rq 时间 日期 当前 此刻',
      group: '日程与时间',
      badge: formatTime(),
      run: (e, r) => chain(e, r).insertContent(formatNow() + ' ').run(),
    },
    {
      id: 'time',
      title: '仅时间',
      hint: '插入当前时刻（HH:mm）',
      icon: Clock,
      keywords: 'time hm sj 时刻 几点 现在',
      group: '日程与时间',
      run: (e, r) => chain(e, r).insertContent(formatTime() + ' ').run(),
    },
    {
      id: 'cal-week',
      title: '日历 · 本周',
      hint: '实时显示本周日程',
      icon: CalendarRange,
      keywords: 'calendar week rl bz 日历 本周 周视图',
      group: '日程与时间',
      run: (e, r) => insertCalendar(e, 'week', r),
    },
    {
      id: 'cal-month',
      title: '日历 · 本月',
      hint: '月历格子',
      icon: CalendarDays,
      keywords: 'calendar month rl by 日历 本月 月视图 月历',
      group: '日程与时间',
      run: (e, r) => insertCalendar(e, 'month', r),
    },
    {
      id: 'cal-upcoming',
      title: '日历 · 未来 7 天',
      hint: '只列有安排的日子',
      icon: CalendarClock,
      keywords: 'calendar agenda upcoming rl wl 日历 未来 议程',
      group: '日程与时间',
      run: (e, r) => insertCalendar(e, 'upcoming', r),
    },
  )

  // Quick note templates
  items.push(
    {
      id: 'tpl-meeting',
      title: '会议纪要模板',
      hint: '参会人、讨论要点、结论与行动待办',
      icon: NotebookPen,
      keywords: 'template meeting hyjy hy 模板 会议 纪要 记录',
      group: '常用模板',
      run: (e, r) =>
        chain(e, r)
          .insertContent([
            {
              type: 'heading',
              attrs: { level: 2 },
              content: [{ type: 'text', text: '会议纪要 · ' }, { type: 'dateChip', attrs: { date: toDateInput(new Date()) } }],
            },
            {
              type: 'bulletList',
              content: [bulletItemNode('参会人：', ' '), bulletItemNode('议题：', ' ')],
            },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '讨论要点与结论' }] },
            { type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph' }] }] },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '后续行动' }] },
            { type: 'taskList', content: [taskItemNode(''), taskItemNode('')] },
          ])
          .run(),
    },
    {
      id: 'tpl-daily',
      title: '日报模板',
      hint: '今日完成、进行中、明日计划与阻塞',
      icon: ClipboardList,
      keywords: 'template daily rb 模板 日报 每日 工作',
      group: '常用模板',
      run: (e, r) =>
        chain(e, r)
          .insertContent([
            {
              type: 'heading',
              attrs: { level: 2 },
              content: [{ type: 'text', text: '日报 · ' }, { type: 'dateChip', attrs: { date: toDateInput(new Date()) } }],
            },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '今日完成' }] },
            { type: 'taskList', content: [taskItemNode('')] },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '明日计划' }] },
            { type: 'taskList', content: [taskItemNode('')] },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '风险 / 待协调' }] },
            { type: 'paragraph' },
          ])
          .run(),
    },
    {
      id: 'tpl-weekly',
      title: '周报模板',
      hint: '本周成果、关键进展、下周计划',
      icon: FileText,
      keywords: 'template weekly zb 模板 周报 总结',
      group: '常用模板',
      run: (e, r) =>
        chain(e, r)
          .insertContent([
            {
              type: 'heading',
              attrs: { level: 2 },
              content: [{ type: 'text', text: '周报 · ' }, { type: 'dateChip', attrs: { date: toDateInput(new Date()) } }],
            },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '本周核心成果' }] },
            { type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph' }] }] },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '下周重点计划' }] },
            { type: 'taskList', content: [taskItemNode(''), taskItemNode('')] },
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '风险与需要支持' }] },
            { type: 'paragraph' },
          ])
          .run(),
    },
    {
      id: 'tpl-checklist',
      title: '待办清单',
      hint: '带标题的 3 项任务清单骨架',
      icon: ListChecks,
      keywords: 'template checklist dbqd qd 模板 清单 待办 检查',
      group: '常用模板',
      run: (e, r) =>
        chain(e, r)
          .insertContent([
            { type: 'heading', attrs: { level: 3 }, content: [{ type: 'text', text: '待办清单' }] },
            { type: 'taskList', content: [taskItemNode(''), taskItemNode(''), taskItemNode('')] },
          ])
          .run(),
    },
  )

  // Media & integrations
  if (extra.insertImage)
    items.push({
      id: 'img',
      title: '上传图片',
      hint: '从电脑选择，也可直接粘贴或拖入',
      icon: ImageIcon,
      keywords: 'image img upload tp sc 图片 上传',
      group: '媒体与引用',
      run: extra.insertImage,
    })
  if (extra.insertImageLink)
    items.push({
      id: 'imglink',
      title: '图片链接',
      hint: '插入网络图片地址',
      icon: Link2,
      keywords: 'image img link url tp lj 图片 链接',
      group: '媒体与引用',
      run: extra.insertImageLink,
    })
  if (extra.insertVoice)
    items.push({
      id: 'voice',
      title: '录制语音',
      hint: '录音备忘或上传本地音频文件，支持随时回放',
      icon: Mic,
      keywords: 'voice audio record mic mp3 wav m4a yuyin luyin yy ly 语音 录音 音频 声音',
      group: '媒体与引用',
      run: extra.insertVoice,
    })
  if (extra.insertFile)
    items.push({
      id: 'file',
      title: '保存文件',
      hint: '上传任意文件作为附件保存（单文件最大 100 MB，也支持直接拖入）',
      icon: Paperclip,
      keywords: 'file attach attachment pdf zip doc wj fj 文件 附件 保存 上传',
      group: '媒体与引用',
      run: extra.insertFile,
    })
  if (extra.insertMarket)
    items.push({
      id: 'market',
      title: '行情走势',
      hint: '引用某个资产的实时价格与走势图',
      icon: TrendingUp,
      keywords: 'market stock crypto quote chart kline hq zs gp jg zc 行情 走势 股票 加密 资产 价格 K线 引用',
      group: '媒体与引用',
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
        group: '媒体与引用',
        run: (e, r) => insertArticle(e, r, 'quote'),
      },
      {
        id: 'ai-summary',
        title: 'AI 摘要',
        hint: '为阅读里的一篇文章生成摘要并插入',
        icon: Sparkles,
        keywords: 'ai summary zy 摘要 总结 文章',
        group: '媒体与引用',
        run: (e, r) => insertArticle(e, r, 'summary'),
      },
    )
  }
  if (extra.insertAsset)
    items.push({
      id: 'asset',
      title: '素材中心',
      hint: '从素材中心挑选图片、视频或音频插入（支持 CDN 预设）',
      icon: Images,
      keywords: 'asset assets media sucai tuchuang oss 素材 素材中心 图床 图片 视频 音频',
      group: '媒体与引用',
      run: extra.insertAsset,
    })
  if (extra.insertCollect)
    items.push({
      id: 'collect',
      title: '收藏',
      hint: '从收藏里选一条，嵌入为卡片（随收藏更新）',
      icon: BookmarkPlus,
      keywords: 'collect bookmark favorite sc shoucang 收藏 书签 摘抄 引用',
      group: '媒体与引用',
      run: extra.insertCollect,
    })
  if (extra.linkNote)
    items.push({
      id: 'notelink',
      title: '链接到笔记',
      hint: '搜索并插入其他笔记的链接（也可直接输入 [[ ）',
      icon: Link2,
      keywords: 'link note backlink lj sl bj 链接 双链 笔记 引用',
      group: '媒体与引用',
      run: extra.linkNote,
    })
  if (extra.newSubPage)
    items.push({
      id: 'page',
      title: '子页面',
      hint: '在此页下新建页面并插入链接',
      icon: FilePlus2,
      keywords: 'page sub zym 页面 子页面',
      group: '媒体与引用',
      run: extra.newSubPage,
    })
  if (extra.insertWarning) {
    items.push({
      id: 'warning',
      title: '警示',
      hint: '创建一条自我警示并嵌入警示块（同步显示到首页）',
      icon: ShieldAlert,
      keywords: 'warning alert jingshi 警示 提醒 自我警示',
      group: '引用与协作',
      run: extra.insertWarning,
    })
  }
  if (extra.generateCards) {
    items.push({
      id: 'cards',
      title: '生成知识卡片',
      hint: '用 AI 从当前内容提炼候选复习卡片',
      icon: Sparkles,
      keywords: 'card flashcard anki kapian 卡片 知识卡片 复习',
      group: '引用与协作',
      run: extra.generateCards,
    })
  }
  return items
}

export function filterSlash(items: SlashItem[], query: string): SlashItem[] {
  const q = query.trim().toLowerCase()
  if (!q) {
    const recentIds = loadRecentSlashIds()
    if (!recentIds.length) return items
    const byId = new Map(items.map((it) => [it.id, it]))
    const recent: SlashItem[] = []
    for (const id of recentIds) {
      const it = byId.get(id)
      if (it) recent.push({ ...it, group: '最近常用' })
    }
    if (!recent.length) return items
    const recentSet = new Set(recent.map((r) => r.id))
    return [...recent, ...items.filter((it) => !recentSet.has(it.id))]
  }
  return items
    .filter((i) => i.title.toLowerCase().includes(q) || i.keywords.toLowerCase().includes(q) || i.id.toLowerCase().includes(q))
    .map((i) => ({ ...i, group: undefined }))
}

/**
 * Matches "/" or full-width "／" at line start, after whitespace, or after Chinese text/punctuation,
 * while ignoring ASCII URLs and paths like "https://..." or "foo/bar".
 */
export function findSlashMatch(config: Trigger): SuggestionMatch {
  const { $position } = config
  const blockStart = $position.start()
  const textBefore = $position.parent.textBetween(0, $position.parentOffset, '\ufffc', '\ufffc')
  if (!textBefore) return null

  const idx = Math.max(textBefore.lastIndexOf('/'), textBefore.lastIndexOf('／'))
  if (idx < 0) return null

  const triggerChar = textBefore[idx]
  const query = textBefore.slice(idx + 1)
  if (/\s/.test(query) || query.includes('\ufffc')) return null

  if (idx > 0) {
    const prev = textBefore[idx - 1]
    // For ASCII "/", avoid firing inside URLs/paths (e.g. "http://", "a/b", "v1/api").
    if (triggerChar === '/' && /[A-Za-z0-9:/.\\_-]/.test(prev)) return null
  }

  const from = blockStart + idx
  const to = $position.pos
  return {
    range: { from, to },
    query,
    text: textBefore.slice(idx),
  }
}

/**
 * Matches "@" (or full-width "＠") for the unified date + schedule menu, allowing spaces inside
 * natural-language queries like "@明天 15:00 评审会", while ignoring email addresses like "a@b.com".
 */
export function findAtMatch(config: Trigger): SuggestionMatch {
  const { $position } = config
  const blockStart = $position.start()
  const textBefore = $position.parent.textBetween(0, $position.parentOffset, '\ufffc', '\ufffc')
  if (!textBefore) return null

  const idx = Math.max(textBefore.lastIndexOf('@'), textBefore.lastIndexOf('＠'))
  if (idx < 0) return null

  if (idx > 0) {
    const prev = textBefore[idx - 1]
    if (/[A-Za-z0-9._%+-]/.test(prev)) return null
  }

  const query = textBefore.slice(idx + 1)
  if (query.length > 42 || query.includes('\ufffc') || /\s{2,}/.test(query)) return null

  return {
    range: { from: blockStart + idx, to: $position.pos },
    query,
    text: textBefore.slice(idx),
  }
}

export const SlashCommand = Extension.create<{
  /** Trigger character and plugin key (one extension instance per trigger). */
  char: string
  key: string
  /** Characters allowed before the trigger (null: any). */
  prefixes: string[] | null
  allowSpaces: boolean
  trackRecent: boolean
  findMatch?: (config: Trigger) => SuggestionMatch
  items: (query: string) => SlashItem[]
  onState: (s: SlashState | null) => void
  /** Called with keys pressed while the menu is open (a function, not a ref: options are deep-merged copies). */
  onKey: (e: KeyboardEvent) => boolean
}>({
  name: 'slashCommand',
  // Above the list / paragraph keymaps so Enter picks a menu item instead of splitting the block.
  priority: 1000,
  addOptions() {
    return {
      char: '/',
      key: 'slashCommand',
      prefixes: [' '],
      allowSpaces: false,
      trackRecent: false,
      findMatch: undefined,
      items: () => [],
      onState: () => {},
      onKey: () => false,
    }
  },
  addProseMirrorPlugins() {
    const opts = this.options
    return [
      Suggestion<SlashItem, SlashItem>({
        editor: this.editor,
        char: opts.char,
        pluginKey: new PluginKey(opts.key),
        allowedPrefixes: opts.prefixes,
        allowSpaces: opts.allowSpaces,
        findSuggestionMatch: opts.findMatch,
        // Do not open inside code blocks, where "/" or "@" is just code.
        allow: ({ state, range }) => !state.doc.resolve(range.from).parent.type.spec.code,
        items: ({ query }) => opts.items(query),
        command: ({ editor, range, props }) => {
          if (opts.trackRecent) recordRecentSlash(props.id)
          props.run(editor, range)
        },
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
export function SlashMenu({
  state,
  keyHandler,
  heading = '插入块',
  width = 276,
}: {
  state: SlashState
  keyHandler: MutableRefObject<((e: KeyboardEvent) => boolean) | null>
  heading?: string
  width?: number
}) {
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
  const effWidth = Math.min(width, window.innerWidth - 16)
  const below = rect.bottom + 330 < window.innerHeight
  const left = Math.max(8, Math.min(rect.left, window.innerWidth - effWidth - 8))
  const style = below ? { top: rect.bottom + 6, left, width: effWidth } : { bottom: window.innerHeight - rect.top + 6, left, width: effWidth }
  const hasGroups = items.some((it) => !!it.group)
  let prevGroup: string | undefined

  return (
    <div
      ref={listRef}
      role="listbox"
      aria-label={heading}
      className="ui-pop fixed z-[70] max-h-[320px] overflow-y-auto rounded-lg border border-hairline bg-canvas p-1 shadow-xl"
      style={style}
      onMouseDown={(e) => e.preventDefault()}
    >
      {!hasGroups && <div className="px-2 pb-1 pt-1.5 text-[11px] text-muted-soft">{heading}</div>}
      {items.map((it, i) => {
        const Icon = it.icon
        const showGroup = hasGroups && it.group && it.group !== prevGroup
        if (it.group) prevGroup = it.group
        return (
          <div key={it.id + ':' + (it.group || '')}>
            {showGroup && (
              <div className={`px-2 pb-1 text-[11px] font-medium text-muted-soft ${i > 0 ? 'mt-1.5 border-t border-hairline-soft pt-2' : 'pt-1'}`}>
                {it.group}
              </div>
            )}
            <button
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
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5">
                  <span className="truncate text-[13px] text-ink">{it.title}</span>
                  {it.badge && <span className="ml-auto shrink-0 rounded bg-surface px-1.5 py-0.5 font-mono text-[10.5px] text-muted">{it.badge}</span>}
                </span>
                <span className="block truncate text-[11px] text-muted">{it.hint}</span>
              </span>
            </button>
          </div>
        )
      })}
    </div>
  )
}
