import { useEffect, useRef, useState } from 'react'
import { Node, type Editor, type Range } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { Loader2, Puzzle, RefreshCw, Search, Trash2 } from 'lucide-react'
import { openLink } from '../live'
import { Floating } from '@workbench-modules/notes/rich'
import type { SlashItem } from '@workbench-modules/notes/slash'
import { PluginMount } from '../../plugins/PluginMount'
import { getPluginsState, usePlugins } from '../../plugins/store'
import { addSnapshotRefresher } from '../../plugins/snapshots'
import { decodeSnapshot, encodeSnapshot, SnapshotCard } from '../../plugins/SnapshotCard'
import type { NoteRefHandler, NoteRefItem, NoteSnapshotPayload, PluginInfo } from '../../plugins/types'

/*
 * Plugin references in notes (docs/plans/Dashbord 插件系统架构设计方案.md §6.6):
 *
 *   <span data-plugin-chip="<id>:<kind>" data-ref="<ref>">label</span>                       inline chip
 *   <div data-plugin-block="<id>:<kind>" data-ref="<ref>" data-snapshot="<b64url>"></div>     block
 *
 * A block keeps a ≤ 16 KB snapshot (base64url JSON of NoteSnapshotPayload) so the note renders
 * without the plugin: published pages (backend .note-plugin-card), other devices without the plugin,
 * a disabled plugin. While the plugin is active the block is the plugin's own live view; snapshots are
 * refreshed when inserted, on demand, and right before publishing.
 */

const TARGET_RE = /^[a-z0-9][a-z0-9-]{1,47}:[a-z0-9][a-z0-9_-]{0,47}$/
const REF_RE = /^[A-Za-z0-9._:/@+=%~-]{1,256}$/
const MAX_SNAPSHOT = 16 << 10

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const unesc = (s: string) => s.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, '&')

function split(target: string): [string, string] {
  const i = target.indexOf(':')
  return [target.slice(0, i), target.slice(i + 1)]
}

function useHandler(target: string): { plugin?: PluginInfo; handler?: NoteRefHandler; label: string } {
  const { plugins, runtime } = usePlugins()
  const [pid, kind] = split(target)
  const plugin = plugins.find((p) => p.id === pid)
  const handler = plugin?.enabled ? runtime[pid]?.noteRefs[kind] : undefined
  const label = plugin?.manifest.contributes?.note_references?.find((r) => r.kind === kind)?.label || kind
  return { plugin, handler, label }
}

async function snapshotFor(handler: NoteRefHandler | undefined, ref: string, fallback?: NoteRefItem): Promise<string> {
  try {
    if (handler?.renderSnapshot) return encodeSnapshot(await handler.renderSnapshot(ref))
  } catch (e) {
    console.error('[plugin] renderSnapshot', e)
  }
  return fallback ? encodeSnapshot({ card: { title: fallback.title, subtitle: fallback.subtitle } }) : ''
}

// ---------------------------------------------------------------- block node

function PluginBlockView({ node, updateAttributes, deleteNode, selected, editor }: NodeViewProps) {
  const target = (node.attrs.target as string) || ''
  const refId = (node.attrs.ref as string) || ''
  const enc = (node.attrs.snapshot as string) || ''
  const { plugin, handler } = useHandler(target)
  const [busy, setBusy] = useState(false)
  const snapshot = decodeSnapshot(enc)
  const attrsRef = useRef({ enc, updateAttributes, editable: editor.isEditable })
  attrsRef.current = { enc, updateAttributes, editable: editor.isEditable }

  const refresh = async () => {
    if (!handler?.renderSnapshot || !attrsRef.current.editable) return
    const next = await snapshotFor(handler, refId)
    if (next && next !== attrsRef.current.enc) attrsRef.current.updateAttributes({ snapshot: next })
  }
  const refreshRef = useRef(refresh)
  refreshRef.current = refresh
  useEffect(() => {
    if (!handler?.renderSnapshot) return
    return addSnapshotRefresher(() => refreshRef.current())
  }, [handler])

  const live = plugin && handler?.mount && plugin.install_state === 'ready'
  return (
    <NodeViewWrapper className={`note-plugin-block group/pb relative my-2 ${selected ? 'is-selected' : ''}`} data-drag-handle="">
      {editor.isEditable && (
        <div className="absolute right-1.5 top-1.5 z-10 flex gap-0.5 opacity-0 transition-opacity group-hover/pb:opacity-100" contentEditable={false}>
          {handler?.renderSnapshot && (
            <button
              type="button"
              title="刷新快照（发布与离线显示用）"
              aria-label="刷新快照"
              className="ui-icon-btn h-7 w-7 bg-canvas/90"
              onClick={async () => {
                setBusy(true)
                try {
                  await refresh()
                } finally {
                  setBusy(false)
                }
              }}
            >
              <RefreshCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin' : ''}`} />
            </button>
          )}
          <button type="button" title="移除引用" aria-label="移除引用" className="ui-icon-btn h-7 w-7 bg-canvas/90" onClick={deleteNode}>
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
      {live ? (
        <div contentEditable={false}>
          <PluginMount plugin={plugin!} mount={handler!.mount!} data={{ ref: refId, snapshot: snapshot || undefined }} label={`${plugin!.name} 引用`} />
        </div>
      ) : (
        <SnapshotCard
          target={target}
          refId={refId}
          snapshot={snapshot}
          note={!plugin ? `插件 ${split(target)[0]} 未安装 · 显示保存的快照` : !plugin.enabled ? `插件 ${plugin.name} 已停用 · 显示保存的快照` : undefined}
        />
      )}
    </NodeViewWrapper>
  )
}

export const PluginBlock = Node.create({
  name: 'pluginBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return {
      target: { default: '', parseHTML: (el: HTMLElement) => el.getAttribute('data-plugin-block') || '', renderHTML: (a: any) => ({ 'data-plugin-block': a.target }) },
      ref: { default: '', parseHTML: (el: HTMLElement) => el.getAttribute('data-ref') || '', renderHTML: (a: any) => ({ 'data-ref': a.ref }) },
      snapshot: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-snapshot') || '',
        renderHTML: (a: any) => (a.snapshot ? { 'data-snapshot': a.snapshot } : {}),
      },
    }
  },
  parseHTML() {
    return [
      {
        tag: 'div[data-plugin-block]',
        getAttrs: (el: HTMLElement) => (TARGET_RE.test(el.getAttribute('data-plugin-block') || '') && REF_RE.test(el.getAttribute('data-ref') || '') ? null : false),
      },
    ]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(PluginBlockView)
  },
  markdownTokenizer: {
    name: 'pluginBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-plugin-block='),
    tokenize(src: string) {
      const m = /^ {0,3}<div data-plugin-block="([a-z0-9][a-z0-9-]{1,47}:[a-z0-9][a-z0-9_-]{0,47})" data-ref="([A-Za-z0-9._:/@+=%~-]{1,256})"(?: data-snapshot="([A-Za-z0-9_-]*)")?><\/div>[ \t]*(?:\n+|$)/.exec(src)
      return m ? { type: 'pluginBlock', raw: m[0], target: m[1], ref: m[2], snapshot: (m[3] || '').length <= MAX_SNAPSHOT ? m[3] || '' : '' } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('pluginBlock', { target: token.target, ref: token.ref, snapshot: token.snapshot }),
  renderMarkdown: (node: any) => {
    const { target = '', ref = '', snapshot = '' } = node.attrs || {}
    if (!TARGET_RE.test(target) || !REF_RE.test(ref)) return ''
    return `<div data-plugin-block="${target}" data-ref="${ref}"${snapshot ? ` data-snapshot="${snapshot}"` : ''}></div>`
  },
} as any)

// ---------------------------------------------------------------- chip node

function PluginChipView({ node }: NodeViewProps) {
  const target = (node.attrs.target as string) || ''
  const refId = (node.attrs.ref as string) || ''
  const label = (node.attrs.label as string) || refId
  const { plugin, handler } = useHandler(target)
  const [pid] = split(target)
  return (
    <NodeViewWrapper as="span" className="note-plugin-chip">
      <button
        type="button"
        contentEditable={false}
        title={plugin ? `${plugin.name} · ${refId}` : `插件 ${pid} 未安装`}
        onClick={() => {
          if (handler?.onChipClick) {
            try {
              handler.onChipClick(refId)
            } catch (e) {
              console.error('[plugin] onChipClick', e)
            }
          } else if (plugin?.enabled && plugin.manifest.contributes?.page) openLink({ module: pid, ref: refId })
        }}
        className={`inline-flex max-w-[22em] items-center gap-1 truncate rounded-md border px-1.5 align-baseline text-[0.92em] leading-[1.5] ${
          plugin?.enabled ? 'border-primary/25 bg-primary-soft text-primary-ink hover:border-primary/50' : 'border-hairline bg-surface-strong text-muted'
        }`}
      >
        {label}
      </button>
    </NodeViewWrapper>
  )
}

export const PluginChip = Node.create({
  name: 'pluginChip',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  addAttributes() {
    return {
      target: { default: '', parseHTML: (el: HTMLElement) => el.getAttribute('data-plugin-chip') || '', renderHTML: (a: any) => ({ 'data-plugin-chip': a.target }) },
      ref: { default: '', parseHTML: (el: HTMLElement) => el.getAttribute('data-ref') || '', renderHTML: (a: any) => ({ 'data-ref': a.ref }) },
      label: { default: '', parseHTML: (el: HTMLElement) => el.textContent || '', renderHTML: () => ({}) },
    }
  },
  parseHTML() {
    return [{ tag: 'span[data-plugin-chip]', getAttrs: (el: HTMLElement) => (TARGET_RE.test(el.getAttribute('data-plugin-chip') || '') ? null : false) }]
  },
  renderHTML({ node, HTMLAttributes }: any) {
    return ['span', HTMLAttributes, node.attrs.label || node.attrs.ref]
  },
  renderText({ node }: any) {
    return node.attrs.label || node.attrs.ref
  },
  addNodeView() {
    return ReactNodeViewRenderer(PluginChipView, { as: 'span' })
  },
  markdownTokenizer: {
    name: 'pluginChip',
    level: 'inline',
    start: (src: string) => src.indexOf('<span data-plugin-chip='),
    tokenize(src: string) {
      const m = /^<span data-plugin-chip="([a-z0-9][a-z0-9-]{1,47}:[a-z0-9][a-z0-9_-]{0,47})" data-ref="([A-Za-z0-9._:/@+=%~-]{1,256})">([^<]*)<\/span>/.exec(src)
      return m ? { type: 'pluginChip', raw: m[0], target: m[1], ref: m[2], label: unesc(m[3]) } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('pluginChip', { target: token.target, ref: token.ref, label: token.label }),
  renderMarkdown: (node: any) => {
    const { target = '', ref = '', label = '' } = node.attrs || {}
    if (!TARGET_RE.test(target) || !REF_RE.test(ref)) return esc(label)
    return `<span data-plugin-chip="${target}" data-ref="${ref}">${esc((label || ref).slice(0, 200))}</span>`
  },
} as any)

// ---------------------------------------------------------------- slash items & picker

export interface PluginRefPick {
  target: string
  mode: 'chip' | 'block'
  title: string
}

/** One slash item per note reference kind of every enabled plugin that registered a handler. */
export function pluginSlashItems(open: (editor: Editor, range: Range, pick: PluginRefPick) => void): SlashItem[] {
  const { plugins, runtime } = getPluginsState()
  const out: SlashItem[] = []
  for (const p of plugins) {
    if (!p.enabled) continue
    for (const r of p.manifest.contributes?.note_references || []) {
      if (!runtime[p.id]?.noteRefs[r.kind]) continue
      const target = `${p.id}:${r.kind}`
      out.push({
        id: `plugin-ref:${target}`,
        title: r.label,
        hint: `${p.name} · ${r.mode === 'block' ? '插入卡片' : '插入行内引用'}`,
        icon: Puzzle,
        keywords: `plugin cj 插件 ${p.id} ${p.name} ${r.kind} ${r.label}`,
        group: '插件',
        run: (e, range) => open(e, range, { target, mode: r.mode, title: r.label }),
      })
    }
  }
  return out
}

export function PluginRefPicker({ rect, editor, pick, onClose }: { rect: DOMRect; editor: Editor; pick: PluginRefPick; onClose: () => void }) {
  const { handler, plugin } = useHandler(pick.target)
  const [q, setQ] = useState('')
  const [items, setItems] = useState<NoteRefItem[] | null>(null)
  const [err, setErr] = useState('')
  const [active, setActive] = useState(0)
  const [inserting, setInserting] = useState(false)
  const [asText, setAsText] = useState(false)
  const seq = useRef(0)
  useEffect(() => {
    if (!handler) return
    const n = ++seq.current
    const t = setTimeout(
      () => {
        handler
          .search(q.trim())
          .then((r) => {
            if (n !== seq.current) return
            setItems((r || []).slice(0, 30))
            setErr('')
            setActive(0)
          })
          .catch((e) => n === seq.current && setErr(e?.message || String(e)))
      },
      q ? 200 : 0,
    )
    return () => clearTimeout(t)
  }, [q, handler])

  const choose = async (it: NoteRefItem) => {
    if (!REF_RE.test(it.id)) {
      setErr(`插件返回的引用 ID 不合法：${it.id}`)
      return
    }
    if (asText && handler?.toMarkdown) {
      // Static Markdown: plain note text, no live reference left behind.
      setInserting(true)
      try {
        const md = await Promise.race([
          Promise.resolve(handler.toMarkdown({ id: it.id, title: it.title, data: it.data })),
          new Promise<never>((_, rej) => setTimeout(() => rej(new Error('插件 3 秒内没有返回')), 3000)),
        ])
        if (typeof md !== 'string' || !md.trim()) throw new Error('插件返回了空内容')
        editor.chain().focus().insertContent(md.slice(0, 64 << 10) + '\n\n', { contentType: 'markdown' }).run()
        onClose()
      } catch (e) {
        setErr(`转换为 Markdown 失败：${(e as Error).message}`)
      } finally {
        setInserting(false)
      }
      return
    }
    if (pick.mode === 'chip') {
      editor
        .chain()
        .focus()
        .insertContent([{ type: 'pluginChip', attrs: { target: pick.target, ref: it.id, label: it.title.slice(0, 200) } }, { type: 'text', text: ' ' }])
        .run()
      onClose()
      return
    }
    setInserting(true)
    const snapshot = await snapshotFor(handler, it.id, it)
    setInserting(false)
    editor
      .chain()
      .focus()
      .insertContent([{ type: 'pluginBlock', attrs: { target: pick.target, ref: it.id, snapshot } }, { type: 'paragraph' }])
      .run()
    onClose()
  }

  return (
    <Floating rect={rect} onClose={onClose} width={340}>
      <div className="mb-1.5 flex items-center gap-1 px-1 text-[11.5px] font-medium text-muted">
        <Puzzle className="h-3.5 w-3.5 text-primary" />
        {plugin?.name} · {pick.title}
      </div>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
        <input
          autoFocus
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (!items?.length) return
            if (e.key === 'ArrowDown') (e.preventDefault(), setActive((i) => (i + 1) % items.length))
            else if (e.key === 'ArrowUp') (e.preventDefault(), setActive((i) => (i - 1 + items.length) % items.length))
            else if (e.key === 'Enter' && !e.nativeEvent.isComposing) (e.preventDefault(), void choose(items[Math.min(active, items.length - 1)]))
          }}
          placeholder="搜索…"
          className="ui-input ui-input-sm w-full pl-7 pr-7"
        />
        {(inserting || (items === null && !err && handler)) && <Loader2 className="absolute right-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted" />}
      </div>
      <div className="mt-1 max-h-[280px] overflow-y-auto" role="listbox">
        {!handler ? (
          <div className="px-2 py-4 text-center text-[12px] text-muted">插件未运行</div>
        ) : err ? (
          <div className="px-2 py-3 text-[12px] text-tone-error">{err}</div>
        ) : items?.length === 0 ? (
          <div className="px-2 py-4 text-center text-[12px] text-muted">没有结果</div>
        ) : (
          items?.map((it, i) => (
            <button
              key={it.id}
              type="button"
              role="option"
              aria-selected={i === active}
              onMouseEnter={() => setActive(i)}
              onClick={() => void choose(it)}
              className={`flex w-full flex-col rounded-md px-2 py-1.5 text-left ${i === active ? 'bg-surface-strong' : ''}`}
            >
              <span className="truncate text-[13px] text-ink">{it.title}</span>
              {it.subtitle && <span className="truncate text-[11.5px] text-muted">{it.subtitle}</span>}
            </button>
          ))
        )}
      </div>
      {handler?.toMarkdown && (
        <label className="mt-1.5 flex cursor-pointer items-center gap-1.5 border-t border-hairline-soft px-1 pt-1.5 text-[11.5px] text-muted">
          <input type="checkbox" checked={asText} onChange={(e) => setAsText(e.target.checked)} />
          插入为 Markdown 文本（不保留引用）
        </label>
      )}
    </Floating>
  )
}
