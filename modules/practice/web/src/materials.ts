// 学习资料的页面协议。只使用学习服务返回的可见目标和用户自己录入的参考位置，不查询来源模块私有数据。
import type { MediaOutline } from './mediaChapters'
import type { MediaClip, PlaybackPoint } from './mediaTimeline'

export const formats = {
  book: '书籍', pdf: 'PDF', markdown: 'Markdown', word: 'Word', ppt: 'PPT', txt: 'TXT', epub: 'EPUB',
  web: '网页', rss: 'RSS', bookmark: '收藏', tutorial: '官方教程', video: '视频', audio: '音频',
  course: '在线课程', podcast: '播客', repository: '仓库', snippet: '代码片段', note: '笔记',
  excerpt: '摘录', qa: '问答', bank: '题库', deck: '卡包', route: '路线', other: '其他',
}
export const progress = { new: '未开始', reading: '学习中', done: '已学完' }
export type Format = keyof typeof formats
export type Source = {
  repo?: string; mark?: string; stamp?: string
  format: Format; origin: string; url: string; edition: string; anchor: string; page: number
  start_ms: number; end_ms: number; path: string; symbol: string; line: number; last_line: number
}
export type Link = { goal: string; node: string }
export type Target = Link & { title: string; step: string; subject: string }
export type Material = {
  outline?: MediaOutline
  title: string; subject: string; tags: string[]; links: Link[]; source: Source
  progress: { state: keyof typeof progress; resume: string; point?: PlaybackPoint }
}
export type Citation = { card: string; heads: string[]; conflict: boolean }
export type Revision = { match?: { source: string; reject?: boolean }; match_ref?: string; import_key?: string; undo_import?: boolean; citation?: { card: string; detach: boolean; section?: string; clip?: MediaClip }; id: string; at: number; seq: number; value: Material; removed: boolean }
export type Item = {
  material: string; heads: string[]; citations?: Citation[]; history: Revision[]; value: Material
  status: 'active' | 'removed' | 'conflict' | 'incomplete'
}
export type Shelf = {
  items: Item[]; targets: Target[]
  candidates?: { alias?: boolean; reason: string; members: string[] }[]
  comparisons?: { rejected?: boolean; hidden_pair?: string[]; id: string; keep: string; source: string; removed: boolean; undone: boolean; reason?: string }[]
  match_missing?: boolean
}
export type Seed = Link & { title: string; subject: string; anchor: string }

/** group 接收资料格式，返回对应定位控件组。未知格式只接受手填文字，不猜测解析能力，无外部错误。 */
export function group(format: Format) {
  if (['video', 'audio', 'course', 'podcast'].includes(format)) return 'media'
  if (['repository', 'snippet'].includes(format)) return 'code'
  if (['book', 'pdf', 'markdown', 'word', 'ppt', 'txt', 'epub'].includes(format)) return 'document'
  return 'text'
}

/** blankSource 接收格式，返回独立的空定位。类型切换时清除不适用的行号或时间，不保留隐藏字段，无异常。 */
export function blankSource(format: Format): Source {
  return { format, origin: '', url: '', edition: '', anchor: '', page: 0, start_ms: 0, end_ms: 0, path: '', symbol: '', line: 0, last_line: 0 }
}

/** newMaterial 接收可选路线引用，返回尚未写入的资料。只预填用户已有的定位，原步骤内容保持不变，无错误。 */
export function newMaterial(seed?: Seed): Material {
  return {
    title: seed?.title ?? '', subject: seed?.subject ?? '', tags: [], links: seed ? [{ goal: seed.goal, node: seed.node }] : [],
    source: { ...blankSource(seed ? 'other' : 'web'), anchor: seed?.anchor ?? '' },
    progress: { state: 'new', resume: '' },
  }
}

/** keyOf 接收目标和步骤引用，返回不会因分隔符碰撞而串线的键，无异常。 */
export function keyOf(link: Link) { return JSON.stringify([link.goal, link.node]) }

/** targetTitle 接收完整目标或悬空引用，返回可读名称，已回收的目标仅显示短编号，无错误。 */
export function targetTitle(link: Link, target?: Target) {
  return target ? target.title + ' · ' + (target.step || '整个目标') : '关联不可用 · ' + link.goal.slice(0, 8) + (link.node ? ' / ' + link.node.slice(0, 8) : '')
}

/** locationOf 接收手填来源，返回可检索的版本与位置说明。起点为零且有终点时明确显示从头开始，不显示未填写的页码，无外部错误。 */
export function locationOf(s: Source) {
  // 通用说明也会供路线、拆解等界面使用，避免把编号或指纹片段复制进公开资料。
  if (s.mark) return s.format === 'bookmark' ? '收藏标记' : s.format === 'book' ? '书中标记' : '文章划线'
  const time = s.start_ms || s.end_ms ? s.start_ms + ' 毫秒' + (s.end_ms ? ' 至 ' + s.end_ms + ' 毫秒' : '') : ''
  const lines = s.line ? '第 ' + s.line + (s.last_line ? '–' + s.last_line : '') + ' 行' : ''
  return [s.origin, s.edition, s.anchor, s.page && '第 ' + s.page + ' 页', time, s.path, s.symbol, lines].filter(Boolean).join(' · ')
}

/** externalLink 接收手填来源，返回仅由用户点击打开的网页地址，非法地址返回空。保留已有片段，禁止根据仓库名称拼接第三方私有路由。 */
export function externalLink(s: Source) {
  try {
    const url = new URL(s.url)
    if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password) return ''
    if (!url.hash) {
      if (s.format === 'pdf' && s.page) url.hash = 'page=' + s.page
      if (['video', 'audio'].includes(s.format) && (s.start_ms || s.end_ms)) url.hash = 't=' + s.start_ms / 1000 + (s.end_ms ? ',' + s.end_ms / 1000 : '')
    }
    return url.href
  } catch { return '' }
}

/** comparableAddress 接收用户输入的公开定位，返回用于登记提示的比较值。解析失败返回空，不请求网页。
 * 仅去除明确的位置参数，文章编号与路由片段保留。最终整理仍由服务端重新核对。
 */
function comparableAddress(raw: string) {
  try {
    const link = new URL(raw)
    if (!['http:', 'https:'].includes(link.protocol) || link.username || link.password) return ''
    if (/^#(page|t)=/.test(link.hash)) link.hash = ''
    link.searchParams.delete('t')
    link.searchParams.sort()
    return link.href
  } catch { return '' }
}

/** similarMaterials 接收待登记的 Material 和当前书目列表，返回可能重复的有效资料。只提醒用户核对，无外部错误或写入。 */
export function similarMaterials(value: Material, items: Item[]) {
  const source = value.source
  const url = comparableAddress(source.url)
  /** title 接收标题字符串，返回统一大小写和空白的比较值。保留版号、标点和数字，无异常。 */
  function title(s: string) { return s.toLowerCase().trim().replace(/\s+/g, ' ') }
  const name = title(value.title)
  return items.filter(item => {
    const old = item.value.source
    return item.status === 'active' && ((name && title(item.value.title) === name) ||
      (url && comparableAddress(old.url) === url) ||
      (source.mark && source.mark === old.mark && source.format === old.format) ||
      (source.path && (source.repo || source.origin.trim()) && (source.repo ? source.repo === old.repo : !old.repo && source.origin.trim() === old.origin.trim()) && source.path === old.path && source.symbol === old.symbol))
  })
}
