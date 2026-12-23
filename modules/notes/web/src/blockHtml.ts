import type { BlockSlotContribution } from '@workbench/sdk'

/*
 * Embedded blocks in note Markdown (notes.content.block, docs/plans/service-registry-architecture.md
 * Phase 3B): an empty `<div data-…="…" …></div>` on its own lines. Other modules contribute the block
 * types; notes stores every such div by its raw attributes and writes it back byte for byte unless the
 * block was edited, so a block whose module is off or missing is never lost.
 */

/** notes' own block types (diagram, audio, file, calendar, plugin references): parsed by their own nodes, never as a slot block. */
export const BUILTIN_BLOCK_ATTRS = ['data-diagram', 'data-audio', 'data-file', 'data-calendar', 'data-plugin-block']

/** Raw attributes of a block element, in document order. */
export type RawAttrs = [string, string][]

const ATTR_RE = /\s+([a-zA-Z_:][\w:.-]*)(?:="([^"]*)")?/g
/** A block line: optional indent, an empty div whose first attribute is a data attribute, optional trailing blanks. */
const BLOCK_RE = /^ {0,3}<div((?:\s+data-[\w-]+(?:="[^"]*")?)(?:\s+[a-zA-Z_:][\w:.-]*(?:="[^"]*")?)*)\s*><\/div>[ \t]*(?:\n+|$)/

const decode = (s: string) => s.replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
const encode = (s: string) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

export function parseAttrString(s: string): RawAttrs {
  const out: RawAttrs = []
  ATTR_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = ATTR_RE.exec(s))) out.push([m[1].toLowerCase(), decode(m[2] ?? '')])
  return out
}

export const rawObject = (raw: RawAttrs): Record<string, string> => Object.fromEntries(raw)

/** `<div a="v" …></div>` for raw attributes. */
export function serializeBlock(raw: RawAttrs): string {
  return `<div${raw.map(([k, v]) => ` ${k}="${encode(v)}"`).join('')}></div>`
}

/** Raw attributes for a contribution's parsed attributes (the data attribute always first). */
export function rawFromAttrs(c: BlockSlotContribution, attrs: Record<string, any>): RawAttrs {
  const obj = c.serializeAttrs(attrs) || {}
  const pairs = Object.entries(obj).map(([k, v]) => [k.toLowerCase(), String(v ?? '')] as [string, string])
  const lead = pairs.filter(([k]) => k === c.dataAttr)
  return [...lead, ...pairs.filter(([k]) => k !== c.dataAttr)]
}

export const isBuiltinBlock = (raw: RawAttrs) => raw.some(([k]) => BUILTIN_BLOCK_ATTRS.includes(k))

/** A block line at the start of src (marked tokenizer), or null. Built-in block types are left to their own nodes. */
export function matchBlockLine(src: string): { raw: string; html: string; attrs: RawAttrs } | null {
  const m = BLOCK_RE.exec(src)
  if (!m) return null
  const attrs = parseAttrString(m[1])
  if (!attrs.length || isBuiltinBlock(attrs)) return null
  return { raw: m[0], html: m[0].trim(), attrs }
}

/** The contribution that owns a block (by its data attribute), if it accepts the attributes. */
export function ownerOf(raw: RawAttrs, contributions: BlockSlotContribution[]): { c: BlockSlotContribution; attrs: any } | null {
  const obj = rawObject(raw)
  for (const c of contributions) {
    if (!(c.dataAttr in obj)) continue
    try {
      const attrs = c.parseAttrs(obj)
      if (attrs) return { c, attrs }
    } catch {
      // a contribution that throws does not own the block
    }
  }
  return null
}

/** Stable TipTap node name of a contribution (letters only). */
export function blockNodeName(c: BlockSlotContribution): string {
  return 'slot_' + c.dataAttr.replace(/^data-/, '').replace(/[^a-zA-Z0-9]+(.)?/g, (_, ch: string | undefined) => (ch ? ch.toUpperCase() : ''))
}

/** Matches an embedded block in rendered note HTML (the preview splits the HTML around them). */
export const RENDERED_BLOCK_RE = /<div\b((?:\s+[a-zA-Z_:][\w:.-]*(?:="[^"]*")?)*)\s*>\s*<\/div>/g
