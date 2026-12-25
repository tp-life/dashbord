import { useState } from 'react'
import { ChevronDown, ChevronRight } from 'lucide-react'
import type { FileDiff } from './api'

const STATUS_LABEL: Record<string, { label: string; cls: string }> = {
  A: { label: '新增', cls: 'text-tone-ok' },
  D: { label: '删除', cls: 'text-tone-error' },
  R: { label: '重命名', cls: 'text-tone-info' },
  C: { label: '复制', cls: 'text-tone-info' },
  M: { label: '修改', cls: 'text-tone-warn' },
  T: { label: '类型', cls: 'text-tone-warn' },
}

/** Unified diff of one file: hunk headers, added / removed lines with old / new line numbers. */
export function PatchBody({ diff }: { diff: FileDiff }) {
  if (diff.binary) return <div className="px-4 py-3 text-[12px] text-muted">二进制文件，不显示内容</div>
  const rows: { kind: ' ' | '+' | '-' | '@'; text: string; a?: number; b?: number }[] = []
  let a = 0
  let b = 0
  let inHunk = false
  for (const ln of diff.patch.split('\n')) {
    if (ln.startsWith('@@')) {
      const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/.exec(ln)
      if (m) {
        a = Number(m[1])
        b = Number(m[2])
      }
      inHunk = true
      rows.push({ kind: '@', text: ln })
      continue
    }
    if (!inHunk) continue
    if (ln.startsWith('\\')) continue // "\ No newline at end of file"
    const c = ln[0]
    if (c === '+') rows.push({ kind: '+', text: ln.slice(1), b: b++ })
    else if (c === '-') rows.push({ kind: '-', text: ln.slice(1), a: a++ })
    else rows.push({ kind: ' ', text: ln.slice(1), a: a++, b: b++ })
  }
  if (rows.length === 0) return <div className="px-4 py-3 text-[12px] text-muted">没有内容改动（可能只是权限或模式变化）</div>
  return (
    <div className="overflow-x-auto">
      <table className="w-full border-collapse font-mono text-[12px] leading-[19px]">
        <tbody>
          {rows.map((r, i) =>
            r.kind === '@' ? (
              <tr key={i} className="bg-tone-info-soft/60 text-muted">
                <td colSpan={3} className="select-none px-3 py-0.5">
                  {r.text}
                </td>
              </tr>
            ) : (
              <tr key={i} className={r.kind === '+' ? 'bg-tone-ok-soft' : r.kind === '-' ? 'bg-tone-error-soft' : ''}>
                <td className="w-10 select-none border-r border-hairline-soft px-2 text-right text-muted-soft">{r.a ?? ''}</td>
                <td className="w-10 select-none border-r border-hairline-soft px-2 text-right text-muted-soft">{r.b ?? ''}</td>
                <td className="whitespace-pre px-3 text-ink">
                  <span className="mr-2 select-none text-muted-soft">{r.kind === ' ' ? ' ' : r.kind}</span>
                  {r.text}
                </td>
              </tr>
            ),
          )}
        </tbody>
      </table>
      {diff.truncated && <div className="border-t border-hairline-soft px-4 py-2 text-[12px] text-muted">改动过大，只显示了前 200 KB</div>}
    </div>
  )
}

export function FileHeader({ diff }: { diff: FileDiff }) {
  const st = STATUS_LABEL[diff.status] || STATUS_LABEL.M
  return (
    <span className="flex min-w-0 items-center gap-2">
      <span className={`shrink-0 text-[11px] font-medium ${st.cls}`}>{st.label}</span>
      <span className="truncate font-mono text-[12.5px] text-ink" title={diff.path}>
        {diff.orig_path && diff.orig_path !== diff.path ? `${diff.orig_path} → ${diff.path}` : diff.path}
      </span>
      <span className="ml-auto shrink-0 font-mono text-[11px] tabular-nums">
        <span className="text-tone-ok">+{diff.additions}</span> <span className="text-tone-error">−{diff.deletions}</span>
      </span>
    </span>
  )
}

/** List of collapsible file diffs (a commit). Large commits start collapsed. */
export function DiffList({ files }: { files: FileDiff[] }) {
  const collapseAll = files.length > 8
  return (
    <div className="space-y-3">
      {files.map((f) => (
        <FileBlock key={f.path + (f.orig_path || '')} diff={f} initiallyOpen={!collapseAll} />
      ))}
    </div>
  )
}

function FileBlock({ diff, initiallyOpen }: { diff: FileDiff; initiallyOpen: boolean }) {
  const [open, setOpen] = useState(initiallyOpen)
  return (
    <div className="overflow-hidden rounded-md border border-hairline">
      <button type="button" onClick={() => setOpen((v) => !v)} className="flex w-full items-center gap-2 bg-surface px-3 py-2 text-left hover:bg-surface-sunken">
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
        <FileHeader diff={diff} />
      </button>
      {open && (
        <div className="border-t border-hairline">
          <PatchBody diff={diff} />
        </div>
      )}
    </div>
  )
}
