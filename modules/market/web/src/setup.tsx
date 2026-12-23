import { TrendingUp } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { NotesFrontendCapabilities, NotesSlashRunMeta } from '@workbench-modules/notes/contract'
import { normalizePeriod, VALID_REF_RE } from './noteRef'

/** The API client loads with the first action (it is not part of the startup chunk). */
const api = () => import('./api')

// Loaded with the first note that shows or inserts a market block, not with the entry chunk.
const MarketNoteBlock = lazyComponent(() => import('./NoteBlocks').then((m) => m.MarketNoteBlock))
const MarketPickerPanel = lazyComponent(() => import('./NoteBlocks').then((m) => m.MarketPickerPanel))

/**
 * 行情's frontend registration: embeds a live quote + chart in notes
 * (`<div data-market="<ref>" data-period="<period>"></div>`, notes.content.block) and offers the
 * 行情走势 picker in the slash menu and the editor toolbar (notes.editor.slash).
 */
let marketCtx: WorkbenchModuleContext | null = null

/** Opens a note through notes' notes.open.v1 (nothing happens with notes off). */
export function openNote(id: string) {
  type C = NotesFrontendCapabilities['notes.open.v1']
  void marketCtx?.capabilities.call<C['req'], C['res']>('notes.open.v1', { id }).catch(() => {})
}

export function setupMarket(ctx: WorkbenchModuleContext): CleanupFn {
  marketCtx = ctx
  const cleanups: CleanupFn[] = [
    ctx.slots.contributeBlock<{ ref: string; period: string }>({
      id: 'market.note-block',
      contributorId: 'market',
      target: 'notes.content.block',
      dataAttr: 'data-market',
      parseAttrs: (raw) => (VALID_REF_RE.test(raw['data-market'] || '') ? { ref: raw['data-market'], period: raw['data-period'] || 'intraday' } : null),
      serializeAttrs: (a) => ({ 'data-market': a.ref, 'data-period': normalizePeriod(a.ref, a.period) }),
      serializeMarkdown: (a) => `<div data-market="${a.ref}" data-period="${normalizePeriod(a.ref, a.period)}"></div>`,
      render: MarketNoteBlock,
      fallbackText: (a) => `行情卡片：${a.ref}（行情未开启）`,
    }),
    ctx.slots.contributeSlash({
      id: 'market.embed',
      contributorId: 'market',
      target: 'notes.editor.slash',
      title: '行情走势',
      hint: '引用某个资产的实时价格与走势图',
      icon: TrendingUp,
      keywords: 'market stock crypto quote chart kline hq zs gp jg zc 行情 走势 股票 加密 资产 价格 K线 引用',
      group: '媒体与引用',
      toolbarLabel: '行情',
      run: (ins) =>
        ins.openPopover(({ close }) => (
          <MarketPickerPanel
            onPick={(ref, period) => {
              ins.insertBlock('data-market', { ref, period })
              const noteId = (ins.meta as Partial<NotesSlashRunMeta>).noteId
              if (noteId) api().then(({ marketApi }) => marketApi.newNote({ ref, note_id: noteId })).catch(() => {})
            }}
            onClose={close}
          />
        )),
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    marketCtx = null
  }
}
