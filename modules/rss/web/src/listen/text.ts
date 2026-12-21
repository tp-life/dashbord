// Text preparation for 听书: turn what is on the page into something a person would read aloud,
// and cut it into chunks of a sentence or two — long enough for a natural voice to find its
// intonation, short enough to start quickly and to follow along with a highlight.

const CJK = /[㐀-鿿豈-﫿぀-ヿ가-힯]/
const HAN = /[㐀-鿿豈-﫿]/g
const LATIN_WORD = /[A-Za-z]+/g

export type Lang = 'zh' | 'en'

/** Mostly-Chinese text (a few English terms inside are fine). */
export function detectLang(text: string): Lang {
  const han = text.match(HAN)?.length || 0
  const words = text.match(LATIN_WORD)?.length || 0
  return han > 0 && han >= words ? 'zh' : 'en'
}

// PDFs often encode common characters as look-alike radicals (⼀ for 一, ⻚ for 页): voices read
// those oddly or not at all. Kangxi radicals have NFKC forms; the simplified supplement does not.
const RADICALS: Record<string, string> = {
  '⺟': '母', '⺠': '民', '⻅': '见', '⻆': '角', '⻈': '讠', '⻉': '贝', '⻋': '车', '⻐': '钅', '⻓': '长', '⻔': '门',
  '⻙': '韦', '⻚': '页', '⻛': '风', '⻜': '飞', '⻠': '饣', '⻢': '马', '⻥': '鱼', '⻦': '鸟', '⻧': '卤', '⻨': '麦',
  '⻩': '黄', '⻪': '黾', '⻬': '齐', '⻮': '齿', '⻰': '龙', '⻳': '龟', '⺩': '王', '⺮': '竹', '⺶': '羊', '⻄': '西',
}

/** Maps radical look-alikes to the ordinary characters (display and speech). */
export function fixRadicals(t: string): string {
  return t.replace(/[\u2e80-\u2eff\u2f00-\u2fdf]/g, (c) => RADICALS[c] || c.normalize('NFKC'))
}

/**
 * What a reader would actually say: no URLs, footnote markers, decorative symbols or the line
 * breaks of a PDF; Chinese lines joined without stray spaces.
 */
export function speakable(raw: string): string {
  let t = fixRadicals(raw)
    .replace(/https?:\/\/\S+/g, ' ')
    .replace(/www\.\S+/g, ' ')
    .replace(/\[(\d{1,3}|[a-z]|注\s*\d*)\]/gi, '')
    .replace(/[¹²³⁰-⁹]+/g, '')
    .replace(/[*_#>`|~^]+/g, ' ')
    .replace(/[•▪◦●■□◆◇★☆→←↑↓⇒※§¶]/g, ' ')
    .replace(/(\w)-\s*\n\s*(\w)/g, '$1$2')
    .replace(/\s+/g, ' ')
    .trim()
  // Spaces between two CJK characters come from line wrapping, not from the author.
  t = t.replace(/([　-鿿＀-￯])\s+(?=[　-鿿＀-￯])/g, '$1')
  // Runs of dashes / dots read as a pause, not as "dash dash dash".
  t = t.replace(/[-—–_=]{3,}/g, '，').replace(/\.{4,}/g, '…')
  return t
}

/** Whether there is anything to say at all (not just numbers, page furniture or punctuation). */
export function hasWords(t: string): boolean {
  return /[\p{L}]/u.test(t) && !/^\s*\d+\s*$/.test(t)
}

const CLOSERS = '"\'”’」』）)】》〉]'
const isCloser = (c: string) => CLOSERS.includes(c)

/** [start, end) offsets of sentences in text, keeping their closing quotes. */
export function sentenceSpans(text: string): [number, number][] {
  const out: [number, number][] = []
  let start = 0
  const n = text.length
  for (let i = 0; i < n; i++) {
    const c = text[i]
    let end = -1
    if ('。！？!?；;…'.includes(c)) {
      end = i + 1
    } else if (c === '.' && (i + 1 >= n || /\s/.test(text[i + 1]) || isCloser(text[i + 1]))) {
      // "e.g." / "Mr." / "3.5" stay inside the sentence.
      const word = text.slice(Math.max(start, i - 4), i)
      if (/(^|\s)(Mr|Mrs|Ms|Dr|St|vs|etc|e\.g|i\.e|No|Fig|pp|Vol)$/i.test(word) || /\d$/.test(word) && /^\d/.test(text[i + 1] || '')) continue
      end = i + 1
    }
    if (end < 0) continue
    while (end < n && ('。！？!?；;….'.includes(text[end]) || isCloser(text[end]))) end++
    if (text.slice(start, end).trim()) out.push([start, end])
    start = end
    i = end - 1
  }
  if (text.slice(start).trim()) out.push([start, n])
  return out
}

/**
 * Groups sentences into chunks of roughly `target` characters (never above `max`, except a
 * single sentence that cannot be split more gently), splitting over-long sentences at commas.
 */
export function chunkSpans(text: string, lang: Lang): [number, number][] {
  const target = lang === 'zh' ? 48 : 120
  const max = lang === 'zh' ? 140 : 320
  const pieces: [number, number][] = []
  for (const [s, e] of sentenceSpans(text)) {
    if (e - s <= max) {
      pieces.push([s, e])
      continue
    }
    // An endless sentence: break at the last comma-like mark before max.
    let a = s
    while (e - a > max) {
      const win = text.slice(a, a + max)
      let cut = -1
      for (const m of win.matchAll(/[，、,：:—）)]/g)) if ((m.index || 0) > max * 0.4) cut = m.index! + 1
      if (cut < 0) cut = (win.lastIndexOf(' ') > max * 0.4 ? win.lastIndexOf(' ') : max)
      pieces.push([a, a + cut])
      a += cut
    }
    if (text.slice(a, e).trim()) pieces.push([a, e])
  }
  const out: [number, number][] = []
  for (const p of pieces) {
    const last = out[out.length - 1]
    if (last && last[1] - last[0] < target && p[1] - last[0] <= max) last[1] = p[1]
    else out.push([p[0], p[1]])
  }
  return out
}

/** Pause after a block, in ms at 1×: a breath between paragraphs, longer after a heading. */
export function blockPause(kind: 'heading' | 'para' | 'item' | 'quote'): number {
  switch (kind) {
    case 'heading':
      return 750
    case 'quote':
      return 450
    case 'item':
      return 300
    default:
      return 420
  }
}

/** Pause between chunks inside one paragraph: the clip's own trailing silence does most of it. */
export const CHUNK_PAUSE = 60

export function isCJK(c: string) {
  return CJK.test(c)
}
