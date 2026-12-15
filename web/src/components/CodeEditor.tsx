import { memo, useMemo, useRef } from 'react'
import hljs from 'highlight.js/lib/core'
import goLang from 'highlight.js/lib/languages/go'

hljs.registerLanguage('go', goLang)

export interface CodeLineMark {
  line: number
  kind?: string
  note?: string
}

export interface CodeEditorProps {
  value: string
  onChange?: (val: string) => void
  readOnly?: boolean
  language?: string
  errorLines?: number[]
  activeLine?: number | null
  /** Highlighted line range (read-only view). */
  activeRange?: { from: number; to: number } | null
  /** Read-only view: the user selected text spanning these lines. */
  onSelectLines?: (from: number, to: number) => void
  lineMarks?: CodeLineMark[]
  onLineClick?: (line: number, lineText: string) => void
  onSymbolClick?: (symbol: string, line: number) => void
  onRunShortcut?: () => void
  minHeight?: number
  className?: string
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

/** Keeps its DOM while the line is re-rendered: replacing it would drop the reader's text selection. */
const CodeText = memo(function CodeText({ html }: { html: string }) {
  return <span dangerouslySetInnerHTML={{ __html: html }} />
})

export function CodeEditor({
  value,
  onChange,
  readOnly = false,
  language = 'go',
  errorLines = [],
  activeLine = null,
  activeRange = null,
  onSelectLines,
  lineMarks = [],
  onLineClick,
  onSymbolClick,
  onRunShortcut,
  minHeight = 320,
  className = '',
}: CodeEditorProps) {
  const taRef = useRef<HTMLTextAreaElement | null>(null)
  const preRef = useRef<HTMLDivElement | null>(null)

  const lines = useMemo(() => (value || '').split('\n'), [value])
  const errSet = useMemo(() => new Set(errorLines), [errorLines])
  const markMap = useMemo(() => {
    const m = new Map<number, CodeLineMark[]>()
    for (const mk of lineMarks) {
      const list = m.get(mk.line) || []
      list.push(mk)
      m.set(mk.line, list)
    }
    return m
  }, [lineMarks])

  const highlightedLines = useMemo(() => {
    try {
      const html =
        language === 'go'
          ? hljs.highlight(value || '', { language: 'go', ignoreIllegals: true }).value
          : escapeHtml(value || '')
      return html.split('\n')
    } catch {
      return lines.map(escapeHtml)
    }
  }, [value, language, lines])

  if (readOnly) {
    return (
      <div
        className={`ui-code-editor relative overflow-auto rounded-lg border border-hairline bg-canvas font-mono text-[13px] leading-[1.6] ${className}`}
        style={{ minHeight }}
        onMouseUp={(e) => {
          if (!onSelectLines) return
          const sel = window.getSelection()
          if (!sel || sel.isCollapsed || sel.rangeCount === 0 || sel.toString().trim() === '') return
          const lineOf = (n: Node) => {
            const row = (n instanceof Element ? n : n.parentElement)?.closest('tr[id^="code-line-"]')
            return row && e.currentTarget.contains(row) ? Number(row.id.slice('code-line-'.length)) : 0
          }
          const r = sel.getRangeAt(0)
          const from = lineOf(r.startContainer)
          const to = lineOf(r.endContainer)
          if (from && to) onSelectLines(from, to)
        }}
      >
        <table className="w-full border-collapse">
          <tbody>
            {lines.map((rawLine, idx) => {
              const ln = idx + 1
              const isErr = errSet.has(ln)
              const isAct = activeLine === ln || Boolean(activeRange && ln >= activeRange.from && ln <= activeRange.to)
              const marks = markMap.get(ln)
              return (
                <tr
                  key={ln}
                  id={`code-line-${ln}`}
                  className={
                    isErr
                      ? 'bg-tone-error-soft/75'
                      : isAct
                        ? 'bg-tone-warn-soft/75'
                        : marks?.length
                          ? 'bg-primary-soft/45'
                          : 'hover:bg-surface'
                  }
                >
                  <td
                    onClick={() => onLineClick?.(ln, rawLine)}
                    className={`w-12 select-none border-r border-hairline-soft bg-surface/70 px-2.5 py-0 text-right align-top text-[11px] tabular-nums text-muted-soft ${
                      onLineClick ? 'cursor-pointer hover:text-primary' : ''
                    }`}
                    title={onLineClick ? `点击标记第 ${ln} 行` : undefined}
                  >
                    <span>{ln}</span>
                    {marks && marks.length > 0 && (
                      <span
                        className="ml-1 inline-block h-1.5 w-1.5 rounded-full bg-primary align-middle"
                        title={marks.map((x) => x.note || x.kind).join('; ')}
                      />
                    )}
                  </td>
                  <td
                    className="whitespace-pre px-3 py-0 align-top text-ink"
                    onDoubleClick={() => {
                      if (!onSymbolClick) return
                      const sel = window.getSelection()?.toString().trim()
                      if (sel && /^[A-Za-z_][A-Za-z0-9_]*$/.test(sel)) {
                        onSymbolClick(sel, ln)
                      }
                    }}
                  >
                    <CodeText html={highlightedLines[idx] || '&nbsp;'} />
                    {marks && marks.length > 0 && (
                      <div className="mb-1 mt-0.5 flex flex-wrap gap-1.5 font-sans text-[11px]">
                        {marks.map((mk, mi) => (
                          <span
                            key={mi}
                            className="inline-flex items-center rounded border border-primary/25 bg-primary-soft px-1.5 py-0.5 text-primary-ink"
                          >
                            {mk.kind ? `${mk.kind}：` : ''}
                            {mk.note || '已标记'}
                          </span>
                        ))}
                      </div>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    )
  }

  const syncScroll = () => {
    if (taRef.current && preRef.current) {
      preRef.current.scrollTop = taRef.current.scrollTop
      preRef.current.scrollLeft = taRef.current.scrollLeft
    }
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && onRunShortcut) {
      e.preventDefault()
      onRunShortcut()
      return
    }
    if (e.key === 'Tab' && onChange) {
      e.preventDefault()
      const el = e.currentTarget
      const start = el.selectionStart
      const end = el.selectionEnd
      const next = value.slice(0, start) + '\t' + value.slice(end)
      onChange(next)
      requestAnimationFrame(() => {
        el.selectionStart = el.selectionEnd = start + 1
      })
    }
  }

  return (
    <div
      className={`ui-code-editor relative flex overflow-hidden rounded-lg border border-hairline bg-canvas font-mono text-[13px] leading-[1.6] ${className}`}
      style={{ minHeight }}
    >
      {/* Line numbers + highlighted backdrop */}
      <div ref={preRef} aria-hidden className="pointer-events-none absolute inset-0 flex overflow-hidden">
        <div className="w-12 shrink-0 select-none border-r border-hairline-soft bg-surface py-2.5 text-right text-[11px] tabular-nums text-muted-soft">
          {lines.map((_, i) => {
            const ln = i + 1
            return (
              <div key={ln} className={`px-2.5 leading-[1.6] ${errSet.has(ln) ? 'bg-tone-error-soft font-semibold text-tone-error' : ''}`}>
                {ln}
              </div>
            )
          })}
        </div>
        <pre className="m-0 flex-1 overflow-visible whitespace-pre px-3 py-2.5 text-ink">
          {highlightedLines.map((hl, i) => (
            <div key={i} className={errSet.has(i + 1) ? 'bg-tone-error-soft/75' : ''}>
              <span dangerouslySetInnerHTML={{ __html: hl || '&nbsp;' }} />
            </div>
          ))}
        </pre>
      </div>

      {/* Editable transparent textarea aligned with code column */}
      <textarea
        ref={taRef}
        value={value}
        onChange={(e) => onChange?.(e.target.value)}
        onScroll={syncScroll}
        onKeyDown={handleKeyDown}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        autoCorrect="off"
        className="relative z-10 w-full flex-1 resize-none overflow-auto whitespace-pre bg-transparent py-2.5 pl-[60px] pr-3 text-transparent caret-[var(--color-ink)] focus:outline-none"
        style={{ minHeight, tabSize: 4 }}
      />
    </div>
  )
}
