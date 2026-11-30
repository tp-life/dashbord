import { marked, type Tokens } from 'marked'
import DOMPurify from 'dompurify'
import { highlightCode } from './highlight'

marked.setOptions({ gfm: true, breaks: false })
marked.use({
  renderer: {
    // Same highlighting (highlight.js grammars + hljs classes) as the block editor.
    code({ text, lang }: Tokens.Code) {
      const l = (lang || '').trim().split(/\s+/)[0].toLowerCase()
      return `<pre><code class="hljs${l ? ' language-' + l.replace(/[^\w+-]/g, '') : ''}">${highlightCode(text, l || undefined)}</code></pre>\n`
    },
  },
})

/** Markdown → sanitized HTML for the preview pane (scripts, handlers and javascript: URLs removed). */
export function renderMarkdown(md: string): string {
  const html = marked.parse(md, { async: false }) as string
  return DOMPurify.sanitize(html, { USE_PROFILES: { html: true } })
}
