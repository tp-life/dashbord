import { useState } from 'react'
import { NodeViewContent, NodeViewWrapper, type NodeViewProps } from '@tiptap/react'
import { Check, Copy } from 'lucide-react'
import { CODE_LANGUAGES } from './highlight'
import { copyText } from '../../ui/clipboard'
import { MermaidCodeView } from './diagram/MermaidCodeView'

/** Code block with a language picker and a copy button (Notion-style, shown on hover). */
export function CodeBlockView(props: NodeViewProps) {
  const { node, updateAttributes, editor } = props
  const [copied, setCopied] = useState(false)
  const lang = ((node.attrs.language as string) || '').toLowerCase()
  if (lang === 'mermaid') {
    return <MermaidCodeView {...props} />
  }
  const known = CODE_LANGUAGES.some((l) => l.value === lang)
  return (
    <NodeViewWrapper className="note-code group relative">
      <div
        contentEditable={false}
        className="absolute right-2 top-2 z-10 flex items-center gap-1 opacity-0 transition-opacity duration-[var(--duration-fast)] focus-within:opacity-100 group-hover:opacity-100"
      >
        <select
          value={lang}
          disabled={!editor.isEditable}
          onChange={(e) => updateAttributes({ language: e.target.value || null })}
          aria-label="代码语言"
          className="h-6 rounded border border-hairline bg-canvas px-1.5 text-[11px] text-body shadow-xs outline-none"
        >
          {!known && <option value={lang}>{lang}</option>}
          {CODE_LANGUAGES.map((l) => (
            <option key={l.value} value={l.value}>
              {l.label}
            </option>
          ))}
        </select>
        <button
          type="button"
          aria-label="复制代码"
          title="复制代码"
          onClick={() =>
            void copyText(node.textContent).then((ok) => {
              if (!ok) return
              setCopied(true)
              setTimeout(() => setCopied(false), 1200)
            })
          }
          className="flex h-6 w-6 items-center justify-center rounded border border-hairline bg-canvas text-body shadow-xs hover:text-ink"
        >
          {copied ? <Check className="h-3 w-3 text-tone-ok" /> : <Copy className="h-3 w-3" />}
        </button>
      </div>
      <pre spellCheck={false}>
        <NodeViewContent<'code'> as="code" className={`hljs${lang ? ' language-' + lang : ''}`} />
      </pre>
    </NodeViewWrapper>
  )
}
