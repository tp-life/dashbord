import { useEffect, useRef, useState } from 'react'
import type { Editor } from '@tiptap/react'
import { FileText, Loader2, Quote, Search, Sparkles } from 'lucide-react'
import { useShellChrome } from '@workbench/shell'
import { Floating } from '@workbench-modules/notes/rich'
import { articleTitle, quoteMarkdown, rssApi, type Article } from '@workbench-modules/rss/api'
import { streamSSE } from '../../modules/ai/api'

export type ArticleRefMode = 'quote' | 'full' | 'summary'

const MODE_LABEL: Record<ArticleRefMode, string> = {
  quote: '引用文章：插入标题、来源和摘要',
  full: '引用文章：插入全文',
  summary: 'AI 摘要：为文章生成摘要并插入',
}

/** Markdown card for an article: linked title, source, and its summary as a quote. */
function cardMarkdown(a: Article): string {
  const summary = (a.summary || '').trim()
  return quoteMarkdown(summary ? summary.slice(0, 280) + (summary.length > 280 ? '…' : '') : articleTitle(a), { title: articleTitle(a), url: a.url, feed_title: a.feed_title })
}

/** Picks a reader article and inserts it (a quote card, the full text, or an AI summary). */
export function ArticlePickerPanel({ rect, editor, mode: initial, onClose }: { rect: DOMRect; editor: Editor; mode: ArticleRefMode; onClose: () => void }) {
  const { openPanelSettings } = useShellChrome()
  const [q, setQ] = useState('')
  const [mode, setMode] = useState<ArticleRefMode>(initial)
  const [items, setItems] = useState<Article[] | null>(null)
  const [active, setActive] = useState(0)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [needsAI, setNeedsAI] = useState(false)
  const seq = useRef(0)

  useEffect(() => {
    const n = ++seq.current
    const t = setTimeout(
      () => {
        const req = q.trim() ? rssApi.search(q.trim(), 12) : rssApi.articles({ selection: { kind: 'all' }, unreadOnly: false, q: '' }, undefined, 12).then((r) => r.articles)
        req.then(
          (list) => n === seq.current && (setItems(list), setActive(0)),
          (e) => n === seq.current && (setItems([]), setErr(e.message)),
        )
      },
      q ? 200 : 0,
    )
    return () => clearTimeout(t)
  }, [q])

  const insertMarkdown = (md: string) => {
    editor.chain().focus().insertContent(md + '\n\n', { contentType: 'markdown' }).run()
  }

  const pick = async (a: Article) => {
    if (busy) return
    setErr('')
    if (mode === 'quote') {
      insertMarkdown(cardMarkdown(a))
      return onClose()
    }
    setBusy(a.id)
    try {
      if (mode === 'full') {
        const md = await rssApi.markdown(a.id)
        insertMarkdown(`## [${md.title}](${md.url})\n\n${md.markdown}`)
        return onClose()
      }
      let text = ''
      await streamSSE(`/api/rss/articles/${a.id}/generate/summary`, undefined, (d) => (text += d))
      insertMarkdown(`**AI 摘要 · [${articleTitle(a)}](${a.url})**\n\n${text.trim()}`)
      onClose()
    } catch (e: any) {
      const missing = e.status === 412
      setNeedsAI(missing)
      setErr(missing ? '还没有配置 AI 模型' : e.message)
      setBusy('')
    }
  }

  return (
    <Floating rect={rect} onClose={busy ? () => {} : onClose} width={380}>
      <div className="mb-1.5 flex items-center gap-1 px-1">
        {(['quote', 'full', 'summary'] as const).map((m) => (
          <button
            key={m}
            type="button"
            onClick={() => setMode(m)}
            className={`inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[12px] ${mode === m ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}
          >
            {m === 'quote' ? <Quote className="h-3 w-3" /> : m === 'full' ? <FileText className="h-3 w-3" /> : <Sparkles className="h-3 w-3" />}
            {m === 'quote' ? '引用卡片' : m === 'full' ? '全文' : 'AI 摘要'}
          </button>
        ))}
      </div>
      <div className="px-1 pb-1 text-[11px] text-muted-soft">{MODE_LABEL[mode]}</div>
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
            else if (e.key === 'Enter' && !e.nativeEvent.isComposing) (e.preventDefault(), pick(items[active]))
          }}
          placeholder="搜索阅读里的文章…"
          className="ui-input ui-input-sm w-full pl-7"
        />
      </div>
      <div className="mt-1 max-h-[300px] overflow-y-auto" role="listbox" aria-label="文章">
        {items === null ? (
          <div className="flex items-center gap-2 px-2 py-3 text-[12px] text-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" /> 加载中…
          </div>
        ) : items.length === 0 ? (
          <div className="px-2 py-3 text-[12px] text-muted">{q ? '没有匹配的文章' : '阅读里还没有文章'}</div>
        ) : (
          items.map((a, i) => (
            <button
              key={a.id}
              type="button"
              role="option"
              aria-selected={i === active}
              disabled={!!busy}
              onMouseEnter={() => setActive(i)}
              onClick={() => pick(a)}
              className={`flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left ${i === active ? 'bg-surface-strong' : ''}`}
            >
              <span className="min-w-0 flex-1">
                <span className="line-clamp-1 text-[13px] text-ink">{articleTitle(a)}</span>
                <span className="line-clamp-1 text-[11px] text-muted-soft">{a.feed_title}</span>
              </span>
              {busy === a.id && <Loader2 className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin text-primary" />}
            </button>
          ))
        )}
      </div>
      {busy && mode === 'summary' && <div className="px-1 pt-1 text-[11px] text-muted">AI 正在生成摘要…</div>}
      {err && (
        <div className="mt-1 flex flex-wrap items-center justify-between gap-2 rounded-md bg-tone-error-soft px-2 py-1 text-[12px] text-tone-error">
          <span>{err}</span>
          {needsAI && (
            <button
              type="button"
              className="font-medium underline"
              onClick={() => {
                onClose()
                openPanelSettings('ai')
              }}
            >
              前往面板设置 →
            </button>
          )}
        </div>
      )}
    </Floating>
  )
}
