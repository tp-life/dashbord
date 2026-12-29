/*
 * 学习's frontend contract: the capability other modules call for 生成卡片, and the slot 源码 renders
 * its views into (学习 and 源码 share one entry). Types only (`import type … from
 * '@workbench-modules/practice/contract'`); `.v1` payloads only ever gain optional fields.
 */

/** Where generated cards come from. */
export type PracticeCardSource = 'note' | 'rss' | 'hot' | 'video' | 'codelab' | 'interview' | 'collect' | 'book' | 'manual'

export interface PracticeFrontendCapabilities {
  /** Opens 生成知识卡片 for a text (AI drafts the cards, the user picks and saves); resolves when it closes. */
  'practice.generate_cards.v1': {
    req: { title: string; text: string; source_kind: PracticeCardSource; source_id?: string; source_url?: string }
    /** 旧提供方可能无字段。只有显式为真才表示用户已确认并完成保存。 */
    res: { saved?: boolean }
  }
}

/** Slots practice declares (`panel` slots). */
export type PracticeSlotId =
  /** 源码's views inside 学习 (one contribution per view; `when` picks it by payload.view). */
  'practice.codelab.views'

/** Payload of `practice.codelab.views`. */
export type PracticeCodelabPayload =
  | {
      view: 'repos'
      rev: number
      addOpen: boolean
      onOpenAdd: () => void
      onCloseAdd: () => void
      onOpen: (repoId: string) => void
      onOpenSettings: () => void
      onReload: () => void
    }
  | { view: 'recommended'; onAdded: (repo: { id: string; cloned?: boolean }) => void }
  | { view: 'reader'; repoId: string; start?: { file: string; line?: number }; rev: number; onBack: () => void; onReload: () => void }
