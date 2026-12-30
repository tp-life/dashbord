// 收藏沉浸阅读器。外部回跳在本模块内重新核对原件，核对结果与临时选区不会写入同步库。
// 普通阅读创建的划线仍作为收藏摘抄同步，译文、摘要及本次的布局偏好维持原来的本机策略。
import { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ExternalLink, GraduationCap, Highlighter, Languages, Lightbulb, Loader2, MessageSquareQuote, RefreshCw, Sparkles, X } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { useLiveEvent } from './runtime'
import { GenerateCardsModal } from './runtime'
import { articleFragment } from './articleHtml'
import { locate, selectionAnchor, textIndex, type TextAnchor } from './textAnchor'
import { SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from './runtime'
import { appendToNote, readerPrefs, useCapability } from './runtime'
import { renderMarkdown } from '@workbench/ui/markdown'
import { streamSSE } from './runtime'
import { api } from './runtime'
import { collectApi, hostOf, itemTitle, type CollectItem } from './api'

// 首次打开伴读时再载入其渲染依赖。
const AICompanionPanel = lazy(() => import('@workbench/shell/reading').then((m) => ({ default: m.AICompanionPanel })))

type Version = 'original' | 'translation' | 'summary'
const VERSION_LABEL: Record<Version, string> = { original: '原文', translation: 'AI 译文', summary: 'AI 摘要' }
const SIZES = [15, 17, 19]
const WIDTHS = { narrow: 'max-w-[600px]', normal: 'max-w-[720px]', wide: 'max-w-[920px]' } as const
const MARK_BG: Record<string, string> = { yellow: 'rgba(250,204,21,.42)', green: 'rgba(74,222,128,.38)', blue: 'rgba(96,165,250,.38)', purple: 'rgba(192,132,252,.38)' }

type Anchor = TextAnchor & { color?: string }

/** anchorOf 接收收藏条目，返回可定位的文字锚点。普通摘抄和空选段返回空值。 */
const anchorOf = (it: CollectItem): Anchor | null => {
  const h = it.meta?.highlight
  return h && typeof h === 'object' && typeof h.exact === 'string' && h.exact ? (h as Anchor) : null
}

/** wrap 接收正文索引、起止偏移、标记号和颜色，就地包裹每段文字，无返回值。
 * 逆序写入避免破坏后面节点的偏移。文档在选择后变化时跳过不可包裹的片段。
 */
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
      /* 节点边界已变化，保持原文可读。 */
    }
  }
}

/** applyHighlights 接收正文容器和同页摘录，就地绘制普通划线，无返回值。找不到锚点时保留正文。 */
function applyHighlights(root: HTMLElement, items: CollectItem[]) {
  for (const it of items) {
    const h = anchorOf(it)
    if (!h) continue
    const ix = textIndex(root)
    const at = locate(ix, h)
    if (at) wrap(ix, at[0], at[1], it.id, h.color || 'yellow')
  }
}

// 版本核验与正文取自同一个数据库快照。正文只由本阅读器消费，外部页面无法通过导航得到内容。
type VerifiedSnapshot = { item: CollectItem; html: string; anchor?: TextAnchor }
type SnapshotLink = { mark: string; stamp: string }

/** LinkedSnapshot 接收宿主传来的标记版本与关闭回调，返回核对状态或沉浸阅读器。改版、删除和撤权时清空正文。
 * 仅在链接或收藏数据变化时重新获取，取消旧请求，防止先发后至的结果重新显示已失效内容。
 */
export function LinkedSnapshot({ link, onClose }: { link: SnapshotLink; onClose: () => void }) {
  const [data, setData] = useState<VerifiedSnapshot>()
  const [failed, setFailed] = useState(false)
  const [revision, refresh] = useState(0)
  const allowed = useFeatures().enabled('collect')
  useLiveEvent(event => {
    if (event.type === 'collect.changed' || event.type === 'reset') refresh(previous => previous + 1)
  })
  useEffect(() => {
    if (!allowed) { setData(undefined); return }
    const controller = new AbortController()
    /** read 无参数，异步读取当前版本。网络失败只告知无法核对，既不回显内部错误也不自动请求原网页。 */
    async function read() {
      try {
        const next = await api<VerifiedSnapshot>('/api/collect/reading-location', {
          method: 'POST', signal: controller.signal, body: JSON.stringify(link),
        })
        if (controller.signal.aborted) return
        setFailed(false)
        // 与当前定位无关的收藏变化不打断用户滚动，也不重复绘制大段正文。
        setData(current => current?.item.title === next.item.title && current.item.url === next.item.url ? current : next)
      } catch {
        if (!controller.signal.aborted) { setData(undefined); setFailed(true) }
      }
    }
    void read()
    return () => controller.abort()
  }, [link, revision, allowed])
  if (allowed && data) return <SnapshotReader item={data.item} verified={data} mark={link.mark} onClose={onClose} />
  return createPortal(<div role="dialog" aria-modal="true" aria-label="核对收藏快照" className="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4">
    <div className="max-w-sm space-y-3 rounded-xl bg-canvas p-5 shadow-xl">
      <p role="status">{failed || !allowed ? '无法核对收藏快照。原件可能已变化、移入回收站或暂时不可用。' : '正在核对收藏快照…'}</p>
      {failed && allowed && <button className="ui-btn" onClick={() => refresh(n => n + 1)}>重新核对</button>}
      <button className="ui-btn" onClick={onClose}>返回收藏</button>
    </div>
  </div>, document.body)
}

/** SnapshotReader 接收条目、关闭回调、可选的已核对原件及标记号，返回沉浸式页面。缺失和歧义均在阅读器内提示。 */
export function SnapshotReader({ item, onClose, verified, mark }: {
  item: CollectItem; onClose: () => void; verified?: VerifiedSnapshot; mark?: string
}) {
  const { notify, openPanelSettings } = useShell()
  const { enabled } = useFeatures()
  const [html, setHtml] = useState<string | null>(null)
  const [unresolved, setUnresolved] = useState(false)
  const located = useRef(false)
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
  const notesOn = useCapability('notes.pick_and_append.v1')

  useEffect(() => {
    // 外部导航已核对正文，不能再按条目号读取可能已经变化的当前版本。
    if (verified) setHtml(verified.html)
    else collectApi.snapshot(item.id).then(
      (r) => setHtml(r.html),
      () => setHtml(''),
    )
    void readerPrefs().then((s) => {
      if (!s) return
      setSize(s.font_size || 17)
      setWidth(s.width === 'wide' ? 'wide' : 'normal')
    })
    return () => abort.current?.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.id, verified])

  const loadMarks = useCallback(() => {
    // 从资料回跳时先只展示选中的位置。用户主动展开同页划线后才请求其余摘抄和批注。
    if (!item.url || (verified && !marksOpen)) return
    collectApi.lookupURL(item.url).then(
      (r) => setMarks(r.items.filter((it) => it.kind === 'text').sort((a, b) => a.created_at.localeCompare(b.created_at))),
      () => {},
    )
  }, [item.url, verified, marksOpen])
  useEffect(loadMarks, [loadMarks])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed') loadMarks()
  })

  // 先清除来源网页自带的标记属性，只有从本机锚点重新生成的标记能用于定位。
  useEffect(() => {
    const el = body.current
    if (!el || version !== 'original' || html === null) return
    const fragment = articleFragment(html)
    fragment.querySelectorAll('[data-hl]').forEach(node => node.removeAttribute('data-hl'))
    if (verified) {
      // 回跳只显示已保存的内容。外部图片、嵌入页和失效后的回源需要主动访问原网页。
      fragment.querySelectorAll('iframe, video, audio, source, embed, object, style, link, svg, [srcset]').forEach(node => node.remove())
      fragment.querySelectorAll('img').forEach(img => {
        img.removeAttribute('data-orig-src')
        if (!/^\/api\/collect\/blobs\/[a-f0-9]{64}$/.test(img.getAttribute('src') || '')) img.removeAttribute('src')
      })
      fragment.querySelectorAll('[style]').forEach(node => node.removeAttribute('style'))
    }
    el.replaceChildren(fragment)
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
    applyHighlights(el, verified?.anchor ? marks.filter(it => it.id !== mark) : marks)
    if (!verified?.anchor || !mark) return
    // 同页摘录可能延迟返回或不在首屏列表内，当前选段始终取自已核对版本。并列时不能随意挑选第一处。
    const index = textIndex(el)
    const at = locate(index, verified.anchor, true)
    if (at) wrap(index, at[0], at[1], mark, 'yellow')
    const target = el.querySelector<HTMLElement>(`mark[data-hl="${CSS.escape(mark)}"]`)
    setUnresolved(!target)
    if (!target || located.current) return
    const frame = requestAnimationFrame(() => {
      target.scrollIntoView({ block: 'center' })
      located.current = true
    })
    return () => cancelAnimationFrame(frame)
  }, [html, version, marks, verified, mark])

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
    const at = el && selectionAnchor(el)
    const a: Anchor | null = at ? { ...at, color: 'yellow' } : null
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

  /** jumpTo 接收同页划线号，定位到原文，无返回值。没有匹配时仅提示，不采用其他候选。 */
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
        {unresolved && version === 'original' && <p role="status" className="border-b border-hairline px-4 py-2 text-sm">
          未能唯一定位这处划线，请在快照中核对原文或返回资料重新关联。
        </p>}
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
        <Suspense fallback={null}>
          <AICompanionPanel
            articleId={'collect:' + item.id}
            chatURL={`/api/collect/items/${encodeURIComponent(item.id)}/chat`}
            subject={() => ({ title: itemTitle(item), source: item.url ? `[${itemTitle(item)}](${item.url})` : '收藏' })}
            intro="问问关于这份收藏的任何事。在正文里选中一段文字，可以只针对那一段翻译、解释或提问。"
            pending={ask}
            onConsumed={() => setAsk(null)}
            onClose={() => setCompanion(false)}
            onOpenSettings={() => openPanelSettings('ai')}
            onSaveNote={notesOn ? (md, title) => void appendToNote(md, title, '存为笔记', '问答会加到笔记末尾，并附上出处。').catch((e: Error) => notify(e.message, true)) : undefined}
          />
        </Suspense>
      )}
      {toolbar}
      {cards && <GenerateCardsModal open onClose={() => setCards(null)} title={cards.title} text={cards.text} sourceKind="collect" sourceId={item.id} sourceUrl={item.url || undefined} />}
    </div>,
    document.body,
  )
}
