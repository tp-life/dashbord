import { lowlight } from '@workbench-modules/notes/highlight'

/** What an identifier is, when the code analysis knows it. */
export type TokenKind = 'func' | 'type' | 'field' | 'var' | 'const' | 'pkg'
/** Kinds by `line:column` (line from 1, UTF-16 column from 0). */
export type TokenKinds = Map<string, TokenKind>

const MAX_HIGHLIGHT = 600_000

const BY_EXT: Record<string, string> = {
  go: 'go', ts: 'typescript', tsx: 'typescript', mts: 'typescript', cts: 'typescript', js: 'javascript', jsx: 'javascript', mjs: 'javascript', cjs: 'javascript',
  py: 'python', rs: 'rust', java: 'java', kt: 'kotlin', c: 'c', h: 'c', cc: 'cpp', cpp: 'cpp', hpp: 'cpp', cs: 'csharp', rb: 'ruby', php: 'php', lua: 'lua', swift: 'swift',
  sh: 'bash', bash: 'bash', zsh: 'bash', sql: 'sql', json: 'json', yaml: 'yaml', yml: 'yaml', toml: 'ini', ini: 'ini', proto: 'protobuf',
  html: 'xml', xml: 'xml', vue: 'xml', svelte: 'xml', svg: 'xml', css: 'css', scss: 'scss', less: 'less', md: 'markdown', markdown: 'markdown', diff: 'diff', patch: 'diff',
}

/** highlight.js language of a file; '' shows it as plain text. */
export function languageOfPath(path: string): string {
  const name = (path.split('/').pop() || '').toLowerCase()
  if (name === 'dockerfile' || name.startsWith('dockerfile.')) return 'dockerfile'
  if (name === 'makefile' || name.endsWith('.mk')) return 'makefile'
  if (name === 'go.mod' || name === 'go.work') return 'go'
  return BY_EXT[name.includes('.') ? name.split('.').pop()! : ''] || ''
}

const escapeHtml = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

const CODE_LANGS = new Set(['go', 'typescript', 'javascript'])
/** Inside these, words are text and not identifiers. */
const NOT_CODE = /hljs-(?:string|comment|keyword|number|literal|meta|regexp|doctag|symbol|tag)\b/
/** Grammar groups without a colour of their own. */
const TRANSPARENT = /^(?:hljs-(?:function|params|subst)|xml|language-xml)$/
const IDENT = /[\p{L}_$][\p{L}\p{N}_$]*/gu
const KIND_CLASS: Record<TokenKind, string> = {
  func: 'hljs-title function_',
  type: 'hljs-title class_',
  field: 'hljs-property',
  var: '',
  const: 'hljs-variable constant_',
  pkg: 'hljs-namespace',
}

interface HastNode {
  type: string
  value?: string
  properties?: { className?: string[] }
  children?: HastNode[]
}

/**
 * Highlighted HTML per line. Each line is complete on its own, also inside comments and strings that
 * span several lines. In Go and TypeScript every identifier carries its column (`data-c`), so a
 * click can be resolved, and is coloured by its kind (or by its surroundings while that is unknown).
 */
export function highlightLines(code: string, lang: string, kinds?: TokenKinds | null): string[] {
  if (!lang || code.length > MAX_HIGHLIGHT || !lowlight.registered(lang)) return code.split('\n').map(escapeHtml)
  let tree: HastNode
  try {
    tree = lowlight.highlight(lang, code) as unknown as HastNode
  } catch {
    return code.split('\n').map(escapeHtml)
  }
  const idents = CODE_LANGS.has(lang)
  const lines: string[] = []
  let cur = ''
  let line = 1
  let col = 0
  let prev = '' // last character before the text in hand, across nodes

  /** Marks the identifiers; in text that is not code only those the analysis knows about. */
  const identifiers = (text: string, cls: string, code: boolean): string => {
    const plain = (t: string) => (cls && !code && t ? `<span class="${cls}">${escapeHtml(t)}</span>` : escapeHtml(t))
    let out = ''
    let last = 0
    IDENT.lastIndex = 0
    for (let m = IDENT.exec(text); m; m = IDENT.exec(text)) {
      const at = m.index
      const before = at > 0 ? text[at - 1] : prev
      if (/[\p{N}]/u.test(before)) continue
      let own = cls
      const kind = kinds?.get(`${line}:${col + at}`)
      if (!code && !kind) continue
      if (kind) own = KIND_CLASS[kind]
      else if (!cls) {
        if (/^\s*\(/.test(text.slice(at + m[0].length))) own = KIND_CLASS.func
        else if (before === '.') own = KIND_CLASS.field
      }
      out += plain(text.slice(last, at)) + `<span data-c="${col + at}"${own ? ` class="${own}"` : ''}>${m[0]}</span>`
      last = at + m[0].length
    }
    return out + plain(text.slice(last))
  }

  const walk = (node: HastNode, cls: string) => {
    if (node.type === 'text') {
      const parts = (node.value || '').split('\n')
      parts.forEach((part, i) => {
        if (i > 0) {
          lines.push(cur)
          cur = ''
          line++
          col = 0
          prev = ''
        }
        if (!part) return
        if (idents && (kinds || !NOT_CODE.test(cls))) cur += identifiers(part, cls, !NOT_CODE.test(cls))
        else cur += cls ? `<span class="${cls}">${escapeHtml(part)}</span>` : escapeHtml(part)
        col += part.length
        prev = part[part.length - 1]
      })
      return
    }
    const own = (node.properties?.className || []).join(' ')
    // The grammar calls a JSX attribute value {…} a string.
    const jsxValue = own === 'hljs-string' && cls === 'hljs-tag' && node.children?.[0]?.value?.startsWith('{')
    const next = !own ? cls : jsxValue || TRANSPARENT.test(own) ? '' : own
    for (const c of node.children || []) walk(c, next)
  }
  walk(tree, '')
  lines.push(cur)
  return lines
}
