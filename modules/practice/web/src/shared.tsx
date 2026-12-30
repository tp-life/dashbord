import { type Tone } from './runtime'

export const REASON_LABEL: Record<string, string> = {
  daily: '每日一题',
  planned: '已采纳',
  review: '到期复习',
  list: '题单推进',
  weak_tag: '薄弱题型',
}

export const DIFF_META: Record<string, { label: string; tone: Tone }> = {
  Easy: { label: '简单', tone: 'ok' },
  Medium: { label: '中等', tone: 'warn' },
  Hard: { label: '困难', tone: 'error' },
}

export const CARD_KIND_LABEL: Record<string, string> = {
  qa: '问答',
  cloze: '填空',
  concept: '概念',
}

export const CARD_STATUS_META: Record<string, { label: string; tone: Tone }> = {
  pending: { label: '待确认', tone: 'warn' },
  active: { label: '学习中', tone: 'info' },
  suspended: { label: '已暂停', tone: 'neutral' },
  mastered: { label: '已掌握', tone: 'ok' },
  withdrawn: { label: '已收回', tone: 'neutral' },
}

export function renderClozeFront(front: string, cloze: number, revealed: boolean): string {
  if (!cloze) return front
  return front.replace(/\{\{c(\d+)::([^}]+)\}\}/g, (_, idxStr, content: string) => {
    const [answer, hint] = content.split('::') // {{c1::answer::hint}}, as in Anki
    if (Number(idxStr) !== cloze) return answer
    return revealed ? `【${answer}】` : `［ ${hint || '…'} ］`
  })
}

/** Self-evaluation grades of a problem attempt. */
export const GRADE_LABEL: Record<string, string> = { easy: '秒杀', good: '有卡顿', hard: '看了提示', again: '没做出' }

/** Where a card was made from (cards written by hand have no entry). */
export const CARD_SOURCE_LABEL: Record<string, string> = {
  note: '笔记',
  rss: '阅读',
  video: '视频',
  hot: '热点',
  collect: '收藏',
  codelab: '源码',
  book: '书架',
  interview: '模拟面试',
  card_pack: '卡包导入',
}

export function formatDuration(s: number): string {
  if (s < 60) return `${s} 秒`
  const m = Math.round(s / 60)
  return m < 60 ? `${m} 分钟` : `${Math.floor(m / 60)} 小时 ${m % 60} 分`
}

/** Slugs out of pasted text: separators of any kind, and whole problem links are fine too. */
export function parseSlugs(text: string): string[] {
  const slugs = text
    .split(/[\s,，;；]+/)
    .map((s) => (s.match(/\/problems\/([^/?#]+)/)?.[1] || s).trim().toLowerCase())
    .filter((s) => /^[a-z0-9-]+$/.test(s))
  return [...new Set(slugs)]
}

export const errText = (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback)

/** newID 无参数，返回符合 UUID v4 格式的字符串。局域网 HTTP 下也可使用浏览器随机源，缺失时抛错。 */
export function newID(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  return Array.from(bytes, (b, i) => ([4, 6, 8, 10].includes(i) ? '-' : '') + b.toString(16).padStart(2, '0')).join('')
}
