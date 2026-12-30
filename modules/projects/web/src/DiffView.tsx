/** 项目文件差异视图。普通补丁按单侧行号展示，冲突保留 Git 原始多列标记。 */
import { useMemo, useState } from 'react'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { compareRows } from './compareRows'
import { useNarrowPanel } from './useNarrowPanel'
import type { FileDiff } from './api'

const STATUS_LABEL: Record<string, { label: string; cls: string }> = {
  A: { label: '新增', cls: 'text-tone-ok' },
  D: { label: '删除', cls: 'text-tone-error' },
  R: { label: '重命名', cls: 'text-tone-info' },
  C: { label: '复制', cls: 'text-tone-info' },
  M: { label: '修改', cls: 'text-tone-warn' },
  T: { label: '类型', cls: 'text-tone-warn' },
  U: { label: '冲突', cls: 'text-tone-error' },
}

/** 接收 diff（单个文件差异），返回对应的差异视图。二进制文件或无法推算单列行号时改用说明或原始文本，无异常。 */
export function PatchBody({ diff }: { diff: FileDiff }) {
  if (diff.binary) return <div className="px-4 py-3 text-[12px] text-muted">二进制文件，不显示内容</div>
  if (diff.status === 'U') return <div className="space-y-2 p-3">
    <p className="text-xs text-muted">Git 组合差异保留双方的标记列。请在本机核对冲突，完成编辑后再暂存。</p>
    <pre className="overflow-auto font-mono text-xs">{diff.patch}</pre>
    {diff.truncated && <p className="text-xs text-tone-warn">内容已截断，请在本机查看完整文件。</p>}
  </div>
  return <UnifiedPatch key={diff.path} diff={diff} />
}

/** 接收 diff（普通文本差异），返回只读统一视图。与多来源比较复用行号规则，不能从组合差异推算定位。
 * 只按当前文件容器决定折行，窄屏减少占用的行号列。分批挂载大文件，保留已经显示的行与阅读位置。
 */
function UnifiedPatch({ diff }: { diff: FileDiff }) {
  const { ref, narrow } = useNarrowPanel(540)
  const [limit, setLimit] = useState(300)
  const rows = useMemo(() => compareRows(diff.patch, false), [diff.patch])
  if (!rows.length) return <div ref={ref} className="space-y-2 p-3 text-xs text-muted">
    {diff.patch ? <>
      <p>无法核对行号，以下为原始差异。</p>
      <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-all">{diff.patch}</pre>
    </> : <p>没有内容改动，可能只有权限或模式变化。</p>}
    {diff.truncated && <p>内容已截断，请在本机核对。</p>}
  </div>
  return <div ref={ref} className="min-w-0 overflow-x-auto">
    {narrow && <p className="px-2 py-1 text-xs text-muted">删除行标旧行号，新增行和上下文标新行号。</p>}
    <table className={'w-full border-collapse font-mono text-[12px] leading-5 ' + (narrow ? 'table-fixed' : '')}>
      <colgroup>
        <col className={narrow ? 'w-14' : 'w-12'} />
        {!narrow && <col className="w-12" />}
        <col />
      </colgroup>
      <tbody>
        {rows.slice(0, limit).map(({ header, left, right }, index) => {
          if (header) return <tr key={index} className="bg-tone-info-soft/60 text-muted">
            <td colSpan={narrow ? 2 : 3} className="select-none break-all px-2 py-1">{header}</td>
          </tr>
          const line = left ?? right
          if (!line) return null
          const sign = !line.changed ? ' ' : left ? '-' : '+'
          const number = 'select-none break-all border-r border-hairline-soft px-1 text-right align-top text-muted'
          return <tr key={index} className={sign === '+' ? 'bg-tone-ok-soft' : sign === '-' ? 'bg-tone-error-soft' : ''}>
            {narrow ? <td className={number}>{sign === '-' ? '旧' + left?.no : sign === '+' ? '新' + right?.no : right?.no}</td> : <>
              <td className={number}>{left?.no}</td>
              <td className={number}>{right?.no}</td>
            </>}
            <td className={'px-2 text-ink ' + (narrow ? 'whitespace-pre-wrap break-all' : 'whitespace-pre')}>
              <span className="mr-1 select-none text-muted">{sign}</span>{line.text}
              {line.noNewline && <span className="ml-2 select-none text-tone-warn">文件末尾无换行</span>}
            </td>
          </tr>
        })}
      </tbody>
    </table>
    {rows.length > limit && <button type="button" className="ui-btn min-h-11 w-full" onClick={() => setLimit(limit + 300)}>
      显示更多差异 · 剩余 {rows.length - limit} 行
    </button>}
    {diff.truncated && <p className="border-t border-hairline-soft p-2 text-xs text-muted">差异已截断，请在本机查看完整文件。</p>}
  </div>
}

/** 接收 diff（文件差异），返回文件状态、路径与可用的增删统计。组合差异没有单侧统计，无异常。 */
export function FileHeader({ diff }: { diff: FileDiff }) {
  const st = STATUS_LABEL[diff.status] || STATUS_LABEL.M
  return (
    <span className="flex min-w-0 items-center gap-2">
      <span className={`shrink-0 text-[11px] font-medium ${st.cls}`}>{st.label}</span>
      <span className="truncate font-mono text-[12.5px] text-ink" title={diff.path}>
        {diff.orig_path && diff.orig_path !== diff.path ? `${diff.orig_path} → ${diff.path}` : diff.path}
      </span>
      {diff.status !== 'U' && <span className="ml-auto shrink-0 font-mono text-[11px] tabular-nums">
        <span className="text-tone-ok">+{diff.additions}</span> <span className="text-tone-error">−{diff.deletions}</span>
      </span>}
    </span>
  )
}

/** 接收 files（同一提交的文件列表），返回可逐项展开的差异。大提交默认收起，避免首次渲染全部正文，无异常。 */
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

/** 接收 diff（单文件差异）及 initiallyOpen（初始展开状态），返回可由键盘或触控切换的阅读区，无外部写入或异常。 */
function FileBlock({ diff, initiallyOpen }: { diff: FileDiff; initiallyOpen: boolean }) {
  const [open, setOpen] = useState(initiallyOpen)
  return (
    <div className="overflow-hidden rounded-md border border-hairline">
      <button type="button" aria-expanded={open} onClick={() => setOpen((v) => !v)} className="flex min-h-11 w-full items-center gap-2 bg-surface px-3 py-2 text-left hover:bg-surface-sunken">
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
        <FileHeader diff={diff} />
      </button>
      {open && (
        <div className="border-t border-hairline">
          <p className="break-all px-2 py-1 text-xs text-muted sm:hidden">{diff.orig_path && diff.orig_path !== diff.path && diff.orig_path + ' → '}{diff.path}</p>
          <PatchBody diff={diff} />
        </div>
      )}
    </div>
  )
}
