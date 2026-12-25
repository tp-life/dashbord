/*
 * 热点's frontend contract (docs/plans/service-registry-architecture.md Phase 3B). Other modules import
 * it type-only (`import type … from '@workbench-modules/hot/contract'`).
 */

/** Slots 热点 declares. */
export type HotSlotId = 'hot.item.actions'

/** Payload of hot.item.actions: the hot item (cluster) open in the detail drawer. */
export interface HotItemPayload {
  clusterId: string
  title: string
  /** The item's link ('' when it has none). */
  url: string
  desc: string
  /** Where it trends, e.g. 「热点 · 微博、知乎」. */
  sourceLabel: string
  /** Title, description and the AI analysis shown so far (for card generation). */
  text: string
}
