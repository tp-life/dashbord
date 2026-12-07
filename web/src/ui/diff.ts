export interface DiffLine {
  kind: 'same' | 'add' | 'del'
  text: string
}

/** Simple LCS line diff between two multi-line strings (capped for huge inputs). */
export function computeLineDiff(oldText: string, newText: string): DiffLine[] {
  const a = oldText.split('\n')
  const b = newText.split('\n')
  if (a.length * b.length > 400_000) {
    return [...a.map((text): DiffLine => ({ kind: 'del', text })), ...b.map((text): DiffLine => ({ kind: 'add', text }))]
  }
  const m = a.length
  const n = b.length
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array(n + 1).fill(0))
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const out: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      out.push({ kind: 'same', text: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ kind: 'del', text: a[i] })
      i++
    } else {
      out.push({ kind: 'add', text: b[j] })
      j++
    }
  }
  while (i < m) out.push({ kind: 'del', text: a[i++] })
  while (j < n) out.push({ kind: 'add', text: b[j++] })
  return out
}

export interface FieldDiffRow {
  key: string
  localValue: unknown
  remoteValue: unknown
  changed: boolean
}

function stableStringify(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v !== 'object') return JSON.stringify(v)
  if (Array.isArray(v)) return '[' + v.map(stableStringify).join(',') + ']'
  const obj = v as Record<string, unknown>
  const keys = Object.keys(obj).sort()
  return '{' + keys.map((k) => JSON.stringify(k) + ':' + stableStringify(obj[k])).join(',') + '}'
}

/** Computes a per-field comparison between two JSON object snapshots. */
export function computeFieldDiff(localObj: unknown, remoteObj: unknown): FieldDiffRow[] {
  const loc = localObj && typeof localObj === 'object' && !Array.isArray(localObj) ? (localObj as Record<string, unknown>) : {}
  const rem = remoteObj && typeof remoteObj === 'object' && !Array.isArray(remoteObj) ? (remoteObj as Record<string, unknown>) : {}
  const keySet = new Set<string>([...Object.keys(loc), ...Object.keys(rem)])
  const ignored = new Set(['created_at', 'field_ts', 'has_secrets', 'has_secret'])
  const rows: FieldDiffRow[] = []
  for (const key of keySet) {
    if (ignored.has(key)) continue
    const lv = loc[key]
    const rv = rem[key]
    rows.push({
      key,
      localValue: lv,
      remoteValue: rv,
      changed: stableStringify(lv) !== stableStringify(rv),
    })
  }
  rows.sort((a, b) => {
    if (a.changed !== b.changed) return a.changed ? -1 : 1
    return a.key.localeCompare(b.key)
  })
  return rows
}

/** Formats any JSON field value into a compact readable string. */
export function formatDiffValue(v: unknown): string {
  if (v === undefined || v === null || v === '') return '（空）'
  if (typeof v === 'boolean') return v ? '是' : '否'
  if (typeof v === 'string' || typeof v === 'number') return String(v)
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return String(v)
  }
}
