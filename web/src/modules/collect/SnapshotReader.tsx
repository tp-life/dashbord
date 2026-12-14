// Full-screen reader for a saved web snapshot (docs/plans/clipper.md §3.3-3): 原文 / AI 译文 /
// AI 摘要, adjustable size and width, the AI companion, the page's highlights (shown in the text and
// in a side list), and a selection toolbar to highlight, ask, translate or make cards.
//
// Sync: highlights made here are ordinary 收藏 text items (synced by the collect module). Summaries
// and translations are cached in cache.db (never synced). Size / width here are per-session only.
import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ExternalLink, GraduationCap, Highlighter, Languages, Lightbulb, Loader2, MessageSquareQuote, RefreshCw, Sparkles, X } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { useLiveEvent } from '../../shell/live'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { articleFragment } from '../rss/articleHtml'
import { CompanionPanel, SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from '../rss/Companion'
import { rssApi } from '../rss/api'
import { renderMarkdown } from '../notes/markdown'
import { streamSSE } from '../ai/api'
import { api } from '../../api'
import { collectApi, hostOf, itemTitle, type CollectItem } from './api'

type Version = 'original' | 'translation' | 'summary'
const VERSION_LABEL: Record<Version, string> = { original: '原文', translation: 'AI 译文', summary: 'AI 摘要' }
const SIZES = [15, 17, 19]
const WIDTHS = { narrow: 'max-w-[600px]', normal: 'max-w-[720px]', wide: 'max-w-[920px]' } as const
const MARK_BG: Record<string, string> = { yellow: 'rgba(250,204,21,.42)', green: 'rgba(74,222,128,.38)', blue: 'rgba(96,165,250,.38)', purple: 'rgba(192,132,252,.38)' }
const CONTEXT = 32

interface Anchor {
  exact: string
  prefix?: string
  suffix?: string
  color?: string
}

const norm = (s: string) => s.replace(/\s+/g, ' ')
const anchorOf = (it: CollectItem): Anchor | null => {
  const h = it.meta?.highlight
  return h && typeof h === 'object' && typeof h.exact === 'string' && h.exact ? (h as Anchor) : null
}

/** Text nodes of root with a whitespace-collapsed index: norm[i] came from nodes[map[i].n] at map[i].o. */
function textIndex(root: HTMLElement) {
  const nodes: Text[] = []
  const map: { n: number; o: number }[] = []
  let text = ''
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let space = true
  for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
    const v = node.nodeValue || ''
    const ni = nodes.push(node) - 1
    for (let o = 0; o < v.length; o++) {
      const ws = /\s/.test(v[o])
      if (ws && space) continue
      text += ws ? ' ' : v[o]
      map.push({ n: ni, o })
      space = ws
    }
  }
  return { nodes, map, text }
}

/** Wraps the [start, end) slice of the index in <mark> elements (one per text node). */
function wrap(ix: ReturnType<typeof textIndex>, start: number, end: number, id: string, color: string) {
  const a = ix.map[start]
  const b = ix.map[end - 1]
  if (!a || !b) return
  for (let n = b.n; n >= a.n; n--) {
    const node = ix.nodes[n]
    const from = n === a.n ? a.o : 0
    const to = n === b.n ? b.o + 1 : (node.nodeValue || '').length
    if (to <= from || !(node.nodeValue || '').slice(from, to).trim()) continue
    const r = document.createRange()
    r.setStart(node, from)
    r.setEnd(node, to)
    const m = document.createElement('mark')
    m.dataset.hl = id
    m.style.background = MARK_BG[color] || MARK_BG.yellow
    m.style.color = 'inherit'
    m.style.borderRadius = '2px'
    try {
      r.surroundContents(m)
    } catch {
      /* crosses an element boundary: skip this piece */
    }
  }
}

/** Marks saved highlights in the rendered snapshot, choosing among repeats by prefix / suffix. */
function applyHighlights(root: HTMLElement, items: CollectItem[]) {
  for (const it of items) {
    const h = anchorOf(it)
    if (!h) continue
    const ix = textIndex(root)
    const exact = norm(h.exact).trim()
    let best = -1
    let bestScore = -1
    for (let i = ix.text.indexOf(exact); i >= 0; i = ix.text.indexOf(exact, i + 1)) {
      const before = ix.text.slice(Math.max(0, i - CONTEXT * 2), i)
      const after = ix.text.slice(i + exact.length, i + exact.length + CONTEXT * 2)
      let score = 0
      if (h.prefix && before.trimEnd().endsWith(norm(h.prefix).trim().slice(-12))) score += 2
      if (h.suffix && after.trimStart().startsWith(norm(h.suffix).trim().slice(0, 12))) score += 2
      if (score > bestScore) {
        best = i
        bestScore = score
      }
    }
    if (best >= 0) wrap(ix, best, best + exact.length, it.id, h.color || 'yellow')
  }
}

/** Anchor of the current selection inside root (exact text with normalized prefix / suffix). */
function selectionAnchor(root: HTMLElement): Anchor | null {
  const s = window.getSelection()
  if (!s || !s.rangeCount) return null
  const range = s.getRangeAt(0)
  if (!root.contains(range.commonAncestorContainer)) return null
  const exact = String(range).trim().slice(0, 2000)
  if (!exact) return null
  const pre = document.createRange()
  pre.selectNodeContents(root)
  pre.setEnd(range.startContainer, range.startOffset)
  const post = document.createRange()
  post.selectNodeContents(root)
  post.setStart(range.endContainer, range.endOffset)
  return { exact, prefix: norm(String(pre)).slice(-CONTEXT), suffix: norm(String(post)).slice(0, CONTEXT), color: 'yellow' }
}

export function SnapshotReader({ item, onClose }: { item: CollectItem; onClose: () => void }) {
  const { notify, openPanelSettings } = useShell()
  const { enabled } = useFeatures()
  const [html, setHtml] = useState<string | null>(null)
  const [version, setVersion] = useState<Version>('original')
  const [gen, setGen] = useState<Record<string, { text: string; busy: boolean; error?: string; missing?: boolean }>>({})
  const [size, setSize] = useState(17)
  const [width, setWidth] = useState<keyof typeof WIDTHS>('normal')
  const [companion, setCompanion] = useState(false)
  const [marksOpen, setMarksOpen] = useState(false)
  const [marks, setMarks] = useState<CollectItem[]>([])
  const [ask, setAsk] = useState<{ quote: string; prompt?: string; seq: number } | null>(null)
  const [cards, setCards] = useState<{ title: string; text: string } | null>(null)
  const body = useRef<HTMLDivElement | null>(null)
  const abort = useRef<AbortController | null>(null)
  const aiOn = enabled('ai')
  const practiceOn = enabled('practice')

  useEffect(() => {
    collectApi.snapshot(item.id).then(
      (r) => setHtml(r.html),
      () => setHtml(''),
    )
    if (enabled('rss'))
      rssApi.settings().then(
        (s) => {
          setSize(s.font_size || 17)
          setWidth(s.width === 'wide' ? 'wide' : 'normal')
        },
        () => {},
      )
    return () => abort.current?.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.id])

  const loadMarks = useCallback(() => {
    if (!item.url) return
    collectApi.lookupURL(item.url).then(
      (r) => setMarks(r.items.filter((it) => it.kind === 'text').sort((a, b) => a.created_at.localeCompare(b.created_at))),
      () => {},
    )
  }, [item.url])
  useEffect(loadMarks, [loadMarks])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed') loadMarks()
  })

  // Render the original with its highlights.
  useEffect(() => {
    const el = body.current
    if (!el || version !== 'original' || html === null) return
    el.replaceChildren(articleFragment(html))
    el.querySelectorAll<HTMLImageElement>('img[data-orig-src]').forEach((img) =>
      img.addEventListener(
        'error',
        () => {
          const orig = img.getAttribute('data-orig-src')
          if (orig && img.src !== orig) img.src = orig
        },
        { once: true },
      ),
    )
    applyHighlights(el, marks)
  }, [html, version, marks])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !cards) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, cards])

  const generate = useCallback(
    async (kind: 'translation' | 'summary', force = false) => {
      abort.current?.abort()
      const ctl = new AbortController()
      abort.current = ctl
      setGen((g) => ({ ...g, [kind]: { text: '', busy: true } }))
      let acc = ''
      try {
        await streamSSE(
          `/api/collect/items/${encodeURIComponent(item.id)}/generate/${kind}${force ? '?force=1' : ''}`,
          undefined,
          (d) => {
            acc += d
            setGen((g) => ({ ...g, [kind]: { text: acc, busy: true } }))
          },
          ctl.signal,
        )
        setGen((g) => ({ ...g, [kind]: { text: acc, busy: false } }))
      } catch (e: any) {
        if (e.name === 'AbortError') return setGen((g) => ({ ...g, [kind]: { text: acc, busy: false } }))
        setGen((g) => ({ ...g, [kind]: { text: acc, busy: false, error: e.status === 412 ? '还没有配置 AI 模型' : e.message } }))
      }
    },
    [item.id],
  )

  const pick = async (v: Version) => {
    setVersion(v)
    if (v === 'original' || gen[v]?.text || gen[v]?.busy) return
    try {
      const c = await api<{ content: string }>(`/api/collect/items/${encodeURIComponent(item.id)}/ai/${v}`)
      setGen((g) => ({ ...g, [v]: { text: c.content, busy: false } }))
    } catch {
      setGen((g) => ({ ...g, [v]: { text: '', busy: false, missing: true } }))
    }
  }

  const highlight = async () => {
    const el = body.current
    const a = el && selectionAnchor(el)
    if (!a) return
    try {
      await collectApi.create({
        kind: 'text',
        url: item.url,
        content: a.exact,
        source: 'manual',
        source_label: itemTitle(item),
        meta: { highlight: a, site: item.meta?.site || hostOf(item.url) },
      })
      notify('已划线')
      loadMarks()
    } catch (e: any) {
      notify('划线失败：' + e.message, true)
    }
  }

  const askAI = (quote: string, prompt?: string) => {
    setCompanion(true)
    setMarksOpen(false)
    setAsk({ quote, prompt, seq: Date.now() })
  }

  const actions = useCallback(
    (_t: string): SelectionAction[] => [
      ...(version === 'original' && item.url ? [{ label: '划线', icon: Highlighter, run: () => void highlight() }] : []),
      ...(aiOn
        ? [
            { label: '问 AI', icon: MessageSquareQuote, run: (t: string) => askAI(t) },
            { label: '翻译', icon: Languages, run: (t: string) => askAI(t, SELECTION_PROMPTS.translate) },
            { label: '解释', icon: Lightbulb, run: (t: string) => askAI(t, SELECTION_PROMPTS.explain) },
          ]
        : []),
      ...(practiceOn && aiOn ? [{ label: '制卡', icon: GraduationCap, run: (t: string) => setCards({ title: itemTitle(item), text: t }) }] : []),
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [version, aiOn, practiceOn, item.id, item.url],
  )
  const { attach, toolbar } = useSelectionToolbar(actions)
  const bodyRef = useCallback(
    (el: HTMLDivElement | null) => {
      body.current = el
      if (el) attach(el)
    },
    [attach],
  )

  const jumpTo = (id: string) => {
    if (version !== 'original') setVersion('original')
    requestAnimationFrame(() => {
      const m = body.current?.querySelector<HTMLElement>(`mark[data-hl="${CSS.escape(id)}"]`)
      if (!m) return notify('没能在快照里找到这处划线', true)
      m.scrollIntoView({ behavior: 'smooth', block: 'center' })
      m.animate([{ outline: '3px solid rgb(99 102 241 / .9)' }, { outline: '3px solid rgb(99 102 241 / 0)' }], { duration: 1600 })
    })
  }

  const wholeText = () => {
    if (version !== 'original') return gen[version]?.text || ''
    return (body.current?.innerText || '').slice(0, 60_000)
  }

  const g = version === 'original' ? null : gen[version]
  const site = item.meta?.site || hostOf(item.url)

  return createPortal(
    <div className="fixed inset-0 z-50 flex bg-canvas" role="dialog" aria-modal="true" aria-label="沉浸阅读">
      <article className="note-sheet flex h-full min-w-0 flex-1 flex-col">
        <div className="no-scrollbar flex h-11 shrink-0 items-center gap-1 overflow-x-auto border-b border-[color:var(--np-line)] px-2 sm:px-3">
          <div className="inline-flex h-7 shrink-0 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[12px]" role="tablist" aria-label="阅读版本">
            {(['original', ...(aiOn ? ['translation', 'summary'] : [])] as Version[]).map((v) => (
              <button
                key={v}
                type="button"
                role="tab"
                aria-selected={version === v}
                onClick={() => void pick(v)}
                className={`h-full whitespace-nowrap rounded-[5px] px-2 sm:px-2.5 ${version === v ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
              >
                {VERSION_LABEL[v]}
              </button>
            ))}
          </div>
          <div className="ml-1 inline-flex h-7 shrink-0 items-center rounded-md border border-hairline p-0.5 text-[12px]" aria-label="字号">
            {SIZES.map((s, i) => (
              <button key={s} type="button" onClick={() => setSize(s)} className={`h-full rounded-[5px] px-2 ${size === s ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}>
                {['小', '中', '大'][i]}
              </button>
            ))}
          </div>
          <div className="inline-flex h-7 shrink-0 items-center rounded-md border border-hairline p-0.5 text-[12px]" aria-label="页宽">
            {(Object.keys(WIDTHS) as (keyof typeof WIDTHS)[]).map((w) => (
              <button key={w} type="button" onClick={() => setWidth(w)} className={`h-full rounded-[5px] px-2 ${width === w ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}>
                {{ narrow: '窄', normal: '标准', wide: '宽' }[w]}
              </button>
            ))}
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-0.5">
            {item.url && (
              <button type="button" className={`ui-btn h-7 ${marksOpen ? 'ui-btn-primary' : ''}`} onClick={() => (setMarksOpen((v) => !v), setCompanion(false))} title="同页划线与摘抄">
                <Highlighter className="h-3.5 w-3.5" /> 划线{marks.length ? ` (${marks.length})` : ''}
              </button>
            )}
            {aiOn && practiceOn && (
              <button type="button" className="ui-btn h-7" onClick={() => setCards({ title: itemTitle(item), text: wholeText() })} title="从全文（或当前版本）生成知识卡片">
                <GraduationCap className="h-3.5 w-3.5" /> 制卡
              </button>
            )}
            {aiOn && (
              <button type="button" className={`ui-btn h-7 ${companion ? 'ui-btn-primary' : ''}`} onClick={() => (setCompanion((v) => !v), setMarksOpen(false))}>
                <Sparkles className="h-3.5 w-3.5" /> AI 伴读
              </button>
            )}
            {item.url && (
              <a className="ui-icon-btn" href={item.url} target="_blank" rel="noopener noreferrer" title="打开原网页" aria-label="打开原网页">
                <ExternalLink className="h-4 w-4" />
              </a>
            )}
            <button type="button" className="ui-icon-btn" onClick={onClose} title="退出 (Esc)" aria-label="退出沉浸阅读">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">
          <div className={`mx-auto w-full ${WIDTHS[width]} px-4 pb-24 pt-6 sm:px-8 sm:pt-10`} style={{ fontSize: size }}>
            <h1 className="text-[1.6em] font-semibold leading-snug" style={{ fontFamily: 'var(--np-font)', color: 'var(--np-fg)' }}>
              {itemTitle(item)}
            </h1>
            <div className="mt-2 text-[12px]" style={{ color: 'var(--np-muted)' }}>
              {site}
              {item.meta?.author ? ` · ${item.meta.author}` : ''}
            </div>
            <div className="mt-6">
              {version === 'original' ? (
                html === null ? (
                  <div className="flex items-center gap-2 text-[13px] text-muted">
                    <Loader2 className="h-4 w-4 animate-spin" /> 载入快照…
                  </div>
                ) : html === '' ? (
                  <div className="text-[13px] text-muted">这条收藏没有网页快照。</div>
                ) : (
                  <div ref={bodyRef} className="note-prose rss-prose" />
                )
              ) : (
                <div>
                  {g?.missing && !g.text && !g.busy && (
                    <div className="flex flex-col items-start gap-2 text-[13px] text-muted">
                      还没有生成{VERSION_LABEL[version]}。
                      <button type="button" className="ui-btn ui-btn-primary" onClick={() => void generate(version as 'translation' | 'summary')}>
                        <Sparkles className="h-3.5 w-3.5" /> 生成{VERSION_LABEL[version]}
                      </button>
                    </div>
                  )}
                  {g?.text ? <div ref={(el) => { if (el) attach(el) }} className="note-prose rss-prose" dangerouslySetInnerHTML={{ __html: renderMarkdown(g.text) }} /> : null}
                  {g?.busy && (
                    <div className="mt-3 flex items-center gap-2 text-[12px] text-muted">
                      <Loader2 className="h-3.5 w-3.5 animate-spin" /> 生成中…
                    </div>
                  )}
                  {g?.error && (
                    <div className="mt-3 rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">
                      {g.error}
                      {g.error === '还没有配置 AI 模型' && (
                        <button type="button" className="ml-2 underline" onClick={() => openPanelSettings('ai')}>
                          去设置
                        </button>
                      )}
                    </div>
                  )}
                  {g?.text && !g.busy && (
                    <button type="button" className="ui-btn mt-4 h-7" onClick={() => void generate(version as 'translation' | 'summary', true)}>
                      <RefreshCw className="h-3.5 w-3.5" /> 重新生成
                    </button>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      </article>
      {marksOpen && (
        <aside aria-label="同页划线" className="flex h-full w-[320px] shrink-0 flex-col border-l border-hairline bg-canvas">
          <div className="flex h-11 shrink-0 items-center gap-2 border-b border-hairline px-3">
            <Highlighter className="h-4 w-4 text-primary" />
            <span className="text-[13px] font-medium text-ink">同页划线与摘抄</span>
            <button type="button" className="ui-icon-btn ml-auto" aria-label="关闭" onClick={() => setMarksOpen(false)}>
              <X className="h-4 w-4" />
            </button>
          </div>
          <div className="min-h-0 flex-1 space-y-1.5 overflow-y-auto p-3">
            {marks.length === 0 && <p className="text-[12px] text-muted">还没有划线。在正文里选中文字，点「划线」。</p>}
            {marks.map((m) => {
              const h = anchorOf(m)
              return (
                <button key={m.id} type="button" onClick={() => (h ? jumpTo(m.id) : undefined)} className="block w-full rounded-md border border-hairline px-2.5 py-1.5 text-left hover:border-hairline-strong">
                  <span className="flex items-start gap-2 text-[12px] text-body">
                    <span className="mt-1.5 h-2 w-2 shrink-0 rounded-full" style={{ background: h ? MARK_BG[h.color || 'yellow'] : 'var(--color-hairline)' }} />
                    <span className="line-clamp-3">{m.content}</span>
                  </span>
                  {m.note && <span className="mt-0.5 block pl-4 text-[11px] text-muted">{m.note}</span>}
                </button>
              )
            })}
          </div>
        </aside>
      )}
      {companion && aiOn && (
        <CompanionPanel
          articleId={'collect:' + item.id}
          chatURL={`/api/collect/items/${encodeURIComponent(item.id)}/chat`}
          intro="问问关于这份收藏的任何事。在正文里选中一段文字，可以只针对那一段翻译、解释或提问。"
          pending={ask}
          onConsumed={() => setAsk(null)}
          onClose={() => setCompanion(false)}
          onOpenSettings={() => openPanelSettings('ai')}
        />
      )}
      {toolbar}
      {cards && <GenerateCardsModal open onClose={() => setCards(null)} title={cards.title} text={cards.text} sourceKind="collect" sourceId={item.id} sourceUrl={item.url || undefined} />}
    </div>,
    document.body,
  )
}
