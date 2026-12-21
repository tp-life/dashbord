import DOMPurify from 'dompurify'
import { CANVAS_FONT_FAMILY } from './palette'

let mermaidPromise: Promise<typeof import('mermaid').default> | null = null
let activeThemeKey = ''
let renderSeq = 0
let queue: Promise<void> = Promise.resolve()

const SVG_CACHE = new Map<string, string>()
const MAX_CACHE = 64

function cacheGet(key: string): string | undefined {
  const v = SVG_CACHE.get(key)
  if (v !== undefined) {
    SVG_CACHE.delete(key)
    SVG_CACHE.set(key, v)
  }
  return v
}

function cacheSet(key: string, val: string) {
  if (SVG_CACHE.has(key)) SVG_CACHE.delete(key)
  SVG_CACHE.set(key, val)
  if (SVG_CACHE.size > MAX_CACHE) {
    const oldest = SVG_CACHE.keys().next().value
    if (oldest !== undefined) SVG_CACHE.delete(oldest)
  }
}

async function getMermaid(darkMode: boolean) {
  if (!mermaidPromise) {
    mermaidPromise = import('mermaid').then((m) => m.default)
  }
  const m = await mermaidPromise
  const wantKey = darkMode ? 'feishu-dark' : 'feishu-light'
  if (activeThemeKey !== wantKey) {
    activeThemeKey = wantKey
    m.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      htmlLabels: false,
      fontFamily: CANVAS_FONT_FAMILY,
      flowchart: { htmlLabels: false, curve: 'basis', padding: 14, nodeSpacing: 44, rankSpacing: 52 },
      sequence: { mirrorActors: false, actorMargin: 44, messageMargin: 34 },
      er: { layoutDirection: 'LR' },
      theme: 'base',
      themeVariables: darkMode
        ? {
            background: '#181a20',
            primaryColor: '#1f2a44',
            primaryBorderColor: '#4f83ff',
            primaryTextColor: '#e6edf8',
            secondaryColor: '#1a2f2a',
            secondaryBorderColor: '#22c55e',
            secondaryTextColor: '#d1fae5',
            tertiaryColor: '#2b243c',
            tertiaryBorderColor: '#a78bfa',
            tertiaryTextColor: '#ede9fe',
            lineColor: '#7c8aa5',
            textColor: '#e2e8f0',
            edgeLabelBackground: '#1f232b',
            clusterBkg: '#1c202a',
            clusterBorder: '#3b4a66',
            actorBkg: '#1f2a44',
            actorBorder: '#4f83ff',
            actorTextColor: '#e6edf8',
            signalColor: '#94a3b8',
            noteBkgColor: '#322918',
            noteBorderColor: '#d97706',
            noteTextColor: '#fde68a',
            fontSize: '13px',
          }
        : {
            background: '#ffffff',
            primaryColor: '#eff5ff',
            primaryBorderColor: '#3370ff',
            primaryTextColor: '#143066',
            secondaryColor: '#ecfdf3',
            secondaryBorderColor: '#16a34a',
            secondaryTextColor: '#14532d',
            tertiaryColor: '#f5f3ff',
            tertiaryBorderColor: '#7c3aed',
            tertiaryTextColor: '#4c1d95',
            lineColor: '#64748b',
            textColor: '#1f2329',
            edgeLabelBackground: '#ffffff',
            clusterBkg: '#f8fafc',
            clusterBorder: '#94a3b8',
            actorBkg: '#eff5ff',
            actorBorder: '#3370ff',
            actorTextColor: '#143066',
            signalColor: '#475569',
            noteBkgColor: '#fffbeb',
            noteBorderColor: '#d97706',
            noteTextColor: '#78350f',
            fontSize: '13px',
          },
    })
  }
  return m
}

function enqueue<T>(fn: () => Promise<T>): Promise<T> {
  const next = queue.then(fn, fn)
  queue = next.then(
    () => undefined,
    () => undefined,
  )
  return next
}

/** The diagram if it was drawn before, for a first paint without a flash. */
export function cachedMermaidSvg(code: string, darkMode: boolean): { svg: string } | null {
  const svg = cacheGet(`${darkMode ? 'd' : 'l'}:${code.trim()}`)
  return svg ? { svg } : null
}

/** Lazily renders a Mermaid diagram into a pure, XSS-sanitized SVG string with LRU caching. */
export async function renderMermaidSvg(code: string, darkMode: boolean): Promise<{ svg: string } | { error: string }> {
  const trimmed = code.trim()
  if (!trimmed) return { error: '请输入 Mermaid 图表语法' }
  const key = `${darkMode ? 'd' : 'l'}:${trimmed}`
  const cached = cacheGet(key)
  if (cached) return { svg: cached }

  return enqueue(async () => {
    const again = cacheGet(key)
    if (again) return { svg: again }
    try {
      const m = await getMermaid(darkMode)
      const id = `dashbord-mmd-${++renderSeq}`
      const { svg } = await m.render(id, trimmed)
      const clean = DOMPurify.sanitize(svg, {
        USE_PROFILES: { svg: true, svgFilters: true },
        FORBID_TAGS: ['script', 'foreignObject', 'iframe', 'object', 'embed'],
      })
      cacheSet(key, clean)
      return { svg: clean }
    } catch (e: any) {
      return { error: String(e?.message || e || 'Mermaid 语法解析失败') }
    }
  })
}

export async function sha256Hex(text: string): Promise<string> {
  const data = new TextEncoder().encode(text)
  const hash = await crypto.subtle.digest('SHA-256', data)
  return Array.from(new Uint8Array(hash))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('')
}

/** Extracts all fenced ```mermaid blocks from Markdown and pre-renders them to SVG for zero-JS HTML publish. */
export async function prerenderMermaidBlocks(markdown: string, darkMode = false): Promise<Record<string, string>> {
  const re = /^```[ \t]*mermaid[^\n]*\n([\s\S]*?)^```[ \t]*$/gm
  const blocks: string[] = []
  let m: RegExpExecArray | null
  while ((m = re.exec(markdown)) !== null) {
    const code = m[1].trim()
    if (code) blocks.push(code)
  }
  const out: Record<string, string> = {}
  for (const code of blocks) {
    const hash = await sha256Hex(code)
    if (out[hash]) continue
    const res = await renderMermaidSvg(code, darkMode)
    if ('svg' in res && res.svg) {
      out[hash] = res.svg
    }
  }
  return out
}
