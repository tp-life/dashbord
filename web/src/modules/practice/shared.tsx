import { type Tone } from '../../ui/kit'

export const REASON_LABEL: Record<string, string> = {
  daily: '每日一题',
  review: '到期复习',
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
}

export function renderClozeFront(front: string, cloze: number, revealed: boolean): string {
  if (!cloze) return front
  return front.replace(/\{\{c(\d+)::([^}]+)\}\}/g, (_, idxStr, content) => {
    const idx = Number(idxStr)
    if (idx === cloze) {
      return revealed ? `【${content}】` : '[ ... ]'
    }
    return content
  })
}

/** Self-evaluation grades of a problem attempt. */
export const GRADE_LABEL: Record<string, string> = { easy: '秒杀', good: '有卡顿', hard: '看了提示', again: '没做出' }
