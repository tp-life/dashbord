/*
 * 素材's frontend contract: the capability IDs other modules call, with their payload types. Types
 * only: other modules import it with `import type` (docs/plans/service-registry-architecture.md §0).
 * `.v1` payloads only ever gain optional fields.
 */

/** Frontend capabilities assets provides (ctx.capabilities.call). */
export interface AssetsFrontendCapabilities {
  /** The configured asset sources, without credentials (e.g. for picking a note image store). */
  'assets.list_sources.v1': { req: Record<string, never>; res: AssetSourceInfo[] }
}

/** An asset source as other modules see it. */
export interface AssetSourceInfo {
  id: string
  name: string
  kind: string
  provider?: string
  read_only?: boolean
  upload_prefix?: string
  bucket?: string
  endpoint?: string
}
